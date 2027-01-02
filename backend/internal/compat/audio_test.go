package compat

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func multilangFixture(t *testing.T, name string) string {
	t.Helper()
	dir := os.Getenv("VIBESYNC_MULTILANG_DIR")
	if dir == "" {
		t.Skip("VIBESYNC_MULTILANG_DIR not set")
	}
	p := filepath.Join(dir, name)
	if _, err := os.Stat(p); err != nil {
		t.Skipf("fixture %s missing", name)
	}
	return p
}

func TestAudioLabelDisambiguationAndHelpers(t *testing.T) {
	tracks := []AudioTrack{
		{ID: "a0", Index: 0, Codec: "aac", Language: "eng", Default: true},
		{ID: "a1", Index: 1, Codec: "aac", Language: "eng"},
		{ID: "a2", Index: 2, Codec: "eac3", Language: "und"},
		{ID: "a3", Index: 3, Codec: "ac3", Title: "Director Cut"},
		{ID: "a4", Index: 4, Codec: "aac", Language: "hin", Title: "HDHub4u.Ag"},
		{ID: "a5", Index: 5, Codec: "aac", Language: "ko-KR", Title: "HDHub4u.Ag"},
	}
	buildAudioLabels(tracks)
	if tracks[0].Label != "English · AAC #1" || tracks[1].Label != "English · AAC #2" {
		t.Fatalf("duplicate labels not disambiguated: %+v", tracks[:2])
	}
	if tracks[2].Label != "Audio Track 3 · EAC3" {
		t.Fatalf("unknown language label mismatch: %q", tracks[2].Label)
	}
	if tracks[3].Label != "Director Cut" {
		t.Fatalf("title label mismatch: %q", tracks[3].Label)
	}
	if tracks[4].Label != "Hindi" || tracks[5].Label != "Korean" {
		t.Fatalf("promo title overrode language metadata: %+v", tracks[4:6])
	}
	if got := resolveLanguageName("eng", "hi-IN"); got != "Hindi" {
		t.Fatalf("resolveLanguageName should prefer language_ietf: got %q", got)
	}
	if !isPromoOrGenericTitle("HDHub4u.Ag") || isPromoOrGenericTitle("Director Cut") {
		t.Fatal("isPromoOrGenericTitle classification mismatch")
	}
	if pts, ok := parseFrameMD5StartPTS([]byte("#tb 0: 1/1000\n0, 2596594, 2596677, 41, 58981, deadbeef\n")); !ok || pts < 2596.676 || pts > 2596.678 {
		t.Fatalf("parseFrameMD5StartPTS failed: %v %v", pts, ok)
	}
	if !HasMultiAudioHint([]string{"V_MPEG4/ISO/AVC", "A_AAC", "A_AAC"}) {
		t.Fatal("expected HasMultiAudioHint=true for 2 AAC tracks")
	}
	if HasMultiAudioHint([]string{"V_MPEG4/ISO/AVC", "A_EAC3"}) {
		t.Fatal("expected HasMultiAudioHint=false for 1 audio track")
	}
	if idx, ok := ParseAudioTrackAsset("a3.m3u8"); !ok || idx != 3 {
		t.Fatalf("ParseAudioTrackAsset(a3.m3u8) = %d, %v", idx, ok)
	}
	if idx, ok := ParseAudioTrackAsset("a7-seg-00012.m4s"); !ok || idx != 7 {
		t.Fatalf("ParseAudioTrackAsset(a7-seg-00012.m4s) = %d, %v", idx, ok)
	}
	if _, ok := ParseAudioTrackAsset("a8.m3u8"); ok {
		t.Fatal("expected a8.m3u8 rejected")
	}
	if _, ok := ParseAudioTrackAsset("video.m3u8"); ok {
		t.Fatal("expected video.m3u8 rejected")
	}
}

func TestMasterPlaylistPolicyAndViewerRewrite(t *testing.T) {
	tracks := []AudioTrack{
		{ID: "a0", Index: 0, Codec: "eac3", Language: "eng", Label: "English", Default: true},
		{ID: "a1", Index: 1, Codec: "eac3", Language: "hin", Label: "Hindi \"HD\",1"},
		{ID: "a2", Index: 2, Codec: "ac3", Language: "jpn", Label: "Japanese"},
	}
	denied := string(renderMasterPlaylist(tracks, 0, false, 3_000_000).Body)
	if !strings.Contains(denied, `URI="a0.m3u8"`) || strings.Contains(denied, `URI="a1.m3u8"`) || strings.Contains(denied, `URI="a2.m3u8"`) {
		t.Fatalf("denied master playlist leaked non-default audio: %s", denied)
	}
	allowed := string(renderMasterPlaylist(tracks, 0, true, 3_000_000).Body)
	if !strings.Contains(allowed, `URI="a0.m3u8"`) || !strings.Contains(allowed, `URI="a1.m3u8"`) || !strings.Contains(allowed, `URI="a2.m3u8"`) {
		t.Fatalf("allowed master playlist missing audio renditions: %s", allowed)
	}
	if strings.Contains(allowed, `"HD",1`) {
		t.Fatalf("HLS attribute quoting not sanitized: %s", allowed)
	}
	rewritten := string(RewritePlaylistViewer([]byte(allowed), "viewer_1"))
	if !strings.Contains(rewritten, `URI="a1.m3u8?viewer=viewer_1"`) || !strings.Contains(rewritten, "video.m3u8?viewer=viewer_1") {
		t.Fatalf("RewritePlaylistViewer missed master playlist URIs: %s", rewritten)
	}
	media := "#EXTM3U\n#EXT-X-MAP:URI=\"a1-init-0.mp4\"\n#EXTINF:2.0,\na1-seg-00000.m4s\n"
	rwMedia := string(RewritePlaylistViewer([]byte(media), "viewer_1"))
	if !strings.Contains(rwMedia, `URI="a1-init-0.mp4?viewer=viewer_1"`) || !strings.Contains(rwMedia, "a1-seg-00000.m4s?viewer=viewer_1") {
		t.Fatalf("RewritePlaylistViewer missed audio media URIs: %s", rwMedia)
	}
}

func TestMultiAudioProbeAndSharedVideoSession(t *testing.T) {
	eng := testOpenEngine(t)
	defer eng.Close()

	// 1. Two-track E-AC-3 fixture.
	dual := multilangFixture(t, "dual_eac3.mkv")
	info, needsCompat, err := eng.ProbeMedia(context.Background(), dual)
	if err != nil {
		t.Fatal(err)
	}
	if !needsCompat || !info.MultiAudio || len(info.AudioTracks) != 2 || info.DefaultAudio != 0 {
		t.Fatalf("unexpected dual probe: needs=%v info=%+v", needsCompat, info)
	}

	// 2. Three-track mixed-codec fixture (AAC + E-AC-3 + AC-3).
	tri := multilangFixture(t, "tri_mixed.mkv")
	triInfo, triCompat, err := eng.ProbeMedia(context.Background(), tri)
	if err != nil {
		t.Fatal(err)
	}
	if !triCompat || !triInfo.MultiAudio || len(triInfo.AudioTracks) != 3 {
		t.Fatalf("unexpected tri probe: needs=%v info=%+v", triCompat, triInfo)
	}
	if triInfo.AudioTracks[0].Codec != "aac" || triInfo.AudioTracks[1].Codec != "eac3" || triInfo.AudioTracks[2].Codec != "ac3" {
		t.Fatalf("unexpected tri codecs: %+v", triInfo.AudioTracks)
	}

	// 3. Duplicate language + missing language fixture.
	dup := multilangFixture(t, "dup_nolang.mkv")
	dupInfo, dupCompat, err := eng.ProbeMedia(context.Background(), dup)
	if err != nil {
		t.Fatal(err)
	}
	if !dupCompat || !dupInfo.MultiAudio || len(dupInfo.AudioTracks) != 3 {
		t.Fatalf("unexpected dup probe: needs=%v info=%+v", dupCompat, dupInfo)
	}
	if dupInfo.AudioTracks[0].Label == dupInfo.AudioTracks[1].Label {
		t.Fatalf("duplicate English tracks share identical label: %+v", dupInfo.AudioTracks)
	}
	if dupInfo.AudioTracks[2].Label != "Audio Track 3 · AAC" {
		t.Fatalf("missing language track label mismatch: %+v", dupInfo.AudioTracks)
	}

	// 4. Long-GOP dual fixture.
	longGop := multilangFixture(t, "dual_longgop.mkv")
	lgInfo, lgCompat, err := eng.ProbeMedia(context.Background(), longGop)
	if err != nil {
		t.Fatal(err)
	}
	if !lgCompat || !lgInfo.MultiAudio || len(lgInfo.AudioTracks) != 2 {
		t.Fatalf("unexpected longgop probe: needs=%v info=%+v", lgCompat, lgInfo)
	}

	// Run real shared-video multi-audio HLS session on tri_mixed.mkv.
	sess, err := eng.StartSession("multitest0000001", tri, triInfo)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if _, _, err := sess.SyncPlayback(0, true); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Policy denied: only default audio advertised, non-default playlist and segments rejected with ErrForbidden.
	mDeny, err := sess.OpenAssetManifest(ctx, "g1", "index.m3u8", AudioPolicy{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mDeny.Body), `URI="a0.m3u8"`) || strings.Contains(string(mDeny.Body), `URI="a1.m3u8"`) {
		t.Fatalf("denied master leaked alternate tracks: %s", mDeny.Body)
	}
	if _, err := sess.OpenAssetManifest(ctx, "g1", "a1.m3u8", AudioPolicy{}); err != ErrForbidden {
		t.Fatalf("expected ErrForbidden for a1.m3u8 when denied, got %v", err)
	}
	if _, err := sess.AcquireAssetWithPolicy("g1", "a2-seg-00000.m4s", AudioPolicy{}); err != ErrForbidden {
		t.Fatalf("expected ErrForbidden for a2-seg-00000.m4s when denied, got %v", err)
	}

	// Policy allowed: master lists all 3 tracks; video + a0 + a1 + a2 playlists and segments all serve cleanly.
	all := AudioPolicy{AllowAlternate: true}
	mAllow, err := sess.OpenAssetManifest(ctx, "g1", "index.m3u8", all)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`URI="a0.m3u8"`, `URI="a1.m3u8"`, `URI="a2.m3u8"`, "video.m3u8"} {
		if !strings.Contains(string(mAllow.Body), want) {
			t.Fatalf("master missing %s: %s", want, mAllow.Body)
		}
	}
	for _, pl := range []string{"video.m3u8", "a0.m3u8", "a1.m3u8", "a2.m3u8"} {
		snap, err := sess.OpenAssetManifest(ctx, "g1", pl, all)
		if err != nil {
			t.Fatalf("OpenAssetManifest(%s): %v", pl, err)
		}
		if len(snap.Body) == 0 {
			t.Fatalf("empty playlist %s", pl)
		}
	}
	// Pin one segment per rendition and confirm disk ledger includes audio + video.
	for _, asset := range []string{"v-init-0.mp4", "v-seg-00000.m4s", "a0-init-0.mp4", "a0-seg-00000.m4s", "a1-init-0.mp4", "a1-seg-00000.m4s", "a2-init-0.mp4", "a2-seg-00000.m4s"} {
		h, err := sess.AcquireAssetWithPolicy("g1", asset, all)
		if err != nil {
			t.Fatalf("AcquireAssetWithPolicy(%s): %v", asset, err)
		}
		if h.Size <= 0 {
			t.Fatalf("empty asset %s", asset)
		}
		h.Close()
	}
	// Wait briefly for poll tick and confirm tracked bytes match on-disk bytes closely.
	time.Sleep(250 * time.Millisecond)
	tracked := sess.CacheBytes()
	onDisk := dirSizeRecursive(sess.rootDir)
	if tracked <= 0 || onDisk <= 0 {
		t.Fatalf("expected positive cache accounting: tracked=%d onDisk=%d", tracked, onDisk)
	}
	diff := tracked - onDisk
	if diff < 0 {
		diff = -diff
	}
	if diff > 1024*1024 {
		t.Fatalf("tracked cache diverged from disk: tracked=%d onDisk=%d diff=%d", tracked, onDisk, diff)
	}
}

func TestDeterministicBFrameSeekAndPromoLabels(t *testing.T) {
	eng := testOpenEngine(t)
	defer eng.Close()
	src := multilangFixture(t, "dual_longgop.mkv")
	dir := t.TempDir()
	srt := filepath.Join(dir, "cues.srt")
	srtBody := "1\n00:00:02,000 --> 00:00:04,500\nCueStart\n\n2\n00:00:12,000 --> 00:00:14,500\nCueMid\n\n3\n00:00:20,000 --> 00:00:22,500\nCueEnd\n"
	if err := os.WriteFile(srt, []byte(srtBody), 0600); err != nil {
		t.Fatal(err)
	}
	mkv := filepath.Join(dir, "bframe_promo.mkv")
	// Minimal runtime omits the unused matroska muxer; allow a separate fixture-authoring binary
	// while all VibeSync ProbeMedia/ProbeSubtitles/HLS/seek calls execute on eng (the runtime under test).
	fixtureFF := strings.TrimSpace(os.Getenv("VIBESYNC_FIXTURE_FFMPEG"))
	if fixtureFF == "" {
		fixtureFF = eng.ffmpeg
	}
	cmd := exec.Command(fixtureFF,
		"-hide_banner", "-loglevel", "error", "-y",
		"-i", src,
		"-i", srt,
		"-map", "0:v:0", "-map", "0:a:0", "-map", "0:a:1", "-map", "1:s:0",
		"-c:v", "copy",
		"-c:a", "aac", "-b:a", "96k", "-ac", "2", "-ar", "48000",
		"-c:s", "srt",
		"-output_ts_offset", "0.120",
		"-metadata:s:a:0", "language=hin", "-metadata:s:a:0", "title=HDHub4u.Ag",
		"-metadata:s:a:1", "language=kor", "-metadata:s:a:1", "title=HDHub4u.Ag",
		"-metadata:s:s:0", "language=eng", "-metadata:s:s:0", "title=HDHub4u.Ag",
		"-disposition:a:0", "default",
		mkv,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("synthetic mkv failed: %v (%s)", err, string(out))
	}
	ctx := context.Background()
	info, needsCompat, err := eng.ProbeMedia(ctx, mkv)
	if err != nil {
		t.Fatal(err)
	}
	if !needsCompat || !info.MultiAudio || len(info.AudioTracks) != 2 {
		t.Fatalf("unexpected probe: needs=%v info=%+v", needsCompat, info)
	}
	if info.AudioTracks[0].Label != "Hindi" || info.AudioTracks[1].Label != "Korean" {
		t.Fatalf("promo title leaked in audio labels: %+v", info.AudioTracks)
	}
	if info.FormatStartTime < 0.08 {
		t.Fatalf("expected non-zero FormatStartTime, got %.6f", info.FormatStartTime)
	}
	subs, err := eng.ProbeSubtitles(ctx, mkv)
	if err != nil || len(subs) != 1 || subs[0].Title != "English" {
		t.Fatalf("expected clean English subtitle label, got %+v err=%v", subs, err)
	}
	sc := eng.NewSubtitleCache(mkv, subs)
	defer sc.Close()
	vtt, err := sc.GetWebVTT(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(vtt), "00:02.000 --> 00:04.500") || !strings.Contains(string(vtt), "00:12.000 --> 00:14.500") || !strings.Contains(string(vtt), "00:20.000 --> 00:22.500") {
		t.Fatalf("unexpected shifted WebVTT timestamps:\n%s", string(vtt))
	}
	for _, target := range []float64{3.0, 12.5, 21.0} {
		seekArg, actualOff, err := eng.findSeekStart(ctx, mkv, target, info.FormatStartTime)
		if err != nil {
			t.Fatalf("findSeekStart(%.1f): %v", target, err)
		}
		rawPts, ok := eng.probeActualSeekPTS(ctx, mkv, seekArg)
		if !ok {
			t.Fatalf("probeActualSeekPTS failed at %.1f", seekArg)
		}
		want := rawPts - info.FormatStartTime
		if want < 0 {
			want = 0
		}
		if diff := actualOff - want; diff < -0.01 || diff > 0.01 {
			t.Fatalf("target=%.1f actualOff=%.3f want=%.3f", target, actualOff, want)
		}
	}
}

func TestSignalMetadataAndSeekAlignment(t *testing.T) {
	eng := testOpenEngine(t)
	defer eng.Close()
	moviePath := `C:\Users\Divyanshu Kumar\Videos\SignalS02E01.mkv`
	if _, err := os.Stat(moviePath); err != nil {
		t.Skip("local SignalS02E01.mkv not present")
	}
	ctx := context.Background()
	info, needsCompat, err := eng.ProbeMedia(ctx, moviePath)
	if err != nil {
		t.Fatal(err)
	}
	if !needsCompat || !info.MultiAudio || len(info.AudioTracks) != 2 {
		t.Fatalf("unexpected Signal probe: needs=%v info=%+v", needsCompat, info)
	}
	if info.AudioTracks[0].Label != "Hindi" || info.AudioTracks[1].Label != "Korean" {
		t.Fatalf("expected Hindi/Korean labels without promo noise, got %+v", info.AudioTracks)
	}
	if info.FormatStartTime < 0.03 || info.FormatStartTime > 0.05 {
		t.Fatalf("unexpected format start_time: %.6f", info.FormatStartTime)
	}
	subs, err := eng.ProbeSubtitles(ctx, moviePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(subs) != 2 || subs[0].Title != "English" || subs[1].Title != "English" {
		t.Fatalf("expected clean English subtitle labels without promo noise, got %+v", subs)
	}
	// Verify seek alignment across start, middle, and near-end where raw -ss kf jumped 2-10s back.
	for _, target := range []float64{45, 600, 1200, 1800, 2600} {
		seekArg, actualOff, err := eng.findSeekStart(ctx, moviePath, target, info.FormatStartTime)
		if err != nil {
			t.Fatalf("findSeekStart(%.0f): %v", target, err)
		}
		rawPts, ok := eng.probeActualSeekPTS(ctx, moviePath, seekArg)
		if !ok {
			t.Fatalf("probeActualSeekPTS(%.3f) failed", seekArg)
		}
		expectedOff := rawPts - info.FormatStartTime
		if expectedOff < 0 {
			expectedOff = 0
		}
		diff := actualOff - expectedOff
		if diff < 0 {
			diff = -diff
		}
		if diff > 0.01 {
			t.Fatalf("target=%.0f offset mismatch: actualOff=%.3f expectedOff=%.3f diff=%.3f", target, actualOff, expectedOff, diff)
		}
	}
}
