package room

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestPlaybackSynchronization(t *testing.T) {
	s := &Store{}
	owner, _ := s.Create("host", true)
	host, _ := s.Subscribe(owner, true)
	defer host.Close()
	defer s.Admin(owner, Command{Action: "end"})
	path := filepath.Join(t.TempDir(), "movie.mp4")
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.SelectMovie(owner, path); err != nil {
		t.Fatal(err)
	}
	id := state(host).Movie.ID
	token, _ := s.Join(state(host).Code, "guest")
	guest, _ := s.Subscribe(token, false)
	defer guest.Close()
	apply := func(sub *Subscription, action string, position float64) error {
		return sub.ApplyPlayback(PlaybackCommand{Action: action, MovieID: id, Position: &position})
	}
	if state(guest).Playback != nil || apply(guest, "play", 0) == nil {
		t.Fatal("pending access")
	}
	if err := s.Admin(owner, Command{Action: "accept", ID: state(host).Waiting[0].ID}); err != nil {
		t.Fatal(err)
	}
	guestID := state(guest).Self
	if apply(guest, "play", 0) == nil {
		t.Fatal("default grant")
	}
	if err := apply(host, "seek", 10); err != nil {
		t.Fatal(err)
	}
	if err := apply(host, "play", 0); err != nil {
		t.Fatal(err)
	}
	time.Sleep(25 * time.Millisecond)
	if err := apply(host, "pause", 0); err != nil {
		t.Fatal(err)
	}
	p := state(host).Playback
	if p.Playing || p.Position <= 10 {
		t.Fatal(p)
	}
	allow, deny := true, false
	permission := func(sub *Subscription, action, id string, value *bool) error {
		return sub.ApplyPlayback(PlaybackCommand{Action: action, ID: id, Allowed: value})
	}
	if permission(guest, "control-all", "", &allow) == nil {
		t.Fatal("guest escalated")
	}
	if err := permission(host, "control-all", "", &allow); err != nil {
		t.Fatal(err)
	}
	if err := permission(host, "control-member", guestID, &deny); err != nil {
		t.Fatal(err)
	}
	if !state(host).Control.Allowed || state(guest).Control.Allowed || apply(guest, "skip", 2) == nil {
		t.Fatal("override denial")
	}
	if err := permission(host, "control-all", "", &deny); err != nil {
		t.Fatal(err)
	}
	if err := permission(host, "control-member", guestID, &allow); err != nil {
		t.Fatal(err)
	}
	if !state(guest).Control.Allowed {
		t.Fatal("override grant")
	}
	if err := apply(guest, "seek", 20); err != nil {
		t.Fatal(err)
	}
	revision := state(host).Playback.Revision
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := apply(guest, "skip", 1); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	p = state(host).Playback
	if p.Position != 40 || p.Revision != revision+20 {
		t.Fatal(p)
	}
	guest.Close()
	if apply(guest, "play", 0) == nil {
		t.Fatal("closed socket controlled playback")
	}
	reconnected, err := s.Subscribe(token, false)
	if err != nil {
		t.Fatal(err)
	}
	defer reconnected.Close()
	if v := state(reconnected); v.Self != guestID || *v.Playback != *p || !v.Control.Allowed {
		t.Fatal("reconnect changed state")
	}
	if err := s.Admin(owner, Command{Action: "policy", Approval: &deny}); err != nil {
		t.Fatal(err)
	}
	lateToken, _ := s.Join(state(host).Code, "late")
	late, _ := s.Subscribe(lateToken, false)
	defer late.Close()
	if v := state(late); *v.Playback != *p || v.Control.Allowed {
		t.Fatal("late join state")
	}
	if err := permission(host, "control-member", guestID, nil); err != nil {
		t.Fatal(err)
	}
	if apply(reconnected, "pause", 0) == nil {
		t.Fatal("revocation ignored")
	}
	if err := s.SelectMovie(owner, path); err != nil {
		t.Fatal(err)
	}
	if apply(host, "play", 0) == nil || state(host).Playback.Position != 0 {
		t.Fatal("stale movie command")
	}
}
