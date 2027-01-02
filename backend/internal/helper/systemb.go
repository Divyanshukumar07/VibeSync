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
	MaxSystemBScopesPerReq = 6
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
	ScopeMovieRelay    ServiceScope = "movie-relay"
	ScopeAudioRelay    ServiceScope = "audio-relay"
	ScopeFFmpegCompat  ServiceScope = "ffmpeg-compat"
	ScopeCameraForward ServiceScope = "camera-forward"
	ScopeMicForward    ServiceScope = "mic-forward"
	ScopeChatDelivery  ServiceScope = "chat-delivery"
)

func ValidServiceScope(s ServiceScope) bool {
	switch s {
	case ScopeMovieRelay, ScopeAudioRelay, ScopeFFmpegCompat, ScopeCameraForward, ScopeMicForward, ScopeChatDelivery:
		return true
	}
	return false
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

// ConcurrentHelperView exposes System A and System B separately with independence invariants (FR-179).
type ConcurrentHelperView struct {
	SystemAEnabled        bool                          `json:"systemAEnabled"`
	SystemACaps           ResourceCaps                  `json:"systemACaps"`
	SystemAWorkersRunning bool                          `json:"systemAWorkersRunning"`
	SystemBTasks          []SystemBTask                 `json:"systemBTasks,omitempty"`
	SystemBWorkersRunning bool                          `json:"systemBWorkersRunning"`
	Distributions         map[string]ScopeDistribution  `json:"distributions,omitempty"`
	IndependentControl    bool                          `json:"independentControl"` // true: toggling A never stops B
	IndependentCaps       bool                          `json:"independentCaps"`    // true: A caps never cap B
}

type scopeDistConfig struct {
	mode    DistributionMode
	weights map[string]float64 // taskID -> positive custom weight
}

// SystemBManager owns explicit consent-based System B tasks, Equal/Custom weight
// normalization, dynamic scope/share adjustments, and strict System A independence.
type SystemBManager struct {
	mu      sync.Mutex
	tasks   map[string]*SystemBTask
	dists   map[ServiceScope]scopeDistConfig
	nextVer uint64
}

func NewSystemBManager() *SystemBManager {
	return &SystemBManager{
		tasks: make(map[string]*SystemBTask),
		dists: make(map[ServiceScope]scopeDistConfig),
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
		t.Notice = "Accepted; awaiting worker runtime (no live relay process runs in this build)."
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

// Clear resets all System B tasks and distributions on room end/shutdown.
func (m *SystemBManager) Clear() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tasks = make(map[string]*SystemBTask)
	m.dists = make(map[ServiceScope]scopeDistConfig)
}

// Snapshot returns the concurrent System A + System B view (FR-179).
// If forMemberID != "", only tasks belonging to that member are returned (least privilege).
func (m *SystemBManager) Snapshot(systemAEnabled bool, forMemberID string) ConcurrentHelperView {
	m.mu.Lock()
	defer m.mu.Unlock()
	dists := m.recomputeAllLocked()
	out := ConcurrentHelperView{
		SystemAEnabled:        systemAEnabled,
		SystemACaps:           SystemACaps(),
		SystemAWorkersRunning: false,
		SystemBWorkersRunning: false,
		IndependentControl:    true,
		IndependentCaps:       true,
	}
	if forMemberID == "" && len(dists) > 0 {
		out.Distributions = dists
	}
	for _, t := range m.tasks {
		if forMemberID != "" && t.HelperID != forMemberID {
			continue
		}
		out.SystemBTasks = append(out.SystemBTasks, cloneTask(t))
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
	allScopes := []ServiceScope{ScopeMovieRelay, ScopeAudioRelay, ScopeFFmpegCompat, ScopeCameraForward, ScopeMicForward, ScopeChatDelivery}
	out := make(map[string]ScopeDistribution)
	for _, sc := range allScopes {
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
