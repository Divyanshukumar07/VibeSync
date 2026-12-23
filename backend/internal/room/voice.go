package room

import (
	"encoding/json"
	"errors"
	"slices"
	"time"
	"vibesync/internal/logs"
)

const (
	maxVoiceSignalData = 12 * 1024 // 12 KiB max SDP/ICE JSON payload
	voiceSignalBuffer  = 32
	voiceRateLimit     = 60
	voiceRateWindow    = 3 * time.Second
)

var (
	ErrMicDisabled   = errors.New("Microphone is disabled for your account.")
	ErrVoiceRate     = errors.New("Too many voice signaling messages. Wait a moment.")
	ErrVoiceSignal   = errors.New("Invalid voice signal.")
	ErrVoiceTarget   = errors.New("Target participant unavailable for voice.")
)

// VoiceState is included in room.View; SDP/ICE payloads are routed point-to-point
// on a dedicated bounded queue so playback snapshots and chat remain lightweight.
type VoiceState struct {
	Enabled        bool            `json:"enabled"`
	CanSend        bool            `json:"canSend"`
	CanReceive     bool            `json:"canReceive"`
	Overrides      map[string]bool `json:"overrides,omitempty"`
	ReceiveBlocked map[string]bool `json:"receiveBlocked,omitempty"`
	Active         []string        `json:"active,omitempty"`
}

// VoiceSignal carries a point-to-point WebRTC signaling message.
// From is always derived from the authenticated subscription, never trusted from client input.
type VoiceSignal struct {
	From string          `json:"from"`
	Kind string          `json:"kind"`           // "offer" | "answer" | "ice" | "hangup" | "ready"
	Role string          `json:"role,omitempty"` // "send" (speaker->listener) | "recv" (listener->speaker)
	Data json.RawMessage `json:"data,omitempty"`
}

func (s *Store) canMicSend(p *participant) bool {
	if p.Host {
		return true
	}
	if p.micSend != nil {
		return *p.micSend
	}
	return !s.micDisabled
}

func (s *Store) canMicReceive(p *participant) bool {
	if p.Host {
		return true
	}
	if p.micReceive != nil {
		return *p.micReceive
	}
	return true
}

func (p *participant) allowVoiceRate(now time.Time) bool {
	cutoff := now.Add(-voiceRateWindow)
	keep := p.voiceTimes[:0]
	for _, t := range p.voiceTimes {
		if t.After(cutoff) {
			keep = append(keep, t)
		}
	}
	p.voiceTimes = keep
	if len(p.voiceTimes) >= voiceRateLimit {
		return false
	}
	p.voiceTimes = append(p.voiceTimes, now)
	return true
}

// VoiceSignals returns the non-blocking point-to-point signaling channel for this socket.
func (sub *Subscription) VoiceSignals() <-chan VoiceSignal {
	return sub.voiceSignals
}

// SetMicActive toggles whether this authenticated participant is currently broadcasting audio.
// Microphone hardware capture always remains explicit and client-initiated.
func (sub *Subscription) SetMicActive(active bool) error {
	s, p := sub.store, sub.person
	s.mu.Lock()
	defer s.mu.Unlock()
	if sub.closed || p.status != "admitted" {
		return ErrDenied
	}
	if active && !s.canMicSend(p) {
		return ErrMicDisabled
	}
	if p.micActive == active {
		return nil
	}
	p.micActive = active
	s.notify()
	return nil
}

// ApplyVoicePermission updates global or per-participant microphone permissions.
// Only the authenticated room host may invoke these actions.
func (sub *Subscription) ApplyVoicePermission(action, targetID string, allowed *bool) error {
	s, p := sub.store, sub.person
	s.mu.Lock()
	defer s.mu.Unlock()
	if sub.closed || p.status != "admitted" || !p.Host {
		return ErrDenied
	}
	switch action {
	case "voice-all":
		if allowed == nil {
			return ErrAction
		}
		s.micDisabled = !*allowed
		for _, other := range s.people {
			if !s.canMicSend(other) {
				other.micActive = false
			}
		}
		s.event(logs.PermissionChanged, "Microphone", "")
	case "voice-member":
		found := false
		for _, other := range s.people {
			if other.ID == targetID && !other.Host && other.status == "admitted" {
				other.micSend = nil
				if allowed != nil {
					v := *allowed
					other.micSend = &v
				}
				if !s.canMicSend(other) {
					other.micActive = false
				}
				s.event(logs.PermissionChanged, other.Name, other.ID)
				found = true
				break
			}
		}
		if !found {
			return ErrRequest
		}
	case "voice-receive":
		found := false
		for _, other := range s.people {
			if other.ID == targetID && !other.Host && other.status == "admitted" {
				other.micReceive = nil
				if allowed != nil {
					v := *allowed
					other.micReceive = &v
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

// RouteVoiceSignal delivers a bounded, authorized point-to-point WebRTC signaling frame.
// Signals are never broadcast to the room and never written to disk logs.
func (sub *Subscription) RouteVoiceSignal(to, kind, role string, data json.RawMessage) error {
	s, p := sub.store, sub.person
	s.mu.Lock()
	defer s.mu.Unlock()
	if sub.closed || p.status != "admitted" {
		return ErrDenied
	}
	if to == "" || to == p.ID {
		return ErrVoiceSignal
	}
	switch kind {
	case "offer", "answer", "ice", "hangup":
	case "ready":
		if role != "recv" || len(data) != 0 {
			return ErrVoiceSignal
		}
	default:
		return ErrVoiceSignal
	}
	if role != "" && role != "send" && role != "recv" {
		return ErrVoiceSignal
	}
	if kind != "hangup" && kind != "ready" && len(data) == 0 {
		return ErrVoiceSignal
	}
	if len(data) > maxVoiceSignalData || (len(data) > 0 && !json.Valid(data)) {
		return ErrVoiceSignal
	}
	if !p.allowVoiceRate(time.Now()) {
		return ErrVoiceRate
	}
	var target *participant
	for _, other := range s.people {
		if other.ID == to && other.status == "admitted" && other.connections > 0 {
			target = other
			break
		}
	}
	if target == nil {
		return ErrVoiceTarget
	}
	// Enforce directed speaker->listener authorization:
	// - "offer": sender must be permitted & active; target must be permitted to receive.
	// - "answer"/"ready": listener may answer or request a fresh offer from an active speaker.
	// - "ice": allowed when either directed path is authorized.
	// - "hangup": always allowed between admitted peers so teardown succeeds.
	switch kind {
	case "offer":
		if !s.canMicSend(p) || !p.micActive || !s.canMicReceive(target) {
			return ErrDenied
		}
	case "answer", "ready":
		if !s.canMicReceive(p) || !s.canMicSend(target) || !target.micActive {
			return ErrDenied
		}
	case "ice":
		forwardOK := s.canMicSend(p) && p.micActive && s.canMicReceive(target)
		reverseOK := s.canMicReceive(p) && s.canMicSend(target) && target.micActive
		if !forwardOK && !reverseOK {
			return ErrDenied
		}
	}
	var payload json.RawMessage
	if len(data) > 0 {
		payload = slices.Clone(data)
	}
	sig := VoiceSignal{From: p.ID, Kind: kind, Role: role, Data: payload}
	for _, dst := range s.subs {
		if dst.person == target && !dst.closed {
			select {
			case dst.voiceSignals <- sig:
			default:
				// Drop signal if target queue is full so slow voice clients never block the room.
			}
		}
	}
	return nil
}
