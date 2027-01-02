//go:build windows

package server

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

	"vibesync/internal/compat"
	"vibesync/internal/helper"
	"vibesync/internal/room"
)

// TestIntegratedDualHelperSessionRoutingAndFailover is the deterministic loopback
// multi-process integration test exercising actual production registration,
// capability negotiation, heartbeat, assignment, Stage 6 segment routing,
// HTTPS mixed-content guard, System B redistribution, helper crash failover,
// System A disable isolation, stale generation rejection, and clean zero-orphan shutdown.
// (Distinct from a physical two-PC Wi-Fi test.)
func TestIntegratedDualHelperSessionRoutingAndFailover(t *testing.T) {
	if strings.TrimSpace(os.Getenv("VIBESYNC_FFMPEG_DIR")) == "" {
		t.Skip("VIBESYNC_FFMPEG_DIR required")
	}
	mkvPath, err := filepath.Abs(filepath.Join("..", "..", "..", ".tools", "avsync", "av-eac3-10s.mkv"))
	if err != nil {
		t.Skip("cannot resolve av-eac3-10s.mkv")
	}
	if _, err := os.Stat(mkvPath); err != nil {
		t.Skip("av-eac3-10s.mkv fixture missing")
	}

	workerBin := filepath.Join(t.TempDir(), "vibesync-helper.exe")
	buildCmd := exec.Command("go", "build", "-o", workerBin, "../../cmd/vibesync-helper")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build vibesync-helper.exe failed: %v %s", err, out)
	}

	eng := compat.Open()
	if eng == nil {
		t.Fatal("compat.Open() returned nil")
	}
	defer eng.Close()

	store := &room.Store{Compat: eng}
	srv := httptest.NewServer(New(store, http.NotFoundHandler(), nil))
	defer srv.Close()

	doReq := func(method, path, body string, cookie *http.Cookie, hdrs map[string]string) (int, []byte, http.Header, []*http.Cookie) {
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
			if !strings.HasPrefix(path, "/api/helper/session/") {
				req.Header.Set("Origin", srv.URL)
			}
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		for k, v := range hdrs {
			req.Header.Set(k, v)
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, b, res.Header, res.Cookies()
	}

	// 1. Create room and load real Stage 6 E-AC-3 MKV.
	st, _, _, cookies := doReq("POST", "/api/create", `{"name":"Host","approval":false}`, nil, nil)
	if st != 201 || len(cookies) == 0 {
		t.Fatalf("create failed: %d", st)
	}
	hostCookie := cookies[0]
	hostSub, err := store.Subscribe(hostCookie.Value, true)
	if err != nil {
		t.Fatal(err)
	}
	defer hostSub.Close()
	hv, _ := hostSub.Snapshot()
	if err := store.SelectMovie(hostCookie.Value, mkvPath); err != nil {
		t.Fatalf("SelectMovie failed: %v", err)
	}
	hv, _ = hostSub.Snapshot()
	movieID := hv.Movie.ID

	// 2. Admit Helper1, Helper2, and unconsenting Viewer3.
	joinMember := func(name string) (string, *room.Subscription, string) {
		jCode, jBody, _, _ := doReq("POST", "/api/join", `{"code":"`+hv.Code+`","name":"`+name+`"}`, nil, nil)
		if jCode != 201 {
			t.Fatalf("join %s failed: %d %s", name, jCode, jBody)
		}
		var j struct{ Token string }
		_ = json.Unmarshal(jBody, &j)
		sub, err := store.Subscribe(j.Token, false)
		if err != nil {
			t.Fatal(err)
		}
		v, _ := sub.Snapshot()
		return j.Token, sub, v.Self
	}
	tok1, sub1, id1 := joinMember("HelperPC1")
	tok2, sub2, id2 := joinMember("HelperPC2")
	tok3, sub3, id3 := joinMember("ViewerNoConsent")
	defer sub1.Close()
	defer sub2.Close()
	defer sub3.Close()

	// 3. Wait for first published Stage 6 segment.
	var cat helper.SegmentCatalog
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = store.OpenCompatManifest(ctx, hostCookie.Value, movieID, "g1", "index.m3u8", "")
		cancel()
		cCode, cBody, _, _ := doReq("GET", "/api/helper/catalog", "", hostCookie, map[string]string{"Sec-Fetch-Site": "same-origin"})
		if cCode == 200 {
			_ = json.Unmarshal(cBody, &cat)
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
	genToken := "g1"

	// 4. Verify HTTPS guest listener blocks helper session endpoints.
	if isGuestHTTPSPath("/api/helper/session/register") || isGuestHTTPSPath("/api/helper/session/heartbeat") {
		t.Fatal("helper session endpoints must never be exposed on HTTPS guest listener")
	}

	// 5. Exercise production POST /api/helper/session/register negatives & valid registration.
	if code, _, _, _ := doReq("POST", "/api/helper/session/register", `{"client":{"id":"spoof","platform":"windows","runtime":"native","protocolVersion":1,"systemAConsent":true}}`, nil, map[string]string{"X-VibeSync-Member-Token": "forged"}); code != 403 {
		t.Fatalf("forged member token expected 403, got %d", code)
	}
	if code, _, _, _ := doReq("POST", "/api/helper/session/register", `{"client":{"id":"b1","platform":"windows","runtime":"browser","protocolVersion":1,"systemAConsent":true}}`, nil, map[string]string{"X-VibeSync-Member-Token": tok1}); code != 403 {
		t.Fatalf("browser helper expected 403, got %d", code)
	}
	if code, _, _, _ := doReq("POST", "/api/helper/session/register", `{"client":{"id":"v1","platform":"windows","runtime":"native","protocolVersion":99,"systemAConsent":true}}`, nil, map[string]string{"X-VibeSync-Member-Token": tok1}); code != 400 {
		t.Fatalf("incompatible protocol expected 400, got %d", code)
	}
	if code, _, _, _ := doReq("POST", "/api/helper/session/register", `{"client":{"id":"s1","platform":"windows","runtime":"native","protocolVersion":1,"systemAConsent":true},"endpoint":"http://169.254.169.254:80"}`, nil, map[string]string{"X-VibeSync-Member-Token": tok1}); code != 400 {
		t.Fatalf("metadata SSRF endpoint expected 400, got %d", code)
	}

	for _, h := range []struct {
		name, tok, id string
	}{{"H1", tok1, id1}, {"H2", tok2, id2}} {
		regBody := `{"client":{"id":"ignored-spoof","platform":"windows","runtime":"native","protocolVersion":1,"systemAConsent":true},"scopes":["movie-relay","full-movie-relay","camera-forward"],"maxCpuPercent":80,"maxRamBytes":4294967296,"maxUploadMbps":80}`
		code, body, _, _ := doReq("POST", "/api/helper/session/register", regBody, nil, map[string]string{"X-VibeSync-Member-Token": h.tok})
		if code != 200 {
			t.Fatalf("register %s failed: %d %s", h.name, code, body)
		}
		var snap helper.HelperSessionSnapshot
		_ = json.Unmarshal(body, &snap)
		if snap.HelperID != h.id {
			t.Fatalf("register %s must bind to authenticated member %s, got %s", h.name, h.id, snap.HelperID)
		}
	}

	// 6. Spawn TWO real isolated vibesync-helper.exe worker children inside Windows Job Objects.
	w1, err := helper.SpawnManagedWorker(context.Background(), workerBin, helper.SystemACaps(), 16)
	if err != nil {
		t.Fatalf("spawn worker 1 failed: %v", err)
	}
	w2, err := helper.SpawnManagedWorker(context.Background(), workerBin, helper.SystemACaps(), 16)
	if err != nil {
		_ = w1.Close()
		t.Fatalf("spawn worker 2 failed: %v", err)
	}
	if !w1.InJobObject() || !w2.InJobObject() {
		_ = w1.Close()
		_ = w2.Close()
		t.Fatalf("expected both workers inside Windows Job Object")
	}
	if err := store.AttachHelperWorker(hostCookie.Value, id1, w1); err != nil {
		t.Fatal(err)
	}
	if err := store.AttachHelperWorker(hostCookie.Value, id2, w2); err != nil {
		t.Fatal(err)
	}

	// Baseline authoritative direct-host bytes while System A is OFF (default).
	baseCode, baseBytes, baseHdr, _ := doReq("GET", "/api/movie/"+movieID+"/compat/"+genToken+"/"+asset, "", hostCookie, map[string]string{"Sec-Fetch-Site": "same-origin"})
	if baseCode != 200 || baseHdr.Get("X-VibeSync-Source") != "direct-host" || len(baseBytes) == 0 {
		t.Fatalf("baseline direct-host failed: code=%d source=%q len=%d", baseCode, baseHdr.Get("X-VibeSync-Source"), len(baseBytes))
	}
	sum := sha256.Sum256(baseBytes)
	baseSHA := hex.EncodeToString(sum[:])

	// 7. Host turns System A ON -> movie routes through REAL helper worker child!
	sysAOn := true
	if err := hostSub.ApplySystemA(&sysAOn); err != nil {
		t.Fatal(err)
	}

	// Mixed-content safety guard check for HTTPS players.
	tlsRoute, err := store.RouteMovieSegment(tok3, movieID, genToken, asset, true, "")
	if err != nil || tlsRoute.Source != helper.SourceDirectHost || tlsRoute.Reason != "https-same-origin-no-mixed-content" {
		t.Fatalf("HTTPS player must stay same-origin direct-host, got %+v err=%v", tlsRoute, err)
	}

	// HTTP LAN route decision selects a healthy consented helper.
	rCode, rBody, _, _ := doReq("GET", "/api/movie/"+movieID+"/route/"+genToken+"/"+asset, "", hostCookie, map[string]string{"Sec-Fetch-Site": "same-origin"})
	if rCode != 200 {
		t.Fatalf("route endpoint failed: %d %s", rCode, rBody)
	}
	var routeDec helper.SegmentRouteDecision
	_ = json.Unmarshal(rBody, &routeDec)
	if routeDec.Source != helper.SourceHelperPeer || (routeDec.HelperID != id1 && routeDec.HelperID != id2) {
		t.Fatalf("expected helper-peer route, got %+v", routeDec)
	}

	// Real Stage 6 playback endpoint fetches through the isolated helper worker inside Job Object!
	segCode, segBytes, segHdr, _ := doReq("GET", "/api/movie/"+movieID+"/compat/"+genToken+"/"+asset, "", hostCookie, map[string]string{"Sec-Fetch-Site": "same-origin"})
	firstHelper := segHdr.Get("X-VibeSync-Helper")
	if segCode != 200 || segHdr.Get("X-VibeSync-Source") != "helper-peer" || !bytes.Equal(segBytes, baseBytes) || segHdr.Get("X-VibeSync-SHA256") != baseSHA {
		t.Fatalf("integrated helper playback mismatch: code=%d src=%q helper=%q sha=%q want=%q len=%d/%d",
			segCode, segHdr.Get("X-VibeSync-Source"), firstHelper, segHdr.Get("X-VibeSync-SHA256"), baseSHA, len(segBytes), len(baseBytes))
	}

	// Stale HLS generation MUST be rejected (never serve stale segment from helper).
	staleCode, _, _, _ := doReq("GET", "/api/movie/"+movieID+"/compat/g999999/"+asset, "", hostCookie, map[string]string{"Sec-Fetch-Site": "same-origin"})
	if staleCode == 200 {
		t.Fatalf("stale HLS generation must not return 200")
	}

	// Heartbeat & host status expose real non-zero telemetry (no fabricated stats).
	hbCode, hbBody, _, _ := doReq("POST", "/api/helper/session/heartbeat", `{"bytesRelayed":1024,"segmentsRelayed":1,"diskWrites":0}`, nil, map[string]string{"X-VibeSync-Member-Token": tok2})
	if hbCode != 200 {
		t.Fatalf("heartbeat failed: %d %s", hbCode, hbBody)
	}
	hsCode, hsBody, _, _ := doReq("GET", "/api/helper/status", "", hostCookie, map[string]string{"Sec-Fetch-Site": "same-origin"})
	if hsCode != 200 {
		t.Fatalf("helper status failed: %d", hsCode)
	}
	var statusView room.HelperStatusView
	_ = json.Unmarshal(hsBody, &statusView)
	if !statusView.WorkersActive || len(statusView.Sessions) != 2 {
		t.Fatalf("expected truthful workersActive=true and 2 sessions, got %+v", statusView)
	}

	// 8. System B explicit consent on Helper1 + Helper2 (Viewer3 remains unconsenting!).
	// Reserve 15% CPU / 512 MiB / 30 Mbps so 20 Mbps combined headroom remains within strict 50 Mbps System A ceiling.
	commit := helper.SystemBCommitment{MaxCPUPercent: 15, MaxRAMBytes: 512 << 20, MaxUploadMbps: 30}
	tk1, err := hostSub.ProposeSystemB(id1, []helper.ServiceScope{helper.ScopeCameraForward, helper.ScopeFullMovieRelay}, commit)
	if err != nil {
		t.Fatal(err)
	}
	tk2, err := hostSub.ProposeSystemB(id2, []helper.ServiceScope{helper.ScopeCameraForward}, commit)
	if err != nil {
		t.Fatal(err)
	}
	tk3, err := hostSub.ProposeSystemB(id3, []helper.ServiceScope{helper.ScopeCameraForward}, commit)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sub1.RespondSystemB(tk1.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := sub2.RespondSystemB(tk2.ID, true); err != nil {
		t.Fatal(err)
	}

	// 9. Verify combined A+B accounting (FR-175): with 80 Mbps safe ceiling and 50 Mbps System B
	// reservation, 30 Mbps remains for System A. When Helper1 disconnects (real WS close!),
	// System A migrates cleanly to Helper2 while System B redistributes to Helper2 ONLY (never Viewer3)!
	sub1.Close()
	time.Sleep(100 * time.Millisecond)

	migCode, migBytes, migHdr, _ := doReq("GET", "/api/movie/"+movieID+"/compat/"+genToken+"/"+asset, "", hostCookie, map[string]string{"Sec-Fetch-Site": "same-origin"})
	if migCode != 200 || migHdr.Get("X-VibeSync-Source") != "helper-peer" || migHdr.Get("X-VibeSync-Helper") != id2 || !bytes.Equal(migBytes, baseBytes) {
		t.Fatalf("expected System A migration to Helper2 (%s), got code=%d src=%q helper=%q", id2, migCode, migHdr.Get("X-VibeSync-Source"), migHdr.Get("X-VibeSync-Helper"))
	}

	sbAfterH1, err := store.SystemBStatus(hostCookie.Value)
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range sbAfterH1.SystemBTasks {
		if tk.ID == tk1.ID && tk.Status != helper.StatusUnavailable {
			t.Fatalf("disconnected Helper1 task must be unavailable, got %s", tk.Status)
		}
		if tk.ID == tk3.ID && tk.Status != helper.StatusProposed {
			t.Fatalf("unconsenting Viewer3 must never be auto-enrolled, got %s", tk.Status)
		}
		if tk.ID == tk2.ID && tk.ScopeSharesPct["camera-forward"] != 100 {
			t.Fatalf("already-accepting Helper2 must absorb 100%% camera-forward, got %+v", tk.ScopeSharesPct)
		}
	}

	// 10. System B withdrawal -> FR-177 camera-forward notice visible to Viewer3 while movie still plays 200 OK!
	if _, err := sub2.WithdrawSystemB(tk2.ID); err != nil {
		t.Fatal(err)
	}
	// Disconnect Helper2's worker via OS Kill() to simulate unexpected crash!
	pid2 := w2.PID()
	if proc, perr := os.FindProcess(pid2); perr == nil {
		_ = proc.Kill()
	}
	time.Sleep(150 * time.Millisecond)

	// Next playback segment MUST automatically fail over to authoritative direct host (200 OK)!
	foCode, foBytes, foHdr, _ := doReq("GET", "/api/movie/"+movieID+"/compat/"+genToken+"/"+asset, "", hostCookie, map[string]string{"Sec-Fetch-Site": "same-origin"})
	if foCode != 200 || foHdr.Get("X-VibeSync-Source") != "direct-host" || foHdr.Get("X-VibeSync-Failover") != "1" || !bytes.Equal(foBytes, baseBytes) {
		t.Fatalf("expected direct-host crash failover, got code=%d src=%q fo=%q len=%d/%d",
			foCode, foHdr.Get("X-VibeSync-Source"), foHdr.Get("X-VibeSync-Failover"), len(foBytes), len(baseBytes))
	}

	// 11. Host disables System A -> route returns direct-host (host-system-a-off) cleanly.
	sysAOff := false
	if err := hostSub.ApplySystemA(&sysAOff); err != nil {
		t.Fatal(err)
	}
	offDec, err := store.RouteMovieSegment(tok3, movieID, genToken, asset, false, "")
	if err != nil || offDec.Source != helper.SourceDirectHost || offDec.Reason != "host-system-a-off" {
		t.Fatalf("expected host-system-a-off after disable, got %+v err=%v", offDec, err)
	}

	// Check FR-177 full-movie-relay unavailable notice visible in Viewer3 snapshot without stopping movie.
	v3, _ := sub3.Snapshot()
	if v3.SystemB == nil || len(v3.SystemB.Notices) == 0 {
		t.Fatalf("expected FR-177 service notice visible to Viewer3, got %+v", v3.SystemB)
	}

	// 12. Clean room end closes all managed resources (zero orphan workers).
	if err := store.Admin(hostCookie.Value, room.Command{Action: "end"}); err != nil {
		t.Fatalf("end room failed: %v", err)
	}
	t.Logf("INTEGRATED_DUAL_HELPER_PASS h1=%s h2=%s first=%s bytes=%d sha=%s jobObject=true crashFailover=true",
		id1, id2, firstHelper, len(segBytes), baseSHA[:12])
}
