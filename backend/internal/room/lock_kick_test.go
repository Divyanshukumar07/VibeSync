package room

import (
	"encoding/json"
	"testing"
)

func TestRoomLockBlocksNewJoinsAndPreservesMembers(t *testing.T) {
	s, owner, host, code := create(t, false)
	g1Tok, g1 := join(t, s, code)

	// Guest cannot lock/unlock room.
	lockOn := true
	if err := s.Admin(g1Tok, Command{Action: "lock", Locked: &lockOn}); err != ErrDenied {
		t.Fatalf("guest lock expected ErrDenied, got %v", err)
	}
	if err := s.Admin(owner, Command{Action: "lock"}); err != ErrAction {
		t.Fatalf("missing locked flag expected ErrAction, got %v", err)
	}

	// Host locks room; existing guest remains admitted and host sees locked=true.
	if err := s.Admin(owner, Command{Action: "lock", Locked: &lockOn}); err != nil {
		t.Fatalf("host lock failed: %v", err)
	}
	if !state(host).Locked {
		t.Fatal("expected host view locked=true")
	}
	if state(g1).Status != "admitted" || len(state(host).Members) != 2 {
		t.Fatalf("locking disrupted existing guest: host=%+v g1=%+v", state(host), state(g1))
	}
	// Guest view must not leak host-only lock flag.
	if state(g1).Locked {
		t.Fatal("guest view leaked host-only locked field")
	}
	// New joins are rejected while locked (even with valid room code).
	if _, err := s.Join(code, "LateGuest"); err != ErrLocked {
		t.Fatalf("expected ErrLocked while locked, got %v", err)
	}
	// Invalid code still returns ErrCode so room lock doesn't bypass code check.
	if _, err := s.Join("BADCODE1", "LateGuest"); err != ErrCode {
		t.Fatalf("expected ErrCode for wrong code, got %v", err)
	}

	// Host unlocks room; new join succeeds again.
	lockOff := false
	if err := s.Admin(owner, Command{Action: "lock", Locked: &lockOff}); err != nil {
		t.Fatalf("host unlock failed: %v", err)
	}
	if state(host).Locked {
		t.Fatal("expected host view locked=false after unlock")
	}
	_, g2 := join(t, s, code)
	if state(g2).Status != "admitted" || len(state(host).Members) != 3 {
		t.Fatalf("join after unlock failed: members=%d", len(state(host).Members))
	}

	// Ending a locked room resets locked state for future rooms.
	if err := s.Admin(owner, Command{Action: "lock", Locked: &lockOn}); err != nil {
		t.Fatal(err)
	}
	if err := s.Admin(owner, Command{Action: "end"}); err != nil {
		t.Fatal(err)
	}
	owner2, err := s.Create("Host2", false)
	if err != nil {
		t.Fatal(err)
	}
	h2 := open(t, s, owner2, true)
	if state(h2).Locked {
		t.Fatal("new room inherited stale locked=true")
	}
}

func TestKickRevokesMemberAcrossAllChannels(t *testing.T) {
	s, owner, host, code := create(t, false)
	g1Tok, g1 := join(t, s, code)
	_, g2 := join(t, s, code)
	hostID := state(host).Self
	g1ID := state(g1).Self
	g2ID := state(g2).Self

	// Guest cannot kick anyone (host or peer).
	if err := s.Admin(g1Tok, Command{Action: "kick", ID: g2ID}); err != ErrDenied {
		t.Fatalf("guest kick expected ErrDenied, got %v", err)
	}
	// Host cannot kick self.
	if err := s.Admin(owner, Command{Action: "kick", ID: hostID}); err != ErrRequest {
		t.Fatalf("kick host expected ErrRequest, got %v", err)
	}
	// Mark voice/camera active on g1 so kick clears them.
	if err := g1.SetMicActive(true); err != nil {
		t.Fatalf("SetMicActive failed: %v", err)
	}
	if err := g1.SetCameraActive(true); err != nil {
		t.Fatalf("SetCameraActive failed: %v", err)
	}

	// Kick g1; g2 and host remain unaffected.
	if err := s.Admin(owner, Command{Action: "kick", ID: g1ID}); err != nil {
		t.Fatalf("host kick failed: %v", err)
	}
	kickedRaw, _ := json.Marshal(state(g1))
	if string(kickedRaw) != `{"status":"kicked"}` {
		t.Fatalf("kicked view leaked fields: %s", string(kickedRaw))
	}
	if len(state(host).Members) != 2 || state(g2).Status != "admitted" {
		t.Fatalf("kick affected wrong members: host=%+v g2=%+v", state(host).Members, state(g2).Status)
	}
	if v := state(host); len(v.Voice.Active) != 0 || len(v.Camera.Active) != 0 {
		t.Fatalf("kicked member stayed active in voice/camera: voice=%v cam=%v", v.Voice.Active, v.Camera.Active)
	}

	// Every protected operation with the kicked credential or subscription fails closed.
	if _, err := s.Subscribe(g1Tok, false); err != ErrDenied {
		t.Fatalf("kicked token re-subscribed: %v", err)
	}
	if s.MediaAllowed(g1Tok) || s.MediaIdentity(g1Tok) != "" {
		t.Fatal("kicked token retained media access")
	}
	if _, _, err := s.OpenMovie(g1Tok, "any"); err != ErrDenied {
		t.Fatalf("kicked token opened movie: %v", err)
	}
	if _, err := g1.SendChat("still here?"); err != ErrDenied {
		t.Fatalf("kicked subscription sent chat: %v", err)
	}
	if err := g1.RouteVoiceSignal(g2ID, "offer", "send", json.RawMessage(`{"type":"offer","sdp":"v=0"}`)); err != ErrDenied {
		t.Fatalf("kicked subscription routed voice signal: %v", err)
	}
	if err := g1.RouteCameraSignal(g2ID, "offer", "send", json.RawMessage(`{"type":"offer","sdp":"v=0"}`)); err != ErrDenied {
		t.Fatalf("kicked subscription routed camera signal: %v", err)
	}
	if err := s.Admin(owner, Command{Action: "kick", ID: g1ID}); err != ErrRequest {
		t.Fatalf("double kick expected ErrRequest, got %v", err)
	}
}
