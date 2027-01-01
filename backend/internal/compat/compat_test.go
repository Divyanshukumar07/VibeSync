package compat

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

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
	raw := []byte("#EXTM3U\n#EXT-X-MAP:URI=\"init-0.mp4\"\n#EXTINF:2.0,\nseg-00000.m4s\n#EXTINF:2.0,\n../secret.m4s\n")
	rewritten := string(RewritePlaylistViewer(raw, "abc_123"))
	if !strings.Contains(rewritten, `#EXT-X-MAP:URI="init-0.mp4?viewer=abc_123"`) {
		t.Fatalf("missing rewritten init URI: %s", rewritten)
	}
	if !strings.Contains(rewritten, "seg-00000.m4s?viewer=abc_123") {
		t.Fatalf("missing rewritten segment URI: %s", rewritten)
	}
	if strings.Contains(rewritten, "../secret.m4s?viewer=") {
		t.Fatalf("unexpected rewrite of invalid asset: %s", rewritten)
	}
	if GenPattern.MatchString("g0") || GenPattern.MatchString("../g1") || !GenPattern.MatchString("g12") {
		t.Fatal("GenPattern mismatch")
	}
	if AssetPattern.MatchString("seg-00000.m4s.tmp") || AssetPattern.MatchString("../init.mp4") || !AssetPattern.MatchString("seg-00001.m4s") || !AssetPattern.MatchString("init-12.mp4") || !AssetPattern.MatchString("seg-100000.m4s") {
		t.Fatal("AssetPattern mismatch")
	}
}

func testOpenEngine(t *testing.T) *Engine {
	t.Helper()
	base := os.Getenv("VIBESYNC_FFMPEG_DIR")
	if base == "" {
		t.Skip("VIBESYNC_FFMPEG_DIR not set")
	}
	for _, dir := range []string{base, filepath.Join(base, "bin")} {
		ff := filepath.Join(dir, exeName("ffmpeg"))
		fp := filepath.Join(dir, exeName("ffprobe"))
		if regularFile(ff) && regularFile(fp) {
			eng := openPathsWithConfig(ff, fp, t.TempDir(), filepath.Join(t.TempDir(), "config.json"))
			if eng == nil {
				t.Fatal("expected compat engine to open")
			}
			return eng
		}
	}
	t.Fatalf("ffmpeg/ffprobe not found in %s", base)
	return nil
}

func TestEngineProbeConvertSeekAndCleanup(t *testing.T) {
	eng := testOpenEngine(t)
	defer eng.Close()

	fixtures := os.Getenv("VIBESYNC_FIXTURES")
	if fixtures == "" {
		t.Skip("VIBESYNC_FIXTURES not set")
	}
	short := filepath.Join(fixtures, "ddp51.mkv")
	long := filepath.Join(fixtures, "eac3-long.mkv")

	badFile := filepath.Join(t.TempDir(), "bad.mkv")
	_ = os.WriteFile(badFile, []byte("not a matroska file"), 0600)
	if _, err := eng.Probe(context.Background(), badFile); err == nil {
		t.Fatal("expected malformed file probe error")
	}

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
	sess.UpdatePlayback(0, true, 0)
	gen1, off1, err := sess.SyncPlayback(0, true)
	if err != nil || gen1 != 1 || off1 != 0 {
		t.Fatalf("start gen1 failed: gen=%d off=%v err=%v", gen1, off1, err)
	}
	snap, err := sess.OpenManifest(context.Background(), "g1")
	if err != nil || !strings.Contains(string(snap.Body), "#EXT-X-PROGRAM-DATE-TIME:") || !strings.Contains(string(snap.Body), "seg-00000.m4s") {
		t.Fatalf("open manifest failed: err=%v body=%s", err, string(snap.Body))
	}
	if _, err = sess.AcquireAsset("g1", "seg-00000.m4s.tmp"); err != ErrInvalid {
		t.Fatalf("expected ErrInvalid for .tmp, got %v", err)
	}
	genHit, _, err := sess.SyncPlayback(1.0, false)
	if err != nil || genHit != gen1 {
		t.Fatalf("expected cache hit on nearby seek, got gen=%d", genHit)
	}

	hInit, err := sess.AcquireAsset("g1", "init-0.mp4")
	if err != nil {
		t.Fatalf("acquire init failed: %v", err)
	}
	initBytes, _ := os.ReadFile(hInit.File.Name())
	hInit.Close()
	hSeg, err := sess.AcquireAsset("g1", "seg-00000.m4s")
	if err != nil {
		t.Fatal(err)
	}
	segBytes, _ := os.ReadFile(hSeg.File.Name())
	hSeg.Close()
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
		if _, err := lSess.OpenManifest(context.Background(), "g3"); err != nil {
			t.Fatalf("distant seek manifest failed: %v", err)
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
	eng1 := openPathsIn("ffmpeg", "ffprobe", root)
	if eng1 == nil {
		t.Fatal("eng1 open failed")
	}
	defer eng1.Close()

	unrelated := filepath.Join(root, "keep-user-data")
	if err := os.MkdirAll(unrelated, 0700); err != nil {
		t.Fatal(err)
	}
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
	freshLockless := filepath.Join(root, "FRESH_0123456789")
	if err := os.MkdirAll(freshLockless, 0700); err != nil {
		t.Fatal(err)
	}
	oldLockless := filepath.Join(root, "OLDDIR_012345678")
	if err := os.MkdirAll(oldLockless, 0700); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-10 * time.Minute)
	_ = os.Chtimes(oldLockless, oldTime, oldTime)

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
	if os.Getenv("VIBESYNC_FIXTURES") == "" {
		t.Skip("VIBESYNC_FIXTURES required")
	}
	eng := testOpenEngine(t)
	defer eng.Close()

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

func TestSubtitleHintAndBitmapClassification(t *testing.T) {
	if !HasSubtitleHint([]string{"V_MPEG4/ISO/AVC", "S_HDMV/PGS"}) {
		t.Fatal("expected HasSubtitleHint true for S_HDMV/PGS")
	}
	if !HasSubtitleHint([]string{"S_VOBSUB"}) || !HasSubtitleHint([]string{"S_DVBSUB"}) {
		t.Fatal("expected HasSubtitleHint true for VOBSUB/DVBSUB")
	}
	if HasSubtitleHint([]string{"V_MPEG4/ISO/AVC", "A_AAC"}) {
		t.Fatal("expected HasSubtitleHint false when no subtitle track exists")
	}
	if HasTextSubtitleHint([]string{"S_HDMV/PGS"}) || HasTextSubtitleHint([]string{"S_VOBSUB"}) {
		t.Fatal("expected HasTextSubtitleHint to remain false for bitmap-only tracks")
	}
	for _, c := range []string{"hdmv_pgs_subtitle", "dvd_subtitle", "vobsub", "dvb_subtitle", "dvbsub", "xsub"} {
		if !BitmapSubtitleCodecs[c] {
			t.Fatalf("expected %s in BitmapSubtitleCodecs", c)
		}
		if SupportedSubtitleCodecs[c] {
			t.Fatalf("expected %s excluded from SupportedSubtitleCodecs", c)
		}
	}
	// Ensure SubtitleCache never spawns FFmpeg for unsupported tracks.
	eng := &Engine{}
	cache := eng.NewSubtitleCache("nonexistent.mkv", []SubtitleTrack{
		{Index: -1, Codec: "hdmv_pgs_subtitle", Kind: "bitmap", Unsupported: true, streamIndex: 2},
		{Index: -1, Codec: "dvd_subtitle", Kind: "bitmap", Unsupported: true, streamIndex: 3},
	})
	if cache == nil || len(cache.Tracks()) != 2 {
		t.Fatalf("expected 2 unsupported tracks retained in cache metadata, got %v", cache)
	}
	for _, idx := range []int{-1, 0, 1} {
		if _, err := cache.GetWebVTT(context.Background(), idx); err != ErrSubtitleNotFound {
			t.Fatalf("expected ErrSubtitleNotFound for unsupported track idx=%d, got %v", idx, err)
		}
	}
	if got := cache.Extractions(); got != 0 {
		t.Fatalf("expected 0 FFmpeg extraction attempts for unsupported tracks, got %d", got)
	}
	// Verify real JSON parser classifies text, styled, bitmap (PGS/VOBSUB/DVBSUB), and unknown codecs
	// without shifting supported track indices or dropping unsupported streams.
	probeJSON := []byte(`{"streams":[
		{"index":3,"codec_name":"subrip","tags":{"language":"eng","title":"English"}},
		{"index":4,"codec_name":"hdmv_pgs_subtitle","tags":{"language":"eng","title":"Blu-ray"}},
		{"index":5,"codec_name":"ass","tags":{"language":"jpn","title":"Styled"}},
		{"index":6,"codec_name":"dvd_subtitle","tags":{"language":"hin"}},
		{"index":7,"codec_name":"dvb_subtitle","tags":{}},
		{"index":8,"codec_name":"eia_608","tags":{"language":"spa"}}
	]}`)
	parsed, err := parseSubtitleProbeJSON(probeJSON)
	if err != nil {
		t.Fatalf("parseSubtitleProbeJSON failed: %v", err)
	}
	if len(parsed) != 6 {
		t.Fatalf("expected 6 classified subtitle tracks, got %d: %+v", len(parsed), parsed)
	}
	if parsed[0].Index != 0 || parsed[0].streamIndex != 3 || parsed[0].Kind != "text" || parsed[0].Unsupported {
		t.Fatalf("unexpected supported SRT track: %+v", parsed[0])
	}
	if parsed[1].Index != 1 || parsed[1].streamIndex != 5 || parsed[1].Kind != "styled" || !parsed[1].Styled || parsed[1].Unsupported {
		t.Fatalf("unexpected supported ASS track: %+v", parsed[1])
	}
	if parsed[2].Index != -1 || parsed[2].Kind != "bitmap" || !parsed[2].Unsupported || parsed[2].Codec != "hdmv_pgs_subtitle" {
		t.Fatalf("unexpected PGS track: %+v", parsed[2])
	}
	if parsed[3].Index != -1 || parsed[3].Kind != "bitmap" || !parsed[3].Unsupported || parsed[3].Codec != "dvd_subtitle" {
		t.Fatalf("unexpected VOBSUB track: %+v", parsed[3])
	}
	if parsed[4].Index != -1 || parsed[4].Kind != "bitmap" || !parsed[4].Unsupported || parsed[4].Codec != "dvb_subtitle" {
		t.Fatalf("unexpected DVBSUB track: %+v", parsed[4])
	}
	if parsed[5].Index != -1 || parsed[5].Kind != "unsupported" || !parsed[5].Unsupported || parsed[5].Codec != "eia_608" {
		t.Fatalf("unexpected unknown unsupported track: %+v", parsed[5])
	}
}

func TestDTSProbeAcceptedAndIndependentSegments(t *testing.T) {
	if !SupportedAudioCodecs["dts"] || !SupportedAudioCodecs["dca"] {
		t.Fatal("expected both dts and dca in SupportedAudioCodecs")
	}
	if os.Getenv("VIBESYNC_FIXTURES") == "" {
		t.Skip("VIBESYNC_FIXTURES required")
	}
	dts := filepath.Join(os.Getenv("VIBESYNC_FIXTURES"), "avsync", "av-dts.mkv")
	if _, err := os.Stat(dts); err != nil {
		t.Skip("av-dts.mkv fixture missing")
	}
	eng := testOpenEngine(t)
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
	snap, err := sess.OpenManifest(context.Background(), "g1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(snap.Body), "#EXT-X-INDEPENDENT-SEGMENTS") {
		t.Fatalf("missing EXT-X-INDEPENDENT-SEGMENTS in playlist:\n%s", string(snap.Body))
	}
}

func TestTargetReadyLockedAndRandomForwardBackwardSeeks(t *testing.T) {
	// 1. Unit check: targetReadyLocked holds premature playlist until targetPos is covered,
	//    then falls back cleanly after readyTargetWait or EOF.
	now := time.Now()
	g := &generation{offset: 596, targetPos: 600, firstReadyAt: now}
	ready, waitDur := g.targetReadyLocked(now, true, 598)
	if ready || waitDur <= 0 || waitDur > readyTargetWait {
		t.Fatalf("expected wait when windowEnd=598 < targetPos=600, got ready=%v wait=%v", ready, waitDur)
	}
	if ok, _ := g.targetReadyLocked(now, true, 600.25); !ok {
		t.Fatal("expected ready once windowEnd reaches targetPos + 0.25")
	}
	if ok, _ := g.targetReadyLocked(now.Add(readyTargetWait), true, 598); !ok {
		t.Fatal("expected ready fallback after readyTargetWait elapses")
	}
	g.eof = true
	if ok, _ := g.targetReadyLocked(now, true, 598); !ok {
		t.Fatal("expected ready immediately on EOF")
	}

	// 2. Integration check: random forward/backward seeks on 65m E-AC-3 MKV fixture.
	fix, err := filepath.Abs(filepath.Join("..", "..", "..", ".tools", "avsync", "av-eac3-65m.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(fix); err != nil {
		t.Skip("av-eac3-65m.mkv fixture missing")
	}
	eng := testOpenEngine(t)
	defer eng.Close()
	info, err := eng.Probe(context.Background(), fix)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := eng.StartSession("testrandseek0001", fix, info)
	if err != nil {
		t.Fatal(err)
	}
	positions := []float64{600, 2100, 3000, 240, 3500, 12}
	var prevGen uint64
	for _, pos := range positions {
		gen, off, serr := sess.SyncPlayback(pos, false)
		if serr != nil {
			t.Fatalf("seek to %.1fs failed: %v", pos, serr)
		}
		if gen == prevGen || off > pos+0.5 || pos-off > 20 {
			t.Fatalf("unexpected gen/offset for seek %.1fs: prev=%d gen=%d off=%.3f", pos, prevGen, gen, off)
		}
		prevGen = gen
		snap, merr := sess.OpenManifest(context.Background(), fmt.Sprintf("g%d", gen))
		if merr != nil {
			t.Fatalf("manifest for g%d (pos=%.1f) failed: %v", gen, pos, merr)
		}
		if snap.WindowEnd < pos && !snap.EOF {
			t.Fatalf("first manifest for g%d did not cover target pos=%.1f (window=%.2f..%.2f)", gen, pos, snap.WindowStart, snap.WindowEnd)
		}
	}
}
