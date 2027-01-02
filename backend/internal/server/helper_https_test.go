//go:build windows

package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vibesync/internal/compat"
	"vibesync/internal/helper"
	"vibesync/internal/room"
	"vibesync/internal/secure"
)

type stubPortDesktop struct {
	http.Handler
	port int
}

func (s stubPortDesktop) LocalHTTPPort() int { return s.port }

// TestHTTPSHelperProxyZeroMixedContent verifies real TLS/HTTPS browser segment delivery:
//   1. HTTPS guest listener rejects /api/helper/session/* and /api/helper/segment/* (403).
//   2. GET /api/movie/{id}/route/g1/{asset} over HTTPS NEVER emits plain http:// peer URLs
//      (returns direct-host same-origin URL with reason "https-same-origin-host-proxied").
//   3. GET /api/movie/{id}/compat/g1/{asset} over REAL TLS proxies server-side through the
//      isolated Windows Job Object vibesync-helper.exe and returns byte-identical Stage 6 bytes
//      with X-VibeSync-Source: helper-peer and matching X-VibeSync-SHA256.
//   4. Killing the helper worker causes the next REAL HTTPS request to fall back cleanly
//      to direct host (200 OK, X-VibeSync-Source: direct-host, X-VibeSync-Failover: 1).
func TestHTTPSHelperProxyZeroMixedContent(t *testing.T) {
	if strings.TrimSpace(os.Getenv("VIBESYNC_FFMPEG_DIR")) == "" {
		t.Skip("VIBESYNC_FFMPEG_DIR required")
	}
	mkvPath, err := filepath.Abs(filepath.Join("..", "..", "..", ".tools", "avsync", "av-eac3-10s.mkv"))
	if err != nil {
		t.Skip("cannot resolve fixture")
	}
	if _, err := os.Stat(mkvPath); err != nil {
		t.Skip("av-eac3-10s.mkv fixture missing")
	}
	workerBin := filepath.Join(t.TempDir(), "vibesync-helper.exe")
	if out, err := exec.Command("go", "build", "-o", workerBin, "../../cmd/vibesync-helper").CombinedOutput(); err != nil {
		t.Fatalf("build vibesync-helper.exe failed: %v %s", err, out)
	}

	eng := compat.Open()
	if eng == nil {
		t.Fatal("compat.Open() returned nil")
	}
	defer eng.Close()

	// Pick free HTTP + HTTPS ports cleanly.
	httpLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	httpPort := httpLn.Addr().(*net.TCPAddr).Port
	tlsProbe, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		_ = httpLn.Close()
		t.Fatal(err)
	}
	httpsPort := tlsProbe.Addr().(*net.TCPAddr).Port
	_ = tlsProbe.Close()

	const hostName = "watch.vibesync.test"
	pool, certPEM, keyPEM := testCertBundle(t, hostName)
	secMgr := secure.Open(secure.Options{
		Dir:         t.TempDir(),
		CustomRoots: pool,
		LocalIPsFn:  func() []string { return []string{"192.168.1.50"} },
		LookupIPFn:  func(context.Context, string) ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr("192.168.1.50")}, nil },
	})
	defer secMgr.Close()

	store := &room.Store{Compat: eng}
	desk := stubPortDesktop{Handler: http.NotFoundHandler(), port: httpPort}
	handler := NewSecure(store, http.NotFoundHandler(), nil, secMgr, desk)
	secMgr.SetHandler(handler)

	httpSrv := &http.Server{Handler: handler}
	go func() { _ = httpSrv.Serve(httpLn) }()
	defer httpSrv.Close()

	httpBase := "http://" + httpLn.Addr().String()
	cfgBody, _ := json.Marshal(secure.ConfigUpdate{
		Enabled:       true,
		Hostname:      hostName,
		HTTPSPort:     httpsPort,
		ProviderMode:  secure.ProviderManual,
		CertChainPEM:  certPEM,
		PrivateKeyPEM: keyPEM,
	})
	reqCfg, _ := http.NewRequest("POST", httpBase+"/api/secure/config", bytes.NewReader(cfgBody))
	reqCfg.Header.Set("Origin", httpBase)
	reqCfg.Header.Set("Content-Type", "application/json")
	resCfg, err := http.DefaultClient.Do(reqCfg)
	if err != nil {
		t.Fatal(err)
	}
	resCfg.Body.Close()
	if resCfg.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/secure/config failed: %d", resCfg.StatusCode)
	}
	reqTog, _ := http.NewRequest("POST", httpBase+"/api/secure/toggle", strings.NewReader(`{"enabled":true}`))
	reqTog.Header.Set("Origin", httpBase)
	reqTog.Header.Set("Content-Type", "application/json")
	resTog, err := http.DefaultClient.Do(reqTog)
	if err != nil {
		t.Fatal(err)
	}
	resTog.Body.Close()
	if resTog.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/secure/toggle failed: %d", resTog.StatusCode)
	}
	httpsBase := "https://" + net.JoinHostPort(hostName, itoa(httpsPort))
	tlsClient := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: hostName},
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, network, net.JoinHostPort("127.0.0.1", itoa(httpsPort)))
			},
		},
	}

	doHTTP := func(method, path, body string, cookie *http.Cookie) (int, []byte, http.Header, []*http.Cookie) {
		t.Helper()
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req, _ := http.NewRequest(method, httpBase+path, rdr)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", httpBase)
		} else {
			req.Header.Set("Sec-Fetch-Site", "same-origin")
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, b, res.Header, res.Cookies()
	}

	doHTTPS := func(method, path, body string, cookie *http.Cookie) (int, []byte, http.Header, []*http.Cookie) {
		t.Helper()
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req, _ := http.NewRequest(method, httpsBase+path, rdr)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", httpsBase)
		} else {
			req.Header.Set("Sec-Fetch-Site", "same-origin")
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res, err := tlsClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, b, res.Header, res.Cookies()
	}

	st, _, _, cookies := doHTTP("POST", "/api/create", `{"name":"TLSHost","approval":false}`, nil)
	if st != 201 || len(cookies) == 0 {
		t.Fatalf("create failed: %d", st)
	}
	hostCookie := cookies[0]
	hostSub, err := store.Subscribe(hostCookie.Value, true)
	if err != nil {
		t.Fatal(err)
	}
	defer hostSub.Close()
	if err := store.SelectMovie(hostCookie.Value, mkvPath); err != nil {
		t.Fatalf("SelectMovie failed: %v", err)
	}
	hv, _ := hostSub.Snapshot()
	movieID := hv.Movie.ID

	// Admit a helper member + an HTTPS browser guest.
	_, hBody, _, _ := doHTTP("POST", "/api/join", `{"code":"`+hv.Code+`","name":"HelperTLS"}`, nil)
	var hJoined struct{ Token string }
	_ = json.Unmarshal(hBody, &hJoined)
	hSub, err := store.Subscribe(hJoined.Token, false)
	if err != nil {
		t.Fatal(err)
	}
	defer hSub.Close()
	hvHelper, _ := hSub.Snapshot()

	_, gBody, _, _ := doHTTPS("POST", "/api/join", `{"code":"`+hv.Code+`","name":"HTTPSViewer"}`, nil)
	var gJoined struct{ Token string }
	_ = json.Unmarshal(gBody, &gJoined)
	gSub, err := store.Subscribe(gJoined.Token, false)
	if err != nil {
		t.Fatal(err)
	}
	defer gSub.Close()

	// Authenticate HTTPS guest media cookie over TLS!
	msCode, msBody, _, msCookies := doHTTPS("POST", "/api/media-session", `{"token":"`+gJoined.Token+`"}`, nil)
	if msCode != 200 || len(msCookies) == 0 {
		t.Fatalf("HTTPS media-session failed: %d %s", msCode, msBody)
	}
	var ms struct{ Viewer string }
	_ = json.Unmarshal(msBody, &ms)
	mediaCookie := msCookies[0]

	// Helper endpoints MUST be blocked over TLS!
	if code, _, _, _ := doHTTPS("POST", "/api/helper/session/register", `{}`, nil); code != 403 {
		t.Fatalf("HTTPS helper register must return 403, got %d", code)
	}
	if code, _, _, _ := doHTTPS("GET", "/api/helper/segment/"+movieID+"/g1/seg-00001.m4s", "", nil); code != 403 {
		t.Fatalf("HTTPS helper segment must return 403, got %d", code)
	}

	// Wait for first Stage 6 segment.
	var cat helper.SegmentCatalog
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = store.OpenCompatManifest(ctx, hostCookie.Value, movieID, "g1", "index.m3u8", "")
		cancel()
		c, b, _, _ := doHTTP("GET", "/api/helper/catalog", "", hostCookie)
		if c == 200 {
			_ = json.Unmarshal(b, &cat)
			if len(cat.Segments) > 0 {
				break
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	if len(cat.Segments) == 0 {
		t.Fatal("timed out waiting for Stage 6 segment")
	}
	asset := cat.Segments[0].AssetName

	// Baseline direct-host bytes over HTTPS.
	baseCode, baseBytes, baseHdr, _ := doHTTPS("GET", "/api/movie/"+movieID+"/compat/g1/"+asset+"?viewer="+ms.Viewer, "", mediaCookie)
	if baseCode != 200 || baseHdr.Get("X-VibeSync-Source") != "direct-host" || len(baseBytes) == 0 {
		t.Fatalf("HTTPS baseline failed: %d src=%q", baseCode, baseHdr.Get("X-VibeSync-Source"))
	}
	sum := sha256.Sum256(baseBytes)
	baseSHA := hex.EncodeToString(sum[:])

	// Register helper & attach real Job Object worker; enable System A.
	if _, err := store.RegisterHelperSession(hJoined.Token, helper.SessionRegisterRequest{
		Client: helper.ClientDescriptor{
			ID: hvHelper.Self, Platform: helper.PlatformWindows, Runtime: helper.RuntimeNative,
			ProtocolVersion: helper.ProtocolVersion, SystemAConsent: true,
		},
	}); err != nil {
		t.Fatal(err)
	}
	w, err := helper.SpawnManagedWorker(context.Background(), workerBin, helper.SystemACaps(), 16)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AttachHelperWorker(hostCookie.Value, hvHelper.Self, w); err != nil {
		_ = w.Close()
		t.Fatal(err)
	}
	if code, _, _, _ := doHTTP("POST", "/api/admin", `{"action":"system-a","enabled":true}`, hostCookie); code != 204 {
		t.Fatalf("enable system-a failed: %d", code)
	}

	// Route endpoint over HTTPS MUST stay same-origin (no plain http:// peer URL!).
	rtCode, rtBody, _, _ := doHTTPS("GET", "/api/movie/"+movieID+"/route/g1/"+asset+"?viewer="+ms.Viewer, "", mediaCookie)
	if rtCode != 200 {
		t.Fatalf("HTTPS route failed: %d %s", rtCode, rtBody)
	}
	var dec helper.SegmentRouteDecision
	_ = json.Unmarshal(rtBody, &dec)
	if dec.Source != helper.SourceDirectHost || strings.HasPrefix(dec.URL, "http://") || dec.Reason != "https-same-origin-host-proxied" {
		t.Fatalf("unexpected HTTPS route decision: %+v", dec)
	}

	// REAL HTTPS compat playback request genuinely serves through helper-peer over TLS!
	hCode, hBytes, hHdr, _ := doHTTPS("GET", "/api/movie/"+movieID+"/compat/g1/"+asset+"?viewer="+ms.Viewer, "", mediaCookie)
	if hCode != 200 || hHdr.Get("X-VibeSync-Source") != "helper-peer" || hHdr.Get("X-VibeSync-Helper") != hvHelper.Self || hHdr.Get("X-VibeSync-SHA256") != baseSHA || !bytes.Equal(hBytes, baseBytes) {
		t.Fatalf("HTTPS helper proxy mismatch: code=%d src=%q helper=%q sha=%q want=%q len=%d/%d",
			hCode, hHdr.Get("X-VibeSync-Source"), hHdr.Get("X-VibeSync-Helper"), hHdr.Get("X-VibeSync-SHA256"), baseSHA, len(hBytes), len(baseBytes))
	}

	// Kill helper worker -> next REAL HTTPS request fails over cleanly to direct host!
	if proc, perr := os.FindProcess(w.PID()); perr == nil {
		_ = proc.Kill()
	}
	time.Sleep(150 * time.Millisecond)
	foCode, foBytes, foHdr, _ := doHTTPS("GET", "/api/movie/"+movieID+"/compat/g1/"+asset+"?viewer="+ms.Viewer, "", mediaCookie)
	if foCode != 200 || foHdr.Get("X-VibeSync-Source") != "direct-host" || foHdr.Get("X-VibeSync-Failover") != "1" || !bytes.Equal(foBytes, baseBytes) {
		t.Fatalf("HTTPS crash failover mismatch: code=%d src=%q fo=%q", foCode, foHdr.Get("X-VibeSync-Source"), foHdr.Get("X-VibeSync-Failover"))
	}
	t.Logf("HTTPS_HELPER_PROXY_PASS bytes=%d sha=%s tlsHostProxied=true crashFailover=true", len(hBytes), baseSHA[:12])
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [16]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
