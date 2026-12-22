package room

import (
	"testing"
	"vibesync/internal/logs"
)

func TestNotificationVisibilityAndHistory(t *testing.T) {
	s := &Store{}
	owner, _ := s.Create("host", true)
	host, _ := s.Subscribe(owner, true, Device{Connection: "Windows app", VerifiedLocal: true})
	defer host.Close()
	defer s.Admin(owner, Command{Action: "end"})
	token, _ := s.Join(state(host).Code, "guest")
	guest, _ := s.Subscribe(token, false, Device{Connection: "Windows app (reported)"})
	if state(guest).Notifications != nil || state(guest).Members != nil {
		t.Fatal("pending notification leak")
	}
	h := state(host)
	if h.Notifications[0].Kind != string(logs.JoinRequested) || h.Waiting[0].Device == nil {
		t.Fatal("host missing request or connection label")
	}
	if err := s.Admin(owner, Command{Action: "accept", ID: h.Waiting[0].ID}); err != nil {
		t.Fatal(err)
	}
	g := state(guest)
	if len(g.Notifications) != 1 || g.Notifications[0].Kind != string(logs.JoinAccepted) || g.Members[0].Device != nil {
		t.Fatal("wrong admitted view", g)
	}
	allowed := true
	if err := host.ApplyPlayback(PlaybackCommand{Action: "control-member", ID: g.Self, Allowed: &allowed}); err != nil {
		t.Fatal(err)
	}
	if state(guest).Notifications[1].Kind != string(logs.PermissionChanged) {
		t.Fatal("permission notification absent")
	}
	guest.Close()
	rejoined, _ := s.Subscribe(token, false)
	defer rejoined.Close()
	if err := s.Leave(token); err != nil {
		t.Fatal(err)
	}
	events := state(host).Notifications
	for i, kind := range []logs.Event{logs.JoinRequested, logs.JoinAccepted, logs.PermissionChanged, logs.Disconnect, logs.Reconnect, logs.Departure} {
		if events[i].Kind != string(kind) || events[i].ID != uint64(i+1) {
			t.Fatal("event history lost or unordered", events)
		}
	}
	for i := 0; i < 60; i++ {
		if err := host.ApplyPlayback(PlaybackCommand{Action: "control-all", Allowed: &allowed}); err != nil {
			t.Fatal(err)
		}
	}
	if len(state(host).Notifications) != 40 {
		t.Fatal("history is not bounded")
	}
}
