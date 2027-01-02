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

// TestPhase3NativeEligibilityPriorTaskAndStayInRoom verifies:
//   - FR-064: Consenting native Windows participant remains eligible with zero external tool install.
//   - FR-070: Joining a room OR accepting a prior chat-delivery task NEVER silently starts movie-relay.
//   - FR-068: Pending proposed movie-relay keeps worker idle while ordinary playback continues undisturbed.
//   - FR-069: Withdrawing movie-relay stops the worker cleanly while participant stays admitted in room.
//   - FR-073 [Proposed]: Host member view truthfully marks native helper eligible/active vs browser view-only.
func TestPhase3NativeEligibilityPriorTaskAndStayInRoom(t *testing.T) {
	workerBin := filepath.Join(t.TempDir(), "vibesync-helper.exe")
	if out, err := exec.Command("go", "build", "-o", workerBin, "../cmd/vibesync-helper").CombinedOutput(); err != nil {
		t.Fatalf("build vibesync-helper.exe failed: %v %s", err, out)
	}
	if strings.TrimSpace(os.Getenv("VIBESYNC_FFMPEG_DIR")) == "" {
		t.Skip("VIBESYNC_FFMPEG_DIR required")
	}
	fixture, err := filepath.Abs(filepath.Join("..", "..", ".tools", "avsync", "av-eac3-10s.mkv"))
	if err != nil {
		t.Skip("cannot resolve fixture")
	}
	if _, err := os.Stat(fixture); err != nil {
		t.Skipf("missing synthetic media fixture %s: %v", fixture, err)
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

	do := func(method, path, body string, c *http.Cookie) (int, []byte, http.Header, []*http.Cookie) {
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
		if c != nil {
			req.AddCookie(c)
		}
		res, derr := srv.Client().Do(req)
		if derr != nil {
			t.Fatal(derr)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, b, res.Header, res.Cookies()
	}

	st, _, _, hc := do("POST", "/api/create", `{"name":"HostN","approval":false}`, nil)
	if st != 201 {
		t.Fatalf("create failed: %d", st)
	}
	hostCookie := hc[0]
	hostSub, err := store.Subscribe(hostCookie.Value, true)
	if err != nil {
		t.Fatal(err)
	}
	defer hostSub.Close()
	hv, _ := hostSub.Snapshot()

	if err := store.SelectMovie(hostCookie.Value, fixture); err != nil {
		t.Fatalf("SelectMovie: %v", err)
	}
	hv, _ = hostSub.Snapshot()
	movieID := hv.Movie.ID
	var cat helper.SegmentCatalog
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = store.OpenCompatManifest(ctx, hostCookie.Value, movieID, "g1", "index.m3u8", "")
		cancel()
		code, body, _, _ := do("GET", "/api/helper/catalog", "", hostCookie)
		if code == 200 {
			_ = json.Unmarshal(body, &cat)
			if len(cat.Segments) > 0 {
				break
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	if len(cat.Segments) == 0 {
		t.Fatal("no HLS segments in catalog")
	}
	gen := "g1"
	asset := cat.Segments[0].AssetName
	baseCode, baseBytes, _, _ := do("GET", "/api/movie/"+movieID+"/compat/"+gen+"/"+asset, "", hostCookie)
	if baseCode != 200 || len(baseBytes) == 0 {
		t.Fatalf("direct host segment failed: %d len=%d", baseCode, len(baseBytes))
	}
	sum := sha256.Sum256(baseBytes)
	baseSHA := hex.EncodeToString(sum[:])

	// Join one plain browser viewer (must remain HelperEligible=false!).
	_, jbB, _, _ := do("POST", "/api/join", `{"code":"`+hv.Code+`","name":"BrowserGuest"}`, nil)
	var jb struct{ Token string }
	_ = json.Unmarshal(jbB, &jb)
	bSub, _ := store.Subscribe(jb.Token, false)
	defer bSub.Close()
	bv, _ := bSub.Snapshot()

	// Join one consenting native Windows app participant (FR-064).
	d := newDesktop()
	d.consent = NewConsentStore(t.TempDir(), true, nil)
	if _, err := d.consent.Accept(true, 1); err != nil {
		t.Fatal(err)
	}
	d.helperRT = newDesktopHelperRuntime(d, nil)
	d.helperRT.participant.setWorkerBinOverride(workerBin)
	_, jnB, _, _ := do("POST", "/api/join", `{"code":"`+hv.Code+`","name":"NativeWin"}`, nil)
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
	if err := ws.WriteJSON(map[string]any{"token": jn.Token, "host": false}); err != nil {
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
	nativeID := snap.Self
	go func() {
		for {
			if _, _, rerr := ws.ReadMessage(); rerr != nil {
				return
			}
		}
	}()

	// FR-070: Joining a room with System A OFF starts ZERO workers.
	time.Sleep(150 * time.Millisecond)
	if rA, _, _, _, _ := d.helperRT.participant.laneA.status(); rA {
		t.Fatal("FR-070: laneA must not auto-start on join with System A OFF")
	}
	if rB, _, _, _, _ := d.helperRT.participant.laneB.status(); rB {
		t.Fatal("FR-070: laneB must not auto-start on join")
	}

	// FR-070: Accepting chat-delivery MUST NOT authorize or serve movie-relay!
	chatCommit := helper.SystemBCommitment{MaxCPUPercent: 20, MaxRAMBytes: 256 << 20, MaxUploadMbps: 10}
	chatTk, err := hostSub.ProposeSystemB(nativeID, []helper.ServiceScope{helper.ScopeChatDelivery}, chatCommit)
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.WriteJSON(map[string]any{"action": "systemb-respond", "taskId": chatTk.ID, "accept": true, "requestId": "ac-chat"}); err != nil {
		t.Fatal(err)
	}
	chatReady := false
	for i := 0; i < 60; i++ {
		if rB, _, injB, _, _ := d.helperRT.participant.laneB.status(); rB && injB {
			chatReady = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !chatReady {
		t.Fatal("chat-delivery laneB worker did not start")
	}
	cNoMovie, _, hdrNoMovie, _ := do("GET", "/api/movie/"+movieID+"/compat/"+gen+"/"+asset, "", hostCookie)
	if cNoMovie != 200 || hdrNoMovie.Get("X-VibeSync-Source") == "system-b-helper" {
		t.Fatalf("FR-070: chat-delivery consent MUST NOT serve movie-relay, got code=%d src=%q", cNoMovie, hdrNoMovie.Get("X-VibeSync-Source"))
	}

	// FR-073 [Proposed]: Host member view marks native helper eligible/active and browser view-only!
	// Also verify guests NEVER receive host-only helperEligible/helperActive fields, AND browser
	// requests carrying Origin/Sec-Fetch-* headers CANNOT forge native helper registration (403).
	forgeReq, _ := http.NewRequest("POST", srv.URL+"/api/helper/session/register", strings.NewReader(`{"client":{"platform":"windows","runtime":"native","protocolVersion":1,"systemAConsent":true}}`))
	forgeReq.Header.Set("Content-Type", "application/json")
	forgeReq.Header.Set("Authorization", "Bearer "+jb.Token)
	forgeReq.Header.Set("Origin", srv.URL)
	forgeReq.Header.Set("Sec-Fetch-Mode", "cors")
	forgeRes, ferr := srv.Client().Do(forgeReq)
	if ferr != nil {
		t.Fatal(ferr)
	}
	_ = forgeRes.Body.Close()
	if forgeRes.StatusCode != 403 {
		t.Fatalf("forged browser helper register expected 403, got %d", forgeRes.StatusCode)
	}
	bvNow, _ := bSub.Snapshot()
	for _, m := range bvNow.Members {
		if m.HelperEligible || m.HelperActive {
			t.Fatalf("guest view must NEVER expose host-only helper eligibility fields: %+v", m)
		}
	}
	hv, _ = hostSub.Snapshot()
	var foundNative, foundBrowser bool
	for _, m := range hv.Members {
		if m.ID == nativeID {
			foundNative = true
			if !m.HelperEligible || !m.HelperActive {
				t.Fatalf("FR-073 expected native member eligible=true active=true, got %+v", m)
			}
		}
		if m.ID == bv.Self {
			foundBrowser = true
			if m.HelperEligible || m.HelperActive {
				t.Fatalf("FR-073 expected browser member eligible=false active=false, got %+v", m)
			}
		}
	}
	if !foundNative || !foundBrowser {
		t.Fatalf("missing expected members: native=%v browser=%v", foundNative, foundBrowser)
	}

	// FR-068: Propose movie-relay -> stays pending, playback continues undisturbed, does NOT serve movie yet!
	relayCommit := helper.SystemBCommitment{MaxCPUPercent: 40, MaxRAMBytes: 512 << 20, MaxUploadMbps: 50}
	relayTk, err := hostSub.ProposeSystemB(nativeID, []helper.ServiceScope{helper.ScopeMovieRelay}, relayCommit)
	if err != nil {
		t.Fatal(err)
	}
	if err := hostSub.ApplyPlayback(room.PlaybackCommand{Action: "play", MovieID: movieID}); err != nil {
		t.Fatalf("FR-068 playback must continue while decision is pending: %v", err)
	}
	cPending, _, hdrPending, _ := do("GET", "/api/movie/"+movieID+"/compat/"+gen+"/"+asset, "", hostCookie)
	if cPending != 200 || hdrPending.Get("X-VibeSync-Source") == "system-b-helper" {
		t.Fatalf("FR-068 pending movie-relay must NOT serve before Accept, got code=%d src=%q", cPending, hdrPending.Get("X-VibeSync-Source"))
	}

	// Accept movie-relay -> serves real verified bytes via system-b-helper!
	if err := ws.WriteJSON(map[string]any{"action": "systemb-respond", "taskId": relayTk.ID, "accept": true, "requestId": "ac-relay"}); err != nil {
		t.Fatal(err)
	}
	var served bool
	for i := 0; i < 60; i++ {
		codeR, bodyR, hdrR, _ := do("GET", "/api/movie/"+movieID+"/compat/"+gen+"/"+asset, "", hostCookie)
		if codeR == 200 && hdrR.Get("X-VibeSync-Source") == "system-b-helper" && bytes.Equal(bodyR, baseBytes) {
			served = true
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if !served {
		t.Fatalf("expected accepted movie-relay to serve %d verified bytes (sha=%s)", len(baseBytes), baseSHA[:12])
	}

	// FR-069: Withdraw BOTH tasks -> worker stops cleanly, participant STAYS admitted in room, direct-host serves 200!
	_ = ws.WriteJSON(map[string]any{"action": "systemb-withdraw", "taskId": relayTk.ID, "requestId": "wd-r"})
	_ = ws.WriteJSON(map[string]any{"action": "systemb-withdraw", "taskId": chatTk.ID, "requestId": "wd-c"})
	stopped := false
	for i := 0; i < 40; i++ {
		if rB, _, _, _, _ := d.helperRT.participant.laneB.status(); !rB {
			stopped = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !stopped {
		t.Fatal("FR-069: worker must stop after withdrawal")
	}
	hv, _ = hostSub.Snapshot()
	stillInRoom := false
	for _, m := range hv.Members {
		if m.ID == nativeID {
			stillInRoom = true
		}
	}
	if !stillInRoom {
		t.Fatal("FR-069: withdrawing contribution MUST NOT remove participant from the room")
	}
	cAfter, bodyAfter, hdrAfter, _ := do("GET", "/api/movie/"+movieID+"/compat/"+gen+"/"+asset, "", hostCookie)
	if cAfter != 200 || hdrAfter.Get("X-VibeSync-Source") != "direct-host" || !bytes.Equal(bodyAfter, baseBytes) {
		t.Fatalf("expected direct-host fallback after withdraw, got code=%d src=%q", cAfter, hdrAfter.Get("X-VibeSync-Source"))
	}

	// FR-068: Rejecting a proposed task does NOT interrupt ordinary movie playback.
	rejTk, err := hostSub.ProposeSystemB(nativeID, []helper.ServiceScope{helper.ScopeMovieRelay}, relayCommit)
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.WriteJSON(map[string]any{"action": "systemb-respond", "taskId": rejTk.ID, "accept": false, "requestId": "rej-r"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	if cRej, _, _, _ := do("GET", "/api/movie/"+movieID+"/compat/"+gen+"/"+asset, "", hostCookie); cRej != 200 {
		t.Fatalf("rejecting System B task must not interrupt movie playback, got %d", cRej)
	}

	// Disconnecting native helper immediately clears BOTH HelperEligible and HelperActive.
	_ = ws.Close()
	d.stopHelperForExit("disconnect-check")
	cleared := false
	for i := 0; i < 40; i++ {
		hvDisc, _ := hostSub.Snapshot()
		for _, m := range hvDisc.Members {
			if m.ID == nativeID && !m.Online && !m.HelperEligible && !m.HelperActive {
				cleared = true
				break
			}
		}
		if cleared {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !cleared {
		t.Fatal("disconnected native helper must immediately clear HelperEligible and HelperActive")
	}

	t.Logf("PHASE3_FR064_FR068_FR069_FR070_FR073_PASS bytes=%d sha=%s priorTaskIsolated=true browserForge403=true guestHidden=true rejectSafe=true discCleared=true stayedInRoom=true", len(baseBytes), baseSHA[:12])
}
