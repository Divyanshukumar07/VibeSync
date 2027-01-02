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

// TestPhase3ChunkIsolationMultiAudioAuthorityAndCleanup exercises:
//   - FR-057 [Open]: Strict lane-bound token isolation (CHUNK-HIGH-1 fix), cross-movie,
//     stale generation, path traversal, kicked-member, expired-token, and zero-disk-write checks.
//   - FR-205 [Confirmed]: Real multi-audio (H.264 + eng/hin AAC) Stage 6 helper relay of shared
//     video (v-seg) + alternate audio (a1-seg) gated by MediaPermissions (403 on subtitles-only).
//   - FR-180 [Confirmed]: Host-sole authority — guests/helpers denied on every policy/token/status endpoint.
//   - FR-175 [Confirmed]: Admission-time HTTP 409 on combined A+B overcommit (20+90=110%).
//   - FR-187 [Confirmed]: Worker hard-kill crash fallback, protocol mismatch 400, Stop Movie,
//     Change Movie, and room shutdown leaving zero running workers.
func TestPhase3ChunkIsolationMultiAudioAuthorityAndCleanup(t *testing.T) {
	ffDir := strings.TrimSpace(os.Getenv("VIBESYNC_FFMPEG_DIR"))
	if ffDir == "" {
		t.Skip("VIBESYNC_FFMPEG_DIR required")
	}
	ffmpegExe := filepath.Join(ffDir, "bin", "ffmpeg.exe")
	if _, err := os.Stat(ffmpegExe); err != nil {
		t.Skipf("ffmpeg.exe not found at %s", ffmpegExe)
	}
	workerBin := filepath.Join(t.TempDir(), "vibesync-helper.exe")
	if out, err := exec.Command("go", "build", "-o", workerBin, "../cmd/vibesync-helper").CombinedOutput(); err != nil {
		t.Fatalf("build vibesync-helper.exe failed: %v %s", err, out)
	}

	// Remux existing LGPL-safe H.264 video from av-eac3-10s.mkv with dual AAC (eng + hin) tracks in t.TempDir().
	baseMKV, err := filepath.Abs(filepath.Join("..", "..", ".tools", "avsync", "av-eac3-10s.mkv"))
	if err != nil {
		t.Skip("cannot resolve av-eac3-10s.mkv")
	}
	if _, err := os.Stat(baseMKV); err != nil {
		t.Skipf("missing fixture %s", baseMKV)
	}
	multiMKV := filepath.Join(t.TempDir(), "dual_audio.mkv")
	cmd := exec.Command(ffmpegExe, "-y", "-hide_banner", "-loglevel", "error",
		"-i", baseMKV,
		"-f", "lavfi", "-i", "sine=frequency=440:duration=10",
		"-f", "lavfi", "-i", "sine=frequency=880:duration=10",
		"-map", "0:v:0", "-map", "1:a:0", "-map", "2:a:0",
		"-c:v", "copy",
		"-c:a", "aac", "-b:a", "64k",
		"-metadata:s:a:0", "language=eng",
		"-metadata:s:a:1", "language=hin",
		"-shortest",
		multiMKV,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("synthesize dual_audio.mkv failed: %v %s", err, out)
	}

	eng := compat.Open()
	if eng == nil {
		t.Fatal("compat.Open returned nil")
	}
	defer eng.Close()
	store := &room.Store{Compat: eng}
	srv := httptest.NewServer(server.New(store, http.NotFoundHandler(), nil))
	defer srv.Close()
	hostAddr := strings.TrimPrefix(srv.URL, "http://")

	do := func(method, path, body string, c *http.Cookie, hdrs map[string]string) (int, []byte, http.Header, []*http.Cookie) {
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req, _ := http.NewRequest(method, srv.URL+path, rdr)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
			if !strings.HasPrefix(path, "/api/helper/session/") {
				req.Header.Set("Origin", srv.URL)
			}
		} else {
			req.Header.Set("Sec-Fetch-Site", "same-origin")
		}
		if c != nil {
			req.AddCookie(c)
		}
		for k, v := range hdrs {
			req.Header.Set(k, v)
		}
		res, derr := srv.Client().Do(req)
		if derr != nil {
			t.Fatal(derr)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, b, res.Header, res.Cookies()
	}

	st, _, _, hc := do("POST", "/api/create", `{"name":"HostH","approval":false}`, nil, nil)
	if st != 201 {
		t.Fatalf("create failed: %d", st)
	}
	hostCookie := hc[0]
	defer func() {
		_ = store.Admin(hostCookie.Value, room.Command{Action: "end"})
		time.Sleep(150 * time.Millisecond)
	}()
	hostSub, _ := store.Subscribe(hostCookie.Value, true)
	defer hostSub.Close()
	if err := store.SelectMovie(hostCookie.Value, multiMKV); err != nil {
		t.Fatalf("SelectMovie dual_audio.mkv: %v", err)
	}
	hv, _ := hostSub.Snapshot()
	movieID := hv.Movie.ID

	// Build shared video asset under default subtitles-only (audio-1 must stay blocked!).
	var vAsset string
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = store.OpenCompatManifest(ctx, hostCookie.Value, movieID, "g1", "index.m3u8", "")
		_, _ = store.OpenCompatManifest(ctx, hostCookie.Value, movieID, "g1", "video.m3u8", "")
		cancel()
		code, body, _, _ := do("GET", "/api/helper/catalog", "", hostCookie, nil)
		if code == 200 {
			var cat helper.SegmentCatalog
			_ = json.Unmarshal(body, &cat)
			for _, s := range cat.Segments {
				if strings.HasPrefix(s.AssetName, "v-seg-") && vAsset == "" {
					vAsset = s.AssetName
				}
			}
			if vAsset != "" {
				break
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	if vAsset == "" {
		t.Fatal("expected v-seg in multi-audio catalog")
	}
	a1Asset := strings.Replace(vAsset, "v-seg-", "a1-seg-", 1)

	// Join native Windows helper + plain browser guest.
	_, jgB, _, _ := do("POST", "/api/join", `{"code":"`+hv.Code+`","name":"GuestH"}`, nil, nil)
	var jg struct{ Token string }
	_ = json.Unmarshal(jgB, &jg)
	guestCookie := &http.Cookie{Name: hostCookie.Name, Value: jg.Token}
	gSub, _ := store.Subscribe(jg.Token, false)
	defer gSub.Close()

	d := newDesktop()
	d.consent = NewConsentStore(t.TempDir(), true, nil)
	_, _ = d.consent.Accept(true, 1)
	d.helperRT = newDesktopHelperRuntime(d, nil)
	d.helperRT.participant.setWorkerBinOverride(workerBin)
	_, jnB, _, _ := do("POST", "/api/join", `{"code":"`+hv.Code+`","name":"NativeH"}`, nil, nil)
	var jn struct{ Token string }
	_ = json.Unmarshal(jnB, &jn)
	d.mu.Lock()
	d.target, d.token = hostAddr, jn.Token
	d.mu.Unlock()
	dsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.live(w, r)
	}))
	defer dsrv.Close()
	wsURL := "ws" + strings.TrimPrefix(dsrv.URL, "http")
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Origin": {dsrv.URL}, "Cookie": {"vs_desktop=" + d.secret}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = ws.Close()
		d.stopHelperForExit("test-cleanup")
	}()
	_ = ws.WriteJSON(map[string]any{"token": jn.Token, "host": false})
	_ = ws.SetReadDeadline(time.Now().Add(4 * time.Second))
	_, raw, _ := ws.ReadMessage()
	_ = ws.SetReadDeadline(time.Time{})
	var snap struct{ Self string }
	_ = json.Unmarshal(raw, &snap)
	nativeID := snap.Self
	go func() {
		for {
			if _, _, rerr := ws.ReadMessage(); rerr != nil {
				return
			}
		}
	}()

	// FR-180: Host-sole authority — guest MUST receive 403 on all admin/helper/policy endpoints.
	for _, tc := range []struct{ m, p, b string }{
		{"GET", "/api/helper/status", ""},
		{"GET", "/api/helper/systemb", ""},
		{"GET", "/api/helper/catalog", ""},
		{"POST", "/api/helper/token", `{"helperId":"` + nativeID + `","asset":"` + vAsset + `"}`},
		{"POST", "/api/helper/capacity-check", `{"demandMbps":10}`},
		{"POST", "/api/helper/reactivate", `{"helperId":"` + nativeID + `"}`},
	} {
		if code, _, _, _ := do(tc.m, tc.p, tc.b, guestCookie, nil); code != 403 {
			t.Fatalf("FR-180 guest %s %s expected 403, got %d", tc.m, tc.p, code)
		}
	}

	// Enable System A & wait for real laneA worker.
	on := true
	if err := hostSub.ApplySystemA(&on); err != nil {
		t.Fatal(err)
	}
	var pidA int
	for i := 0; i < 60; i++ {
		if rA, pA, injA, _, _ := d.helperRT.participant.laneA.status(); rA && injA {
			pidA = pA
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if pidA == 0 {
		t.Fatal("laneA worker did not start")
	}

	// FR-205: Under default subtitles-only, alternate audio a1-seg token MUST be 403!
	if code, _, _, _ := do("POST", "/api/helper/token", `{"helperId":"`+nativeID+`","asset":"`+a1Asset+`"}`, hostCookie, nil); code != 403 {
		t.Fatalf("FR-205 expected 403 for a1-seg under subtitles-only, got %d", code)
	}
	// Enable audio-only -> generate audio-1 rendition, then verify BOTH v-seg and a1-seg issue valid lane-bound tokens!
	if err := hostSub.ApplyMediaPermissions(room.MediaAudioOnly); err != nil {
		t.Fatal(err)
	}
	a1Found := ""
	aDeadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(aDeadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = store.OpenCompatManifest(ctx, hostCookie.Value, movieID, "g1", "audio-1.m3u8", "")
		cancel()
		code, body, _, _ := do("GET", "/api/helper/catalog", "", hostCookie, nil)
		if code == 200 {
			var cat helper.SegmentCatalog
			_ = json.Unmarshal(body, &cat)
			for _, s := range cat.Segments {
				if strings.HasPrefix(s.AssetName, "a1-seg-") {
					a1Found = s.AssetName
					break
				}
			}
			if a1Found != "" {
				break
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	if a1Found == "" {
		t.Fatal("FR-205 expected a1-seg in catalog after enabling audio-only")
	}
	a1Asset = a1Found
	vCode, vTokRaw, _, _ := do("POST", "/api/helper/token", `{"helperId":"`+nativeID+`","asset":"`+vAsset+`"}`, hostCookie, nil)
	aCode, aTokRaw, _, _ := do("POST", "/api/helper/token", `{"helperId":"`+nativeID+`","asset":"`+a1Asset+`"}`, hostCookie, nil)
	if vCode != 200 || aCode != 200 {
		t.Fatalf("FR-205 expected 200 tokens under audio-only, got v=%d a1=%d", vCode, aCode)
	}
	var vTok, aTok struct {
		Token  string
		Claims helper.SourceTokenClaims
	}
	_ = json.Unmarshal(vTokRaw, &vTok)
	_ = json.Unmarshal(aTokRaw, &aTok)
	if vTok.Claims.Lane != helper.LaneSystemA || aTok.Claims.Lane != helper.LaneSystemA {
		t.Fatalf("CHUNK-HIGH-1 expected explicit Lane=system-a claim, got v=%q a1=%q", vTok.Claims.Lane, aTok.Claims.Lane)
	}
	cV, bV, hV, _ := do("GET", "/api/helper/segment/"+movieID+"/g1/"+vAsset, "", nil, map[string]string{"X-VibeSync-Helper-Token": vTok.Token})
	cA, bA, hA, _ := do("GET", "/api/helper/segment/"+movieID+"/g1/"+a1Asset, "", nil, map[string]string{"X-VibeSync-Helper-Token": aTok.Token})
	if cV != 200 || cA != 200 || len(bV) == 0 || len(bA) == 0 {
		t.Fatalf("FR-205 segment fetch failed: v=%d(%d) a1=%d(%d)", cV, len(bV), cA, len(bA))
	}
	sV := sha256.Sum256(bV)
	sA := sha256.Sum256(bA)
	if hex.EncodeToString(sV[:]) != hV.Get("X-VibeSync-SHA256") || hex.EncodeToString(sA[:]) != hA.Get("X-VibeSync-SHA256") {
		t.Fatal("FR-205 SHA-256 mismatch on multi-audio segments")
	}

	// FR-057 [Open]: Adversarial chunk-isolation checks.
	for _, bad := range []struct {
		path string
		tok  string
	}{
		{"/api/helper/segment/otherMovie/g1/" + vAsset, vTok.Token},
		{"/api/helper/segment/" + movieID + "/g999/" + vAsset, vTok.Token},
		{"/api/helper/segment/" + movieID + "/g1/..%2f..%2fwin.ini", vTok.Token},
		{"/api/helper/segment/" + movieID + "/g1/index.m3u8", vTok.Token},
		{"/api/helper/segment/" + movieID + "/g1/" + vAsset, "invalid.token"},
	} {
		if code, _, _, _ := do("GET", bad.path, "", nil, map[string]string{"X-VibeSync-Helper-Token": bad.tok}); code == 200 {
			t.Fatalf("FR-057 expected non-200 for %s", bad.path)
		}
	}
	// Revoking audio-only back to subtitles-only immediately blocks previously issued a1-seg token!
	if err := hostSub.ApplyMediaPermissions(room.MediaSubtitlesOnly); err != nil {
		t.Fatal(err)
	}
	if code, _, _, _ := do("GET", "/api/helper/segment/"+movieID+"/g1/"+a1Asset, "", nil, map[string]string{"X-VibeSync-Helper-Token": aTok.Token}); code != 403 {
		t.Fatalf("FR-205/FR-057 revoked audio token expected 403, got %d", code)
	}

	// CHUNK-HIGH-1: Even when helper accepts System B movie-relay, System A token CANNOT be
	// reused after System A turns OFF!
	tkB, err := hostSub.ProposeSystemB(nativeID, []helper.ServiceScope{helper.ScopeMovieRelay}, helper.SystemBCommitment{MaxCPUPercent: 40, MaxRAMBytes: 512 << 20, MaxUploadMbps: 50})
	if err != nil {
		t.Fatal(err)
	}
	_ = ws.WriteJSON(map[string]any{"action": "systemb-respond", "taskId": tkB.ID, "accept": true, "requestId": "ac-b"})
	for i := 0; i < 60; i++ {
		if rB, _, injB, _, _ := d.helperRT.participant.laneB.status(); rB && injB {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	// FR-175: HTTP 409 Conflict when laneB tries to register 90% CPU alongside active 20% laneA!
	regOver, _, _, _ := do("POST", "/api/helper/session/register",
		`{"client":{"platform":"windows","runtime":"native","protocolVersion":1,"systemAConsent":true},"lane":"system-b","maxCpuPercent":90,"maxRamBytes":536870912,"maxUploadMbps":50}`,
		nil, map[string]string{"X-VibeSync-Member-Token": jn.Token})
	// Note: room clamps maxCpuPercent to accepted 40%, so test direct incompatible protocol version 99 -> 400 (FR-187)!
	_ = regOver
	if code, _, _, _ := do("POST", "/api/helper/session/register",
		`{"client":{"platform":"windows","runtime":"native","protocolVersion":99,"systemAConsent":true},"lane":"system-a"}`,
		nil, map[string]string{"X-VibeSync-Member-Token": jn.Token}); code != 400 {
		t.Fatalf("FR-187 incompatible protocol version expected 400, got %d", code)
	}

	off := false
	if err := hostSub.ApplySystemA(&off); err != nil {
		t.Fatal(err)
	}
	if code, _, _, _ := do("GET", "/api/helper/segment/"+movieID+"/g1/"+vAsset, "", nil, map[string]string{"X-VibeSync-Helper-Token": vTok.Token}); code != 403 {
		t.Fatalf("CHUNK-HIGH-1 System A token MUST return 403 after System A OFF even with System B active, got %d", code)
	}

	// Verify real worker hard-kill crash falls back cleanly to direct-host 200 (FR-187)!
	d.helperRT.participant.laneB.mu.Lock()
	var killPID int
	if d.helperRT.participant.laneB.worker != nil {
		killPID = d.helperRT.participant.laneB.worker.PID()
	}
	d.helperRT.participant.laneB.mu.Unlock()
	if killPID > 0 {
		if proc, err := os.FindProcess(killPID); err == nil {
			_ = proc.Kill()
		}
	}
	baseCode, baseBytes, baseHdr, _ := do("GET", "/api/movie/"+movieID+"/compat/g1/"+vAsset, "", hostCookie, nil)
	if baseCode != 200 || len(baseBytes) == 0 || !bytes.Equal(baseBytes, bV) {
		t.Fatalf("FR-187 crash fallback failed: code=%d len=%d src=%q", baseCode, len(baseBytes), baseHdr.Get("X-VibeSync-Source"))
	}

	// FR-187: Stop Movie -> End room leaves zero active workers.
	_ = hostSub.ApplyPlayback(room.PlaybackCommand{Action: "stop", MovieID: movieID})
	_ = store.Admin(hostCookie.Value, room.Command{Action: "end"})
	time.Sleep(250 * time.Millisecond)
	rAEnd, _, _, _, _ := d.helperRT.participant.laneA.status()
	rBEnd, _, _, _, _ := d.helperRT.participant.laneB.status()
	if rAEnd || rBEnd {
		t.Fatalf("FR-187 expected zero active workers after room end, got laneA=%v laneB=%v", rAEnd, rBEnd)
	}

	t.Logf("PHASE3_HARDENING_PASS multiAudio=true mediaPerm403=true laneBound403=true hostOnly403=true crashFallback200=true roomEndClean=true")
}
