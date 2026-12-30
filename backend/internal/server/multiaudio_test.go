package server

import (
	"bytes"
	"encoding/json"
	"github.com/gorilla/websocket"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

	// A lock revokes the override even for a client that misses the locked snapshot.
	if err := hostSub.ApplyDefaultAudio(movieID, "a2"); err != nil {
		t.Fatal(err)
	}
	prefix := "/api/movie/" + movieID + "/compat/g1/"
	if st, _ := get(prefix+"index.m3u8?audio=a0", guestToken); st != 403 {
		t.Fatal("native HLS master bypassed the lock")
	}
	code, master = get(prefix+"index.m3u8", guestToken)
	if code != 200 || strings.Count(master, "#EXT-X-MEDIA:") != 1 || !strings.Contains(master, `DEFAULT=YES,AUTOSELECT=YES,URI="a2.m3u8"`) {
		t.Fatalf("locked Japanese master: %d %s", code, master)
	}
	for _, suffix := range []string{".m3u8", "-init-0.mp4", "-seg-00000.m4s"} {
		for track, want := range map[string]int{"a0": 403, "a1": 403, "a2": 200} {
			if st, _ := get(prefix+track+suffix, guestToken); st != want {
				t.Fatalf("%s%s: got %d want %d", track, suffix, st, want)
			}
		}
	}
	if st, _ := get("/api/movie/"+movieID, guestToken); st != 403 {
		t.Fatal("raw file bypass")
	}
	if err := hostSub.ApplyMediaPermissions(room.MediaAudioOnly); err != nil {
		t.Fatal(err)
	}
	_, raw, err := s.OpenMovie(guestToken, movieID)
	if err != nil {
		t.Fatal(err)
	}
	if st, body := get(prefix+"index.m3u8?audio=a1", guestToken); st != 200 || strings.Count(body, "#EXT-X-MEDIA:") != 1 || !strings.Contains(body, "a1.m3u8") {
		t.Fatalf("native master: %d %s", st, body)
	}
	code, master = get(prefix+"index.m3u8", guestToken)
	if code != 200 || strings.Count(master, "#EXT-X-MEDIA:") != 3 || !strings.Contains(master, `DEFAULT=YES,AUTOSELECT=YES,URI="a2.m3u8"`) {
		t.Fatalf("unlocked master: %s", master)
	}
	if err := hostSub.ApplyMediaPermissions(room.MediaSubtitlesOnly); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Read(make([]byte, 1)); err != room.ErrDenied {
		t.Fatal("stale raw file read")
	}
	if err := hostSub.ApplyMediaPermissions(room.MediaEnableBoth); err != nil {
		t.Fatal(err)
	}
	v, _ := guestSub.Snapshot()
	if v.Movie.Compat.AudioLock != 2 || v.Movie.Compat.DefaultAudioTrackID != "a2" || *v.Playback != *pbBefore || v.Movie.Compat.Generation != v0.Movie.Compat.Generation {
		t.Fatalf("lost default, lock or playback changed %+v %+v", v.Movie.Compat, v.Playback)
	}
	if err := s.SelectMovie(owner, tri); err != nil {
		t.Fatal(err)
	}
	if err := hostSub.ApplyDefaultAudio(movieID, "a1"); err != room.ErrAction {
		t.Fatal("stale movie command")
	}
	v, _ = guestSub.Snapshot()
	if v.Movie.Compat.DefaultAudioTrackID != "a0" || v.Movie.Compat.AudioLock != 0 {
		t.Fatal("replacement inherited policy")
	}
}

func TestDefaultAudioAuthorization(t *testing.T) {
	dir := os.Getenv("VIBESYNC_MULTILANG_DIR")
	if dir == "" || os.Getenv("VIBESYNC_FFMPEG_DIR") == "" {
		t.Skip("multilingual fixtures required")
	}
	s := &room.Store{Compat: compat.Open()}
	defer s.Compat.Close()
	owner, _ := s.Create("Host", false)
	defer s.Admin(owner, room.Command{Action: "end"})
	host, _ := s.Subscribe(owner, true)
	defer host.Close()
	if err := s.SelectMovie(owner, filepath.Join(dir, "tri_mixed.mkv")); err != nil {
		t.Fatal(err)
	}
	initial, _ := host.Snapshot()
	guest, _ := s.Join(initial.Code, "Guest")
	sub, _ := s.Subscribe(guest, false)
	defer sub.Close()
	srv := httptest.NewServer(New(s, http.NotFoundHandler(), nil))
	defer srv.Close()
	cmd := room.Command{Action: "default-audio", MovieID: initial.Movie.ID, ID: "a1"}
	admin := func(token string, command room.Command, want int) {
		t.Helper()
		body, _ := json.Marshal(command)
		req, _ := http.NewRequest("POST", srv.URL+"/api/admin", bytes.NewReader(body))
		req.Header.Set("Origin", srv.URL)
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.AddCookie(&http.Cookie{Name: cookieName, Value: token})
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want && !(want == 403 && res.StatusCode == 429) {
			t.Fatalf("admin status %d want %d", res.StatusCode, want)
		}
	}
	other := &room.Store{}
	foreign, _ := other.Create("Host", false)
	defer other.Admin(foreign, room.Command{Action: "end"})
	for _, token := range []string{"", guest, foreign} {
		admin(token, cmd, 403)
	}
	for _, id := range []string{"", "a7", "Hindi", "../a1"} {
		bad := cmd
		bad.ID = id
		admin(owner, bad, 400)
	}
	on := true
	if err := s.Admin(owner, room.Command{Action: "policy", Approval: &on}); err != nil {
		t.Fatal(err)
	}
	pending, _ := s.Join(initial.Code, "Pending")
	ps, _ := s.Subscribe(pending, false)
	defer ps.Close()
	admin(pending, cmd, 403)
	if ps.ApplyDefaultAudio(cmd.MovieID, cmd.ID) != room.ErrDenied {
		t.Fatal("pending")
	}
	hv, _ := host.Snapshot()
	if err := s.Admin(owner, room.Command{Action: "reject", ID: hv.Waiting[0].ID}); err != nil {
		t.Fatal(err)
	}
	admin(pending, cmd, 403)
	if ps.ApplyDefaultAudio(cmd.MovieID, cmd.ID) != room.ErrDenied {
		t.Fatal("rejected")
	}

	dial := func(token string, isHost bool) *websocket.Conn {
		h := http.Header{"Origin": {srv.URL}}
		hello := map[string]any{"token": token}
		if isHost {
			h.Set("Cookie", cookieName+"="+token)
			hello = map[string]any{"host": true}
		}
		c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/api/live", h)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetReadDeadline(time.Now().Add(8 * time.Second))
		if err := c.WriteJSON(hello); err != nil {
			t.Fatal(err)
		}
		var v room.View
		if err := c.ReadJSON(&v); err != nil || v.Movie == nil {
			t.Fatalf("initial snapshot: %v", err)
		}
		return c
	}
	gc, hc := dial(guest, false), dial(owner, true)
	barrier := func(c *websocket.Conn) {
		if err := c.WriteJSON(map[string]string{"action": "clock", "requestId": "done"}); err != nil {
			t.Fatal(err)
		}
		for {
			var v struct{ Clock string }
			if err := c.ReadJSON(&v); err != nil {
				t.Fatal(err)
			}
			if v.Clock == "done" {
				return
			}
		}
	}
	for i := 0; i < 130; i++ {
		if err := gc.WriteJSON(map[string]any{"action": cmd.Action, "movieId": cmd.MovieID, "id": "a2", "role": "host"}); err != nil {
			t.Fatal(err)
		}
	}
	barrier(gc)
	if v, _ := host.Snapshot(); v.Movie.Compat.DefaultAudioTrackID != "a0" {
		t.Fatal("forged role changed default")
	}
	if err := hc.WriteJSON(map[string]string{"action": cmd.Action, "movieId": cmd.MovieID, "id": cmd.ID}); err != nil {
		t.Fatal(err)
	}
	barrier(hc)
	if v, _ := sub.Snapshot(); v.Movie.Compat.DefaultAudioTrackID != "a1" {
		t.Fatal("guest starved host WS quota")
	}
	if err := s.Leave(guest); err != nil {
		t.Fatal(err)
	}
	if sub.ApplyDefaultAudio(cmd.MovieID, "a0") != room.ErrDenied {
		t.Fatal("revoked")
	}
	for i := 0; i < 130; i++ {
		admin(guest, cmd, 403)
	}
	cmd.ID = "a2"
	admin(owner, cmd, 204)
	if v, _ := host.Snapshot(); v.Movie.Compat.DefaultAudioTrackID != "a2" {
		t.Fatal("host HTTP mutation lost")
	}
}
