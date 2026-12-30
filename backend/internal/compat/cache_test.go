package compat

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStatsDuringSessionMaintenance(t *testing.T) {
	eng := &Engine{limitMiB: DefaultCacheMiB, drainingBytes: 12}
	s := &Session{engine: eng}
	eng.active = s
	// Match maintenance's lock order. Stats must release the engine lock
	// before waiting for the active session to finish measuring segments.
	s.mu.Lock()
	stats := make(chan CacheStats, 1)
	go func() { stats <- eng.Stats() }()
	time.Sleep(50 * time.Millisecond)
	if !eng.mu.TryLock() {
		s.mu.Unlock()
		t.Fatal("Stats holds the engine lock while waiting for the session")
	}
	eng.mu.Unlock()
	s.mu.Unlock()
	select {
	case st := <-stats:
		if st.UsedBytes != 12 || st.CacheLimitMiB != DefaultCacheMiB {
			t.Fatal(st)
		}
	case <-time.After(time.Second):
		t.Fatal("Stats blocked")
	}
}

func TestConfigPersistenceAndValidation(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "VibeSync", "config.json")
	eng := openPathsWithConfig("ffmpeg", "ffprobe", t.TempDir(), cfgPath)
	if eng == nil {
		t.Fatal("engine open failed")
	}
	defer eng.Close()
	if got := eng.Stats().CacheLimitMiB; got != DefaultCacheMiB {
		t.Fatalf("default limit = %d, want %d", got, DefaultCacheMiB)
	}
	if _, err := eng.SetCacheLimitMiB(999); err == nil {
		t.Fatal("expected invalid cache limit rejection")
	}
	if _, err := eng.SetCacheLimitMiB(CacheLimitHighMiB); err != nil {
		t.Fatal(err)
	}
	// Reload in a fresh engine instance to verify disk persistence.
	eng2 := openPathsWithConfig("ffmpeg", "ffprobe", t.TempDir(), cfgPath)
	if eng2 == nil {
		t.Fatal("eng2 open failed")
	}
	defer eng2.Close()
	if got := eng2.Stats().CacheLimitMiB; got != CacheLimitHighMiB {
		t.Fatalf("persisted limit = %d, want %d", got, CacheLimitHighMiB)
	}
}

func TestBufferBudgetAdaptsToBitrate(t *testing.T) {
	lowCapHighBr := ComputeBufferBudget(256*1024*1024, 20_000_000, 2, 0)
	highCapHighBr := ComputeBufferBudget(1024*1024*1024, 20_000_000, 2, 0)
	if lowCapHighBr.AheadSeconds >= highCapHighBr.AheadSeconds {
		t.Fatalf("expected tighter ahead buffer on 256 MiB vs 1024 MiB: low=%+v high=%+v", lowCapHighBr, highCapHighBr)
	}
	if lowCapHighBr.RetentionSec < 18 {
		t.Fatalf("RFC 8216 retention floor violated: %+v", lowCapHighBr)
	}
}

// Verifies N3 (retired pressure must NOT kill healthy active worker),
// F11 (explicit WorkerPressureStopped state on un-evictable active pressure),
// refcount pinning (never delete an actively opened segment), and ClearUnusedCache.
func TestN3RetiredEvictionF11StatesAndRefcountPin(t *testing.T) {
	if os.Getenv("VIBESYNC_FIXTURES") == "" {
		t.Skip("VIBESYNC_FIXTURES required")
	}
	src := filepath.Join(os.Getenv("VIBESYNC_FIXTURES"), "eac3-long.mkv")
	if _, err := os.Stat(src); err != nil {
		t.Skip("eac3-long.mkv missing")
	}
	e := testOpenEngine(t)
	defer e.Close()
	if _, err := e.SetCacheLimitMiB(CacheLimitLowMiB); err != nil {
		t.Fatal(err)
	}
	info, err := e.Probe(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	s, err := e.StartSession("n3f11movie000001", src, info)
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
	// Seek to 300s so g1 becomes retired and g2 becomes active.
	s.UpdatePlayback(300, true, 300)
	if _, _, err := s.SyncPlayback(300, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenManifest(context.Background(), "g2"); err != nil {
		t.Fatal(err)
	}
	// Wait briefly for g1 worker to stop before injecting retired pressure bytes.
	time.Sleep(500 * time.Millisecond)
	s.mu.Lock()
	g1 := s.gens[1]
	g2 := s.active
	if g1 == nil || g2 == nil {
		s.mu.Unlock()
		t.Fatal("expected g1 and g2")
	}
	padPath := filepath.Join(g1.dir, "seg-pad-test")
	s.mu.Unlock()
	pf, err := os.Create(padPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := pf.Truncate(int64(CacheLimitLowMiB) * 1024 * 1024); err != nil {
		pf.Close()
		t.Fatal(err)
	}
	pf.Close()
	s.mu.Lock()
	g1.extraDisk = alignToBlock(int64(CacheLimitLowMiB) * 1024 * 1024)
	s.mu.Unlock()

	// N3 check: running maintenance must evict retired g1 FIRST, keeping active g2 healthy!
	s.runMaintenance()
	s.mu.Lock()
	g2State := g2.state
	_, g1StillPresent := s.gens[1]
	s.mu.Unlock()
	if g1StillPresent {
		t.Fatal("N3 regression: retired g1 was not evicted under pressure")
	}
	if g2State == WorkerPressureStopped || g2State == WorkerFailed {
		t.Fatalf("N3 regression: healthy active g2 stopped with state=%s", g2State)
	}

	// Refcount pin check: AcquireAsset pins seg-00000.m4s so ClearUnusedCache cannot delete it.
	handle, err := s.AcquireAsset("g2", "seg-00000.m4s")
	if err != nil {
		t.Fatal(err)
	}
	res := e.ClearUnusedCache()
	if _, err := os.Stat(handle.File.Name()); err != nil {
		handle.Close()
		t.Fatalf("pinned active segment was removed by ClearUnusedCache: %v (res=%+v)", err, res)
	}
	handle.Close()

	// F11 check: un-evictable pressure inside active g2 sets explicit WorkerPressureStopped (never finished=true).
	s.mu.Lock()
	g2.extraDisk = int64(CacheLimitLowMiB)*1024*1024 + 4096
	s.mu.Unlock()
	s.runMaintenance()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		st := g2.state
		running := g2.workerRunning
		s.mu.Unlock()
		if !running && st == WorkerPressureStopped {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	s.mu.Lock()
	finalState := g2.state
	s.mu.Unlock()
	if finalState != WorkerPressureStopped {
		t.Fatalf("F11 regression: expected WorkerPressureStopped, got %s", finalState)
	}
}

func TestSlidingPlaylistRfc8216Rendering(t *testing.T) {
	s0 := &storedSegment{meta: SegmentMeta{Key: AssetKey{Generation: 1, Seq: 10}, SourceStart: 20, Duration: 2.0}, batch: 0, initName: "init-0.mp4", published: true}
	s1 := &storedSegment{meta: SegmentMeta{Key: AssetKey{Generation: 1, Seq: 11}, SourceStart: 22, Duration: 2.0, Discontinuity: true}, batch: 1, initName: "init-1.mp4", published: true}
	snap := renderSlidingPlaylist([]*storedSegment{s0, s1}, 1, 2, false)
	body := string(snap.Body)
	for _, want := range []string{
		"#EXT-X-MEDIA-SEQUENCE:10",
		"#EXT-X-DISCONTINUITY-SEQUENCE:1",
		"#EXT-X-INDEPENDENT-SEGMENTS",
		`#EXT-X-MAP:URI="init-0.mp4"`,
		"#EXT-X-DISCONTINUITY",
		`#EXT-X-MAP:URI="init-1.mp4"`,
		"#EXT-X-PROGRAM-DATE-TIME:2020-01-01T00:00:20.000Z",
		"seg-00010.m4s",
		"seg-00011.m4s",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in rendered playlist:\n%s", want, body)
		}
	}
	if strings.Contains(body, "#EXT-X-ENDLIST") || strings.Contains(body, "PLAYLIST-TYPE:EVENT") {
		t.Fatalf("sliding playlist should not advertise EVENT or ENDLIST while incomplete:\n%s", body)
	}
}

func TestHysteresisAndRetentionConsistency(t *testing.T) {
	for _, mib := range []int{16, 256, 512, 1024} {
		lim := int64(mib) * 1024 * 1024
		for _, mbps := range []float64{8, 22, 45, 70, 75, 120} {
			for _, td := range []int{2, 6, 8} {
				b := ComputeBufferBudget(lim, mbps*1_000_000, td, 0)
				wantHardMin := float64(3 * td)
				if b.MinRetentionSec != wantHardMin {
					t.Fatalf("mib=%d mbps=%.0f td=%d: MinRetentionSec=%v want %v", mib, mbps, td, b.MinRetentionSec, wantHardMin)
				}
				if b.RetentionSec < b.MinRetentionSec {
					t.Fatalf("mib=%d mbps=%.0f td=%d: RetentionSec=%v < MinRetentionSec=%v", mib, mbps, td, b.RetentionSec, b.MinRetentionSec)
				}
				if !b.Infeasible {
					r := b.ResumeLeadSeconds()
					if r >= b.AheadSeconds || b.AheadSeconds-r < b.AheadSeconds*0.44 {
						t.Fatalf("inverted or tight hysteresis mib=%d mbps=%.0f td=%d: ahead=%.2f resume=%.2f", mib, mbps, td, b.AheadSeconds, r)
					}
				}
			}
		}
	}
	// Tiny cap must report Infeasible (no phantom 8 MiB upward clamp).
	tiny := ComputeBufferBudget(8*1024*1024, 20_000_000, 2, 0)
	if !tiny.Infeasible {
		t.Fatalf("expected tiny cap to be Infeasible, got %+v", tiny)
	}
	// 256 MiB @ 75 Mbps (2s segs): constrained but feasible, hard floor = 6s.
	c := ComputeBufferBudget(256*1024*1024, 75_000_000, 2, 0)
	if c.Infeasible || !c.RetentionDegraded || c.RetentionSec < 6.0 || c.ResumeLeadSeconds() >= c.AheadSeconds {
		t.Fatalf("unexpected 256 MiB @ 75 Mbps budget: %+v resume=%.2f", c, c.ResumeLeadSeconds())
	}
}

func TestActiveBatchUntrackedAccounting(t *testing.T) {
	eng := openPathsWithConfig("ffmpeg", "ffprobe", t.TempDir(), "")
	if eng == nil {
		t.Fatal("engine open failed")
	}
	defer eng.Close()
	sess, err := eng.StartSession("accttest00000001", t.TempDir(), ProbeInfo{Duration: 60, BitrateBps: 20_000_000})
	if err != nil {
		t.Fatal(err)
	}
	batchDir := filepath.Join(sess.rootDir, "g1", "b0")
	if err := os.MkdirAll(batchDir, 0700); err != nil {
		t.Fatal(err)
	}
	g := &generation{
		id:             1,
		dir:            filepath.Join(sess.rootDir, "g1"),
		segs:           make(map[uint64]*storedSegment),
		inits:          make(map[uint64]*storedInit),
		seenSegNames:   make(map[uint64]map[string]bool),
		batchUntracked: make(map[uint64]int64),
		workerID:       1,
		readyCh:        make(chan struct{}),
	}
	sess.mu.Lock()
	sess.gens[1] = g
	sess.active = g
	sess.mu.Unlock()
	tok := WorkerToken{SessionEpoch: sess.epoch, GenID: 1, WorkerID: 1}

	// Write in-flight .tmp, early init.mp4, and batch.m3u8 (before any segment listed).
	_ = os.WriteFile(filepath.Join(batchDir, "seg-00000.m4s.tmp"), make([]byte, 8192), 0600)
	_ = os.WriteFile(filepath.Join(batchDir, "init.mp4"), make([]byte, 4096), 0600)
	_ = os.WriteFile(filepath.Join(batchDir, "batch.m3u8"), []byte("#EXTM3U\n"), 0600)
	sess.scanAndIngestBatch(g, tok, batchDir, 0, 0, false)
	disk1 := dirSizeRecursive(batchDir)
	if got := g.totalDiskLocked(); got != disk1 {
		t.Fatalf("pre-ingest accounting mismatch: got=%d disk=%d", got, disk1)
	}

	// Finalize seg-00000.m4s and publish in batch.m3u8 -> total must still equal disk (no double-count!).
	_ = os.Rename(filepath.Join(batchDir, "seg-00000.m4s.tmp"), filepath.Join(batchDir, "seg-00000.m4s"))
	_ = os.WriteFile(filepath.Join(batchDir, "batch.m3u8"), []byte("#EXTM3U\n#EXTINF:2.0,\nseg-00000.m4s\n"), 0600)
	sess.scanAndIngestBatch(g, tok, batchDir, 0, 0, false)
	disk2 := dirSizeRecursive(batchDir)
	if got := g.totalDiskLocked(); got != disk2 || g.segBytes != 8192 || g.initBytes != 4096 {
		t.Fatalf("post-ingest accounting mismatch: got=%d disk=%d seg=%d init=%d untracked=%d", got, disk2, g.segBytes, g.initBytes, g.untrackedBytes)
	}
}

func TestWorkerFailureBackoff(t *testing.T) {
	sess := &Session{}
	g := &generation{lastStartAt: time.Now()}
	sess.recordWorkerFailureLocked(g, "disk-full", true)
	if g.state != WorkerFailed || !g.pressurePaused || g.crashCount != 1 || !g.nextRetryAt.After(time.Now()) {
		t.Fatalf("unexpected disk-full backoff state: %+v", g)
	}
	sess.recordWorkerFailureLocked(g, "start-error", false)
	if g.crashCount != 2 || time.Until(g.nextRetryAt) < 1500*time.Millisecond {
		t.Fatalf("expected exponential backoff >= 1.5s on second failure, got count=%d rem=%v", g.crashCount, time.Until(g.nextRetryAt))
	}
}
