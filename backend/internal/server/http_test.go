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

func TestLANBoundary(t *testing.T) {
	h := New(&room.Store{}, http.NotFoundHandler(), nil)
	for _, tc := range []struct {
		host, remote, local string
		want                int
	}{
		{"192.168.1.2", "192.168.1.5", "192.168.1.2", 403},
		{"localhost", "192.168.1.5", "192.168.1.2", 403},
		{"localhost", "192.168.1.5", "127.0.0.1", 403},
		{"evil.invalid", "127.0.0.1", "127.0.0.1", 403},
		{"localhost", "127.0.0.1", "127.0.0.1", 201},
	} {
		base := "http://" + tc.host + ":8787"
		r := httptest.NewRequest("POST", base+"/api/create", strings.NewReader(`{"name":"host","approval":true}`))
		r.RemoteAddr = tc.remote + ":9876"
		r.Header.Set("X-Forwarded-For", "127.0.0.1")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", base)
		local := &net.TCPAddr{IP: net.ParseIP(tc.local), Port: 8787}
		r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, local))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%+v got %d", tc, w.Code)
		}
	}
}

func TestBrowserProtocol(t *testing.T) {
	srv := httptest.NewServer(New(&room.Store{}, http.NotFoundHandler(), nil))
	defer srv.Close()
	post := func(route, body, origin string, cookie *http.Cookie, want int) (string, []*http.Cookie) {
		t.Helper()
		req, err := http.NewRequest("POST", srv.URL+"/api/"+route, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s got %d %s", route, res.StatusCode, data)
		}
		return string(data), res.Cookies()
	}
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/live"
	socket := func(hello string, cookie *http.Cookie) *websocket.Conn {
		t.Helper()
		header := http.Header{"Origin": {srv.URL}}
		if cookie != nil {
			header.Set("Cookie", cookie.Name+"="+cookie.Value)
		}
		c, _, err := websocket.DefaultDialer.Dial(url, header)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		if err := c.WriteMessage(websocket.TextMessage, []byte(hello)); err != nil {
			t.Fatal(err)
		}
		return c
	}
	read := func(c *websocket.Conn) room.View {
		t.Helper()
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		var v room.View
		if err := c.ReadJSON(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	_, cookies := post("create", `{"name":"Sky","approval":true}`, srv.URL, nil, 201)
	if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatal("bad cookie")
	}
	owner := cookies[0]
	host := socket(`{"host":true}`, owner)
	code := read(host).Code
	if code == "" {
		t.Fatal("no code")
	}
	if v := read(socket(`{"host":true}`, nil)); v.Status != "expired" {
		t.Fatal(v)
	}
	_, res, err := websocket.DefaultDialer.Dial(url, http.Header{"Origin": {"http://example.invalid"}})
	if err == nil || res == nil || res.StatusCode != 403 {
		t.Fatal("unexpected origin accepted")
	}
	res.Body.Close()
	post("admin", `{"action":"end"}`, "http://example.invalid", owner, 403)
	post("admin", `{"action":"end"}`, srv.URL, nil, 403)
	post("logs", `{}`, srv.URL, nil, 403)
	post("logs", `{}`, srv.URL, owner, 200)
	for _, decision := range []string{"accept", "reject"} {
		data, _ := post("join", `{"code":"`+code+`","name":"Sky"}`, srv.URL, nil, 201)
		var key struct{ Token string }
		if json.Unmarshal([]byte(data), &key) != nil || key.Token == "" || strings.Contains(data, owner.Value) {
			t.Fatal("join response")
		}
		viewer := socket(data, nil)
		if v := read(viewer); v.Status != "pending" || v.Members != nil || v.Waiting != nil || v.Code != "" || len(v.Notifications) != 0 {
			t.Fatal(v)
		}
		var id string
		for id == "" {
			v := read(host)
			if len(v.Waiting) == 1 && v.Waiting[0].Online {
				if len(v.Notifications) == 0 || v.Notifications[len(v.Notifications)-1].Kind != "join-requested" || v.Waiting[0].Device == nil {
					t.Fatal("missing request notification or device")
				}
				id = v.Waiting[0].ID
			}
		}
		cmd := `{"action":"` + decision + `","id":"` + id + `"}`
		for _, fake := range []string{code, key.Token, id} {
			post("admin", cmd, srv.URL, &http.Cookie{Name: cookieName, Value: fake}, 403)
		}
		post("admin", cmd, srv.URL, owner, 204)
		if v := read(host); len(v.Waiting) != 0 || len(v.Members) != 2 {
			t.Fatal(v)
		}
		v := read(viewer)
		if decision == "accept" {
			if v.Self != id || v.Status != "admitted" || len(v.Members) != 2 {
				t.Fatal(v)
			}
			if len(v.Notifications) != 1 || v.Notifications[0].Kind != "join-accepted" {
				t.Fatal("private request history leaked or acceptance missing", v.Notifications)
			}
		} else {
			if v.Status != "rejected" || v.Members != nil || v.Code != "" {
				t.Fatal(v)
			}
			if read(socket(data, nil)).Status != "expired" {
				t.Fatal("rejected session restored")
			}
		}
	}
	post("admin", `{"action":"end"}`, srv.URL, owner, 204)
	if read(host).Status != "ended" {
		t.Fatal("no end notification")
	}
	post("admin", `{"action":"end"}`, srv.URL, owner, 403)
}
