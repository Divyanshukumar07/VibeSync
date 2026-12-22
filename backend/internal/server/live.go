package server

import (
	"errors"
	"net/http"
	"reflect"
	"time"

	"github.com/gorilla/websocket"
	"vibesync/internal/room"
)

const (
	timeout   = 5 * time.Second
	heartbeat = 15 * time.Second
)

// The first frame authenticates a viewer without exposing a token in the
// URL. Only the HttpOnly cookie on a loopback connection can select host mode.
func (a api) live(w http.ResponseWriter, r *http.Request) {
	ip := endpoint(r.RemoteAddr)
	if !a.limits.acquire(ip) {
		w.Header().Set("Retry-After", "60")
		fail(w, 429, errors.New("Too many open connections. Close unused VibeSync tabs."))
		return
	}
	defer a.limits.release(ip)
	up := websocket.Upgrader{CheckOrigin: sameOrigin, HandshakeTimeout: timeout}
	conn, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(1024)
	conn.SetReadDeadline(time.Now().Add(timeout))
	var hello struct {
		Token     string
		Host      bool
		Transport string
	}
	if conn.ReadJSON(&hello) != nil {
		return
	}
	if hello.Host {
		hello.Token = owner(r)
	}
	verified := a.desktopVerified != nil && a.desktopVerified(r)
	sub, err := a.rooms.Subscribe(hello.Token, hello.Host, describeDevice(r.UserAgent(), hello.Transport, verified))
	if err != nil {
		conn.SetWriteDeadline(time.Now().Add(timeout))
		_ = conn.WriteJSON(room.View{Status: "expired"})
		return
	}
	defer sub.Close()

	// Read playback commands on the authenticated socket. Snapshots have a
	// single writer, and room mutations are serialized by the store.
	done := make(chan struct{})
	stop := make(chan struct{})
	defer close(stop)
	type acknowledgment struct {
		ID       string `json:"id"`
		Accepted bool   `json:"accepted"`
		Revision uint64 `json:"revision"`
	}
	acks := make(chan acknowledgment, 16)
	refresh := func(string) error { return conn.SetReadDeadline(time.Now().Add(3 * heartbeat)) }
	_ = refresh("")
	conn.SetPongHandler(refresh)
	go func() {
		defer close(done)
		for {
			var command room.PlaybackCommand
			if err := conn.ReadJSON(&command); err != nil {
				return
			}
			accepted := a.limits.allow(ip, "playback", 120, time.Now()) && sub.ApplyPlayback(command) == nil
			if command.RequestID != "" && len(command.RequestID) <= 64 && command.Action == "seek" {
				ack := acknowledgment{ID: command.RequestID, Accepted: accepted}
				if accepted {
					view, _ := sub.Snapshot()
					if view.Playback != nil {
						ack.Revision = view.Playback.Revision
					}
				}
				select {
				case acks <- ack:
				case <-stop:
					return
				}
			}
		}
	}()
	ticker := time.NewTicker(heartbeat)
	defer ticker.Stop()
	var last room.View
	for {
		view, changed := sub.Snapshot()
		// Do not reveal other users' activity to waiting sockets via redundant frames.
		if !reflect.DeepEqual(last, view) {
			conn.SetWriteDeadline(time.Now().Add(timeout))
			// Stamp only emitted admitted snapshots, after comparison. This gives
			// late joiners an estimate of the host clock without periodic traffic.
			message := struct {
				room.View
				ServerTime int64 `json:"serverTime,omitempty"`
			}{View: view}
			if view.Status == "admitted" {
				message.ServerTime = time.Now().UnixMilli()
			}
			if conn.WriteJSON(message) != nil {
				return
			}
			last = view
		}
		if view.Status != "pending" && view.Status != "admitted" {
			return
		}
		select {
		case <-done:
			return
		case <-changed:
		case ack := <-acks:
			conn.SetWriteDeadline(time.Now().Add(timeout))
			if conn.WriteJSON(struct {
				Ack acknowledgment `json:"ack"`
			}{ack}) != nil {
				return
			}
		case <-ticker.C:
			if conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(timeout)) != nil {
				return
			}
		}
	}
}

// A single bounded response verifies the WebSocket path without authenticating
// a participant, subscribing to room events or accepting arbitrary messages.
func (a api) probe(w http.ResponseWriter, r *http.Request) {
	ip := endpoint(r.RemoteAddr)
	if !a.limits.acquire(ip) {
		fail(w, 429, errors.New("Too many open connections."))
		return
	}
	defer a.limits.release(ip)
	up := websocket.Upgrader{CheckOrigin: sameOrigin, HandshakeTimeout: timeout}
	c, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer c.Close()
	c.SetWriteDeadline(time.Now().Add(timeout))
	_ = c.WriteJSON(map[string]string{"status": "ok", "transport": "websocket"})
	_ = c.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(timeout))
}
