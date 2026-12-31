package room

import (
	"encoding/json"
	"errors"
	"slices"
	"time"
	"vibesync/internal/logs"
)

const (
	maxCameraSignalData = 16 * 1024 // 16 KiB max SDP/ICE JSON payload
	cameraSignalBuffer  = 32
	cameraRateLimit     = 60
	cameraRateWindow    = 3 * time.Second
)

var (
	ErrCameraDisabled = errors.New("Camera is disabled for your account.")
	ErrCameraRate     = errors.New("Too many camera signaling messages. Wait a moment.")
	ErrCameraSignal   = errors.New("Invalid camera signal.")
	ErrCameraTarget   = errors.New("Target participant unavailable for camera.")
)

// CameraState is included in room.View; SDP/ICE payloads are routed point-to-point
// on a dedicated bounded queue so movie playback snapshots, chat, and voice remain unaffected.
type CameraState struct {
	Enabled        bool            `json:"enabled"`
	CanSend        bool            `json:"canSend"`
	CanReceive     bool            `json:"canReceive"`
	Overrides      map[string]bool `json:"overrides,omitempty"`
	ReceiveBlocked map[string]bool `json:"receiveBlocked,omitempty"`
	Active         []string        `json:"active,omitempty"`
}

// CameraSignal carries a point-to-point WebRTC video signaling message.
// From is always derived from the authenticated subscription, never trusted from client input.
type CameraSignal struct {
	From string          `json:"from"`
	Kind string          `json:"kind"`           // "offer" | "answer" | "ice" | "hangup" | "ready"
	Role string          `json:"role,omitempty"` // "send" (broadcaster->viewer) | "recv" (viewer->broadcaster)
	Data json.RawMessage `json:"data,omitempty"`
}

func (s *Store) canCamSend(p *participant) bool {
	if p.Host {
		return true
	}
	if p.camSend != nil {
		return *p.camSend
	}
	return !s.camDisabled
}

func (s *Store) canCamReceive(p *participant) bool {
	if p.Host {
		return true
	}
	if p.camReceive != nil {
		return *p.camReceive
	}
	return true
}

func (p *participant) allowCameraRate(now time.Time) bool {
	cutoff := now.Add(-cameraRateWindow)
	keep := p.camTimes[:0]
	for _, t := range p.camTimes {
		if t.After(cutoff) {
			keep = append(keep, t)
		}
	}
	p.camTimes = keep
	if len(p.camTimes) >= cameraRateLimit {
		return false
	}
	p.camTimes = append(p.camTimes, now)
	return true
}

// CameraSignals returns the non-blocking point-to-point video signaling channel for this socket.
func (sub *Subscription) CameraSignals() <-chan CameraSignal {
	return sub.cameraSignals
}

// SetCameraActive toggles whether this authenticated participant is explicitly sharing video.
// Camera hardware capture always remains owner-initiated; no peer can remotely activate another camera.
func (sub *Subscription) SetCameraActive(active bool) error {
	s, p := sub.store, sub.person
	s.mu.Lock()
	defer s.mu.Unlock()
	if sub.closed || p.status != "admitted" {
		return ErrDenied
	}
	if active && !s.canCamSend(p) {
		return ErrCameraDisabled
	}
	if p.camActive == active {
		return nil
	}
	p.camActive = active
	s.notify()
	return nil
}

// ApplyCameraPermission updates global or per-participant camera permissions.
// Only the authenticated room host may invoke these actions.
func (sub *Subscription) ApplyCameraPermission(action, targetID string, allowed *bool) error {
	s, p := sub.store, sub.person
	s.mu.Lock()
	defer s.mu.Unlock()
	if sub.closed || p.status != "admitted" || !p.Host {
		return ErrDenied
	}
	switch action {
	case "camera-all":
		if allowed == nil {
			return ErrAction
		}
		s.camDisabled = !*allowed
		for _, other := range s.people {
			if !s.canCamSend(other) {
				other.camActive = false
			}
		}
		s.event(logs.PermissionChanged, "Camera", "")
	case "camera-member":
		found := false
		for _, other := range s.people {
			if other.ID == targetID && !other.Host && other.status == "admitted" {
				other.camSend = nil
				if allowed != nil {
					v := *allowed
					other.camSend = &v
				}
				if !s.canCamSend(other) {
					other.camActive = false
				}
				s.event(logs.PermissionChanged, other.Name, other.ID)
				found = true
				break
			}
		}
		if !found {
			return ErrRequest
		}
	case "camera-receive":
		found := false
		for _, other := range s.people {
			if other.ID == targetID && !other.Host && other.status == "admitted" {
				other.camReceive = nil
				if allowed != nil {
					v := *allowed
					other.camReceive = &v
				}
				s.event(logs.PermissionChanged, other.Name, other.ID)
				found = true
				break
			}
		}
		if !found {
			return ErrRequest
		}
	default:
		return ErrAction
	}
	s.notify()
	return nil
}

// RouteCameraSignal delivers a bounded, authorized point-to-point WebRTC video signaling frame.
// Camera frames never travel through this WebSocket and signaling payloads are never logged.
func (sub *Subscription) RouteCameraSignal(to, kind, role string, data json.RawMessage) error {
	s, p := sub.store, sub.person
	s.mu.Lock()
	defer s.mu.Unlock()
	if sub.closed || p.status != "admitted" {
		return ErrDenied
	}
	if to == "" || to == p.ID {
		return ErrCameraSignal
	}
	switch kind {
	case "offer", "answer", "ice", "hangup":
	case "ready":
		if role != "recv" || len(data) != 0 {
			return ErrCameraSignal
		}
	default:
		return ErrCameraSignal
	}
	if role != "" && role != "send" && role != "recv" {
		return ErrCameraSignal
	}
	if kind != "hangup" && kind != "ready" && len(data) == 0 {
		return ErrCameraSignal
	}
	if len(data) > maxCameraSignalData || (len(data) > 0 && !json.Valid(data)) {
		return ErrCameraSignal
	}
	if !p.allowCameraRate(time.Now()) {
		return ErrCameraRate
	}
	var target *participant
	for _, other := range s.people {
		if other.ID == to && other.status == "admitted" && other.connections > 0 {
			target = other
			break
		}
	}
	if target == nil {
		return ErrCameraTarget
	}
	// Enforce directed broadcaster->viewer authorization:
	// - "offer": sender must be permitted & active; target must be permitted to receive.
	// - "answer"/"ready": viewer may answer or request a fresh offer from an active broadcaster.
	// - "ice": allowed when either directed path is authorized.
	// - "hangup": always allowed between admitted peers so teardown completes.
	switch kind {
	case "offer":
		if !s.canCamSend(p) || !p.camActive || !s.canCamReceive(target) {
			return ErrDenied
		}
	case "answer", "ready":
		if !s.canCamReceive(p) || !s.canCamSend(target) || !target.camActive {
			return ErrDenied
		}
	case "ice":
		forwardOK := s.canCamSend(p) && p.camActive && s.canCamReceive(target)
		reverseOK := s.canCamReceive(p) && s.canCamSend(target) && target.camActive
		if !forwardOK && !reverseOK {
			return ErrDenied
		}
	}
	var payload json.RawMessage
	if len(data) > 0 {
		payload = slices.Clone(data)
	}
	sig := CameraSignal{From: p.ID, Kind: kind, Role: role, Data: payload}
	for _, dst := range s.subs {
		if dst.person == target && !dst.closed {
			select {
			case dst.cameraSignals <- sig:
			default:
				// Drop signal if target queue is full so slow camera clients never stall playback sync.
			}
		}
	}
	return nil
}
