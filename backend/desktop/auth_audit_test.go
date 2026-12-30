package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"vibesync/internal/room"
	"vibesync/internal/server"
)

func TestDesktopHostOnlyRoutesRejectMissingOrGuestCredentials(t *testing.T) {
	d := newDesktop()
	rooms := &room.Store{}
	owner, _ := rooms.Create("Owner", false)
	host, _ := rooms.Subscribe(owner, true)
	defer host.Close()
	hv, _ := host.Snapshot()
	guestTok, _ := rooms.Join(hv.Code, "Guest")

	calls := 0
	d.openMovie = func(tok string) error {
		if !rooms.IsOwner(tok) {
			return room.ErrDenied
		}
		calls++
		return nil
	}
	d.openLogs = func(tok string) error {
		if !rooms.IsOwner(tok) {
			return room.ErrDenied
		}
		calls++
		return nil
	}
	d.openCache = func(tok string) error {
		if !rooms.IsOwner(tok) {
			return room.ErrDenied
		}
		calls++
		return nil
	}

	srv := httptest.NewServer(server.New(rooms, d.web(http.NotFoundHandler()), nil, d))
	defer srv.Close()

	// Bootstrap must fail on POST and reject bad tokens; valid GET consumes it once.
	badPost, _ := http.NewRequest("POST", srv.URL+"/desktop/start/"+d.bootstrap, nil)
	res, err := srv.Client().Do(badPost)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 && res.StatusCode != 404 {
		t.Fatalf("POST bootstrap returned %d", res.StatusCode)
	}
	badGet, _ := http.NewRequest("GET", srv.URL+"/desktop/start/not-the-bootstrap", nil)
	res, err = srv.Client().Do(badGet)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatalf("bad bootstrap returned %d", res.StatusCode)
	}

	for _, route := range []string{"open", "open-logs", "open-cache"} {
		for _, tc := range []struct {
			name, desk, own, origin string
			want                    int
		}{
			{"no-cookies", "", "", srv.URL, 403},
			{"owner-only-no-desktop", "", owner, srv.URL, 403},
			{"desktop-only-no-owner", d.secret, "", srv.URL, 403},
			{"desktop-plus-guest-token", d.secret, guestTok, srv.URL, 403},
			{"desktop-plus-bad-owner", d.secret, "forged", srv.URL, 403},
			{"wrong-origin", d.secret, owner, "https://evil.example", 403},
			{"valid-host-desktop", d.secret, owner, srv.URL, 204},
		} {
			t.Run(route+"_"+tc.name, func(t *testing.T) {
				req, _ := http.NewRequest("POST", srv.URL+"/api/desktop/"+route, strings.NewReader(`{}`))
				req.Header.Set("Origin", tc.origin)
				req.Header.Set("X-Forwarded-For", "127.0.0.1")
				if tc.desk != "" {
					req.AddCookie(&http.Cookie{Name: "vs_desktop", Value: tc.desk})
				}
				if tc.own != "" {
					req.AddCookie(&http.Cookie{Name: "vs_owner", Value: tc.own})
				}
				r, err := srv.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				io.Copy(io.Discard, r.Body)
				r.Body.Close()
				// L-2 fixed: openMovie ErrDenied now returns 403 consistently with open-logs and open-cache.
				if r.StatusCode != tc.want {
					t.Fatalf("expected %d, got %d", tc.want, r.StatusCode)
				}
			})
		}
	}
	if calls != 3 {
		t.Fatalf("expected exactly 3 authorized desktop opener calls, got %d", calls)
	}
}

func TestDesktopProxyDropsAllAdminAndEscalationCommands(t *testing.T) {
	rooms := &room.Store{}
	owner, _ := rooms.Create("Owner", false)
	host, _ := rooms.Subscribe(owner, true)
	defer host.Close()
	defer rooms.Admin(owner, room.Command{Action: "end"})
	hv, _ := host.Snapshot()

	remote := httptest.NewServer(server.New(rooms, http.NotFoundHandler(), nil))
	defer remote.Close()
	target := strings.TrimPrefix(remote.URL, "http://")

	d := newDesktop()
	_, data, err := d.remote(context.Background(), target, "join", map[string]string{"name": "DesktopGuest", "code": hv.Code})
	if err != nil {
		t.Fatal(err)
	}
	var creds struct{ Token string }
	_ = json.Unmarshal(data, &creds)
	d.target, d.token = target, creds.Token

	local := httptest.NewServer(server.New(&room.Store{}, http.NotFoundHandler(), nil, d))
	defer local.Close()

	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(local.URL, "http")+"/api/desktop/live", http.Header{"Origin": {local.URL}, "Cookie": {"vs_desktop=" + d.secret}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if err := c.WriteJSON(map[string]any{"token": creds.Token, "host": false}); err != nil {
		t.Fatal(err)
	}
	for {
		var env struct {
			Status string `json:"status"`
		}
		if err := c.ReadJSON(&env); err != nil {
			t.Fatal(err)
		}
		if env.Status == "admitted" {
			break
		}
	}

	// Send every privileged / spoofed command; proxy MUST drop all of them silently.
	for _, msg := range []map[string]any{
		{"action": "control-all", "allowed": true},
		{"action": "control-member", "id": hv.Self, "allowed": false},
		{"action": "chat-all", "allowed": false},
		{"action": "chat-member", "id": hv.Self, "allowed": false},
		{"action": "chat-receive", "id": hv.Self, "allowed": false},
		{"action": "voice-all", "allowed": false},
		{"action": "voice-member", "id": hv.Self, "allowed": false},
		{"action": "voice-receive", "id": hv.Self, "allowed": false},
		{"action": "accept", "id": "any"},
		{"action": "reject", "id": "any"},
		{"action": "policy", "approval": true},
		{"action": "end"},
		{"action": "stop-movie", "movieId": "0123456789abcdef"},
		{"action": "media-mode", "mode": "disable-both"},
		{"action": "default-audio", "movieId": "movie", "id": "a1"},
		{"action": "chat-send", "text": "spoof", "isAdmin": true},
		{"action": "chat-send", "text": "spoof", "from": hv.Self},
	} {
		if err := c.WriteJSON(msg); err != nil {
			t.Fatal(err)
		}
	}
	// Confirm normal chat still works and nothing privileged changed.
	if err := c.WriteJSON(map[string]any{"action": "chat-send", "text": "normal", "requestId": "ok1"}); err != nil {
		t.Fatal(err)
	}
	for {
		var env struct {
			ChatAck *struct {
				ID       string `json:"id"`
				Accepted bool   `json:"accepted"`
			} `json:"chatAck"`
		}
		if err := c.ReadJSON(&env); err != nil {
			t.Fatal(err)
		}
		if env.ChatAck != nil && env.ChatAck.ID == "ok1" && env.ChatAck.Accepted {
			break
		}
	}
	after, _ := host.Snapshot()
	if !rooms.IsOwner(owner) || after.Approval || after.Control.Everyone || !after.Chat.Enabled || !after.Voice.Enabled {
		t.Fatalf("desktop proxy allowed state change: %+v", after)
	}
}

func TestDesktopMovieProxyCrossPortAndTraversal(t *testing.T) {
	d := newDesktop()
	d.target, d.token = "192.168.1.99:8787", "0123456789012345678901234567890123456789012"
	local := httptest.NewServer(server.New(&room.Store{}, http.NotFoundHandler(), nil, d))
	defer local.Close()

	for _, bad := range []string{
		"/api/desktop/movie/0123456789abcdef/../../api/admin",
		"/api/desktop/movie/0123456789abcdef/compat/g1/init.mp4.tmp",
		"/api/desktop/movie/0123456789abcdef/compat/g0/index.m3u8",
		"/api/desktop/movie/0123456789abcdef/subtitle/16.vtt",
		"/api/desktop/movie/0123456789abcdef/subtitle/../0.vtt",
	} {
		req, _ := http.NewRequest("GET", local.URL+bad, nil)
		req.AddCookie(&http.Cookie{Name: "vs_desktop", Value: d.secret})
		res, err := local.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 404 && res.StatusCode != 403 {
			t.Fatalf("%s returned %d", bad, res.StatusCode)
		}
	}

	// Missing vs_desktop cookie MUST be 403 even on loopback.
	req, _ := http.NewRequest("GET", local.URL+"/api/desktop/movie/0123456789abcdef", nil)
	res, err := local.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatalf("missing vs_desktop returned %d", res.StatusCode)
	}

	// L-1: Cross-origin / same-site Sec-Fetch-Site must be 403 even WITH valid vs_desktop cookie.
	for _, tc := range []struct{ origin, site string }{
		{"http://localhost:9999", ""},
		{"https://evil.example", ""},
		{"", "same-site"},
		{"", "cross-site"},
		{"", "none"},
	} {
		creq, _ := http.NewRequest("GET", local.URL+"/api/desktop/movie/0123456789abcdef", nil)
		if tc.origin != "" {
			creq.Header.Set("Origin", tc.origin)
		}
		if tc.site != "" {
			creq.Header.Set("Sec-Fetch-Site", tc.site)
		}
		creq.AddCookie(&http.Cookie{Name: "vs_desktop", Value: d.secret})
		cres, err := local.Client().Do(creq)
		if err != nil {
			t.Fatal(err)
		}
		cres.Body.Close()
		if cres.StatusCode != 403 {
			t.Fatalf("desktop movie accepted origin=%q site=%q: %d", tc.origin, tc.site, cres.StatusCode)
		}
	}

	// L-7: IPv4-mapped loopback matches when port matches and fails on mismatched port.
	mappedOK := httptest.NewRequest("GET", "http://127.0.0.1:8787/api/desktop/movie/0123456789abcdef", nil)
	mappedOK.RemoteAddr = "[::ffff:127.0.0.1]:54321"
	mappedOK = mappedOK.WithContext(context.WithValue(mappedOK.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 8787}))
	if !loopback(mappedOK) {
		t.Fatal("IPv4-mapped loopback with matching port rejected")
	}
	mappedBadPort := httptest.NewRequest("GET", "http://127.0.0.1:9999/api/desktop/movie/0123456789abcdef", nil)
	mappedBadPort.RemoteAddr = "[::ffff:127.0.0.1]:54321"
	mappedBadPort = mappedBadPort.WithContext(context.WithValue(mappedBadPort.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 8787}))
	if loopback(mappedBadPort) {
		t.Fatal("loopback accepted mismatched port")
	}
}
