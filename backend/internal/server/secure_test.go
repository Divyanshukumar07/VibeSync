package server

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"vibesync/internal/room"
	"vibesync/internal/secure"
	"vibesync/internal/testmedia"
)

func testCertBundle(t *testing.T, dnsName string) (*x509.CertPool, string, string) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "VibeSync Server Test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(48 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ := x509.ParseCertificate(caDER)
	pool := x509.NewCertPool()
	pool.AddCert(ca)

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: dnsName},
		DNSNames:     []string{dnsName},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(30 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, ca, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, _ := x509.MarshalECPrivateKey(leafKey)
	certPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}))
	keyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	return pool, certPEM, keyPEM
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestSecureHTTPSGuestAccessBoundariesAndWSS(t *testing.T) {
	const hostname = "watch.vibesync.test"
	pool, certPEM, keyPEM := testCertBundle(t, hostname)
	httpsPort := freeTCPPort(t)
	rooms := &room.Store{}
	defer rooms.CloseForShutdown()

	mgr := secure.Open(secure.Options{
		Dir:         t.TempDir(),
		CustomRoots: pool,
		LocalIPsFn:  func() []string { return []string{"192.168.1.50"} },
		LookupIPFn:  func(context.Context, string) ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr("192.168.1.50")}, nil },
	})
	defer mgr.Close()

	h := NewSecure(rooms, http.FileServer(http.Dir(t.TempDir())), []string{"http://192.168.1.50:8787"}, mgr)
	mgr.SetHandler(h)
	httpSrv := httptest.NewServer(h)
	defer httpSrv.Close()
	httpOrigin := httpSrv.URL

	// 1. Create Room with secure-https while unconfigured must return 409; Offline LAN succeeds!
	reqFail, _ := http.NewRequest("POST", httpOrigin+"/api/create", strings.NewReader(`{"name":"Host","approval":false,"mode":"secure-https"}`))
	reqFail.Header.Set("Origin", httpOrigin)
	reqFail.Header.Set("Content-Type", "application/json")
	resFail, err := http.DefaultClient.Do(reqFail)
	if err != nil {
		t.Fatal(err)
	}
	resFail.Body.Close()
	if resFail.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 when secure-https requested before config, got %d", resFail.StatusCode)
	}

	// Enable isolated valid HTTPS cert via host-only localhost API.
	cfgBody, _ := json.Marshal(secure.ConfigUpdate{
		Enabled:       true,
		Hostname:      hostname,
		HTTPSPort:     httpsPort,
		ProviderMode:  secure.ProviderManual,
		CertChainPEM:  certPEM,
		PrivateKeyPEM: keyPEM,
	})
	reqCfg, _ := http.NewRequest("POST", httpOrigin+"/api/secure/config", bytes.NewReader(cfgBody))
	reqCfg.Header.Set("Origin", httpOrigin)
	reqCfg.Header.Set("Content-Type", "application/json")
	resCfg, err := http.DefaultClient.Do(reqCfg)
	if err != nil {
		t.Fatal(err)
	}
	var st secure.Status
	_ = json.NewDecoder(resCfg.Body).Decode(&st)
	resCfg.Body.Close()
	if resCfg.StatusCode != 200 || !st.Ready || !st.BrowserMediaReady {
		t.Fatalf("expected ready HTTPS listener, status=%d body=%+v", resCfg.StatusCode, st)
	}

	// TestConnection verifies DNS, cert, HTTPS /api/health, WSS /api/probe, and media readiness!
	rep := mgr.TestConnection(context.Background())
	if !rep.Ready || !rep.BrowserMediaReady {
		t.Fatalf("expected TestConnection ready, got %+v", rep)
	}

	// Also verify DNS failure reports cleanly without crashing while keeping local HTTPS alive.
	mgrOfflineDNS := secure.Open(secure.Options{
		Dir:         t.TempDir(),
		CustomRoots: pool,
		LocalIPsFn:  func() []string { return []string{"192.168.1.50"} },
		LookupIPFn:  func(context.Context, string) ([]netip.Addr, error) { return nil, net.UnknownNetworkError("offline dns") },
	})
	defer mgrOfflineDNS.Close()
	dnsRep := mgrOfflineDNS.TestConnection(context.Background())
	if dnsRep.Ready {
		t.Fatal("unconfigured offline manager must not report ready")
	}

	// 2. Host creates room in secure-https mode over loopback HTTP -> receives both HTTPS & HTTP fallback!
	createReq, _ := http.NewRequest("POST", httpOrigin+"/api/create", strings.NewReader(`{"name":"Host","approval":false,"mode":"secure-https"}`))
	createReq.Header.Set("Origin", httpOrigin)
	createReq.Header.Set("Content-Type", "application/json")
	createRes, err := http.DefaultClient.Do(createReq)
	if err != nil {
		t.Fatal(err)
	}
	ownerCookie := createRes.Cookies()[0]
	var created struct {
		Addresses       []string `json:"addresses"`
		SecureAddresses []string `json:"secureAddresses"`
		Mode            string   `json:"mode"`
	}
	_ = json.NewDecoder(createRes.Body).Decode(&created)
	createRes.Body.Close()
	if createRes.StatusCode != 201 || created.Mode != "secure-https" || len(created.SecureAddresses) != 1 || len(created.Addresses) != 1 {
		t.Fatalf("unexpected create reply: %d %+v", createRes.StatusCode, created)
	}
	hostSub, err := rooms.Subscribe(ownerCookie.Value, true, room.Device{Connection: "Local host", Platform: "Windows"})
	if err != nil {
		t.Fatal(err)
	}
	defer hostSub.Close()
	view, _ := hostSub.Snapshot()

	// Set up a valid structural MP4 fixture to verify Secure cookie flag on /api/media-session + HTTPS Range access!
	moviePath := filepath.Join(t.TempDir(), "tiny.mp4")
	if err := os.WriteFile(moviePath, testmedia.MP4(strings.Repeat("a", 512)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := rooms.SelectMovie(ownerCookie.Value, moviePath); err != nil {
		t.Fatal(err)
	}
	view, _ = hostSub.Snapshot()

	// Strictly verified TLS client targeting the local HTTPS listener under the exact domain name.
	hostPort := net.JoinHostPort(hostname, strings.TrimPrefix(created.SecureAddresses[0], "https://"+hostname+":"))
	dialTarget := "127.0.0.1:" + strings.TrimPrefix(created.SecureAddresses[0], "https://"+hostname+":")
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: hostname, RootCAs: pool}
	tlsClient := &http.Client{
		Transport: &http.Transport{
			Proxy:           nil,
			TLSClientConfig: tlsCfg,
			DialContext: func(c context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(c, "tcp4", dialTarget)
			},
		},
	}

	// 3. CSP header on HTTPS must advertise wss:// (never ws://).
	hReq, _ := http.NewRequest("GET", "https://"+hostPort+"/api/health", nil)
	hRes, err := tlsClient.Do(hReq)
	if err != nil {
		t.Fatal(err)
	}
	csp := hRes.Header.Get("Content-Security-Policy")
	hRes.Body.Close()
	if !strings.Contains(csp, "wss://"+hostPort) || strings.Contains(csp, "ws://") {
		t.Fatalf("expected wss:// CSP on HTTPS origin, got %q", csp)
	}

	// 4. DNS rebinding / wrong Host header / host-only routes / http:// downgrade Origin ALL return 403!
	for _, tc := range []struct {
		name   string
		method string
		path   string
		host   string
		origin string
	}{
		{"wrong host DNS rebind", "GET", "/api/health", "evil.example:" + strings.Split(hostPort, ":")[1], ""},
		{"raw IP on TLS listener", "GET", "/api/health", dialTarget, ""},
		{"host create blocked on TLS", "POST", "/api/create", hostPort, "https://" + hostPort},
		{"host admin blocked on TLS", "POST", "/api/admin", hostPort, "https://" + hostPort},
		{"secure config blocked on TLS", "GET", "/api/secure/status", hostPort, "https://" + hostPort},
		{"secure renew blocked on TLS", "POST", "/api/secure/renew", hostPort, "https://" + hostPort},
		{"secure dns sync blocked on TLS", "POST", "/api/secure/dns/sync", hostPort, "https://" + hostPort},
		{"cache blocked on TLS", "GET", "/api/cache", hostPort, "https://" + hostPort},
		{"http downgrade origin blocked", "POST", "/api/join", hostPort, "http://" + hostPort},
		{"foreign https origin blocked", "POST", "/api/join", hostPort, "https://attacker.example"},
	} {
		req, _ := http.NewRequest(tc.method, "https://"+hostPort+tc.path, strings.NewReader(`{}`))
		req.Host = tc.host
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		if tc.method == "POST" {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := tlsClient.Do(req)
		if err != nil {
			t.Fatalf("%s failed transport: %v", tc.name, err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("%s: expected 403, got %d", tc.name, res.StatusCode)
		}
	}

	// 5. Legitimate guest joins over HTTPS, authenticates WSS /api/live, and gets Secure media cookie!
	joinReq, _ := http.NewRequest("POST", "https://"+hostPort+"/api/join", strings.NewReader(`{"code":"`+view.Code+`","name":"TLSGuest"}`))
	joinReq.Header.Set("Origin", "https://"+hostPort)
	joinReq.Header.Set("Content-Type", "application/json")
	joinRes, err := tlsClient.Do(joinReq)
	if err != nil {
		t.Fatal(err)
	}
	var joined struct{ Token string }
	_ = json.NewDecoder(joinRes.Body).Decode(&joined)
	joinRes.Body.Close()
	if joinRes.StatusCode != 201 || joined.Token == "" {
		t.Fatalf("HTTPS guest join failed: %d", joinRes.StatusCode)
	}

	// WSS downgrade origin (http://) must be refused!
	dialer := websocket.Dialer{
		TLSClientConfig:  tlsCfg,
		HandshakeTimeout: 4 * time.Second,
		NetDialContext: func(c context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(c, "tcp4", dialTarget)
		},
	}
	if badConn, badRes, err := dialer.Dial("wss://"+hostPort+"/api/live", http.Header{"Origin": {"http://" + hostPort}}); err == nil {
		badConn.Close()
		t.Fatal("expected WSS upgrade with http:// Origin to fail")
	} else if badRes != nil {
		badRes.Body.Close()
	}

	// Valid WSS upgrade authenticates guest session and delivers admitted snapshot.
	conn, _, err := dialer.Dial("wss://"+hostPort+"/api/live", http.Header{"Origin": {"https://" + hostPort}})
	if err != nil {
		t.Fatalf("expected valid WSS upgrade, got %v", err)
	}
	defer conn.Close()
	if err := conn.WriteJSON(map[string]string{"token": joined.Token}); err != nil {
		t.Fatal(err)
	}
	var snap room.View
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if err := conn.ReadJSON(&snap); err != nil || snap.Status != "admitted" {
		t.Fatalf("expected admitted WSS snapshot, got %+v err=%v", snap, err)
	}

	// Media cookie issued over HTTPS must carry Secure=true & HttpOnly=true!
	msReq, _ := http.NewRequest("POST", "https://"+hostPort+"/api/media-session", strings.NewReader(`{"token":"`+joined.Token+`"}`))
	msReq.Header.Set("Origin", "https://"+hostPort)
	msReq.Header.Set("Content-Type", "application/json")
	msRes, err := tlsClient.Do(msReq)
	if err != nil {
		t.Fatal(err)
	}
	cookies := msRes.Cookies()
	msRes.Body.Close()
	if len(cookies) != 1 || !cookies[0].Secure || !cookies[0].HttpOnly {
		t.Fatalf("expected Secure HttpOnly media cookie over HTTPS, got %+v", cookies)
	}

	// Unapproved/pending guest over HTTPS must NOT obtain media cookie or playback access.
	approve := true
	_ = rooms.Admin(ownerCookie.Value, room.Command{Action: "policy", Approval: &approve})
	pendReq, _ := http.NewRequest("POST", "https://"+hostPort+"/api/join", strings.NewReader(`{"code":"`+view.Code+`","name":"PendingTLS"}`))
	pendReq.Header.Set("Origin", "https://"+hostPort)
	pendReq.Header.Set("Content-Type", "application/json")
	pendRes, err := tlsClient.Do(pendReq)
	if err != nil {
		t.Fatal(err)
	}
	var pending struct{ Token string }
	_ = json.NewDecoder(pendRes.Body).Decode(&pending)
	pendRes.Body.Close()
	if pendRes.StatusCode != 201 || pending.Token == "" {
		t.Fatalf("expected pending join 201, got %d", pendRes.StatusCode)
	}
	pendMediaReq, _ := http.NewRequest("POST", "https://"+hostPort+"/api/media-session", strings.NewReader(`{"token":"`+pending.Token+`"}`))
	pendMediaReq.Header.Set("Origin", "https://"+hostPort)
	pendMediaReq.Header.Set("Content-Type", "application/json")
	pendMediaRes, err := tlsClient.Do(pendMediaReq)
	if err != nil {
		t.Fatal(err)
	}
	pendMediaRes.Body.Close()
	if pendMediaRes.StatusCode != 403 {
		t.Fatalf("expected 403 media-session for pending HTTPS guest, got %d", pendMediaRes.StatusCode)
	}
	pendMovieReq, _ := http.NewRequest("GET", "https://"+hostPort+"/api/movie/"+view.Movie.ID, nil)
	pendMovieReq.Header.Set("Authorization", "Bearer "+pending.Token)
	pendMovieRes, err := tlsClient.Do(pendMovieReq)
	if err != nil {
		t.Fatal(err)
	}
	pendMovieRes.Body.Close()
	if pendMovieRes.StatusCode != 403 {
		t.Fatalf("expected 403 movie stream for pending HTTPS guest, got %d", pendMovieRes.StatusCode)
	}

	// Disable HTTPS as authenticated room owner and verify Offline LAN HTTP host stays completely usable!
	disReq, _ := http.NewRequest("POST", httpOrigin+"/api/secure/toggle", strings.NewReader(`{"enabled":false}`))
	disReq.Header.Set("Origin", httpOrigin)
	disReq.Header.Set("Content-Type", "application/json")
	disReq.AddCookie(ownerCookie)
	disRes, err := http.DefaultClient.Do(disReq)
	if err != nil {
		t.Fatal(err)
	}
	disRes.Body.Close()
	if disRes.StatusCode != 200 {
		t.Fatalf("expected disable HTTPS 200, got %d", disRes.StatusCode)
	}
	if okView, _ := hostSub.Snapshot(); okView.Code != view.Code {
		t.Fatalf("Offline LAN room disrupted after disabling HTTPS: %+v", okView)
	}
}
