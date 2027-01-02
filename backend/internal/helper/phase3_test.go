package helper

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"
)

func TestHelperRegistryLifecycleAndRecovery(t *testing.T) {
	reg := NewHelperRegistry()
	base := time.Unix(1700000000, 0)

	// Protocol mismatch flagged explicitly without crashing.
	bad := ClientDescriptor{ID: "h-old", Platform: PlatformWindows, Runtime: RuntimeNative, ProtocolVersion: ProtocolVersion + 1, SystemAConsent: true}
	rec, err := reg.Register(bad, base)
	if err != nil || rec.Health != HealthIncompatible {
		t.Fatalf("expected HealthIncompatible, got %+v err=%v", rec, err)
	}

	// Browser client marked stopped/ineligible.
	br := ClientDescriptor{ID: "h-web", Platform: PlatformWindows, Runtime: RuntimeBrowser, ProtocolVersion: ProtocolVersion, SystemAConsent: true}
	rec, err = reg.Register(br, base)
	if err != nil || rec.Health != HealthStopped {
		t.Fatalf("expected HealthStopped for browser, got %+v err=%v", rec, err)
	}

	// Valid Windows helper: heartbeat miss -> degraded -> lost after grace.
	win := ClientDescriptor{ID: "h-win", Platform: PlatformWindows, Runtime: RuntimeNative, ProtocolVersion: ProtocolVersion, SystemAConsent: true, SystemBConsent: true, ActiveRoom: true, JoinedAsParticipant: true}
	if _, err := reg.Register(win, base); err != nil {
		t.Fatal(err)
	}
	if err := reg.SetActiveWork("h-win", true, true, true, true, "m1"); err != nil {
		t.Fatal(err)
	}
	evs := reg.Sweep(base.Add(11*time.Second), 10*time.Second, 20*time.Second)
	if len(evs) != 1 || evs[0].To != HealthDegraded || evs[0].CaptureTouched {
		t.Fatalf("expected degraded event, got %+v", evs)
	}
	// Recover cleanly on heartbeat during grace.
	if err := reg.Heartbeat("h-win", base.Add(15*time.Second)); err != nil {
		t.Fatal(err)
	}
	// Disconnect + expire grace -> lost and both A & B released.
	if _, err := reg.HandleDisconnect("h-win", base.Add(20*time.Second), 10*time.Second); err != nil {
		t.Fatal(err)
	}
	evs = reg.Sweep(base.Add(31*time.Second), 10*time.Second, 10*time.Second)
	if len(evs) != 1 || evs[0].To != HealthLost || !evs[0].SystemAReleased || !evs[0].SystemBStopped {
		t.Fatalf("expected lost with cleanup, got %+v", evs)
	}

	// Reconnect without valid System B assignment -> viewer only, NO silent resume, NO capture reactivation (FR-052, AC-091).
	_, out, err := reg.HandleReconnect("h-win", win, true, true, false, base.Add(35*time.Second))
	if err != nil || !out.ResumedAsViewer || out.SystemBResumed || out.CaptureReactivated || !out.SystemAEligible {
		t.Fatalf("unexpected reconnect outcome without assignment: %+v err=%v", out, err)
	}
	// Reconnect with both valid consent and assignment -> System B may resume, still no capture reactivation.
	_, out, err = reg.HandleReconnect("h-win", win, false, true, true, base.Add(36*time.Second))
	if err != nil || !out.SystemBResumed || out.SystemAEligible || out.CaptureReactivated {
		t.Fatalf("unexpected reconnect outcome with valid consent+assignment: %+v err=%v", out, err)
	}

	// Browser reconnecting with existing Windows helper ID must be stopped, never marked healthy.
	brRe := win
	brRe.Runtime = RuntimeBrowser
	bRec, bOut, err := reg.HandleReconnect("h-win", brRe, true, true, true, base.Add(37*time.Second))
	if err != nil || bRec.Health != HealthStopped || bOut.SystemAEligible || bOut.SystemBResumed {
		t.Fatalf("browser reconnect must stay stopped & ineligible, got rec=%+v out=%+v err=%v", bRec, bOut, err)
	}

	// Movie transition releases System A without touching System B; room-shutdown clears all.
	_ = reg.SetActiveWork("h-win", true, true, true, true, "m1")
	mEvs := reg.HandleMovieTransition("change-movie", "m2")
	if len(mEvs) != 1 || !mEvs[0].SystemAReleased || mEvs[0].SystemBStopped {
		t.Fatalf("change-movie must release System A only, got %+v", mEvs)
	}
	sEvs := reg.HandleMovieTransition("room-shutdown", "")
	var stoppedWin bool
	for _, ev := range sEvs {
		if ev.HelperID == "h-win" && ev.SystemBStopped {
			stoppedWin = true
		}
	}
	if !stoppedWin || len(reg.Snapshot()) != 0 {
		t.Fatalf("room-shutdown must stop h-win and clear registry, got %+v snap=%+v", sEvs, reg.Snapshot())
	}
}

func TestAuthorityGuardStrictRelayOnly(t *testing.T) {
	sum := HostAuthoritySummary()
	if sum.OwnerAuthority != "go-room-owner" || sum.HelpersCanOwnRoom || sum.HelpersCanChangePolicy || sum.HelpersCanControlMedia {
		t.Fatalf("unexpected authority invariants: %+v", sum)
	}
	for _, okAct := range []string{RelayForwardSegment, RelayForwardAudioSegment, RelayHeartbeat} {
		if err := ValidateRelayAction(HelperRole, okAct); err != nil {
			t.Fatalf("expected relay action %q allowed, got %v", okAct, err)
		}
	}
	for _, denied := range []string{"admit", "reject", "kick", "lock", "policy", "select-movie", "stop-movie", "seek", "play", "pause", "chat-perm", "voice-perm", "camera-perm", "media-mode", "system-a", "end"} {
		if err := ValidateRelayAction(HelperRole, denied); !errors.Is(err, ErrAuthorityViolation) {
			t.Fatalf("expected ErrAuthorityViolation for %q, got %v", denied, err)
		}
	}
	if err := ValidateRelayAction("owner", RelayHeartbeat); !errors.Is(err, ErrRoleForged) {
		t.Fatalf("expected ErrRoleForged for owner role, got %v", err)
	}
}

func TestSystemBCapacityWarningNoAutoEnableNoDoubleCount(t *testing.T) {
	// Sufficient System B capacity -> no warning, no suggestion.
	ok := EvaluateSystemBCapacity(SystemBCapacityInput{DemandMbps: 20, SystemBAcceptedMbps: 25, SystemARemainingMbps: 50, HostSystemAEnabled: false})
	if !ok.Valid || ok.Insufficient || ok.SuggestSystemA || ok.SystemAAutoEnabled || ok.SystemACoveredMbps != 0 {
		t.Fatalf("unexpected sufficient capacity report: %+v", ok)
	}
	// Shortfall with System A OFF -> warns host, suggests System A, NEVER auto-enables.
	short := EvaluateSystemBCapacity(SystemBCapacityInput{DemandMbps: 60, SystemBAcceptedMbps: 20, SystemARemainingMbps: 50, HostSystemAEnabled: false})
	if !short.Insufficient || !short.SuggestSystemA || !short.OfferSystemAToggle || short.SystemAAutoEnabled || short.ShortfallMbps != 40 || short.SystemACoveredMbps != 0 || !short.HonestBufferingNotice {
		t.Fatalf("unexpected shortfall report (host OFF): %+v", short)
	}
	// Shortfall with System A ON -> covers ONLY unmet 40 Mbps (zero double counting!).
	on := EvaluateSystemBCapacity(SystemBCapacityInput{DemandMbps: 60, SystemBAcceptedMbps: 20, SystemARemainingMbps: 50, HostSystemAEnabled: true})
	if on.CoveredBySystemBMbps != 20 || on.SystemACoveredMbps != 40 || on.RemainingUnmetMbps != 0 || on.HonestBufferingNotice || on.SystemAAutoEnabled {
		t.Fatalf("unexpected shortfall report (host ON, no double count): %+v", on)
	}
	// Partial System A cover -> honest buffering notice for remaining unmet Mbps.
	part := EvaluateSystemBCapacity(SystemBCapacityInput{DemandMbps: 80, SystemBAcceptedMbps: 20, SystemARemainingMbps: 30, HostSystemAEnabled: true})
	if part.SystemACoveredMbps != 30 || part.RemainingUnmetMbps != 30 || !part.HonestBufferingNotice || part.SystemAAutoEnabled {
		t.Fatalf("unexpected partial report: %+v", part)
	}
	// Invalid inputs fail closed.
	for _, bad := range []SystemBCapacityInput{
		{DemandMbps: math.NaN()},
		{SystemBAcceptedMbps: -1},
		{SystemARemainingMbps: math.Inf(1)},
	} {
		if r := EvaluateSystemBCapacity(bad); r.Valid || r.SystemAAutoEnabled {
			t.Fatalf("expected invalid input rejected safely: %+v -> %+v", bad, r)
		}
	}
}

func TestUploadRateLimiterDeterministicAndCancelable(t *testing.T) {
	lim := NewUploadRateLimiter(50) // 6,250,000 B/s
	if lim.RateBps() != 6_250_000 {
		t.Fatalf("expected 6,250,000 B/s for 50 Mbps, got %d", lim.RateBps())
	}
	now := time.Now().Add(time.Second)
	// Initial burst = 250ms = 1,562,500 B.
	if !lim.Allow(1_000_000, now) {
		t.Fatal("expected initial burst allowance")
	}
	if lim.Allow(1_000_000, now) {
		t.Fatal("expected bucket depletion to reject excess burst")
	}
	// After 200ms refill (+1,250,000 B), 1,000,000 B allowed again.
	if !lim.Allow(1_000_000, now.Add(200*time.Millisecond)) {
		t.Fatal("expected refill after 200ms")
	}
	// Wait respects context cancellation immediately.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := lim.Wait(ctx, 1_500_000); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
