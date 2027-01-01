package secure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-acme/lego/v5/challenge/dns01"
)

const testZoneID = "0123456789abcdef0123456789abcdef"
const testToken = "cf-secret-write-only-token-999"

type mockCFState struct {
	mu           sync.Mutex
	nextID       int
	records      map[string]cfDNSRecord
	zoneListHits int
	postHits     int
	patchHits    int
	deleteHits   int
	getHits      int
	statusHook   func(r *http.Request) (int, string)
}

func newMockCloudflare(t *testing.T) (*httptest.Server, *mockCFState) {
	t.Helper()
	st := &mockCFState{
		records: map[string]cfDNSRecord{
			"a-rec-1": {
				ID:      "a-rec-1",
				Type:    "A",
				Name:    "watch.example.com",
				Content: "192.168.1.42",
				Proxied: false,
			},
			"user-txt-1": {
				ID:      "user-txt-1",
				Type:    "TXT",
				Name:    "_acme-challenge.watch.example.com",
				Content: "unrelated-user-value",
				Comment: "manual-keep",
			},
		},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/client/v4/zones" || r.URL.Path == "/zones" {
			st.mu.Lock()
			st.zoneListHits++
			st.mu.Unlock()
			http.Error(w, `{"success":false,"errors":[{"code":10000,"message":"Zone Read forbidden"}]}`, http.StatusForbidden)
			return
		}
		if gotAuth := r.Header.Get("Authorization"); gotAuth != "Bearer "+testToken {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":9109,"message":"Invalid access token"}]}`))
			return
		}
		if st.statusHook != nil {
			if code, body := st.statusHook(r); code != 0 {
				w.WriteHeader(code)
				_, _ = w.Write([]byte(body))
				return
			}
		}
		prefix := "/client/v4/zones/" + testZoneID + "/dns_records"
		if !strings.HasPrefix(r.URL.Path, prefix) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":7003,"message":"Could not route to zone"}]}`))
			return
		}
		suffix := strings.TrimPrefix(r.URL.Path, prefix)
		st.mu.Lock()
		defer st.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && suffix == "":
			st.getHits++
			typ := r.URL.Query().Get("type")
			name := strings.ToLower(r.URL.Query().Get("name"))
			content := r.URL.Query().Get("content")
			var out []cfDNSRecord
			for _, rec := range st.records {
				if typ != "" && !strings.EqualFold(rec.Type, typ) {
					continue
				}
				if name != "" && !strings.EqualFold(rec.Name, name) {
					continue
				}
				if content != "" && rec.Content != content {
					continue
				}
				out = append(out, rec)
			}
			_ = json.NewEncoder(w).Encode(cfEnvelope[[]cfDNSRecord]{Success: true, Result: out})
		case r.Method == http.MethodPost && suffix == "":
			st.postHits++
			var req cfDNSRecord
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			st.nextID++
			req.ID = fmt.Sprintf("txt-id-%d", st.nextID)
			st.records[req.ID] = req
			_ = json.NewEncoder(w).Encode(cfEnvelope[cfDNSRecord]{Success: true, Result: req})
		case r.Method == http.MethodPatch && strings.HasPrefix(suffix, "/"):
			st.patchHits++
			id := strings.TrimPrefix(suffix, "/")
			rec, ok := st.records[id]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":81044,"message":"Record does not exist"}]}`))
				return
			}
			var patch struct {
				Type    string `json:"type"`
				Name    string `json:"name"`
				Content string `json:"content"`
				TTL     int    `json:"ttl"`
				Proxied *bool  `json:"proxied"`
			}
			if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if patch.Content != "" {
				rec.Content = patch.Content
			}
			if patch.TTL > 0 {
				rec.TTL = patch.TTL
			}
			if patch.Proxied != nil {
				rec.Proxied = *patch.Proxied
			}
			st.records[id] = rec
			_ = json.NewEncoder(w).Encode(cfEnvelope[cfDNSRecord]{Success: true, Result: rec})
		case r.Method == http.MethodDelete && strings.HasPrefix(suffix, "/"):
			st.deleteHits++
			id := strings.TrimPrefix(suffix, "/")
			if _, ok := st.records[id]; !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":81044,"message":"Record does not exist"}]}`))
				return
			}
			delete(st.records, id)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]string{"id": id}})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, st
}

func TestCloudflareVerifyErrorsAndWriteOnlyScope(t *testing.T) {
	srv, st := newMockCloudflare(t)

	// 1. Valid token & Zone ID — never hits /zones (Zone Read).
	p, err := NewCloudflareProvider(CloudflareOptions{
		BaseURL:         srv.URL + "/client/v4",
		ZoneID:          testZoneID,
		Token:           testToken,
		AllowedHostname: "watch.example.com",
		RetryBase:       time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	sum, err := p.VerifyAccess(context.Background(), "watch.example.com")
	if err != nil || !sum.Found || sum.Proxied || len(sum.IPs) != 1 || sum.IPs[0] != "192.168.1.42" {
		t.Fatalf("unexpected VerifyAccess result: sum=%+v err=%v", sum, err)
	}
	if st.zoneListHits != 0 {
		t.Fatalf("provider unexpectedly called Zone Read /zones (%d times)", st.zoneListHits)
	}

	// 2. Orange-cloud proxied A record is reported cleanly.
	st.mu.Lock()
	a := st.records["a-rec-1"]
	a.Proxied = true
	st.records["a-rec-1"] = a
	st.mu.Unlock()
	sum, err = p.VerifyAccess(context.Background(), "watch.example.com")
	if err != nil || !sum.Proxied {
		t.Fatalf("expected Proxied=true warning flag, got %+v err=%v", sum, err)
	}

	// 3. Invalid token returns ErrCFAuthInvalid without leaking secret.
	badTok, _ := NewCloudflareProvider(CloudflareOptions{
		BaseURL: srv.URL + "/client/v4", ZoneID: testZoneID, Token: "super-bad-token-xyz", RetryBase: time.Millisecond,
	})
	if _, err := badTok.VerifyAccess(context.Background(), "watch.example.com"); !errors.Is(err, ErrCFAuthInvalid) || strings.Contains(err.Error(), "super-bad-token-xyz") {
		t.Fatalf("expected clean ErrCFAuthInvalid, got %v", err)
	}

	// 4. Wrong Zone ID returns ErrCFZoneNotFound.
	badZone, _ := NewCloudflareProvider(CloudflareOptions{
		BaseURL: srv.URL + "/client/v4", ZoneID: "fedcba9876543210fedcba9876543210", Token: testToken, RetryBase: time.Millisecond,
	})
	if _, err := badZone.VerifyAccess(context.Background(), "watch.example.com"); !errors.Is(err, ErrCFZoneNotFound) {
		t.Fatalf("expected ErrCFZoneNotFound, got %v", err)
	}

	// 5. Insufficient permissions (403 / 10000) returns ErrCFPermissionDenied.
	st.statusHook = func(*http.Request) (int, string) {
		return http.StatusForbidden, `{"success":false,"errors":[{"code":10000,"message":"Authentication error"}]}`
	}
	if _, err := p.VerifyAccess(context.Background(), "watch.example.com"); !errors.Is(err, ErrCFPermissionDenied) {
		t.Fatalf("expected ErrCFPermissionDenied, got %v", err)
	}
	st.statusHook = nil

	// 6. Rate limiting (429) on VerifyAccess returns ErrCFRateLimited; API outage (503) returns ErrCFUnavailable.
	st.statusHook = func(*http.Request) (int, string) {
		return http.StatusTooManyRequests, `{"success":false,"errors":[]}`
	}
	if _, err := p.VerifyAccess(context.Background(), "watch.example.com"); !errors.Is(err, ErrCFRateLimited) {
		t.Fatalf("expected ErrCFRateLimited, got %v", err)
	}
	st.statusHook = func(*http.Request) (int, string) {
		return http.StatusServiceUnavailable, `{"success":false,"errors":[]}`
	}
	if _, err := p.VerifyAccess(context.Background(), "watch.example.com"); !errors.Is(err, ErrCFUnavailable) {
		t.Fatalf("expected ErrCFUnavailable, got %v", err)
	}
}

func TestCloudflarePresentCleanUpConcurrentDuplicatesAndSafety(t *testing.T) {
	srv, st := newMockCloudflare(t)
	var transientHits atomic.Int32
	st.statusHook = func(r *http.Request) (int, string) {
		if r.Method == http.MethodPost && transientHits.Add(1) == 1 {
			return http.StatusTooManyRequests, `{"success":false,"errors":[]}`
		}
		return 0, ""
	}

	p, err := NewCloudflareProvider(CloudflareOptions{
		BaseURL:         srv.URL + "/client/v4",
		ZoneID:          testZoneID,
		Token:           testToken,
		AllowedHostname: "watch.example.com",
		RetryBase:       time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Scope rejection for unrelated hostname.
	if err := p.Present(context.Background(), "other.example.com", "tok", "keyauth"); !errors.Is(err, ErrCFChallengeScope) {
		t.Fatalf("expected ErrCFChallengeScope, got %v", err)
	}

	// Concurrent Present + duplicate keyAuth values create distinct records and CleanUp removes ONLY VibeSync records.
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- p.Present(context.Background(), "watch.example.com", "tok", "same-key-auth")
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Present failed: %v", err)
		}
	}
	if transientHits.Load() < 2 {
		t.Fatal("expected 429 retry to execute")
	}

	st.mu.Lock()
	countBeforeCleanup := len(st.records)
	st.mu.Unlock()
	if countBeforeCleanup != 4 {
		t.Fatalf("expected 4 records (A + unrelated TXT + 2 challenge TXTs), got %d", countBeforeCleanup)
	}

	// CleanUp twice removes only the 2 challenge records.
	for i := 0; i < 2; i++ {
		if err := p.CleanUp(context.Background(), "watch.example.com", "tok", "same-key-auth"); err != nil {
			t.Fatalf("CleanUp %d failed: %v", i, err)
		}
	}
	// Fallback cleanup with matching value still MUST preserve unrelated non-VibeSync TXT and A record!
	info := dns01.GetChallengeInfo(context.Background(), "watch.example.com", "same-key-auth")
	st.mu.Lock()
	st.records["other-same-val"] = cfDNSRecord{ID: "other-same-val", Type: "TXT", Name: dns01.UnFqdn(info.EffectiveFQDN), Content: info.Value, Comment: "keep-me"}
	st.mu.Unlock()
	if err := p.CleanUp(context.Background(), "watch.example.com", "tok", "same-key-auth"); err != nil {
		t.Fatalf("fallback CleanUp failed: %v", err)
	}

	st.mu.Lock()
	_, hasA := st.records["a-rec-1"]
	_, hasUserTXT := st.records["user-txt-1"]
	_, hasOtherSame := st.records["other-same-val"]
	finalCount := len(st.records)
	st.mu.Unlock()
	if !hasA || !hasUserTXT || !hasOtherSame || finalCount != 3 {
		t.Fatalf("unrelated records were modified/deleted: hasA=%v hasUserTXT=%v hasOtherSame=%v count=%d", hasA, hasUserTXT, hasOtherSame, finalCount)
	}
}

func TestWaitForPropagationSuccessAndTimeout(t *testing.T) {
	calls := 0
	err := WaitForPropagation(context.Background(), "_acme-challenge.watch.example.com.", "val", func(context.Context, string, string) (bool, error) {
		calls++
		return calls >= 2, nil
	}, 200*time.Millisecond, 5*time.Millisecond)
	if err != nil || calls != 2 {
		t.Fatalf("expected propagation success on 2nd check, got err=%v calls=%d", err, calls)
	}
	err = WaitForPropagation(context.Background(), "_acme-challenge.watch.example.com.", "val", func(context.Context, string, string) (bool, error) {
		return false, errors.New("nxdomain")
	}, 30*time.Millisecond, 5*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected propagation timeout error, got %v", err)
	}
}

func TestCloudflareUpdateARecordAndManagerSync(t *testing.T) {
	srv, st := newMockCloudflare(t)
	p, err := NewCloudflareProvider(CloudflareOptions{
		BaseURL:         srv.URL + "/client/v4",
		ZoneID:          testZoneID,
		Token:           testToken,
		AllowedHostname: "watch.example.com",
		RetryBase:       time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewCloudflareProvider failed: %v", err)
	}
	manualOpts := UpdateARecordOptions{ConfirmPrivateLAN: true}
	createOpts := UpdateARecordOptions{ConfirmPrivateLAN: true, AllowCreate: true}
	autoOpts := UpdateARecordOptions{ConfirmPrivateLAN: true, AutoSync: true}

	// 1. Explicit private-LAN confirmation is mandatory; zero writes without it.
	if _, err := p.UpdateARecord(context.Background(), "watch.example.com", "192.168.1.77", UpdateARecordOptions{}); !errors.Is(err, ErrCFPrivateLANRequired) || st.patchHits != 0 || st.postHits != 0 {
		t.Fatalf("expected ErrCFPrivateLANRequired with zero writes, got %v", err)
	}

	// 2. Unchanged matching private IP -> zero PATCH/POST calls.
	res, err := p.UpdateARecord(context.Background(), "watch.example.com", "192.168.1.42", manualOpts)
	if err != nil || res.Action != "unchanged" || st.patchHits != 0 || st.postHits != 0 {
		t.Fatalf("expected unchanged with zero writes, got res=%+v err=%v patch=%d post=%d", res, err, st.patchHits, st.postHits)
	}

	// 3. Scope & IP safety: reject other hostnames, public IPs, loopback, and IPv6.
	if _, err := p.UpdateARecord(context.Background(), "other.example.com", "192.168.1.99", manualOpts); !errors.Is(err, ErrCFChallengeScope) {
		t.Fatalf("expected ErrCFChallengeScope, got %v", err)
	}
	for _, bad := range []string{"8.8.8.8", "127.0.0.1", "0.0.0.0", "::1", "not-an-ip"} {
		if _, err := p.UpdateARecord(context.Background(), "watch.example.com", bad, manualOpts); err == nil {
			t.Fatalf("expected error for non-private IP %q", bad)
		}
	}

	// 4. Stale private IP + orange-cloud proxied -> PATCH updates IP and turns proxied=false.
	st.mu.Lock()
	rec := st.records["a-rec-1"]
	rec.Proxied = true
	st.records["a-rec-1"] = rec
	st.mu.Unlock()
	res, err = p.UpdateARecord(context.Background(), "watch.example.com", "192.168.1.77", manualOpts)
	if err != nil || res.Action != "updated" || res.Proxied || res.TargetIP != "192.168.1.77" || st.patchHits != 1 {
		t.Fatalf("expected updated DNS-only record, got res=%+v err=%v patch=%d", res, err, st.patchHits)
	}
	st.mu.Lock()
	updatedRec := st.records["a-rec-1"]
	st.mu.Unlock()
	if updatedRec.Content != "192.168.1.77" || updatedRec.Proxied || updatedRec.TTL != 120 {
		t.Fatalf("unexpected patched record state: %+v", updatedRec)
	}

	// 5. Public IP protection: BOTH manual AND automatic sync refuse to overwrite a public IP A record!
	st.mu.Lock()
	updatedRec.Content = "203.0.113.10"
	updatedRec.Proxied = true
	st.records["a-rec-1"] = updatedRec
	st.mu.Unlock()
	vSum, verr := p.VerifyAccess(context.Background(), "watch.example.com")
	if verr != nil || !vSum.HasPublicIP || vSum.HasPrivateIP || !vSum.Proxied {
		t.Fatalf("expected VerifyAccess to classify public IP record, got sum=%+v err=%v", vSum, verr)
	}
	if _, err := p.UpdateARecord(context.Background(), "watch.example.com", "192.168.1.88", manualOpts); !errors.Is(err, ErrCFPublicRecordProtected) || st.patchHits != 1 {
		t.Fatalf("manual update MUST refuse public IP overwrite, got err=%v patch=%d", err, st.patchHits)
	}
	res, err = p.UpdateARecord(context.Background(), "watch.example.com", "192.168.1.88", autoOpts)
	if err != nil || res.Action != "skipped" || st.patchHits != 1 {
		t.Fatalf("expected auto-sync skip for public IP, got res=%+v err=%v patch=%d", res, err, st.patchHits)
	}

	// 6. CNAME and AAAA conflicts are detected by VerifyAccess and refused by UpdateARecord.
	st.mu.Lock()
	updatedRec.Content = "192.168.1.77"
	updatedRec.Proxied = false
	st.records["a-rec-1"] = updatedRec
	st.records["aaaa-1"] = cfDNSRecord{ID: "aaaa-1", Type: "AAAA", Name: "watch.example.com", Content: "2001:db8::1"}
	st.mu.Unlock()
	vSum, verr = p.VerifyAccess(context.Background(), "watch.example.com")
	if verr != nil || !vSum.HasAAAA {
		t.Fatalf("expected VerifyAccess HasAAAA=true, got sum=%+v err=%v", vSum, verr)
	}
	if _, err := p.UpdateARecord(context.Background(), "watch.example.com", "192.168.1.88", manualOpts); !errors.Is(err, ErrCFARecordConflict) || st.patchHits != 1 {
		t.Fatalf("expected ErrCFARecordConflict for AAAA, got err=%v patch=%d", err, st.patchHits)
	}
	st.mu.Lock()
	delete(st.records, "aaaa-1")
	st.records["cname-1"] = cfDNSRecord{ID: "cname-1", Type: "CNAME", Name: "watch.example.com", Content: "remote.example.net"}
	st.mu.Unlock()
	if _, err := p.UpdateARecord(context.Background(), "watch.example.com", "192.168.1.88", manualOpts); !errors.Is(err, ErrCFARecordConflict) || st.patchHits != 1 {
		t.Fatalf("expected ErrCFARecordConflict for CNAME, got err=%v patch=%d", err, st.patchHits)
	}
	st.mu.Lock()
	delete(st.records, "cname-1")
	// 7. Multiple A records -> VerifyAccess MultipleA=true & UpdateARecord returns ErrCFARecordConflict.
	st.records["a-rec-2"] = cfDNSRecord{ID: "a-rec-2", Type: "A", Name: "watch.example.com", Content: "192.168.1.50"}
	st.mu.Unlock()
	vSum, verr = p.VerifyAccess(context.Background(), "watch.example.com")
	if verr != nil || !vSum.MultipleA {
		t.Fatalf("expected VerifyAccess MultipleA=true, got sum=%+v err=%v", vSum, verr)
	}
	if _, err := p.UpdateARecord(context.Background(), "watch.example.com", "192.168.1.88", manualOpts); !errors.Is(err, ErrCFARecordConflict) {
		t.Fatalf("expected ErrCFARecordConflict, got %v", err)
	}

	// 8. Missing A record -> rejected without AllowCreate, skipped in auto-sync, created only with ConfirmPrivateLAN + AllowCreate.
	st.mu.Lock()
	delete(st.records, "a-rec-1")
	delete(st.records, "a-rec-2")
	st.mu.Unlock()
	if _, err := p.UpdateARecord(context.Background(), "watch.example.com", "10.0.0.25", manualOpts); !errors.Is(err, ErrCFARecordMissing) || st.postHits != 0 {
		t.Fatalf("expected ErrCFARecordMissing without AllowCreate, got err=%v post=%d", err, st.postHits)
	}
	res, err = p.UpdateARecord(context.Background(), "watch.example.com", "10.0.0.25", autoOpts)
	if err != nil || res.Action != "skipped" || st.postHits != 0 {
		t.Fatalf("expected auto-sync skip when record missing, got res=%+v err=%v", res, err)
	}
	res, err = p.UpdateARecord(context.Background(), "watch.example.com", "10.0.0.25", createOpts)
	if err != nil || res.Action != "created" || st.postHits != 1 || res.Proxied {
		t.Fatalf("expected created DNS-only A record, got res=%+v err=%v post=%d", res, err, st.postHits)
	}

	// 9. Manager safeguards: default diagnostics-only NEVER auto-writes; multi-NIC never guesses or overwrites a valid active LAN IP!
	localIPs := []string{"192.168.56.1", "10.0.0.25"}
	mgr := Open(Options{
		Dir:        t.TempDir(),
		LocalIPsFn: func() []string { return localIPs },
		CFProviderFactory: func(zoneID, token, hostname string) (*CloudflareProvider, error) {
			return NewCloudflareProvider(CloudflareOptions{
				BaseURL:         srv.URL + "/client/v4",
				ZoneID:          zoneID,
				Token:           token,
				AllowedHostname: hostname,
				RetryBase:       time.Millisecond,
			})
		},
	})
	t.Cleanup(mgr.Close)
	mgr.mu.Lock()
	mgr.cfg.Enabled = true
	mgr.cfg.ProviderMode = ProviderDNS01Cloudflare
	mgr.cfg.Hostname = "watch.example.com"
	mgr.cfg.CloudflareZoneID = testZoneID
	mgr.sec.DNSToken = testToken
	mgr.mu.Unlock()

	// Manual call without ConfirmPrivateLAN rejected.
	if _, err := mgr.SyncARecord(context.Background(), SyncARecordRequest{TargetIP: "10.0.0.25"}); !errors.Is(err, ErrCFPrivateLANRequired) {
		t.Fatalf("expected Manager.SyncARecord to require ConfirmPrivateLAN, got %v", err)
	}
	// Non-local IP rejected even when confirmed.
	if _, err := mgr.SyncARecord(context.Background(), SyncARecordRequest{TargetIP: "192.168.1.222", ConfirmPrivateLAN: true}); err == nil {
		t.Fatal("expected Manager.SyncARecord to reject IP not belonging to this host")
	}
	// Default diagnostics-only mode does NOT auto-write even with mismatch!
	localIPs = []string{"192.168.1.91"}
	patchesBefore := st.patchHits
	mgr.syncARecordIfPrivateMismatch(context.Background())
	if st.patchHits != patchesBefore {
		t.Fatalf("diagnostics-only default must NEVER auto-write DNS, patchHits went %d -> %d", patchesBefore, st.patchHits)
	}
	// Opt into cloudflare-private-lan with MULTIPLE adapters: skips safely instead of guessing!
	mgr.mu.Lock()
	mgr.cfg.DNSSyncMode = DNSSyncModePrivateLAN
	mgr.mu.Unlock()
	localIPs = []string{"192.168.56.1", "192.168.1.91"}
	mgr.syncARecordIfPrivateMismatch(context.Background())
	if st.patchHits != patchesBefore {
		t.Fatalf("multi-NIC auto-sync must NOT guess between adapters, patchHits went %d -> %d", patchesBefore, st.patchHits)
	}
	// Existing record matches one active IP (10.0.0.25) alongside VirtualBox (192.168.56.1): stays untouched!
	localIPs = []string{"192.168.56.1", "10.0.0.25"}
	mgr.syncARecordIfPrivateMismatch(context.Background())
	if st.patchHits != patchesBefore {
		t.Fatalf("auto-sync must NOT overwrite a record matching an active local IP, patchHits went %d -> %d", patchesBefore, st.patchHits)
	}
	// Single active adapter + explicit opt-in cloudflare-private-lan: safely updates stale private IP!
	localIPs = []string{"192.168.1.91"}
	mgr.syncARecordIfPrivateMismatch(context.Background())
	if st.patchHits != patchesBefore+1 {
		t.Fatalf("expected opted-in single-NIC auto-sync to patch stale private IP, patchHits=%d (want %d)", st.patchHits, patchesBefore+1)
	}
	// VerifyCloudflare reports distinct public IP warning & never claims matchesLan prematurely!
	st.mu.Lock()
	for id, r := range st.records {
		if r.Type == "A" {
			r.Content = "203.0.113.55"
			st.records[id] = r
		}
	}
	st.mu.Unlock()
	vr, _ := mgr.VerifyCloudflare(context.Background(), CloudflareVerifyRequest{
		Hostname:         "watch.example.com",
		CloudflareZoneID: testZoneID,
	})
	if !vr.ARecord.HasPublicIP || !strings.Contains(strings.ToLower(vr.DNSWarning), "will not overwrite public") {
		t.Fatalf("expected explicit public IP protection warning in VerifyCloudflare, got %+v", vr)
	}
	// Zone Read must NEVER be hit.
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.zoneListHits != 0 {
		t.Fatalf("Zone Read should never be called, got %d hits", st.zoneListHits)
	}
}
