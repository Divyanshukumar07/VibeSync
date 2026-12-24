package compat

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Opt-in diagnostic. Simulate accumulated segment bytes in a private cache,
// without changing the production ceiling or waiting for a multi-hour encode.
func TestCachePressureDiagnostic(t *testing.T) {
	if os.Getenv("VIBESYNC_CACHE_DIAGNOSTIC") != "1" {
		t.Skip("opt-in cache pressure test")
	}
	bin := os.Getenv("VIBESYNC_FFMPEG_DIR")
	e := openPathsIn(filepath.Join(bin, exeName("ffmpeg")), filepath.Join(bin, exeName("ffprobe")), t.TempDir())
	if e == nil {
		t.Fatal("engine")
	}
	defer e.Close()
	src := filepath.Join(os.Getenv("VIBESYNC_FIXTURES"), "eac3-long.mkv")
	info, err := e.Probe(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	for _, retired := range []bool{false, true} {
		s, err := e.StartSession("pressure", src, info)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err = s.SyncPlayback(0, true); err != nil {
			t.Fatal(err)
		}
		if _, _, _, _, err = s.OpenAsset(context.Background(), "g1", "index.m3u8", ""); err != nil {
			t.Fatal(err)
		}
		if retired {
			if _, _, err = s.SyncPlayback(300, true); err != nil {
				t.Fatal(err)
			}
		}
		s.mu.Lock()
		g := s.active
		path := filepath.Join(s.gens[1].dir, "test-padding")
		s.mu.Unlock()
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		err = f.Truncate(MaxCacheBytes)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-g.done:
		case <-time.After(4 * time.Second):
			t.Log("producer survived", retired)
			continue
		}
		s.mu.Lock()
		end, finished := g.maxDuration, g.finished
		s.mu.Unlock()
		time.Sleep(900 * time.Millisecond)
		next := playlistDuration(filepath.Join(g.dir, "index.m3u8"))
		t.Logf("padding in retired=%t, worker exited, finished=%t, playlist %.3fs -> %.3fs, tracked bytes=%d", retired, finished, end, next, s.CacheBytes())
		if !retired {
			if err = os.Remove(path); err != nil {
				t.Fatal(err)
			}
			id, off, err := s.SyncPlayback(1235.7, false)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, _, _, err = s.OpenAsset(context.Background(), "g2", "index.m3u8", ""); err != nil {
				t.Fatal(err)
			}
			t.Logf("distant seek restarted generation %d at %.3fs", id, off)
		}
	}
}
