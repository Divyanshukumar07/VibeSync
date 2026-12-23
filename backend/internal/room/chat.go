package room

import (
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
	"vibesync/internal/logs"
)

const (
	MaxChatHistory    = 100
	MaxChatLength     = 500
	chatRateLimit     = 5
	chatRateWindow    = 3 * time.Second
)

var (
	ErrChatEmpty    = errors.New("Enter a message to send.")
	ErrChatTooLong  = errors.New("Messages must be 500 characters or fewer.")
	ErrChatInvalid  = errors.New("Messages cannot contain control or formatting override characters.")
	ErrChatDisabled = errors.New("Chat sending is disabled for your account.")
	ErrChatRate     = errors.New("Sending too fast. Wait a moment and try again.")
)

type ChatMessage struct {
	ID       uint64 `json:"id"`
	SenderID string `json:"senderId"`
	Name     string `json:"name"`
	Host     bool   `json:"host,omitempty"`
	Text     string `json:"text"`
	At       int64  `json:"at"`
}

// ChatState is included in room.View; message bodies are streamed separately
// so playback snapshots and DeepEqual comparisons remain lightweight.
type ChatState struct {
	Enabled        bool            `json:"enabled"`
	CanSend        bool            `json:"canSend"`
	CanReceive     bool            `json:"canReceive"`
	Overrides      map[string]bool `json:"overrides,omitempty"`
	ReceiveBlocked map[string]bool `json:"receiveBlocked,omitempty"`
}

func (s *Store) canChatSend(p *participant) bool {
	if p.Host {
		return true
	}
	if p.chatSend != nil {
		return *p.chatSend
	}
	return !s.chatDisabled
}

func (s *Store) canChatReceive(p *participant) bool {
	if p.Host {
		return true
	}
	if p.chatReceive != nil {
		return *p.chatReceive
	}
	return true
}

func isDisallowedChatRune(r rune) bool {
	if unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp) {
		return true
	}
	// Reject bidirectional override/isolate controls while keeping emoji ZWJ sequences valid.
	switch r {
	case '\u061c', '\u200e', '\u200f',
		'\u202a', '\u202b', '\u202c', '\u202d', '\u202e',
		'\u2066', '\u2067', '\u2068', '\u2069':
		return true
	}
	return false
}

func validateChatText(raw string) (string, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", ErrChatEmpty
	}
	if utf8.RuneCountInString(text) > MaxChatLength {
		return "", ErrChatTooLong
	}
	if strings.IndexFunc(text, isDisallowedChatRune) >= 0 {
		return "", ErrChatInvalid
	}
	return text, nil
}

// allowChatRate enforces a per-participant sliding window without background goroutines.
// Called with s.mu held.
func (p *participant) allowChatRate(now time.Time) bool {
	cutoff := now.Add(-chatRateWindow)
	keep := p.chatTimes[:0]
	for _, t := range p.chatTimes {
		if t.After(cutoff) {
			keep = append(keep, t)
		}
	}
	p.chatTimes = keep
	if len(p.chatTimes) >= chatRateLimit {
		return false
	}
	p.chatTimes = append(p.chatTimes, now)
	return true
}

// SendChat validates membership, sending permission, length, characters and
// rate limit, and derives sender identity strictly from the authenticated subscription.
// Message content is kept solely in RAM and never written to operational logs.
func (sub *Subscription) SendChat(rawText string) (ChatMessage, error) {
	s, p := sub.store, sub.person
	s.mu.Lock()
	defer s.mu.Unlock()
	if sub.closed || p.status != "admitted" {
		return ChatMessage{}, ErrDenied
	}
	if !s.canChatSend(p) {
		return ChatMessage{}, ErrChatDisabled
	}
	text, err := validateChatText(rawText)
	if err != nil {
		return ChatMessage{}, err
	}
	now := time.Now()
	if !p.allowChatRate(now) {
		return ChatMessage{}, ErrChatRate
	}
	s.chatID++
	msg := ChatMessage{
		ID:       s.chatID,
		SenderID: p.ID,
		Name:     p.Name,
		Host:     p.Host,
		Text:     text,
		At:       now.UnixMilli(),
	}
	s.chat = append(s.chat, msg)
	if len(s.chat) > MaxChatHistory {
		s.chat = append([]ChatMessage(nil), s.chat[len(s.chat)-MaxChatHistory:]...)
	}
	s.notify()
	return msg, nil
}

// ApplyChatPermission updates global or per-participant chat permissions.
// Only the authenticated room host may invoke these actions.
func (sub *Subscription) ApplyChatPermission(action, targetID string, allowed *bool) error {
	s, p := sub.store, sub.person
	s.mu.Lock()
	defer s.mu.Unlock()
	if sub.closed || p.status != "admitted" || !p.Host {
		return ErrDenied
	}
	switch action {
	case "chat-all":
		if allowed == nil {
			return ErrAction
		}
		s.chatDisabled = !*allowed
		s.event(logs.PermissionChanged, "Chat", "")
	case "chat-member":
		found := false
		for _, other := range s.people {
			if other.ID == targetID && !other.Host && other.status == "admitted" {
				other.chatSend = nil
				if allowed != nil {
					v := *allowed
					other.chatSend = &v
				}
				s.event(logs.PermissionChanged, other.Name, other.ID)
				found = true
				break
			}
		}
		if !found {
			return ErrRequest
		}
	case "chat-receive":
		found := false
		for _, other := range s.people {
			if other.ID == targetID && !other.Host && other.status == "admitted" {
				wasBlocked := !s.canChatReceive(other)
				if allowed == nil {
					other.chatReceive = nil
				} else {
					v := *allowed
					other.chatReceive = &v
				}
				nowBlocked := !s.canChatReceive(other)
				// Advance the per-participant floor on both blocking and re-enabling
				// so messages sent before/during a restriction never leak via history or reconnect.
				if nowBlocked || wasBlocked {
					other.chatAllowedFrom = s.chatID + 1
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

// DrainChat returns newly deliverable chat messages for this subscription.
// history is true for the initial admitted snapshot (even if empty).
// When receiving is restricted, the cursor advances without delivering content.
func (sub *Subscription) DrainChat() (messages []ChatMessage, history bool, ok bool) {
	s, p := sub.store, sub.person
	s.mu.Lock()
	defer s.mu.Unlock()
	if sub.closed || p.status != "admitted" {
		return nil, false, false
	}
	if !s.canChatReceive(p) {
		sub.chatInitialized = true
		sub.chatCursor = s.chatID
		return nil, false, false
	}
	if !sub.chatInitialized {
		sub.chatInitialized = true
		sub.chatCursor = s.chatID
		for _, msg := range s.chat {
			if msg.ID >= p.chatAllowedFrom {
				messages = append(messages, msg)
			}
		}
		if len(messages) == 0 {
			return nil, false, false
		}
		return messages, true, true
	}
	if s.chatID <= sub.chatCursor {
		return nil, false, false
	}
	minID := sub.chatCursor + 1
	if p.chatAllowedFrom > minID {
		minID = p.chatAllowedFrom
	}
	for _, msg := range s.chat {
		if msg.ID >= minID {
			messages = append(messages, msg)
		}
	}
	sub.chatCursor = s.chatID
	if len(messages) == 0 {
		return nil, false, false
	}
	return messages, false, true
}
