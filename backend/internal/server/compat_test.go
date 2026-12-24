package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"vibesync/internal/compat"
	"vibesync/internal/room"
	"vibesync/internal/testmedia"
)

func TestCompatAuthorizationAndSeparateMediaRateLimit(t *testing.T) {
	s := &room.Store{Compat: compat.Open()}
	defer s.Compat.Close()
	owner, _ := s.Create("Host", false)
	defer s.Admin(owner, room.Command{Action: "end"})

	mp4 := filepath.Join(t.TempDir(), "movie.mp4")
	if err := os.WriteFile(mp4, testmedia.MP4("avc1"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.SelectMovie(owner, mp4); err != nil {
		t.Fatal(err)
	}
	hostSub, _ := s.Subscribe(owner, true)
	defer hostSub.Close()
	view, _ := hostSub.Snapshot()

	srv := httptest.NewServer(New(s, http.NotFoundHandler(), nil))
	defer srv.Close()

	// Unauthorized compat asset request must be rejected with 403.
	res, err := srv.Client().Get(srv.URL + "/api/movie/" + view.Movie.ID + "/compat/g1/index.m3u8")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatalf("unauthorized compat request got %d, want 403", res.StatusCode)
	}

	// Verify /api/movie/ uses separate media quota so >120 segment requests do not exhaust /api/health.
	for i := 0; i < 150; i++ {
		req, _ := http.NewRequest("GET", srv.URL+"/api/movie/"+view.Movie.ID+"/compat/g1/seg-00000.m4s", nil)
		r, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode == 429 {
			t.Fatalf("media quota tripped early at request %d", i)
		}
	}
	hRes, err := srv.Client().Get(srv.URL + "/api/health")
	if err != nil {
		t.Fatal(err)
	}
	hRes.Body.Close()
	if hRes.StatusCode != 200 {
		t.Fatalf("media requests exhausted general API quota: status=%d", hRes.StatusCode)
	}
	if csp := hRes.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "media-src 'self' blob:") {
		t.Fatalf("missing media-src 'self' blob: in CSP: %q", csp)
	}
}

func TestMediaRateLimitSharedIP(t *testing.T) {
	if os.Getenv("VIBESYNC_FFMPEG_DIR") == "" || os.Getenv("VIBESYNC_FIXTURES") == "" {
		t.Skip("VIBESYNC_FFMPEG_DIR and VIBESYNC_FIXTURES required")
	}
	ddp := filepath.Join(os.Getenv("VIBESYNC_FIXTURES"), "ddp51.mkv")
	if _, err := os.Stat(ddp); err != nil {
		t.Skip("ddp51.mkv missing")
	}

	// Simulate 1-minute HLS window per viewer behind one shared IP:
	// - join burst: index.m3u8 + init.mp4 + 5 initial segments (7 req)
	// - steady-state 2s segments for 56s: 28 playlist polls + 28 segments (56 req)
	// - 1 distant seek burst: index.m3u8 + init.mp4 + 4 segments (6 req)
	// Total = 69 authenticated media requests/viewer/minute.
	runScenario := func(t *testing.T, viewers int, assertZero429 bool) {
		t.Helper()
		s := &room.Store{Compat: compat.Open()}
		defer s.Compat.Close()
		owner, err := s.Create("Host", false)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Admin(owner, room.Command{Action: "end"})
		hostSub, _ := s.Subscribe(owner, true)
		defer hostSub.Close()
		if err := s.SelectMovie(owner, ddp); err != nil {
			t.Fatal(err)
		}
		view, _ := hostSub.Snapshot()
		movieID := view.Movie.ID

		srv := httptest.NewServer(New(s, http.NotFoundHandler(), nil))
		defer srv.Close()

		type guestAuth struct {
			viewer string
			cookie *http.Cookie
		}
		guests := make([]guestAuth, viewers)
		var subs []*room.Subscription
		defer func() {
			for _, sub := range subs {
				sub.Close()
			}
		}()
		for i := 0; i < viewers; i++ {
			tok, err := s.Join(view.Code, fmt.Sprintf("Guest%d", i))
			if err != nil {
				t.Fatal(err)
			}
			sub, err := s.Subscribe(tok, false)
			if err != nil {
				t.Fatal(err)
			}
			subs = append(subs, sub)
			viewerID := s.MediaIdentity(tok)
			guests[i] = guestAuth{
				viewer: viewerID,
				cookie: &http.Cookie{Name: "vs_media_" + viewerID, Value: tok, Path: "/api/movie/"},
			}
		}

		// Warm g1 so concurrent startup tests rate limits rather than FFmpeg wait timeouts.
		warmReq, _ := http.NewRequest("GET", srv.URL+"/api/movie/"+movieID+"/compat/g1/index.m3u8?viewer="+guests[0].viewer, nil)
		warmReq.AddCookie(guests[0].cookie)
		if wr, err := srv.Client().Do(warmReq); err != nil {
			t.Fatal(err)
		} else {
			wr.Body.Close()
		}

		var total, okCount, rl429, otherErr atomic.Int64
		fetchAsset := func(g guestAuth, asset string) {
			total.Add(1)
			req, _ := http.NewRequest("GET", srv.URL+"/api/movie/"+movieID+"/compat/g1/"+asset+"?viewer="+g.viewer, nil)
			req.AddCookie(g.cookie)
			res, err := srv.Client().Do(req)
			if err != nil {
				otherErr.Add(1)
				return
			}
			res.Body.Close()
			switch res.StatusCode {
			case 200, 404: // 404 is fine for synthetic high segment index in rate-limit probe
				okCount.Add(1)
			case 429:
				rl429.Add(1)
			default:
				otherErr.Add(1)
			}
		}

		var wg sync.WaitGroup
		for _, g := range guests {
			wg.Add(1)
			go func(g guestAuth) {
				defer wg.Done()
				// Startup burst (7 reqs)
				fetchAsset(g, "index.m3u8")
				fetchAsset(g, "init.mp4")
				for seg := 0; seg < 5; seg++ {
					fetchAsset(g, fmt.Sprintf("seg-%05d.m4s", seg))
				}
				// Steady-state 2s polling (28 polls + 28 segments = 56 reqs)
				for tick := 0; tick < 28; tick++ {
					fetchAsset(g, "index.m3u8")
					fetchAsset(g, fmt.Sprintf("seg-%05d.m4s", tick%10))
				}
				// Simulated distant seek burst (6 reqs)
				fetchAsset(g, "index.m3u8")
				fetchAsset(g, "init.mp4")
				for seg := 0; seg < 4; seg++ {
					fetchAsset(g, fmt.Sprintf("seg-%05d.m4s", seg))
				}
			}(g)
		}
		wg.Wait()

		// Unauthorized probe must still return 403 (or 429 if flooded), never 200.
		unauthReq, _ := http.NewRequest("GET", srv.URL+"/api/movie/"+movieID+"/compat/g1/index.m3u8", nil)
		ur, err := srv.Client().Do(unauthReq)
		if err != nil {
			t.Fatal(err)
		}
		ur.Body.Close()
		t.Logf("viewers=%d total=%d ok=%d status429=%d otherErr=%d unauthStatus=%d",
			viewers, total.Load(), okCount.Load(), rl429.Load(), otherErr.Load(), ur.StatusCode)
		if ur.StatusCode == 200 {
			t.Fatal("unauthorized media request succeeded")
		}
		if assertZero429 && rl429.Load() > 0 {
			t.Fatalf("expected 0 HTTP 429 for %d shared-IP viewers (%d reqs), got %d", viewers, total.Load(), rl429.Load())
		}
		if otherErr.Load() > 0 {
			t.Fatalf("unexpected non-200/404/429 responses: %d", otherErr.Load())
		}
	}

	t.Run("3_viewers", func(t *testing.T) { runScenario(t, 3, true) })
	t.Run("10_viewers", func(t *testing.T) { runScenario(t, 10, true) })
	t.Run("flood_protection_preserved", func(t *testing.T) {
		s := &room.Store{Compat: compat.Open()}
		defer s.Compat.Close()
		srv := httptest.NewServer(New(s, http.NotFoundHandler(), nil))
		defer srv.Close()
		got429 := 0
		for i := 0; i < 1220; i++ {
			r, err := srv.Client().Get(srv.URL + "/api/movie/0000000000000000/compat/g1/index.m3u8")
			if err != nil {
				t.Fatal(err)
			}
			r.Body.Close()
			if r.StatusCode == 200 {
				t.Fatal("unauthorized request succeeded")
			}
			if r.StatusCode == 429 {
				got429++
			}
		}
		if got429 == 0 {
			t.Fatal("media flood protection did not trigger HTTP 429 past quota")
		}
		// General API quota must remain independent and unaffected by media flood.
		hr, err := srv.Client().Get(srv.URL + "/api/health")
		if err != nil {
			t.Fatal(err)
		}
		hr.Body.Close()
		if hr.StatusCode != 200 {
			t.Fatalf("media flood blocked /api/health: status=%d", hr.StatusCode)
		}
		t.Logf("flood_1220_reqs status429=%d health=%d", got429, hr.StatusCode)
	})
}

func TestCacheConfigAndClearEndpointsOwnerOnly(t *testing.T) {
	s := &room.Store{Compat: compat.Open()}
	defer s.Compat.Close()
	owner, _ := s.Create("Host", false)
	defer s.Admin(owner, room.Command{Action: "end"})
	srv := httptest.NewServer(New(s, http.NotFoundHandler(), nil))
	defer srv.Close()

	// Unauthenticated requests must be rejected with 403.
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/api/cache", ""},
		{"POST", "/api/cache/limit", `{"cacheLimitMiB":256}`},
		{"POST", "/api/cache/clear", `{}`},
	} {
		req, _ := http.NewRequest(tc.method, srv.URL+tc.path, strings.NewReader(tc.body))
		if tc.method == "POST" {
			req.Header.Set("Origin", srv.URL)
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 403 {
			t.Fatalf("%s %s unauth got %d, want 403", tc.method, tc.path, res.StatusCode)
		}
	}

	// Owner can query, reject invalid limit, update valid limit, and clear unused cache.
	cookie := &http.Cookie{Name: cookieName, Value: owner}
	reqGet, _ := http.NewRequest("GET", srv.URL+"/api/cache", nil)
	reqGet.AddCookie(cookie)
	resGet, err := srv.Client().Do(reqGet)
	if err != nil || resGet.StatusCode != 200 {
		t.Fatalf("owner GET /api/cache failed: status=%v err=%v", resGet, err)
	}
	resGet.Body.Close()

	reqBad, _ := http.NewRequest("POST", srv.URL+"/api/cache/limit", strings.NewReader(`{"cacheLimitMiB":123}`))
	reqBad.AddCookie(cookie)
	reqBad.Header.Set("Origin", srv.URL)
	reqBad.Header.Set("Content-Type", "application/json")
	resBad, err := srv.Client().Do(reqBad)
	if err != nil || resBad.StatusCode != 400 {
		t.Fatalf("invalid limit got %v err=%v, want 400", resBad, err)
	}
	resBad.Body.Close()

	reqClr, _ := http.NewRequest("POST", srv.URL+"/api/cache/clear", strings.NewReader(`{}`))
	reqClr.AddCookie(cookie)
	reqClr.Header.Set("Origin", srv.URL)
	reqClr.Header.Set("Content-Type", "application/json")
	resClr, err := srv.Client().Do(reqClr)
	if err != nil || resClr.StatusCode != 200 {
		t.Fatalf("owner clear failed: status=%v err=%v", resClr, err)
	}
	resClr.Body.Close()
}
