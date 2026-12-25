package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"vibesync/internal/compat"
	"vibesync/internal/room"
)

func countFFmpegProcesses() int {
	cmd := exec.Command("powershell.exe", "-NoProfile", "-Command", "@(Get-Process ffmpeg -ErrorAction SilentlyContinue).Count")
	out, err := cmd.Output()
	if err != nil {
		return -1
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return -1
	}
	return n
}

func TestStressHTTPMultiViewer(t *testing.T) {
	if os.Getenv("VIBESYNC_STRESS") != "1" {
		t.Skip("set VIBESYNC_STRESS=1 to run HTTP multi-viewer stress tests")
	}
	dir := os.Getenv("VIBESYNC_STRESS_DIR")
	if dir == "" {
		dir, _ = filepath.Abs(filepath.Join("..", "..", "..", ".tools", "stress"))
	}
	scenarios := []struct {
		file    string
		viewers int
		limMiB  int
		durSec  int
	}{
		{"p2_22m.mkv", 1, 512, 22},
		{"p2_22m.mkv", 3, 512, 22},
		{"p2_22m.mkv", 5, 512, 22},
		{"p2_22m.mkv", 10, 512, 22},
		{"p3_45m.mkv", 3, 512, 22},
		{"p3_45m.mkv", 5, 512, 22},
		{"p3_45m.mkv", 10, 512, 22},
	}

	for _, sc := range scenarios {
		src := filepath.Join(dir, sc.file)
		if _, err := os.Stat(src); err != nil {
			t.Logf("SKIP missing %s", sc.file)
			continue
		}
		t.Run(fmt.Sprintf("%s_%dv_%dMiB", sc.file, sc.viewers, sc.limMiB), func(t *testing.T) {
			t.Setenv("LOCALAPPDATA", t.TempDir())
			t.Setenv("APPDATA", t.TempDir())
			eng := compat.Open()
			if eng == nil {
				t.Fatal("compat.Open returned nil")
			}
			defer eng.Close()
			if _, err := eng.SetCacheLimitMiB(sc.limMiB); err != nil {
				t.Fatal(err)
			}
			s := &room.Store{Compat: eng}
			srv := httptest.NewServer(New(s, http.NotFoundHandler(), nil))
			defer srv.Close()

			owner, err := s.Create("HostStress", false)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Admin(owner, room.Command{Action: "end"})
			if err := s.SelectMovie(owner, src); err != nil {
				t.Fatal(err)
			}
			// Read movie ID and code from host WS snapshot.
			wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/live"
			hostWS, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Origin": {srv.URL}, "Cookie": {cookieName + "=" + owner}})
			if err != nil {
				t.Fatal(err)
			}
			defer hostWS.Close()
			_ = hostWS.WriteMessage(websocket.TextMessage, []byte(`{"host":true}`))
			var view room.View
			for view.Movie == nil || view.Code == "" {
				hostWS.SetReadDeadline(time.Now().Add(5 * time.Second))
				if err := hostWS.ReadJSON(&view); err != nil {
					t.Fatal(err)
				}
			}
			movieID := view.Movie.ID
			code := view.Code
			gen := uint64(1)
			if view.Movie.Compat != nil && view.Movie.Compat.Generation > 0 {
				gen = view.Movie.Compat.Generation
			}

			// Start playback.
			_ = hostWS.WriteJSON(map[string]any{"action": "play", "movieId": movieID})

			// Authenticate N viewers sharing 127.0.0.1 with separate cookie jars (like real browsers).
			type testViewer struct {
				id     string
				client *http.Client
			}
			viewers := make([]testViewer, sc.viewers)
			for i := 0; i < sc.viewers; i++ {
				tok, jerr := s.Join(code, fmt.Sprintf("V%d", i+1))
				if jerr != nil {
					t.Fatal(jerr)
				}
				sub, serr := s.Subscribe(tok, false)
				if serr != nil {
					t.Fatal(serr)
				}
				defer sub.Close()
				jar, _ := cookiejar.New(nil)
				cl := &http.Client{Timeout: 10 * time.Second, Jar: jar}
				body, _ := json.Marshal(map[string]string{"token": tok})
				req, _ := http.NewRequest("POST", srv.URL+"/api/media-session", bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Origin", srv.URL)
				res, err := cl.Do(req)
				if err != nil || res.StatusCode != 200 {
					t.Fatalf("media-session failed: err=%v status=%v", err, res)
				}
				var ms struct{ Viewer string }
				_ = json.NewDecoder(res.Body).Decode(&ms)
				res.Body.Close()
				viewers[i] = testViewer{id: ms.Viewer, client: cl}
			}

			var totalBytes atomic.Int64
			var ok200, err404, err409, err429, err503, errOther atomic.Int64
			var maxFFmpeg atomic.Int64
			stopSample := make(chan struct{})
			sampleDone := make(chan struct{})
			go func() {
				defer close(sampleDone)
				tk := time.NewTicker(1 * time.Second)
				defer tk.Stop()
				for {
					select {
					case <-stopSample:
						return
					case <-tk.C:
						n := int64(countFFmpegProcesses())
						if n > maxFFmpeg.Load() {
							maxFFmpeg.Store(n)
						}
					}
				}
			}()

			record := func(code int) {
				switch code {
				case 200:
					ok200.Add(1)
				case 404:
					err404.Add(1)
				case 409:
					err409.Add(1)
				case 429:
					err429.Add(1)
				case 503:
					err503.Add(1)
				default:
					errOther.Add(1)
				}
			}

			start := time.Now()
			deadline := start.Add(time.Duration(sc.durSec) * time.Second)
			var wg sync.WaitGroup
			for i, tv := range viewers {
				wg.Add(1)
				go func(idx int, tv testViewer) {
					defer wg.Done()
					// Stagger late joiners (last viewer joins after 4s; second-to-last throttles reads slightly).
					if sc.viewers >= 3 && idx == sc.viewers-1 {
						time.Sleep(4 * time.Second)
					}
					client := tv.client
					vID := tv.id
					fetched := map[string]bool{}
					for time.Now().Before(deadline) {
						plURL := fmt.Sprintf("%s/api/movie/%s/compat/g%d/index.m3u8?viewer=%s", srv.URL, movieID, gen, vID)
						resp, err := client.Get(plURL)
						if err != nil {
							errOther.Add(1)
							time.Sleep(250 * time.Millisecond)
							continue
						}
						raw, _ := io.ReadAll(resp.Body)
						resp.Body.Close()
						record(resp.StatusCode)
						if resp.StatusCode != 200 {
							time.Sleep(250 * time.Millisecond)
							continue
						}
						totalBytes.Add(int64(len(raw)))
						// Fetch every newly published segment URI in the playlist (preserving ?viewer= token!).
						for _, line := range strings.Split(string(raw), "\n") {
							ln := strings.TrimSpace(line)
							if strings.HasPrefix(ln, "seg-") && !fetched[ln] {
								fetched[ln] = true
								sURL := fmt.Sprintf("%s/api/movie/%s/compat/g%d/%s", srv.URL, movieID, gen, ln)
								sr, serr := client.Get(sURL)
								if serr != nil {
									errOther.Add(1)
									continue
								}
								n, _ := io.Copy(io.Discard, sr.Body)
								sr.Body.Close()
								record(sr.StatusCode)
								totalBytes.Add(n)
								// Simulate slightly slow viewer on idx == viewers-2.
								if sc.viewers >= 5 && idx == sc.viewers-2 {
									time.Sleep(150 * time.Millisecond)
								}
							}
						}
						time.Sleep(500 * time.Millisecond)
					}
				}(i, tv)
			}
			wg.Wait()
			close(stopSample)
			<-sampleDone
			elapsed := time.Since(start).Seconds()
			hostMbps := float64(totalBytes.Load()) * 8.0 / elapsed / 1_000_000
			perViewerMbps := hostMbps / float64(sc.viewers)
			stats := eng.Stats()
			t.Logf("[HTTP-ONLY] %s viewers=%d lim=%dMiB elapsed=%.1fs egress=%.2fMbps perViewer=%.2fMbps 200=%d 404=%d 409=%d 429=%d 503=%d other=%d maxFFmpeg=%d used=%.2fMiB turnovers=%d state=%s",
				sc.file, sc.viewers, sc.limMiB, elapsed, hostMbps, perViewerMbps,
				ok200.Load(), err404.Load(), err409.Load(), err429.Load(), err503.Load(), errOther.Load(),
				maxFFmpeg.Load(), float64(stats.UsedBytes)/(1024*1024), stats.Turnovers, stats.WorkerState)
		})
	}
}
