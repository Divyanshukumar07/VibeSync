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

func TestPlaybackSocketBroadcast(t *testing.T) {
	s := &room.Store{}
	owner, _ := s.Create("Host", false)
	defer s.Admin(owner, room.Command{Action: "end"})
	file := filepath.Join(t.TempDir(), "movie.mp4")
	if err := os.WriteFile(file, testmedia.MP4("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.SelectMovie(owner, file); err != nil {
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
	type seekAck struct {
		ID       string
		Accepted bool
		Revision uint64
	}
	acknowledgments := make(map[string]seekAck)
	read := func(c *websocket.Conn, match func(room.View) bool) room.View {
		t.Helper()
		for {
			var message struct {
				room.View
				ServerTime int64    `json:"serverTime"`
				Ack        *seekAck `json:"ack"`
			}
			if err := c.ReadJSON(&message); err != nil {
				t.Fatal(err)
			}
			v := message.View
			if message.Ack != nil {
				acknowledgments[message.Ack.ID] = *message.Ack
			}
			if v.Status == "admitted" && (message.ServerTime <= 0 || (v.Playback != nil && message.ServerTime < v.Playback.UpdatedAt)) {
				t.Fatal("missing or invalid server clock sample")
			}
			if match(v) {
				return v
			}
		}
	}
	host := connect("", true)
	initial := read(host, func(v room.View) bool { return v.Playback != nil })
	token, _ := s.Join(initial.Code, "Guest")
	guest := connect(token, false)
	read(guest, func(v room.View) bool { return v.Playback != nil })
	send := func(c *websocket.Conn, command room.PlaybackCommand) {
		t.Helper()
		if err := c.WriteJSON(command); err != nil {
			t.Fatal(err)
		}
	}
	allowed := true
	send(guest, room.PlaybackCommand{Action: "clock", RequestID: "probe"})
	for {
		var frame struct {
			Clock      string
			ServerTime int64
		}
		if err := guest.ReadJSON(&frame); err != nil {
			t.Fatal(err)
		}
		if frame.Clock == "probe" {
			if frame.ServerTime <= 0 || frame.ServerTime > time.Now().UnixMilli() {
				t.Fatal(frame)
			}
			break
		}
	}
	position := 12.0
	send(guest, room.PlaybackCommand{Action: "seek", MovieID: initial.Movie.ID, Position: &position, RequestID: "denied"})
	read(guest, func(room.View) bool { _, ok := acknowledgments["denied"]; return ok })
	if acknowledgments["denied"].Accepted {
		t.Fatal("unauthorized seek acknowledged as accepted")
	}
	send(host, room.PlaybackCommand{Action: "control-all", Allowed: &allowed})
	read(guest, func(v room.View) bool { return v.Control != nil && v.Control.Allowed })
	send(guest, room.PlaybackCommand{Action: "seek", MovieID: initial.Movie.ID, Position: &position, RequestID: "accepted"})
	for _, c := range []*websocket.Conn{host, guest} {
		v := read(c, func(v room.View) bool { return v.Playback != nil && v.Playback.Revision > initial.Playback.Revision })
		if v.Playback.Position != 12 {
			t.Fatal(v.Playback)
		}
	}
	if _, ok := acknowledgments["accepted"]; !ok {
		read(guest, func(room.View) bool { _, ok := acknowledgments["accepted"]; return ok })
	}
	if ack := acknowledgments["accepted"]; !ack.Accepted || ack.Revision != initial.Playback.Revision+1 {
		t.Fatal("wrong seek acknowledgment", ack)
	}
	guest.Close()
	again := connect(token, false)
	v := read(again, func(v room.View) bool { return v.Playback != nil })
	if v.Playback.Position != 12 {
		t.Fatal("lost playback on reconnect")
	}
}
