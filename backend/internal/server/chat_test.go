package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"vibesync/internal/room"
	"vibesync/internal/testmedia"
)

type chatEnvelope struct {
	room.View
	ServerTime   int64              `json:"serverTime"`
	ChatHistory  []room.ChatMessage `json:"chatHistory"`
	ChatMessages []room.ChatMessage `json:"chatMessages"`
	ChatAck      *struct {
		ID       string `json:"id"`
		Accepted bool   `json:"accepted"`
		Error    string `json:"error"`
	} `json:"chatAck"`
}

func TestChatSocketBroadcastForgedIdentityPermissionsAndSlowClient(t *testing.T) {
	s := &room.Store{}
	owner, _ := s.Create("Host", false)
	defer s.Admin(owner, room.Command{Action: "end"})
	moviePath := filepath.Join(t.TempDir(), "movie.mp4")
	if err := os.WriteFile(moviePath, testmedia.MP4("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.SelectMovie(owner, moviePath); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(New(s, http.NotFoundHandler(), nil))
	defer srv.Close()

	connect := func(token string, host bool) *websocket.Conn {
		t.Helper()
		headers := http.Header{"Origin": {srv.URL}}
		if host {
			headers.Set("Cookie", "vs_owner="+owner)
		}
		c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/api/live", headers)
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

	readUntil := func(c *websocket.Conn, match func(chatEnvelope) bool) chatEnvelope {
		t.Helper()
		for {
			var env chatEnvelope
			if err := c.ReadJSON(&env); err != nil {
				t.Fatal(err)
			}
			if match(env) {
				return env
			}
		}
	}

	host := connect("", true)
	initHost := readUntil(host, func(e chatEnvelope) bool { return e.Status == "admitted" && e.Code != "" })
	guestTok, _ := s.Join(initHost.Code, "Guest")
	slowTok, _ := s.Join(initHost.Code, "Slow")

	guest := connect(guestTok, false)
	initGuest := readUntil(guest, func(e chatEnvelope) bool { return e.Status == "admitted" })
	guestID := initGuest.Self

	// Slow client connects and deliberately never reads frames.
	slow := connect(slowTok, false)
	defer slow.Close()

	// Attempt to forge sender identity via unknown field; must be rejected with chatAck.
	if err := guest.WriteJSON(map[string]any{
		"action":   "chat-send",
		"text":     "spoofed",
		"requestId": "forge-1",
		"senderId": "fake-id",
		"name":     "FakeHost",
		"host":     true,
	}); err != nil {
		t.Fatal(err)
	}
	ackEnv := readUntil(guest, func(e chatEnvelope) bool { return e.ChatAck != nil && e.ChatAck.ID == "forge-1" })
	if ackEnv.ChatAck.Accepted {
		t.Fatal("forged chat command was accepted")
	}

	// Send valid chat message from guest; verify server derives identity and broadcasts to host.
	if err := guest.WriteJSON(map[string]any{"action": "chat-send", "text": "hello room", "requestId": "ok-1"}); err != nil {
		t.Fatal(err)
	}
	readUntil(guest, func(e chatEnvelope) bool { return e.ChatAck != nil && e.ChatAck.ID == "ok-1" && e.ChatAck.Accepted })
	gotHost := readUntil(host, func(e chatEnvelope) bool { return len(e.ChatMessages) > 0 })
	msg := gotHost.ChatMessages[0]
	if msg.SenderID != guestID || msg.Name != "Guest" || msg.Host || msg.Text != "hello room" {
		t.Fatalf("unexpected broadcast: %+v", msg)
	}

	// Slow unread client must NOT stall host playback commands or guest updates.
	pos := 42.0
	if err := host.WriteJSON(room.PlaybackCommand{Action: "seek", MovieID: initHost.Movie.ID, Position: &pos}); err != nil {
		t.Fatal(err)
	}
	pbEnv := readUntil(guest, func(e chatEnvelope) bool { return e.Playback != nil && e.Playback.Position == 42 })
	if pbEnv.Playback.Position != 42 {
		t.Fatal("playback did not sync with slow chat client present")
	}

	// Reconnect guest and confirm chatHistory includes the message.
	guest.Close()
	guest2 := connect(guestTok, false)
	histEnv := readUntil(guest2, func(e chatEnvelope) bool { return e.ChatHistory != nil })
	if len(histEnv.ChatHistory) != 1 || histEnv.ChatHistory[0].Text != "hello room" {
		t.Fatalf("unexpected reconnect history: %+v", histEnv.ChatHistory)
	}

	// Disable chat globally from host; guest send rejected with chatAck.
	allowed := false
	if err := host.WriteJSON(map[string]any{"action": "chat-all", "allowed": allowed}); err != nil {
		t.Fatal(err)
	}
	readUntil(guest2, func(e chatEnvelope) bool { return e.Chat != nil && !e.Chat.Enabled })
	if err := guest2.WriteJSON(map[string]any{"action": "chat-send", "text": "blocked", "requestId": "blk-1"}); err != nil {
		t.Fatal(err)
	}
	blkAck := readUntil(guest2, func(e chatEnvelope) bool { return e.ChatAck != nil && e.ChatAck.ID == "blk-1" })
	if blkAck.ChatAck.Accepted {
		t.Fatal("disabled guest message was accepted")
	}

	// Restrict receiving on guest2; host sends secret; guest2 reconnects and receives no history.
	if err := host.WriteJSON(map[string]any{"action": "chat-receive", "id": guestID, "allowed": false}); err != nil {
		t.Fatal(err)
	}
	readUntil(guest2, func(e chatEnvelope) bool { return e.Chat != nil && !e.Chat.CanReceive })
	if err := host.WriteJSON(map[string]any{"action": "chat-send", "text": "restricted-secret", "requestId": "sec-1"}); err != nil {
		t.Fatal(err)
	}
	readUntil(host, func(e chatEnvelope) bool { return e.ChatAck != nil && e.ChatAck.ID == "sec-1" && e.ChatAck.Accepted })

	guest2.Close()
	guest3 := connect(guestTok, false)
	// Confirm status admitted with CanReceive=false and no chatHistory/chatMessages emitted.
	readUntil(guest3, func(e chatEnvelope) bool { return e.Status == "admitted" && e.Chat != nil && !e.Chat.CanReceive })
	guest3.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	var stray chatEnvelope
	if err := guest3.ReadJSON(&stray); err == nil && (len(stray.ChatHistory) > 0 || len(stray.ChatMessages) > 0) {
		t.Fatalf("restricted guest received stray chat frame: %+v", stray)
	}
}
