package server

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"vibesync/internal/helper"
	"vibesync/internal/room"
)

func TestSystemBWebSocketSecurityAndLifecycle(t *testing.T) {
	store := &room.Store{}
	srv := httptest.NewServer(New(store, http.NotFoundHandler(), nil))
	defer srv.Close()

	doReq := func(method, path, body string, cookie *http.Cookie, headers map[string]string) (int, string, []*http.Cookie) {
		t.Helper()
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req, _ := http.NewRequest(method, srv.URL+path, rdr)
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
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b), res.Cookies()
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
		_ = c.WriteMessage(websocket.TextMessage, []byte(hello))
		return c
	}

	type frame struct {
		room.View
		SystemBAck *struct {
			ID       string `json:"id"`
			Accepted bool   `json:"accepted"`
			Error    string `json:"error"`
		} `json:"systemBAck"`
	}

	waitAck := func(c *websocket.Conn, wantID string) (bool, string) {
		t.Helper()
		dl := time.Now().Add(3 * time.Second)
		for time.Now().Before(dl) {
			_ = c.SetReadDeadline(dl)
			var f frame
			if err := c.ReadJSON(&f); err != nil {
				t.Fatalf("read ack %s failed: %v", wantID, err)
			}
			if f.SystemBAck != nil && f.SystemBAck.ID == wantID {
				return f.SystemBAck.Accepted, f.SystemBAck.Error
			}
		}
		t.Fatalf("timed out waiting for systemBAck %s", wantID)
		return false, ""
	}

	waitAdmitted := func(c *websocket.Conn) room.View {
		t.Helper()
		dl := time.Now().Add(3 * time.Second)
		for time.Now().Before(dl) {
			_ = c.SetReadDeadline(dl)
			var v room.View
			if err := c.ReadJSON(&v); err != nil {
				t.Fatalf("read admitted failed: %v", err)
			}
			if v.Status == "admitted" {
				return v
			}
		}
		t.Fatal("timed out waiting for admitted view")
		return room.View{}
	}

	st, _, cookies := doReq("POST", "/api/create", `{"name":"Host","approval":false}`, nil, nil)
	if st != 201 {
		t.Fatalf("create failed: %d", st)
	}
	hostCookie := cookies[0]
	hc := dial(`{"host":true}`, hostCookie)
	hv := waitAdmitted(hc)

	join := func(name string) (*websocket.Conn, string) {
		code, body, _ := doReq("POST", "/api/join", `{"code":"`+hv.Code+`","name":"`+name+`"}`, nil, nil)
		if code != 201 {
			t.Fatalf("join %s failed: %d %s", name, code, body)
		}
		var out struct{ Token string }
		_ = json.Unmarshal([]byte(body), &out)
		c := dial(`{"token":"`+out.Token+`"}`, nil)
		v := waitAdmitted(c)
		return c, v.Self
	}
	g1c, g1ID := join("GuestOne")
	g2c, g2ID := join("GuestTwo")
	g3c, g3ID := join("GuestThree")

	// Unauthorized GET /api/helper/systemb -> 403.
	if code, _, _ := doReq("GET", "/api/helper/systemb", "", nil, nil); code != 403 {
		t.Fatalf("unauth GET /api/helper/systemb expected 403, got %d", code)
	}

	// Host proposes task for GuestOne with commitment exceeding System A caps (FR-174).
	commit := helper.SystemBCommitment{MaxCPUPercent: 45, MaxRAMBytes: 2 * 1024 * 1024 * 1024, MaxUploadMbps: 80}
	propose := func(reqID, id string, scopes []string) {
		_ = hc.WriteJSON(map[string]any{
			"action": "systemb-propose", "requestId": reqID, "id": id, "scopes": scopes, "commitment": commit,
		})
		if ok, emsg := waitAck(hc, reqID); !ok {
			t.Fatalf("propose %s failed: %s", reqID, emsg)
		}
	}
	propose("p1", g1ID, []string{"movie-relay", "camera-forward"})
	propose("p2", g2ID, []string{"camera-forward"})
	propose("p3", g3ID, []string{"camera-forward"})

	sb, err := store.SystemBStatus(hostCookie.Value)
	if err != nil || len(sb.SystemBTasks) != 3 {
		t.Fatalf("expected 3 proposed tasks, got %+v err=%v", sb, err)
	}
	var t1, t2, t3 string
	for _, tk := range sb.SystemBTasks {
		switch tk.HelperID {
		case g1ID:
			t1 = tk.ID
		case g2ID:
			t2 = tk.ID
		case g3ID:
			t3 = tk.ID
		}
		if tk.Status != helper.StatusProposed || tk.NormalizedSharePct != 0 || tk.WorkerRunning {
			t.Fatalf("proposed task must stay unallocated & honest: %+v", tk)
		}
	}

	// Adversarial: Guest2 cannot accept Guest1's task; Host cannot forge Guest1's acceptance.
	_ = g2c.WriteJSON(map[string]any{"action": "systemb-respond", "requestId": "forge-g2", "taskId": t1, "accept": true})
	if ok, _ := waitAck(g2c, "forge-g2"); ok {
		t.Fatal("Guest2 must not accept Guest1's task")
	}
	_ = hc.WriteJSON(map[string]any{"action": "systemb-respond", "requestId": "forge-host", "taskId": t1, "accept": true})
	if ok, _ := waitAck(hc, "forge-host"); ok {
		t.Fatal("Host must not forge participant acceptance")
	}

	// All 3 guests accept explicitly -> AC-081 custom weights 40/50/45 normalize to 100%.
	for _, pair := range []struct {
		c *websocket.Conn
		r string
		t string
	}{{g1c, "a1", t1}, {g2c, "a2", t2}, {g3c, "a3", t3}} {
		_ = pair.c.WriteJSON(map[string]any{"action": "systemb-respond", "requestId": pair.r, "taskId": pair.t, "accept": true})
		if ok, emsg := waitAck(pair.c, pair.r); !ok {
			t.Fatalf("accept %s failed: %s", pair.r, emsg)
		}
	}
	_ = hc.WriteJSON(map[string]any{
		"action": "systemb-distribute", "requestId": "d-custom", "scope": "camera-forward", "mode": "custom",
		"weights": map[string]float64{t1: 40, t2: 50, t3: 45},
	})
	if ok, emsg := waitAck(hc, "d-custom"); !ok {
		t.Fatalf("custom distribution failed: %s", emsg)
	}
	// Reject negative weight and oversized weights map (> MaxSystemBTasks).
	_ = hc.WriteJSON(map[string]any{
		"action": "systemb-distribute", "requestId": "d-bad", "scope": "camera-forward", "mode": "custom",
		"weights": map[string]float64{t1: -5, t2: 50, t3: 45},
	})
	if ok, _ := waitAck(hc, "d-bad"); ok {
		t.Fatal("negative weight must be rejected")
	}
	huge := make(map[string]float64, helper.MaxSystemBTasks+2)
	for i := 0; i < helper.MaxSystemBTasks+2; i++ {
		huge["sb-"+string(rune('a'+(i%26)))+string(rune('0'+(i%10)))] = 1
	}
	_ = hc.WriteJSON(map[string]any{
		"action": "systemb-distribute", "requestId": "d-huge", "scope": "camera-forward", "mode": "custom",
		"weights": huge,
	})
	if ok, _ := waitAck(hc, "d-huge"); ok {
		t.Fatal("oversized weights map must be rejected")
	}

	// FR-179: Host disables System A -> accepted System B tasks stay intact!
	_ = hc.WriteJSON(map[string]any{"action": "system-a", "enabled": false})
	sb2, _ := store.SystemBStatus(hostCookie.Value)
	dist := sb2.Distributions["camera-forward"]
	if math.Abs(dist.TotalPct-100.0) > 0.01 || len(dist.SharesPct) != 3 {
		t.Fatalf("expected 100%% normalized distribution across 3 accepted helpers, got %+v", dist)
	}

	// Guest1 withdraws -> cannot re-enable silently; Guest2 & Guest3 remain accepted.
	_ = g1c.WriteJSON(map[string]any{"action": "systemb-withdraw", "requestId": "w1", "taskId": t1})
	if ok, emsg := waitAck(g1c, "w1"); !ok {
		t.Fatalf("withdraw failed: %s", emsg)
	}
	_ = g1c.WriteJSON(map[string]any{"action": "systemb-respond", "requestId": "reenable", "taskId": t1, "accept": true})
	if ok, _ := waitAck(g1c, "reenable"); ok {
		t.Fatal("withdrawn task must not re-enable")
	}

	// Host GET /api/helper/systemb -> 200 with truthful workersRunning=false.
	code, body, _ := doReq("GET", "/api/helper/systemb", "", hostCookie, map[string]string{"Sec-Fetch-Site": "same-origin"})
	if code != 200 || !strings.Contains(body, `"independentControl":true`) || !strings.Contains(body, `"systemBWorkersRunning":false`) {
		t.Fatalf("unexpected /api/helper/systemb response: %d %s", code, body)
	}

	// Ending room wipes all System B tasks.
	if code, _, _ := doReq("POST", "/api/admin", `{"action":"end","id":""}`, hostCookie, nil); code != 204 {
		t.Fatalf("end room failed: %d", code)
	}
	if store.SystemAEnabled() {
		t.Fatal("room end must reset System A")
	}
}
