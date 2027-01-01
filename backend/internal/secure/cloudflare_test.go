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
