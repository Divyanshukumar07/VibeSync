package helper

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	MaxSystemBTasks        = 64
	MaxSystemBWeight       = 10000.0
	MaxSystemBRAMBytes     = int64(64) * 1024 * 1024 * 1024 // 64 GiB sanity bound
	MaxSystemBUploadMbps   = 10000
	MaxSystemBScopesPerReq = 8
)

var (
	ErrTaskNotFound     = errors.New("System B task was not found.")
	ErrTaskForbidden    = errors.New("You are not authorized to act on this System B task.")
	ErrInvalidTaskState = errors.New("This task cannot transition from its current status.")
	ErrInvalidScope     = errors.New("Select one or more supported System B service scopes.")
	ErrInvalidWeight    = errors.New("Task weights must be finite positive numbers.")
	ErrTaskLimitReached = errors.New("Maximum System B task limit reached for this room.")
	ErrTaskOverlap      = errors.New("Participant already has an active or pending task covering one of those scopes.")
	ErrReconsentNeeded  = errors.New("Expanded scope or increased commitment requires fresh participant acceptance.")
)

// ServiceScope enumerates explicit consent-based System B worker responsibilities (FR-170..174).
type ServiceScope string

const (
	ScopeMovieRelay        ServiceScope = "movie-relay"
	ScopeFullMovieRelay    ServiceScope = "full-movie-relay"
	ScopePartialMovieRelay ServiceScope = "partial-movie-relay"
	ScopeAudioRelay        ServiceScope = "audio-relay"
	ScopeFFmpegCompat      ServiceScope = "ffmpeg-compat"
	ScopeCameraForward     ServiceScope = "camera-forward"
	ScopeMicForward        ServiceScope = "mic-forward"
	ScopeChatDelivery      ServiceScope = "chat-delivery"
)

func ValidServiceScope(s ServiceScope) bool {
	switch s {
	case ScopeMovieRelay, ScopeFullMovieRelay, ScopePartialMovieRelay, ScopeAudioRelay, ScopeFFmpegCompat, ScopeCameraForward, ScopeMicForward, ScopeChatDelivery:
		return true
	}
	return false
}

var allServiceScopes = []ServiceScope{
	ScopeMovieRelay,
	ScopeFullMovieRelay,
	ScopePartialMovieRelay,
	ScopeAudioRelay,
	ScopeFFmpegCompat,
	ScopeCameraForward,
	ScopeMicForward,
	ScopeChatDelivery,
}

// TaskStatus truthfully tracks each System B agreement lifecycle (never fabricates active workers).
type TaskStatus string

const (
	StatusProposed    TaskStatus = "proposed"
	StatusAccepted    TaskStatus = "accepted"
	StatusRejected    TaskStatus = "rejected"
	StatusWithdrawn   TaskStatus = "withdrawn"
	StatusCancelled   TaskStatus = "cancelled"
	StatusUnavailable TaskStatus = "unavailable"
)

// DistributionMode controls Equal vs Custom weight allocation across accepted helpers (FR-172).
type DistributionMode string

const (
	DistEqual  DistributionMode = "equal"
	DistCustom DistributionMode = "custom"
)

// SystemBCommitment records separately accepted resource bounds independent of System A caps (FR-174).
type SystemBCommitment struct {
	MaxCPUPercent int   `json:"maxCpuPercent"`
	MaxRAMBytes   int64 `json:"maxRamBytes"`
	MaxUploadMbps int   `json:"maxUploadMbps"`
}

func (c SystemBCommitment) Valid() bool {
	return c.MaxCPUPercent > 0 && c.MaxCPUPercent <= 100 &&
		c.MaxRAMBytes > 0 && c.MaxRAMBytes <= MaxSystemBRAMBytes &&
		c.MaxUploadMbps > 0 && c.MaxUploadMbps <= MaxSystemBUploadMbps
}

// exceeds reports whether c expands any dimension beyond accepted.
func (c SystemBCommitment) exceeds(accepted SystemBCommitment) bool {
	return c.MaxCPUPercent > accepted.MaxCPUPercent ||
		c.MaxRAMBytes > accepted.MaxRAMBytes ||
		c.MaxUploadMbps > accepted.MaxUploadMbps
}

// SystemBTask represents one explicit host-proposed, participant-consented System B agreement.
// WorkerRunning is always false until real multi-PC worker processes exist (no fake telemetry).
type SystemBTask struct {
	ID                   string            `json:"id"`
	HelperID             string            `json:"helperId"`
	HelperName           string            `json:"helperName"`
	Scopes               []ServiceScope    `json:"scopes"`
	AcceptedScopes       []ServiceScope    `json:"acceptedScopes,omitempty"`
	Commitment           SystemBCommitment `json:"commitment"`
	AcceptedCommitment   SystemBCommitment `json:"acceptedCommitment,omitempty"`
	Status               TaskStatus        `json:"status"`
	Weight               float64           `json:"weight,omitempty"`
	NormalizedSharePct   float64           `json:"normalizedSharePct,omitempty"`
	ScopeSharesPct       map[string]float64 `json:"scopeSharesPct,omitempty"`
	WorkerRunning        bool              `json:"workerRunning"` // honest invariant: false without worker runtime
	RequiresFreshConsent bool              `json:"requiresFreshConsent,omitempty"`
	Version              uint64            `json:"version"`
	UpdatedAtUnix        int64             `json:"updatedAtUnix"`
	Notice               string            `json:"notice,omitempty"`
}

// ScopeDistribution captures the normalized 100% assignment for one System B service (FR-172).
type ScopeDistribution struct {
	Scope     ServiceScope       `json:"scope"`
	Mode      DistributionMode   `json:"mode"`
	SharesPct map[string]float64 `json:"sharesPct,omitempty"` // taskID -> % summing to 100.0
	TotalPct  float64            `json:"totalPct"`
}

// ServiceStatus reports honest post-disconnect/runtime availability for one System B scope (FR-176, FR-177).
// MovieInterrupted is always false: camera/mic helper loss never stops movie playback.
type ServiceStatus struct {
	Scope            ServiceScope `json:"scope"`
	State            string       `json:"state"` // "available" | "degraded" | "unavailable"
	CoveredPct       float64      `json:"coveredPct"`
	AcceptedHelpers  int          `json:"acceptedHelpers"`
	RemainingMbps    int          `json:"remainingMbps"`
	FallbackToHost   bool         `json:"fallbackToHost,omitempty"`
	MovieInterrupted bool         `json:"movieInterrupted"` // always false invariant (FR-177)
	Notice           string       `json:"notice,omitempty"`
}

// ConcurrentHelperView exposes System A and System B separately with independence invariants (FR-179).
type ConcurrentHelperView struct {
	SystemAEnabled        bool                         `json:"systemAEnabled"`
	SystemACaps           ResourceCaps                 `json:"systemACaps"`
	SystemAWorkersRunning bool                         `json:"systemAWorkersRunning"`
	SystemBTasks          []SystemBTask                `json:"systemBTasks,omitempty"`
	SystemBWorkersRunning bool                         `json:"systemBWorkersRunning"`
	Distributions         map[string]ScopeDistribution `json:"distributions,omitempty"`
	Services              []ServiceStatus              `json:"services,omitempty"`
	Notices               []string                     `json:"notices,omitempty"`
	IndependentControl    bool                         `json:"independentControl"` // true: toggling A never stops B
	IndependentCaps       bool                         `json:"independentCaps"`    // true: A caps never cap B
}

type scopeDistConfig struct {
	mode    DistributionMode
	weights map[string]float64 // taskID -> positive custom weight
}

// SystemBManager owns explicit consent-based System B tasks, Equal/Custom weight
// normalization, dynamic scope/share adjustments, disconnect redistribution,
// and strict System A independence.
type SystemBManager struct {
	mu       sync.Mutex
	tasks    map[string]*SystemBTask
	dists    map[ServiceScope]scopeDistConfig
	services map[ServiceScope]ServiceStatus
	nextVer  uint64
}

func NewSystemBManager() *SystemBManager {
	return &SystemBManager{
		tasks:    make(map[string]*SystemBTask),
		dists:    make(map[ServiceScope]scopeDistConfig),
		services: make(map[ServiceScope]ServiceStatus),
	}
}

func newTaskID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "sb-" + hex.EncodeToString(b[:])
}

func canonicalScopes(raw []ServiceScope) ([]ServiceScope, error) {
	if len(raw) == 0 || len(raw) > MaxSystemBScopesPerReq {
		return nil, ErrInvalidScope
	}
	seen := make(map[ServiceScope]bool, len(raw))
	out := make([]ServiceScope, 0, len(raw))
	for _, s := range raw {
		norm := ServiceScope(strings.ToLower(strings.TrimSpace(string(s))))
		if !ValidServiceScope(norm) {
			return nil, ErrInvalidScope
		}
		if !seen[norm] {
			seen[norm] = true
			out = append(out, norm)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}

func hasScope(scopes []ServiceScope, target ServiceScope) bool {
	for _, s := range scopes {
		if s == target {
			return true
		}
	}
	return false
}

func isSubset(sub, sup []ServiceScope) bool {
	for _, s := range sub {
		if !hasScope(sup, s) {
			return false
		}
	}
	return true
}

func cloneTask(t *SystemBTask) SystemBTask {
	cp := *t
	cp.Scopes = append([]ServiceScope(nil), t.Scopes...)
	if len(t.AcceptedScopes) > 0 {
		cp.AcceptedScopes = append([]ServiceScope(nil), t.AcceptedScopes...)
	}
	if len(t.ScopeSharesPct) > 0 {
		cp.ScopeSharesPct = make(map[string]float64, len(t.ScopeSharesPct))
		for k, v := range t.ScopeSharesPct {
			cp.ScopeSharesPct[k] = v
		}
	}
	cp.WorkerRunning = false // honest invariant until live worker transport exists
	return cp
}

// ProposeTask creates a new System B proposal strictly in StatusProposed (FR-171, BR-030).
// No resources or shares are allocated until the target participant explicitly accepts.
func (m *SystemBManager) ProposeTask(isHost bool, helperID, helperName string, scopes []ServiceScope, commitment SystemBCommitment, now time.Time) (SystemBTask, error) {
	if !isHost {
		return SystemBTask{}, ErrHostOnly
	}
	if !validIdentifier(helperID, MaxClientIDLen) {
		return SystemBTask{}, ErrInvalidTask
	}
	cleanScopes, err := canonicalScopes(scopes)
	if err != nil {
		return SystemBTask{}, err
	}
	if !commitment.Valid() {
		return SystemBTask{}, ErrCapExceeded
	}
	name := strings.TrimSpace(helperName)
	if name == "" {
		name = helperID
	}
	if len(name) > 48 {
		name = name[:48]
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.tasks) >= MaxSystemBTasks {
		return SystemBTask{}, ErrTaskLimitReached
	}
	for _, existing := range m.tasks {
		if existing.HelperID == helperID && (existing.Status == StatusProposed || existing.Status == StatusAccepted) {
			for _, sc := range cleanScopes {
				if hasScope(existing.Scopes, sc) {
					return SystemBTask{}, ErrTaskOverlap
				}
			}
		}
	}
	m.nextVer++
	t := &SystemBTask{
		ID:            newTaskID(),
		HelperID:      helperID,
		HelperName:    name,
		Scopes:        cleanScopes,
		Commitment:    commitment,
		Status:        StatusProposed,
		Weight:        1,
		WorkerRunning: false,
		Version:       m.nextVer,
		UpdatedAtUnix: now.Unix(),
		Notice:        "Awaiting explicit participant acceptance; no worker is running yet.",
	}
	m.tasks[t.ID] = t
	return cloneTask(t), nil
}

// RespondTask records explicit participant Accept or Reject (FR-171).
// Only the exact target helperID may respond, and only while StatusProposed.
// Rejected, withdrawn, or cancelled tasks can never be silently re-enabled.
func (m *SystemBManager) RespondTask(actorID, taskID string, accept bool, now time.Time) (SystemBTask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.tasks[taskID]
	if t == nil {
		return SystemBTask{}, ErrTaskNotFound
	}
	if actorID == "" || t.HelperID != actorID {
		return SystemBTask{}, ErrTaskForbidden
	}
	if t.Status != StatusProposed {
		return SystemBTask{}, ErrInvalidTaskState
	}
	m.nextVer++
	t.Version = m.nextVer
	t.UpdatedAtUnix = now.Unix()
	t.RequiresFreshConsent = false
	if accept {
		t.Status = StatusAccepted
		t.AcceptedScopes = append([]ServiceScope(nil), t.Scopes...)
		t.AcceptedCommitment = t.Commitment
		hasExec := false
		for _, sc := range t.Scopes {
			if isExecutableSystemBScope(sc) {
				hasExec = true
				break
			}
		}
		if hasExec {
			t.Notice = "Accepted; eligible for native helper movie/audio relay and chat digest verification (direct host delivers chat to recipients)."
		} else {
			t.Notice = "Accepted; control-plane only (camera/mic/FFmpeg forwarder workers not yet implemented)."
		}
		for _, sc := range t.Scopes {
			delete(m.services, sc)
		}
	} else {
		t.Status = StatusRejected
		t.AcceptedScopes = nil
		t.AcceptedCommitment = SystemBCommitment{}
		t.NormalizedSharePct = 0
		t.ScopeSharesPct = nil
		t.Notice = "Rejected by participant; continues watching normally."
	}
	m.recomputeAllLocked()
	return cloneTask(t), nil
}

// WithdrawTask lets a participant withdraw consent at any time while continuing to watch (FR-171, BR-030).
func (m *SystemBManager) WithdrawTask(actorID, taskID, reason string, now time.Time) (SystemBTask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.tasks[taskID]
	if t == nil {
		return SystemBTask{}, ErrTaskNotFound
	}
	if actorID == "" || t.HelperID != actorID {
		return SystemBTask{}, ErrTaskForbidden
	}
	if t.Status != StatusProposed && t.Status != StatusAccepted {
		return SystemBTask{}, ErrInvalidTaskState
	}
	m.nextVer++
	t.Version = m.nextVer
	t.UpdatedAtUnix = now.Unix()
	t.Status = StatusWithdrawn
	t.NormalizedSharePct = 0
	t.ScopeSharesPct = nil
	t.RequiresFreshConsent = false
	if strings.TrimSpace(reason) == "" {
		reason = "Withdrawn by participant; continues watching normally."
	}
	t.Notice = reason
	m.recomputeAllLocked()
	return cloneTask(t), nil
}

// CancelTask lets the host cancel a proposed or accepted task and rebalance remaining helpers.
func (m *SystemBManager) CancelTask(isHost bool, taskID, reason string, now time.Time) (SystemBTask, error) {
	if !isHost {
		return SystemBTask{}, ErrHostOnly
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.tasks[taskID]
	if t == nil {
		return SystemBTask{}, ErrTaskNotFound
	}
	if t.Status != StatusProposed && t.Status != StatusAccepted {
		return SystemBTask{}, ErrInvalidTaskState
	}
	m.nextVer++
	t.Version = m.nextVer
	t.UpdatedAtUnix = now.Unix()
	t.Status = StatusCancelled
	t.NormalizedSharePct = 0
	t.ScopeSharesPct = nil
	t.RequiresFreshConsent = false
	if strings.TrimSpace(reason) == "" {
		reason = "Cancelled by host."
	}
	t.Notice = reason
	m.recomputeAllLocked()
	return cloneTask(t), nil
}

// SetDistribution configures Equal or Custom weight normalization (summing to 100%)
// strictly over ACCEPTED tasks containing scope (FR-172, AC-081).
func (m *SystemBManager) SetDistribution(isHost bool, scope ServiceScope, mode DistributionMode, customWeights map[string]float64) (ScopeDistribution, error) {
	if !isHost {
		return ScopeDistribution{}, ErrHostOnly
	}
	scope = ServiceScope(strings.ToLower(strings.TrimSpace(string(scope))))
	if !ValidServiceScope(scope) {
		return ScopeDistribution{}, ErrInvalidScope
	}
	mode = DistributionMode(strings.ToLower(strings.TrimSpace(string(mode))))
	if mode != DistEqual && mode != DistCustom {
		return ScopeDistribution{}, ErrInvalidTask
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	eligible := m.acceptedForScopeLocked(scope)
	if len(eligible) == 0 {
		m.dists[scope] = scopeDistConfig{mode: mode}
		return ScopeDistribution{Scope: scope, Mode: mode, TotalPct: 0}, nil
	}
	cfg := scopeDistConfig{mode: mode}
	if mode == DistCustom {
		cfg.weights = make(map[string]float64, len(eligible))
		eligibleSet := make(map[string]bool, len(eligible))
		for _, t := range eligible {
			eligibleSet[t.ID] = true
		}
		for tid, w := range customWeights {
			if !eligibleSet[tid] {
				return ScopeDistribution{}, ErrInvalidTaskState
			}
			if math.IsNaN(w) || math.IsInf(w, 0) || w <= 0 || w > MaxSystemBWeight {
				return ScopeDistribution{}, ErrInvalidWeight
			}
			cfg.weights[tid] = w
		}
		for _, t := range eligible {
			if cfg.weights[t.ID] <= 0 {
				return ScopeDistribution{}, ErrInvalidWeight
			}
		}
	}
	m.dists[scope] = cfg
	dist := m.recomputeAllLocked()
	return dist[string(scope)], nil
}

// AdjustTask dynamically narrows scope (e.g., to camera-only), lowers commitment, or adjusts weight
// without interrupting playback (FR-173, AC-082). Adding any new scope or increasing commitment
// beyond what was accepted reverts the task to StatusProposed and requires fresh consent (FR-171, BR-030).
func (m *SystemBManager) AdjustTask(isHost bool, taskID string, newScopes []ServiceScope, newCommitment *SystemBCommitment, newWeight *float64, now time.Time) (SystemBTask, error) {
	if !isHost {
		return SystemBTask{}, ErrHostOnly
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.tasks[taskID]
	if t == nil {
		return SystemBTask{}, ErrTaskNotFound
	}
	if t.Status != StatusAccepted && t.Status != StatusProposed {
		return SystemBTask{}, ErrInvalidTaskState
	}

	expanded := false
	nextScopes := t.Scopes
	if len(newScopes) > 0 {
		clean, err := canonicalScopes(newScopes)
		if err != nil {
			return SystemBTask{}, err
		}
		if t.Status == StatusAccepted && !isSubset(clean, t.AcceptedScopes) {
			expanded = true
		}
		nextScopes = clean
	}
	nextCommit := t.Commitment
	if newCommitment != nil {
		if !newCommitment.Valid() {
			return SystemBTask{}, ErrCapExceeded
		}
		if t.Status == StatusAccepted && newCommitment.exceeds(t.AcceptedCommitment) {
			expanded = true
		}
		nextCommit = *newCommitment
	}
	if newWeight != nil {
		if math.IsNaN(*newWeight) || math.IsInf(*newWeight, 0) || *newWeight <= 0 || *newWeight > MaxSystemBWeight {
			return SystemBTask{}, ErrInvalidWeight
		}
		t.Weight = *newWeight
	}

	m.nextVer++
	t.Version = m.nextVer
	t.UpdatedAtUnix = now.Unix()
	t.Scopes = nextScopes
	t.Commitment = nextCommit
	if expanded {
		t.Status = StatusProposed
		t.RequiresFreshConsent = true
		t.NormalizedSharePct = 0
		t.ScopeSharesPct = nil
		t.Notice = ErrReconsentNeeded.Error()
	} else if t.Status == StatusAccepted {
		if newWeight != nil {
			for sc, cfg := range m.dists {
				if cfg.mode == DistCustom && hasScope(nextScopes, sc) {
					if cfg.weights == nil {
						cfg.weights = make(map[string]float64)
					}
					cfg.weights[t.ID] = *newWeight
					m.dists[sc] = cfg
				}
			}
		}
		t.Notice = "Adjusted within accepted scope & commitment; movie playback unaffected."
	}
	m.recomputeAllLocked()
	return cloneTask(t), nil
}

// OnMemberRemoved cancels all proposed/accepted assignments for a departing or kicked participant
// and rebalances remaining accepted helpers (FR-171, BR-030, AC-091).
func (m *SystemBManager) OnMemberRemoved(helperID, reason string, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if strings.TrimSpace(reason) == "" {
		reason = "Participant left or was removed; assignment cancelled."
	}
	changed := false
	for _, t := range m.tasks {
		if t.HelperID == helperID && (t.Status == StatusProposed || t.Status == StatusAccepted) {
			m.nextVer++
			t.Version = m.nextVer
			t.UpdatedAtUnix = now.Unix()
			t.Status = StatusCancelled
			t.NormalizedSharePct = 0
			t.ScopeSharesPct = nil
			t.RequiresFreshConsent = false
			t.Notice = reason
			changed = true
		}
	}
	if changed {
		m.recomputeAllLocked()
	}
}

// isExecutableSystemBScope reports whether scope runs inside vibesync-helper.exe today
// (movie/audio relay and digest-sealed chat delivery). camera-forward, mic-forward, and
// ffmpeg-compat remain explicit control-plane/notice-only scopes until safe media workers exist.
func isRelayScope(sc ServiceScope) bool {
	return sc == ScopeMovieRelay || sc == ScopeFullMovieRelay || sc == ScopePartialMovieRelay || sc == ScopeAudioRelay
}

func isExecutableSystemBScope(sc ServiceScope) bool {
	return isRelayScope(sc) || sc == ScopeChatDelivery
}

// HasAcceptedChatScope reports whether helperID has an explicitly accepted chat-delivery task.
func (m *SystemBManager) HasAcceptedChatScope(helperID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tasks {
		if t.HelperID == helperID && t.Status == StatusAccepted && hasScope(t.Scopes, ScopeChatDelivery) {
			return true
		}
	}
	return false
}

// HasAnyAcceptedChat reports whether any participant has an accepted chat-delivery task.
func (m *SystemBManager) HasAnyAcceptedChat() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tasks {
		if t.Status == StatusAccepted && hasScope(t.Scopes, ScopeChatDelivery) {
			return true
		}
	}
	return false
}

// ChatShareWeight returns the normalized percentage weight (0..100) for helperID's accepted
// chat-delivery share (driving real Equal/Custom distribution, FR-049, FR-172).
func (m *SystemBManager) ChatShareWeight(helperID string) float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	best := 0.0
	for _, t := range m.tasks {
		if t.HelperID == helperID && t.Status == StatusAccepted && hasScope(t.Scopes, ScopeChatDelivery) {
			if pct := t.ScopeSharesPct[string(ScopeChatDelivery)]; pct > best {
				best = pct
			}
		}
	}
	return best
}

// HasAcceptedExecutableScope reports whether helperID has any accepted relay or chat-delivery task.
func (m *SystemBManager) HasAcceptedExecutableScope(helperID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tasks {
		if t.HelperID != helperID || t.Status != StatusAccepted {
			continue
		}
		for _, sc := range t.Scopes {
			if isExecutableSystemBScope(sc) {
				return true
			}
		}
	}
	return false
}

// HasAcceptedRelayScope reports whether helperID has an explicitly accepted System B task
// covering asset (never grants access for proposed/rejected/withdrawn/cancelled/unavailable tasks).
func (m *SystemBManager) HasAcceptedRelayScope(helperID, asset string) bool {
	isAudio := strings.HasPrefix(asset, "a") && len(asset) >= 3 && asset[1] >= '0' && asset[1] <= '7' && asset[2] == '-'
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tasks {
		if t.HelperID != helperID || t.Status != StatusAccepted {
			continue
		}
		for _, sc := range t.Scopes {
			if sc == ScopeMovieRelay || sc == ScopeFullMovieRelay || sc == ScopePartialMovieRelay {
				return true
			}
			if isAudio && sc == ScopeAudioRelay {
				return true
			}
		}
	}
	return false
}

// HasAnyAcceptedRelay reports whether any participant has an accepted executable System B relay task.
func (m *SystemBManager) HasAnyAcceptedRelay() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tasks {
		if t.Status != StatusAccepted {
			continue
		}
		for _, sc := range t.Scopes {
			if isRelayScope(sc) {
				return true
			}
		}
	}
	return false
}

// AcceptedRelayCommitment returns the merged independent resource commitment across helperID's
// accepted executable System B relay tasks (FR-174).
func (m *SystemBManager) AcceptedRelayCommitment(helperID string) (SystemBCommitment, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out SystemBCommitment
	found := false
	for _, t := range m.tasks {
		if t.HelperID != helperID || t.Status != StatusAccepted {
			continue
		}
		has := false
		for _, sc := range t.Scopes {
			if isExecutableSystemBScope(sc) {
				has = true
				break
			}
		}
		if !has {
			continue
		}
		found = true
		if t.AcceptedCommitment.MaxCPUPercent > out.MaxCPUPercent {
			out.MaxCPUPercent = t.AcceptedCommitment.MaxCPUPercent
		}
		if t.AcceptedCommitment.MaxRAMBytes > out.MaxRAMBytes {
			out.MaxRAMBytes = t.AcceptedCommitment.MaxRAMBytes
		}
		if t.AcceptedCommitment.MaxUploadMbps > out.MaxUploadMbps {
			out.MaxUploadMbps = t.AcceptedCommitment.MaxUploadMbps
		}
	}
	return out, found
}

// RelayShareWeight returns the normalized percentage weight (0..100) for helperID's accepted
// System B relay share, driving real Equal/Custom distribution inside PickAndRelaySegment (FR-172).
func (m *SystemBManager) RelayShareWeight(helperID, asset string) float64 {
	isAudio := strings.HasPrefix(asset, "a") && len(asset) >= 3 && asset[1] >= '0' && asset[1] <= '7' && asset[2] == '-'
	m.mu.Lock()
	defer m.mu.Unlock()
	best := 0.0
	for _, t := range m.tasks {
		if t.HelperID != helperID || t.Status != StatusAccepted {
			continue
		}
		for _, sc := range t.Scopes {
			if sc == ScopeMovieRelay || sc == ScopeFullMovieRelay || sc == ScopePartialMovieRelay || (isAudio && sc == ScopeAudioRelay) {
				if pct := t.ScopeSharesPct[string(sc)]; pct > best {
					best = pct
				}
			}
		}
	}
	return best
}

// AcceptedHelperCommitments returns the summed accepted System B resource commitments
// for helperID so combined A+B accounting prevents oversubscription (FR-175, BR-032).
func (m *SystemBManager) AcceptedHelperCommitments(helperID string) (cpu float64, ram int64, mbps float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tasks {
		if t.HelperID == helperID && t.Status == StatusAccepted {
			cpu += float64(t.AcceptedCommitment.MaxCPUPercent)
			ram += t.AcceptedCommitment.MaxRAMBytes
			mbps += float64(t.AcceptedCommitment.MaxUploadMbps)
		}
	}
	return cpu, ram, mbps
}

// RedistributeOnDisconnect marks helperID's active/proposed tasks unavailable and attempts
// to rebalance affected scopes strictly across remaining already-accepting online helpers
// within their accepted capacity — NEVER recruiting an unconsenting PC (FR-050, FR-176, FR-177).
// Affected camera/mic services that cannot be sustained report explicit "unavailable" / "degraded"
// status while guaranteeing MovieInterrupted == false.
func (m *SystemBManager) RedistributeOnDisconnect(helperID string, onlineEligible map[string]bool, hostFallbackMbps map[ServiceScope]int, reason string, now time.Time) []ServiceStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	if strings.TrimSpace(reason) == "" {
		reason = "Helper disconnected; attempted redistribution across already-accepting helpers only."
	}
	affectedLostMbps := make(map[ServiceScope]int)
	affected := make(map[ServiceScope]bool)
	for _, t := range m.tasks {
		if t.HelperID != helperID || (t.Status != StatusProposed && t.Status != StatusAccepted) {
			continue
		}
		wasAccepted := t.Status == StatusAccepted
		m.nextVer++
		t.Version = m.nextVer
		t.UpdatedAtUnix = now.Unix()
		t.Status = StatusUnavailable
		t.NormalizedSharePct = 0
		t.ScopeSharesPct = nil
		t.RequiresFreshConsent = false
		t.Notice = reason
		if wasAccepted {
			for _, sc := range t.Scopes {
				affected[sc] = true
				affectedLostMbps[sc] += t.AcceptedCommitment.MaxUploadMbps
			}
		}
	}
	if len(affected) == 0 {
		return nil
	}
	m.recomputeAllLocked()

	var updates []ServiceStatus
	for _, sc := range allServiceScopes {
		if !affected[sc] {
			continue
		}
		remaining := m.acceptedForScopeLocked(sc)
		usable := 0
		remMbps := 0
		for _, rt := range remaining {
			if onlineEligible != nil && !onlineEligible[rt.HelperID] {
				continue
			}
			usable++
			remMbps += rt.AcceptedCommitment.MaxUploadMbps
		}
		hostMbps := 0
		if hostFallbackMbps != nil {
			hostMbps = max(0, hostFallbackMbps[sc])
		}
		lost := max(1, affectedLostMbps[sc])
		totalCap := remMbps + hostMbps
		st := ServiceStatus{
			Scope:            sc,
			AcceptedHelpers:  usable,
			RemainingMbps:    remMbps,
			FallbackToHost:   hostMbps > 0 && usable == 0,
			MovieInterrupted: false,
		}
		switch {
		case totalCap >= lost && (usable > 0 || hostMbps >= lost):
			st.State = "available"
			st.CoveredPct = 100
			if usable > 0 {
				st.Notice = "Redistributed across remaining already-accepting helpers within capacity. Movie playback continues."
			} else {
				st.FallbackToHost = true
				st.Notice = "Helper lost; service sustained on safe host capacity. Movie playback continues."
			}
		case totalCap > 0:
			st.State = "degraded"
			st.CoveredPct = math.Round(math.Min(99.9, (float64(totalCap)/float64(lost))*1000)) / 10
			if sc == ScopeCameraForward || sc == ScopeMicForward {
				st.Notice = "Helper loss reduced camera/mic forwarding capacity; some feeds may be unavailable. Movie playback continues."
			} else {
				st.Notice = "Helper loss reduced capacity; remaining accepting helpers cover partial load. Movie playback continues."
			}
		default:
			st.State = "unavailable"
			st.CoveredPct = 0
			if sc == ScopeCameraForward || sc == ScopeMicForward {
				st.Notice = "Camera/microphone forwarding is unavailable due to helper loss or overload (no unconsenting PC recruited). Movie playback continues."
			} else {
				st.Notice = "Service is unavailable: no remaining accepting helpers and insufficient host capacity (no unconsenting PC recruited). Movie playback continues."
			}
		}
		m.services[sc] = st
		updates = append(updates, st)
	}
	return updates
}

// Clear resets all System B tasks, distributions, and service statuses on room end/shutdown.
func (m *SystemBManager) Clear() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tasks = make(map[string]*SystemBTask)
	m.dists = make(map[ServiceScope]scopeDistConfig)
	m.services = make(map[ServiceScope]ServiceStatus)
}

// Snapshot returns the concurrent System A + System B view (FR-179).
// If forMemberID != "", only tasks belonging to that member are returned (least privilege),
// while aggregate service-loss notices (FR-177) stay visible so affected viewers are informed.
func (m *SystemBManager) Snapshot(systemAEnabled bool, forMemberID string) ConcurrentHelperView {
	return m.SnapshotWithRuntime(systemAEnabled, false, nil, forMemberID)
}

// SnapshotWithRuntime includes truthful live worker flags when supervised workers are active.
// Only accepted executable relay tasks belonging to helpers with live workers report WorkerRunning=true.
func (m *SystemBManager) SnapshotWithRuntime(systemAEnabled, sysAWorkersRunning bool, liveRelayHelpers map[string]bool, forMemberID string) ConcurrentHelperView {
	m.mu.Lock()
	defer m.mu.Unlock()
	dists := m.recomputeAllLocked()
	anyBRunning := false
	for _, t := range m.tasks {
		if t.Status == StatusAccepted && liveRelayHelpers != nil && liveRelayHelpers[t.HelperID] {
			for _, sc := range t.Scopes {
				if isExecutableSystemBScope(sc) {
					anyBRunning = true
					break
				}
			}
		}
	}
	out := ConcurrentHelperView{
		SystemAEnabled:        systemAEnabled,
		SystemACaps:           SystemACaps(),
		SystemAWorkersRunning: sysAWorkersRunning,
		SystemBWorkersRunning: anyBRunning,
		IndependentControl:    true,
		IndependentCaps:       true,
	}
	if forMemberID == "" && len(dists) > 0 {
		out.Distributions = dists
	}
	for _, sc := range allServiceScopes {
		if st, ok := m.services[sc]; ok {
			out.Services = append(out.Services, st)
			if st.State == "degraded" || st.State == "unavailable" {
				if st.Notice != "" {
					out.Notices = append(out.Notices, st.Notice)
				}
			}
		}
	}
	for _, t := range m.tasks {
		if forMemberID != "" && t.HelperID != forMemberID {
			continue
		}
		cp := cloneTask(t)
		if cp.Status == StatusAccepted && liveRelayHelpers != nil && liveRelayHelpers[cp.HelperID] {
			for _, sc := range cp.Scopes {
				if isExecutableSystemBScope(sc) {
					cp.WorkerRunning = true
					break
				}
			}
		}
		out.SystemBTasks = append(out.SystemBTasks, cp)
	}
	sort.Slice(out.SystemBTasks, func(i, j int) bool {
		if out.SystemBTasks[i].HelperID != out.SystemBTasks[j].HelperID {
			return out.SystemBTasks[i].HelperID < out.SystemBTasks[j].HelperID
		}
		return out.SystemBTasks[i].ID < out.SystemBTasks[j].ID
	})
	return out
}

func (m *SystemBManager) acceptedForScopeLocked(scope ServiceScope) []*SystemBTask {
	var list []*SystemBTask
	for _, t := range m.tasks {
		if t.Status == StatusAccepted && hasScope(t.Scopes, scope) {
			list = append(list, t)
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	return list
}

func (m *SystemBManager) recomputeAllLocked() map[string]ScopeDistribution {
	for _, t := range m.tasks {
		t.ScopeSharesPct = nil
		t.NormalizedSharePct = 0
	}
	out := make(map[string]ScopeDistribution)
	for _, sc := range allServiceScopes {
		eligible := m.acceptedForScopeLocked(sc)
		if len(eligible) == 0 {
			continue
		}
		cfg := m.dists[sc]
		if cfg.mode == "" {
			cfg.mode = DistEqual
		}
		rawWeights := make([]float64, len(eligible))
		totalW := 0.0
		for i, t := range eligible {
			w := 1.0
			if cfg.mode == DistCustom {
				if cw, ok := cfg.weights[t.ID]; ok && cw > 0 && !math.IsNaN(cw) && !math.IsInf(cw, 0) {
					w = cw
				} else if t.Weight > 0 && !math.IsNaN(t.Weight) && !math.IsInf(t.Weight, 0) {
					w = t.Weight
				}
			}
			rawWeights[i] = w
			totalW += w
		}
		if totalW <= 0 {
			continue
		}
		shares := make(map[string]float64, len(eligible))
		assignedSum := 0.0
		for i, t := range eligible {
			var pct float64
			if i == len(eligible)-1 {
				pct = math.Round((100.0-assignedSum)*100) / 100
			} else {
				pct = math.Round((rawWeights[i]/totalW)*10000) / 100
				assignedSum += pct
			}
			shares[t.ID] = pct
			if t.ScopeSharesPct == nil {
				t.ScopeSharesPct = make(map[string]float64)
			}
			t.ScopeSharesPct[string(sc)] = pct
			if pct > t.NormalizedSharePct {
				t.NormalizedSharePct = pct
			}
		}
		out[string(sc)] = ScopeDistribution{
			Scope:     sc,
			Mode:      cfg.mode,
			SharesPct: shares,
			TotalPct:  100.0,
		}
	}
	return out
}
