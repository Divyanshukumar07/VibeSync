package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"vibesync/internal/helper"
	"vibesync/internal/room"
	"vibesync/internal/server"
)

// DesktopHelperStatus reports the truthful System A eligibility, consent, idle,
// worker-binary discovery, and resource-enforcement status for this native Windows app launch (FR-056, FR-164, FR-166).
type DesktopHelperStatus struct {
	Platform              helper.Platform          `json:"platform"`
	Runtime               helper.RuntimeKind       `json:"runtime"`
	ConsentAccepted       bool                     `json:"consentAccepted"`
	ConsentSource         string                   `json:"consentSource,omitempty"`
	Eligible              bool                     `json:"eligible"`
	ParticipantCanDisable bool                     `json:"participantCanDisable"` // false after acceptance (FR-164, BR-029)
	WorkerBinaryPresent   bool                     `json:"workerBinaryPresent"`
	WorkerBinaryNote      string                   `json:"workerBinaryNote,omitempty"`
	WorkersRunning        bool                     `json:"workersRunning"`
	WorkerPID             int                      `json:"workerPid,omitempty"`
	WorkerInJobObject     bool                     `json:"workerInJobObject,omitempty"`
	WorkerSystemBMode     bool                     `json:"workerSystemBMode,omitempty"`
	WorkerAppliedCaps     helper.ResourceCaps      `json:"workerAppliedCaps,omitempty"`
	WorkerError           string                   `json:"workerError,omitempty"`
	Decision              helper.SystemADecision   `json:"decision"`
	Enforcement           helper.EnforcementReport `json:"enforcement"`
	ExitNote              string                   `json:"exitNote"`
}

// discoverHelperWorkerBinary locates vibesync-helper.exe beside the running app binary
// without launching it (never starts workers without consent & authorization, FR-056).
func discoverHelperWorkerBinary() (string, bool, string) {
	if runtime.GOOS != "windows" {
		return "", false, "Native helper worker binary is packaged for Windows in this build."
	}
	exe, err := os.Executable()
	if err != nil {
		return "", false, "Could not locate application directory for vibesync-helper.exe."
	}
	candidate := filepath.Join(filepath.Dir(exe), "vibesync-helper.exe")
	info, err := os.Stat(candidate)
	if err != nil || info.IsDir() {
		return "", false, "vibesync-helper.exe not present beside app binary; playback safely uses direct host."
	}
	return candidate, true, "vibesync-helper.exe found (idle until consented room authorization)."
}

type desktopConsentAdapter struct{ consent *ConsentStore }

func (a desktopConsentAdapter) Status() (helper.ConsentState, error) {
	if a.consent == nil {
		return helper.ConsentState{}, nil
	}
	st := a.consent.Status()
	return helper.ConsentState{
		Accepted: st.Accepted,
		Version:  st.Version,
		Source:   st.Source,
	}, nil
}

// desktopLifecycleAdapter tracks idle/stopped state honestly without spawning fake relay workers.
type desktopLifecycleAdapter struct {
	mu      sync.Mutex
	running bool
}

func (a *desktopLifecycleAdapter) StartSystemA(_ context.Context, _ helper.TaskAssignment) error {
	// No multi-PC relay worker runtime exists yet; never fabricate running work.
	a.mu.Lock()
	a.running = false
	a.mu.Unlock()
	return nil
}

func (a *desktopLifecycleAdapter) StopSystemA(_ string) error {
	a.mu.Lock()
	a.running = false
	a.mu.Unlock()
	return nil
}

func (a *desktopLifecycleAdapter) Running() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.running
}

type desktopNetworkAdapter struct{ portFn func() int }

func (a desktopNetworkAdapter) LocalInterfaces() ([]helper.NetInterface, error) {
	port := 0
	if a.portFn != nil {
		port = a.portFn()
	}
	addrs := server.Addresses(port)
	out := make([]helper.NetInterface, 0, len(addrs))
	for _, addr := range addrs {
		out = append(out, helper.NetInterface{Name: "lan", IPv4: addr, Private: true, Up: true})
	}
	return out, nil
}

type desktopMeterAdapter struct{}

func (desktopMeterAdapter) Sample() (helper.ResourceSample, error) {
	// Zero active helper worker load — never fabricate CPU/RAM/upload telemetry.
	return helper.ResourceSample{}, nil
}

type desktopHelperRuntime struct {
	mu          sync.Mutex
	exiting     bool
	coord       *helper.Coordinator
	lifecycle   *desktopLifecycleAdapter
	participant *participantHelper
	limiter     interface {
		helper.ResourceLimiterAdapter
		Report() helper.EnforcementReport
	}
}

func newDesktopHelperRuntime(d *Desktop, rooms *room.Store) *desktopHelperRuntime {
	lifecycle := &desktopLifecycleAdapter{}
	limiter := helper.NewPlatformLimiter()
	coord, err := helper.NewCoordinator(helper.PlatformAdapters{
		Consent:   desktopConsentAdapter{consent: d.consent},
		Lifecycle: lifecycle,
		Network:   desktopNetworkAdapter{portFn: func() int { return d.localPort }},
		Meter:     desktopMeterAdapter{},
		Limiter:   limiter,
	}, helper.NewResourceManager())
	if err != nil {
		return nil
	}
	_ = rooms
	return &desktopHelperRuntime{
		coord:       coord,
		lifecycle:   lifecycle,
		participant: newParticipantHelper(),
		limiter:     limiter,
	}
}

func (d *Desktop) onRoomSnapshotForHelper(target, token string, raw []byte) {
	if d.helperRT == nil || d.helperRT.participant == nil {
		return
	}
	consentOK := d.SystemAConsentAllowed()
	d.helperRT.mu.Lock()
	exiting := d.helperRT.exiting
	p := d.helperRT.participant
	d.helperRT.mu.Unlock()
	p.sync(consentOK, exiting, target, token, raw)
}

func (d *Desktop) stopParticipantHelper(reason string) {
	if d.helperRT != nil && d.helperRT.participant != nil {
		d.helperRT.participant.stop(reason)
	}
}

func (d *Desktop) helperStatus(rooms *room.Store) DesktopHelperStatus {
	platform := helper.Platform(runtime.GOOS)
	consentSt := SystemAConsentStatus{}
	if d.consent != nil {
		consentSt = d.consent.Status()
	}
	activeRoom, activeMovie := false, false
	hostOn := false
	if rooms != nil {
		activeRoom, activeMovie = rooms.ActiveState()
		hostOn = rooms.SystemAEnabled()
	}
	d.mu.Lock()
	joinedRemote := d.token != ""
	d.mu.Unlock()
	inRoom := activeRoom || joinedRemote

	var dec helper.SystemADecision
	var enf helper.EnforcementReport
	running := false
	workerPID := 0
	workerInJob := false
	workerSystemB := false
	var workerCaps helper.ResourceCaps
	workerErr := ""
	if d.helperRT != nil {
		d.helperRT.mu.Lock()
		exiting := d.helperRT.exiting
		d.helperRT.coord.SetRoomState(helper.RoomPolicyState{
			ActiveRoom:         inRoom && !exiting,
			HostSystemAEnabled: hostOn,
			ActiveMovie:        activeMovie && !exiting,
		})
		d.helperRT.coord.SetLocalState(helper.LocalRuntimeState{
			Client: helper.ClientDescriptor{
				ID:                  "desktop-local",
				Platform:            platform,
				Runtime:             helper.RuntimeNative,
				ProtocolVersion:     helper.ProtocolVersion,
				SystemAConsent:      consentSt.Accepted,
				ActiveRoom:          inRoom && !exiting,
				JoinedAsParticipant: inRoom && !exiting,
			},
			Exiting: exiting,
		})
		dec = d.helperRT.coord.EvaluateSystemA()
		enf = d.helperRT.limiter.Report()
		running = d.helperRT.lifecycle.Running()
		part := d.helperRT.participant
		d.helperRT.mu.Unlock()
		if part != nil {
			pr, ppid, pinJob, psysB, pcaps, perr := part.status()
			if pr {
				running = true
				workerPID = ppid
				workerInJob = pinJob
				workerSystemB = psysB
				workerCaps = pcaps
			}
			workerErr = perr
		}
	}
	el := helper.EvaluateEligibility(helper.ClientDescriptor{
		Platform:        platform,
		Runtime:         helper.RuntimeNative,
		ProtocolVersion: helper.ProtocolVersion,
		SystemAConsent:  consentSt.Accepted,
	})
	_, workerPresent, workerNote := discoverHelperWorkerBinary()
	return DesktopHelperStatus{
		Platform:              platform,
		Runtime:               helper.RuntimeNative,
		ConsentAccepted:       consentSt.Accepted,
		ConsentSource:         consentSt.Source,
		Eligible:              el.SystemAEligible,
		ParticipantCanDisable: false,
		WorkerBinaryPresent:   workerPresent,
		WorkerBinaryNote:      workerNote,
		WorkersRunning:        running,
		WorkerPID:             workerPID,
		WorkerInJobObject:     workerInJob,
		WorkerSystemBMode:     workerSystemB,
		WorkerAppliedCaps:     workerCaps,
		WorkerError:           workerErr,
		Decision:              dec,
		Enforcement:           enf,
		ExitNote:              "Closing, leaving the room, or uninstalling VibeSync stops System A eligibility immediately; no remote party can prevent exit.",
	}
}

func (d *Desktop) stopHelperForExit(reason string) {
	if d.helperRT != nil {
		d.helperRT.mu.Lock()
		d.helperRT.exiting = true
		part := d.helperRT.participant
		_ = d.helperRT.coord.LeaveOrClose(reason)
		d.helperRT.mu.Unlock()
		if part != nil {
			part.stop(reason)
		}
	}
}

func (d *Desktop) writeDesktopHelperStatus(w http.ResponseWriter) {
	writeJSON(w, http.StatusOK, d.helperStatus(d.rooms))
}
