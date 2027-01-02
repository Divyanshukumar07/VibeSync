package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"vibesync/internal/room"
)

func TestHelperPolicyAndCatalogAuthorization(t *testing.T) {
	store := &room.Store{}
	srv := httptest.NewServer(New(store, http.NotFoundHandler(), nil))
	defer srv.Close()

	doReq := func(method, path, body string, cookie *http.Cookie, headers map[string]string) (int, string, []*http.Cookie) {
		t.Helper()
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req, err := http.NewRequest(method, srv.URL+path, rdr)
		if err != nil {
			t.Fatal(err)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", srv.URL)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(data), res.Cookies()
	}

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/live"
	dial := func(hello string, cookie *http.Cookie) *websocket.Conn {
		t.Helper()
		h := http.Header{"Origin": {srv.URL}}
		if cookie != nil {
			h.Set("Cookie", cookie.Name+"="+cookie.Value)
		}
		c, _, err := websocket.DefaultDialer.Dial(wsURL, h)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		if err := c.WriteMessage(websocket.TextMessage, []byte(hello)); err != nil {
			t.Fatal(err)
		}
		return c
	}

	readAdmitted := func(c *websocket.Conn) room.View {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			_ = c.SetReadDeadline(deadline)
			var v room.View
			if err := c.ReadJSON(&v); err != nil {
				t.Fatalf("read view failed: %v", err)
			}
			if v.Status == "admitted" {
				return v
			}
		}
		t.Fatal("timed out waiting for admitted view")
		return room.View{}
	}

	status, _, cookies := doReq("POST", "/api/create", `{"name":"Host","approval":false}`, nil, nil)
	if status != 201 || len(cookies) == 0 {
		t.Fatalf("create failed: %d", status)
	}
	hostCookie := cookies[0]
	hostConn := dial(`{"host":true}`, hostCookie)
	v0 := readAdmitted(hostConn)

	jStatus, jBody, _ := doReq("POST", "/api/join", `{"code":"`+v0.Code+`","name":"Guest"}`, nil, nil)
	if jStatus != 201 {
		t.Fatalf("join failed: %d %s", jStatus, jBody)
	}
	var joined struct{ Token string }
	if err := json.Unmarshal([]byte(jBody), &joined); err != nil || joined.Token == "" {
		t.Fatalf("bad join body: %s", jBody)
	}
	guestConn := dial(`{"token":"`+joined.Token+`"}`, nil)
	g0 := readAdmitted(guestConn)

	if v0.SystemAEnabled || g0.SystemAEnabled {
		t.Fatalf("System A must default OFF: host=%v guest=%v", v0.SystemAEnabled, g0.SystemAEnabled)
	}

	// Guest HTTP admin attempt -> 403.
	if code, _, _ := doReq("POST", "/api/admin", `{"action":"system-a","enabled":true}`, nil, nil); code != 403 {
		t.Fatalf("guest HTTP system-a expected 403, got %d", code)
	}
	// Guest WS attempt -> ignored.
	_ = guestConn.WriteJSON(map[string]any{"action": "system-a", "enabled": true})

	// Unauthenticated and cross-site GET /api/helper/catalog -> 403.
	if code, _, _ := doReq("GET", "/api/helper/catalog", "", nil, nil); code != 403 {
		t.Fatalf("unauth GET /api/helper/catalog expected 403, got %d", code)
	}
	if code, _, _ := doReq("GET", "/api/helper/catalog", "", nil, map[string]string{"Authorization": "Bearer " + joined.Token}); code != 403 {
		t.Fatalf("guest bearer GET /api/helper/catalog expected 403, got %d", code)
	}
	if code, _, _ := doReq("GET", "/api/helper/catalog", "", hostCookie, map[string]string{"Sec-Fetch-Site": "cross-site"}); code != 403 {
		t.Fatalf("cross-site GET /api/helper/catalog expected 403, got %d", code)
	}
	// Missing enabled -> 400.
	if code, _, _ := doReq("POST", "/api/admin", `{"action":"system-a"}`, hostCookie, nil); code != 400 {
		t.Fatalf("missing enabled expected 400, got %d", code)
	}
	// Ensure guest WS spoof didn't flip System A.
	if store.SystemAEnabled() {
		t.Fatal("guest WS spoof enabled System A")
	}

	// Host WS toggle ON propagates to guest snapshot.
	if err := hostConn.WriteJSON(map[string]any{"action": "system-a", "enabled": true}); err != nil {
		t.Fatalf("host WS write failed: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	seenOn := false
	for time.Now().Before(deadline) {
		_ = guestConn.SetReadDeadline(deadline)
		var v room.View
		if err := guestConn.ReadJSON(&v); err != nil {
			break
		}
		if v.SystemAEnabled {
			seenOn = true
			break
		}
	}
	if !seenOn {
		t.Fatal("host WS system-a=true did not reach guest snapshot")
	}

	// Host GET /api/helper/catalog -> 200 path-free JSON.
	code, body, _ := doReq("GET", "/api/helper/catalog", "", hostCookie, map[string]string{"Sec-Fetch-Site": "same-origin"})
	if code != 200 || !strings.Contains(body, `"systemAEnabled":true`) || !strings.Contains(body, `"activeMovie":false`) {
		t.Fatalf("unexpected host catalog response: %d %s", code, body)
	}

	// FR-180 / FR-178 / BR-031: /api/helper/status & /api/helper/capacity-check authorization and no-auto-enable.
	if stCode, _, _ := doReq("GET", "/api/helper/status", "", nil, nil); stCode != 403 {
		t.Fatalf("unauth GET /api/helper/status expected 403, got %d", stCode)
	}
	if stCode, _, _ := doReq("POST", "/api/helper/capacity-check", `{"demandMbps":60,"systemBAcceptedMbps":20,"systemARemainingMbps":50}`, nil, nil); stCode != 403 {
		t.Fatalf("guest POST /api/helper/capacity-check expected 403, got %d", stCode)
	}
	stCode, stBody, _ := doReq("GET", "/api/helper/status", "", hostCookie, map[string]string{"Sec-Fetch-Site": "same-origin"})
	if stCode != 200 || !strings.Contains(stBody, `"ownerAuthority":"go-room-owner"`) || !strings.Contains(stBody, `"workersActive":false`) {
		t.Fatalf("unexpected host helper status: %d %s", stCode, stBody)
	}

	// Turn System A OFF, submit shortfall capacity check -> suggests System A, NEVER auto-enables it.
	if code, _, _ := doReq("POST", "/api/admin", `{"action":"system-a","enabled":false}`, hostCookie, nil); code != 204 {
		t.Fatalf("disable system-a expected 204, got %d", code)
	}
	capCode, capBody, _ := doReq("POST", "/api/helper/capacity-check", `{"demandMbps":60,"systemBAcceptedMbps":20,"systemARemainingMbps":50}`, hostCookie, map[string]string{"Sec-Fetch-Site": "same-origin"})
	if capCode != 200 || !strings.Contains(capBody, `"suggestSystemA":true`) || !strings.Contains(capBody, `"systemAAutoEnabled":false`) {
		t.Fatalf("unexpected capacity-check response: %d %s", capCode, capBody)
	}
	if store.SystemAEnabled() {
		t.Fatal("capacity shortfall must NEVER auto-enable System A (BR-031)")
	}

	// Ending room resets System A to false.
	if code, _, _ := doReq("POST", "/api/admin", `{"action":"end","id":""}`, hostCookie, nil); code != 204 {
		t.Fatalf("end room expected 204, got %d", code)
	}
	if store.SystemAEnabled() {
		t.Fatal("room end must reset System A policy to false")
	}
}
