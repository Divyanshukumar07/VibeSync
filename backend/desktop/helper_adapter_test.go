package main

import (
	"testing"

	"vibesync/internal/helper"
	"vibesync/internal/room"
)

func TestDesktopHelperConsentLifecycleAndHonestStatus(t *testing.T) {
	dir := t.TempDir()
	store := NewConsentStore(dir, true, nil)
	rooms := &room.Store{}
	d := newDesktop()
	d.consent = store
	d.rooms = rooms
	d.helperRT = newDesktopHelperRuntime(d, rooms)

	// Unconsented: ineligible, idle, participantCanDisable=false, workersRunning=false.
	st0 := d.helperStatus(rooms)
	if st0.ConsentAccepted || st0.Eligible || st0.WorkersRunning || st0.ParticipantCanDisable {
		t.Fatalf("unexpected unconsented desktop helper status: %+v", st0)
	}

	// Accept portable consent -> eligible when native + host ON + active room, still zero fake workers.
	if _, err := store.Accept(true, SystemAConsentVersion); err != nil {
		t.Fatal(err)
	}
	owner, err := rooms.Create("Host", false)
	if err != nil {
		t.Fatal(err)
	}
	defer rooms.Admin(owner, room.Command{Action: "end"})

	stOff := d.helperStatus(rooms)
	if !stOff.ConsentAccepted || !stOff.Eligible || stOff.Decision.ShouldRun || stOff.Decision.Reason != helper.IdleHostDisabled || stOff.WorkersRunning {
		t.Fatalf("expected host-disabled idle status after consent, got %+v", stOff)
	}

	// Turn host System A ON without a movie -> idle (no-active-movie), workersRunning stays false.
	on := true
	if err := rooms.Admin(owner, room.Command{Action: "system-a", Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	stNoMovie := d.helperStatus(rooms)
	if stNoMovie.Decision.Reason != helper.IdleNoActiveMovie || stNoMovie.WorkersRunning {
		t.Fatalf("expected no-active-movie idle with zero fake workers, got %+v", stNoMovie)
	}

	// Non-blocking exit permanently latches IdleExiting even if helperStatus is polled afterwards.
	d.stopHelperForExit("test-exit")
	if stAfter := d.helperStatus(rooms); stAfter.Decision.ShouldRun || stAfter.Decision.Reason != helper.IdleExiting {
		t.Fatalf("expected IdleExiting to remain latched across helperStatus, got %+v", stAfter)
	}
}
