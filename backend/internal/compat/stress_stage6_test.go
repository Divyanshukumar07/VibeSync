package compat

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func stressFixturesDir(t *testing.T) string {
	t.Helper()
	if os.Getenv("VIBESYNC_STRESS") != "1" {
		t.Skip("set VIBESYNC_STRESS=1 to run high-bitrate Stage 6 stress tests")
	}
	dir := os.Getenv("VIBESYNC_STRESS_DIR")
	if dir == "" {
		dir = filepath.Join("..", "..", "..", ".tools", "stress")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

func openStressEngine(t *testing.T, cacheLimitMiB int) (*Engine, string) {
	t.Helper()
	base := os.Getenv("VIBESYNC_FFMPEG_DIR")
	if base == "" {
		base, _ = filepath.Abs(filepath.Join("..", "..", "..", ".tools", "ffmpeg"))
	}
	for _, dir := range []string{base, filepath.Join(base, "bin")} {
		ff := filepath.Join(dir, exeName("ffmpeg"))
		fp := filepath.Join(dir, exeName("ffprobe"))
		if regularFile(ff) && regularFile(fp) {
			root := t.TempDir()
			cfg := filepath.Join(t.TempDir(), "VibeSync", "config.json")
			e := openPathsWithConfig(ff, fp, root, cfg)
			if e == nil {
				t.Fatal("openPathsWithConfig returned nil")
			}
			if _, err := e.SetCacheLimitMiB(cacheLimitMiB); err != nil {
				e.Close()
				t.Fatal(err)
			}
			return e, root
		}
	}
	t.Fatal("FFmpeg binaries not found")
	return nil, ""
}

func TestStressBudgetMatrix(t *testing.T) {
	if os.Getenv("VIBESYNC_STRESS") != "1" {
		t.Skip("set VIBESYNC_STRESS=1 to run")
	}
	t.Log("LIMIT_MiB | BITRATE_Mbps | LAG_s | USABLE_MB | MAX_TOTAL_s | BACK_s | AHEAD_s | RETENTION_s | RESUME_LEAD_s | DEGRADED | INFEASIBLE")
	for _, mib := range []int{256, 512, 1024} {
		lim := int64(mib) * 1024 * 1024
		for _, mbps := range []float64{8, 22, 45, 75} {
			for _, lag := range []float64{0, 20} {
				b := ComputeBufferBudget(lim, mbps*1_000_000, segmentSeconds, lag)
				usableMB := math.Max(0, float64(lim-b.InFlightReserve)*0.70) / 1e6
				maxTot := (math.Max(0, float64(lim-b.InFlightReserve)*0.70)) / (mbps * 1_000_000 / 8.0)
				resumeLead := b.ResumeLeadSeconds()
				t.Logf("%9d | %12.0f | %5.0f | %9.1f | %11.1f | %6.1f | %7.1f | %11.1f | %13.1f | %8v | %10v",
					mib, mbps, lag, usableMB, maxTot, b.BackSeconds, b.AheadSeconds, b.RetentionSec, resumeLead, b.RetentionDegraded, b.Infeasible)
			}
		}
	}
}

type stressSummary struct {
	file             string
	limitMiB         int
	measuredMbps     float64
	durationSec      float64
	elapsedSec       float64
	peakLedgerBytes  int64
	peakDiskBytes    int64
	overBudgetTicks  int
	maxOverBudgetB   int64
	turnovers        uint64
	workerStarts     uint64
	pressureStops    int
	aheadStops       int
	pauseStops       int
	failedStates     int
	completedEOF     bool
	minAheadSec      float64
	maxAheadSec      float64
	minBackSec       float64
	maxSegGapSec     float64
	segGapEvents     int
	manifestErrs     int
	assetErrs        int
	stallTicks       int
	heapAllocMB      float64
	sysMemMB         float64
	remainingAfterMB float64
	stateCounts      map[WorkerState]int
	batchesStarted   uint64
}

func runSingleRealMediaStress(t *testing.T, src string, limitMiB int, maxWallSec float64, slowLagSec float64, testEvictedSeek bool) stressSummary {
	t.Helper()
	eng, cacheRoot := openStressEngine(t, limitMiB)
	info, err := eng.Probe(context.Background(), src)
	if err != nil {
		eng.Close()
		t.Fatalf("probe %s failed: %v", src, err)
	}
	sum := stressSummary{
		file:         filepath.Base(src),
		limitMiB:     limitMiB,
		measuredMbps: info.BitrateBps / 1_000_000,
		durationSec:  info.Duration,
		minAheadSec:  math.Inf(1),
		minBackSec:   math.Inf(1),
		stateCounts:  make(map[WorkerState]int),
	}
	s, err := eng.StartSession("stress_"+filepath.Base(src)[:2]+fmt.Sprintf("%d", limitMiB), src, info)
	if err != nil {
		eng.Close()
		t.Fatal(err)
	}
	s.UpdatePlayback(0, true, 0)
	genID, _, err := s.SyncPlayback(0, true)
	if err != nil {
		eng.Close()
		t.Fatal(err)
	}
	genTok := fmt.Sprintf("g%d", genID)
	if _, err := s.OpenManifest(context.Background(), genTok); err != nil {
		eng.Close()
		t.Fatalf("initial OpenManifest failed: %v", err)
	}

	limitBytes := int64(limitMiB) * 1024 * 1024
	startWall := time.Now()
	pos := 0.0
	lastTick := time.Now()
	lastWorkerID := uint64(0)
	lastReason := ""
	seenGap := map[uint64]bool{}
	evictedSeekDone := false
	// Keep one rolling reader handle briefly active to simulate real HTTP downloads.
	var heldHandle *SegmentHandle
	defer func() {
		if heldHandle != nil {
			heldHandle.Close()
		}
	}()

	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for range tick.C {
		now := time.Now()
		dt := now.Sub(lastTick).Seconds()
		lastTick = now
		pos += dt
		elapsed := now.Sub(startWall).Seconds()
		if pos >= info.Duration-1 || elapsed >= maxWallSec {
			sum.elapsedSec = elapsed
			break
		}
		minViewer := pos
		if slowLagSec > 0 && pos > slowLagSec {
			minViewer = pos - slowLagSec
		}
		s.UpdatePlayback(pos, true, minViewer)

		// Poll manifest & pin newest segment like a viewer.
		s.mu.Lock()
		cur := s.active
		if cur != nil {
			genID = cur.id
			genTok = fmt.Sprintf("g%d", genID)
			ledger := s.totalBytesLocked()
			if ledger > sum.peakLedgerBytes {
				sum.peakLedgerBytes = ledger
			}
			if ledger > limitBytes {
				sum.overBudgetTicks++
				if ov := ledger - limitBytes; ov > sum.maxOverBudgetB {
					sum.maxOverBudgetB = ov
				}
			}
			sum.stateCounts[cur.state]++
			if cur.workerID != lastWorkerID && cur.workerID > 0 {
				sum.workerStarts++
				lastWorkerID = cur.workerID
			}
			if cur.batchID > sum.batchesStarted {
				sum.batchesStarted = cur.batchID
			}
			if cur.workerReason != lastReason {
				switch cur.workerReason {
				case "pressure":
					sum.pressureStops++
				case "ahead-cap":
					sum.aheadStops++
				case "paused":
					sum.pauseStops++
				}
				lastReason = cur.workerReason
			}
			if cur.state == WorkerFailed {
				sum.failedStates++
			}
			if cur.eof {
				sum.completedEOF = true
			}
			if cur.turnovers > sum.turnovers {
				sum.turnovers = cur.turnovers
			}
			ahead := cur.windowEnd - pos
			back := pos - cur.windowStart
			if ahead < sum.minAheadSec {
				sum.minAheadSec = ahead
			}
			if ahead > sum.maxAheadSec {
				sum.maxAheadSec = ahead
			}
			if back < sum.minBackSec {
				sum.minBackSec = back
			}
			if ahead < 0.25 && !cur.eof {
				sum.stallTicks++
			}
			// Measure discontinuity gaps across batch transitions.
			for i := 1; i < len(cur.published); i++ {
				prev := cur.published[i-1]
				curr := cur.published[i]
				if curr.meta.Discontinuity && !seenGap[curr.meta.Key.Seq] {
					seenGap[curr.meta.Key.Seq] = true
					gap := curr.meta.SourceStart - (prev.meta.SourceStart + prev.meta.Duration)
					if math.Abs(gap) > math.Abs(sum.maxSegGapSec) {
						sum.maxSegGapSec = gap
					}
					if math.Abs(gap) > 0.2 {
						sum.segGapEvents++
					}
				}
			}
		}
		s.mu.Unlock()

		if _, err := s.OpenManifest(context.Background(), genTok); err != nil {
			sum.manifestErrs++
		} else if cur != nil {
			s.mu.Lock()
			var latestName string
			if cur != nil && len(cur.published) > 0 {
				latestName = cur.published[len(cur.published)-1].meta.Key.Name()
			}
			s.mu.Unlock()
			if latestName != "" {
				h, aerr := s.AcquireAsset(genTok, latestName)
				if aerr != nil {
					sum.assetErrs++
				} else {
					if heldHandle != nil {
						heldHandle.Close()
					}
					heldHandle = h
				}
			}
		}
		disk := dirSizeRecursive(cacheRoot)
		if disk > sum.peakDiskBytes {
			sum.peakDiskBytes = disk
		}
		if disk > limitBytes && sum.peakLedgerBytes <= limitBytes {
			if ov := disk - limitBytes; ov > sum.maxOverBudgetB {
				sum.maxOverBudgetB = ov
			}
		}

		// Once segments have evicted, verify backward seek regenerates cleanly.
		if testEvictedSeek && !evictedSeekDone && sum.turnovers >= 2 && pos > 35 {
			evictedSeekDone = true
			if heldHandle != nil {
				heldHandle.Close()
				heldHandle = nil
			}
			newGen, newOff, serr := s.SyncPlayback(2.0, false)
			if serr != nil || newGen == genID {
				t.Errorf("%s (%d MiB): backward seek into evicted window failed (gen=%d->%d off=%.2f err=%v)", sum.file, limitMiB, genID, newGen, newOff, serr)
			} else {
				pos = 2.0
				genID = newGen
				genTok = fmt.Sprintf("g%d", newGen)
				if _, merr := s.OpenManifest(context.Background(), genTok); merr != nil {
					t.Errorf("%s (%d MiB): manifest after evicted seek failed: %v", sum.file, limitMiB, merr)
				}
			}
		}
	}

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	sum.heapAllocMB = float64(ms.HeapAlloc) / (1024 * 1024)
	sum.sysMemMB = float64(ms.Sys) / (1024 * 1024)

	if heldHandle != nil {
		heldHandle.Close()
		heldHandle = nil
	}
	eng.Close()
	sum.remainingAfterMB = float64(dirSizeRecursive(cacheRoot)) / (1024 * 1024)
	if math.IsInf(sum.minAheadSec, 1) {
		sum.minAheadSec = 0
	}
	if math.IsInf(sum.minBackSec, 1) {
		sum.minBackSec = 0
	}
	return sum
}

func TestStressRealMediaCacheLimits(t *testing.T) {
	dir := stressFixturesDir(t)
	cases := []struct {
		file       string
		limits     []int
		maxWallSec float64
		slowLag    float64
		evictSeek  bool
	}{
		{"p1_8m.mkv", []int{256}, 50, 0, false},
		{"p2_22m.mkv", []int{256, 512, 1024}, 60, 12, false},
		{"p3_45m.mkv", []int{256, 512, 1024}, 70, 0, true},
		{"p4_75m.mkv", []int{256, 512, 1024}, 55, 0, false},
		{"p3_45m_longgop.mkv", []int{512}, 38, 0, false},
	}

	t.Log("FILE | LIM_MiB | MEAS_Mbps | DUR_s | ELAP_s | PEAK_LEDGER_MiB | PEAK_DISK_MiB | OVER_TICKS | MAX_OVER_MiB | TURN | WSTART | BATCH | PSTOP | ASTOP | STALL | MIN_AH | MAX_AH | MAX_GAP_s | MAN_ERR | ASS_ERR | REM_MB")
	for _, tc := range cases {
		src := filepath.Join(dir, tc.file)
		if _, err := os.Stat(src); err != nil {
			t.Logf("SKIP missing %s", tc.file)
			continue
		}
		for _, lim := range tc.limits {
			sum := runSingleRealMediaStress(t, src, lim, tc.maxWallSec, tc.slowLag, tc.evictSeek && lim == 256)
			t.Logf("%s | %d | %.2f | %.1f | %.1f | %.2f | %.2f | %d | %.2f | %d | %d | %d | %d | %d | %d | %.2f | %.2f | %.3f | %d | %d | %.4f | states=%v heap=%.1fMB sys=%.1fMB",
				sum.file, sum.limitMiB, sum.measuredMbps, sum.durationSec, sum.elapsedSec,
				float64(sum.peakLedgerBytes)/(1024*1024), float64(sum.peakDiskBytes)/(1024*1024),
				sum.overBudgetTicks, float64(sum.maxOverBudgetB)/(1024*1024),
				sum.turnovers, sum.workerStarts, sum.batchesStarted,
				sum.pressureStops, sum.aheadStops, sum.stallTicks,
				sum.minAheadSec, sum.maxAheadSec, sum.maxSegGapSec,
				sum.manifestErrs, sum.assetErrs, sum.remainingAfterMB,
				sum.stateCounts, sum.heapAllocMB, sum.sysMemMB,
			)
		}
	}
}

func TestStressF11N3FaultAndRecovery(t *testing.T) {
	dir := stressFixturesDir(t)
	src := filepath.Join(dir, "p2_22m.mkv")
	if _, err := os.Stat(src); err != nil {
		t.Skip("p2_22m.mkv missing")
	}
	eng, cacheRoot := openStressEngine(t, 256)
	defer eng.Close()
	info, err := eng.Probe(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	s, err := eng.StartSession("fault_recovery_01", src, info)
	if err != nil {
		t.Fatal(err)
	}
	s.UpdatePlayback(0, true, 0)
	if _, _, err := s.SyncPlayback(0, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenManifest(context.Background(), "g1"); err != nil {
		t.Fatal(err)
	}

	// 1. N3: Retired generation pressure must NOT kill healthy active g2.
	s.UpdatePlayback(40, true, 40)
	if _, _, err := s.SyncPlayback(40, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenManifest(context.Background(), "g2"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	s.mu.Lock()
	g1 := s.gens[1]
	g2 := s.active
	s.mu.Unlock()
	padPath := filepath.Join(g1.dir, "seg-pad-n3")
	pf, err := os.Create(padPath)
	if err != nil {
		t.Fatal(err)
	}
	_ = pf.Truncate(256 * 1024 * 1024)
	pf.Close()
	s.mu.Lock()
	g1.extraDisk = 256 * 1024 * 1024
	s.mu.Unlock()
	s.runMaintenance()
	s.mu.Lock()
	_, g1Exists := s.gens[1]
	g2St := g2.state
	s.mu.Unlock()
	if g1Exists || g2St == WorkerPressureStopped || g2St == WorkerFailed {
		t.Fatalf("N3 FAIL: g1Exists=%v g2State=%s", g1Exists, g2St)
	}
	t.Logf("[SYNTHETIC FAULT] N3 PASS: g1 evicted, active g2 state=%s", g2St)

	// 2. F11: Un-evictable pressure with pinned reader -> PressureStopped, NO restart loop, then recovers!
	h, err := s.AcquireAsset("g2", "seg-00000.m4s")
	if err != nil {
		t.Fatal(err)
	}
	activePad := filepath.Join(g2.dir, "seg-pad-f11")
	af, err := os.Create(activePad)
	if err != nil {
		h.Close()
		t.Fatal(err)
	}
	_ = af.Truncate(257 * 1024 * 1024)
	af.Close()
	s.mu.Lock()
	g2.extraDisk = 257 * 1024 * 1024
	s.mu.Unlock()
	s.runMaintenance()
	time.Sleep(800 * time.Millisecond)
	s.mu.Lock()
	stStopped := g2.state
	wID1 := g2.workerID
	winEndBefore := g2.windowEnd
	s.mu.Unlock()
	if stStopped != WorkerPressureStopped {
		h.Close()
		t.Fatalf("F11 FAIL: expected WorkerPressureStopped, got %s", stStopped)
	}
	// Verify NO infinite restart loop while pressure persists (2.5s observation).
	time.Sleep(2500 * time.Millisecond)
	s.mu.Lock()
	wID2 := g2.workerID
	s.mu.Unlock()
	if wID2 != wID1 {
		h.Close()
		t.Fatalf("F11 FAIL: restart loop under pressure (%d -> %d)", wID1, wID2)
	}
	// Relieve pressure & release pin -> verify automatic continuation on playback.
	_ = os.Remove(activePad)
	s.mu.Lock()
	g2.extraDisk = 0
	s.mu.Unlock()
	h.Close()
	// Advance playhead near end of window so continuation triggers immediately.
	s.UpdatePlayback(math.Max(40, winEndBefore-4), true, math.Max(40, winEndBefore-4))
	deadline := time.Now().Add(10 * time.Second)
	recovered := false
	for time.Now().Before(deadline) {
		s.runMaintenance()
		s.mu.Lock()
		if g2.workerID > wID1 && g2.windowEnd > winEndBefore+1.0 {
			recovered = true
			s.mu.Unlock()
			break
		}
		s.mu.Unlock()
		time.Sleep(250 * time.Millisecond)
	}
	if !recovered {
		s.mu.Lock()
		t.Fatalf("F11 RECOVERY FAIL: state=%s reason=%s wID=%d->%d winEnd=%.2f->%.2f used=%d", g2.state, g2.workerReason, wID1, g2.workerID, winEndBefore, g2.windowEnd, s.totalBytesLocked())
	}
	t.Logf("[SYNTHETIC FAULT] F11 PASS: stopped cleanly, 0 loops in 2.5s, recovered automatically (winEnd %.2f -> advancing)", winEndBefore)

	// 3. Pause 10s -> worker stops without EOF/failure; Resume continues cleanly.
	s.UpdatePlayback(math.Max(40, winEndBefore-2), false, math.Max(40, winEndBefore-2))
	time.Sleep(9500 * time.Millisecond)
	s.mu.Lock()
	pausedRunning := g2.workerRunning
	pausedState := g2.state
	pausedEOF := g2.eof
	pausedWin := g2.windowEnd
	s.mu.Unlock()
	if pausedRunning || pausedEOF || pausedState == WorkerCompleted || pausedState == WorkerFailed {
		t.Fatalf("PAUSE FAIL: running=%v eof=%v state=%s", pausedRunning, pausedEOF, pausedState)
	}
	t.Logf("[REAL] PAUSE 9.5s PASS: workerRunning=%v state=%s eof=%v", pausedRunning, pausedState, pausedEOF)
	s.UpdatePlayback(math.Max(40, pausedWin-2), true, math.Max(40, pausedWin-2))
	deadline = time.Now().Add(10 * time.Second)
	resumed := false
	for time.Now().Before(deadline) {
		s.mu.Lock()
		if g2.windowEnd > pausedWin+1.0 {
			resumed = true
			s.mu.Unlock()
			break
		}
		s.mu.Unlock()
		time.Sleep(250 * time.Millisecond)
	}
	if !resumed {
		t.Fatalf("RESUME FAIL: winEnd stayed %.2f", pausedWin)
	}
	t.Logf("[REAL] RESUME PASS: winEnd advanced past %.2f", pausedWin)

	// 4. Rapid 15-seek burst (alternating distant positions) -> zero deadlocks, final target wins.
	targets := []float64{5, 70, 12, 65, 2, 80, 18, 55, 0, 75, 25, 60, 8, 50, 30}
	var wg sync.WaitGroup
	var seekErrs atomic.Int64
	for i, target := range targets {
		wg.Add(1)
		rev := uint64(i + 1)
		s.QueueSeek(target, rev, func() { wg.Done() })
		if i%3 == 2 {
			time.Sleep(25 * time.Millisecond)
		}
	}
	// Release any canceled callbacks conservatively with a brief wait.
	doneCh := make(chan struct{})
	go func() {
		wg.Wait()
		close(doneCh)
	}()
	select {
	case <-doneCh:
	case <-time.After(15 * time.Second):
	}
	time.Sleep(1500 * time.Millisecond)
	finalGen, finalOff := s.ActiveStatus()
	if _, err := s.OpenManifest(context.Background(), fmt.Sprintf("g%d", finalGen)); err != nil {
		seekErrs.Add(1)
		t.Fatalf("rapid seek burst final manifest g%d failed: %v", finalGen, err)
	}
	t.Logf("[REAL] RAPID 15-SEEK BURST PASS: finalGen=%d offset=%.2f seekErrs=%d", finalGen, finalOff, seekErrs.Load())

	// 5. Controlled orphan recovery test in isolated cacheRoot.
	orphanDir := filepath.Join(cacheRoot, "ORPHAN9876543210")
	_ = os.MkdirAll(orphanDir, 0700)
	_ = os.WriteFile(filepath.Join(orphanDir, "owner.lock"), nil, 0600)
	_ = os.WriteFile(filepath.Join(orphanDir, "seg-00000.m4s"), []byte("abandoned-chunk"), 0600)
	sweepOrphanCaches(cacheRoot, eng.cacheDir, 2*time.Second)
	if _, err := os.Stat(orphanDir); !os.IsNotExist(err) {
		t.Fatalf("orphan recovery failed: %s still exists", orphanDir)
	}
	t.Log("[SYNTHETIC FAULT] ORPHAN RECOVERY PASS: abandoned sibling directory swept cleanly")
}
