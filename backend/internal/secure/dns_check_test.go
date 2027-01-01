package secure

import (
	"context"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/go-acme/lego/v5/challenge/dns01"
	"github.com/miekg/dns"
)

func startMockDNSServer(t *testing.T, txtsByName map[string][]string, delay time.Duration) string {
	t.Helper()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := pc.LocalAddr().String()
	srv := &dns.Server{
		PacketConn: pc,
		Handler: dns.HandlerFunc(func(w dns.ResponseWriter, r *dns.Msg) {
			if delay > 0 {
				time.Sleep(delay)
			}
			msg := new(dns.Msg)
			msg.SetReply(r)
			msg.Authoritative = true
			for _, q := range r.Question {
				if q.Qtype == dns.TypeTXT {
					for _, v := range txtsByName[strings.ToLower(q.Name)] {
						msg.Answer = append(msg.Answer, &dns.TXT{
							Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeTXT, Class: dns.ClassINET, Ttl: 60},
							Txt: []string{v},
						})
					}
				}
			}
			_ = w.WriteMsg(msg)
		}),
	}
	go func() { _ = srv.ActivateAndServe() }()
	t.Cleanup(func() { _ = srv.Shutdown() })
	return addr
}

func TestDNSPropagationIPv4SuccessWithIPv6Failure(t *testing.T) {
	fqdn := "_acme-challenge.watch.example.com."
	expected := "challenge-txt-ok"
	recV4 := startMockDNSServer(t, map[string][]string{fqdn: {expected}}, 0)
	auth1 := startMockDNSServer(t, map[string][]string{fqdn: {expected}}, 0)
	auth2 := startMockDNSServer(t, map[string][]string{fqdn: {expected}}, 0)

	// Unreachable documentation-only IPv6 endpoint (never hits live Cloudflare DNS).
	badV6 := "[2001:db8::1]:53"
	ok, diag, err := CheckDNSPropagation(context.Background(), fqdn, expected, DNSCheckConfig{
		RecursiveIPv4:    []string{recV4},
		RecursiveIPv6:    []string{badV6},
		PerQueryTimeout:  time.Second,
		IPv6QueryTimeout: 250 * time.Millisecond,
		LookupAuthNS: func(context.Context, string, []string, time.Duration) ([]string, error) {
			return []string{auth1, auth2}, nil
		},
	})
	if !ok || err != nil {
		t.Fatalf("expected IPv4 + authoritative success despite IPv6 failure, got ok=%v err=%v diag=%+v", ok, err, diag)
	}
	if !strings.Contains(diag.Summary, "IPv6 unreachable") {
		t.Fatalf("expected diagnostic summary to note IPv6 failure, got %q", diag.Summary)
	}
	var sawV4, sawV6Fail, sawAuth1, sawAuth2 bool
	for _, c := range diag.Checks {
		if c.Role == "recursive" && c.Family == "ipv4" && c.OK {
			sawV4 = true
		}
		if c.Role == "recursive" && c.Family == "ipv6" && !c.OK {
			sawV6Fail = true
		}
		if c.Role == "authoritative" && c.Resolver == auth1 && c.OK {
			sawAuth1 = true
		}
		if c.Role == "authoritative" && c.Resolver == auth2 && c.OK {
			sawAuth2 = true
		}
	}
	if !sawV4 || !sawV6Fail || !sawAuth1 || !sawAuth2 {
		t.Fatalf("missing expected per-resolver diagnostics: %+v", diag.Checks)
	}
}

func TestDNSPropagationRequiresAllAuthoritativeNS(t *testing.T) {
	fqdn := "_acme-challenge.watch.example.com."
	expected := "challenge-txt-ok"
	recV4 := startMockDNSServer(t, map[string][]string{fqdn: {expected}}, 0)
	authGood := startMockDNSServer(t, map[string][]string{fqdn: {expected}}, 0)
	authStale := startMockDNSServer(t, map[string][]string{fqdn: {"old-value"}}, 0)

	ok, diag, err := CheckDNSPropagation(context.Background(), fqdn, expected, DNSCheckConfig{
		RecursiveIPv4:   []string{recV4},
		PerQueryTimeout: time.Second,
		LookupAuthNS: func(context.Context, string, []string, time.Duration) ([]string, error) {
			return []string{authGood, authStale}, nil
		},
	})
	if ok || err == nil {
		t.Fatalf("expected failure when one authoritative NS is stale, got ok=%v err=%v diag=%+v", ok, err, diag)
	}
	if !strings.Contains(err.Error(), authStale) {
		t.Fatalf("expected error to identify stale authoritative NS %s, got %v", authStale, err)
	}
}

func TestDNSPropagationTimeoutAndContextCancellation(t *testing.T) {
	fqdn := "_acme-challenge.watch.example.com."
	slow := startMockDNSServer(t, map[string][]string{fqdn: {"val"}}, 400*time.Millisecond)

	// Per-query timeout records elapsed time cleanly.
	ok, diag, err := CheckDNSPropagation(context.Background(), fqdn, "val", DNSCheckConfig{
		RecursiveIPv4:   []string{slow},
		PerQueryTimeout: 120 * time.Millisecond,
	})
	if ok || err == nil || len(diag.Checks) != 1 || diag.Checks[0].OK {
		t.Fatalf("expected timeout diagnostic, got ok=%v err=%v diag=%+v", ok, err, diag)
	}

	// Pre-canceled context returns immediately without querying resolvers.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	t0 := time.Now()
	ok, diag, err = CheckDNSPropagation(cctx, fqdn, "val", DNSCheckConfig{
		RecursiveIPv4:   []string{slow},
		PerQueryTimeout: 5 * time.Second,
	})
	if ok || err == nil || time.Since(t0) > 200*time.Millisecond || len(diag.Checks) != 0 {
		t.Fatalf("expected instant cancel, got ok=%v err=%v elapsed=%v diag=%+v", ok, err, time.Since(t0), diag)
	}
}

func TestLegoAbortOnCancelDoesNotSpinForFullPropagationTimeout(t *testing.T) {
	ca, caKey, _, _ := makeTestCA(t)
	cfSrv, cfState := newMockCloudflare(t)
	acmeSrv := startMockACME(t, ca, caKey, cfState)

	// Never matches TXT; without immediate stop=true on ctx cancel, lego wait.For would spin for 30s!
	stale := startMockDNSServer(t, map[string][]string{}, 0)
	adapter := NewLegoACMEAdapter(LegoOptions{
		DirectoryURL:       acmeSrv.srv.URL + "/directory",
		HTTPClient:         acmeSrv.srv.Client(),
		PropagationTimeout: 30 * time.Second,
		PollingInterval:    50 * time.Millisecond,
		DNSCheckConfig: DNSCheckConfig{
			RecursiveIPv4:   []string{stale},
			PerQueryTimeout: 200 * time.Millisecond,
		},
	})
	prov, err := NewCloudflareProvider(CloudflareOptions{
		BaseURL: cfSrv.URL + "/client/v4", ZoneID: testZoneID, Token: testToken, AllowedHostname: "watch.example.com", RetryBase: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer cancel()
	t0 := time.Now()
	_, err = adapter.IssueOrRenew(ctx, ACMEIssueRequest{
		Hostname:    "watch.example.com",
		Email:       "owner@example.com",
		Staging:     true,
		Provider:    prov,
		RedactToken: testToken,
	})
	elapsed := time.Since(t0)
	if err == nil {
		t.Fatal("expected cancellation error")
	}
	if elapsed > 5*time.Second {
		t.Fatalf("lego waited too long after context cancellation: %v (expected < 5s, not 30s timeout)", elapsed)
	}
	// Crucial: even though ctx expired mid-propagation, Cloudflare CleanUp MUST have deleted the challenge TXT!
	cfState.mu.Lock()
	posts, dels, count := cfState.postHits, cfState.deleteHits, len(cfState.records)
	_, hasA := cfState.records["a-rec-1"]
	_, hasUserTXT := cfState.records["user-txt-1"]
	cfState.mu.Unlock()
	if posts != 1 || dels != 1 || count != 2 || !hasA || !hasUserTXT {
		t.Fatalf("cleanup failed under canceled ctx: posts=%d dels=%d count=%d hasA=%v hasUserTXT=%v", posts, dels, count, hasA, hasUserTXT)
	}
}

func TestCloudflareCleanupRunsWithCanceledContextAndPreservesUnrelated(t *testing.T) {
	srv, st := newMockCloudflare(t)
	p, err := NewCloudflareProvider(CloudflareOptions{
		BaseURL: srv.URL + "/client/v4", ZoneID: testZoneID, Token: testToken, AllowedHostname: "watch.example.com", RetryBase: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Direct CleanUp with already-canceled ctx deletes the exact created record.
	if err := p.Present(context.Background(), "watch.example.com", "tok", "cancel-key"); err != nil {
		t.Fatal(err)
	}
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.CleanUp(cctx, "watch.example.com", "tok", "cancel-key"); err != nil {
		t.Fatalf("CleanUp with canceled ctx failed: %v", err)
	}

	// 2. Fallback cleanup (e.g. POST succeeded server-side right before timeout) with canceled ctx
	//    deletes ONLY VibeSync-commented exact TXT and keeps unrelated same-value TXT + A record.
	info := dns01.GetChallengeInfo(context.Background(), "watch.example.com", "orphan-key")
	st.mu.Lock()
	st.records["vs-orphan"] = cfDNSRecord{ID: "vs-orphan", Type: "TXT", Name: dns01.UnFqdn(info.EffectiveFQDN), Content: info.Value, Comment: cfTXTComment}
	st.records["manual-same"] = cfDNSRecord{ID: "manual-same", Type: "TXT", Name: dns01.UnFqdn(info.EffectiveFQDN), Content: info.Value, Comment: "manual-other"}
	st.mu.Unlock()
	if err := p.CleanUp(cctx, "watch.example.com", "tok", "orphan-key"); err != nil {
		t.Fatalf("fallback CleanUp with canceled ctx failed: %v", err)
	}

	// 3. PresentTXT returned closure also runs cleanly with canceled ctx.
	cleanupFn, err := p.PresentTXT(context.Background(), "_acme-challenge.watch.example.com.", "closure-val")
	if err != nil {
		t.Fatal(err)
	}
	cleanupFn(cctx)

	st.mu.Lock()
	_, hasOrphan := st.records["vs-orphan"]
	_, hasManual := st.records["manual-same"]
	_, hasA := st.records["a-rec-1"]
	_, hasUserTXT := st.records["user-txt-1"]
	finalCount := len(st.records)
	st.mu.Unlock()
	if hasOrphan || !hasManual || !hasA || !hasUserTXT || finalCount != 3 {
		t.Fatalf("unexpected records after canceled-ctx cleanups: orphan=%v manual=%v a=%v userTXT=%v count=%d", hasOrphan, hasManual, hasA, hasUserTXT, finalCount)
	}
}

func TestCloudflareVerifyDoesNotCreateTXTOnAuthFailure(t *testing.T) {
	srv, st := newMockCloudflare(t)
	st.statusHook = func(r *http.Request) (int, string) {
		return http.StatusUnauthorized, `{"success":false,"errors":[{"code":9109,"message":"Invalid"}]}`
	}
	p, _ := NewCloudflareProvider(CloudflareOptions{
		BaseURL: srv.URL + "/client/v4", ZoneID: testZoneID, Token: testToken, AllowedHostname: "watch.example.com", RetryBase: time.Millisecond,
	})
	if _, err := p.VerifyAccess(context.Background(), "watch.example.com"); err == nil {
		t.Fatal("expected auth failure")
	}
	st.mu.Lock()
	posts := st.postHits
	st.mu.Unlock()
	if posts != 0 {
		t.Fatalf("VerifyAccess unexpectedly created %d TXT records", posts)
	}
}
