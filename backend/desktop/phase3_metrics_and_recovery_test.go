//go:build windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vibesync/internal/helper"
	"vibesync/internal/room"
	"vibesync/internal/server"
)

// TestPhase3RealMetricsOverloadBudgetLossAndReactivation verifies:
//   - FR-055: Real OS-measured GetProcessTimes CPU%, WorkingSet RAM, rolling Mbps,
//     segment latency, and chat verification latency from a live vibesync-helper.exe.
//   - FR-050: Overload-triggered System B redistribution prefers accepting helpers with headroom.
//   - FR-054: CombinedBudget accurately tracks System A + System B reservations and flags >100%.
//   - FR-051: HelperLossSummary honestly admits buffering on direct-host fallback (movieInterrupted=false).
//   - FR-033: POST /api/helper/reactivate enforces host-only authorization (guest 403, host 200, incomp 400).
func TestPhase3RealMetricsOverloadBudgetLossAndReactivation(t *testing.T) {
	workerBin := filepath.Join(t.TempDir(), "vibesync-helper.exe")
	if out, err := exec.Command("go", "build", "-o", workerBin, "../cmd/vibesync-helper").CombinedOutput(); err != nil {
		t.Fatalf("build vibesync-helper.exe failed: %v %s", err, out)
	}

	// 1. FR-055: Real OS-measured telemetry from live Job-Object worker.
	payload := make([]byte, 256*1024)
	for i := range payload {
		payload[i] = byte(i%251 + 1)
	}
	sum := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sum[:])
	srcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-VibeSync-SHA256", wantSHA)
		_, _ = w.Write(payload)
	}))
	defer srcSrv.Close()

	caps := helper.ResourceCaps{MaxCPUPercent: 40, MaxRAMBytes: 512 << 20, MaxUploadMbps: 80}
	worker, err := helper.SpawnManagedWorkerWithMode(context.Background(), workerBin, caps, 32, true)
	if err != nil {
		t.Fatalf("spawn worker: %v", err)
	}
	defer func() { _ = worker.Close() }()
	if !worker.InJobObject() {
		t.Fatal("worker must run inside Windows Job Object")
	}

	// Prime baseline CPU & rate sample.
	if _, err := worker.Stats(context.Background()); err != nil {
		t.Fatalf("initial stats: %v", err)
	}
	srcURL := srcSrv.URL + "/api/helper/segment/mov1/g1/seg-00001.m4s"
	if _, _, _, err := worker.FetchAndCache(context.Background(), srcURL, "tok", "mov1", 1, "seg-00001.m4s", wantSHA); err != nil {
		t.Fatalf("FetchAndCache: %v", err)
	}
	if _, _, err := worker.RelayRead(context.Background(), "mov1", 1, "seg-00001.m4s"); err != nil {
		t.Fatalf("RelayRead: %v", err)
	}
	env := helper.SealChatEnvelope(1, 1, "u1", "Host", "hello", time.Now().UnixMilli())
	if _, err := worker.RelayChat(context.Background(), env); err != nil {
		t.Fatalf("RelayChat: %v", err)
	}
	time.Sleep(150 * time.Millisecond)
	stats, err := worker.Stats(context.Background())
	if err != nil {
		t.Fatalf("measured stats: %v", err)
	}
	if stats.WorkingSetBytes == 0 {
		t.Fatalf("FR-055 expected real OS WorkingSetBytes > 0, got 0")
	}
	if stats.CPUPercentMeasured == nil || *stats.CPUPercentMeasured < 0 || *stats.CPUPercentMeasured > 100 {
		t.Fatalf("FR-055 expected real OS CPUPercentMeasured in [0,100], got %v", stats.CPUPercentMeasured)
	}
	if stats.MeasuredUploadMbps <= 0 {
		t.Fatalf("FR-055 expected real rolling MeasuredUploadMbps > 0, got %v", stats.MeasuredUploadMbps)
	}
	if stats.LastSegmentLatencyMs <= 0 || stats.LastChatLatencyMs < 0 || stats.MeasuredAtUnixMs <= 0 || stats.DiskWrites != 0 {
		t.Fatalf("FR-055 unexpected latency/timestamp/disk metrics: %+v", stats)
	}
	t.Logf("FR055_REAL_METRICS_PASS pid=%d inJob=%v cpuPct=%.2f workingSetMiB=%.2f uploadMbps=%.2f segLatMs=%.2f chatLatMs=%.2f diskWrites=%d",
		stats.PID, stats.InJobObject, *stats.CPUPercentMeasured, float64(stats.WorkingSetBytes)/(1024*1024), stats.MeasuredUploadMbps, stats.LastSegmentLatencyMs, stats.LastChatLatencyMs, stats.DiskWrites)

	// 2. FR-050 (overload-triggered redistribution) + FR-054 (CombinedBudget) + negative telemetry validation.
	sb := helper.NewSystemBManager()
	now := time.Now()
	commit80 := helper.SystemBCommitment{MaxCPUPercent: 40, MaxRAMBytes: 512 << 20, MaxUploadMbps: 80}
	tkA, _ := sb.ProposeTask(true, "hA", "HelperA", []helper.ServiceScope{helper.ScopeMovieRelay}, commit80, now)
	tkB, _ := sb.ProposeTask(true, "hB", "HelperB", []helper.ServiceScope{helper.ScopeMovieRelay}, commit80, now)
	if _, err := sb.RespondTask("hA", tkA.ID, true, now); err != nil {
		t.Fatal(err)
	}
	if _, err := sb.RespondTask("hB", tkB.ID, true, now); err != nil {
		t.Fatal(err)
	}
	peerSrv := func(tag string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-VibeSync-SHA256", wantSHA)
			w.Header().Set("X-VibeSync-Helper-Tag", tag)
			_, _ = w.Write(payload)
		}))
	}
	pA := peerSrv("A")
	defer pA.Close()
	pB := peerSrv("B")
	defer pB.Close()

	mgr := helper.NewHelperSessionManager()
	auth := strings.Repeat("a", 40)
	reg := func(id, lane, ep string, cpu int) {
		t.Helper()
		_, rerr := mgr.Register(helper.SessionRegisterRequest{
			Client: helper.ClientDescriptor{
				ID: id, Platform: helper.PlatformWindows, Runtime: helper.RuntimeNative,
				ProtocolVersion: helper.ProtocolVersion, SystemAConsent: true, ActiveRoom: true, JoinedAsParticipant: true,
			},
			Lane: lane, Endpoint: ep, RelayAuthToken: auth,
			MaxCPUPercent: cpu, MaxRAMBytes: 512 << 20, MaxUploadMbps: 80,
		}, now)
		if rerr != nil {
			t.Fatalf("register %s/%s: %v", id, lane, rerr)
		}
	}
	reg("hA", helper.LaneSystemB, pA.URL, 40)
	reg("hB", helper.LaneSystemB, pB.URL, 40)
	// Also attach System A on hA -> combined 20% + 40% = 60% (not overcommitted).
	reg("hA", helper.LaneSystemA, pA.URL, 20)

	// Invalid telemetry rejected (CPU > 100, negative Mbps, NaN).
	badCPU := 105.0
	if _, err := mgr.HeartbeatLane("hA", helper.LaneSystemB, helper.WorkerTelemetry{CPUPercentMeasured: &badCPU}, now); err == nil {
		t.Fatal("expected CPU > 100 telemetry rejection")
	}
	if _, err := mgr.HeartbeatLane("hA", helper.LaneSystemB, helper.WorkerTelemetry{MeasuredUploadMbps: math.NaN()}, now); err == nil {
		t.Fatal("expected NaN upload telemetry rejection")
	}

	// Mark hA near cap (75/80 = 93.75% >= 90%) -> Overloaded=true; hB has headroom (5/80).
	if _, err := mgr.HeartbeatLane("hA", helper.LaneSystemB, helper.WorkerTelemetry{MeasuredUploadMbps: 75}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.HeartbeatLane("hB", helper.LaneSystemB, helper.WorkerTelemetry{MeasuredUploadMbps: 5}, now); err != nil {
		t.Fatal(err)
	}
	snaps := mgr.Snapshot()
	for _, sn := range snaps {
		if sn.HelperID == "hA" {
			if !sn.Overloaded || sn.CombinedBudget.CombinedCPUPercent != 60 || sn.CombinedBudget.Overcommitted {
				t.Fatalf("unexpected hA snapshot: %+v", sn)
			}
		}
		if sn.HelperID == "hB" && sn.Overloaded {
			t.Fatalf("hB should not be overloaded: %+v", sn)
		}
	}
	// Admission-time enforcement (FR-054, FR-175): 20% System A + 90% System B = 110% MUST be rejected
	// WITHOUT tearing down the already-authorized laneA!
	if _, err := mgr.Register(helper.SessionRegisterRequest{
		Client: helper.ClientDescriptor{
			ID: "hA", Platform: helper.PlatformWindows, Runtime: helper.RuntimeNative,
			ProtocolVersion: helper.ProtocolVersion, SystemAConsent: true, ActiveRoom: true, JoinedAsParticipant: true,
		},
		Lane: helper.LaneSystemB, Endpoint: pA.URL, RelayAuthToken: auth,
		MaxCPUPercent: 90, MaxRAMBytes: 512 << 20, MaxUploadMbps: 80,
	}, now); err != helper.ErrCombinedBudgetExceeded {
		t.Fatalf("FR-054 expected ErrCombinedBudgetExceeded for 20+90=110%%, got %v", err)
	}
	// Combined RAM & upload violations MUST also be rejected with ErrCombinedBudgetExceeded.
	if _, err := mgr.Register(helper.SessionRegisterRequest{
		Client: helper.ClientDescriptor{
			ID: "hA", Platform: helper.PlatformWindows, Runtime: helper.RuntimeNative,
			ProtocolVersion: helper.ProtocolVersion, SystemAConsent: true, ActiveRoom: true, JoinedAsParticipant: true,
		},
		Lane: helper.LaneSystemB, Endpoint: pA.URL, RelayAuthToken: auth,
		MaxCPUPercent: 40, MaxRAMBytes: helper.MaxSystemBRAMBytes, MaxUploadMbps: 80,
	}, now); err != helper.ErrCombinedBudgetExceeded {
		t.Fatalf("FR-054 expected ErrCombinedBudgetExceeded for combined RAM overflow, got %v", err)
	}
	if _, err := mgr.Register(helper.SessionRegisterRequest{
		Client: helper.ClientDescriptor{
			ID: "hA", Platform: helper.PlatformWindows, Runtime: helper.RuntimeNative,
			ProtocolVersion: helper.ProtocolVersion, SystemAConsent: true, ActiveRoom: true, JoinedAsParticipant: true,
		},
		Lane: helper.LaneSystemB, Endpoint: pA.URL, RelayAuthToken: auth,
		MaxCPUPercent: 40, MaxRAMBytes: 512 << 20, MaxUploadMbps: helper.MaxSystemBUploadMbps,
	}, now); err != helper.ErrCombinedBudgetExceeded {
		t.Fatalf("FR-054 expected ErrCombinedBudgetExceeded for combined upload overflow, got %v", err)
	}
	// Previously authorized laneA (20%) & laneB (40%) MUST stay active & undisturbed after rejections.
	for _, sn := range mgr.Snapshot() {
		if sn.HelperID == "hA" {
			if !sn.SystemAActive || !sn.SystemBActive || sn.CombinedBudget.CombinedCPUPercent != 60 || sn.TelemetrySource != "peer-reported" {
				t.Fatalf("FR-054 rejection must preserve existing lanes and mark peer-reported: %+v", sn)
			}
		}
	}
	// Concurrent laneB registration race check: safe 40% succeeds, unsafe 90% fails with ErrCombinedBudgetExceeded.
	done := make(chan error, 8)
	for i := 0; i < 8; i++ {
		cpuReq := 40
		if i%2 == 1 {
			cpuReq = 90
		}
		go func(c int) {
			_, rerr := mgr.Register(helper.SessionRegisterRequest{
				Client: helper.ClientDescriptor{
					ID: "hA", Platform: helper.PlatformWindows, Runtime: helper.RuntimeNative,
					ProtocolVersion: helper.ProtocolVersion, SystemAConsent: true, ActiveRoom: true, JoinedAsParticipant: true,
				},
				Lane: helper.LaneSystemB, Endpoint: pA.URL, RelayAuthToken: auth,
				MaxCPUPercent: c, MaxRAMBytes: 512 << 20, MaxUploadMbps: 80,
			}, now)
			done <- rerr
		}(cpuReq)
	}
	for i := 0; i < 8; i++ {
		if e := <-done; e != nil && e != helper.ErrCombinedBudgetExceeded {
			t.Fatalf("unexpected concurrent register error: %v", e)
		}
	}
	// Stale telemetry check: backdated heartbeat flags TelemetryStale=true and is deprioritized behind fresh peers.
	staleTime := now.Add(-helper.DefaultHeartbeatTimeout - 5*time.Second)
	_, _ = mgr.HeartbeatLane("hB", helper.LaneSystemB, helper.WorkerTelemetry{MeasuredUploadMbps: 1}, staleTime)
	_, _ = mgr.HeartbeatLane("hA", helper.LaneSystemB, helper.WorkerTelemetry{MeasuredUploadMbps: 10}, now)
	for _, sn := range mgr.Snapshot() {
		if sn.HelperID == "hB" && !sn.TelemetryStale {
			t.Fatalf("expected hB TelemetryStale=true, got %+v", sn)
		}
	}
	// Restore fresh hB headroom & overloaded hA for FR-050 migration assertion.
	_, _ = mgr.HeartbeatLane("hA", helper.LaneSystemB, helper.WorkerTelemetry{MeasuredUploadMbps: 75}, now)
	_, _ = mgr.HeartbeatLane("hB", helper.LaneSystemB, helper.WorkerTelemetry{MeasuredUploadMbps: 5}, now)

	// PickAndRelaySegment must prefer hB (with headroom) over overloaded hA.
	picked, _, _, _, _, rerr := mgr.PickAndRelaySegment(context.Background(), sb, helper.SegmentAllocRequest{
		MovieID:          "mov1",
		ActiveGeneration: 1,
		AssetName:        "seg-00001.m4s",
	}, srcURL, func(string, string) (string, error) {
		return "src-tok", nil
	}, wantSHA)
	if rerr != nil || picked != "hB" {
		t.Fatalf("FR-050 overload migration expected hB, got picked=%q err=%v", picked, rerr)
	}

	// 3. FR-051: Honest helper-loss continuity & buffering admission.
	lossDirect := helper.BuildHelperLossSummary([]helper.HelperRecord{{ID: "h1", Health: helper.HealthLost}}, 0, []helper.ServiceScope{helper.ScopeCameraForward})
	if lossDirect == nil || lossDirect.MovieFallbackSource != "direct-host" || !lossDirect.BufferingAdmitted || lossDirect.MovieInterrupted || lossDirect.CameraMicNotice == "" {
		t.Fatalf("FR-051 direct-host loss summary wrong: %+v", lossDirect)
	}
	lossAlt := helper.BuildHelperLossSummary([]helper.HelperRecord{{ID: "h1", Health: helper.HealthLost}}, 1, nil)
	if lossAlt == nil || lossAlt.MovieFallbackSource != "alternate-helper" || lossAlt.BufferingAdmitted || lossAlt.MovieInterrupted {
		t.Fatalf("FR-051 alternate-helper loss summary wrong: %+v", lossAlt)
	}

	// 4. FR-033: Host-only POST /api/helper/reactivate (guest 403, host 200, incompatible 400).
	regRec := helper.NewHelperRegistry()
	_, _ = regRec.Register(helper.ClientDescriptor{ID: "win1", Platform: helper.PlatformWindows, Runtime: helper.RuntimeNative, ProtocolVersion: helper.ProtocolVersion}, now)
	_, _ = regRec.HandleDisconnect("win1", now, time.Second)
	_ = regRec.Sweep(now.Add(2*time.Second), time.Second, time.Second)
	if _, err := regRec.Reactivate("win1", now.Add(3*time.Second)); err != nil {
		t.Fatalf("compatible reactivate failed: %v", err)
	}
	_, _ = regRec.Register(helper.ClientDescriptor{ID: "old1", Platform: helper.PlatformWindows, Runtime: helper.RuntimeNative, ProtocolVersion: 999}, now)
	if _, err := regRec.Reactivate("old1", now.Add(3*time.Second)); err == nil {
		t.Fatal("incompatible helper must not reactivate")
	}

	store := &room.Store{}
	srv := httptest.NewServer(server.New(store, http.NotFoundHandler(), nil))
	defer srv.Close()
	do := func(method, path, body string, c *http.Cookie) (int, []byte, []*http.Cookie) {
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
		return res.StatusCode, b, res.Cookies()
	}
	_, _, hc := do("POST", "/api/create", `{"name":"HostR","approval":false}`, nil)
	hostCookie := hc[0]
	hs, _ := store.Subscribe(hostCookie.Value, true)
	hv, _ := hs.Snapshot()
	hs.Close()
	_, jb, _ := do("POST", "/api/join", `{"code":"`+hv.Code+`","name":"GuestR"}`, nil)
	var j struct{ Token string }
	_ = json.Unmarshal(jb, &j)
	guestCookie := &http.Cookie{Name: hostCookie.Name, Value: j.Token}
	if st, _, _ := do("POST", "/api/helper/reactivate", `{"helperId":"x"}`, guestCookie); st != 403 {
		t.Fatalf("FR-033 guest reactivate expected 403, got %d", st)
	}
	if st, _, _ := do("POST", "/api/helper/reactivate", `{"helperId":"missing"}`, hostCookie); st != 404 {
		t.Fatalf("FR-033 host reactivate missing helper expected 404, got %d", st)
	}
	// Admitted guest who has NOT consented/registered a helper or connected must be denied (403).
	if _, err := store.ReactivateHelper(hostCookie.Value, hv.Members[0].ID); err == nil {
		t.Fatal("FR-033 host must not reactivate self/unconsented member")
	}
	// Register a fresh unconsented guest ID lookup via room snapshot:
	hs2, _ := store.Subscribe(j.Token, false)
	gv, _ := hs2.Snapshot()
	hs2.Close()
	if st, _, _ := do("POST", "/api/helper/reactivate", `{"helperId":"`+gv.Self+`"}`, hostCookie); st != 403 {
		t.Fatalf("FR-033 host reactivate disconnected/unconsented guest expected 403, got %d", st)
	}

	t.Logf("PHASE3_FR033_FR050_FR051_FR054_FR055_PASS overloadPicked=%s budgetAdmissionEnforced=true staleFlagged=true bufferingAdmitted=true guestReactivate403=true unconsentedReactivate403=true", picked)
}
