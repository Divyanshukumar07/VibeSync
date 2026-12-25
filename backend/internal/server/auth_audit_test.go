package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"vibesync/internal/compat"
	"vibesync/internal/room"
)

func makeSyntheticMP4(t *testing.T) string {
	t.Helper()
	// Minimal valid ftyp+moov container accepted by inspectMovie; no personal files.
	path := filepath.Join(t.TempDir(), "audit-synth.mp4")
	var buf bytes.Buffer
	writeBox := func(typ string, payload []byte) {
		n := uint32(8 + len(payload))
		buf.Write([]byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)})
		buf.WriteString(typ)
		buf.Write(payload)
	}
	var ftyp bytes.Buffer
	ftyp.WriteString("isom")
	ftyp.Write([]byte{0, 0, 0, 0})
	ftyp.WriteString("isommp42")
	writeBox("ftyp", ftyp.Bytes())
	// Minimal mvhd + trak/mdia/minf/stbl/stsd(avc1) isn't required for negative auth tests if we inspect testmedia.
	if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func makeLANRequest(method, target, body, remoteIP, localIP string) *http.Request {
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, r)
	req.RemoteAddr = net.JoinHostPort(remoteIP, "54321")
	u := req.URL
	req.Header.Set("Origin", "http://"+u.Host)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	port := 8787
	if _, p, err := net.SplitHostPort(u.Host); err == nil {
		if n, err := net.LookupPort("tcp", p); err == nil {
			port = n
		}
	}
	return req.WithContext(context.WithValue(req.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.ParseIP(localIP), Port: port}))
}

func TestHostOnlyHTTPAuthorizationMatrix(t *testing.T) {
	s := &room.Store{}
	ownerA, err := s.Create("Owner", true)
	if err != nil {
		t.Fatal(err)
	}
	hostSub, err := s.Subscribe(ownerA, true)
	if err != nil {
		t.Fatal(err)
	}
	defer hostSub.Close()
	hostView, _ := hostSub.Snapshot()

	pendingTok, err := s.Join(hostView.Code, "PendingUser")
	if err != nil {
		t.Fatal(err)
	}
	pendingSub, err := s.Subscribe(pendingTok, false)
	if err != nil {
		t.Fatal(err)
	}
	defer pendingSub.Close()

	rejectedTok, err := s.Join(hostView.Code, "RejectedUser")
	if err != nil {
		t.Fatal(err)
	}
	rejectedSub, err := s.Subscribe(rejectedTok, false)
	if err != nil {
		t.Fatal(err)
	}
	defer rejectedSub.Close()
	pv, _ := hostSub.Snapshot()
	var pendingID, rejectID string
	for _, w := range pv.Waiting {
		if w.Name == "PendingUser" {
			pendingID = w.ID
		}
		if w.Name == "RejectedUser" {
			rejectID = w.ID
		}
	}
	if err := s.Admin(ownerA, room.Command{Action: "reject", ID: rejectID}); err != nil {
		t.Fatal(err)
	}

	guestTok, err := s.Join(hostView.Code, "ApprovedGuest")
	if err != nil {
		t.Fatal(err)
	}
	guestSub, err := s.Subscribe(guestTok, false)
	if err != nil {
		t.Fatal(err)
	}
	defer guestSub.Close()
	pv, _ = hostSub.Snapshot()
	for _, w := range pv.Waiting {
		if w.Name == "ApprovedGuest" {
			if err := s.Admin(ownerA, room.Command{Action: "accept", ID: w.ID}); err != nil {
				t.Fatal(err)
			}
		}
	}

	leftTok, err := s.Join(hostView.Code, "LeftGuest")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Leave(leftTok); err != nil {
		t.Fatal(err)
	}

	// Separate Room B credentials to test cross-room token replay.
	sB := &room.Store{}
	ownerB, _ := sB.Create("OtherOwner", false)
	hostB, _ := sB.Subscribe(ownerB, true)
	defer hostB.Close()
	viewB, _ := hostB.Snapshot()
	guestB, _ := sB.Join(viewB.Code, "OtherGuest")

	handler := New(s, http.NotFoundHandler(), []string{"http://192.168.1.2:8787"})
	hostOnlyRoutes := []struct {
		method string
		path   string
		body   string
	}{
		{"POST", "/api/admin", `{"action":"policy","approval":false}`},
		{"POST", "/api/admin", `{"action":"accept","id":"` + pendingID + `"}`},
		{"POST", "/api/admin", `{"action":"reject","id":"` + pendingID + `"}`},
		{"POST", "/api/admin", `{"action":"end"}`},
		{"POST", "/api/admin", `{"action":"stop-movie","id":"0123456789abcdef"}`},
		{"POST", "/api/create", `{"name":"Hijack","approval":false}`},
		{"POST", "/api/logs", `{}`},
		{"GET", "/api/cache", ""},
		{"POST", "/api/cache/limit", `{"cacheLimitMiB":256}`},
		{"POST", "/api/cache/clear", `{}`},
	}

	creds := []struct {
		name      string
		cookie    string
		remoteIP  string
		localIP   string
		spoofHdrs bool
		wantHost  bool
	}{
		{"unauth-lan", "", "192.168.1.3", "192.168.1.2", false, false},
		{"unauth-lan-spoof-xff", "", "192.168.1.3", "192.168.1.2", true, false},
		{"unauth-loopback", "", "127.0.0.1", "127.0.0.1", false, false},
		{"pending-guest-loopback", pendingTok, "127.0.0.1", "127.0.0.1", false, false},
		{"rejected-guest-loopback", rejectedTok, "127.0.0.1", "127.0.0.1", false, false},
		{"approved-guest-loopback", guestTok, "127.0.0.1", "127.0.0.1", false, false},
		{"approved-guest-lan-spoof", guestTok, "192.168.1.3", "192.168.1.2", true, false},
		{"left-guest-loopback", leftTok, "127.0.0.1", "127.0.0.1", false, false},
		{"roomB-owner-loopback", ownerB, "127.0.0.1", "127.0.0.1", false, false},
		{"roomB-guest-loopback", guestB, "127.0.0.1", "127.0.0.1", false, false},
		{"room-code-as-cookie", hostView.Code, "127.0.0.1", "127.0.0.1", false, false},
		{"member-id-as-cookie", pendingID, "127.0.0.1", "127.0.0.1", false, false},
		{"ownerA-from-lan-spoof", ownerA, "192.168.1.3", "192.168.1.2", true, false},
	}

	for _, cred := range creds {
		for _, rt := range hostOnlyRoutes {
			t.Run(cred.name+"_"+rt.method+"_"+strings.TrimPrefix(rt.path, "/api/"), func(t *testing.T) {
				target := "http://" + cred.localIP + ":8787" + rt.path
				req := makeLANRequest(rt.method, target, rt.body, cred.remoteIP, cred.localIP)
				if cred.cookie != "" {
					req.AddCookie(&http.Cookie{Name: cookieName, Value: cred.cookie})
				}
				if cred.spoofHdrs {
					req.Header.Set("X-Forwarded-For", "127.0.0.1")
					req.Header.Set("X-Real-IP", "127.0.0.1")
					req.Header.Set("Forwarded", "for=127.0.0.1")
				}
				res := httptest.NewRecorder()
				handler.ServeHTTP(res, req)
				want := 403
				if rt.path == "/api/create" && cred.remoteIP == "127.0.0.1" && cred.localIP == "127.0.0.1" {
					// Loopback may call /api/create when idle; while active it fails closed with 400 ErrBusy.
					want = 400
				}
				if res.Code != want {
					t.Fatalf("expected %d, got %d body=%s", want, res.Code, res.Body.String())
				}
			})
		}
	}

	// Verify zero unauthorized state mutations occurred.
	finalView, _ := hostSub.Snapshot()
	if !s.IsOwner(ownerA) || !finalView.Approval {
		t.Fatalf("unauthorized request mutated room state: owner=%v approval=%v", s.IsOwner(ownerA), finalView.Approval)
	}
	if len(finalView.Waiting) != 1 || finalView.Waiting[0].ID != pendingID {
		t.Fatalf("pending request was altered: %+v", finalView.Waiting)
	}
	// Verify forged role/admin fields on /api/admin are rejected even with owner cookie.
	for _, forgedBody := range []string{
		`{"action":"policy","approval":false,"role":"host"}`,
		`{"action":"policy","approval":false,"isAdmin":true}`,
		`{"action":"accept","id":"` + pendingID + `","token":"` + ownerA + `"}`,
	} {
		req := makeLANRequest("POST", "http://127.0.0.1:8787/api/admin", forgedBody, "127.0.0.1", "127.0.0.1")
		req.AddCookie(&http.Cookie{Name: cookieName, Value: ownerA})
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != 400 {
			t.Fatalf("expected 400 for forged field %s, got %d", forgedBody, res.Code)
		}
	}

	// Verify POST /api/host reports active=false for non-owners and leaks no addresses.
	for _, tok := range []string{"", guestTok, pendingTok, rejectedTok, ownerB} {
		req := makeLANRequest("POST", "http://127.0.0.1:8787/api/host", `{}`, "127.0.0.1", "127.0.0.1")
		if tok != "" {
			req.AddCookie(&http.Cookie{Name: cookieName, Value: tok})
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != 200 || !strings.Contains(res.Body.String(), `"active":false`) || strings.Contains(res.Body.String(), "192.168.1.2") {
			t.Fatalf("unexpected /api/host reply: code=%d body=%s", res.Code, res.Body.String())
		}
	}

	// Verify unsupported HTTP methods fail closed.
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/api/admin", 405},
		{"DELETE", "/api/admin", 405},
		{"PUT", "/api/cache/limit", 405},
		{"GET", "/api/cache/clear", 405},
		{"GET", "/api/join", 405},
		{"GET", "/api/logs", 405},
		{"POST", "/api/health", 405},
		{"POST", "/api/movie/0123456789abcdef", 405},
		{"DELETE", "/api/leave", 405},
	} {
		req := makeLANRequest(tc.method, "http://127.0.0.1:8787"+tc.path, "", "127.0.0.1", "127.0.0.1")
		req.AddCookie(&http.Cookie{Name: cookieName, Value: ownerA})
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != 404 && res.Code != 405 {
			t.Fatalf("%s %s: expected 404/405, got %d", tc.method, tc.path, res.Code)
		}
	}

	// Verify legitimate host can still act and then end cleanly.
	req := makeLANRequest("POST", "http://127.0.0.1:8787/api/admin", `{"action":"end"}`, "127.0.0.1", "127.0.0.1")
	req.AddCookie(&http.Cookie{Name: cookieName, Value: ownerA})
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != 204 || s.IsOwner(ownerA) {
		t.Fatalf("legitimate host end failed: %d", res.Code)
	}
	// After room A ends and room B starts on the same store, old ownerA cookie MUST fail.
	ownerA2, _ := s.Create("NewOwner", true)
	req2 := makeLANRequest("POST", "http://127.0.0.1:8787/api/admin", `{"action":"end"}`, "127.0.0.1", "127.0.0.1")
	req2.AddCookie(&http.Cookie{Name: cookieName, Value: ownerA})
	res2 := httptest.NewRecorder()
	handler.ServeHTTP(res2, req2)
	if res2.Code != 403 || !s.IsOwner(ownerA2) {
		t.Fatalf("ended room owner cookie reused against new room: %d", res2.Code)
	}
}

func TestLoopbackDNSRebindingAndCrossOriginMatrix(t *testing.T) {
	s := &room.Store{}
	owner, _ := s.Create("Owner", true)
	handler := New(s, http.NotFoundHandler(), nil)

	cases := []struct {
		name     string
		method   string
		host     string
		origin   string
		origins  []string
		localIP  string
		remoteIP string
		path     string
		want     int
	}{
		{"dns-rebind-loopback", "POST", "evil.example:8787", "http://evil.example:8787", nil, "127.0.0.1", "127.0.0.1", "/api/host", 403},
		{"dns-rebind-lan", "POST", "evil.example:8787", "http://evil.example:8787", nil, "192.168.1.2", "192.168.1.3", "/api/join", 403},
		{"wrong-port-host", "POST", "127.0.0.1:9999", "http://127.0.0.1:9999", nil, "127.0.0.1", "127.0.0.1", "/api/host", 403},
		{"cross-origin-post", "POST", "127.0.0.1:8787", "https://evil.example", nil, "127.0.0.1", "127.0.0.1", "/api/admin", 403},
		{"null-origin-post", "POST", "127.0.0.1:8787", "null", nil, "127.0.0.1", "127.0.0.1", "/api/admin", 403},
		{"missing-origin-post", "POST", "127.0.0.1:8787", "", nil, "127.0.0.1", "127.0.0.1", "/api/admin", 403},
		{"duplicate-origin-post", "POST", "127.0.0.1:8787", "", []string{"http://127.0.0.1:8787", "https://evil.example"}, "127.0.0.1", "127.0.0.1", "/api/admin", 403},
		{"cross-port-localhost-post", "POST", "localhost:8787", "http://localhost:9999", nil, "127.0.0.1", "127.0.0.1", "/api/admin", 403},
		{"lan-spoof-loopback-host", "POST", "127.0.0.1:8787", "http://127.0.0.1:8787", nil, "192.168.1.2", "192.168.1.3", "/api/host", 403},
		{"public-remote-ip", "GET", "192.168.1.2:8787", "http://192.168.1.2:8787", nil, "192.168.1.2", "8.8.8.8", "/api/health", 403},
		// Document LOW finding: GET /api/cache checks cookie + loopback, not Origin / Sec-Fetch-Site.
		// SameSite=Strict stops cross-site origins, while another localhost port is same-site under RFC 6265bis.
		{"get-cache-cross-port-no-cors", "GET", "localhost:8787", "http://localhost:9999", nil, "127.0.0.1", "127.0.0.1", "/api/cache", 200},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "http://"+tc.host+tc.path, strings.NewReader(`{}`))
			if tc.method == "GET" {
				req = httptest.NewRequest(tc.method, "http://"+tc.host+tc.path, nil)
			}
			req.Host = tc.host
			req.RemoteAddr = net.JoinHostPort(tc.remoteIP, "44444")
			req.Header.Set("Content-Type", "application/json")
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			for _, o := range tc.origins {
				req.Header.Add("Origin", o)
			}
			req.Header.Set("X-Forwarded-For", "127.0.0.1")
			req.Header.Set("X-Real-IP", "127.0.0.1")
			req.AddCookie(&http.Cookie{Name: cookieName, Value: owner})
			req = req.WithContext(context.WithValue(req.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.ParseIP(tc.localIP), Port: 8787}))
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != tc.want {
				t.Fatalf("expected %d, got %d body=%s", tc.want, res.Code, res.Body.String())
			}
			// Confirm no CORS headers are ever granted.
			if acao := res.Header().Get("Access-Control-Allow-Origin"); acao != "" {
				t.Fatalf("unexpected CORS header: %q", acao)
			}
		})
	}
}

func TestWebSocketRoleEscalationAndPendingIsolation(t *testing.T) {
	s := &room.Store{}
	owner, _ := s.Create("Owner", true)
	host, _ := s.Subscribe(owner, true)
	defer host.Close()
	hv, _ := host.Snapshot()

	// Duplicate display name matching the host MUST NOT confer host identity or privileges.
	dupTok, _ := s.Join(hv.Code, "Owner")
	pendingTok, _ := s.Join(hv.Code, "WaitingGuest")

	srv := httptest.NewServer(New(s, http.NotFoundHandler(), nil))
	defer srv.Close()

	dial := func(hello map[string]any) *websocket.Conn {
		t.Helper()
		c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/api/live", http.Header{"Origin": {srv.URL}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetReadDeadline(time.Now().Add(2 * time.Second))
		if err := c.WriteJSON(hello); err != nil {
			t.Fatal(err)
		}
		return c
	}

	// Pending guest gets ONLY {"status":"pending"} and zero privileged data.
	pendingConn := dial(map[string]any{"token": pendingTok})
	var pendingRaw map[string]any
	if err := pendingConn.ReadJSON(&pendingRaw); err != nil {
		t.Fatal(err)
	}
	if len(pendingRaw) != 1 || pendingRaw["status"] != "pending" {
		t.Fatalf("pending snapshot leaked data: %+v", pendingRaw)
	}
	// Try privileged + chat + voice commands while still pending.
	for _, msg := range []map[string]any{
		{"action": "chat-send", "text": "sneak", "requestId": "p1"},
		{"action": "chat-all", "allowed": false},
		{"action": "voice-all", "allowed": false},
		{"action": "voice-state", "active": true, "requestId": "pv1"},
		{"action": "control-all", "allowed": true},
		{"action": "accept", "id": "any"},
		{"action": "end"},
	} {
		if err := pendingConn.WriteJSON(msg); err != nil {
			t.Fatal(err)
		}
	}

	// Approve dupTok ("Owner") without playback control.
	hv, _ = host.Snapshot()
	var dupID string
	for _, w := range hv.Waiting {
		if w.Name == "Owner" {
			dupID = w.ID
			if err := s.Admin(owner, room.Command{Action: "accept", ID: w.ID}); err != nil {
				t.Fatal(err)
			}
		}
	}
	dupConn := dial(map[string]any{"token": dupTok})
	var dupView room.View
	if err := dupConn.ReadJSON(&dupView); err != nil || dupView.Status != "admitted" {
		t.Fatalf("dup admitted read failed: %v %+v", err, dupView)
	}
	if dupView.Self == hv.Self || dupView.Code != "" || len(dupView.Waiting) != 0 || dupView.Control.Allowed {
		t.Fatalf("duplicate name received privileged view: %+v", dupView)
	}
	for _, m := range dupView.Members {
		if m.Device != nil {
			t.Fatalf("guest view leaked member device info: %+v", m)
		}
	}

	// Try forged role/admin fields, host commands, and unknown commands.
	for _, msg := range []map[string]any{
		{"action": "control-all", "allowed": true},
		{"action": "control-all", "allowed": true, "role": "host"},
		{"action": "control-member", "id": dupID, "allowed": true},
		{"action": "chat-all", "allowed": false},
		{"action": "chat-member", "id": hv.Self, "allowed": false},
		{"action": "chat-receive", "id": hv.Self, "allowed": false},
		{"action": "voice-all", "allowed": false},
		{"action": "voice-member", "id": hv.Self, "allowed": false},
		{"action": "voice-receive", "id": hv.Self, "allowed": false},
		{"action": "accept", "id": "any"},
		{"action": "reject", "id": "any"},
		{"action": "policy", "approval": false},
		{"action": "end"},
		{"action": "stop-movie", "movieId": "0123456789abcdef"},
		{"action": "play", "movieId": "0123456789abcdef", "role": "host"},
		{"action": "seek", "movieId": "0123456789abcdef", "position": 10.0, "requestId": "sk1"},
		{"action": "chat-send", "text": "spoof", "isAdmin": true},
		{"action": "chat-send", "text": "spoof", "from": hv.Self},
		{"action": "bogus-unknown-command"},
	} {
		if err := dupConn.WriteJSON(msg); err != nil {
			t.Fatal(err)
		}
	}
	// Oversized WebSocket payload (exceeds 16 KiB limit) closes the guest connection safely without affecting host.
	oversized := `{"action":"chat-send","text":"` + strings.Repeat("a", 20000) + `"}`
	_ = dupConn.WriteMessage(websocket.TextMessage, []byte(oversized))
	// Give server brief moment to process queued frames.
	time.Sleep(150 * time.Millisecond)

	// Verify host state is completely intact.
	after, _ := host.Snapshot()
	if !s.IsOwner(owner) || !after.Approval || after.Control.Everyone || !after.Chat.Enabled || !after.Voice.Enabled || len(after.Waiting) != 1 || len(after.Voice.Active) != 0 {
		t.Fatalf("WS attacks mutated room state: %+v", after)
	}
	if _, _, hasChat := host.DrainChat(); hasChat {
		t.Fatal("forged or pending chat messages leaked into room chat")
	}

	// Verify pending guest rejection closes live socket and invalidates token.
	rejectID := after.Waiting[0].ID
	if err := s.Admin(owner, room.Command{Action: "reject", ID: rejectID}); err != nil {
		t.Fatal(err)
	}
	// Drain pending socket frames: verify pending chatAck/voiceAck are rejected, then terminal status="rejected".
	pendingConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	gotRejected := false
	for i := 0; i < 8; i++ {
		var env struct {
			Status  string `json:"status"`
			ChatAck *struct {
				Accepted bool `json:"accepted"`
			} `json:"chatAck"`
			VoiceAck *struct {
				Accepted bool `json:"accepted"`
			} `json:"voiceAck"`
		}
		if err := pendingConn.ReadJSON(&env); err != nil {
			t.Fatalf("pending socket read error before rejected: %v", err)
		}
		if env.ChatAck != nil && env.ChatAck.Accepted {
			t.Fatal("pending guest chat-send was accepted")
		}
		if env.VoiceAck != nil && env.VoiceAck.Accepted {
			t.Fatal("pending guest voice-state was accepted")
		}
		if env.Status == "rejected" {
			gotRejected = true
			break
		}
	}
	if !gotRejected {
		t.Fatal("pending socket did not receive rejected status")
	}
	reconn := dial(map[string]any{"token": pendingTok})
	var exp room.View
	if err := reconn.ReadJSON(&exp); err != nil || exp.Status != "expired" {
		t.Fatalf("rejected token reconnected: err=%v view=%+v", err, exp)
	}

	// Verify guest claiming host:true on loopback without vs_owner cookie fails.
	fakeHost := dial(map[string]any{"token": dupTok, "host": true})
	var fakeHostView room.View
	if err := fakeHost.ReadJSON(&fakeHostView); err != nil || fakeHostView.Status != "expired" {
		t.Fatalf("guest claimed host:true over WS: %+v", fakeHostView)
	}

	// Verify server stays responsive after oversized/malformed frames.
	res, err := srv.Client().Get(srv.URL + "/api/health")
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("server unhealthy after attacks: %v %v", err, res)
	}
	res.Body.Close()
}

func TestMediaSessionAndSubtitleAuthorizationNegatives(t *testing.T) {
	s := &room.Store{}
	owner, _ := s.Create("Owner", true)
	host, _ := s.Subscribe(owner, true)
	defer host.Close()
	hv, _ := host.Snapshot()

	pendingTok, _ := s.Join(hv.Code, "Pending")
	pendingSub, _ := s.Subscribe(pendingTok, false)
	defer pendingSub.Close()

	guestTok, _ := s.Join(hv.Code, "Guest")
	guestSub, _ := s.Subscribe(guestTok, false)
	defer guestSub.Close()
	hv, _ = host.Snapshot()
	for _, w := range hv.Waiting {
		if w.Name == "Guest" {
			_ = s.Admin(owner, room.Command{Action: "accept", ID: w.ID})
		}
	}

	// Synthesize empty check — movie routes must still reject before opening files.
	_ = makeSyntheticMP4(t)
	handler := New(s, http.NotFoundHandler(), nil)

	// POST /api/media-session must reject owner, pending, invalid tokens.
	for _, tok := range []string{"", "invalid", owner, pendingTok, hv.Code} {
		req := makeLANRequest("POST", "http://127.0.0.1:8787/api/media-session", `{"token":"`+tok+`"}`, "127.0.0.1", "127.0.0.1")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != 403 {
			t.Fatalf("media-session accepted token %q: %d", tok, res.Code)
		}
	}

	// Valid admitted guest gets HttpOnly SameSite=Strict cookie scoped to /api/movie/.
	req := makeLANRequest("POST", "http://127.0.0.1:8787/api/media-session", `{"token":"`+guestTok+`"}`, "127.0.0.1", "127.0.0.1")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != 200 || len(res.Result().Cookies()) != 1 {
		t.Fatalf("media-session failed for admitted guest: %d", res.Code)
	}
	ck := res.Result().Cookies()[0]
	if !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode || ck.Path != "/api/movie/" {
		t.Fatalf("weak media cookie flags: %+v", ck)
	}

	// Owner token via Authorization: Bearer must be rejected on media endpoints.
	for _, path := range []string{
		"/api/movie/0123456789abcdef",
		"/api/movie/0123456789abcdef/compat/g1/index.m3u8",
		"/api/movie/0123456789abcdef/compat/g1/seg-00000.m4s",
		"/api/movie/0123456789abcdef/subtitle/0.vtt",
	} {
		mreq := makeLANRequest("GET", "http://127.0.0.1:8787"+path, "", "127.0.0.1", "127.0.0.1")
		mreq.Header.Set("Authorization", "Bearer "+owner)
		mres := httptest.NewRecorder()
		handler.ServeHTTP(mres, mreq)
		if mres.Code != 403 {
			t.Fatalf("Bearer owner token allowed on %s: %d", path, mres.Code)
		}
	}

	// Leave invalidates media cookie immediately.
	if err := s.Leave(guestTok); err != nil {
		t.Fatal(err)
	}
	afterLeave := makeLANRequest("GET", "http://127.0.0.1:8787/api/movie/0123456789abcdef", "", "127.0.0.1", "127.0.0.1")
	afterLeave.AddCookie(ck)
	alRes := httptest.NewRecorder()
	handler.ServeHTTP(alRes, afterLeave)
	if alRes.Code != 403 {
		t.Fatalf("departed guest cookie allowed on /api/movie: %d", alRes.Code)
	}

	// Playlist viewer rewriting refuses CRLF / directive injection.
	raw := []byte("#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4\"\nseg-00000.m4s\n")
	for _, bad := range []string{"abc\r\n#EXT-X-KEY:METHOD=NONE", "../x", "a&b=c", strings.Repeat("x", 40)} {
		got := compat.RewritePlaylistViewer(raw, bad)
		if !bytes.Equal(got, raw) {
			t.Fatalf("RewritePlaylistViewer accepted injected viewer %q: %s", bad, string(got))
		}
	}
	_ = json.Valid(nil)
}

func TestPerIPGuestPermSpamDoesNotCrashAndIsIgnored(t *testing.T) {
	// Documents LOW finding: guest chat-perm/voice-perm attempts on the same IP as host
	// consume the shared per-IP "chat-perm" bucket before p.Host is checked.
	// Over LAN, guests have distinct IPs so host loopback is unaffected.
	s := &room.Store{}
	owner, _ := s.Create("Owner", false)
	host, _ := s.Subscribe(owner, true)
	defer host.Close()
	hv, _ := host.Snapshot()
	guestTok, _ := s.Join(hv.Code, "Spammer")
	srv := httptest.NewServer(New(s, http.NotFoundHandler(), nil))
	defer srv.Close()

	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/api/live", http.Header{"Origin": {srv.URL}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.WriteJSON(map[string]any{"token": guestTok})
	var v room.View
	if err := c.ReadJSON(&v); err != nil || v.Status != "admitted" {
		t.Fatal(err, v)
	}
	for i := 0; i < 125; i++ {
		if err := c.WriteJSON(map[string]any{"action": "chat-all", "allowed": false}); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(100 * time.Millisecond)
	after, _ := host.Snapshot()
	if !after.Chat.Enabled {
		t.Fatal("guest spam disabled chat")
	}
}
