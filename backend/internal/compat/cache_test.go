package compat

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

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
