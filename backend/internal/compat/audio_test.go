package compat

import (
	"context"
	"os"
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
	}
	buildAudioLabels(tracks)
	if tracks[0].Label != "English · AAC #1" || tracks[1].Label != "English · AAC #2" {
		t.Fatalf("duplicate labels not disambiguated: %+v", tracks[:2])
	}
	if tracks[2].Label != "Track 3 (Unknown)" {
		t.Fatalf("unknown language label mismatch: %q", tracks[2].Label)
	}
	if tracks[3].Label != "Director Cut" {
		t.Fatalf("title label mismatch: %q", tracks[3].Label)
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
	if !strings.Contains(dupInfo.AudioTracks[2].Label, "Unknown") {
		t.Fatalf("missing language track not labeled Unknown: %+v", dupInfo.AudioTracks[2])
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
