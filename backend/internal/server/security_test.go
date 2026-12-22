package server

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
)

func TestGuestCannotUseOwnerCookieFromLAN(t *testing.T) {
	s := &room.Store{}
	token, _ := s.Create("Owner", true)
	handler := New(s, http.NotFoundHandler(), nil)
	for _, route := range []string{"admin", "host", "create"} {
		req := httptest.NewRequest("POST", "http://192.168.1.2:8787/api/"+route, strings.NewReader(`{"action":"end"}`))
		req.RemoteAddr = "192.168.1.3:5678"
		req.Header.Set("Origin", "http://192.168.1.2:8787")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", "127.0.0.1")
		req.AddCookie(&http.Cookie{Name: cookieName, Value: token})
		req = req.WithContext(context.WithValue(req.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.ParseIP("192.168.1.2"), Port: 8787}))
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != 403 {
			t.Fatal(route, res.Code)
		}
	}
	if !s.IsOwner(token) {
		t.Fatal("LAN request ended room")
	}
}

func TestOriginAndDiagnosticBoundaries(t *testing.T) {
	srv := httptest.NewServer(New(&room.Store{}, http.NotFoundHandler(), nil))
	defer srv.Close()
	for _, path := range []string{"live", "probe"} {
		for _, origin := range []string{"", "null", "https://example.invalid", srv.URL + ".invalid"} {
			c, res, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/api/"+path, http.Header{"Origin": {origin}})
			if c != nil {
				c.Close()
			}
			if err == nil || res == nil || res.StatusCode != 403 {
				t.Fatalf("%s accepted origin %q", path, origin)
			}
			res.Body.Close()
		}
	}
	res, err := srv.Client().Get(srv.URL + "/api/health")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	if strings.TrimSpace(string(data)) != `{"service":"VibeSync","status":"ok"}` {
		t.Fatal("health leaked state")
	}
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/api/probe", http.Header{"Origin": {srv.URL}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(time.Second))
	var message map[string]string
	if err = c.ReadJSON(&message); err != nil {
		t.Fatal(err)
	}
	if len(message) != 2 || message["status"] != "ok" || message["transport"] != "websocket" {
		t.Fatal("probe leaked data")
	}
}

func TestEntryThrottleReturnsRetryAfter(t *testing.T) {
	srv := httptest.NewServer(New(&room.Store{}, http.NotFoundHandler(), nil))
	defer srv.Close()
	for i := 0; i < 21; i++ {
		req, _ := http.NewRequest("POST", srv.URL+"/api/join", strings.NewReader(`{"name":"Guest","code":"UNKNOWN"}`))
		req.Header.Set("Origin", srv.URL)
		req.Header.Set("Content-Type", "application/json")
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		want := 400
		if i == 20 {
			want = 429
		}
		if res.StatusCode != want {
			t.Fatal(i, res.StatusCode)
		}
		if i == 20 && res.Header.Get("Retry-After") != "60" {
			t.Fatal("missing retry guidance")
		}
	}
}

func TestWebSocketReauthenticationAndInvalidation(t *testing.T) {
	s := &room.Store{}
	owner, _ := s.Create("Owner", false)
	host, _ := s.Subscribe(owner, true)
	defer host.Close()
	view, _ := host.Snapshot()
	token, _ := s.Join(view.Code, "Guest")
	srv := httptest.NewServer(New(s, http.NotFoundHandler(), nil))
	defer srv.Close()
	connect := func(hello map[string]any) (*websocket.Conn, room.View) {
		t.Helper()
		c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/api/live", http.Header{"Origin": {srv.URL}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetReadDeadline(time.Now().Add(time.Second))
		if err = c.WriteJSON(hello); err != nil {
			t.Fatal(err)
		}
		var v room.View
		if err = c.ReadJSON(&v); err != nil {
			t.Fatal(err)
		}
		return c, v
	}
	first, a := connect(map[string]any{"token": token})
	first.Close()
	second, b := connect(map[string]any{"token": token})
	if a.Self == "" || a.Self != b.Self || b.Status != "admitted" {
		t.Fatal("reconnect identity changed")
	}
	for _, fake := range []string{view.Code, a.Self, "invalid", owner} {
		_, v := connect(map[string]any{"token": fake})
		data, _ := json.Marshal(v)
		if string(data) != `{"status":"expired"}` {
			t.Fatal("unauthorized snapshot")
		}
	}
	if err := s.Admin(owner, room.Command{Action: "end"}); err != nil {
		t.Fatal(err)
	}
	var ended room.View
	if err := second.ReadJSON(&ended); err != nil || ended.Status != "ended" {
		t.Fatal("no termination notification", err)
	}
	_, v := connect(map[string]any{"token": token})
	if v.Status != "expired" {
		t.Fatal("old credential restored")
	}
}
