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

// TestRealSystemBMovieRelayExecution verifies genuine System B task execution
// through the existing vibesync-helper.exe + Desktop.live() architecture:
//   - FR-048: Native desktop participant receives proposal and sends systemb-respond
//     (Accept) through Desktop.live() proxy; zero separate helper app or restart.
//   - FR-053: Participant withdraws through Desktop.live() and keeps watching while
//     its worker shuts down cleanly.
//   - FR-171: Zero worker runs before explicit Accept; Accept starts worker even with
//     System A OFF; Withdraw stops it cleanly.
//   - FR-174: Independent accepted System B caps (40% CPU / 2,048 MiB RAM / 80 Mbps)
//     are applied directly on the real Job Object child (exceeding System A ceilings!).
//   - FR-179: Turning System A ON then OFF leaves the accepted System B worker running
//     and serving X-VibeSync-Source: system-b-helper.
//   - Security: Host-only actions (systemb-propose, system-a) sent through Desktop.live()
//     are dropped and never forwarded.
func TestRealSystemBMovieRelayExecution(t *testing.T) {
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
		req, _ := http.NewRequest(method, srv.URL+path, rdr)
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

	st, _, _, cookies := doHost("POST", "/api/create", `{"name":"HostB","approval":false}`, nil)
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
		t.Fatal(err)
	}
	hv, _ := hostSub.Snapshot()
	movieID := hv.Movie.ID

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

	makeNative := func(name string) (*Desktop, *websocket.Conn, string) {
		t.Helper()
		d := newDesktop()
		d.consent = NewConsentStore(t.TempDir(), true, nil)
		if _, err := d.consent.Accept(true, 1); err != nil {
			t.Fatal(err)
		}
		d.helperRT = newDesktopHelperRuntime(d, nil)
		d.helperRT.participant.setWorkerBinOverride(workerBin)

		_, jBody, _, _ := doHost("POST", "/api/join", `{"code":"`+hv.Code+`","name":"`+name+`"}`, nil)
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
		hdr := http.Header{"Origin": {dsrv.URL}, "Cookie": {"vs_desktop=" + d.secret}}
		ws, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
		if err != nil {
			t.Fatal(err)
		}
		if err := ws.WriteJSON(map[string]any{"token": j.Token, "host": false}); err != nil {
			t.Fatal(err)
		}
		_ = ws.SetReadDeadline(time.Now().Add(4 * time.Second))
		_, raw, err := ws.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		_ = ws.SetReadDeadline(time.Time{})
		var snap struct{ Self string }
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
		return d, ws, snap.Self
	}

	d1, ws1, id1 := makeNative("SysB1")
	d2, ws2, id2 := makeNative("SysB2")

	// Baseline direct-host bytes with System A OFF.
	baseCode, baseBytes, baseHdr, _ := doHost("GET", "/api/movie/"+movieID+"/compat/g1/"+asset, "", hostCookie)
	if baseCode != 200 || baseHdr.Get("X-VibeSync-Source") != "direct-host" {
		t.Fatalf("baseline failed: %d src=%q", baseCode, baseHdr.Get("X-VibeSync-Source"))
	}
	sum := sha256.Sum256(baseBytes)
	baseSHA := hex.EncodeToString(sum[:])

	// Security check: desktop guest sending host-only system-a / systemb-propose is silently dropped!
	_ = ws1.WriteJSON(map[string]any{"action": "system-a", "enabled": true})
	time.Sleep(150 * time.Millisecond)
	if store.SystemAEnabled() {
		t.Fatal("desktop proxy MUST NOT forward host-only system-a command")
	}

	// Host proposes independent System B caps exceeding System A (40% CPU / 2,048 MiB / 80 Mbps).
	commit := helper.SystemBCommitment{
		MaxCPUPercent: 40,
		MaxRAMBytes:   2 * 1024 * 1024 * 1024,
		MaxUploadMbps: 80,
	}
	tk1, err := hostSub.ProposeSystemB(id1, []helper.ServiceScope{helper.ScopeFullMovieRelay}, commit)
	if err != nil {
		t.Fatal(err)
	}
	tk2, err := hostSub.ProposeSystemB(id2, []helper.ServiceScope{helper.ScopePartialMovieRelay}, commit)
	if err != nil {
		t.Fatal(err)
	}

	// Before explicit Accept: ZERO workers spawned!
	time.Sleep(200 * time.Millisecond)
	if r1, _, _, _, _, _ := d1.helperRT.participant.status(); r1 {
		t.Fatal("System B worker MUST NOT start before explicit acceptance")
	}

	// FR-048: B1 explicitly Accepts through Desktop.live() proxy while System A is STILL OFF!
	accept := true
	if err := ws1.WriteJSON(map[string]any{"action": "systemb-respond", "taskId": tk1.ID, "accept": accept, "requestId": "acc-1"}); err != nil {
		t.Fatal(err)
	}

	// Wait for B1 to auto-spawn vibesync-helper.exe with REAL independent 40%/2GiB/80Mbps caps!
	ready := false
	for i := 0; i < 60; i++ {
		r1, _, inj1, sysBMode, caps, _ := d1.helperRT.participant.status()
		if r1 && inj1 && sysBMode && caps.MaxCPUPercent == 40 && caps.MaxRAMBytes == commit.MaxRAMBytes && caps.MaxUploadMbps == 80 {
			hv2, _ := hostSub.Snapshot()
			if hv2.SystemB != nil && hv2.SystemB.SystemBWorkersRunning {
				ready = true
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !ready {
		hv2, _ := hostSub.Snapshot()
		r1, pid1, inj1, sysBMode, caps, lerr := d1.helperRT.participant.status()
		t.Fatalf("System B worker on B1 did not auto-start: r1=%v pid=%d inj=%v sysB=%v caps=%+v err=%q hostSB=%+v", r1, pid1, inj1, sysBMode, caps, lerr, hv2.SystemB)
	}

	// Real Stage 6 playback path uses B1's System B worker even while System A is OFF!
	code1, body1, hdr1, _ := doHost("GET", "/api/movie/"+movieID+"/compat/g1/"+asset, "", hostCookie)
	if code1 != 200 || hdr1.Get("X-VibeSync-Source") != "system-b-helper" || hdr1.Get("X-VibeSync-Helper") != id1 || hdr1.Get("X-VibeSync-SHA256") != baseSHA || !bytes.Equal(body1, baseBytes) {
		t.Fatalf("System B playback mismatch: code=%d src=%q helper=%q sha=%q want=%q",
			code1, hdr1.Get("X-VibeSync-Source"), hdr1.Get("X-VibeSync-Helper"), hdr1.Get("X-VibeSync-SHA256"), baseSHA)
	}

	// FR-179 / Concurrent Dual-Process OS Isolation:
	// Turn System A ON alongside B1's accepted System B task -> TWO separate vibesync-helper.exe
	// children with distinct PIDs and Job Object caps (A=20%/1024MiB/50Mbps, B=40%/2048MiB/80Mbps)!
	on, off := true, false
	if err := hostSub.ApplySystemA(&on); err != nil {
		t.Fatal(err)
	}
	var pidA1, pidB1 int
	dualReady := false
	for i := 0; i < 60; i++ {
		rA, pA, injA, cA, _ := d1.helperRT.participant.laneA.status()
		rB, pB, injB, cB, _ := d1.helperRT.participant.laneB.status()
		if rA && injA && rB && injB && pA != pB &&
			cA.MaxCPUPercent == 20 && cA.MaxRAMBytes == helper.SystemAMaxRAMBytes && cA.MaxUploadMbps == 50 &&
			cB.MaxCPUPercent == 40 && cB.MaxRAMBytes == commit.MaxRAMBytes && cB.MaxUploadMbps == 80 {
			pidA1, pidB1 = pA, pB
			dualReady = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !dualReady {
		rA, pA, injA, cA, eA := d1.helperRT.participant.laneA.status()
		rB, pB, injB, cB, eB := d1.helperRT.participant.laneB.status()
		t.Fatalf("expected two isolated Job Object workers on B1: A=(%v pid=%d job=%v caps=%+v err=%q) B=(%v pid=%d job=%v caps=%+v err=%q)",
			rA, pA, injA, cA, eA, rB, pB, injB, cB, eB)
	}

	// Adversarial cap clamping & unauthorized System B lane registration check:
	d2.mu.Lock()
	tok2 := d2.token
	d2.mu.Unlock()
	if _, err := store.RegisterHelperSession(tok2, helper.SessionRegisterRequest{
		Client: helper.ClientDescriptor{Platform: helper.PlatformWindows, Runtime: helper.RuntimeNative, ProtocolVersion: helper.ProtocolVersion, SystemAConsent: true},
		Lane:   helper.LaneSystemB,
	}); err == nil {
		t.Fatal("unaccepted member MUST be denied registering lane=system-b")
	}
	clamped, cerr := store.RegisterHelperSession(tok2, helper.SessionRegisterRequest{
		Client:        helper.ClientDescriptor{Platform: helper.PlatformWindows, Runtime: helper.RuntimeNative, ProtocolVersion: helper.ProtocolVersion, SystemAConsent: true},
		Lane:          helper.LaneSystemA,
		MaxCPUPercent: 90,
		MaxRAMBytes:   8 << 30,
		MaxUploadMbps: 500,
	})
	if cerr != nil || clamped.SystemACaps.MaxCPUPercent != 20 || clamped.SystemACaps.MaxRAMBytes != helper.SystemAMaxRAMBytes || clamped.SystemACaps.MaxUploadMbps != 50 {
		t.Fatalf("System A MUST clamp to fixed caps and never borrow System B limits: got=%+v err=%v", clamped.SystemACaps, cerr)
	}

	// Turn System A OFF -> laneA stops, laneB keeps running with EXACT SAME PID (zero interruption)!
	if err := hostSub.ApplySystemA(&off); err != nil {
		t.Fatal(err)
	}
	stoppedA := false
	for i := 0; i < 40; i++ {
		if rA, _, _, _, _ := d1.helperRT.participant.laneA.status(); !rA {
			stoppedA = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !stoppedA {
		t.Fatal("laneA must stop when System A turns OFF")
	}
	if rB, pB, _, _, _ := d1.helperRT.participant.laneB.status(); !rB || pB != pidB1 {
		t.Fatalf("turning System A OFF MUST NOT interrupt laneB (want pid=%d, got running=%v pid=%d)", pidB1, rB, pB)
	}
	codeStill, bodyStill, hdrStill, _ := doHost("GET", "/api/movie/"+movieID+"/compat/g1/"+asset, "", hostCookie)
	if codeStill != 200 || hdrStill.Get("X-VibeSync-Source") != "system-b-helper" || !bytes.Equal(bodyStill, baseBytes) {
		t.Fatalf("System B must keep serving after System A OFF: code=%d src=%q", codeStill, hdrStill.Get("X-VibeSync-Source"))
	}

	// Re-enable System A briefly to verify reverse invariant: withdrawing System B MUST NOT stop laneA!
	if err := hostSub.ApplySystemA(&on); err != nil {
		t.Fatal(err)
	}
	var pidA2 int
	for i := 0; i < 60; i++ {
		if rA, pA, injA, _, _ := d1.helperRT.participant.laneA.status(); rA && injA {
			pidA2 = pA
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if pidA2 == 0 {
		t.Fatal("laneA did not restart when System A re-enabled")
	}
	_ = pidA1

	// B2 also accepts via Desktop.live(); then B1 withdraws -> B1 stops cleanly, B2 serves next!
	if err := ws2.WriteJSON(map[string]any{"action": "systemb-respond", "taskId": tk2.ID, "accept": accept, "requestId": "acc-2"}); err != nil {
		t.Fatal(err)
	}
	readyB2 := false
	for i := 0; i < 60; i++ {
		if r2, _, _, sysB2, _, _ := d2.helperRT.participant.status(); r2 && sysB2 {
			readyB2 = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !readyB2 {
		r2, pid2, inj2, sysB2, caps2, err2 := d2.helperRT.participant.status()
		hvB2, _ := hostSub.Snapshot()
		t.Fatalf("B2 System B worker did not start: r2=%v pid=%d inj=%v sysB=%v caps=%+v err=%q hostSB=%+v", r2, pid2, inj2, sysB2, caps2, err2, hvB2.SystemB)
	}
	if err := ws1.WriteJSON(map[string]any{"action": "systemb-withdraw", "taskId": tk1.ID, "requestId": "wd-1"}); err != nil {
		t.Fatal(err)
	}
	stoppedB1 := false
	for i := 0; i < 40; i++ {
		if rB, _, _, _, _ := d1.helperRT.participant.laneB.status(); !rB {
			stoppedB1 = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !stoppedB1 {
		t.Fatal("B1 laneB worker must stop cleanly after System B withdrawal")
	}
	// Withdrawing System B MUST NOT interrupt B1's running System A worker (exact same PID)!
	if rA, pA, _, _, _ := d1.helperRT.participant.laneA.status(); !rA || pA != pidA2 {
		t.Fatalf("withdrawing System B MUST NOT interrupt laneA (want pid=%d, got running=%v pid=%d)", pidA2, rA, pA)
	}
	if err := hostSub.ApplySystemA(&off); err != nil {
		t.Fatal(err)
	}
	time.Sleep(250 * time.Millisecond)
	code2, body2, hdr2, _ := doHost("GET", "/api/movie/"+movieID+"/compat/g1/"+asset, "", hostCookie)
	if code2 != 200 || hdr2.Get("X-VibeSync-Source") != "system-b-helper" || hdr2.Get("X-VibeSync-Helper") != id2 || !bytes.Equal(body2, baseBytes) {
		t.Fatalf("expected failover to B2 (%s), got code=%d src=%q helper=%q", id2, code2, hdr2.Get("X-VibeSync-Source"), hdr2.Get("X-VibeSync-Helper"))
	}

	// B2 withdraws -> zero workers running & clean direct-host fallback (200 OK).
	if err := ws2.WriteJSON(map[string]any{"action": "systemb-withdraw", "taskId": tk2.ID, "requestId": "wd-2"}); err != nil {
		t.Fatal(err)
	}
	stoppedB2 := false
	for i := 0; i < 40; i++ {
		if r2, _, _, _, _, _ := d2.helperRT.participant.status(); !r2 {
			stoppedB2 = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !stoppedB2 {
		t.Fatal("B2 worker must stop cleanly after withdrawal")
	}
	foCode, foBytes, foHdr, _ := doHost("GET", "/api/movie/"+movieID+"/compat/g1/"+asset, "", hostCookie)
	if foCode != 200 || foHdr.Get("X-VibeSync-Source") != "direct-host" || !bytes.Equal(foBytes, baseBytes) {
		t.Fatalf("expected direct-host fallback after all withdrew, got code=%d src=%q", foCode, foHdr.Get("X-VibeSync-Source"))
	}

	t.Logf("REAL_SYSTEMB_EXEC_PASS b1=%s b2=%s caps=40%%/2048MiB/80Mbps bytes=%d sha=%s survivedSysAOff=true withdrawClean=true",
		id1, id2, len(body1), baseSHA[:12])
}
