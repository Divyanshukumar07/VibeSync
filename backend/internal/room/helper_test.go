package room

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"vibesync/internal/compat"
	"vibesync/internal/helper"
)

func TestSystemAPolicyHostOnlyAndResetsOnEnd(t *testing.T) {
	s := &Store{}
	owner, err := s.Create("Host", false)
	if err != nil {
		t.Fatal(err)
	}
	hostSub, err := s.Subscribe(owner, true)
	if err != nil {
		t.Fatal(err)
	}
	defer hostSub.Close()
	v0, _ := hostSub.Snapshot()
	if v0.SystemAEnabled || s.SystemAEnabled() {
		t.Fatal("System A must default OFF")
	}
	guestTok, err := s.Join(v0.Code, "Guest")
	if err != nil {
		t.Fatal(err)
	}
	guestSub, err := s.Subscribe(guestTok, false)
	if err != nil {
		t.Fatal(err)
	}
	defer guestSub.Close()

	on := true
	if err := s.Admin(guestTok, Command{Action: "system-a", Enabled: &on}); !errors.Is(err, ErrDenied) {
		t.Fatalf("guest Admin system-a expected ErrDenied, got %v", err)
	}
	if err := guestSub.ApplySystemA(&on); !errors.Is(err, ErrDenied) {
		t.Fatalf("guest ApplySystemA expected ErrDenied, got %v", err)
	}
	if err := s.Admin(owner, Command{Action: "system-a"}); !errors.Is(err, ErrAction) {
		t.Fatalf("nil enabled expected ErrAction, got %v", err)
	}
	if _, err := s.SnapshotSegmentCatalog(guestTok); !errors.Is(err, ErrDenied) {
		t.Fatalf("guest catalog expected ErrDenied, got %v", err)
	}
	if err := hostSub.ApplySystemA(&on); err != nil {
		t.Fatalf("host ApplySystemA failed: %v", err)
	}
	gv, _ := guestSub.Snapshot()
	if !gv.SystemAEnabled || !s.SystemAEnabled() {
		t.Fatal("expected System A enabled on guest snapshot")
	}
	cat, err := s.SnapshotSegmentCatalog(owner)
	if err != nil || cat.ActiveMovie || !cat.SystemAEnabled {
		t.Fatalf("unexpected empty-movie catalog: %+v %v", cat, err)
	}
	if err := s.Admin(owner, Command{Action: "end"}); err != nil {
		t.Fatal(err)
	}
	if s.SystemAEnabled() {
		t.Fatal("room end must reset System A policy to false")
	}
}

func TestStage6SegmentSourceContractWithCompat(t *testing.T) {
	if strings.TrimSpace(os.Getenv("VIBESYNC_FFMPEG_DIR")) == "" {
		t.Skip("VIBESYNC_FFMPEG_DIR required")
	}
	mkvPath, err := filepath.Abs(filepath.Join("..", "..", "..", ".tools", "avsync", "av-eac3-10s.mkv"))
	if err != nil {
		t.Skip("cannot resolve av-eac3-10s.mkv")
	}
	if _, err := os.Stat(mkvPath); err != nil {
		t.Skip("av-eac3-10s.mkv fixture missing")
	}

	eng := compat.Open()
	if eng == nil {
		t.Fatal("compat.Open() returned nil")
	}
	defer eng.Close()

	s := &Store{Compat: eng}
	owner, err := s.Create("Host", false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Admin(owner, Command{Action: "end"})
	hostSub, _ := s.Subscribe(owner, true)
	defer hostSub.Close()

	if err := s.SelectMovie(owner, mkvPath); err != nil {
		t.Fatalf("SelectMovie failed: %v", err)
	}
	v0, _ := hostSub.Snapshot()
	if v0.Movie == nil || v0.Movie.Compat == nil || !v0.Movie.Compat.Available {
		t.Fatalf("expected active compat movie, got %+v", v0.Movie)
	}
	movieID := v0.Movie.ID

	// Wait briefly for first published segment in Stage 6 sliding window.
	var cat helper.SegmentCatalog
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = s.OpenCompatManifest(ctx, owner, movieID, "g1", "index.m3u8", "")
		cancel()
		cat, err = s.SnapshotSegmentCatalog(owner)
		if err == nil && len(cat.Segments) > 0 {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if len(cat.Segments) == 0 {
		t.Fatalf("expected published Stage 6 segments in catalog, got %+v err=%v", cat, err)
	}
	seg := cat.Segments[0]
	if seg.MovieID != movieID || seg.Generation == 0 || !seg.CacheCovered || seg.SizeBytes <= 0 {
		t.Fatalf("unexpected segment descriptor: %+v", seg)
	}
	if strings.Contains(seg.AssetName, `\`) || strings.Contains(seg.AssetName, "/") || strings.Contains(seg.AssetName, "av-eac3-10s") {
		t.Fatalf("catalog leaked filesystem path in asset name: %q", seg.AssetName)
	}

	// Join and connect an admitted guest member (H-1: non-members cannot hold helper tokens).
	guestTok, err := s.Join(v0.Code, "HelperGuest")
	if err != nil {
		t.Fatal(err)
	}
	guestSub, err := s.Subscribe(guestTok, false)
	if err != nil {
		t.Fatal(err)
	}
	defer guestSub.Close()
	gv, _ := guestSub.Snapshot()
	helperID := gv.Self

	// Host System A OFF -> cannot mint relay tokens.
	if _, _, err := s.IssueHelperSegmentToken(owner, helperID, seg.AssetName, 30*time.Second); !errors.Is(err, helper.ErrSystemADisabled) {
		t.Fatalf("expected ErrSystemADisabled while host OFF, got %v", err)
	}

	// Enable System A, verify playlist token & non-member token rejected (H-1, H-11).
	on := true
	if err := hostSub.ApplySystemA(&on); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.IssueHelperSegmentToken(owner, helperID, "index.m3u8", 30*time.Second); !errors.Is(err, compat.ErrInvalid) {
		t.Fatalf("playlist token issuance expected ErrInvalid, got %v", err)
	}
	if _, _, err := s.IssueHelperSegmentToken(owner, "ghost-member", seg.AssetName, 30*time.Second); !errors.Is(err, ErrDenied) {
		t.Fatalf("non-member token issuance expected ErrDenied, got %v", err)
	}
	tok, claims, err := s.IssueHelperSegmentToken(owner, helperID, seg.AssetName, 30*time.Second)
	if err != nil {
		t.Fatalf("IssueHelperSegmentToken failed: %v", err)
	}
	genTok := "g" + strconvFormat(claims.Generation)
	h, desc, err := s.OpenHelperSegment(tok, movieID, genTok, seg.AssetName)
	if err != nil {
		t.Fatalf("OpenHelperSegment failed: %v", err)
	}
	defer h.Close()

	raw, err := io.ReadAll(h.File)
	if err != nil || int64(len(raw)) != desc.SizeBytes {
		t.Fatalf("expected handle rewound to 0 and full read: n=%d want=%d err=%v", len(raw), desc.SizeBytes, err)
	}
	sum := sha256.Sum256(raw)
	if err := helper.VerifySHA256(desc.SHA256, hex.EncodeToString(sum[:])); err != nil {
		t.Fatalf("segment SHA-256 mismatch: %v", err)
	}

	// Wrong generation and wrong movie rejected.
	if _, _, err := s.OpenHelperSegment(tok, movieID, "g99", seg.AssetName); !errors.Is(err, ErrDenied) {
		t.Fatalf("wrong generation expected ErrDenied, got %v", err)
	}
	if _, _, err := s.OpenHelperSegment(tok, "wrong-movie", genTok, seg.AssetName); !errors.Is(err, ErrDenied) {
		t.Fatalf("wrong movie expected ErrDenied, got %v", err)
	}

	// H-2: Seeking to a new generation retires the old generation token immediately even during 15s grace.
	if newGen, _, serr := s.movie.compat.SyncPlayback(4.0, true); serr == nil && newGen != claims.Generation {
		if _, _, err := s.OpenHelperSegment(tok, movieID, genTok, seg.AssetName); !errors.Is(err, ErrDenied) {
			t.Fatalf("retired generation %s must be denied after seek to g%d, got %v", genTok, newGen, err)
		}
	}

	// H-1: Kicking the helper member immediately revokes their token.
	// Mint fresh token on current active gen first if seek advanced generation.
	activeGen, _ := s.movie.compat.ActiveStatus()
	if activeGen != claims.Generation {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = s.OpenCompatManifest(ctx, owner, movieID, "g"+strconvFormat(activeGen), "index.m3u8", "")
		cancel()
		if cat2, cerr := s.SnapshotSegmentCatalog(owner); cerr == nil && len(cat2.Segments) > 0 {
			tok, claims, err = s.IssueHelperSegmentToken(owner, helperID, cat2.Segments[0].AssetName, 30*time.Second)
			if err != nil {
				t.Fatalf("re-issue after seek failed: %v", err)
			}
			genTok = "g" + strconvFormat(claims.Generation)
			seg = cat2.Segments[0]
		}
	}
	if err := s.Admin(owner, Command{Action: "kick", ID: helperID}); err != nil {
		t.Fatalf("kick failed: %v", err)
	}
	if _, _, err := s.OpenHelperSegment(tok, movieID, genTok, seg.AssetName); !errors.Is(err, ErrDenied) {
		t.Fatalf("kicked helper token must be rejected, got %v", err)
	}

	// Turning host System A OFF immediately revokes helper segment access.
	off := false
	_ = hostSub.ApplySystemA(&off)
	if _, _, err := s.OpenHelperSegment(tok, movieID, genTok, seg.AssetName); !errors.Is(err, helper.ErrSystemADisabled) {
		t.Fatalf("disabled System A expected ErrSystemADisabled, got %v", err)
	}
}

func TestStage6MultiAudioPermissionGatingInHelperContract(t *testing.T) {
	if strings.TrimSpace(os.Getenv("VIBESYNC_FFMPEG_DIR")) == "" {
		t.Skip("VIBESYNC_FFMPEG_DIR required")
	}
	tri, err := filepath.Abs(filepath.Join("..", "..", "..", ".tools", "multilang", "tri_mixed.mkv"))
	if err != nil {
		t.Skip("cannot resolve tri_mixed.mkv")
	}
	if _, err := os.Stat(tri); err != nil {
		t.Skip("tri_mixed.mkv fixture missing")
	}
	eng := compat.Open()
	if eng == nil {
		t.Fatal("compat.Open() returned nil")
	}
	defer eng.Close()
	s := &Store{Compat: eng}
	owner, err := s.Create("Host", false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Admin(owner, Command{Action: "end"})
	hostSub, _ := s.Subscribe(owner, true)
	defer hostSub.Close()
	on := true
	_ = hostSub.ApplySystemA(&on)
	v0, _ := hostSub.Snapshot()
	guestTok, err := s.Join(v0.Code, "HelperGuest2")
	if err != nil {
		t.Fatal(err)
	}
	guestSub, err := s.Subscribe(guestTok, false)
	if err != nil {
		t.Fatal(err)
	}
	defer guestSub.Close()
	gv, _ := guestSub.Snapshot()
	if err := s.SelectMovie(owner, tri); err != nil {
		t.Fatalf("SelectMovie tri_mixed failed: %v", err)
	}
	v0, _ = hostSub.Snapshot()
	if v0.Movie == nil || v0.Movie.Compat == nil || !v0.Movie.Compat.MultiAudio || len(v0.Movie.Compat.AudioTracks) < 2 {
		t.Fatalf("expected multi-audio movie, got %+v", v0.Movie)
	}
	// Default room MediaPermissions is subtitles-only (alternate audio disallowed).
	altIdx := 0
	if v0.Movie.Compat.DefaultAudio == 0 {
		altIdx = 1
	}
	altAsset := "a" + strconvFormat(uint64(altIdx)) + "-seg-00000.m4s"
	if _, _, err := s.IssueHelperSegmentToken(owner, gv.Self, altAsset, 30*time.Second); !errors.Is(err, compat.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for disallowed alternate audio asset %s, got %v", altAsset, err)
	}
	// Enable audio -> alternate audio token issuance now permitted (catalog reflects AllowAlternate).
	if err := hostSub.ApplyMediaPermissions(MediaEnableBoth); err != nil {
		t.Fatal(err)
	}
	cat, err := s.SnapshotSegmentCatalog(owner)
	if err != nil || !cat.AllowAlternate || !cat.MultiAudio {
		t.Fatalf("expected AllowAlternate & MultiAudio in catalog, got %+v %v", cat, err)
	}
}

func strconvFormat(v uint64) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
