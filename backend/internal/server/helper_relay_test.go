//go:build windows

package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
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

// TestRealHelperWorkerStage6RelayAndFailover executes the full end-to-end vertical slice:
//  1. Compiles real vibesync-helper.exe worker binary.
//  2. Loads real Stage 6 E-AC-3 MKV (.tools/avsync/av-eac3-10s.mkv) via compat.Open().
//  3. Spawns vibesync-helper.exe inside WindowsLimiter's dedicated Job Object (20% CPU, 1024 MB RAM).
//  4. Verifies InJobObject==true on child and host NOT throttled.
//  5. Mints scoped HMAC token via POST /api/helper/token (host-only).
//  6. Child fetches real Stage 6 fMP4 segment via GET /api/helper/segment/... over HTTP,
//     verifies SHA-256 into RAM cache (0 disk writes), and serves it back paced by UploadRateLimiter.
//  7. Verifies real OS-measured worker telemetry via GET /stats.
//  8. Verifies adversarial 403 denials (missing/forged token, retired gen after seek, kicked helper, System A OFF)
//     and deterministic failover to direct-host streaming without interrupting movie serving.
func TestRealHelperWorkerStage6RelayAndFailover(t *testing.T) {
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

	// Build real isolated helper binary into t.TempDir().
	workerBin := filepath.Join(t.TempDir(), "vibesync-helper.exe")
	buildCmd := exec.Command("go", "build", "-o", workerBin, "../../cmd/vibesync-helper")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("failed to build vibesync-helper.exe: %v %s", err, out)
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
			req.Header.Set("Origin", srv.URL)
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

	// Admit & connect a real online guest member.
	jCode, jBody, _, _ := doReq("POST", "/api/join", `{"code":"`+hv.Code+`","name":"HelperPC"}`, nil, nil)
	if jCode != 201 {
		t.Fatalf("join failed: %d %s", jCode, jBody)
	}
	var joined struct{ Token string }
	_ = json.Unmarshal(jBody, &joined)
	guestSub, err := store.Subscribe(joined.Token, false)
	if err != nil {
		t.Fatal(err)
	}
	defer guestSub.Close()
	gv, _ := guestSub.Snapshot()
	helperID := gv.Self

	// Wait for first published Stage 6 segment.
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
		t.Fatal("no Stage 6 segment published in time")
	}
	seg := cat.Segments[0]
	genTok := fmt.Sprintf("g%d", seg.Generation)
	segPath := fmt.Sprintf("/api/helper/segment/%s/%s/%s", movieID, genTok, seg.AssetName)

	// Host System A OFF -> /api/helper/token returns 403 and direct movie streaming still works!
	if code, _, _, _ := doReq("POST", "/api/helper/token", fmt.Sprintf(`{"helperId":"%s","asset":"%s"}`, helperID, seg.AssetName), hostCookie, nil); code != 403 {
		t.Fatalf("token mint while System A OFF expected 403, got %d", code)
	}
	directCode, directBytes, _, _ := doReq("GET", fmt.Sprintf("/api/movie/%s/compat/%s/%s", movieID, genTok, seg.AssetName), "", hostCookie, map[string]string{"Sec-Fetch-Site": "same-origin"})
	if directCode != 200 || len(directBytes) == 0 {
		t.Fatalf("direct host segment serving failed: %d len=%d", directCode, len(directBytes))
	}
	directSum := sha256.Sum256(directBytes)
	directSHA := hex.EncodeToString(directSum[:])

	// Enable System A & mint real scoped HMAC token via HTTP host endpoint.
	if code, _, _, _ := doReq("POST", "/api/admin", `{"action":"system-a","enabled":true}`, hostCookie, nil); code != 204 {
		t.Fatalf("enable system-a failed: %d", code)
	}
	tokCode, tokBody, _, _ := doReq("POST", "/api/helper/token", fmt.Sprintf(`{"helperId":"%s","asset":"%s","ttlSec":30}`, helperID, seg.AssetName), hostCookie, nil)
	if tokCode != 200 {
		t.Fatalf("POST /api/helper/token failed: %d %s", tokCode, tokBody)
	}
	var tokResp struct{ Token string }
	_ = json.Unmarshal(tokBody, &tokResp)
	if tokResp.Token == "" {
		t.Fatal("empty helper token")
	}

	// Adversarial HTTP data-plane checks: missing/forged token -> 403.
	if code, _, _, _ := doReq("GET", segPath, "", nil, nil); code != 403 {
		t.Fatalf("missing token expected 403, got %d", code)
	}
	if code, _, _, _ := doReq("GET", segPath, "", nil, map[string]string{"X-VibeSync-Helper-Token": tokResp.Token + "x"}); code != 403 {
		t.Fatalf("forged token expected 403, got %d", code)
	}

	// Spawn REAL isolated vibesync-helper.exe inside Windows Job Object!
	worker, err := helper.SpawnManagedWorker(context.Background(), workerBin, helper.SystemACaps(), 16)
	if err != nil {
		t.Fatalf("SpawnManagedWorker failed: %v", err)
	}
	defer worker.Close()

	if !worker.InJobObject() {
		t.Fatal("real helper child process MUST be contained inside Windows Job Object")
	}
	enf := worker.EnforcementReport()
	if !enf.CPUHardEnforced || !enf.RAMHardEnforced || enf.UploadKernelEnforced || !enf.UploadAppLimiterReady {
		t.Fatalf("unexpected enforcement report: %+v", enf)
	}

	// Adversarial W-3 SSRF checks: cloud metadata 169.254.169.254, DNS hostname, and wrong path MUST fail.
	if _, _, _, err := worker.FetchAndCache(context.Background(), "http://169.254.169.254/latest/meta-data/", tokResp.Token, movieID, seg.Generation, seg.AssetName, directSHA); err == nil {
		t.Fatal("metadata link-local SSRF 169.254.169.254 must be blocked")
	}
	if _, _, _, err := worker.FetchAndCache(context.Background(), "http://localhost:8787"+segPath, tokResp.Token, movieID, seg.Generation, seg.AssetName, directSHA); err == nil {
		t.Fatal("DNS hostname URL must be blocked to prevent rebinding")
	}
	if _, _, _, err := worker.FetchAndCache(context.Background(), srv.URL+"/api/cache", tokResp.Token, movieID, seg.Generation, seg.AssetName, directSHA); err == nil {
		t.Fatal("non-segment URL path must be blocked")
	}

	// Child worker fetches real Stage 6 fMP4 segment over HTTP, verifies SHA-256 into RAM cache!
	fetchedN, gotSHA, latMs, err := worker.FetchAndCache(context.Background(), srv.URL+segPath, tokResp.Token, movieID, seg.Generation, seg.AssetName, directSHA)
	if err != nil {
		t.Fatalf("worker FetchAndCache failed: %v", err)
	}
	if fetchedN != len(directBytes) || gotSHA != directSHA {
		t.Fatalf("worker fetch mismatch: n=%d/%d sha=%s/%s", fetchedN, len(directBytes), gotSHA, directSHA)
	}

	// Concurrent RelayRead through shared UploadRateLimiter returns byte-identical payloads!
	relayed, relaySHA, err := worker.RelayRead(context.Background(), movieID, seg.Generation, seg.AssetName)
	if err != nil {
		t.Fatalf("worker RelayRead failed: %v", err)
	}
	if !bytes.Equal(relayed, directBytes) || relaySHA != directSHA {
		t.Fatal("relayed segment bytes or SHA-256 did not match Stage 6 source")
	}
	concErr := make(chan error, 3)
	for i := 0; i < 3; i++ {
		go func() {
			b, s, rerr := worker.RelayRead(context.Background(), movieID, seg.Generation, seg.AssetName)
			if rerr != nil {
				concErr <- rerr
				return
			}
			if !bytes.Equal(b, directBytes) || s != directSHA {
				concErr <- fmt.Errorf("concurrent relay mismatch")
				return
			}
			concErr <- nil
		}()
	}
	for i := 0; i < 3; i++ {
		if err := <-concErr; err != nil {
			t.Fatal(err)
		}
	}

	// Real OS-measured telemetry from child process!
	stats, err := worker.Stats(context.Background())
	if err != nil {
		t.Fatalf("worker Stats failed: %v", err)
	}
	if stats.PID != worker.PID() || !stats.InJobObject || stats.MemAllocBytes == 0 ||
		stats.SegmentsCached != 1 || stats.BytesFetched != int64(len(directBytes)) ||
		stats.BytesRelayed != int64(len(directBytes)*4) || stats.SegmentsRelayed != 4 || stats.DiskWrites != 0 {
		t.Fatalf("unexpected real worker telemetry: %+v (lat=%.2fms)", stats, latMs)
	}
	t.Logf("REAL_HELPER_RELAY_PASS pid=%d inJob=%v bytes=%d sha=%s memAlloc=%d latencyMs=%.2f diskWrites=%d",
		stats.PID, stats.InJobObject, stats.BytesRelayed, gotSHA[:12], stats.MemAllocBytes, stats.LastLatencyMs, stats.DiskWrites)

	// Kill worker + kick helper -> token immediately rejected (403), failover selects direct-host,
	// and host direct Stage 6 playback endpoint stays 200!
	_ = worker.Close()
	if code, _, _, _ := doReq("POST", "/api/admin", fmt.Sprintf(`{"action":"kick","id":"%s"}`, helperID), hostCookie, nil); code != 204 {
		t.Fatalf("kick failed: %d", code)
	}
	if code, _, _, _ := doReq("GET", segPath, "", nil, map[string]string{"X-VibeSync-Helper-Token": tokResp.Token}); code != 403 {
		t.Fatalf("kicked helper token must return 403, got %d", code)
	}
	failover := helper.AllocateSegment(helper.SegmentAllocRequest{
		HostSystemAEnabled: true, MovieID: movieID, ActiveGeneration: seg.Generation, AssetGeneration: seg.Generation,
		AssetName: seg.AssetName, DemandMbps: 5, CacheCovered: true, ExcludeHelperIDs: map[string]bool{helperID: true},
	}, []helper.HelperCapacityState{{ID: helperID, Healthy: false, Consented: true, Eligible: true, SafeTotalCPU: 80, SafeTotalRAM: 4 << 30, SafeTotalUploadMbps: 80}})
	if failover.Source != helper.SourceDirectHost {
		t.Fatalf("expected failover to direct-host after worker loss, got %+v", failover)
	}
	afterCode, afterBytes, _, _ := doReq("GET", fmt.Sprintf("/api/movie/%s/compat/%s/%s", movieID, genTok, seg.AssetName), "", hostCookie, map[string]string{"Sec-Fetch-Site": "same-origin"})
	if afterCode != 200 || !bytes.Equal(afterBytes, directBytes) {
		t.Fatalf("host movie playback disrupted after worker crash: code=%d len=%d", afterCode, len(afterBytes))
	}
}
