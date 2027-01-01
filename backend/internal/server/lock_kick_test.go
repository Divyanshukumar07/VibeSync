package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"vibesync/internal/room"
)

func TestRoomLockAndKickHTTPAndWebSocket(t *testing.T) {
	rooms := &room.Store{}
	owner, err := rooms.Create("Host", false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rooms.Admin(owner, room.Command{Action: "end"}) })
	srv := httptest.NewServer(New(rooms, http.NotFoundHandler(), nil))
	defer srv.Close()

	postJSON := func(path, cookieVal string, payload any) *http.Response {
		t.Helper()
		b, _ := json.Marshal(payload)
		req, _ := http.NewRequest("POST", srv.URL+path, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", srv.URL)
		if cookieVal != "" {
			req.AddCookie(&http.Cookie{Name: cookieName, Value: cookieVal})
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	dial := func(tok string, host bool) *websocket.Conn {
		t.Helper()
		hdr := http.Header{"Origin": {srv.URL}}
		if host {
			hdr.Add("Cookie", cookieName+"="+tok)
		}
		c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/api/live", hdr)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		hello := map[string]any{"host": host}
		if !host {
			hello["token"] = tok
		}
		if err := c.WriteJSON(hello); err != nil {
			t.Fatal(err)
		}
		return c
	}

	hc := dial(owner, true)
	var hv room.View
	if err := hc.ReadJSON(&hv); err != nil {
		t.Fatal(err)
	}
	code := hv.Code

	// Join guest A.
	jr := postJSON("/api/join", "", map[string]string{"code": code, "name": "GuestA"})
	var jBody struct{ Token string }
	_ = json.NewDecoder(jr.Body).Decode(&jBody)
	jr.Body.Close()
	if jr.StatusCode != 201 || jBody.Token == "" {
		t.Fatalf("guest join failed: %d", jr.StatusCode)
	}
	gc := dial(jBody.Token, false)
	var gv room.View
	if err := gc.ReadJSON(&gv); err != nil || gv.Status != "admitted" {
		t.Fatalf("guest view unexpected: err=%v view=%+v", err, gv)
	}
	guestID := gv.Self

	// Guest cannot lock or kick via /api/admin (403).
	for _, cmd := range []map[string]any{
		{"action": "lock", "locked": true},
		{"action": "kick", "id": guestID},
	} {
		res := postJSON("/api/admin", jBody.Token, cmd)
		res.Body.Close()
		if res.StatusCode != 403 {
			t.Fatalf("guest admin %v expected 403, got %d", cmd["action"], res.StatusCode)
		}
	}

	// Host locks room; new join fails with ErrLocked; GuestA remains admitted.
	lockRes := postJSON("/api/admin", owner, map[string]any{"action": "lock", "locked": true})
	lockRes.Body.Close()
	if lockRes.StatusCode != 204 {
		t.Fatalf("host lock expected 204, got %d", lockRes.StatusCode)
	}
	blocked := postJSON("/api/join", "", map[string]string{"code": code, "name": "GuestB"})
	var errBody struct{ Error string }
	_ = json.NewDecoder(blocked.Body).Decode(&errBody)
	blocked.Body.Close()
	if blocked.StatusCode != 400 || !strings.Contains(strings.ToLower(errBody.Error), "locked") {
		t.Fatalf("locked join unexpected: status=%d err=%q", blocked.StatusCode, errBody.Error)
	}

	// Host kicks GuestA; GuestA receives status="kicked" on WS and loses media-session + movie access.
	kickRes := postJSON("/api/admin", owner, map[string]any{"action": "kick", "id": guestID})
	kickRes.Body.Close()
	if kickRes.StatusCode != 204 {
		t.Fatalf("host kick expected 204, got %d", kickRes.StatusCode)
	}
	gotKicked := false
	for i := 0; i < 6; i++ {
		var env room.View
		if err := gc.ReadJSON(&env); err != nil {
			break
		}
		if env.Status == "kicked" {
			gotKicked = true
			break
		}
	}
	if !gotKicked {
		t.Fatal("kicked guest socket did not receive status=kicked")
	}

	// Stale kicked token fails /api/media-session and /api/movie/* with 403.
	ms := postJSON("/api/media-session", "", map[string]string{"token": jBody.Token})
	ms.Body.Close()
	if ms.StatusCode != 403 {
		t.Fatalf("kicked /api/media-session expected 403, got %d", ms.StatusCode)
	}
	req, _ := http.NewRequest("GET", srv.URL+"/api/movie/0123456789abcdef", nil)
	req.Header.Set("Authorization", "Bearer "+jBody.Token)
	req.Header.Set("Origin", srv.URL)
	mr, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	mr.Body.Close()
	if mr.StatusCode != 403 {
		t.Fatalf("kicked /api/movie expected 403, got %d", mr.StatusCode)
	}

	// Reconnect with kicked token receives terminal status="expired".
	gc2 := dial(jBody.Token, false)
	var exp room.View
	if err := gc2.ReadJSON(&exp); err != nil || exp.Status != "expired" {
		t.Fatalf("kicked reconnect unexpected: err=%v view=%+v", err, exp)
	}
}
