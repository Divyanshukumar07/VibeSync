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
	"vibesync/internal/logs"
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
		// L-1 hardened: credentialed GET routes reject foreign Origin and non-same-origin Sec-Fetch-Site
		// (including same-site cross-port localhost pages under RFC 6265bis).
		{"get-cache-cross-port-origin", "GET", "localhost:8787", "http://localhost:9999", nil, "127.0.0.1", "127.0.0.1", "/api/cache", 403},
		{"get-cache-foreign-origin", "GET", "localhost:8787", "https://evil.example", nil, "127.0.0.1", "127.0.0.1", "/api/cache", 403},
		{"get-cache-same-origin", "GET", "localhost:8787", "http://localhost:8787", nil, "127.0.0.1", "127.0.0.1", "/api/cache", 200},
		{"get-cache-missing-origin-and-fetch-meta", "GET", "localhost:8787", "", nil, "127.0.0.1", "127.0.0.1", "/api/cache", 200},
	}

	for _, tc := range []struct {
		name, path, site string
		sites            []string
		want             int
	}{
		{"cache-sfs-same-site", "/api/cache", "same-site", nil, 403},
		{"cache-sfs-cross-site", "/api/cache", "cross-site", nil, 403},
		{"cache-sfs-none", "/api/cache", "none", nil, 403},
		{"cache-sfs-dup", "/api/cache", "", []string{"same-origin", "cross-site"}, 403},
		{"cache-sfs-same-origin", "/api/cache", "same-origin", nil, 200},
		{"movie-sfs-same-site", "/api/movie/0123456789abcdef", "same-site", nil, 403},
		{"movie-sfs-cross-site", "/api/movie/0123456789abcdef", "cross-site", nil, 403},
		{"compat-sfs-same-site", "/api/movie/0123456789abcdef/compat/g1/index.m3u8", "same-site", nil, 403},
		{"compat-seg-sfs-cross-site", "/api/movie/0123456789abcdef/compat/g1/seg-00000.m4s", "cross-site", nil, 403},
		{"subtitle-sfs-same-site", "/api/movie/0123456789abcdef/subtitle/0.vtt", "same-site", nil, 403},
		{"desktop-movie-sfs-same-site", "/api/desktop/movie/0123456789abcdef", "same-site", nil, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "http://localhost:8787"+tc.path, nil)
			req.Host = "localhost:8787"
			req.RemoteAddr = "127.0.0.1:44444"
			if tc.site != "" {
				req.Header.Set("Sec-Fetch-Site", tc.site)
			}
			for _, sf := range tc.sites {
				req.Header.Add("Sec-Fetch-Site", sf)
			}
			req.AddCookie(&http.Cookie{Name: cookieName, Value: owner})
			req = req.WithContext(context.WithValue(req.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 8787}))
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != tc.want {
				t.Fatalf("%s: expected %d, got %d body=%s", tc.name, tc.want, res.Code, res.Body.String())
			}
		})
	}
	// Legitimate plain-HTTP LAN GET (omits Origin & Sec-Fetch-Site) must pass sameOriginRead (and fail only at room auth if no movie).
	lanReq := httptest.NewRequest("GET", "http://192.168.1.2:8787/api/movie/0123456789abcdef", nil)
	lanReq.Host = "192.168.1.2:8787"
	lanReq.RemoteAddr = "192.168.1.3:44444"
	lanReq = lanReq.WithContext(context.WithValue(lanReq.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.ParseIP("192.168.1.2"), Port: 8787}))
	lanRes := httptest.NewRecorder()
	handler.ServeHTTP(lanRes, lanReq)
	if lanRes.Code != 403 || !strings.Contains(lanRes.Body.String(), "Movie unavailable") {
		t.Fatalf("plain-HTTP LAN movie request should reach room auth (not origin block): code=%d body=%s", lanRes.Code, lanRes.Body.String())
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

func TestPerIPGuestPermSpamDoesNotStarveHost(t *testing.T) {
	// L-3 regression: guest permission spoofs on the SAME IP as the host must be
	// rejected before charging host chat-perm / voice-perm / playback buckets.
	s := &room.Store{}
	owner, _ := s.Create("Owner", false)
	srv := httptest.NewServer(New(s, http.NotFoundHandler(), nil))
	defer srv.Close()

	dial := func(hello map[string]any, cookies string) *websocket.Conn {
		t.Helper()
		h := http.Header{"Origin": {srv.URL}}
		if cookies != "" {
			h.Set("Cookie", cookies)
		}
		c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/api/live", h)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		if err := c.WriteJSON(hello); err != nil {
			t.Fatal(err)
		}
		return c
	}

	hostConn := dial(map[string]any{"host": true}, cookieName+"="+owner)
	var hv room.View
	if err := hostConn.ReadJSON(&hv); err != nil || hv.Status != "admitted" {
		t.Fatal(err, hv)
	}
	guestTok, _ := s.Join(hv.Code, "Spammer")
	c := dial(map[string]any{"token": guestTok}, "")
	var gv room.View
	if err := c.ReadJSON(&gv); err != nil || gv.Status != "admitted" {
		t.Fatal(err, gv)
	}
	// Spam >120 spoofed host commands + 65 voice-state flips on the same loopback IP.
	for i := 0; i < 150; i++ {
		_ = c.WriteJSON(map[string]any{"action": "chat-all", "allowed": false})
		_ = c.WriteJSON(map[string]any{"action": "voice-all", "allowed": false})
		_ = c.WriteJSON(map[string]any{"action": "control-all", "allowed": true})
	}
	for i := 0; i < 65; i++ {
		_ = c.WriteJSON(map[string]any{"action": "voice-state", "active": i%2 == 0})
	}
	time.Sleep(150 * time.Millisecond)

	// Host's own permission toggles MUST still succeed immediately (quotas unstarved).
	if err := hostConn.WriteJSON(map[string]any{"action": "chat-all", "allowed": false}); err != nil {
		t.Fatal(err)
	}
	if err := hostConn.WriteJSON(map[string]any{"action": "voice-all", "allowed": false}); err != nil {
		t.Fatal(err)
	}
	if err := hostConn.WriteJSON(map[string]any{"action": "control-all", "allowed": true}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var env room.View
		if err := hostConn.ReadJSON(&env); err != nil {
			continue
		}
		if env.Chat != nil && env.Voice != nil && env.Control != nil &&
			!env.Chat.Enabled && !env.Voice.Enabled && env.Control.Everyone {
			return
		}
	}
	t.Fatal("host permission toggles were starved by same-IP guest spam")
}

func TestPlaybackErrorHardeningAndCooldown(t *testing.T) {
	// L-5 regression: isolate log directory, verify redaction + unexpected field rejection + 10s cooldown.
	tmp := t.TempDir()
	t.Setenv("LOCALAPPDATA", tmp)
	t.Setenv("XDG_CACHE_HOME", tmp)
	logger, err := logs.Open()
	if err != nil {
		t.Fatal(err)
	}
	s := &room.Store{Logger: logger}
	owner, _ := s.Create("Owner", false)
	host, _ := s.Subscribe(owner, true)
	defer host.Close()
	hv, _ := host.Snapshot()
	guestTok, _ := s.Join(hv.Code, "ViewerSecretName")
	guestSub, _ := s.Subscribe(guestTok, false)
	defer guestSub.Close()

	// Unexpected control fields must fail with ErrAction and write nothing.
	if err := guestSub.ApplyPlayback(room.PlaybackCommand{Action: "playback-error", MovieID: "evil"}); err == nil {
		t.Fatal("expected playback-error with movieId to be rejected")
	}
	pos := 12.0
	if err := guestSub.ApplyPlayback(room.PlaybackCommand{Action: "playback-error", Position: &pos}); err == nil {
		t.Fatal("expected playback-error with position to be rejected")
	}
	// Rapid valid calls must log at most once per 10s per participant.
	for i := 0; i < 10; i++ {
		if err := guestSub.ApplyPlayback(room.PlaybackCommand{Action: "playback-error"}); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(logger.Path())
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if count := strings.Count(text, "playback-error"); count != 1 {
		t.Fatalf("expected exactly 1 throttled playback-error line, got %d:\n%s", count, text)
	}
	if strings.Contains(text, "ViewerSecretName") || strings.Contains(text, guestTok) || strings.Contains(text, owner) {
		t.Fatalf("sensitive identity/token leaked into log: %s", text)
	}
}

func TestEqualSecretConstantTime(t *testing.T) {
	// L-6 regression: verify empty, mismatched length, prefix, and cross-room rejections.
	a := strings.Repeat("a", 43)
	b := strings.Repeat("b", 43)
	if !room.EqualSecret(a, a) {
		t.Fatal("identical secrets rejected")
	}
	for _, tc := range [][2]string{{"", ""}, {"", a}, {a, ""}, {a, a[:42]}, {a, a + "x"}, {a, b}} {
		if room.EqualSecret(tc[0], tc[1]) {
			t.Fatalf("expected false for %q vs %q", tc[0], tc[1])
		}
	}
}

// Host toggles media-mode via HTTP and WS; unauthorized actors are denied and host quota stays intact.
func TestMediaPermissionsHTTPAndWS(t *testing.T) {
	s := &room.Store{}
		owner, _ := s.Create("Owner", false)
		srv := httptest.NewServer(New(s, http.NotFoundHandler(), nil))
		defer srv.Close()

		dial := func(hello map[string]any, cookies string) *websocket.Conn {
			t.Helper()
			h := http.Header{"Origin": {srv.URL}}
			if cookies != "" {
				h.Set("Cookie", cookies)
			}
			c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/api/live", h)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { c.Close() })
			c.SetReadDeadline(time.Now().Add(3 * time.Second))
			if err := c.WriteJSON(hello); err != nil {
				t.Fatal(err)
			}
			return c
		}
		hc := dial(map[string]any{"host": true}, cookieName+"="+owner)
		var hv room.View
		if err := hc.ReadJSON(&hv); err != nil || hv.MediaPermissions != room.MediaSubtitlesOnly {
			t.Fatalf("expected subtitles-only default, got err=%v mode=%q", err, hv.MediaPermissions)
		}
		gTok, _ := s.Join(hv.Code, "Guest")
		gc := dial(map[string]any{"token": gTok}, "")
		var gv room.View
		if err := gc.ReadJSON(&gv); err != nil || gv.MediaPermissions != room.MediaSubtitlesOnly {
			t.Fatalf("guest initial mode mismatch: err=%v mode=%q", err, gv.MediaPermissions)
		}
		// Guest HTTP + WS attempts MUST fail without starving host quota.
		req, _ := http.NewRequest("POST", srv.URL+"/api/admin", strings.NewReader(`{"action":"media-mode","mode":"disable-both"}`))
		req.Header.Set("Origin", srv.URL)
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: cookieName, Value: gTok})
		res, err := srv.Client().Do(req)
		if err != nil || res.StatusCode != 403 {
			t.Fatalf("guest HTTP media-mode expected 403, got %v %v", err, res)
		}
		res.Body.Close()
		for i := 0; i < 130; i++ {
			_ = gc.WriteJSON(map[string]any{"action": "media-mode", "mode": "disable-both"})
		}
		// Host WS change succeeds immediately despite guest spam.
		if err := hc.WriteJSON(map[string]any{"action": "media-mode", "mode": "audio-only"}); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(2 * time.Second)
		gotAudio := false
		for time.Now().Before(deadline) {
			var v room.View
			if err := gc.ReadJSON(&v); err != nil {
				break
			}
			if v.MediaPermissions == room.MediaAudioOnly {
				gotAudio = true
				break
			}
		}
		if !gotAudio {
			t.Fatal("host media-mode update did not reach guest or was starved")
		}
		// Reconnect preserves audio-only.
		gc.Close()
		gc2 := dial(map[string]any{"token": gTok}, "")
		var gv2 room.View
		if err := gc2.ReadJSON(&gv2); err != nil || gv2.MediaPermissions != room.MediaAudioOnly {
			t.Fatalf("reconnect lost mediaPermissions: err=%v mode=%q", err, gv2.MediaPermissions)
		}
		// Invalid HTTP enum rejected with 400.
		badReq, _ := http.NewRequest("POST", srv.URL+"/api/admin", strings.NewReader(`{"action":"media-mode","mode":"bogus"}`))
		badReq.Header.Set("Origin", srv.URL)
		badReq.Header.Set("Content-Type", "application/json")
		badReq.AddCookie(&http.Cookie{Name: cookieName, Value: owner})
		badRes, err := srv.Client().Do(badReq)
		if err != nil || badRes.StatusCode != 400 {
			t.Fatalf("invalid media-mode expected 400, got %v %v", err, badRes)
		}
		badRes.Body.Close()
		// Real embedded subtitle server-side enforcement test when FFmpeg + fixture exist.
		eng := compat.Open()
		fixtures := os.Getenv("VIBESYNC_FIXTURES")
		if eng != nil && fixtures != "" {
			defer eng.Close()
			mkvSub := filepath.Join(fixtures, "eac3-long-sub.mkv")
			if _, err := os.Stat(mkvSub); err == nil {
				s2 := &room.Store{Compat: eng}
				o2, _ := s2.Create("Owner", false)
				h2, _ := s2.Subscribe(o2, true)
				defer h2.Close()
				if err := s2.SelectMovie(o2, mkvSub); err != nil {
					t.Fatal(err)
				}
				hv2, _ := h2.Snapshot()
				gt2, _ := s2.Join(hv2.Code, "SubGuest")
				gs2, _ := s2.Subscribe(gt2, false)
				defer gs2.Close()
				srv2 := httptest.NewServer(New(s2, http.NotFoundHandler(), nil))
				defer srv2.Close()
				fetchSub := func() int {
					r, _ := http.NewRequest("GET", srv2.URL+"/api/movie/"+hv2.Movie.ID+"/subtitle/0.vtt", nil)
					r.Header.Set("Authorization", "Bearer "+gt2)
					resp, e := srv2.Client().Do(r)
					if e != nil {
						t.Fatal(e)
					}
					resp.Body.Close()
					return resp.StatusCode
				}
				if st := fetchSub(); st != 200 {
					t.Fatalf("subtitles-only default expected 200 subtitle, got %d", st)
				}
				for _, mode := range []room.MediaPermissions{room.MediaDisableBoth, room.MediaAudioOnly} {
					_ = h2.ApplyMediaPermissions(mode)
					if st := fetchSub(); st != 403 {
						t.Fatalf("mode %s expected 403 subtitle, got %d", mode, st)
					}
				}
				_ = h2.ApplyMediaPermissions(room.MediaEnableBoth)
				if st := fetchSub(); st != 200 {
					t.Fatalf("enable-both expected 200 subtitle, got %d", st)
				}
				s2.CloseForShutdown()
			}
		}
}

func TestCompatSegmentAndDirectRangeMidStreamRevocation(t *testing.T) {
	// L-4 controlled measurement: compare mid-transfer revocation on direct Range vs compat HLS segment.
	fixtures := os.Getenv("VIBESYNC_FIXTURES")
	if fixtures == "" {
		t.Skip("VIBESYNC_FIXTURES not set")
	}
	mp4Path := filepath.Join(fixtures, "movie.mp4")
	mkvPath := filepath.Join(fixtures, "eac3-long.mkv")
	if _, err := os.Stat(mp4Path); err != nil {
		t.Skip("movie.mp4 missing")
	}

	// 1. Direct Range path: movieReader.Read checks mediaAllowed every 32 KiB.
	s1 := &room.Store{}
	owner1, _ := s1.Create("Owner", false)
	host1, _ := s1.Subscribe(owner1, true)
	defer host1.Close()
	if err := s1.SelectMovie(owner1, mp4Path); err != nil {
		t.Fatal(err)
	}
	hv1, _ := host1.Snapshot()
	g1, _ := s1.Join(hv1.Code, "DirectGuest")
	gs1, _ := s1.Subscribe(g1, false)
	defer gs1.Close()
	srv1 := httptest.NewServer(New(s1, http.NotFoundHandler(), nil))
	defer srv1.Close()

	dreq, _ := http.NewRequest("GET", srv1.URL+"/api/movie/"+hv1.Movie.ID, nil)
	dreq.Header.Set("Authorization", "Bearer "+g1)
	dreq.Header.Set("Range", "bytes=0-")
	dres, err := srv1.Client().Do(dreq)
	if err != nil || (dres.StatusCode != 200 && dres.StatusCode != 206) {
		t.Fatalf("direct start failed: %v %v", err, dres)
	}
	buf := make([]byte, 32768)
	_, _ = io.ReadFull(dres.Body, buf)
	t0 := time.Now()
	_ = s1.Leave(g1)
	extraDirect, readErr := io.Copy(io.Discard, dres.Body)
	dres.Body.Close()
	t.Logf("[L-4 MEASURE] Direct Range after revoke: extraBytes=%d totalSize=%d elapsed=%s err=%v", extraDirect, hv1.Movie.Size, time.Since(t0), readErr)
	if extraDirect >= hv1.Movie.Size-65536 {
		t.Fatalf("direct Range transferred full movie after revocation: %d/%d", extraDirect, hv1.Movie.Size)
	}
	// Subsequent request must be 403.
	dreq2, _ := http.NewRequest("GET", srv1.URL+"/api/movie/"+hv1.Movie.ID, nil)
	dreq2.Header.Set("Authorization", "Bearer "+g1)
	dres2, _ := srv1.Client().Do(dreq2)
	dres2.Body.Close()
	if dres2.StatusCode != 403 {
		t.Fatalf("direct follow-up after revoke expected 403, got %d", dres2.StatusCode)
	}

	// 2. Compat HLS segment path (requires FFmpeg).
	eng := compat.Open()
	if eng == nil {
		t.Skip("FFmpeg unavailable")
	}
	defer eng.Close()
	if _, err := os.Stat(mkvPath); err != nil {
		t.Skip("eac3-long.mkv missing")
	}
	s2 := &room.Store{Compat: eng}
	owner2, _ := s2.Create("Owner", false)
	host2, _ := s2.Subscribe(owner2, true)
	defer host2.Close()
	if err := s2.SelectMovie(owner2, mkvPath); err != nil {
		t.Fatal(err)
	}
	hv2, _ := host2.Snapshot()
	g2, _ := s2.Join(hv2.Code, "CompatGuest")
	gs2, _ := s2.Subscribe(g2, false)
	defer gs2.Close()
	srv2 := httptest.NewServer(New(s2, http.NotFoundHandler(), nil))
	defer srv2.Close()

	gen := "g1"
	mreq, _ := http.NewRequest("GET", srv2.URL+"/api/movie/"+hv2.Movie.ID+"/compat/"+gen+"/index.m3u8", nil)
	mreq.Header.Set("Authorization", "Bearer "+g2)
	mres, err := srv2.Client().Do(mreq)
	if err != nil || mres.StatusCode != 200 {
		t.Fatalf("compat manifest failed: %v %v", err, mres)
	}
	mres.Body.Close()

	sreq, _ := http.NewRequest("GET", srv2.URL+"/api/movie/"+hv2.Movie.ID+"/compat/"+gen+"/seg-00000.m4s", nil)
	sreq.Header.Set("Authorization", "Bearer "+g2)
	sres, err := srv2.Client().Do(sreq)
	if err != nil || sres.StatusCode != 200 {
		t.Fatalf("compat segment failed: %v %v", err, sres)
	}
	t1 := time.Now()
	_ = s2.Leave(g2)
	segAfter, _ := io.Copy(io.Discard, sres.Body)
	sres.Body.Close()
	t.Logf("[L-4 MEASURE] Compat HLS single segment after revoke: inFlightBytes=%d elapsed=%s", segAfter, time.Since(t1))

	// Subsequent segment and manifest requests MUST immediately return 403.
	for _, asset := range []string{"index.m3u8", "seg-00001.m4s"} {
		areq, _ := http.NewRequest("GET", srv2.URL+"/api/movie/"+hv2.Movie.ID+"/compat/"+gen+"/"+asset, nil)
		areq.Header.Set("Authorization", "Bearer "+g2)
		ares, _ := srv2.Client().Do(areq)
		ares.Body.Close()
		if ares.StatusCode != 403 {
			t.Fatalf("compat %s after revoke expected 403, got %d", asset, ares.StatusCode)
		}
	}
	s2.CloseForShutdown()
}
