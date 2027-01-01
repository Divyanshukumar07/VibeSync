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

func TestManualAddressBoundary(t *testing.T) {
	for _, input := range []string{"https://192.168.1.2:8787", "http://127.0.0.1:80", "localhost:8787", "8.8.8.8:8787", "http://user@192.168.1.2", "http://192.168.1.2/api/admin", "http://192.168.1.2:99999", "http://192.168.1.2?token=secret"} {
		if _, err := address(input); err == nil {
			t.Fatal("accepted", input)
		}
	}
	for _, input := range []string{"192.168.1.2:8787", "http://192.168.1.2:8787/", "http://192.168.1.2:8787/#join=ABCD2345"} {
		got, err := address(input)
		if err != nil || got != "192.168.1.2:8787" {
			t.Fatal(input, got, err)
		}
	}
}

func TestOpenLogsRequiresBothHostAndDesktop(t *testing.T) {
	d := newDesktop()
	rooms := &room.Store{}
	owner, _ := rooms.Create("host", false)
	opened := 0
	d.openLogs = func(token string) error {
		if !rooms.IsOwner(token) {
			return room.ErrDenied
		}
		opened++
		return nil
	}
	srv := httptest.NewServer(d)
	defer srv.Close()
	for _, tc := range []struct {
		desktop, owner string
		want           int
	}{{"", owner, 403}, {d.secret, "", 403}, {d.secret, "forged", 403}, {d.secret, owner, 204}} {
		req, _ := http.NewRequest("POST", srv.URL+"/api/desktop/open-logs", nil)
		req.Header.Set("Origin", srv.URL)
		if tc.desktop != "" {
			req.AddCookie(&http.Cookie{Name: "vs_desktop", Value: tc.desktop})
		}
		if tc.owner != "" {
			req.AddCookie(&http.Cookie{Name: "vs_owner", Value: tc.owner})
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != tc.want {
			t.Fatal(res.StatusCode, tc.want)
		}
	}
	if opened != 1 {
		t.Fatal("unexpected log opener calls", opened)
	}
}

func TestDesktopBootstrapAndAuthorization(t *testing.T) {
	d := newDesktop()
	srv := httptest.NewServer(server.New(&room.Store{}, d.web(http.NotFoundHandler()), nil, d))
	defer srv.Close()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Get(srv.URL + "/desktop/start/" + d.bootstrap)
	if err != nil {
		t.Fatal(err)
	}
	cookies := res.Cookies()
	res.Body.Close()
	if res.StatusCode != 303 || len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatal("bootstrap cookie")
	}
	for _, tc := range []struct {
		cookie, origin string
		want           int
	}{
		{"", srv.URL, 403}, {"forged", srv.URL, 403}, {d.secret, "http://elsewhere.invalid", 403}, {d.secret, srv.URL, 204},
	} {
		req, _ := http.NewRequest("POST", srv.URL+"/api/desktop/fullscreen", strings.NewReader("{}"))
		req.Header.Set("Origin", tc.origin)
		req.AddCookie(&http.Cookie{Name: "vs_desktop", Value: tc.cookie})
		res, err = client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != tc.want {
			t.Fatal(res.StatusCode)
		}
	}
	if d.bootstrap != "" {
		t.Fatal("bootstrap reusable")
	}
}

func TestGuestAdapterPreservesRoomAuthority(t *testing.T) {
	rooms := &room.Store{}
	owner, _ := rooms.Create("Owner", true)
	host, _ := rooms.Subscribe(owner, true)
	defer host.Close()
	state, _ := host.Snapshot()
	remote := httptest.NewServer(server.New(rooms, http.NotFoundHandler(), nil))
	defer remote.Close()
	// Loopback is injected only by this test. User-provided targets reject it.
	target := strings.TrimPrefix(remote.URL, "http://")
	d := newDesktop()
	status, data, err := d.remote(context.Background(), target, "join", map[string]string{"name": "Owner", "code": state.Code})
	if err != nil || status != 201 {
		t.Fatal(status, err)
	}
	var credentials struct{ Token string }
	json.Unmarshal(data, &credentials)
	d.target, d.token = target, credentials.Token
	local := httptest.NewServer(server.New(&room.Store{}, http.NotFoundHandler(), nil, d))
	defer local.Close()
	dial := func(token string, host bool) *websocket.Conn {
		t.Helper()
		c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(local.URL, "http")+"/api/desktop/live", http.Header{"Origin": {local.URL}, "Cookie": {"vs_desktop=" + d.secret}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetReadDeadline(time.Now().Add(2 * time.Second))
		if c.WriteJSON(map[string]any{"token": token, "host": host}) != nil {
			t.Fatal("hello failed")
		}
		return c
	}
	c := dial(credentials.Token, false)
	var view room.View
	if c.ReadJSON(&view) != nil || view.Status != "pending" || view.Members != nil {
		t.Fatal(view)
	}
	pending, _ := host.Snapshot()
	if rooms.Admin(owner, room.Command{Action: "accept", ID: pending.Waiting[0].ID}) != nil {
		t.Fatal("accept")
	}
	if c.ReadJSON(&view) != nil || view.Status != "admitted" || view.Code != "" {
		t.Fatal(view)
	}
	id := view.Self
	c.Close()
	refreshed := dial(credentials.Token, false)
	if refreshed.ReadJSON(&view) != nil || view.Self != id {
		t.Fatal("refresh identity")
	}
	forged := dial(credentials.Token, true)
	if forged.ReadJSON(&view) != nil || view.Status != "expired" {
		t.Fatal("host mode allowed")
	}
	req, _ := http.NewRequest("POST", local.URL+"/api/desktop/admin", strings.NewReader(`{"token":"`+credentials.Token+`"}`))
	req.Header.Set("Origin", local.URL)
	req.AddCookie(&http.Cookie{Name: "vs_desktop", Value: d.secret})
	res, err := local.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatal("admin adapter exposed")
	}
	if rooms.Admin(owner, room.Command{Action: "end"}) != nil {
		t.Fatal("end")
	}
	if refreshed.ReadJSON(&view) != nil || view.Status != "ended" {
		t.Fatal("end not relayed")
	}
}

func TestDesktopCookieCannotBeUsedFromLAN(t *testing.T) {
	d := newDesktop()
	req := httptest.NewRequest("POST", "http://192.168.1.2:8787/api/desktop/fullscreen", strings.NewReader("{}"))
	req.RemoteAddr = net.JoinHostPort("192.168.1.3", "12345")
	req.Header.Set("Origin", "http://192.168.1.2:8787")
	req.AddCookie(&http.Cookie{Name: "vs_desktop", Value: d.secret})
	recorder := httptest.NewRecorder()
	d.ServeHTTP(recorder, req)
	if recorder.Code != 403 {
		t.Fatal("desktop controls exposed to LAN")
	}
}

func TestGuestAdapterForwardsChatAndBlocksHostChatCommands(t *testing.T) {
	rooms := &room.Store{}
	owner, _ := rooms.Create("Owner", false)
	host, _ := rooms.Subscribe(owner, true)
	defer host.Close()
	defer rooms.Admin(owner, room.Command{Action: "end"})
	state, _ := host.Snapshot()
	remote := httptest.NewServer(server.New(rooms, http.NotFoundHandler(), nil))
	defer remote.Close()
	target := strings.TrimPrefix(remote.URL, "http://")
	d := newDesktop()
	_, data, err := d.remote(context.Background(), target, "join", map[string]string{"name": "Viewer", "code": state.Code})
	if err != nil {
		t.Fatal(err)
	}
	var credentials struct{ Token string }
	json.Unmarshal(data, &credentials)
	d.target, d.token = target, credentials.Token
	local := httptest.NewServer(server.New(&room.Store{}, http.NotFoundHandler(), nil, d))
	defer local.Close()

	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(local.URL, "http")+"/api/desktop/live", http.Header{"Origin": {local.URL}, "Cookie": {"vs_desktop=" + d.secret}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if err = c.WriteJSON(map[string]any{"token": credentials.Token, "host": false}); err != nil {
		t.Fatal(err)
	}
	// Wait for admitted view.
	for {
		var env struct {
			Status string `json:"status"`
		}
		if err = c.ReadJSON(&env); err != nil {
			t.Fatal(err)
		}
		if env.Status == "admitted" {
			break
		}
	}

	// Spoofed host command MUST be dropped by desktop proxy and never disable chat.
	if err = c.WriteJSON(map[string]any{"action": "chat-all", "allowed": false}); err != nil {
		t.Fatal(err)
	}
	// Regular chat-send MUST be forwarded and succeed.
	if err = c.WriteJSON(map[string]any{"action": "chat-send", "text": "from-desktop", "requestId": "d-1"}); err != nil {
		t.Fatal(err)
	}
	var gotAck, gotMsg bool
	for !gotAck || !gotMsg {
		var env struct {
			ChatMessages []room.ChatMessage `json:"chatMessages"`
			ChatAck      *struct {
				ID       string `json:"id"`
				Accepted bool   `json:"accepted"`
			} `json:"chatAck"`
		}
		if err = c.ReadJSON(&env); err != nil {
			t.Fatal(err)
		}
		if env.ChatAck != nil && env.ChatAck.ID == "d-1" && env.ChatAck.Accepted {
			gotAck = true
		}
		if len(env.ChatMessages) > 0 && env.ChatMessages[0].Text == "from-desktop" {
			gotMsg = true
		}
	}
	hView, _ := host.Snapshot()
	if hView.Chat == nil || !hView.Chat.Enabled {
		t.Fatalf("desktop proxy allowed host chat-all spoof: %+v", hView.Chat)
	}
}

func TestGuestAdapterForwardsVoiceAndBlocksHostVoiceCommands(t *testing.T) {
	rooms := &room.Store{}
	owner, _ := rooms.Create("Owner", false)
	host, _ := rooms.Subscribe(owner, true)
	defer host.Close()
	defer rooms.Admin(owner, room.Command{Action: "end"})
	state, _ := host.Snapshot()
	remote := httptest.NewServer(server.New(rooms, http.NotFoundHandler(), nil))
	defer remote.Close()
	target := strings.TrimPrefix(remote.URL, "http://")
	d := newDesktop()
	_, data, err := d.remote(context.Background(), target, "join", map[string]string{"name": "VoiceViewer", "code": state.Code})
	if err != nil {
		t.Fatal(err)
	}
	var credentials struct{ Token string }
	json.Unmarshal(data, &credentials)
	d.target, d.token = target, credentials.Token
	local := httptest.NewServer(server.New(&room.Store{}, http.NotFoundHandler(), nil, d))
	defer local.Close()

	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(local.URL, "http")+"/api/desktop/live", http.Header{"Origin": {local.URL}, "Cookie": {"vs_desktop=" + d.secret}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if err = c.WriteJSON(map[string]any{"token": credentials.Token, "host": false}); err != nil {
		t.Fatal(err)
	}
	var selfID string
	for {
		var env struct {
			Status string `json:"status"`
			Self   string `json:"self"`
		}
		if err = c.ReadJSON(&env); err != nil {
			t.Fatal(err)
		}
		if env.Status == "admitted" {
			selfID = env.Self
			break
		}
	}

	// Host-only voice-all spoof MUST be dropped by desktop proxy.
	if err = c.WriteJSON(map[string]any{"action": "voice-all", "allowed": false}); err != nil {
		t.Fatal(err)
	}
	// Legitimate voice-state + offer MUST relay to host with server-derived from ID.
	if err = c.WriteJSON(map[string]any{"action": "voice-state", "active": true, "requestId": "dv-1"}); err != nil {
		t.Fatal(err)
	}
	if err = c.WriteJSON(map[string]any{
		"action": "voice-signal",
		"to":     state.Self,
		"kind":   "offer",
		"role":   "send",
		"data":   map[string]string{"type": "offer", "sdp": "v=0"},
	}); err != nil {
		t.Fatal(err)
	}
	gotAck := false
	for !gotAck {
		var env struct {
			VoiceAck *struct {
				ID       string `json:"id"`
				Accepted bool   `json:"accepted"`
			} `json:"voiceAck"`
		}
		if err = c.ReadJSON(&env); err != nil {
			t.Fatal(err)
		}
		if env.VoiceAck != nil && env.VoiceAck.ID == "dv-1" && env.VoiceAck.Accepted {
			gotAck = true
		}
	}
	select {
	case sig := <-host.VoiceSignals():
		if sig.From != selfID || sig.Kind != "offer" {
			t.Fatalf("unexpected relayed voice signal: %+v", sig)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("host did not receive relayed voice offer")
	}
	hView, _ := host.Snapshot()
	if hView.Voice == nil || !hView.Voice.Enabled {
		t.Fatalf("desktop proxy allowed host voice-all spoof: %+v", hView.Voice)
	}
}

func TestDesktopCompatProxyAllowlist(t *testing.T) {
	d := newDesktop()
	local := httptest.NewServer(server.New(&room.Store{}, http.NotFoundHandler(), nil, d))
	defer local.Close()
	for _, bad := range []string{
		"/api/desktop/movie/0123456789abcdef/compat/g1/seg-00000.m4s.tmp",
		"/api/desktop/movie/0123456789abcdef/compat/g0/index.m3u8",
		"/api/desktop/movie/0123456789abcdef/compat/g1/../../admin",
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
	if !desktopCompatPattern.MatchString("0123456789abcdef/compat/g12/seg-00042.m4s") {
		t.Fatal("valid compat path rejected")
	}
	if !desktopSubtitlePattern.MatchString("0123456789abcdef/subtitle/0.vtt") ||
		!desktopSubtitlePattern.MatchString("0123456789abcdef/subtitle/15.vtt") ||
		desktopSubtitlePattern.MatchString("0123456789abcdef/subtitle/16.vtt") ||
		desktopSubtitlePattern.MatchString("0123456789abcdef/subtitle/../0.vtt") {
		t.Fatal("subtitle allowlist mismatch")
	}
}

func TestOpenBrowserURLValidationAndAuth(t *testing.T) {
	d := newDesktop()
	d.localPort = 8787
	d.secureAddrs = func() []string { return []string{"https://home.example.lan:8443"} }
	var opened []string
	d.openBrowser = func(u string) error {
		opened = append(opened, u)
		return nil
	}
	d.target = "192.168.1.40:9191"

	for _, good := range []string{
		"http://localhost:8787/#join=ABCD2345",
		"http://127.0.0.1:8787/",
		"http://192.168.1.10:8787/#join=WXYZ6789",
		"http://192.168.1.40:9191/#join=ABCD2345",
		"https://home.example.lan:8443/#join=ABCD2345",
		"http://localhost:8787/help/VibeSync_Domain_HTTPS_Setup_Guide.pdf",
		"http://192.168.1.10:8787/help/VibeSync_Domain_HTTPS_Setup_Guide.pdf",
		"https://home.example.lan:8443/help/VibeSync_Domain_HTTPS_Setup_Guide.pdf",
	} {
		got, err := d.validateBrowserURL(good)
		if err != nil || got != good {
			t.Fatalf("expected valid URL %q, got %q err=%v", good, got, err)
		}
	}

	for _, bad := range []string{
		"",
		"javascript:alert(1)",
		"file:///C:/Windows/System32/cmd.exe",
		"https://evil.example.com:8443/#join=ABCD2345",
		"https://evil.example.com:8443/help/VibeSync_Domain_HTTPS_Setup_Guide.pdf",
		"http://192.168.1.10:9999/#join=ABCD2345",
		"http://8.8.8.8:8787/#join=ABCD2345",
		"http://localhost:8787/?token=secret#join=ABCD2345",
		"http://localhost:8787/?#join=ABCD2345",
		"http://user@localhost:8787/#join=ABCD2345",
		"http://localhost:8787/api/admin",
		"http://localhost:8787/help/other.pdf",
		"http://localhost:8787/help/../../etc/passwd",
		"http://localhost:8787/help/VibeSync_Domain_HTTPS_Setup_Guide.pdf?leak=1",
		"http://localhost:8787/help/VibeSync_Domain_HTTPS_Setup_Guide.pdf#frag",
		"http://localhost:8787/#token=secret",
		"http://localhost:8787/#join=SHORT",
		"http://localhost:8787/#join=BAD01IO!",
	} {
		if _, err := d.validateBrowserURL(bad); err == nil {
			t.Fatalf("accepted unsafe browser URL %q", bad)
		}
	}

	srv := httptest.NewServer(d)
	defer srv.Close()
	post := func(desktopCookie, origin, body string) int {
		t.Helper()
		req, _ := http.NewRequest("POST", srv.URL+"/api/desktop/open-browser", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		if desktopCookie != "" {
			req.AddCookie(&http.Cookie{Name: "vs_desktop", Value: desktopCookie})
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if code := post("", srv.URL, `{"url":"http://localhost:8787/#join=ABCD2345"}`); code != 403 {
		t.Fatalf("unauthenticated open-browser expected 403, got %d", code)
	}
	if code := post(d.secret, "http://evil.invalid", `{"url":"http://localhost:8787/#join=ABCD2345"}`); code != 403 {
		t.Fatalf("foreign origin open-browser expected 403, got %d", code)
	}
	if code := post(d.secret, srv.URL, `{"url":"http://localhost:8787/?token=leak"}`); code != 400 {
		t.Fatalf("query secret open-browser expected 400, got %d", code)
	}
	if code := post(d.secret, srv.URL, `{"url":"http://localhost:8787/#join=ABCD2345","extra":1}`); code != 400 {
		t.Fatalf("unknown field open-browser expected 400, got %d", code)
	}
	if code := post(d.secret, srv.URL, `{"url":"https://home.example.lan:8443/#join=ABCD2345"}`); code != 200 {
		t.Fatalf("valid HTTPS open-browser expected 200, got %d", code)
	}
	if len(opened) != 1 || opened[0] != "https://home.example.lan:8443/#join=ABCD2345" {
		t.Fatalf("unexpected opened URLs: %v", opened)
	}
}
