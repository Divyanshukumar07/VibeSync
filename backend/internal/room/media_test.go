package room

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestMediaPermissionsDefaultTransitionsAndReset(t *testing.T) {
	s := &Store{}
	owner, err := s.Create("Host", true)
	if err != nil {
		t.Fatal(err)
	}
	host, err := s.Subscribe(owner, true)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()

	hv, _ := host.Snapshot()
	if hv.MediaPermissions != MediaSubtitlesOnly {
		t.Fatalf("new room default must be subtitles-only, got %q", hv.MediaPermissions)
	}
	data, _ := json.Marshal(hv)
	if !json.Valid(data) || string(hv.MediaPermissions) != "subtitles-only" {
		t.Fatalf("unexpected serialization: %s", data)
	}

	// Pending guest must NOT receive mediaPermissions before approval.
	pendingTok, _ := s.Join(hv.Code, "Pending")
	pendingSub, _ := s.Subscribe(pendingTok, false)
	defer pendingSub.Close()
	pv, _ := pendingSub.Snapshot()
	if pv.MediaPermissions != "" {
		t.Fatalf("pending snapshot leaked mediaPermissions: %q", pv.MediaPermissions)
	}

	// Rejected guest cannot mutate mediaPermissions.
	rejTok, _ := s.Join(hv.Code, "Rejected")
	rejSub, _ := s.Subscribe(rejTok, false)
	defer rejSub.Close()
	hv, _ = host.Snapshot()
	var rejID, pendID string
	for _, w := range hv.Waiting {
		if w.Name == "Rejected" {
			rejID = w.ID
		}
		if w.Name == "Pending" {
			pendID = w.ID
		}
	}
	_ = s.Admin(owner, Command{Action: "reject", ID: rejID})
	if err := rejSub.ApplyMediaPermissions(MediaDisableBoth); !errors.Is(err, ErrDenied) {
		t.Fatalf("rejected guest changed policy: %v", err)
	}
	if err := pendingSub.ApplyMediaPermissions(MediaDisableBoth); !errors.Is(err, ErrDenied) {
		t.Fatalf("pending guest changed policy: %v", err)
	}

	// Approve guest and confirm non-host denial + invalid enum rejection.
	_ = s.Admin(owner, Command{Action: "accept", ID: pendID})
	if err := pendingSub.ApplyMediaPermissions(MediaDisableBoth); !errors.Is(err, ErrDenied) {
		t.Fatalf("approved guest changed policy: %v", err)
	}
	if err := s.Admin(pendingTok, Command{Action: "media-mode", Mode: MediaDisableBoth}); !errors.Is(err, ErrDenied) {
		t.Fatalf("approved guest used admin media-mode: %v", err)
	}
	for _, bad := range []MediaPermissions{"", "invalid", "all", "none", "SUBTITLES-ONLY"} {
		if err := host.ApplyMediaPermissions(bad); !errors.Is(err, ErrAction) {
			t.Fatalf("invalid mode %q accepted: %v", bad, err)
		}
	}

	// Valid host changes across all 4 modes must NOT touch playback revision or state.
	revBefore := s.playback.Revision
	for _, mode := range []MediaPermissions{MediaDisableBoth, MediaAudioOnly, MediaEnableBoth, MediaSubtitlesOnly} {
		if err := host.ApplyMediaPermissions(mode); err != nil {
			t.Fatalf("host failed to set %q: %v", mode, err)
		}
		gv, _ := pendingSub.Snapshot()
		if gv.MediaPermissions != mode {
			t.Fatalf("guest did not observe %q, got %q", mode, gv.MediaPermissions)
		}
		if s.playback.Revision != revBefore {
			t.Fatalf("media-mode altered playback revision: %d -> %d", revBefore, s.playback.Revision)
		}
	}

	// Late joiner receives the active policy immediately on first admitted snapshot.
	_ = host.ApplyMediaPermissions(MediaAudioOnly)
	_ = s.Admin(owner, Command{Action: "policy", Approval: ptrBool(false)})
	lateTok, _ := s.Join(hv.Code, "Late")
	lateSub, _ := s.Subscribe(lateTok, false)
	defer lateSub.Close()
	lv, _ := lateSub.Snapshot()
	if lv.MediaPermissions != MediaAudioOnly {
		t.Fatalf("late joiner got %q, want audio-only", lv.MediaPermissions)
	}

	// Ending room and creating a new one resets policy to default subtitles-only.
	if err := s.Admin(owner, Command{Action: "end"}); err != nil {
		t.Fatal(err)
	}
	owner2, _ := s.Create("Host2", false)
	host2, _ := s.Subscribe(owner2, true)
	defer host2.Close()
	hv2, _ := host2.Snapshot()
	if hv2.MediaPermissions != MediaSubtitlesOnly {
		t.Fatalf("new room did not reset to subtitles-only, got %q", hv2.MediaPermissions)
	}

	// OpenSubtitle must deny when subtitles are disabled.
	_ = host2.ApplyMediaPermissions(MediaDisableBoth)
	if _, err := s.OpenSubtitle(context.Background(), owner2, "nonexistent", 0); !errors.Is(err, ErrDenied) {
		t.Fatalf("OpenSubtitle expected ErrDenied under disable-both, got %v", err)
	}
}

func ptrBool(v bool) *bool { return &v }
