package helper

import (
	"context"
	"strings"
	"sync"
)

// IdleReason classifies why System A is idle or eligible to run (FR-169).
type IdleReason string

const (
	IdleActiveEligible   IdleReason = "active-eligible"
	IdleOutsideRoom      IdleReason = "outside-room"
	IdleHostDisabled     IdleReason = "host-disabled"
	IdleClientIneligible IdleReason = "client-ineligible"
	IdleFuturePlatform   IdleReason = "platform-future"
	IdleConsentRequired  IdleReason = "consent-required"
	IdleNoActiveMovie    IdleReason = "no-active-movie"
	IdleVersionMismatch  IdleReason = "version-mismatch"
	IdleExiting          IdleReason = "exiting"
	IdleTaskInvalid      IdleReason = "task-invalid"
)

// RoomPolicyState captures authoritative room state supplied by the Go room store.
type RoomPolicyState struct {
	ActiveRoom         bool   `json:"activeRoom"`
	HostSystemAEnabled bool   `json:"hostSystemAEnabled"`
	ActiveMovie        bool   `json:"activeMovie"`
	MovieID            string `json:"movieId,omitempty"`
	ActiveGeneration   uint64 `json:"activeGeneration,omitempty"`
	RoomEpoch          uint64 `json:"roomEpoch"`
}

// LocalRuntimeState captures local participant context independently of OS APIs.
type LocalRuntimeState struct {
	Client        ClientDescriptor `json:"client"`
	CaptureActive bool             `json:"captureActive"`
	SystemBActive bool             `json:"systemBActive"`
	Exiting       bool             `json:"exiting"`
}

// SystemADecision records the coordinator's idle/eligibility evaluation and guarantees
// that participant mic/camera capture and System B tasks remain unaffected.
type SystemADecision struct {
	ShouldRun         bool         `json:"shouldRun"`
	Reason            IdleReason   `json:"reason"`
	Caps              ResourceCaps `json:"caps"`
	CaptureUnaffected bool         `json:"captureUnaffected"`
	SystemBUnaffected bool         `json:"systemBUnaffected"`
	Notice            string       `json:"notice,omitempty"`
}

// Coordinator enforces host-only System A policy (FR-165), strict idle gating (FR-169),
// and OS-neutral adapter orchestration (FR-185) without claiming room owner authority (FR-180).
type Coordinator struct {
	mu          sync.Mutex
	adapters    PlatformAdapters
	resources   *ResourceManager
	hostEnabled bool // ALWAYS defaults OFF (FR-165)
	roomState   RoomPolicyState
	localState  LocalRuntimeState
	activeTask  *TaskAssignment
	lastReason  IdleReason
}

// NewCoordinator constructs a Coordinator with System A defaulting strictly OFF.
func NewCoordinator(adapters PlatformAdapters, resources *ResourceManager) (*Coordinator, error) {
	if err := adapters.Validate(); err != nil {
		return nil, err
	}
	if resources == nil {
		resources = NewResourceManager()
	}
	return &Coordinator{
		adapters:   adapters,
		resources:  resources,
		lastReason: IdleOutsideRoom,
	}, nil
}

// HostEnabled returns the current host-controlled System A policy (defaults false).
func (c *Coordinator) HostEnabled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hostEnabled
}

// SetHostEnabled updates System A policy strictly when invoked by the room host (FR-165, FR-180).
// Disabling immediately stops any active System A helper work without affecting capture or System B.
func (c *Coordinator) SetHostEnabled(isHost bool, enabled bool) error {
	if !isHost {
		return ErrHostOnly
	}
	c.mu.Lock()
	c.hostEnabled = enabled
	c.roomState.HostSystemAEnabled = enabled
	shouldStop := !enabled
	c.mu.Unlock()
	if shouldStop {
		c.stopSystemABestEffort("host-disabled")
	}
	return nil
}

// UpdateState updates authoritative room and local participant snapshots.
func (c *Coordinator) UpdateState(room RoomPolicyState, local LocalRuntimeState) {
	c.mu.Lock()
	room.HostSystemAEnabled = room.HostSystemAEnabled && c.hostEnabled
	c.roomState = room
	c.localState = local
	c.mu.Unlock()
}

// SetRoomState updates room state from the authoritative host policy and movie status.
func (c *Coordinator) SetRoomState(room RoomPolicyState) {
	c.mu.Lock()
	c.roomState = room
	c.hostEnabled = room.HostSystemAEnabled
	c.mu.Unlock()
}

// SetLocalState updates local client metadata and unrelated capture/System B flags.
func (c *Coordinator) SetLocalState(local LocalRuntimeState) {
	c.mu.Lock()
	c.localState = local
	c.mu.Unlock()
}

// EvaluateSystemA computes whether System A may run under FR-165 and FR-169.
func (c *Coordinator) EvaluateSystemA() SystemADecision {
	c.mu.Lock()
	room := c.roomState
	local := c.localState
	hostOn := c.hostEnabled && room.HostSystemAEnabled
	c.mu.Unlock()

	decision := SystemADecision{
		Caps:              c.resources.SystemACaps(),
		CaptureUnaffected: true,
		SystemBUnaffected: true,
	}

	if local.Exiting {
		decision.Reason = IdleExiting
		return decision
	}
	if !room.ActiveRoom || !local.Client.ActiveRoom || !local.Client.JoinedAsParticipant {
		decision.Reason = IdleOutsideRoom
		return decision
	}
	if !hostOn {
		decision.Reason = IdleHostDisabled
		return decision
	}
	if local.Client.ProtocolVersion != 0 && local.Client.ProtocolVersion != ProtocolVersion {
		decision.Reason = IdleVersionMismatch
		return decision
	}

	// Read authoritative consent via platform adapter before trusting descriptor flag.
	consent, err := c.adapters.Consent.Status()
	local.Client.SystemAConsent = err == nil && consent.Accepted && consent.Version >= 1
	el := EvaluateEligibility(local.Client)
	if el.FuturePlatform {
		decision.Reason = IdleFuturePlatform
		decision.Notice = "Native macOS/Linux helper runtime is planned for a future release."
		return decision
	}
	if el.BlockedPolicy {
		decision.Reason = IdleClientIneligible
		decision.Notice = el.Reason
		return decision
	}
	if !el.SystemAEligible {
		decision.Reason = IdleConsentRequired
		if err != nil {
			decision.Notice = err.Error()
		}
		return decision
	}
	if !room.ActiveMovie || room.MovieID == "" {
		decision.Reason = IdleNoActiveMovie
		return decision
	}

	decision.ShouldRun = true
	decision.Reason = IdleActiveEligible
	return decision
}

// Reconcile enforces the idle gate against the platform lifecycle and limiter adapters.
// Invalid, mismatched, or forged tasks are rejected without starting helper work.
func (c *Coordinator) Reconcile(ctx context.Context, task *TaskAssignment) SystemADecision {
	decision := c.EvaluateSystemA()
	if !decision.ShouldRun {
		c.stopSystemABestEffort(string(decision.Reason))
		c.setLastReason(decision.Reason)
		return decision
	}
	if task == nil || !c.validTask(*task) {
		decision.ShouldRun = false
		decision.Reason = IdleTaskInvalid
		c.stopSystemABestEffort(string(decision.Reason))
		c.setLastReason(decision.Reason)
		return decision
	}
	caps := decision.Caps
	if task.Caps.MaxCPUPercent > 0 && task.Caps.MaxCPUPercent < caps.MaxCPUPercent {
		caps.MaxCPUPercent = task.Caps.MaxCPUPercent
	}
	if task.Caps.MaxRAMBytes > 0 && task.Caps.MaxRAMBytes < caps.MaxRAMBytes {
		caps.MaxRAMBytes = task.Caps.MaxRAMBytes
	}
	if task.Caps.MaxUploadMbps > 0 && task.Caps.MaxUploadMbps < caps.MaxUploadMbps {
		caps.MaxUploadMbps = task.Caps.MaxUploadMbps
	}
	if err := c.resources.ValidateSystemARequest(task.Caps); err != nil {
		decision.ShouldRun = false
		decision.Reason = IdleTaskInvalid
		decision.Notice = err.Error()
		c.stopSystemABestEffort("cap-exceeded")
		c.setLastReason(decision.Reason)
		return decision
	}
	if err := c.adapters.Limiter.ApplySystemACaps(caps); err != nil {
		decision.ShouldRun = false
		decision.Reason = IdleTaskInvalid
		decision.Notice = err.Error()
		c.stopSystemABestEffort("limiter-error")
		c.setLastReason(decision.Reason)
		return decision
	}
	bounded := *task
	bounded.Caps = caps
	bounded.Role = HelperRole
	c.mu.Lock()
	prev := c.activeTask
	c.mu.Unlock()
	if prev != nil && (prev.TaskID != bounded.TaskID || prev.MovieID != bounded.MovieID || prev.Generation != bounded.Generation) && c.adapters.Lifecycle.Running() {
		c.stopSystemABestEffort("task-replaced")
	}
	if err := c.adapters.Lifecycle.StartSystemA(ctx, bounded); err != nil {
		decision.ShouldRun = false
		decision.Reason = IdleTaskInvalid
		decision.Notice = err.Error()
		c.stopSystemABestEffort("start-error")
		c.setLastReason(decision.Reason)
		return decision
	}
	c.mu.Lock()
	copied := bounded
	c.activeTask = &copied
	c.lastReason = IdleActiveEligible
	c.mu.Unlock()
	decision.Caps = caps
	return decision
}

// LeaveOrClose transitions immediately to idle and stops System A without ever
// blocking exit or interfering with capture or System B (FR-164, FR-169).
func (c *Coordinator) LeaveOrClose(reason string) SystemADecision {
	if strings.TrimSpace(reason) == "" {
		reason = "room-left"
	}
	c.mu.Lock()
	c.roomState.ActiveRoom = false
	c.roomState.ActiveMovie = false
	c.roomState.MovieID = ""
	c.localState.Client.ActiveRoom = false
	c.localState.Client.JoinedAsParticipant = false
	c.localState.Exiting = true
	c.lastReason = IdleExiting
	c.mu.Unlock()

	errMsg := c.stopSystemABestEffort(reason)
	return SystemADecision{
		ShouldRun:         false,
		Reason:            IdleExiting,
		Caps:              c.resources.SystemACaps(),
		CaptureUnaffected: true,
		SystemBUnaffected: true,
		Notice:            errMsg,
	}
}

func (c *Coordinator) validTask(task TaskAssignment) bool {
	c.mu.Lock()
	room := c.roomState
	c.mu.Unlock()
	if !validIdentifier(task.TaskID, MaxTaskIDLen) {
		return false
	}
	if task.ProtocolVersion != ProtocolVersion || task.System != SystemA {
		return false
	}
	if task.Kind != TaskMovieRelay && task.Kind != TaskAudioRelay {
		return false
	}
	if strings.ToLower(strings.TrimSpace(task.Role)) != HelperRole {
		return false
	}
	if task.RoomEpoch == 0 || task.RoomEpoch != room.RoomEpoch || task.MovieID == "" || task.MovieID != room.MovieID {
		return false
	}
	if room.ActiveGeneration > 0 && task.Generation != room.ActiveGeneration {
		return false
	}
	return true
}

func (c *Coordinator) setLastReason(r IdleReason) {
	c.mu.Lock()
	c.lastReason = r
	c.mu.Unlock()
}

func (c *Coordinator) stopSystemABestEffort(reason string) string {
	c.mu.Lock()
	c.activeTask = nil
	c.mu.Unlock()
	c.resources.ClearSystemA()
	var msgs []string
	if err := c.adapters.Lifecycle.StopSystemA(reason); err != nil {
		msgs = append(msgs, err.Error())
	}
	if err := c.adapters.Limiter.Release(); err != nil {
		msgs = append(msgs, err.Error())
	}
	return strings.Join(msgs, "; ")
}
