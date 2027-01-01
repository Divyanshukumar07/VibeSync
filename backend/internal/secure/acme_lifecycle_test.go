package secure

import (
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-acme/lego/v5/challenge/dns01"
	"github.com/gorilla/websocket"
)

// Minimal local RFC 8555 ACME test server (never hits production Let's Encrypt).
type mockACMEServer struct {
	srv            *httptest.Server
	ca             *x509.Certificate
	caKey          *ecdsa.PrivateKey
	mu             sync.Mutex
	failAuthz      bool
	orderDelay     time.Duration
	certExpiryDays int
	acctCount      atomic.Int32
	orderCount     atomic.Int32
	expectedTXT    string
	cfState        *mockCFState
}

func startMockACME(t *testing.T, ca *x509.Certificate, caKey *ecdsa.PrivateKey, cfState *mockCFState) *mockACMEServer {
	t.Helper()
	m := &mockACMEServer{ca: ca, caKey: caKey, certExpiryDays: 90, cfState: cfState}
	mux := http.NewServeMux()
	mux.HandleFunc("/directory", func(w http.ResponseWriter, r *http.Request) {
		base := "https://" + r.Host
		_ = json.NewEncoder(w).Encode(map[string]any{
			"newNonce":   base + "/new-nonce",
			"newAccount": base + "/new-acct",
			"newOrder":   base + "/new-order",
		})
	})
	mux.HandleFunc("/new-nonce", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Replay-Nonce", fmtNonce(time.Now().UnixNano()))
		w.WriteHeader(http.StatusOK)
	})
	decodeJWS := func(r *http.Request) []byte {
		var env struct {
			Payload string `json:"payload"`
		}
		_ = json.NewDecoder(r.Body).Decode(&env)
		if env.Payload == "" {
			return nil
		}
		b, _ := base64.RawURLEncoding.DecodeString(env.Payload)
		return b
	}
	mux.HandleFunc("/new-acct", func(w http.ResponseWriter, r *http.Request) {
		n := m.acctCount.Add(1)
		w.Header().Set("Replay-Nonce", fmtNonce(time.Now().UnixNano()))
		w.Header().Set("Location", "https://"+r.Host+"/acct/"+fmtNonce(int64(n)))
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "valid"})
	})
	var csrPEM string
	mux.HandleFunc("/new-order", func(w http.ResponseWriter, r *http.Request) {
		_ = decodeJWS(r)
		m.mu.Lock()
		d := m.orderDelay
		m.mu.Unlock()
		if d > 0 {
			time.Sleep(d)
		}
		ordID := m.orderCount.Add(1)
		w.Header().Set("Replay-Nonce", fmtNonce(time.Now().UnixNano()))
		w.Header().Set("Location", "https://"+r.Host+"/order/"+fmtNonce(int64(ordID)))
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":         "pending",
			"identifiers":    []map[string]string{{"type": "dns", "value": "watch.example.com"}},
			"authorizations": []string{"https://" + r.Host + "/authz/1"},
			"finalize":       "https://" + r.Host + "/finalize/1",
		})
	})
	mux.HandleFunc("/authz/1", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Replay-Nonce", fmtNonce(time.Now().UnixNano()))
		status := "pending"
		chStatus := "pending"
		m.mu.Lock()
		if m.expectedTXT == "validated" {
			status = "valid"
			chStatus = "valid"
		} else if m.failAuthz {
			status = "invalid"
			chStatus = "invalid"
		}
		m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":     status,
			"identifier": map[string]string{"type": "dns", "value": "watch.example.com"},
			"challenges": []map[string]any{{
				"type":   "dns-01",
				"status": chStatus,
				"url":    "https://" + r.Host + "/chall/1",
				"token":  "acme-challenge-token-123",
			}},
		})
	})
	mux.HandleFunc("/chall/1", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Replay-Nonce", fmtNonce(time.Now().UnixNano()))
		m.mu.Lock()
		fail := m.failAuthz
		if !fail {
			m.expectedTXT = "validated"
		}
		m.mu.Unlock()
		st := "valid"
		if fail {
			st = "invalid"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type":   "dns-01",
			"status": st,
			"url":    "https://" + r.Host + "/chall/1",
			"token":  "acme-challenge-token-123",
		})
	})
	mux.HandleFunc("/finalize/1", func(w http.ResponseWriter, r *http.Request) {
		payload := decodeJWS(r)
		var req struct {
			CSR string `json:"csr"`
		}
		_ = json.Unmarshal(payload, &req)
		csrPEM = req.CSR
		w.Header().Set("Replay-Nonce", fmtNonce(time.Now().UnixNano()))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":      "valid",
			"certificate": "https://" + r.Host + "/cert/" + fmtNonce(int64(m.orderCount.Load())),
		})
	})
	mux.HandleFunc("/order/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Replay-Nonce", fmtNonce(time.Now().UnixNano()))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":      "valid",
			"certificate": "https://" + r.Host + "/cert/" + fmtNonce(int64(m.orderCount.Load())),
		})
	})
	mux.HandleFunc("/cert/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Replay-Nonce", fmtNonce(time.Now().UnixNano()))
		w.Header().Set("Content-Type", "application/pem-certificate-chain")
		csrDER, err := base64.RawURLEncoding.DecodeString(csrPEM)
		if err != nil {
			http.Error(w, "bad csr", 400)
			return
		}
		csr, err := x509.ParseCertificateRequest(csrDER)
		if err != nil {
			http.Error(w, "bad csr parse", 400)
			return
		}
		m.mu.Lock()
		expDays := m.certExpiryDays
		m.expectedTXT = ""
		m.mu.Unlock()
		now := time.Now()
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(int64(m.orderCount.Load() + 10)),
			Subject:      csr.Subject,
			DNSNames:     csr.DNSNames,
			NotBefore:    now.Add(-time.Hour),
			NotAfter:     now.Add(time.Duration(expDays) * 24 * time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature,
			ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, m.ca, csr.PublicKey, m.caKey)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		leafPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
		caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: m.ca.Raw})
		_, _ = w.Write(append(leafPEM, caPEM...))
	})
	m.srv = httptest.NewTLSServer(mux)
	t.Cleanup(m.srv.Close)
	return m
}

func fmtNonce(n int64) string { return base64.RawURLEncoding.EncodeToString([]byte(time.Unix(0, n).Format("150405.000000000"))) }

func TestLegoACMEProvisionRenewHotSwapSchedulerAndPersistence(t *testing.T) {
	ca, caKey, pool, _ := makeTestCA(t)
	cfSrv, cfState := newMockCloudflare(t)
	acmeSrv := startMockACME(t, ca, caKey, cfState)

	// Disable live public DNS recursive/authoritative checks in local unit test (watch.example.com is synthetic).
	adapter := NewLegoACMEAdapter(LegoOptions{
		DirectoryURL: acmeSrv.srv.URL + "/directory",
		HTTPClient:   acmeSrv.srv.Client(),
		DNSOptions: []dns01.ChallengeOption{
			dns01.DisableAuthoritativeNssPropagationRequirement(),
			dns01.DisableRecursiveNSsPropagationRequirement(),
			dns01.PropagationWait(5*time.Millisecond, true),
		},
	})

	dir := t.TempDir()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	factory := func(zoneID, token, hostname string) (*CloudflareProvider, error) {
		return NewCloudflareProvider(CloudflareOptions{
			BaseURL: cfSrv.URL + "/client/v4", ZoneID: zoneID, Token: token, AllowedHostname: hostname, RetryBase: time.Millisecond,
		})
	}
	mgr := Open(Options{
		Dir:                  dir,
		CustomRoots:          pool,
		ACMEIssuer:           adapter,
		CFProviderFactory:    factory,
		RenewalCheckInterval: 40 * time.Millisecond,
		RenewalBackoffBase:   15 * time.Millisecond,
		RenewalBackoffMax:    60 * time.Millisecond,
		LocalIPsFn:           func() []string { return []string{"192.168.1.42"} },
		LookupIPFn:           func(context.Context, string) ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr("192.168.1.42")}, nil },
	})
	mgr.SetHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"service": "VibeSync", "status": "ok"})
	}))

	// Initial provision (staging flag persisted cleanly) issues real CA-signed cert through lego/v5 + CloudflareProvider!
	st, err := mgr.ProvisionAndEnableHTTPS(context.Background(), ProvisionRequest{
		Hostname:         "watch.example.com",
		HTTPSPort:        port,
		CloudflareZoneID: testZoneID,
		DNSToken:         testToken,
		ACMEEmail:        "owner@example.com",
		ACMEStaging:      true,
	})
	if err != nil {
		t.Fatalf("ProvisionAndEnableHTTPS failed: %v (status=%+v)", err, st)
	}
	if !st.Ready || !st.HasACMEAccount || !st.HasDNSToken || st.Renewal.NextRenewalAt == 0 || st.CloudflareZoneID != testZoneID {
		t.Fatalf("unexpected provisioned status: %+v", st)
	}
	if acmeSrv.acctCount.Load() != 1 {
		t.Fatalf("expected exactly 1 ACME account registration, got %d", acmeSrv.acctCount.Load())
	}
	// Verify TXT record was created AND cleaned up while preserving A + unrelated TXT.
	cfState.mu.Lock()
	posts, dels, recCount := cfState.postHits, cfState.deleteHits, len(cfState.records)
	cfState.mu.Unlock()
	if posts != 1 || dels != 1 || recCount != 2 {
		t.Fatalf("expected 1 TXT create + 1 cleanup leaving 2 records, got posts=%d dels=%d count=%d", posts, dels, recCount)
	}

	// Read active TLS serial over live listener before renewal.
	serialBefore := fetchTLSSerial(t, port, "watch.example.com", pool)

	// Renewal failure (authz invalid) preserves old valid cert and keeps HTTPS running!
	acmeSrv.mu.Lock()
	acmeSrv.failAuthz = true
	acmeSrv.mu.Unlock()
	if _, err := mgr.AttemptRenewal(context.Background()); err == nil {
		t.Fatal("expected renewal failure when authz invalid")
	}
	if got := fetchTLSSerial(t, port, "watch.example.com", pool); got != serialBefore {
		t.Fatalf("failed renewal replaced active TLS cert: %s -> %s", serialBefore, got)
	}

	// Revoked Cloudflare token sets TokenInvalid warning while keeping HTTPS active!
	cfState.statusHook = func(*http.Request) (int, string) {
		return http.StatusUnauthorized, `{"success":false,"errors":[{"code":9109,"message":"Invalid token"}]}`
	}
	if _, err := mgr.ProvisionAndEnableHTTPS(context.Background(), ProvisionRequest{
		Hostname: "watch.example.com", HTTPSPort: port, CloudflareZoneID: testZoneID, DNSToken: "bad-tok-xyz", ACMEStaging: true,
	}); !errors.Is(err, ErrCFAuthInvalid) || strings.Contains(err.Error(), "bad-tok-xyz") {
		t.Fatalf("expected redacted ErrCFAuthInvalid, got %v", err)
	}
	if !mgr.Status().TokenInvalid {
		t.Fatal("expected TokenInvalid=true after 401")
	}
	cfState.statusHook = nil
	acmeSrv.mu.Lock()
	acmeSrv.failAuthz = false
	acmeSrv.certExpiryDays = 120
	acmeSrv.mu.Unlock()

	// Successful renewal swaps TLS cert atomically in-place without restarting listener or re-registering account!
	stRenewed, err := mgr.AttemptRenewal(context.Background())
	if err != nil || stRenewed.Renewal.LastResult != "renewed" || stRenewed.TokenInvalid {
		t.Fatalf("expected clean renewal, got st=%+v err=%v", stRenewed, err)
	}
	if acmeSrv.acctCount.Load() != 1 {
		t.Fatalf("expected ACME account reuse on renewal, got %d registrations", acmeSrv.acctCount.Load())
	}
	serialAfter := fetchTLSSerial(t, port, "watch.example.com", pool)
	if serialAfter == serialBefore {
		t.Fatal("expected live TLS listener to serve renewed certificate serial after atomic swap")
	}

	// Shareable profile excludes all credentials.
	profJSON, _ := json.Marshal(mgr.ExportProfile())
	if strings.Contains(string(profJSON), testToken) || strings.Contains(string(profJSON), "PRIVATE KEY") {
		t.Fatal("shareable profile leaked secrets")
	}

	// Encrypted Argon2id backup includes ACME account key + DNS token with explicit consent.
	bak, err := mgr.ExportBackup("super-strong-passphrase-2027", true)
	if err != nil {
		t.Fatal(err)
	}
	bakRaw, _ := json.Marshal(bak)
	_, _, preview, err := DecryptEncryptedBackup(bakRaw, "super-strong-passphrase-2027")
	if err != nil || !preview.HasACMEAccount || !preview.HasDNSToken || !preview.HasPrivateKey {
		t.Fatalf("backup missing expected secrets: preview=%+v err=%v", preview, err)
	}

	// Restart persistence: reopening reloads saved DPAPI secrets & config without re-issuing on startup!
	ordersBeforeRestart := acmeSrv.orderCount.Load()
	mgr.Close()

	mgr2 := Open(Options{
		Dir:                  dir,
		CustomRoots:          pool,
		ACMEIssuer:           adapter,
		CFProviderFactory:    factory,
		RenewalCheckInterval: 40 * time.Millisecond,
		LocalIPsFn:           func() []string { return []string{"192.168.1.42"} },
		LookupIPFn:           func(context.Context, string) ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr("192.168.1.42")}, nil },
	})
	defer mgr2.Close()
	st2 := mgr2.Status()
	if !st2.HasACMEAccount || !st2.HasDNSToken || !st2.HasCertificate || st2.CloudflareZoneID != testZoneID || st2.ACMEEmail != "owner@example.com" {
		t.Fatalf("restart did not restore DPAPI-protected ACME/CF state: %+v", st2)
	}
	if acmeSrv.orderCount.Load() != ordersBeforeRestart {
		t.Fatal("startup unexpectedly requested a new certificate")
	}

	// Scheduler test: when cert is inside 30-day window, background scheduler renews automatically!
	mgr2.mu.Lock()
	mgr2.cfg.Enabled = true
	mgr2.lastCert.DaysUntilExpiry = 10
	mgr2.mu.Unlock()
	ordersBeforeSched := acmeSrv.orderCount.Load()
	mgr2.StartRenewalScheduler()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && acmeSrv.orderCount.Load() == ordersBeforeSched {
		time.Sleep(25 * time.Millisecond)
	}
	if acmeSrv.orderCount.Load() <= ordersBeforeSched {
		t.Fatal("background renewal scheduler did not renew expiring certificate")
	}
}

func fetchTLSSerial(t *testing.T, port int, host string, roots *x509.CertPool) string {
	t.Helper()
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 2 * time.Second}, "tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), &tls.Config{
		ServerName: host,
		RootCAs:    roots,
	})
	if err != nil {
		t.Fatalf("TLS dial failed: %v", err)
	}
	defer conn.Close()
	return conn.ConnectionState().PeerCertificates[0].SerialNumber.String()
}

func TestConcurrentRenewalsAndLiveWebSocketHotSwap(t *testing.T) {
	ca, caKey, pool, _ := makeTestCA(t)
	cfSrv, _ := newMockCloudflare(t)
	acmeSrv := startMockACME(t, ca, caKey, nil)
	acmeSrv.orderDelay = 120 * time.Millisecond

	adapter := NewLegoACMEAdapter(LegoOptions{
		DirectoryURL: acmeSrv.srv.URL + "/directory",
		HTTPClient:   acmeSrv.srv.Client(),
		DNSOptions: []dns01.ChallengeOption{
			dns01.DisableAuthoritativeNssPropagationRequirement(),
			dns01.DisableRecursiveNSsPropagationRequirement(),
			dns01.PropagationWait(5*time.Millisecond, true),
		},
	})
	dir := t.TempDir()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	factory := func(zoneID, token, hostname string) (*CloudflareProvider, error) {
		return NewCloudflareProvider(CloudflareOptions{
			BaseURL: cfSrv.URL + "/client/v4", ZoneID: zoneID, Token: token, AllowedHostname: hostname, RetryBase: time.Millisecond,
		})
	}
	mgr := Open(Options{
		Dir:               dir,
		CustomRoots:       pool,
		ACMEIssuer:        adapter,
		CFProviderFactory: factory,
		LocalIPsFn:        func() []string { return []string{"192.168.1.42"} },
		LookupIPFn:        func(context.Context, string) ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr("192.168.1.42")}, nil },
	})
	defer mgr.Close()

	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	mgr.SetHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ws" {
			c, uerr := upgrader.Upgrade(w, r, nil)
			if uerr != nil {
				return
			}
			defer c.Close()
			for {
				mt, msg, rerr := c.ReadMessage()
				if rerr != nil {
					return
				}
				if werr := c.WriteMessage(mt, msg); werr != nil {
					return
				}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"service": "VibeSync", "status": "ok"})
	}))

	if _, err := mgr.ProvisionAndEnableHTTPS(context.Background(), ProvisionRequest{
		Hostname: "watch.example.com", HTTPSPort: port, CloudflareZoneID: testZoneID, DNSToken: testToken, ACMEEmail: "owner@example.com", ACMEStaging: true,
	}); err != nil {
		t.Fatalf("initial provision failed: %v", err)
	}
	serialBefore := fetchTLSSerial(t, port, "watch.example.com", pool)

	// Open a live TLS WebSocket session BEFORE certificate renewal / hot-swap.
	dialer := websocket.Dialer{
		TLSClientConfig: &tls.Config{ServerName: "watch.example.com", RootCAs: pool},
		NetDialContext: func(c context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(c, "tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		},
	}
	wsURL := "wss://watch.example.com:" + strconv.Itoa(port) + "/ws"
	conn, _, err := dialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("live WS dial failed: %v", err)
	}
	defer conn.Close()
	if err := conn.WriteMessage(websocket.TextMessage, []byte("before-swap")); err != nil {
		t.Fatal(err)
	}
	if _, got, err := conn.ReadMessage(); err != nil || string(got) != "before-swap" {
		t.Fatalf("WS echo before swap failed: %q %v", got, err)
	}

	// Launch 4 concurrent renewals: exactly 1 must proceed and 3 must be rejected as busy.
	ordersBefore := acmeSrv.orderCount.Load()
	var wg sync.WaitGroup
	var okCount, busyCount, otherErrCount atomic.Int32
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, rerr := mgr.AttemptRenewal(context.Background())
			switch {
			case rerr == nil:
				okCount.Add(1)
			case strings.Contains(rerr.Error(), "already running"):
				busyCount.Add(1)
			default:
				otherErrCount.Add(1)
				t.Errorf("unexpected concurrent renewal error: %v", rerr)
			}
		}()
	}
	wg.Wait()
	if okCount.Load() != 1 || busyCount.Load() != 3 || otherErrCount.Load() != 0 {
		t.Fatalf("expected 1 ok / 3 busy / 0 other, got ok=%d busy=%d other=%d", okCount.Load(), busyCount.Load(), otherErrCount.Load())
	}
	if gotOrders := acmeSrv.orderCount.Load() - ordersBefore; gotOrders != 1 {
		t.Fatalf("expected exactly 1 ACME order under concurrency, got %d", gotOrders)
	}

	// Live WebSocket opened BEFORE the swap MUST still work without dropping!
	if err := conn.WriteMessage(websocket.TextMessage, []byte("after-swap")); err != nil {
		t.Fatalf("WS write after swap failed (connection dropped): %v", err)
	}
	if _, got, err := conn.ReadMessage(); err != nil || string(got) != "after-swap" {
		t.Fatalf("WS echo after swap failed: %q %v", got, err)
	}

	// New TLS connection MUST immediately receive the newly renewed certificate serial.
	serialAfter := fetchTLSSerial(t, port, "watch.example.com", pool)
	if serialAfter == serialBefore {
		t.Fatal("expected new TLS connection to present renewed certificate after hot-swap")
	}

	// Persisted config & DPAPI secrets must remain valid after concurrent renewal attempts.
	reloadedCfg, err := loadConfigFile(dir)
	if err != nil || !reloadedCfg.Enabled || reloadedCfg.CloudflareZoneID != testZoneID {
		t.Fatalf("config corrupted after concurrent renewals: cfg=%+v err=%v", reloadedCfg, err)
	}
	reloadedSec, err := loadSecretsFile(dir)
	if err != nil || reloadedSec.DNSToken != testToken || reloadedSec.ACMEAccountKeyPEM == "" || reloadedSec.PrivateKeyPEM == "" {
		t.Fatalf("secrets corrupted after concurrent renewals: err=%v", err)
	}
}
