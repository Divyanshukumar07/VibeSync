package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"time"

	"github.com/gorilla/websocket"
	"vibesync/internal/helper"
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

	// Read playback, chat, and voice signaling commands on the authenticated socket.
	// Snapshots, chat, and point-to-point signaling share one non-blocking writer loop.
	conn.SetReadLimit(16384)
	done := make(chan struct{})
	stop := make(chan struct{})
	defer close(stop)
	type acknowledgment struct {
		ID       string `json:"id"`
		Accepted bool   `json:"accepted"`
		Revision uint64 `json:"revision"`
	}
	type chatAcknowledgment struct {
		ID       string `json:"id"`
		Accepted bool   `json:"accepted"`
		Error    string `json:"error,omitempty"`
	}
	type voiceAcknowledgment struct {
		ID       string `json:"id"`
		Accepted bool   `json:"accepted"`
		Error    string `json:"error,omitempty"`
	}
	type cameraAcknowledgment struct {
		ID       string `json:"id"`
		Accepted bool   `json:"accepted"`
		Error    string `json:"error,omitempty"`
	}
	type systemBAcknowledgment struct {
		ID       string `json:"id"`
		Accepted bool   `json:"accepted"`
		Error    string `json:"error,omitempty"`
	}
	type socketCommand struct {
		RequestID  string                    `json:"requestId,omitempty"`
		Action     string                    `json:"action"`
		MovieID    string                    `json:"movieId,omitempty"`
		Position   *float64                  `json:"position,omitempty"`
		ID         string                    `json:"id,omitempty"`
		Allowed    *bool                     `json:"allowed,omitempty"`
		Enabled    *bool                     `json:"enabled,omitempty"`
		Accept     *bool                     `json:"accept,omitempty"`
		TaskID     string                    `json:"taskId,omitempty"`
		Scope      string                    `json:"scope,omitempty"`
		Scopes     []string                  `json:"scopes,omitempty"`
		Commitment *helper.SystemBCommitment `json:"commitment,omitempty"`
		Weights    map[string]float64        `json:"weights,omitempty"`
		Weight     *float64                  `json:"weight,omitempty"`
		Text       string                    `json:"text,omitempty"`
		Active     *bool                     `json:"active,omitempty"`
		To         string                    `json:"to,omitempty"`
		Kind       string                    `json:"kind,omitempty"`
		Role       string                    `json:"role,omitempty"`
		Mode       string                    `json:"mode,omitempty"`
		Data       json.RawMessage           `json:"data,omitempty"`
	}
	acks := make(chan acknowledgment, 16)
	clocks := make(chan string, 1)
	chatAcks := make(chan chatAcknowledgment, 16)
	voiceAcks := make(chan voiceAcknowledgment, 16)
	cameraAcks := make(chan cameraAcknowledgment, 16)
	systemBAcks := make(chan systemBAcknowledgment, 16)
	refresh := func(string) error { return conn.SetReadDeadline(time.Now().Add(3 * heartbeat)) }
	_ = refresh("")
	conn.SetPongHandler(refresh)
	go func() {
		defer close(done)
		for {
			kind, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if kind != websocket.TextMessage {
				return
			}
			var cmd socketCommand
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&cmd); err != nil || dec.Decode(new(any)) != io.EOF {
				if cmd.Action == "chat-send" && cmd.RequestID != "" && len(cmd.RequestID) <= 64 {
					select {
					case chatAcks <- chatAcknowledgment{ID: cmd.RequestID, Accepted: false, Error: "Invalid chat message."}:
					case <-stop:
						return
					default:
					}
				}
				continue
			}
			switch cmd.Action {
			case "clock":
				if len(cmd.RequestID) > 0 && len(cmd.RequestID) <= 32 && a.limits.allow(ip, "clock", 240, time.Now()) {
					select {
					case clocks <- cmd.RequestID:
					default:
					}
				}
			case "chat-send":
				ack := chatAcknowledgment{ID: cmd.RequestID}
				if !a.limits.allow(ip, "chat", 60, time.Now()) {
					ack.Error = room.ErrChatRate.Error()
				} else if msg, err := sub.SendChat(cmd.Text); err != nil {
					ack.Error = err.Error()
				} else {
					ack.Accepted = true
					a.rooms.DispatchChatRelayAsync(msg)
				}
				if cmd.RequestID != "" && len(cmd.RequestID) <= 64 {
					select {
					case chatAcks <- ack:
					case <-stop:
						return
					default:
					}
				}
			case "chat-all", "chat-member", "chat-receive":
				// Check host ownership before charging the per-IP host quota (L-3).
				if !sub.IsHost() {
					continue
				}
				_ = a.limits.allow(ip, "chat-perm", 120, time.Now()) && sub.ApplyChatPermission(cmd.Action, cmd.ID, cmd.Allowed) == nil
			case "voice-all", "voice-member", "voice-receive":
				if !sub.IsHost() {
					continue
				}
				_ = a.limits.allow(ip, "voice-perm", 120, time.Now()) && sub.ApplyVoicePermission(cmd.Action, cmd.ID, cmd.Allowed) == nil
			case "camera-all", "camera-member", "camera-receive":
				if !sub.IsHost() {
					continue
				}
				_ = a.limits.allow(ip, "camera-perm", 120, time.Now()) && sub.ApplyCameraPermission(cmd.Action, cmd.ID, cmd.Allowed) == nil
			case "default-audio":
				if sub.IsHost() && a.limits.allow(ip, "default-audio", 120, time.Now()) {
					_ = sub.ApplyDefaultAudio(cmd.MovieID, cmd.ID)
				}
			case "media-mode":
				if !sub.IsHost() {
					continue
				}
				_ = a.limits.allow(ip, "media-perm", 120, time.Now()) && sub.ApplyMediaPermissions(room.MediaPermissions(cmd.Mode)) == nil
			case "system-a":
				if !sub.IsHost() {
					continue
				}
				_ = a.limits.allow(ip, "system-a-perm", 120, time.Now()) && sub.ApplySystemA(cmd.Enabled) == nil
			case "systemb-propose", "systemb-cancel", "systemb-distribute", "systemb-adjust":
				if !sub.IsHost() {
					continue
				}
				ack := systemBAcknowledgment{ID: cmd.RequestID}
				if !a.limits.allow(ip, "systemb-perm", 120, time.Now()) {
					ack.Error = room.ErrChatRate.Error()
				} else {
					var berr error
					switch cmd.Action {
					case "systemb-propose":
						if cmd.Commitment == nil {
							berr = room.ErrAction
						} else {
							scopes := make([]helper.ServiceScope, len(cmd.Scopes))
							for i, sc := range cmd.Scopes {
								scopes[i] = helper.ServiceScope(sc)
							}
							_, berr = sub.ProposeSystemB(cmd.ID, scopes, *cmd.Commitment)
						}
					case "systemb-cancel":
						_, berr = sub.CancelSystemB(cmd.TaskID)
					case "systemb-distribute":
						if len(cmd.Weights) > helper.MaxSystemBTasks {
							berr = room.ErrAction
						} else {
							_, berr = sub.DistributeSystemB(helper.ServiceScope(cmd.Scope), helper.DistributionMode(cmd.Mode), cmd.Weights)
						}
					case "systemb-adjust":
						var scopes []helper.ServiceScope
						if len(cmd.Scopes) > 0 {
							scopes = make([]helper.ServiceScope, len(cmd.Scopes))
							for i, sc := range cmd.Scopes {
								scopes[i] = helper.ServiceScope(sc)
							}
						}
						_, berr = sub.AdjustSystemB(cmd.TaskID, scopes, cmd.Commitment, cmd.Weight)
					}
					if berr != nil {
						ack.Error = berr.Error()
					} else {
						ack.Accepted = true
					}
				}
				if cmd.RequestID != "" && len(cmd.RequestID) <= 64 {
					select {
					case systemBAcks <- ack:
					case <-stop:
						return
					default:
					}
				}
			case "systemb-respond", "systemb-withdraw":
				ack := systemBAcknowledgment{ID: cmd.RequestID}
				if !a.limits.allow(ip, "systemb-actor", 60, time.Now()) {
					ack.Error = room.ErrChatRate.Error()
				} else {
					var berr error
					if cmd.Action == "systemb-respond" {
						if cmd.Accept == nil {
							berr = room.ErrAction
						} else {
							_, berr = sub.RespondSystemB(cmd.TaskID, *cmd.Accept)
						}
					} else {
						_, berr = sub.WithdrawSystemB(cmd.TaskID)
					}
					if berr != nil {
						ack.Error = berr.Error()
					} else {
						ack.Accepted = true
					}
				}
				if cmd.RequestID != "" && len(cmd.RequestID) <= 64 {
					select {
					case systemBAcks <- ack:
					case <-stop:
						return
					default:
					}
				}
			case "voice-state":
				ack := voiceAcknowledgment{ID: cmd.RequestID}
				if cmd.Active == nil {
					ack.Error = room.ErrAction.Error()
				} else if !a.limits.allow(ip, "voice-state", 60, time.Now()) {
					ack.Error = room.ErrVoiceRate.Error()
				} else if err := sub.SetMicActive(*cmd.Active); err != nil {
					ack.Error = err.Error()
				} else {
					ack.Accepted = true
				}
				if cmd.RequestID != "" && len(cmd.RequestID) <= 64 {
					select {
					case voiceAcks <- ack:
					case <-stop:
						return
					default:
					}
				}
			case "voice-signal":
				ack := voiceAcknowledgment{ID: cmd.RequestID}
				if !a.limits.allow(ip, "voice-signal", 600, time.Now()) {
					ack.Error = room.ErrVoiceRate.Error()
				} else if err := sub.RouteVoiceSignal(cmd.To, cmd.Kind, cmd.Role, cmd.Data); err != nil {
					ack.Error = err.Error()
				} else {
					ack.Accepted = true
				}
				if !ack.Accepted && cmd.RequestID != "" && len(cmd.RequestID) <= 64 {
					select {
					case voiceAcks <- ack:
					case <-stop:
						return
					default:
					}
				}
			case "camera-state":
				ack := cameraAcknowledgment{ID: cmd.RequestID}
				if cmd.Active == nil {
					ack.Error = room.ErrAction.Error()
				} else if !a.limits.allow(ip, "camera-state", 60, time.Now()) {
					ack.Error = room.ErrCameraRate.Error()
				} else if err := sub.SetCameraActive(*cmd.Active); err != nil {
					ack.Error = err.Error()
				} else {
					ack.Accepted = true
				}
				if cmd.RequestID != "" && len(cmd.RequestID) <= 64 {
					select {
					case cameraAcks <- ack:
					case <-stop:
						return
					default:
					}
				}
			case "camera-signal":
				ack := cameraAcknowledgment{ID: cmd.RequestID}
				if !a.limits.allow(ip, "camera-signal", 600, time.Now()) {
					ack.Error = room.ErrCameraRate.Error()
				} else if err := sub.RouteCameraSignal(cmd.To, cmd.Kind, cmd.Role, cmd.Data); err != nil {
					ack.Error = err.Error()
				} else {
					ack.Accepted = true
				}
				if !ack.Accepted && cmd.RequestID != "" && len(cmd.RequestID) <= 64 {
					select {
					case cameraAcks <- ack:
					case <-stop:
						return
					default:
					}
				}
			default:
				if (cmd.Action == "control-all" || cmd.Action == "control-member") && !sub.IsHost() {
					continue
				}
				if cmd.Action == "playback-error" && (cmd.Text != "" || cmd.Active != nil || cmd.To != "" || cmd.Kind != "" || cmd.Role != "" || cmd.Mode != "" || len(cmd.Data) != 0) {
					continue
				}
				command := room.PlaybackCommand{
					RequestID: cmd.RequestID,
					Action:    cmd.Action,
					MovieID:   cmd.MovieID,
					Position:  cmd.Position,
					ID:        cmd.ID,
					Allowed:   cmd.Allowed,
				}
				var revision uint64
				accepted := a.limits.allow(ip, "playback", 120, time.Now())
				if accepted {
					var applyErr error
					revision, applyErr = sub.ApplyPlaybackRevision(command)
					accepted = applyErr == nil
				}
				if command.RequestID != "" && len(command.RequestID) <= 64 && command.Action == "seek" {
					ack := acknowledgment{ID: command.RequestID, Accepted: accepted, Revision: revision}
					select {
					case acks <- ack:
					case <-stop:
						return
					default:
					}
				}
			}
		}
	}()
	ticker := time.NewTicker(heartbeat)
	defer ticker.Stop()
	var last room.View
	for {
		view, changed := sub.Snapshot()
		// Emit playback and permission snapshots first so sync is never delayed by chat.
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
		if view.Status == "admitted" {
			if msgs, isHistory, ok := sub.DrainChat(); ok {
				conn.SetWriteDeadline(time.Now().Add(timeout))
				var err error
				if isHistory {
					if msgs == nil {
						msgs = []room.ChatMessage{}
					}
					err = conn.WriteJSON(struct {
						ChatHistory []room.ChatMessage `json:"chatHistory"`
					}{msgs})
				} else {
					err = conn.WriteJSON(struct {
						ChatMessages []room.ChatMessage `json:"chatMessages"`
					}{msgs})
				}
				if err != nil {
					return
				}
			}
		}
		select {
		case <-done:
			return
		case <-changed:
		case id := <-clocks:
			if view.Status == "admitted" {
				conn.SetWriteDeadline(time.Now().Add(timeout))
				if conn.WriteJSON(struct {
					Clock      string `json:"clock"`
					ServerTime int64  `json:"serverTime"`
				}{id, time.Now().UnixMilli()}) != nil {
					return
				}
			}
		case ack := <-acks:
			conn.SetWriteDeadline(time.Now().Add(timeout))
			if conn.WriteJSON(struct {
				Ack acknowledgment `json:"ack"`
			}{ack}) != nil {
				return
			}
		case cack := <-chatAcks:
			conn.SetWriteDeadline(time.Now().Add(timeout))
			if conn.WriteJSON(struct {
				ChatAck chatAcknowledgment `json:"chatAck"`
			}{cack}) != nil {
				return
			}
		case vack := <-voiceAcks:
			conn.SetWriteDeadline(time.Now().Add(timeout))
			if conn.WriteJSON(struct {
				VoiceAck voiceAcknowledgment `json:"voiceAck"`
			}{vack}) != nil {
				return
			}
		case vsig := <-sub.VoiceSignals():
			conn.SetWriteDeadline(time.Now().Add(timeout))
			if conn.WriteJSON(struct {
				VoiceSignal room.VoiceSignal `json:"voiceSignal"`
			}{vsig}) != nil {
				return
			}
		case cack := <-cameraAcks:
			conn.SetWriteDeadline(time.Now().Add(timeout))
			if conn.WriteJSON(struct {
				CameraAck cameraAcknowledgment `json:"cameraAck"`
			}{cack}) != nil {
				return
			}
		case csig := <-sub.CameraSignals():
			conn.SetWriteDeadline(time.Now().Add(timeout))
			if conn.WriteJSON(struct {
				CameraSignal room.CameraSignal `json:"cameraSignal"`
			}{csig}) != nil {
				return
			}
		case sback := <-systemBAcks:
			conn.SetWriteDeadline(time.Now().Add(timeout))
			if conn.WriteJSON(struct {
				SystemBAck systemBAcknowledgment `json:"systemBAck"`
			}{sback}) != nil {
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
