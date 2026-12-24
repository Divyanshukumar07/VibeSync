package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"vibesync/internal/room"
	"vibesync/internal/testmedia"
)

func TestMovieRangesAndAuthorization(t *testing.T) {
	rooms := &room.Store{}
	owner, _ := rooms.Create("host", true)
	host, _ := rooms.Subscribe(owner, true)
	defer host.Close()
	state, _ := host.Snapshot()
	guest, _ := rooms.Join(state.Code, "guest")
	sub, _ := rooms.Subscribe(guest, false)
	defer sub.Close()
	file := filepath.Join(t.TempDir(), "test.mp4")
	data := testmedia.MP4("0123456789")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := rooms.SelectMovie(guest, file); err == nil {
		t.Fatal("guest selected file")
	}
	if err := rooms.SelectMovie(owner, file); err != nil {
		t.Fatal(err)
	}
	state, _ = host.Snapshot()
	id := state.Movie.ID
	pending, _ := sub.Snapshot()
	if pending.Movie != nil {
		t.Fatal("pending metadata leak")
	}
	srv := httptest.NewServer(New(rooms, http.NotFoundHandler(), nil))
	defer srv.Close()
	check := func(token, ran string, status int, want string) {
		t.Helper()
		r, _ := http.NewRequest("GET", srv.URL+"/api/movie/"+id, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Range", ran)
		res, e := http.DefaultClient.Do(r)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != status {
			t.Fatalf("range %s: status %d, want %d", ran, res.StatusCode, status)
		}
		if status < 300 && string(b) != want {
			t.Fatalf("range %s: %q", ran, b)
		}
	}
	check("", "", 403, "")
	check(guest, "", 403, "")
	check(owner, "", 403, "") // Owner identity is never a LAN bearer credential.
	hostState, _ := host.Snapshot()
	rooms.Admin(owner, room.Command{Action: "accept", ID: hostState.Waiting[0].ID})
	check(guest, "bytes=2-5", 206, string(data[2:6]))
	check(guest, "bytes=-3", 206, "789")
	check(guest, "bytes=7-", 206, string(data[7:]))
	check(guest, "", 200, string(data))
	check(guest, "bytes=999-1000", 416, "")
	check(guest, "bytes=bad", 416, "")
	check(guest, "bytes=0-1,4-5", 416, "")
	rq, _ := http.NewRequest("POST", srv.URL+"/api/media-session", strings.NewReader(`{"token":"`+guest+`"}`))
	rq.Header.Set("Origin", srv.URL)
	rq.Header.Set("Content-Type", "application/json")
	res, e := http.DefaultClient.Do(rq)
	if e != nil {
		t.Fatal(e)
	}
	res.Body.Close()
	if res.StatusCode != 200 || len(res.Cookies()) != 1 || !res.Cookies()[0].HttpOnly {
		t.Fatal("media cookie exchange")
	}
	for _, viewer := range []string{"wrong", rooms.MediaIdentity(guest)} {
		rq, _ = http.NewRequest("GET", srv.URL+"/api/movie/"+id+"?viewer="+viewer, nil)
		rq.AddCookie(res.Cookies()[0])
		response, e := http.DefaultClient.Do(rq)
		if e != nil {
			t.Fatal(e)
		}
		response.Body.Close()
		want := 200
		if viewer == "wrong" {
			want = 403
		}
		if response.StatusCode != want {
			t.Fatal("media identity scope", response.StatusCode)
		}
	}
	_, reader, _ := rooms.OpenMovie(guest, id)
	sub.Close()
	check(guest, "", 403, "")
	if _, e := reader.Read(make([]byte, 2)); e == nil {
		t.Fatal("disconnected reader retained access")
	}
	sub2, _ := rooms.Subscribe(guest, false)
	defer sub2.Close()
	check(guest, "bytes=0-1", 206, string(data[:2]))
	rejected, _ := rooms.Join(state.Code, "guest")
	rs, _ := rooms.Subscribe(rejected, false)
	defer rs.Close()
	hostState, _ = host.Snapshot()
	rooms.Admin(owner, room.Command{Action: "reject", ID: hostState.Waiting[0].ID})
	check(rejected, "", 403, "")
	// Same admission boundary and unmodified byte offsets for Matroska.
	mkv := filepath.Join(t.TempDir(), "movie.MKV")
	header := "\x1a\x45\xdf\xa3\x8b\x42\x82\x88matroska\x18\x53\x80\x67\xff\x16\x54\xae\x6b\x89\xae\x87\x86\x85V_VP9"
	if e := os.WriteFile(mkv, []byte(header+"0123456789"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := rooms.SelectMovie(owner, mkv); e != nil {
		t.Fatal(e)
	}
	check(guest, "bytes=0-1", 403, "") // replaced movie
	state, _ = host.Snapshot()
	id = state.Movie.ID
	check("", "bytes=0-3", 403, "")
	check(rejected, "bytes=0-3", 403, "")
	check(guest, "bytes=0-3", 206, header[:4])
	check(guest, "bytes=-3", 206, "789")
	check(guest, "bytes=99-", 416, "")
	check(guest, "bytes=bad", 416, "")
	stop := func(identity string, want int) {
		t.Helper()
		req, _ := http.NewRequest("POST", srv.URL+"/api/admin", strings.NewReader(`{"action":"stop-movie","id":"`+id+`"}`))
		req.Header.Set("Origin", srv.URL)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+guest)
		if identity != "" {
			req.AddCookie(&http.Cookie{Name: cookieName, Value: identity})
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("stop got %d, want %d", resp.StatusCode, want)
		}
	}
	stop("", 403)
	stop(guest, 403)
	check(guest, "bytes=-3", 206, "789")
	stop(owner, 204)
	check(guest, "bytes=-3", 403, "")
	rooms.Admin(owner, room.Command{Action: "end"})
	check(owner, "", 403, "")
	check(guest, "", 403, "")
}

func TestLargeSparseMovie(t *testing.T) {
	path := filepath.Join(t.TempDir(), "large.mp4")
	f, e := os.Create(path)
	if e != nil {
		t.Fatal(e)
	}
	f.Close()
	if runtime.GOOS == "windows" {
		if out, e := exec.Command("fsutil", "sparse", "setflag", path).CombinedOutput(); e != nil {
			t.Skipf("Sparse files unavailable: %s %v", out, e)
		}
	}
	const size int64 = 23 * 1024 * 1024 * 1024
	if e = os.Truncate(path, size); e != nil {
		t.Fatal(e)
	}
	f, _ = os.OpenFile(path, os.O_WRONLY, 0600)
	if _, e = f.WriteAt(testmedia.MP4(""), 0); e != nil {
		t.Fatal(e)
	}
	f.WriteAt([]byte("tail"), size-4)
	f.Close()
	rooms := &room.Store{}
	owner, _ := rooms.Create("host", false)
	sub, _ := rooms.Subscribe(owner, true)
	defer sub.Close()
	defer rooms.Admin(owner, room.Command{Action: "end"})
	if e = rooms.SelectMovie(owner, path); e != nil {
		t.Fatal(e)
	}
	v, _ := sub.Snapshot()
	srv := httptest.NewServer(New(rooms, http.NotFoundHandler(), nil))
	defer srv.Close()
	r, _ := http.NewRequest("GET", srv.URL+"/api/movie/"+v.Movie.ID, nil)
	r.AddCookie(&http.Cookie{Name: "vs_owner", Value: owner})
	r.Header.Set("Range", "bytes=-4")
	res, e := http.DefaultClient.Do(r)
	if e != nil {
		t.Fatal(e)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != 206 || string(b) != "tail" || res.ContentLength != 4 {
		t.Fatal(res.StatusCode, string(b), res.ContentLength)
	}
}
