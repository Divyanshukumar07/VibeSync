package room

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVoiceAuthorizationRoutingAndCleanup(t *testing.T) {
	dir := t.TempDir()
	os.Setenv("XDG_CACHE_HOME", dir)
	defer os.Unsetenv("XDG_CACHE_HOME")

	s := &Store{}
	owner, _ := s.Create("Host", true)
	host, _ := s.Subscribe(owner, true)
	defer host.Close()
	defer s.Admin(owner, Command{Action: "end"})

	code := state(host).Code
	aliceTok, _ := s.Join(code, "Alice")
	bobTok, _ := s.Join(code, "Bob")
	carolTok, _ := s.Join(code, "Carol")
	alice, _ := s.Subscribe(aliceTok, false)
	bob, _ := s.Subscribe(bobTok, false)
	carol, _ := s.Subscribe(carolTok, false)
	defer alice.Close()
	defer bob.Close()
	defer carol.Close()

	// Pending member cannot set mic active or signal.
	if err := alice.SetMicActive(true); !errors.Is(err, ErrDenied) {
		t.Fatalf("pending SetMicActive got %v", err)
	}
	if err := alice.RouteVoiceSignal(state(host).Self, "hangup", "send", nil); !errors.Is(err, ErrDenied) {
		t.Fatalf("pending RouteVoiceSignal got %v", err)
	}

	// Admit all three.
	for _, w := range state(host).Waiting {
		if err := s.Admin(owner, Command{Action: "accept", ID: w.ID}); err != nil {
			t.Fatal(err)
		}
	}
	aliceID := state(alice).Self
	bobID := state(bob).Self

	// Non-host cannot modify voice permissions.
	if err := alice.ApplyVoicePermission("voice-all", "", boolPtr(false)); !errors.Is(err, ErrDenied) {
		t.Fatalf("non-host voice-all got %v", err)
	}
	if err := alice.ApplyVoicePermission("voice-member", bobID, boolPtr(false)); !errors.Is(err, ErrDenied) {
		t.Fatalf("non-host voice-member got %v", err)
	}
	if err := alice.ApplyVoicePermission("voice-receive", bobID, boolPtr(false)); !errors.Is(err, ErrDenied) {
		t.Fatalf("non-host voice-receive got %v", err)
	}

	// Validation: empty data for offer, invalid kind, self-loop, oversized payload.
	if err := alice.SetMicActive(true); err != nil {
		t.Fatal(err)
	}
	if err := alice.RouteVoiceSignal(bobID, "offer", "send", nil); !errors.Is(err, ErrVoiceSignal) {
		t.Fatalf("empty offer got %v", err)
	}
	if err := alice.RouteVoiceSignal(aliceID, "hangup", "send", nil); !errors.Is(err, ErrVoiceSignal) {
		t.Fatalf("self-loop got %v", err)
	}
	if err := alice.RouteVoiceSignal(bobID, "bogus", "send", json.RawMessage(`{}`)); !errors.Is(err, ErrVoiceSignal) {
		t.Fatalf("bogus kind got %v", err)
	}
	oversized := json.RawMessage(`"` + strings.Repeat("x", maxVoiceSignalData+10) + `"`)
	if err := alice.RouteVoiceSignal(bobID, "offer", "send", oversized); !errors.Is(err, ErrVoiceSignal) {
		t.Fatalf("oversized signal got %v", err)
	}

	// Restrict Bob's micSend (listen-only guest): Bob cannot offer, CAN answer Alice's offer!
	if err := host.ApplyVoicePermission("voice-member", bobID, boolPtr(false)); err != nil {
		t.Fatal(err)
	}
	if err := bob.SetMicActive(true); !errors.Is(err, ErrMicDisabled) {
		t.Fatalf("denied bob SetMicActive got %v", err)
	}
	offer := json.RawMessage(`{"type":"offer","sdp":"SECRET_SDP_OFFER"}`)
	if err := alice.RouteVoiceSignal(bobID, "offer", "send", offer); err != nil {
		t.Fatalf("alice->bob offer failed: %v", err)
	}
	select {
	case sig := <-bob.VoiceSignals():
		if sig.From != aliceID || sig.Kind != "offer" || sig.Role != "send" || string(sig.Data) != string(offer) {
			t.Fatalf("unexpected bob signal: %+v", sig)
		}
	default:
		t.Fatal("bob did not receive offer")
	}
	// Carol must NOT receive Alice->Bob point-to-point signal.
	select {
	case sig := <-carol.VoiceSignals():
		t.Fatalf("carol leaked point-to-point signal: %+v", sig)
	default:
	}

	answer := json.RawMessage(`{"type":"answer","sdp":"SECRET_SDP_ANSWER"}`)
	if err := bob.RouteVoiceSignal(aliceID, "answer", "recv", answer); err != nil {
		t.Fatalf("listen-only bob answer failed: %v", err)
	}
	select {
	case sig := <-alice.VoiceSignals():
		if sig.From != bobID || sig.Kind != "answer" || sig.Role != "recv" {
			t.Fatalf("unexpected alice answer: %+v", sig)
		}
	default:
		t.Fatal("alice did not receive bob's answer")
	}

	if err := bob.RouteVoiceSignal(aliceID, "ready", "recv", nil); err != nil {
		t.Fatalf("listener requesting a fresh offer: %v", err)
	}
	select {
	case sig := <-alice.VoiceSignals():
		if sig.From != bobID || sig.Kind != "ready" {
			t.Fatal("wrong listener restart")
		}
	default:
		t.Fatal("missing listener restart")
	}
	// Restrict Bob's micReceive: Alice can no longer send offers or ICE to Bob.
	if err := host.ApplyVoicePermission("voice-receive", bobID, boolPtr(false)); err != nil {
		t.Fatal(err)
	}
	if err := alice.RouteVoiceSignal(bobID, "offer", "send", offer); !errors.Is(err, ErrDenied) {
		t.Fatalf("restricted receiver offer got %v", err)
	}
	if err := bob.RouteVoiceSignal(aliceID, "ready", "recv", nil); !errors.Is(err, ErrDenied) {
		t.Fatalf("restricted listener restart got %v", err)
	}

	// Revoking global mic disables Alice's active mic immediately.
	if err := host.ApplyVoicePermission("voice-all", "", boolPtr(false)); err != nil {
		t.Fatal(err)
	}
	if len(state(host).Voice.Active) != 0 {
		t.Fatalf("active mics not cleared on global disable: %+v", state(host).Voice.Active)
	}

	// Re-enable globally; verify disconnect clears micActive (no auto-reactivate on reconnect).
	if err := host.ApplyVoicePermission("voice-all", "", boolPtr(true)); err != nil {
		t.Fatal(err)
	}
	if err := alice.SetMicActive(true); err != nil {
		t.Fatal(err)
	}
	alice.Close()
	if len(state(host).Voice.Active) != 0 {
		t.Fatalf("active mic not cleared on disconnect: %+v", state(host).Voice.Active)
	}
	alice2, _ := s.Subscribe(aliceTok, false)
	defer alice2.Close()
	if len(state(host).Voice.Active) != 0 {
		t.Fatalf("mic auto-reactivated on reconnect: %+v", state(host).Voice.Active)
	}

	// Rate limit check on signaling.
	hitLimit := false
	for i := 0; i < voiceRateLimit+5; i++ {
		if err := host.RouteVoiceSignal(bobID, "hangup", "send", nil); errors.Is(err, ErrVoiceRate) {
			hitLimit = true
			break
		}
	}
	if !hitLimit {
		t.Fatal("voice signaling rate limit did not trigger")
	}

	// Room closure cleans up state cleanly.
	if err := s.Admin(owner, Command{Action: "end"}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	if s.micDisabled || len(s.subs) != 0 {
		t.Fatalf("room end did not clean voice state: micDisabled=%v subs=%d", s.micDisabled, len(s.subs))
	}
	s.mu.Unlock()

	// Verify no SDP leaked into disk logs.
	if data, err := os.ReadFile(filepath.Join(dir, "VibeSync", "logs", "vibesync.log")); err == nil {
		if strings.Contains(string(data), "SECRET_SDP") {
			t.Fatal("SDP leaked into disk log")
		}
	}
}
