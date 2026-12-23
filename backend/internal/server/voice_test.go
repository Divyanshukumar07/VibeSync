package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"vibesync/internal/room"
)

type voiceEnvelope struct {
	room.View
	VoiceSignal *room.VoiceSignal `json:"voiceSignal"`
	VoiceAck    *struct {
		ID       string `json:"id"`
		Accepted bool   `json:"accepted"`
		Error    string `json:"error"`
	} `json:"voiceAck"`
}

func TestVoiceSocketSignalingIsolationAndRevocation(t *testing.T) {
	s := &room.Store{}
	owner, _ := s.Create("Host", false)
	defer s.Admin(owner, room.Command{Action: "end"})
	srv := httptest.NewServer(New(s, http.NotFoundHandler(), nil))
	defer srv.Close()

	dial := func(token string, host bool) *websocket.Conn {
		t.Helper()
		h := http.Header{"Origin": {srv.URL}}
		if host {
			h.Set("Cookie", "vs_owner="+owner)
		}
		c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/api/live", h)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		if err = c.WriteJSON(map[string]any{"host": host, "token": token}); err != nil {
			t.Fatal(err)
		}
		return c
	}
	readUntil := func(c *websocket.Conn, match func(voiceEnvelope) bool) voiceEnvelope {
		t.Helper()
		for {
			var env voiceEnvelope
			if err := c.ReadJSON(&env); err != nil {
				t.Fatal(err)
			}
			if match(env) {
				return env
			}
		}
	}

	host := dial("", true)
	hInit := readUntil(host, func(e voiceEnvelope) bool { return e.Status == "admitted" && e.Code != "" })
	g1Tok, _ := s.Join(hInit.Code, "Alice")
	g2Tok, _ := s.Join(hInit.Code, "Bob")
	alice := dial(g1Tok, false)
	bob := dial(g2Tok, false)
	aInit := readUntil(alice, func(e voiceEnvelope) bool { return e.Status == "admitted" })
	bInit := readUntil(bob, func(e voiceEnvelope) bool { return e.Status == "admitted" })

	// Forged 'from' field must be rejected by strict decoding.
	if err := alice.WriteJSON(map[string]any{
		"action":    "voice-signal",
		"from":      hInit.Self,
		"to":        bInit.Self,
		"kind":      "hangup",
		"requestId": "spoof-v",
	}); err != nil {
		t.Fatal(err)
	}
	// Verify valid voice-state + offer route strictly from Alice to Bob (not Host).
	if err := alice.WriteJSON(map[string]any{"action": "voice-state", "active": true, "requestId": "vs-1"}); err != nil {
		t.Fatal(err)
	}
	readUntil(alice, func(e voiceEnvelope) bool { return e.VoiceAck != nil && e.VoiceAck.ID == "vs-1" && e.VoiceAck.Accepted })
	if err := alice.WriteJSON(map[string]any{
		"action": "voice-signal",
		"to":     bInit.Self,
		"kind":   "offer",
		"role":   "send",
		"data":   map[string]string{"type": "offer", "sdp": "v=0"},
	}); err != nil {
		t.Fatal(err)
	}
	sigEnv := readUntil(bob, func(e voiceEnvelope) bool { return e.VoiceSignal != nil })
	if sigEnv.VoiceSignal.From != aInit.Self || sigEnv.VoiceSignal.Kind != "offer" || sigEnv.VoiceSignal.Role != "send" {
		t.Fatalf("unexpected voice signal: %+v", sigEnv.VoiceSignal)
	}
	host.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	var stray voiceEnvelope
	if err := host.ReadJSON(&stray); err == nil && stray.VoiceSignal != nil {
		t.Fatalf("host received private point-to-point signal: %+v", stray.VoiceSignal)
	}

	// Host disables Alice's mic -> Alice sees CanSend=false and active cleared.
	if err := host.WriteJSON(map[string]any{"action": "voice-member", "id": aInit.Self, "allowed": false}); err != nil {
		t.Fatal(err)
	}
	revoked := readUntil(alice, func(e voiceEnvelope) bool { return e.Voice != nil && !e.Voice.CanSend })
	if len(revoked.Voice.Active) != 0 {
		t.Fatalf("alice remained active after revocation: %+v", revoked.Voice.Active)
	}
}
