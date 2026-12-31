package room

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestCameraPermissionsSignalingAndCleanup(t *testing.T) {
	store := &Store{}
	hostTok, err := store.Create("Host", false)
	if err != nil {
		t.Fatal(err)
	}
	guestTok, err := store.Join(store.code, "Guest")
	if err != nil {
		t.Fatal(err)
	}
	hostSub, err := store.Subscribe(hostTok, true)
	if err != nil {
		t.Fatal(err)
	}
	defer hostSub.Close()
	guestSub, err := store.Subscribe(guestTok, false)
	if err != nil {
		t.Fatal(err)
	}
	defer guestSub.Close()

	hv, _ := hostSub.Snapshot()
	gv, _ := guestSub.Snapshot()

	// Camera defaults OFF with transmit/receive enabled.
	if hv.Camera == nil || !hv.Camera.Enabled || !hv.Camera.CanSend || !hv.Camera.CanReceive || len(hv.Camera.Active) != 0 {
		t.Fatalf("unexpected default host camera state: %+v", hv.Camera)
	}
	if gv.Camera == nil || !gv.Camera.Enabled || !gv.Camera.CanSend || !gv.Camera.CanReceive || len(gv.Camera.Active) != 0 {
		t.Fatalf("unexpected default guest camera state: %+v", gv.Camera)
	}

	// Guests cannot change camera permissions (cannot remotely disable/enable others).
	fVal, tVal := false, true
	if err := guestSub.ApplyCameraPermission("camera-all", "", &fVal); !errors.Is(err, ErrDenied) {
		t.Fatalf("guest camera-all must fail: %v", err)
	}
	if err := guestSub.ApplyCameraPermission("camera-member", hv.Self, &fVal); !errors.Is(err, ErrDenied) {
		t.Fatalf("guest camera-member must fail: %v", err)
	}

	// Cannot send offer while camera is OFF.
	offer := json.RawMessage(`{"type":"offer","sdp":"v=0\r\n"}`)
	if err := guestSub.RouteCameraSignal(hv.Self, "offer", "send", offer); !errors.Is(err, ErrDenied) {
		t.Fatalf("offer while camera OFF must fail: %v", err)
	}

	// Guest explicitly activates camera -> host sees guest in Active list and receives offer with server-derived From.
	if err := guestSub.SetCameraActive(true); err != nil {
		t.Fatal(err)
	}
	if err := guestSub.RouteCameraSignal(hv.Self, "offer", "send", offer); err != nil {
		t.Fatalf("authorized offer failed: %v", err)
	}
	select {
	case sig := <-hostSub.CameraSignals():
		if sig.From != gv.Self || sig.Kind != "offer" || sig.Role != "send" {
			t.Fatalf("unexpected routed camera signal: %+v", sig)
		}
	default:
		t.Fatal("expected camera offer in host channel")
	}

	// Oversized payload and self-signal are rejected.
	big := json.RawMessage(`"` + strings.Repeat("a", maxCameraSignalData+10) + `"`)
	if err := guestSub.RouteCameraSignal(hv.Self, "ice", "send", big); !errors.Is(err, ErrCameraSignal) {
		t.Fatalf("oversized camera signal must fail: %v", err)
	}
	if err := guestSub.RouteCameraSignal(gv.Self, "ice", "send", json.RawMessage(`{"candidate":"x"}`)); !errors.Is(err, ErrCameraSignal) {
		t.Fatalf("self camera signal must fail: %v", err)
	}

	// Host revoking global camera immediately clears guest camActive and blocks new offers.
	if err := hostSub.ApplyCameraPermission("camera-all", "", &fVal); err != nil {
		t.Fatal(err)
	}
	hv2, _ := hostSub.Snapshot()
	if hv2.Camera.Enabled || len(hv2.Camera.Active) != 0 {
		t.Fatalf("revoking camera-all must clear active broadcasters: %+v", hv2.Camera)
	}
	if err := guestSub.SetCameraActive(true); !errors.Is(err, ErrCameraDisabled) {
		t.Fatalf("revoked guest cannot enable camera: %v", err)
	}

	// Re-enabling camera-all never auto-reactivates guest camera.
	if err := hostSub.ApplyCameraPermission("camera-all", "", &tVal); err != nil {
		t.Fatal(err)
	}
	hv3, _ := hostSub.Snapshot()
	if len(hv3.Camera.Active) != 0 {
		t.Fatalf("re-enabling camera-all must not auto-start camera: %+v", hv3.Camera.Active)
	}

	// Receive restriction blocks inbound offers cleanly.
	if err := hostSub.SetCameraActive(true); err != nil {
		t.Fatal(err)
	}
	if err := hostSub.ApplyCameraPermission("camera-receive", gv.Self, &fVal); err != nil {
		t.Fatal(err)
	}
	if err := hostSub.RouteCameraSignal(gv.Self, "offer", "send", offer); !errors.Is(err, ErrDenied) {
		t.Fatalf("offer to receive-blocked guest must fail: %v", err)
	}
}
