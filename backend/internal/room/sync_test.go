package room

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
	"vibesync/internal/testmedia"
)

func TestMovieStopAndReplacement(t *testing.T) {
	s := &Store{}
	owner, _ := s.Create("host", true)
	host, _ := s.Subscribe(owner, true)
	defer host.Close()
	defer s.Admin(owner, Command{Action: "end"})
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	code := state(host).Code
	guestToken, _ := s.Join(code, "listener")
	guest, _ := s.Subscribe(guestToken, false)
	defer guest.Close()
	check(s.Admin(owner, Command{Action: "accept", ID: state(host).Waiting[0].ID}))
	waiting, _ := s.Join(code, "pending")
	pending, _ := s.Subscribe(waiting, false)
	defer pending.Close()
	yes := true
	check(host.ApplyPlayback(PlaybackCommand{Action: "control-member", ID: state(guest).Self, Allowed: &yes}))
	check(guest.SetMicActive(true))
	_, err := guest.SendChat("before")
	check(err)
	path := filepath.Join(t.TempDir(), "film.mp4")
	check(os.WriteFile(path, testmedia.MP4("movie content"), 0600))
	check(s.SelectMovie(owner, path))
	old := state(host).Movie.ID
	check(guest.ApplyPlayback(PlaybackCommand{Action: "play", MovieID: old}))
	_, oldStream, err := s.OpenMovie(guestToken, old)
	check(err)
	first := state(host)
	// Unsuccessful selection leaves the old stream and playback untouched.
	if s.SelectMovie(owner, path+".mkv") == nil || !reflect.DeepEqual(first, state(host)) {
		t.Fatal("failed selection replaced current movie")
	}
	check(s.SelectMovie(owner, path))
	replacement := state(host)
	id := replacement.Movie.ID
	if old == id || state(guest).Movie.ID != id || replacement.Playback.Playing ||
		replacement.Playback.Position != 0 || replacement.Playback.Revision <= first.Playback.Revision {
		t.Fatal("replacement did not reset playback")
	}
	if _, err = oldStream.Read(make([]byte, 1)); !errors.Is(err, ErrDenied) {
		t.Fatal("old stream survived")
	}
	if guest.ApplyPlayback(PlaybackCommand{Action: "play", MovieID: old}) == nil ||
		s.Admin(owner, Command{Action: "stop-movie", ID: old}) == nil ||
		s.Admin(owner, Command{Action: "stop-movie"}) == nil {
		t.Fatal("accepted stale command")
	}
	stop := Command{Action: "stop-movie", ID: id}
	for _, token := range []string{"", code, guestToken, waiting} {
		if !errors.Is(s.Admin(token, stop), ErrDenied) {
			t.Fatal("unauthorized stop")
		}
	}
	if guest.ApplyPlayback(PlaybackCommand{Action: "stop-movie", MovieID: id}) == nil ||
		!reflect.DeepEqual(replacement, state(host)) {
		t.Fatal("forged command changed the movie")
	}
	check(guest.ApplyPlayback(PlaybackCommand{Action: "play", MovieID: id}))
	_, stream, err := s.OpenMovie(guestToken, id)
	check(err)
	guestBefore, changed := guest.Snapshot()
	hostBefore, hostChanged := host.Snapshot()
	check(s.Admin(owner, stop))
	for _, wake := range []<-chan struct{}{changed, hostChanged} {
		select {
		case <-wake:
		default:
			t.Fatal("missing room broadcast")
		}
	}
	for sub, before := range map[*Subscription]View{host: hostBefore, guest: guestBefore} {
		before.Movie, before.Playback = nil, nil
		if !reflect.DeepEqual(before, state(sub)) {
			t.Fatal("room identity, approvals or permissions changed")
		}
	}
	if s.playback != (Playback{Revision: guestBefore.Playback.Revision + 1}) || state(pending).Status != "pending" {
		t.Fatal("bad stopped state")
	}
	if _, err = stream.Read(make([]byte, 1)); !errors.Is(err, ErrDenied) {
		t.Fatal("stream survived stop")
	}
	if _, _, err = s.OpenMovie(guestToken, id); !errors.Is(err, ErrDenied) {
		t.Fatal("reopened stopped movie")
	}
	_, err = host.SendChat("after")
	check(err)
	if messages, _, _ := guest.DrainChat(); len(messages) != 2 {
		t.Fatal("chat history lost")
	}
	check(guest.RouteVoiceSignal(state(host).Self, "offer", "send", []byte(`{}`)))
	select {
	case <-host.VoiceSignals():
	default:
		t.Fatal("voice signaling interrupted")
	}
	check(s.SelectMovie(owner, path))
	if !state(guest).Control.Allowed || state(guest).Playback.Revision <= guestBefore.Playback.Revision {
		t.Fatal("playback permissions or revision lost")
	}
}

func TestPlaybackSynchronization(t *testing.T) {
	s := &Store{}
	owner, _ := s.Create("host", true)
	host, _ := s.Subscribe(owner, true)
	defer host.Close()
	defer s.Admin(owner, Command{Action: "end"})
	path := filepath.Join(t.TempDir(), "movie.mp4")
	if err := os.WriteFile(path, testmedia.MP4("fixture"), 0600); err != nil {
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
	if apply(guest, "toggle", 0) == nil {
		t.Fatal("toggle bypassed permission")
	}
	s.movie.duration = 19.897
	for i := 0; i < 100; i++ {
		if apply(host, "toggle", 0) != nil || !state(host).Playback.Playing || apply(host, "toggle", 0) != nil || state(host).Playback.Playing {
			t.Fatal("rapid toggle", i)
		}
	}
	if apply(host, "seek", 17) != nil || apply(host, "skip", 5) != nil || state(host).Playback.Position != 19.897 || apply(host, "skip", -5) != nil || math.Abs(state(host).Playback.Position-14.897) > 1e-6 {
		t.Fatal("duration clamp", state(host).Playback)
	}
	s.movie.duration = 0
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
