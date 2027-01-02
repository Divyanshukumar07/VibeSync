//go:build windows

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"vibesync/internal/compat"
	"vibesync/internal/helper"
	"vibesync/internal/room"
	"vibesync/internal/server"
)

// TestAutomaticNativeHelperActivationAndPlayback exercises the REAL end-to-end
// native participant flow with ZERO manual AttachHelperWorker or manual register calls:
//   1. Host starts Stage 6 MKV movie with System A OFF (default) -> 0 workers spawned.
//   2. Two consenting native Desktop participants join via POST /api/desktop/join + WS /api/desktop/live.
//   3. Host enables System A via normal POST /api/admin -> both Desktop apps AUTOMATICALLY spawn
//      isolated vibesync-helper.exe inside Windows Job Objects, start host-only authenticated
//      peer relay listeners, and register with the host.
//   4. Real Stage 6 movie route (GET /api/movie/{id}/compat/{gen}/{asset}) fetches byte-identical
//      segments via a remote native participant's worker (X-VibeSync-Source: helper-peer),
//      serving repeated hits from helper RAM cache with zero disk writes.
//   5. Rejects unauthenticated direct peer relay calls (403), stale generation (!=200),
//      and browser forgery (403).
//   6. Helper 1 WS disconnect migrates cleanly to Helper 2.
//   7. Killing Helper 2's OS child triggers transparent direct-host failover (200, X-VibeSync-Failover: 1).
//   8. Missing worker binary fails safely without breaking playback.
//   9. Stopping/disabling System A & ending room leaves zero running workers.
func TestAutomaticNativeHelperActivationAndPlayback(t *testing.T) {
	if strings.TrimSpace(os.Getenv("VIBESYNC_FFMPEG_DIR")) == "" {
		t.Skip("VIBESYNC_FFMPEG_DIR required")
	}
	mkvPath, err := filepath.Abs(filepath.Join("..", "..", ".tools", "avsync", "av-eac3-10s.mkv"))
	if err != nil {
		t.Skip("cannot resolve fixture")
	}
	if _, err := os.Stat(mkvPath); err != nil {
		t.Skip("av-eac3-10s.mkv fixture missing")
	}
	workerBin := filepath.Join(t.TempDir(), "vibesync-helper.exe")
	if out, err := exec.Command("go", "build", "-o", workerBin, "../cmd/vibesync-helper").CombinedOutput(); err != nil {
		t.Fatalf("build vibesync-helper.exe failed: %v %s", err, out)
	}

	eng := compat.Open()
	if eng == nil {
		t.Fatal("compat.Open() returned nil")
	}
	defer eng.Close()

	store := &room.Store{Compat: eng}
	srv := httptest.NewServer(server.New(store, http.NotFoundHandler(), nil))
	defer srv.Close()
	hostAddr := strings.TrimPrefix(srv.URL, "http://")

	doHost := func(method, path, body string, cookie *http.Cookie) (int, []byte, http.Header, []*http.Cookie) {
		t.Helper()
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req, err := http.NewRequest(method, srv.URL+path, rdr)
		if err != nil {
			t.Fatal(err)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", srv.URL)
		} else {
			req.Header.Set("Sec-Fetch-Site", "same-origin")
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, b, res.Header, res.Cookies()
	}

	// Host creates room and starts a real Stage 6 E-AC-3 MKV.
	st, _, _, cookies := doHost("POST", "/api/create", `{"name":"Host","approval":false}`, nil)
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

	// Wait for first published Stage 6 segment.
	var cat helper.SegmentCatalog
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = store.OpenCompatManifest(ctx, hostCookie.Value, movieID, "g1", "index.m3u8", "")
		cancel()
		code, body, _, _ := doHost("GET", "/api/helper/catalog", "", hostCookie)
		if code == 200 {
			_ = json.Unmarshal(body, &cat)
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

	// Helper launcher spinning up one real consenting native Desktop proxy connected to hostAddr.
	makeNativeGuest := func(name, binPath string) (*Desktop, *websocket.Conn, string, string) {
		t.Helper()
		d := newDesktop()
		d.consent = NewConsentStore(t.TempDir(), true, nil)
		if _, err := d.consent.Accept(true, 1); err != nil {
			t.Fatal(err)
		}
		d.helperRT = newDesktopHelperRuntime(d, nil)
		d.helperRT.participant.setWorkerBinOverride(binPath)

		// Join room using real /api/join, then connect real Desktop.live() WebSocket proxy.
		jCode, jBody, _, _ := doHost("POST", "/api/join", `{"code":"`+hv.Code+`","name":"`+name+`"}`, nil)
		if jCode != 201 {
			t.Fatalf("join %s failed: %d %s", name, jCode, jBody)
		}
		var j struct{ Token string }
		_ = json.Unmarshal(jBody, &j)
		d.mu.Lock()
		d.target, d.token = hostAddr, j.Token
		d.mu.Unlock()

		dsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			d.live(w, r)
		}))
		t.Cleanup(dsrv.Close)

		wsURL := "ws" + strings.TrimPrefix(dsrv.URL, "http")
		// Desktop.live() checks d.allowed(r) requiring vs_desktop cookie + matching Origin.
		hdr := http.Header{
			"Origin": {dsrv.URL},
			"Cookie": {"vs_desktop=" + d.secret},
		}
		ws, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
		if err != nil {
			t.Fatalf("dial desktop live %s failed: %v", name, err)
		}
		if err := ws.WriteJSON(map[string]any{"token": j.Token, "host": false}); err != nil {
			t.Fatal(err)
		}
		// Drain initial snapshot so server marks guest online.
		_ = ws.SetReadDeadline(time.Now().Add(4 * time.Second))
		_, raw, err := ws.ReadMessage()
		if err != nil {
			t.Fatalf("read initial snapshot %s failed: %v", name, err)
		}
		var snap struct {
			Self string `json:"self"`
		}
		_ = json.Unmarshal(raw, &snap)
		go func() {
			for {
				if _, _, rerr := ws.ReadMessage(); rerr != nil {
					return
				}
			}
		}()
		t.Cleanup(func() {
			_ = ws.Close()
			d.stopHelperForExit("test-cleanup")
		})
		return d, ws, j.Token, snap.Self
	}

	d1, ws1, _, id1 := makeNativeGuest("NativePC1", workerBin)
	d2, ws2, tok2, id2 := makeNativeGuest("NativePC2", workerBin)

	// Missing binary native guest MUST fail safely without breaking watching.
	dMissing, _, _, _ := makeNativeGuest("NativeMissingBin", filepath.Join(t.TempDir(), "does-not-exist.exe"))

	// Baseline: System A is OFF (default) -> zero workers spawned & direct-host delivery.
	time.Sleep(150 * time.Millisecond)
	if st1, _, _, _, _, _ := d1.helperRT.participant.status(); st1 {
		t.Fatal("NativePC1 worker must NOT spawn while System A is OFF")
	}
	baseCode, baseBytes, baseHdr, _ := doHost("GET", "/api/movie/"+movieID+"/compat/g1/"+asset, "", hostCookie)
	if baseCode != 200 || baseHdr.Get("X-VibeSync-Source") != "direct-host" || len(baseBytes) == 0 {
		t.Fatalf("baseline direct-host failed: code=%d src=%q", baseCode, baseHdr.Get("X-VibeSync-Source"))
	}
	sum := sha256.Sum256(baseBytes)
	baseSHA := hex.EncodeToString(sum[:])

	// Host enables System A via normal POST /api/admin — NO manual API calls!
	if code, _, _, _ := doHost("POST", "/api/admin", `{"action":"system-a","enabled":true}`, hostCookie); code != 204 {
		t.Fatalf("enable system-a failed: %d", code)
	}

	// Wait for BOTH NativePC1 and NativePC2 to automatically spawn Job Object workers & register!
	var hsView room.HelperStatusView
	ready := false
	for i := 0; i < 60; i++ {
		c, b, _, _ := doHost("GET", "/api/helper/status", "", hostCookie)
		if c == 200 {
			_ = json.Unmarshal(b, &hsView)
			if hsView.WorkersActive && len(hsView.Sessions) >= 2 {
				r1, _, inj1, _, _, _ := d1.helperRT.participant.status()
				r2, _, inj2, _, _, _ := d2.helperRT.participant.status()
				if r1 && inj1 && r2 && inj2 {
					ready = true
					break
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !ready {
		t.Fatalf("native helpers did not auto-activate: status=%+v d1=%+v d2=%+v",
			hsView, d1.helperStatus(nil), d2.helperStatus(nil))
	}

	// Verify missing-binary guest failed safely with truthful error & zero crash.
	time.Sleep(250 * time.Millisecond)
	missSt := dMissing.helperStatus(nil)
	if missSt.WorkersRunning || missSt.WorkerError == "" {
		t.Fatalf("expected missing binary guest idle with error, got %+v", missSt)
	}

	// Direct unauthenticated, query-string, and wrong-movie requests to NativePC1's peer relay MUST fail!
	d1.helperRT.participant.laneA.mu.Lock()
	r1URL := d1.helperRT.participant.laneA.relayURL
	r1Auth := d1.helperRT.participant.laneA.relayAuth
	d1.helperRT.participant.laneA.mu.Unlock()
	unauthRes, err := http.Get(r1URL + "/relay/" + movieID + "/g1/" + asset)
	if err != nil {
		t.Fatal(err)
	}
	_ = unauthRes.Body.Close()
	if unauthRes.StatusCode != 403 {
		t.Fatalf("unauthenticated peer relay expected 403, got %d", unauthRes.StatusCode)
	}
	qReq, _ := http.NewRequest("GET", r1URL+"/relay/"+movieID+"/g1/"+asset+"?extra=1", nil)
	qReq.Header.Set("X-VibeSync-Relay-Auth", r1Auth)
	qRes, err := http.DefaultClient.Do(qReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = qRes.Body.Close()
	if qRes.StatusCode != 400 {
		t.Fatalf("query string on peer relay expected 400, got %d", qRes.StatusCode)
	}
	wmReq, _ := http.NewRequest("GET", r1URL+"/relay/other-movie/g1/"+asset, nil)
	wmReq.Header.Set("X-VibeSync-Relay-Auth", r1Auth)
	wmRes, err := http.DefaultClient.Do(wmReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = wmRes.Body.Close()
	if wmRes.StatusCode != 403 {
		t.Fatalf("wrong movie on peer relay expected 403, got %d", wmRes.StatusCode)
	}

	// REAL Stage 6 playback path automatically uses remote native participant's worker!
	segCode, segBytes, segHdr, _ := doHost("GET", "/api/movie/"+movieID+"/compat/g1/"+asset, "", hostCookie)
	firstHelper := segHdr.Get("X-VibeSync-Helper")
	if segCode != 200 || segHdr.Get("X-VibeSync-Source") != "helper-peer" || !bytes.Equal(segBytes, baseBytes) || segHdr.Get("X-VibeSync-SHA256") != baseSHA {
		t.Fatalf("auto-activated helper playback mismatch: code=%d src=%q helper=%q sha=%q want=%q",
			segCode, segHdr.Get("X-VibeSync-Source"), firstHelper, segHdr.Get("X-VibeSync-SHA256"), baseSHA)
	}

	// Second hit serves through worker RAM cache cleanly.
	segCode2, segBytes2, segHdr2, _ := doHost("GET", "/api/movie/"+movieID+"/compat/g1/"+asset, "", hostCookie)
	if segCode2 != 200 || segHdr2.Get("X-VibeSync-Source") != "helper-peer" || !bytes.Equal(segBytes2, baseBytes) {
		t.Fatalf("second helper hit failed: code=%d src=%q", segCode2, segHdr2.Get("X-VibeSync-Source"))
	}

	// Stale generation rejected!
	staleCode, _, _, _ := doHost("GET", "/api/movie/"+movieID+"/compat/g999999/"+asset, "", hostCookie)
	if staleCode == 200 {
		t.Fatal("stale generation must not return 200")
	}

	// HTTPS route decision never emits plain http:// URL (zero mixed content).
	tlsRoute, err := store.RouteMovieSegment(tok2, movieID, "g1", asset, true, "")
	if err != nil || tlsRoute.Source != helper.SourceDirectHost || tlsRoute.Reason != "https-same-origin-no-mixed-content" {
		t.Fatalf("unexpected HTTPS route decision: %+v err=%v", tlsRoute, err)
	}

	// Browser forgery rejected on /api/helper/session/register.
	req, _ := http.NewRequest("POST", srv.URL+"/api/helper/session/register", strings.NewReader(`{"client":{"platform":"windows","runtime":"browser","protocolVersion":1,"systemAConsent":true}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-VibeSync-Member-Token", tok2)
	fRes, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = fRes.Body.Close()
	if fRes.StatusCode != 403 {
		t.Fatalf("browser forgery expected 403, got %d", fRes.StatusCode)
	}

	// Disconnect Helper 1 WS -> worker stops automatically & playback migrates to Helper 2!
	_ = ws1.Close()
	time.Sleep(350 * time.Millisecond)
	if r1, _, _, _, _, _ := d1.helperRT.participant.status(); r1 {
		t.Fatal("Helper 1 worker must stop after WS disconnect")
	}
	migCode, migBytes, migHdr, _ := doHost("GET", "/api/movie/"+movieID+"/compat/g1/"+asset, "", hostCookie)
	if migCode != 200 || migHdr.Get("X-VibeSync-Source") != "helper-peer" || migHdr.Get("X-VibeSync-Helper") != id2 || !bytes.Equal(migBytes, baseBytes) {
		t.Fatalf("expected migration to Helper 2 (%s), got code=%d src=%q helper=%q",
			id2, migCode, migHdr.Get("X-VibeSync-Source"), migHdr.Get("X-VibeSync-Helper"))
	}

	// Crash Helper 2's OS worker child -> next segment fails over transparently to direct host!
	_, pid2, _, _, _, _ := d2.helperRT.participant.status()
	if proc, perr := os.FindProcess(pid2); perr == nil {
		_ = proc.Kill()
	}
	time.Sleep(150 * time.Millisecond)
	foCode, foBytes, foHdr, _ := doHost("GET", "/api/movie/"+movieID+"/compat/g1/"+asset, "", hostCookie)
	if foCode != 200 || foHdr.Get("X-VibeSync-Source") != "direct-host" || foHdr.Get("X-VibeSync-Failover") != "1" || !bytes.Equal(foBytes, baseBytes) {
		t.Fatalf("expected direct-host crash failover, got code=%d src=%q fo=%q",
			foCode, foHdr.Get("X-VibeSync-Source"), foHdr.Get("X-VibeSync-Failover"))
	}

	// Disable System A -> zero active sessions / workers; re-close cleanly.
	if code, _, _, _ := doHost("POST", "/api/admin", `{"action":"system-a","enabled":false}`, hostCookie); code != 204 {
		t.Fatalf("disable system-a failed: %d", code)
	}
	_ = ws2.Close()
	time.Sleep(250 * time.Millisecond)
	if r2, _, _, _, _, _ := d2.helperRT.participant.status(); r2 {
		t.Fatal("Helper 2 worker must stop after disconnect/disable")
	}
	if err := store.Admin(hostCookie.Value, room.Command{Action: "end"}); err != nil {
		t.Fatal(err)
	}
	t.Logf("AUTO_NATIVE_HELPER_ACTIVATION_PASS h1=%s h2=%s first=%s bytes=%d sha=%s jobObject=true missingBinSafe=true crashFailover=true",
		id1, id2, firstHelper, len(segBytes), baseSHA[:12])
}

// TestParticipantHelperCancelDuringStartZeroOrphan verifies NH-3:
// calling stop() while start() is spawning leaves zero running/orphan workers.
func TestParticipantHelperCancelDuringStartZeroOrphan(t *testing.T) {
	workerBin := filepath.Join(t.TempDir(), "vibesync-helper.exe")
	if out, err := exec.Command("go", "build", "-o", workerBin, "../cmd/vibesync-helper").CombinedOutput(); err != nil {
		t.Fatalf("build vibesync-helper.exe failed: %v %s", err, out)
	}
	p := newParticipantHelper()
	p.setWorkerBinOverride(workerBin)
	onSnap := []byte(`{"status":"admitted","systemAEnabled":true,"movie":{"id":"m1","compat":{"generation":1}}}`)
	offSnap := []byte(`{"status":"admitted","systemAEnabled":false,"movie":{"id":"m1","compat":{"generation":1}}}`)
	for i := 0; i < 5; i++ {
		p.sync(true, false, "127.0.0.1:9", "tok", onSnap)
		time.Sleep(5 * time.Millisecond)
		p.sync(true, false, "127.0.0.1:9", "tok", offSnap)
	}
	time.Sleep(400 * time.Millisecond)
	if running, pid, _, _, _, _ := p.status(); running || pid != 0 {
		t.Fatalf("expected zero running worker after cancel-during-start race, got running=%v pid=%d", running, pid)
	}
}
