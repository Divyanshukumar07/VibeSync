package helper

import (
	"testing"
	"time"
)

func TestHelperSessionAndMixedContentGuard(t *testing.T) {
	mgr := NewHelperSessionManager()
	now := time.Now()

	// Browser clients strictly rejected (FR-056).
	if _, err := mgr.Register(SessionRegisterRequest{
		Client: ClientDescriptor{
			ID: "browser1", Platform: PlatformWindows, Runtime: RuntimeBrowser,
			ProtocolVersion: ProtocolVersion, SystemAConsent: true,
		},
	}, now); err == nil {
		t.Fatal("expected browser helper rejection")
	}

	// Incompatible protocol version rejected.
	if _, err := mgr.Register(SessionRegisterRequest{
		Client: ClientDescriptor{
			ID: "old1", Platform: PlatformWindows, Runtime: RuntimeNative,
			ProtocolVersion: ProtocolVersion + 99, SystemAConsent: true,
		},
	}, now); err != ErrIncompatibleVersion {
		t.Fatalf("expected ErrIncompatibleVersion, got %v", err)
	}

	// Unsafe endpoints (DNS name, link-local metadata, public IP, userinfo) rejected.
	for _, bad := range []string{
		"http://localhost:8090",
		"http://169.254.169.254:80",
		"http://8.8.8.8:8090",
		"http://user:pass@192.168.1.50:8090",
		"http://192.168.1.50:8090/extra",
	} {
		if _, err := mgr.Register(SessionRegisterRequest{
			Client: ClientDescriptor{
				ID: "h1", Platform: PlatformWindows, Runtime: RuntimeNative,
				ProtocolVersion: ProtocolVersion, SystemAConsent: true,
			},
			Endpoint: bad,
		}, now); err != ErrSessionEndpoint {
			t.Fatalf("endpoint %q expected ErrSessionEndpoint, got %v", bad, err)
		}
	}

	// Valid private LAN helper registration succeeds.
	if _, err := mgr.Register(SessionRegisterRequest{
		Client: ClientDescriptor{
			ID: "h1", Platform: PlatformWindows, Runtime: RuntimeNative,
			ProtocolVersion: ProtocolVersion, SystemAConsent: true,
		},
		Endpoint: "http://192.168.1.50:9100",
		Scopes:   []ServiceScope{ScopeFullMovieRelay, ScopePartialMovieRelay, ScopeCameraForward},
	}, now); err != nil {
		t.Fatalf("expected valid LAN helper registration, got %v", err)
	}

	req := SegmentAllocRequest{
		HostSystemAEnabled: true,
		MovieID:            "m1",
		ActiveGeneration:   1,
		AssetGeneration:    1,
		AssetName:          "seg-00001.m4s",
		DemandMbps:         5,
		CacheCovered:       true,
	}

	// HTTPS player MUST NEVER receive a plain http:// peer URL (zero mixed content).
	tlsDec := mgr.ResolveRoute(req, nil, true, "/api/movie/m1/compat/g1/seg-00001.m4s")
	if tlsDec.Source != SourceDirectHost || tlsDec.URL != "/api/movie/m1/compat/g1/seg-00001.m4s" || tlsDec.Reason != "https-same-origin-no-mixed-content" {
		t.Fatalf("unexpected TLS route decision: %+v", tlsDec)
	}

	// HTTP LAN player receives the authenticated peer URL when System A is ON.
	lanDec := mgr.ResolveRoute(req, nil, false, "/api/movie/m1/compat/g1/seg-00001.m4s")
	if lanDec.Source != SourceHelperPeer || lanDec.HelperID != "h1" || lanDec.URL != "http://192.168.1.50:9100/segment/m1/g1/seg-00001.m4s" {
		t.Fatalf("unexpected HTTP LAN route decision: %+v", lanDec)
	}

	// Excluding failed helper returns deterministic direct-host failover.
	req.ExcludeHelperIDs = map[string]bool{"h1": true}
	foDec := mgr.ResolveRoute(req, nil, false, "/api/movie/m1/compat/g1/seg-00001.m4s")
	if foDec.Source != SourceDirectHost || !foDec.Failover {
		t.Fatalf("expected direct-host failover, got %+v", foDec)
	}
}

func TestSystemBFR170ScopesAndFR176FR177Redistribution(t *testing.T) {
	sb := NewSystemBManager()
	now := time.Now()

	// FR-170: full-movie-relay and partial-movie-relay are supported explicitly.
	t1, err := sb.ProposeTask(true, "h1", "Helper1", []ServiceScope{ScopeFullMovieRelay, ScopeCameraForward}, SystemBCommitment{
		MaxCPUPercent: 40, MaxRAMBytes: 2 << 30, MaxUploadMbps: 50,
	}, now)
	if err != nil {
		t.Fatalf("propose h1 failed: %v", err)
	}
	t2, err := sb.ProposeTask(true, "h2", "Helper2", []ServiceScope{ScopePartialMovieRelay, ScopeCameraForward}, SystemBCommitment{
		MaxCPUPercent: 40, MaxRAMBytes: 2 << 30, MaxUploadMbps: 60,
	}, now)
	if err != nil {
		t.Fatalf("propose h2 failed: %v", err)
	}
	// h3 is PROPOSED only — unconsenting; must NEVER be silently recruited!
	t3, err := sb.ProposeTask(true, "h3", "Unconsenting3", []ServiceScope{ScopeCameraForward}, SystemBCommitment{
		MaxCPUPercent: 40, MaxRAMBytes: 2 << 30, MaxUploadMbps: 100,
	}, now)
	if err != nil {
		t.Fatalf("propose h3 failed: %v", err)
	}
	if _, err := sb.RespondTask("h1", t1.ID, true, now); err != nil {
		t.Fatal(err)
	}
	if _, err := sb.RespondTask("h2", t2.ID, true, now); err != nil {
		t.Fatal(err)
	}

	// h1 disconnects -> h2 (already accepting!) absorbs 100% of camera-forward; h3 stays proposed!
	statuses := sb.RedistributeOnDisconnect("h1", map[string]bool{"h2": true, "h3": true}, nil, "", now)
	var camStatus, fullStatus ServiceStatus
	for _, st := range statuses {
		if st.Scope == ScopeCameraForward {
			camStatus = st
		} else if st.Scope == ScopeFullMovieRelay {
			fullStatus = st
		}
	}
	if camStatus.State != "available" || camStatus.AcceptedHelpers != 1 || camStatus.MovieInterrupted {
		t.Fatalf("expected camera-forward available via h2 without movie interrupt, got %+v", camStatus)
	}
	if fullStatus.State != "unavailable" || fullStatus.MovieInterrupted {
		t.Fatalf("expected full-movie-relay unavailable (no unconsenting PC recruited), got %+v", fullStatus)
	}

	viewAfter1 := sb.Snapshot(true, "viewer-no-task")
	for _, tk := range viewAfter1.SystemBTasks {
		if tk.ID == t3.ID {
			t.Fatal("least-privilege snapshot leaked h3 task to viewer-no-task")
		}
	}
	if len(viewAfter1.Notices) == 0 {
		t.Fatal("expected FR-177 aggregate notice visible to impacted viewer")
	}
	hostView := sb.Snapshot(true, "")
	for _, tk := range hostView.SystemBTasks {
		if tk.ID == t3.ID && tk.Status != StatusProposed {
			t.Fatalf("unconsenting h3 must stay proposed, got %s", tk.Status)
		}
		if tk.ID == t1.ID && tk.Status != StatusUnavailable {
			t.Fatalf("disconnected h1 must be StatusUnavailable, got %s", tk.Status)
		}
		if tk.ID == t2.ID && tk.ScopeSharesPct[string(ScopeCameraForward)] != 100 {
			t.Fatalf("expected h2 to absorb 100%% camera-forward, got %+v", tk.ScopeSharesPct)
		}
	}

	// Now h2 also disconnects -> camera-forward becomes explicitly unavailable with MovieInterrupted==false (FR-177)!
	statuses2 := sb.RedistributeOnDisconnect("h2", map[string]bool{"h3": true}, nil, "", now)
	foundCamUnavail := false
	for _, st := range statuses2 {
		if st.Scope == ScopeCameraForward && st.State == "unavailable" && !st.MovieInterrupted {
			foundCamUnavail = true
		}
	}
	if !foundCamUnavail {
		t.Fatalf("expected camera-forward unavailable with MovieInterrupted=false, got %+v", statuses2)
	}
}
