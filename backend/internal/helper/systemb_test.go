package helper

import (
	"errors"
	"math"
	"testing"
	"time"
)

func TestSystemBConsentLifecycleAndNoSilentReenable(t *testing.T) {
	mgr := NewSystemBManager()
	now := time.Unix(1700000000, 0)

	commit := SystemBCommitment{MaxCPUPercent: 40, MaxRAMBytes: 2 * 1024 * 1024 * 1024, MaxUploadMbps: 80}
	// Non-host cannot propose.
	if _, err := mgr.ProposeTask(false, "g1", "Guest1", []ServiceScope{ScopeCameraForward}, commit, now); !errors.Is(err, ErrHostOnly) {
		t.Fatalf("expected ErrHostOnly, got %v", err)
	}
	// Proposed task gets ZERO share before acceptance.
	task, err := mgr.ProposeTask(true, "g1", "Guest1", []ServiceScope{ScopeCameraForward}, commit, now)
	if err != nil || task.Status != StatusProposed || task.NormalizedSharePct != 0 || task.WorkerRunning {
		t.Fatalf("unexpected proposed task: %+v err=%v", task, err)
	}
	// Forged acceptance by host or another guest MUST fail.
	for _, forger := range []string{"host", "g2", ""} {
		if _, err := mgr.RespondTask(forger, task.ID, true, now); !errors.Is(err, ErrTaskForbidden) {
			t.Fatalf("forger %q expected ErrTaskForbidden, got %v", forger, err)
		}
	}
	// Target helper explicitly accepts -> 100% single-helper share; independent of System A 20%/1GB/50Mbps!
	acc, err := mgr.RespondTask("g1", task.ID, true, now)
	if err != nil || acc.Status != StatusAccepted || acc.NormalizedSharePct != 100.0 || acc.Commitment.MaxCPUPercent != 40 || acc.Commitment.MaxUploadMbps != 80 {
		t.Fatalf("unexpected accepted task: %+v err=%v", acc, err)
	}
	// Withdraw while continuing to watch -> share cleared, cannot be re-enabled by RespondTask.
	wd, err := mgr.WithdrawTask("g1", task.ID, "battery low", now)
	if err != nil || wd.Status != StatusWithdrawn || wd.NormalizedSharePct != 0 {
		t.Fatalf("unexpected withdrawn task: %+v err=%v", wd, err)
	}
	if _, err := mgr.RespondTask("g1", task.ID, true, now); !errors.Is(err, ErrInvalidTaskState) {
		t.Fatalf("withdrawn task must not re-enable silently, got %v", err)
	}
	// Rejected task also cannot be re-enabled.
	t2, _ := mgr.ProposeTask(true, "g2", "Guest2", []ServiceScope{ScopeMicForward}, commit, now)
	rej, err := mgr.RespondTask("g2", t2.ID, false, now)
	if err != nil || rej.Status != StatusRejected {
		t.Fatalf("unexpected rejected task: %+v err=%v", rej, err)
	}
	if _, err := mgr.RespondTask("g2", t2.ID, true, now); !errors.Is(err, ErrInvalidTaskState) {
		t.Fatalf("rejected task must not re-enable silently, got %v", err)
	}
}

func TestSystemBEqualAndCustomWeightsAC081(t *testing.T) {
	mgr := NewSystemBManager()
	now := time.Unix(1700000000, 0)
	c := SystemBCommitment{MaxCPUPercent: 35, MaxRAMBytes: 1536 * 1024 * 1024, MaxUploadMbps: 70}

	var ids []string
	for _, g := range []string{"g1", "g2", "g3"} {
		tk, err := mgr.ProposeTask(true, g, g, []ServiceScope{ScopeCameraForward}, c, now)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := mgr.RespondTask(g, tk.ID, true, now); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, tk.ID)
	}

	// Equal mode across 3 helpers sums to exactly 100.0%.
	eq, err := mgr.SetDistribution(true, ScopeCameraForward, DistEqual, nil)
	if err != nil || eq.TotalPct != 100.0 || len(eq.SharesPct) != 3 {
		t.Fatalf("unexpected equal dist: %+v err=%v", eq, err)
	}
	sumEq := 0.0
	for _, v := range eq.SharesPct {
		if v < 33.3 || v > 33.4 {
			t.Fatalf("expected ~33.33%% each, got %+v", eq.SharesPct)
		}
		sumEq += v
	}
	if math.Abs(sumEq-100.0) > 0.01 {
		t.Fatalf("equal sum != 100: %v", sumEq)
	}

	// AC-081 exact example: custom weights 40/50/45 normalize to 100.0%.
	cust, err := mgr.SetDistribution(true, ScopeCameraForward, DistCustom, map[string]float64{
		ids[0]: 40, ids[1]: 50, ids[2]: 45,
	})
	if err != nil || cust.TotalPct != 100.0 {
		t.Fatalf("unexpected custom dist: %+v err=%v", cust, err)
	}
	sumC := cust.SharesPct[ids[0]] + cust.SharesPct[ids[1]] + cust.SharesPct[ids[2]]
	if math.Abs(sumC-100.0) > 0.01 {
		t.Fatalf("custom sum != 100: %+v (%v)", cust.SharesPct, sumC)
	}
	if math.Abs(cust.SharesPct[ids[0]]-29.63) > 0.02 || math.Abs(cust.SharesPct[ids[1]]-37.04) > 0.02 || math.Abs(cust.SharesPct[ids[2]]-33.33) > 0.02 {
		t.Fatalf("unexpected 40/50/45 normalization: %+v", cust.SharesPct)
	}

	// Adversarial weights rejected.
	for _, bad := range []float64{0, -10, math.NaN(), math.Inf(1)} {
		if _, err := mgr.SetDistribution(true, ScopeCameraForward, DistCustom, map[string]float64{ids[0]: bad, ids[1]: 50, ids[2]: 45}); !errors.Is(err, ErrInvalidWeight) {
			t.Fatalf("bad weight %v expected ErrInvalidWeight, got %v", bad, err)
		}
	}
	// Non-host rejected.
	if _, err := mgr.SetDistribution(false, ScopeCameraForward, DistEqual, nil); !errors.Is(err, ErrHostOnly) {
		t.Fatalf("expected ErrHostOnly, got %v", err)
	}
}

func TestSystemBDynamicAdjustReconsentAndSystemAIndependence(t *testing.T) {
	mgr := NewSystemBManager()
	now := time.Unix(1700000000, 0)
	c := SystemBCommitment{MaxCPUPercent: 50, MaxRAMBytes: 2 * 1024 * 1024 * 1024, MaxUploadMbps: 100}

	tk, err := mgr.ProposeTask(true, "g1", "Guest1", []ServiceScope{ScopeMovieRelay, ScopeCameraForward}, c, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.RespondTask("g1", tk.ID, true, now); err != nil {
		t.Fatal(err)
	}

	// AC-082: narrowing to camera-only and reducing commitment stays accepted cleanly.
	smaller := SystemBCommitment{MaxCPUPercent: 30, MaxRAMBytes: 1024 * 1024 * 1024, MaxUploadMbps: 60}
	adj, err := mgr.AdjustTask(true, tk.ID, []ServiceScope{ScopeCameraForward}, &smaller, nil, now)
	if err != nil || adj.Status != StatusAccepted || len(adj.Scopes) != 1 || adj.Scopes[0] != ScopeCameraForward {
		t.Fatalf("expected narrow to camera-only to stay accepted: %+v err=%v", adj, err)
	}

	// Expanding scope or increasing commitment beyond accepted forces fresh consent!
	exp, err := mgr.AdjustTask(true, tk.ID, []ServiceScope{ScopeCameraForward, ScopeMicForward}, nil, nil, now)
	if err != nil || exp.Status != StatusProposed || !exp.RequiresFreshConsent {
		t.Fatalf("scope expansion must require fresh consent: %+v err=%v", exp, err)
	}
	// Accept expanded scope, then test increasing commitment > accepted.
	if _, err := mgr.RespondTask("g1", tk.ID, true, now); err != nil {
		t.Fatal(err)
	}
	bigger := SystemBCommitment{MaxCPUPercent: 80, MaxRAMBytes: 2 * 1024 * 1024 * 1024, MaxUploadMbps: 100}
	exp2, err := mgr.AdjustTask(true, tk.ID, nil, &bigger, nil, now)
	if err != nil || exp2.Status != StatusProposed || !exp2.RequiresFreshConsent {
		t.Fatalf("commitment increase must require fresh consent: %+v err=%v", exp2, err)
	}

	// FR-174 / FR-179: Turning System A OFF never touches accepted System B task or System B caps.
	if _, err := mgr.RespondTask("g1", tk.ID, true, now); err != nil {
		t.Fatal(err)
	}
	vOff := mgr.Snapshot(false, "")
	if vOff.SystemAEnabled || !vOff.IndependentControl || !vOff.IndependentCaps || vOff.SystemBWorkersRunning {
		t.Fatalf("unexpected concurrent view: %+v", vOff)
	}
	if len(vOff.SystemBTasks) != 1 || vOff.SystemBTasks[0].Status != StatusAccepted || vOff.SystemBTasks[0].Commitment.MaxUploadMbps != 100 {
		t.Fatalf("System A OFF must preserve accepted System B task and caps: %+v", vOff.SystemBTasks)
	}

	// Member removal cancels assignments immediately.
	mgr.OnMemberRemoved("g1", "kicked", now)
	after := mgr.Snapshot(true, "")
	if after.SystemBTasks[0].Status != StatusCancelled || after.SystemBTasks[0].NormalizedSharePct != 0 {
		t.Fatalf("member removal must cancel task: %+v", after.SystemBTasks[0])
	}

	// SB-2: Overlapping active proposal for same helper+scope rejected.
	pA, err := mgr.ProposeTask(true, "g9", "Guest9", []ServiceScope{ScopeCameraForward}, c, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.ProposeTask(true, "g9", "Guest9", []ServiceScope{ScopeCameraForward, ScopeMicForward}, c, now); !errors.Is(err, ErrTaskOverlap) {
		t.Fatalf("expected ErrTaskOverlap for duplicate helper+scope, got %v", err)
	}
	// SB-3: Concurrent adjust/distribute/snapshot stress under -race.
	if _, err := mgr.RespondTask("g9", pA.ID, true, now); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{}, 3)
	go func() {
		defer func() { done <- struct{}{} }()
		for i := 0; i < 40; i++ {
			w := float64(i + 1)
			_, _ = mgr.AdjustTask(true, pA.ID, nil, nil, &w, now)
		}
	}()
	go func() {
		defer func() { done <- struct{}{} }()
		for i := 0; i < 40; i++ {
			_, _ = mgr.SetDistribution(true, ScopeCameraForward, DistEqual, nil)
		}
	}()
	go func() {
		defer func() { done <- struct{}{} }()
		for i := 0; i < 40; i++ {
			_ = mgr.Snapshot(i%2 == 0, "")
		}
	}()
	for i := 0; i < 3; i++ {
		<-done
	}
	// Proposed expansion with newWeight must not pollute custom weights map.
	wBad := 99.0
	if _, err := mgr.AdjustTask(true, pA.ID, []ServiceScope{ScopeCameraForward, ScopeChatDelivery}, nil, &wBad, now); err != nil {
		t.Fatal(err)
	}
	if snap := mgr.Snapshot(false, ""); snap.Distributions["camera-forward"].TotalPct != 0 {
		t.Fatalf("expanded task awaiting re-consent must hold zero share: %+v", snap.Distributions)
	}
}
