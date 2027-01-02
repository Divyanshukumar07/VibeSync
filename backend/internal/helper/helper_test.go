package helper

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"testing"
	"time"
)

// Fake platform adapters completely independent of Windows WebView2/registry (FR-185, AC-088).
type fakeConsent struct {
	state ConsentState
	err   error
}

func (f *fakeConsent) Status() (ConsentState, error) { return f.state, f.err }

type fakeLifecycle struct {
	running bool
	starts  int
	stops   int
	last    TaskAssignment
	stopErr error
}

func (f *fakeLifecycle) StartSystemA(_ context.Context, task TaskAssignment) error {
	f.starts++
	f.running = true
	f.last = task
	return nil
}

func (f *fakeLifecycle) StopSystemA(_ string) error {
	f.stops++
	f.running = false
	return f.stopErr
}

func (f *fakeLifecycle) Running() bool { return f.running }

type fakeNetwork struct{}

func (fakeNetwork) LocalInterfaces() ([]NetInterface, error) {
	return []NetInterface{{Name: "fake0", IPv4: "192.168.10.2", Private: true, Up: true}}, nil
}

type fakeMeter struct{ sample ResourceSample }

func (f *fakeMeter) Sample() (ResourceSample, error) { return f.sample, nil }

type fakeLimiter struct {
	applied  int
	released int
	last     ResourceCaps
}

func (f *fakeLimiter) ApplySystemACaps(caps ResourceCaps) error {
	f.applied++
	f.last = caps
	return nil
}

func (f *fakeLimiter) Release() error {
	f.released++
	return nil
}

func newFakeBundle(consentAccepted bool) (*fakeConsent, *fakeLifecycle, *fakeLimiter, PlatformAdapters) {
	fc := &fakeConsent{state: ConsentState{Accepted: consentAccepted, Version: 1, Source: "fake"}}
	fl := &fakeLifecycle{}
	fm := &fakeMeter{}
	flim := &fakeLimiter{}
	return fc, fl, flim, PlatformAdapters{
		Consent:   fc,
		Lifecycle: fl,
		Network:   fakeNetwork{},
		Meter:     fm,
		Limiter:   flim,
	}
}

func TestEligibilityPolicyMatrix(t *testing.T) {
	cases := []struct {
		name      string
		client    ClientDescriptor
		wantA     bool
		wantB     bool
		wantFut   bool
		wantBlock bool
	}{
		{"windows native consented both", ClientDescriptor{Platform: PlatformWindows, Runtime: RuntimeNative, SystemAConsent: true, SystemBConsent: true}, true, true, false, false},
		{"windows native no consent", ClientDescriptor{Platform: PlatformWindows, Runtime: RuntimeNative}, false, false, false, false},
		{"darwin native future schema only", ClientDescriptor{Platform: PlatformDarwin, Runtime: RuntimeNative, SystemAConsent: true, SystemBConsent: true}, false, false, true, false},
		{"linux native future schema only", ClientDescriptor{Platform: PlatformLinux, Runtime: RuntimeNative, SystemAConsent: true, SystemBConsent: true}, false, false, true, false},
		{"android native blocked", ClientDescriptor{Platform: PlatformAndroid, Runtime: RuntimeNative, SystemAConsent: true, SystemBConsent: true}, false, false, false, true},
		{"ios native blocked", ClientDescriptor{Platform: PlatformIOS, Runtime: RuntimeNative, SystemAConsent: true, SystemBConsent: true}, false, false, false, true},
		{"windows browser blocked", ClientDescriptor{Platform: PlatformWindows, Runtime: RuntimeBrowser, SystemAConsent: true, SystemBConsent: true}, false, false, false, true},
		{"linux browser blocked", ClientDescriptor{Platform: PlatformLinux, Runtime: RuntimeBrowser, SystemAConsent: true, SystemBConsent: true}, false, false, false, true},
		{"web platform blocked", ClientDescriptor{Platform: PlatformWeb, Runtime: RuntimeNative, SystemAConsent: true}, false, false, false, true},
		{"unknown runtime blocked", ClientDescriptor{Platform: PlatformWindows, Runtime: ""}, false, false, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			el := EvaluateEligibility(tc.client)
			if el.SystemAEligible != tc.wantA || el.SystemBEligible != tc.wantB || el.FuturePlatform != tc.wantFut || el.BlockedPolicy != tc.wantBlock {
				t.Fatalf("unexpected eligibility %+v", el)
			}
			if (tc.client.Platform == PlatformDarwin || tc.client.Platform == PlatformLinux) && tc.client.Runtime == RuntimeNative && !el.SchemaSupported {
				t.Fatal("future desktop platforms must remain schema-supported")
			}
		})
	}
}

func TestNegotiateCapabilitiesSecurityAndVersion(t *testing.T) {
	winClient := ClientDescriptor{ID: "w1", Platform: PlatformWindows, Runtime: RuntimeNative, ProtocolVersion: ProtocolVersion, SystemAConsent: true}
	neg, err := NegotiateCapabilities(ProtocolVersion, CapabilityAnnouncement{
		ProtocolVersion: ProtocolVersion,
		Role:            HelperRole,
		Client:          winClient,
		SupportedTasks:  []TaskKind{TaskMovieRelay, TaskComputeB},
		MaxCaps:         ResourceCaps{MaxCPUPercent: 15, MaxRAMBytes: 512 * 1024 * 1024, MaxUploadMbps: 25},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if neg.AssignedRole != HelperRole || len(neg.AllowedTasks) != 1 || neg.AllowedTasks[0] != TaskMovieRelay {
		t.Fatalf("unexpected negotiated caps: %+v", neg)
	}
	if neg.EffectiveACaps.MaxCPUPercent != 15 || neg.EffectiveACaps.MaxUploadMbps != 25 {
		t.Fatalf("expected stricter client caps to be respected: %+v", neg.EffectiveACaps)
	}
	if _, err := NegotiateCapabilities(ProtocolVersion, CapabilityAnnouncement{ProtocolVersion: ProtocolVersion + 1, Client: winClient}); !errors.Is(err, ErrProtocolMismatch) {
		t.Fatalf("expected ErrProtocolMismatch, got %v", err)
	}
	for _, forged := range []string{"host", "owner", "admin"} {
		if _, err := NegotiateCapabilities(ProtocolVersion, CapabilityAnnouncement{ProtocolVersion: ProtocolVersion, Role: forged, Client: winClient}); !errors.Is(err, ErrRoleForged) {
			t.Fatalf("forged role %q: expected ErrRoleForged, got %v", forged, err)
		}
	}
	if _, err := NegotiateCapabilities(ProtocolVersion, CapabilityAnnouncement{
		ProtocolVersion: ProtocolVersion,
		Client:          ClientDescriptor{Platform: PlatformAndroid, Runtime: RuntimeNative, SystemAConsent: true},
	}); !errors.Is(err, ErrIneligibleClient) {
		t.Fatalf("expected mobile client rejection, got %v", err)
	}
	if _, err := NegotiateCapabilities(ProtocolVersion, CapabilityAnnouncement{
		ProtocolVersion: ProtocolVersion,
		Client:          ClientDescriptor{Platform: PlatformDarwin, Runtime: RuntimeNative, SystemAConsent: true},
	}); !errors.Is(err, ErrIneligibleClient) {
		t.Fatalf("expected future darwin client rejection until released, got %v", err)
	}
}

func TestResourceManagerCapsAndSystemBIndependence(t *testing.T) {
	rm := NewResourceManager()
	caps := rm.SystemACaps()
	if caps.MaxCPUPercent != 20 || caps.MaxRAMBytes != 1024*1024*1024 || caps.MaxUploadMbps != 50 {
		t.Fatalf("unexpected default System A caps: %+v", caps)
	}
	bAlloc := ResourceCaps{MaxCPUPercent: 40, MaxRAMBytes: 2 * 1024 * 1024 * 1024, MaxUploadMbps: 80}
	rm.SetSystemBAllocation(bAlloc)

	if err := rm.ValidateSystemARequest(ResourceCaps{MaxCPUPercent: 21, MaxRAMBytes: 100, MaxUploadMbps: 10}); !errors.Is(err, ErrCapExceeded) {
		t.Fatalf("expected CPU cap rejection, got %v", err)
	}
	if err := rm.ValidateSystemARequest(ResourceCaps{MaxCPUPercent: 10, MaxRAMBytes: 1024*1024*1024 + 1, MaxUploadMbps: 10}); !errors.Is(err, ErrCapExceeded) {
		t.Fatalf("expected RAM cap rejection, got %v", err)
	}
	if err := rm.ValidateSystemARequest(ResourceCaps{MaxCPUPercent: 10, MaxRAMBytes: 100, MaxUploadMbps: 51}); !errors.Is(err, ErrCapExceeded) {
		t.Fatalf("expected upload cap rejection, got %v", err)
	}
	if err := rm.ValidateSystemARequest(caps); err != nil {
		t.Fatalf("exact System A caps should be accepted: %v", err)
	}
	rm.ClearSystemA()
	if got := rm.SystemBAllocation(); got != bAlloc {
		t.Fatalf("clearing System A altered System B allocation: %+v", got)
	}
	st := rm.CheckSystemASample(ResourceSample{CPUPercent: 22, RAMBytes: 512 * 1024 * 1024, UploadMbps: 60})
	if st.WithinCaps || !st.CPUExceeded || st.RAMExceeded || !st.RateExceeded {
		t.Fatalf("unexpected cap status: %+v", st)
	}
	// H-3 adversarial checks: NaN, Inf, and negative values must fail closed.
	for _, bad := range []ResourceSample{
		{CPUPercent: math.NaN(), RAMBytes: 100, UploadMbps: 1},
		{CPUPercent: math.Inf(1), RAMBytes: 100, UploadMbps: 1},
		{CPUPercent: -1, RAMBytes: 100, UploadMbps: 1},
		{CPUPercent: 5, RAMBytes: -10, UploadMbps: 1},
		{CPUPercent: 5, RAMBytes: 100, UploadMbps: math.NaN()},
		{CPUPercent: 5, RAMBytes: 100, UploadMbps: math.Inf(1)},
	} {
		bs := rm.CheckSystemASample(bad)
		if bs.WithinCaps || bs.Summary != "invalid-sample" {
			t.Fatalf("invalid sample %+v must fail closed, got %+v", bad, bs)
		}
	}
}

func TestAdversarialProtocolAndTokenHardening(t *testing.T) {
	winClient := ClientDescriptor{ID: "w1", Platform: PlatformWindows, Runtime: RuntimeNative, ProtocolVersion: ProtocolVersion, SystemAConsent: true}
	// H-4: descriptor version mismatch, negative caps, control-char ID, oversized task list, duplicate dedup.
	badVer := winClient
	badVer.ProtocolVersion = ProtocolVersion + 1
	if _, err := NegotiateCapabilities(ProtocolVersion, CapabilityAnnouncement{ProtocolVersion: ProtocolVersion, Client: badVer}); !errors.Is(err, ErrProtocolMismatch) {
		t.Fatalf("expected descriptor version mismatch, got %v", err)
	}
	if _, err := NegotiateCapabilities(ProtocolVersion, CapabilityAnnouncement{ProtocolVersion: ProtocolVersion, Client: winClient, MaxCaps: ResourceCaps{MaxCPUPercent: -5}}); !errors.Is(err, ErrCapExceeded) {
		t.Fatalf("expected negative cap rejection, got %v", err)
	}
	badID := winClient
	badID.ID = "bad\nid"
	if _, err := NegotiateCapabilities(ProtocolVersion, CapabilityAnnouncement{ProtocolVersion: ProtocolVersion, Client: badID}); !errors.Is(err, ErrInvalidTask) {
		t.Fatalf("expected control-char ID rejection, got %v", err)
	}
	tooMany := make([]TaskKind, MaxSupportedTasks+1)
	if _, err := NegotiateCapabilities(ProtocolVersion, CapabilityAnnouncement{ProtocolVersion: ProtocolVersion, Client: winClient, SupportedTasks: tooMany}); !errors.Is(err, ErrInvalidTask) {
		t.Fatalf("expected oversized SupportedTasks rejection, got %v", err)
	}
	dedup, err := NegotiateCapabilities(ProtocolVersion, CapabilityAnnouncement{
		ProtocolVersion: ProtocolVersion, Client: winClient, SupportedTasks: []TaskKind{TaskMovieRelay, TaskMovieRelay},
	})
	if err != nil || len(dedup.AllowedTasks) != 1 {
		t.Fatalf("expected duplicate tasks deduplicated, got %+v err=%v", dedup.AllowedTasks, err)
	}

	// H-5: RoomEpoch==0, far-future TTL, and exact expiry boundary rejected.
	signer, err := NewTokenSigner()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1700000000, 0)
	if _, err := signer.Sign(SourceTokenClaims{RoomEpoch: 0, HelperID: "h1", MovieID: "m1", Generation: 1, AssetName: "seg-00001.m4s", ExpiresAt: now.Add(30 * time.Second).Unix()}); !errors.Is(err, ErrTokenScope) {
		t.Fatalf("expected zero roomEpoch rejection, got %v", err)
	}
	farTok, err := signer.Sign(SourceTokenClaims{RoomEpoch: 1, HelperID: "h1", MovieID: "m1", Generation: 1, AssetName: "seg-00001.m4s", ExpiresAt: now.Add(MaxTokenTTL + 60*time.Second).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := signer.Verify(farTok, 1, "m1", 1, "seg-00001.m4s", now); !errors.Is(err, ErrTokenScope) {
		t.Fatalf("expected excessive TTL rejection, got %v", err)
	}
	edgeTok, err := signer.Sign(SourceTokenClaims{RoomEpoch: 1, HelperID: "h1", MovieID: "m1", Generation: 1, AssetName: "seg-00001.m4s", ExpiresAt: now.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := signer.Verify(edgeTok, 1, "m1", 1, "seg-00001.m4s", now); !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("expected exact-boundary expiry rejection, got %v", err)
	}

	// H-8: Coordinator rejects mismatched client protocol version, empty task ID, stale gen, and stops replaced task.
	_, fl, _, bundle := newFakeBundle(true)
	coord, err := NewCoordinator(bundle, nil)
	if err != nil {
		t.Fatal(err)
	}
	coord.SetRoomState(RoomPolicyState{ActiveRoom: true, HostSystemAEnabled: true, ActiveMovie: true, MovieID: "m1", ActiveGeneration: 3, RoomEpoch: 1})
	badClient := winClient
	badClient.ActiveRoom = true
	badClient.JoinedAsParticipant = true
	badClient.ProtocolVersion = ProtocolVersion + 1
	coord.SetLocalState(LocalRuntimeState{Client: badClient})
	if dec := coord.EvaluateSystemA(); dec.ShouldRun || dec.Reason != IdleVersionMismatch {
		t.Fatalf("expected IdleVersionMismatch, got %+v", dec)
	}
	badClient.ProtocolVersion = ProtocolVersion
	coord.SetLocalState(LocalRuntimeState{Client: badClient})
	baseTask := TaskAssignment{TaskID: "t1", ProtocolVersion: ProtocolVersion, System: SystemA, Kind: TaskMovieRelay, Role: HelperRole, RoomEpoch: 1, MovieID: "m1", Generation: 3, Caps: SystemACaps()}
	emptyID := baseTask
	emptyID.TaskID = ""
	if dec := coord.Reconcile(context.Background(), &emptyID); dec.ShouldRun || dec.Reason != IdleTaskInvalid {
		t.Fatalf("expected empty TaskID rejection, got %+v", dec)
	}
	staleGen := baseTask
	staleGen.Generation = 2
	if dec := coord.Reconcile(context.Background(), &staleGen); dec.ShouldRun || dec.Reason != IdleTaskInvalid {
		t.Fatalf("expected stale generation rejection, got %+v", dec)
	}
	if dec := coord.Reconcile(context.Background(), &baseTask); !dec.ShouldRun || fl.starts != 1 {
		t.Fatalf("expected start for t1, got %+v starts=%d", dec, fl.starts)
	}
	stopsBefore := fl.stops
	nextTask := baseTask
	nextTask.TaskID = "t2"
	if dec := coord.Reconcile(context.Background(), &nextTask); !dec.ShouldRun || fl.stops <= stopsBefore {
		t.Fatalf("replacing task must stop prior task first: stopsBefore=%d after=%d dec=%+v", stopsBefore, fl.stops, dec)
	}

	// H-6: ComputeSHA256 rejects oversized reader cleanly without reading unboundedly.
	big := &zeroReadSeeker{size: MaxHelperSegmentBytes + 1}
	if _, _, err := ComputeSHA256(big); !errors.Is(err, ErrSegmentTooLarge) {
		t.Fatalf("expected ErrSegmentTooLarge, got %v", err)
	}
}

type zeroReadSeeker struct {
	size int64
	pos  int64
}

func (z *zeroReadSeeker) Read(p []byte) (int, error) {
	if z.pos >= z.size {
		return 0, io.EOF
	}
	rem := z.size - z.pos
	if int64(len(p)) > rem {
		p = p[:rem]
	}
	z.pos += int64(len(p))
	return len(p), nil
}

func (z *zeroReadSeeker) Seek(off int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
		z.pos = off
	case io.SeekCurrent:
		z.pos += off
	case io.SeekEnd:
		z.pos = z.size + off
	}
	return z.pos, nil
}

func TestCoordinatorHostToggleAndIdleGate(t *testing.T) {
	if _, err := NewCoordinator(PlatformAdapters{}, nil); !errors.Is(err, ErrAdapterMissing) {
		t.Fatalf("expected ErrAdapterMissing, got %v", err)
	}
	fc, fl, flim, bundle := newFakeBundle(true)
	coord, err := NewCoordinator(bundle, nil)
	if err != nil {
		t.Fatalf("NewCoordinator failed: %v", err)
	}
	if coord.HostEnabled() {
		t.Fatal("System A must default OFF (FR-165)")
	}
	if err := coord.SetHostEnabled(false, true); !errors.Is(err, ErrHostOnly) {
		t.Fatalf("non-host toggle must return ErrHostOnly, got %v", err)
	}

	task := &TaskAssignment{
		TaskID: "t1", ProtocolVersion: ProtocolVersion, System: SystemA,
		Kind: TaskMovieRelay, Role: HelperRole, RoomEpoch: 2, MovieID: "m1",
		Caps: SystemACaps(),
	}
	// Outside room: strictly idle.
	if dec := coord.Reconcile(context.Background(), task); dec.ShouldRun || dec.Reason != IdleOutsideRoom || fl.starts != 0 {
		t.Fatalf("expected outside-room idle, got %+v starts=%d", dec, fl.starts)
	}

	// Inside active room with movie, host System A OFF: strictly idle.
	room := RoomPolicyState{ActiveRoom: true, HostSystemAEnabled: false, ActiveMovie: true, MovieID: "m1", RoomEpoch: 2}
	local := LocalRuntimeState{
		Client:        ClientDescriptor{ID: "c1", Platform: PlatformWindows, Runtime: RuntimeNative, ProtocolVersion: ProtocolVersion, ActiveRoom: true, JoinedAsParticipant: true},
		CaptureActive: true,
		SystemBActive: true,
	}
	coord.SetRoomState(room)
	coord.SetLocalState(local)
	if dec := coord.Reconcile(context.Background(), task); dec.ShouldRun || dec.Reason != IdleHostDisabled || !dec.CaptureUnaffected || !dec.SystemBUnaffected {
		t.Fatalf("expected host-disabled idle leaving capture/B untouched, got %+v", dec)
	}

	// Host enables System A: eligible consented Windows client with valid task runs.
	if err := coord.SetHostEnabled(true, true); err != nil {
		t.Fatalf("host enable failed: %v", err)
	}
	if dec := coord.Reconcile(context.Background(), task); !dec.ShouldRun || dec.Reason != IdleActiveEligible || fl.starts != 1 || flim.applied != 1 {
		t.Fatalf("expected active-eligible start, got %+v starts=%d applied=%d", dec, fl.starts, flim.applied)
	}

	// Missing consent via adapter blocks execution even if descriptor claimed true.
	fc.state.Accepted = false
	local.Client.SystemAConsent = true
	coord.SetLocalState(local)
	if dec := coord.Reconcile(context.Background(), task); dec.ShouldRun || dec.Reason != IdleConsentRequired || fl.running {
		t.Fatalf("expected consent-required stop, got %+v running=%v", dec, fl.running)
	}
	fc.state.Accepted = true

	// Future platform (macOS/Linux) stays idle.
	local.Client.Platform = PlatformLinux
	coord.SetLocalState(local)
	if dec := coord.Reconcile(context.Background(), task); dec.ShouldRun || dec.Reason != IdleFuturePlatform {
		t.Fatalf("expected platform-future idle, got %+v", dec)
	}

	// Browser stays idle.
	local.Client.Platform = PlatformWindows
	local.Client.Runtime = RuntimeBrowser
	coord.SetLocalState(local)
	if dec := coord.Reconcile(context.Background(), task); dec.ShouldRun || dec.Reason != IdleClientIneligible {
		t.Fatalf("expected client-ineligible idle for browser, got %+v", dec)
	}

	// Restore eligible Windows client and verify forged task role is rejected.
	local.Client.Runtime = RuntimeNative
	coord.SetLocalState(local)
	forged := *task
	forged.Role = "host"
	if dec := coord.Reconcile(context.Background(), &forged); dec.ShouldRun || dec.Reason != IdleTaskInvalid {
		t.Fatalf("expected forged role rejection, got %+v", dec)
	}

	// Start cleanly, then host disables System A -> stops immediately without touching capture/System B.
	if dec := coord.Reconcile(context.Background(), task); !dec.ShouldRun || !fl.running {
		t.Fatalf("expected restart before disable check, got %+v", dec)
	}
	if err := coord.SetHostEnabled(true, false); err != nil {
		t.Fatalf("host disable failed: %v", err)
	}
	if fl.running || flim.released == 0 {
		t.Fatalf("disabling System A must stop lifecycle and release caps: running=%v released=%d", fl.running, flim.released)
	}

	// Leaving/closing must never block even if lifecycle Stop returns an error.
	_ = coord.SetHostEnabled(true, true)
	_ = coord.Reconcile(context.Background(), task)
	fl.stopErr = errors.New("simulated stop error")
	exitDec := coord.LeaveOrClose("user-exit")
	if exitDec.ShouldRun || exitDec.Reason != IdleExiting || !exitDec.CaptureUnaffected || !exitDec.SystemBUnaffected || exitDec.Notice == "" {
		t.Fatalf("expected non-blocking exit decision with error notice, got %+v", exitDec)
	}
}

func TestTokenSignerSHA256AndFailover(t *testing.T) {
	signer, err := NewTokenSigner()
	if err != nil {
		t.Fatalf("NewTokenSigner failed: %v", err)
	}
	now := time.Unix(1700000000, 0)
	claims := SourceTokenClaims{
		RoomEpoch: 7, HelperID: "h1", MovieID: "m1", Generation: 3, AssetName: "v-seg-00005.m4s", ExpiresAt: now.Add(30 * time.Second).Unix(),
	}
	tok, err := signer.Sign(claims)
	if err != nil {
		t.Fatalf("Sign failed: %v", err)
	}
	if got, err := signer.Verify(tok, 7, "m1", 3, "v-seg-00005.m4s", now); err != nil || got.HelperID != "h1" {
		t.Fatalf("expected valid token verify, got %+v %v", got, err)
	}
	if _, err := signer.Verify(tok+"x", 7, "m1", 3, "v-seg-00005.m4s", now); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("expected tampered rejection, got %v", err)
	}
	if _, err := signer.Verify(tok, 7, "m1", 3, "v-seg-00005.m4s", now.Add(60*time.Second)); !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("expected expired rejection, got %v", err)
	}
	if _, err := signer.Verify(tok, 8, "m1", 3, "v-seg-00005.m4s", now); !errors.Is(err, ErrTokenScope) {
		t.Fatalf("expected cross-room-epoch rejection, got %v", err)
	}
	if _, err := signer.Verify(tok, 7, "m2", 3, "v-seg-00005.m4s", now); !errors.Is(err, ErrTokenScope) {
		t.Fatalf("expected cross-movie rejection, got %v", err)
	}
	if _, err := signer.Verify(tok, 7, "m1", 4, "v-seg-00005.m4s", now); !errors.Is(err, ErrTokenScope) {
		t.Fatalf("expected stale-generation rejection, got %v", err)
	}
	if _, err := signer.Verify(tok, 7, "m1", 3, "a1-seg-00005.m4s", now); !errors.Is(err, ErrTokenScope) {
		t.Fatalf("expected asset-mismatch rejection, got %v", err)
	}

	// ComputeSHA256 hashes and rewinds cleanly to offset 0.
	payload := []byte("vibesync-stage6-segment-bytes")
	rs := bytes.NewReader(payload)
	_, _ = rs.Seek(5, io.SeekStart)
	digest, n, err := ComputeSHA256(rs)
	if err != nil || n != int64(len(payload)) {
		t.Fatalf("ComputeSHA256 failed: n=%d err=%v", n, err)
	}
	pos, _ := rs.Seek(0, io.SeekCurrent)
	if pos != 0 {
		t.Fatalf("ComputeSHA256 must rewind reader to 0, got %d", pos)
	}
	if err := VerifySHA256(digest, digest); err != nil {
		t.Fatalf("VerifySHA256 failed on matching digest: %v", err)
	}
	if err := VerifySHA256(digest, "0000000000000000000000000000000000000000000000000000000000000000"); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("expected ErrDigestMismatch, got %v", err)
	}

	// Source resolution & failover paths.
	base := FailoverRequest{
		HostSystemAEnabled: true, HelperID: "h1", HelperHealthy: true, HelperConsented: true,
		MovieID: "m1", ActiveGeneration: 3, AssetGeneration: 3, AssetName: "v-seg-00005.m4s", CacheCovered: true,
	}
	if r := ResolveSource(base); r.Source != SourceHelperPeer || r.Failover {
		t.Fatalf("expected helper-peer source, got %+v", r)
	}
	off := base; off.HostSystemAEnabled = false
	if r := ResolveSource(off); r.Source != SourceDirectHost || !r.Failover || r.Reason != "host-system-a-off" {
		t.Fatalf("expected failover when host OFF, got %+v", r)
	}
	stale := base; stale.AssetGeneration = 2
	if r := ResolveSource(stale); r.Source != SourceDirectHost || !r.Failover || r.Reason != "generation-superseded" {
		t.Fatalf("expected failover on stale gen, got %+v", r)
	}
	bad := base; bad.DigestFailed = true
	if r := ResolveSource(bad); r.Source != SourceDirectHost || !r.Failover || r.Reason != "integrity-check-failed" {
		t.Fatalf("expected failover on bad digest, got %+v", r)
	}
	miss := base; miss.CacheCovered = false
	if r := ResolveSource(miss); r.Source != SourceDirectHost || !r.Failover || r.Reason != "segment-not-cached" {
		t.Fatalf("expected failover on uncached segment, got %+v", r)
	}
}
