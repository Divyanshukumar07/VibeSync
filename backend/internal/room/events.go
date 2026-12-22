package room

import (
	"time"
	"vibesync/internal/logs"
)

type Notification struct {
	ID       uint64 `json:"id"`
	Kind     string `json:"kind"`
	Name     string `json:"name,omitempty"`
	At       int64  `json:"at"`
	audience string // empty: all admitted; host: host only; otherwise host + member ID
}

type Device struct {
	Connection    string `json:"connection"`
	Platform      string `json:"platform"`
	Browser       string `json:"browser,omitempty"`
	VerifiedLocal bool   `json:"verifiedLocal,omitempty"`
}

func (s *Store) Record(event logs.Event) { s.Logger.Record(event) }

// Called with the room lock held. The bounded in-memory event history also
// retains intermediate transitions when presence snapshots coalesce.
func (s *Store) event(kind logs.Event, name, audience string) {
	s.eventID++
	s.events = append(s.events, Notification{ID: s.eventID, Kind: string(kind), Name: name, At: time.Now().UnixMilli(), audience: audience})
	if len(s.events) > 40 {
		s.events = append([]Notification(nil), s.events[len(s.events)-40:]...)
	}
	s.Record(kind)
}
