package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"vibesync/internal/compat"
	"vibesync/internal/room"
)

func TestMultiAudioPermissionGatingAndNoClockImpact(t *testing.T) {
	if os.Getenv("VIBESYNC_FFMPEG_DIR") == "" || os.Getenv("VIBESYNC_MULTILANG_DIR") == "" {
		t.Skip("VIBESYNC_FFMPEG_DIR and VIBESYNC_MULTILANG_DIR required")
	}
	tri := filepath.Join(os.Getenv("VIBESYNC_MULTILANG_DIR"), "tri_mixed.mkv")
	if _, err := os.Stat(tri); err != nil {
		t.Skip("tri_mixed.mkv missing")
	}
	s := &room.Store{Compat: compat.Open()}
	defer s.Compat.Close()
	owner, err := s.Create("Host", false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Admin(owner, room.Command{Action: "end"})
	hostSub, _ := s.Subscribe(owner, true)
	defer hostSub.Close()
	if err := s.SelectMovie(owner, tri); err != nil {
		t.Fatal(err)
	}
	v0, _ := hostSub.Snapshot()
	if v0.Movie == nil || v0.Movie.Compat == nil || !v0.Movie.Compat.MultiAudio || len(v0.Movie.Compat.AudioTracks) != 3 {
		t.Fatalf("expected 3-track multi-audio compat movie, got %+v", v0.Movie)
	}
	movieID := v0.Movie.ID

	guestToken, err := s.Join(v0.Code, "Guest")
	if err != nil {
		t.Fatal(err)
	}
	guestSub, _ := s.Subscribe(guestToken, false)
	defer guestSub.Close()

	srv := httptest.NewServer(New(s, http.NotFoundHandler(), nil))
	defer srv.Close()

	get := func(path, auth string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest("GET", srv.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+auth)
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}

	// Default mode is subtitles-only: guest sees only a0 in index.m3u8 and gets 403 for a1/a2.
	code, master := get("/api/movie/"+movieID+"/compat/g1/index.m3u8", guestToken)
	if code != 200 || !strings.Contains(master, `URI="a0.m3u8"`) || strings.Contains(master, `URI="a1.m3u8"`) {
		t.Fatalf("subtitles-only master unexpected status=%d body=%s", code, master)
	}
	for _, path := range []string{
		"/api/movie/" + movieID + "/compat/g1/a1.m3u8",
		"/api/movie/" + movieID + "/compat/g1/a2.m3u8",
		"/api/movie/" + movieID + "/compat/g1/a1-seg-00000.m4s",
		"/api/movie/" + movieID + "/compat/g1/a2-init-0.mp4",
	} {
		st, _ := get(path, guestToken)
		if st != 403 {
			t.Fatalf("expected 403 for %s under subtitles-only, got %d", path, st)
		}
	}
	// Guest cannot switch room media-mode to enable alternate audio.
	if err := guestSub.ApplyMediaPermissions(room.MediaEnableBoth); err == nil {
		t.Fatal("guest must not be able to change media-mode")
	}
	if err := s.Admin(guestToken, room.Command{Action: "media-mode", Mode: room.MediaEnableBoth}); err == nil {
		t.Fatal("guest must not be able to change media-mode via admin")
	}

	// Host enables enable-both -> playback revision & generation stay unchanged, all 3 tracks return 200.
	pbBefore := v0.Playback
	if err := hostSub.ApplyMediaPermissions(room.MediaEnableBoth); err != nil {
		t.Fatal(err)
	}
	vAfter, _ := hostSub.Snapshot()
	if vAfter.Playback.Revision != pbBefore.Revision || vAfter.Playback.SeekRevision != pbBefore.SeekRevision || vAfter.Movie.Compat.Generation != v0.Movie.Compat.Generation {
		t.Fatalf("media-mode altered playback/gen: before=%+v/%d after=%+v/%d", pbBefore, v0.Movie.Compat.Generation, vAfter.Playback, vAfter.Movie.Compat.Generation)
	}
	code, masterAllow := get("/api/movie/"+movieID+"/compat/g1/index.m3u8", guestToken)
	if code != 200 || !strings.Contains(masterAllow, `URI="a1.m3u8"`) || !strings.Contains(masterAllow, `URI="a2.m3u8"`) {
		t.Fatalf("enable-both master missing tracks status=%d body=%s", code, masterAllow)
	}
	for _, pl := range []string{"video.m3u8", "a0.m3u8", "a1.m3u8", "a2.m3u8", "a1-seg-00000.m4s", "a2-seg-00000.m4s"} {
		st, _ := get("/api/movie/"+movieID+"/compat/g1/"+pl, guestToken)
		if st != 200 {
			t.Fatalf("expected 200 for %s under enable-both, got %d", pl, st)
		}
	}

	// Host switches to disable-both -> alternate audio immediately returns 403 again.
	if err := hostSub.ApplyMediaPermissions(room.MediaDisableBoth); err != nil {
		t.Fatal(err)
	}
	if st, _ := get("/api/movie/"+movieID+"/compat/g1/a1.m3u8", guestToken); st != 403 {
		t.Fatalf("expected 403 for a1.m3u8 under disable-both, got %d", st)
	}
	if st, _ := get("/api/movie/"+movieID+"/compat/g1/a0.m3u8", guestToken); st != 200 {
		t.Fatalf("default audio a0.m3u8 must remain 200 under disable-both, got %d", st)
	}
	if st, _ := get("/api/movie/"+movieID+"/compat/g1/a1.m3u8", "bogus"); st != 403 {
		t.Fatalf("unauthenticated request must return 403, got %d", st)
	}
}
