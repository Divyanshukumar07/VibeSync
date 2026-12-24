package room

import (
	"math"
	"time"
	"vibesync/internal/logs"
)

// Playback is anchored at UpdatedAt (Unix milliseconds). Position is seconds.
// Revisions are assigned under the room lock, including movie replacements.
type Playback struct {
	MovieID   string  `json:"movieId"`
	Playing   bool    `json:"playing"`
	Position  float64 `json:"position"`
	UpdatedAt int64   `json:"updatedAt"`
	Revision  uint64  `json:"revision"`
}

type Control struct {
	Allowed   bool            `json:"allowed"`
	Everyone  bool            `json:"everyone"`
	Overrides map[string]bool `json:"overrides,omitempty"`
}

type PlaybackCommand struct {
	RequestID string   `json:"requestId,omitempty"`
	Action    string   `json:"action"`
	MovieID   string   `json:"movieId,omitempty"`
	Position  *float64 `json:"position,omitempty"`
	ID        string   `json:"id,omitempty"`
	Allowed   *bool    `json:"allowed,omitempty"`
}

func (s *Store) canControl(p *participant) bool {
	if p.Host {
		return true
	}
	if p.control != nil {
		return *p.control
	}
	return s.controlEveryone
}

// ApplyPlayback authenticates against the existing socket subscription. No
// command can select a different actor or supply its own clock or revision.
func (sub *Subscription) ApplyPlayback(c PlaybackCommand) error {
	s, p := sub.store, sub.person
	s.mu.Lock()
	defer s.mu.Unlock()
	if sub.closed || p.status != "admitted" {
		return ErrDenied
	}
	switch c.Action {
	case "control-all":
		if !p.Host {
			return ErrDenied
		}
		if c.Allowed == nil {
			return ErrAction
		}
		s.controlEveryone = *c.Allowed
		s.event(logs.PermissionChanged, "Everyone", "")
	case "control-member":
		if !p.Host {
			return ErrDenied
		}
		for _, other := range s.people {
			if other.ID == c.ID && !other.Host && other.status == "admitted" {
				other.control = nil
				if c.Allowed != nil {
					allowed := *c.Allowed
					other.control = &allowed
				}
				s.event(logs.PermissionChanged, other.Name, other.ID)
				s.notify()
				return nil
			}
		}
		return ErrRequest
	case "play", "pause", "seek", "skip":
		if !s.canControl(p) {
			return ErrDenied
		}
		if s.movie == nil || c.MovieID != s.movie.ID {
			return ErrAction
		}
		next := s.playback
		now := time.Now().UnixMilli()
		if next.Playing {
			next.Position += math.Max(0, float64(now-next.UpdatedAt)/1000)
		}
		switch c.Action {
		case "play":
			next.Playing = true
		case "pause":
			next.Playing = false
		case "seek", "skip":
			if c.Position == nil || math.IsNaN(*c.Position) || math.IsInf(*c.Position, 0) || math.Abs(*c.Position) > 1e9 {
				return ErrAction
			}
			if c.Action == "seek" {
				if *c.Position < 0 {
					return ErrAction
				}
				next.Position = *c.Position
			} else {
				next.Position = math.Max(0, next.Position+*c.Position)
			}
		}
		next.UpdatedAt = now
		next.Revision++
		s.playback = next
		compatSess := s.movie.compat
		movieID := s.movie.ID
		pos := next.Position
		if c.Action == "seek" {
			s.Record(logs.Seek)
		} else if c.Action == "skip" {
			s.Record(logs.Skip)
		}
		if compatSess != nil && (c.Action == "seek" || c.Action == "skip") {
			// Run keyframe lookup outside s.mu so seeks never stall chat, voice, or snapshots.
			s.notify()
			s.mu.Unlock()
			if gen, off, gerr := compatSess.SyncPlayback(pos, false); gerr == nil {
				s.mu.Lock()
				if s.movie != nil && s.movie.ID == movieID && s.movie.compat == compatSess && s.movie.Movie.Compat != nil {
					s.movie.Movie.Compat.Generation = gen
					s.movie.Movie.Compat.Offset = off
					s.notify()
				}
				s.mu.Unlock()
			}
			s.mu.Lock()
			return nil
		}
	case "playback-error":
		s.Record(logs.PlaybackError)
		return nil
	default:
		return ErrAction
	}
	s.notify()
	return nil
}
