package compat

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// A cache hit must invalidate the older lookup even though it creates no generation.
func TestLatestSeekWins(t *testing.T) {
	s := &Session{active: &generation{id: 1, maxDuration: 30}}
	ready := make(chan struct{})
	s.QueueSeek(4, 3, func() { close(ready) })
	select {
	case <-ready:
	case <-time.After(time.Second):
		t.Fatal("cache hit stalled")
	}
	if _, _, err := s.syncPlayback(context.Background(), 1235.7, false, 2); err == nil {
		t.Fatal("accepted obsolete seek")
	}
	if id, off := s.ActiveStatus(); id != 1 || off != 0 {
		t.Fatal(id, off)
	}
}

func TestNeedsAudioCompatRules(t *testing.T) {
	cases := []struct {
		tracks []string
		want   bool
	}{
		{[]string{"V_MPEG4/ISO/AVC", "A_EAC3"}, true},
		{[]string{"V_avc1.640028", "A_ec-3"}, true},
		{[]string{"V_MPEG4/ISO/AVC", "A_AC3"}, true},
		{[]string{"V_MPEG4/ISO/AVC", "A_DTS"}, true},
		{[]string{"V_avc1.4d401f", "A_dtsc"}, true},
		{[]string{"V_MPEG4/ISO/AVC", "A_AAC"}, false},
		{[]string{"V_VP9", "A_OPUS"}, false},
		{[]string{"V_MS/VFW/FOURCC/MP42", "A_MPEG/L3"}, false},
		{[]string{"V_MS/VFW/FOURCC/MP42", "A_EAC3"}, false},
		{[]string{"V_MPEG4/ISO/AVC"}, false},
	}
	for _, tc := range cases {
		if got := NeedsAudioCompat(tc.tracks); got != tc.want {
			t.Fatalf("NeedsAudioCompat(%v) = %v, want %v", tc.tracks, got, tc.want)
		}
	}
}

func TestRewritePlaylistViewerAndAllowlist(t *testing.T) {
	raw := []byte("#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4\"\n#EXTINF:2.0,\nseg-00000.m4s\n#EXTINF:2.0,\n../secret.m4s\n")
	rewritten := string(rewritePlaylistViewer(raw, "abc_123"))
	if !strings.Contains(rewritten, `#EXT-X-MAP:URI="init.mp4?viewer=abc_123"`) {
		t.Fatalf("missing rewritten init URI: %s", rewritten)
	}
	if !strings.Contains(rewritten, "seg-00000.m4s?viewer=abc_123") {
		t.Fatalf("missing rewritten segment URI: %s", rewritten)
	}
	if strings.Contains(rewritten, "../secret.m4s?viewer=") {
		t.Fatalf("unexpected rewrite of invalid asset: %s", rewritten)
	}
	if genPattern.MatchString("g0") || genPattern.MatchString("../g1") || !genPattern.MatchString("g12") {
		t.Fatal("genPattern mismatch")
	}
	if assetPattern.MatchString("seg-00000.m4s.tmp") || assetPattern.MatchString("../init.mp4") || !assetPattern.MatchString("seg-00001.m4s") {
		t.Fatal("assetPattern mismatch")
	}
}

func TestEngineProbeConvertSeekAndCleanup(t *testing.T) {
	if os.Getenv("VIBESYNC_FFMPEG_DIR") == "" {
		t.Skip("VIBESYNC_FFMPEG_DIR not set")
	}
	eng := Open()
	if eng == nil {
		t.Fatal("expected compat engine to open")
	}
	defer eng.Close()

	fixtures := os.Getenv("VIBESYNC_FIXTURES")
	if fixtures == "" {
		t.Skip("VIBESYNC_FIXTURES not set")
	}
	short := filepath.Join(fixtures, "ddp51.mkv")
	long := filepath.Join(fixtures, "eac3-long.mkv")

	// Malformed file must fail safely without crashing.
	badFile := filepath.Join(t.TempDir(), "bad.mkv")
	_ = os.WriteFile(badFile, []byte("not a matroska file"), 0600)
	if _, err := eng.Probe(context.Background(), badFile); err == nil {
		t.Fatal("expected malformed file probe error")
	}

	// Probe real Dolby H.264 + E-AC-3 5.1 MKV.
	info, err := eng.Probe(context.Background(), short)
	if err != nil {
		t.Fatal(err)
	}
	if info.VideoCodec != "h264" || info.AudioCodec != "eac3" || info.AudioChannels != 6 || info.Duration < 70 {
		t.Fatalf("unexpected probe: %+v", info)
	}
	sess, err := eng.StartSession("testmovie0000001", short, info)
	if err != nil {
		t.Fatal(err)
	}
	gen1, off1, err := sess.SyncPlayback(0, true)
	if err != nil || gen1 != 1 || off1 != 0 {
		t.Fatalf("start gen1 failed: gen=%d off=%v err=%v", gen1, off1, err)
	}
	data, _, _, ct, err := sess.OpenAsset(context.Background(), "g1", "index.m3u8", "guest1")
	if err != nil || ct != "application/vnd.apple.mpegurl" || !strings.Contains(string(data), "seg-00000.m4s?viewer=guest1") {
		t.Fatalf("open playlist failed: ct=%s err=%v", ct, err)
	}
	// Reject .tmp and path traversal.
	if _, _, _, _, err = sess.OpenAsset(context.Background(), "g1", "seg-00000.m4s.tmp", ""); err != ErrInvalid {
		t.Fatalf("expected ErrInvalid for .tmp, got %v", err)
	}
	// Cache hit for nearby seek reuses gen1.
	genHit, _, err := sess.SyncPlayback(1.0, false)
	if err != nil || genHit != gen1 {
		t.Fatalf("expected cache hit on nearby seek, got gen=%d", genHit)
	}

	// Verify output stream uses copied h264 + stereo aac.
	comboInit, fInit, _, _, err := sess.OpenAsset(context.Background(), "g1", "init.mp4", "")
	if err != nil || comboInit != nil {
		t.Fatalf("open init failed: %v", err)
	}
	initBytes, _ := os.ReadFile(fInit.Name())
	fInit.Close()
	_, fSeg, _, _, err := sess.OpenAsset(context.Background(), "g1", "seg-00000.m4s", "")
	if err != nil {
		t.Fatal(err)
	}
	segBytes, _ := os.ReadFile(fSeg.Name())
	fSeg.Close()
	combo := filepath.Join(t.TempDir(), "combo.mp4")
	_ = os.WriteFile(combo, append(initBytes, segBytes...), 0600)
	out, err := exec.Command(eng.ffprobe, "-v", "error", "-show_entries", "stream=codec_name,channels", "-of", "compact", combo).Output()
	if err != nil {
		t.Fatalf("ffprobe combo failed: %v", err)
	}
	sOut := string(out)
	if !strings.Contains(sOut, "codec_name=h264") || !strings.Contains(sOut, "codec_name=aac") || !strings.Contains(sOut, "channels=2") {
		t.Fatalf("unexpected combo codecs: %s", sOut)
	}

	// Distant seek on 80-minute MKV creates unique generation with exact keyframe offset.
	if _, err := os.Stat(long); err == nil {
		lInfo, err := eng.Probe(context.Background(), long)
		if err != nil {
			t.Fatal(err)
		}
		lSess, err := eng.StartSession("testmovie0000002", long, lInfo)
		if err != nil {
			t.Fatal(err)
		}
		gA, offA, err := lSess.SyncPlayback(301.3, true)
		if err != nil || offA < 299 || offA > 301.3 {
			t.Fatalf("seek 301.3 failed: gen=%d off=%v err=%v", gA, offA, err)
		}
		gB, offB, err := lSess.SyncPlayback(4501.7, false)
		if err != nil || gB == gA || offB < 4499 || offB > 4501.7 {
			t.Fatalf("seek 4501.7 failed: gen=%d off=%v err=%v", gB, offB, err)
		}
		gC, offC, err := lSess.SyncPlayback(10.5, false)
		if err != nil || gC == gB || offC < 9 || offC > 10.5 {
			t.Fatalf("seek 10.5 failed: gen=%d off=%v err=%v", gC, offC, err)
		}
		if _, _, _, _, err := lSess.OpenAsset(context.Background(), "g3", "index.m3u8", ""); err != nil {
			t.Fatalf("distant seek playlist failed: %v", err)
		}
		rootDir := lSess.rootDir
		eng.Stop()
		if _, err := os.Stat(rootDir); !os.IsNotExist(err) {
			t.Fatalf("cache dir not removed on Stop: %v", err)
		}
	}
}

func TestCacheLockHolderHelper(t *testing.T) {
	dir := os.Getenv("VS_TEST_CACHE_ROOT")
	if dir == "" {
		return
	}
	eng := openPathsIn("ffmpeg", "ffprobe", dir)
	if eng == nil {
		t.Fatal("helper failed to open engine")
	}
	_ = os.WriteFile(filepath.Join(dir, "holder.dir"), []byte(eng.cacheDir), 0600)
	time.Sleep(30 * time.Second)
}

func TestCacheLockingAndOrphanCleanup(t *testing.T) {
	root := t.TempDir()
	// Active sibling engine must never be deleted by a second engine starting up.
	eng1 := openPathsIn("ffmpeg", "ffprobe", root)
	if eng1 == nil {
		t.Fatal("eng1 open failed")
	}
	defer eng1.Close()

	// Unrelated directory must never be touched.
	unrelated := filepath.Join(root, "keep-user-data")
	if err := os.MkdirAll(unrelated, 0700); err != nil {
		t.Fatal(err)
	}
	// Unlocked orphan matching vibeSync's 16-char naming pattern must be removed.
	orphan := filepath.Join(root, "ORPHAN_012345678")
	if err := os.MkdirAll(orphan, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphan, "owner.lock"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphan, "seg-00000.m4s"), []byte("stale"), 0600); err != nil {
		t.Fatal(err)
	}
	// Lockless matching dir younger than orphanLocklessAge must be skipped.
	freshLockless := filepath.Join(root, "FRESH_0123456789")
	if err := os.MkdirAll(freshLockless, 0700); err != nil {
		t.Fatal(err)
	}
	// Lockless matching dir older than orphanLocklessAge must be removed.
	oldLockless := filepath.Join(root, "OLDDIR_012345678")
	if err := os.MkdirAll(oldLockless, 0700); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-10 * time.Minute)
	_ = os.Chtimes(oldLockless, oldTime, oldTime)

	// Symlink/junction pointing outside cacheRoot must never be deleted or traversed.
	target := t.TempDir()
	sentinel := filepath.Join(target, "keep.txt")
	_ = os.WriteFile(sentinel, []byte("safe"), 0600)
	linkPath := filepath.Join(root, "SYMLINK_01234567")
	linkCreated := os.Symlink(target, linkPath) == nil
	if !linkCreated && filepath.Separator == '\\' {
		linkCreated = exec.Command("cmd", "/c", "mklink", "/J", linkPath, target).Run() == nil
	}

	eng2 := openPathsIn("ffmpeg", "ffprobe", root)
	if eng2 == nil {
		t.Fatal("eng2 open failed")
	}
	defer eng2.Close()

	if _, err := os.Stat(eng1.cacheDir); err != nil {
		t.Fatalf("active sibling cache dir was deleted: %v", err)
	}
	if _, err := os.Stat(unrelated); err != nil {
		t.Fatalf("unrelated dir was deleted: %v", err)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("orphan dir was not deleted: %v", err)
	}
	if _, err := os.Stat(freshLockless); err != nil {
		t.Fatalf("fresh lockless dir was deleted prematurely: %v", err)
	}
	if _, err := os.Stat(oldLockless); !os.IsNotExist(err) {
		t.Fatalf("stale lockless dir was not deleted: %v", err)
	}
	if linkCreated {
		if _, err := os.Stat(sentinel); err != nil {
			t.Fatalf("symlink/junction target was deleted: %v", err)
		}
		_ = os.Remove(linkPath)
	}

	// Forced kill of a real process holding owner.lock must release lock so next startup cleans it.
	cmd := exec.Command(os.Args[0], "-test.run=^TestCacheLockHolderHelper$")
	cmd.Env = append(os.Environ(), "VS_TEST_CACHE_ROOT="+root)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var holderDir string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(filepath.Join(root, "holder.dir")); err == nil && len(b) > 0 {
			holderDir = string(b)
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if holderDir == "" {
		_ = cmd.Process.Kill()
		t.Fatal("helper did not create cache dir")
	}
	// While holder is alive, eng3 must NOT delete holderDir.
	eng3 := openPathsIn("ffmpeg", "ffprobe", root)
	if eng3 == nil {
		_ = cmd.Process.Kill()
		t.Fatal("eng3 open failed")
	}
	if _, err := os.Stat(holderDir); err != nil {
		_ = cmd.Process.Kill()
		eng3.Close()
		t.Fatalf("live child process cache dir was deleted: %v", err)
	}
	eng3.Close()
	// Force-terminate child process, wait, then verify eng4 cleans up its crashed cache dir.
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	eng4 := openPathsIn("ffmpeg", "ffprobe", root)
	if eng4 == nil {
		t.Fatal("eng4 open failed")
	}
	defer eng4.Close()
	if _, err := os.Stat(holderDir); !os.IsNotExist(err) {
		t.Fatalf("crashed child cache dir was not cleaned up: %v", err)
	}
}

func TestSubtitleProbeExtractAndDedup(t *testing.T) {
	if os.Getenv("VIBESYNC_FFMPEG_DIR") == "" || os.Getenv("VIBESYNC_FIXTURES") == "" {
		t.Skip("VIBESYNC_FFMPEG_DIR and VIBESYNC_FIXTURES required")
	}
	eng := Open()
	if eng == nil {
		t.Fatal("expected compat engine")
	}
	defer eng.Close()

	// test5.mkv has audio at stream index 8 sandwiched between subtitle indices 7 and 9.
	test5 := filepath.Join(os.Getenv("VIBESYNC_FIXTURES"), "test5.mkv")
	if _, err := os.Stat(test5); err != nil {
		t.Skip("test5.mkv missing")
	}
	tracks, err := eng.ProbeSubtitles(context.Background(), test5)
	if err != nil || len(tracks) < 7 {
		t.Fatalf("unexpected test5 subtitle probe: len=%d err=%v", len(tracks), err)
	}
	if tracks[6].streamIndex != 9 {
		t.Fatalf("expected track 6 to map to streamIndex 9, got %d", tracks[6].streamIndex)
	}
	cache := eng.NewSubtitleCache(test5, tracks)
	defer cache.Close()

	// 8 concurrent requests for track 6 must deduplicate to exactly 1 FFmpeg extraction.
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			vtt, err := cache.GetWebVTT(context.Background(), 6)
			if err != nil {
				errs <- err
				return
			}
			if !strings.HasPrefix(string(vtt), "WEBVTT") {
				errs <- os.ErrInvalid
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent subtitle extraction error: %v", err)
	}
	if got := cache.Extractions(); got != 1 {
		t.Fatalf("expected 1 deduplicated extraction, got %d", got)
	}
	// Subsequent read must hit RAM cache without invoking FFmpeg again.
	if _, err := cache.GetWebVTT(context.Background(), 6); err != nil {
		t.Fatal(err)
	}
	if got := cache.Extractions(); got != 1 {
		t.Fatalf("expected cached read without extra extraction, got %d", got)
	}
	if _, err := cache.GetWebVTT(context.Background(), 99); err != ErrSubtitleNotFound {
		t.Fatalf("expected ErrSubtitleNotFound for invalid track, got %v", err)
	}
}

func TestDTSProbeAcceptedAndIndependentSegments(t *testing.T) {
	if !SupportedAudioCodecs["dts"] || !SupportedAudioCodecs["dca"] {
		t.Fatal("expected both dts and dca in SupportedAudioCodecs")
	}
	if os.Getenv("VIBESYNC_FFMPEG_DIR") == "" || os.Getenv("VIBESYNC_FIXTURES") == "" {
		t.Skip("VIBESYNC_FFMPEG_DIR and VIBESYNC_FIXTURES required")
	}
	dts := filepath.Join(os.Getenv("VIBESYNC_FIXTURES"), "avsync", "av-dts.mkv")
	if _, err := os.Stat(dts); err != nil {
		t.Skip("av-dts.mkv fixture missing")
	}
	eng := Open()
	if eng == nil {
		t.Fatal("expected compat engine")
	}
	defer eng.Close()
	info, err := eng.Probe(context.Background(), dts)
	if err != nil || info.AudioCodec != "dts" {
		t.Fatalf("DTS probe failed: info=%+v err=%v", info, err)
	}
	sess, err := eng.StartSession("testdts000000001", dts, info)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := sess.SyncPlayback(10, true); err != nil {
		t.Fatal(err)
	}
	playlist, _, _, _, err := sess.OpenAsset(context.Background(), "g1", "index.m3u8", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(playlist), "#EXT-X-INDEPENDENT-SEGMENTS") {
		t.Fatalf("missing EXT-X-INDEPENDENT-SEGMENTS in playlist:\n%s", string(playlist))
	}
}
