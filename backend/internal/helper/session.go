package helper

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	LaneSystemA = "system-a"
	LaneSystemB = "system-b"
)

var (
	ErrSessionInvalid      = errors.New("Invalid helper session registration.")
	ErrSessionEndpoint     = errors.New("Helper endpoint must be a literal loopback or private IPv4 HTTP(S) URL.")
	ErrIncompatibleVersion = errors.New("Incompatible helper protocol version.")
	ErrClientIneligible       = errors.New("Client is not eligible to run as a helper.")
	ErrCombinedBudgetExceeded = errors.New("Combined System A and System B resource commitments exceed safe device capacity.")
	ErrNoActiveWorker         = errors.New("No supervised helper worker attached.")
	ErrWorkerCacheMiss     = errors.New("worker cache miss")
)

// NormalizeLane returns LaneSystemA or LaneSystemB (defaulting empty to LaneSystemA).
func NormalizeLane(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", LaneSystemA:
		return LaneSystemA, nil
	case LaneSystemB:
		return LaneSystemB, nil
	default:
		return "", ErrSessionInvalid
	}
}

// SessionRegisterRequest describes an authenticated native helper joining one isolated lane
// (System A fixed 20%/1,024 MiB/50 Mbps OR System B independently accepted commitment).
// RelayAuthToken is ephemeral, held strictly in memory, and never logged or returned.
type SessionRegisterRequest struct {
	Client         ClientDescriptor `json:"client"`
	Lane           string           `json:"lane,omitempty"`
	Endpoint       string           `json:"endpoint,omitempty"`
	RelayAuthToken string           `json:"relayAuthToken,omitempty"`
	Scopes         []ServiceScope   `json:"scopes,omitempty"`
	MaxRAMBytes    int64            `json:"maxRamBytes,omitempty"`
	MaxUploadMbps  int              `json:"maxUploadMbps,omitempty"`
	MaxCPUPercent  int              `json:"maxCpuPercent,omitempty"`
}

// CombinedBudget reports device-level combined System A + System B reservations (FR-054).
type CombinedBudget struct {
	CombinedCPUPercent int   `json:"combinedCpuPercent"`
	CombinedRAMBytes   int64 `json:"combinedRamBytes"`
	CombinedUploadMbps int   `json:"combinedUploadMbps"`
	Overcommitted      bool  `json:"overcommitted,omitempty"`
}

// HelperSessionSnapshot is a path-free, secret-free telemetry view of one registered helper session (FR-054, FR-055, FR-183).
type HelperSessionSnapshot struct {
	HelperID         string          `json:"helperId"`
	Platform         Platform        `json:"platform"`
	Runtime          RuntimeKind     `json:"runtime"`
	ProtocolVersion  int             `json:"protocolVersion"`
	Healthy          bool            `json:"healthy"`
	Overloaded       bool            `json:"overloaded,omitempty"`
	Consented        bool            `json:"consented"`
	Eligible         bool            `json:"eligible"`
	WorkerAttached   bool            `json:"workerAttached"`
	SystemAActive    bool            `json:"systemAActive,omitempty"`
	SystemBActive    bool            `json:"systemBActive,omitempty"`
	InJobObject      bool            `json:"inJobObject"`
	PID              int             `json:"pid,omitempty"`
	SystemBPID       int             `json:"systemBPid,omitempty"`
	SystemACaps      ResourceCaps    `json:"systemACaps,omitempty"`
	SystemBCaps      ResourceCaps    `json:"systemBCaps,omitempty"`
	CombinedBudget   CombinedBudget  `json:"combinedBudget"`
	AssignedSegments int             `json:"assignedSegments"`
	ActiveMovieID    string          `json:"activeMovieId,omitempty"`
	LastHeartbeat    int64           `json:"lastHeartbeatUnix"`
	TelemetrySource        string          `json:"telemetrySource,omitempty"`
	SystemBTelemetrySource string          `json:"systemBTelemetrySource,omitempty"`
	TelemetryStale         bool            `json:"telemetryStale,omitempty"`
	Telemetry              WorkerTelemetry `json:"telemetry"`
	SystemBTelemetry       WorkerTelemetry `json:"systemBTelemetry,omitempty"`
}

// SegmentRouteDecision is the server-authoritative route decision returned to players (FR-050, FR-168).
// Mixed-content safety: HTTPS guests NEVER receive a plain http:// peer URL.
type SegmentRouteDecision struct {
	Source      SourceKind `json:"source"`
	HelperID    string     `json:"helperId,omitempty"`
	URL         string     `json:"url"`
	FallbackURL string     `json:"fallbackUrl"`
	MovieID     string     `json:"movieId"`
	Generation  uint64     `json:"generation"`
	AssetName   string     `json:"assetName"`
	Failover    bool       `json:"failover,omitempty"`
	Reason      string     `json:"reason"`
}

// laneState holds one completely isolated worker transport & telemetry lane (System A or System B).
type laneState struct {
	active        bool
	healthy       bool
	endpoint      string
	relayAuth     string
	caps          ResourceCaps
	lastHeartbeat time.Time
	telemetry     WorkerTelemetry
	worker        *ManagedWorker
}

type helperSession struct {
	id               string
	platform         Platform
	runtime          RuntimeKind
	protocolVersion  int
	scopes           []ServiceScope
	consented        bool
	eligible         bool
	activeMovieID    string
	assignedSegments int
	activeMbps       float64
	lastHeartbeat    time.Time
	sysA             laneState
	sysB             laneState
}

func (ls *laneState) usable() bool {
	return ls.active && ls.healthy && (ls.worker != nil || (ls.endpoint != "" && ls.relayAuth != ""))
}

func (ls *laneState) clear() *ManagedWorker {
	ls.active = false
	ls.healthy = false
	ls.endpoint = ""
	ls.relayAuth = ""
	ls.caps = ResourceCaps{}
	ls.telemetry = WorkerTelemetry{}
	w := ls.worker
	ls.worker = nil
	return w
}

// IsSafeLANPeerEndpoint strictly permits http/https URLs with literal loopback or
// private RFC1918 IPv4 hosts (no DNS rebinding, no 169.254.0.0/16 metadata, no userinfo).
func IsSafeLANPeerEndpoint(raw string) bool {
	if strings.TrimSpace(raw) == "" {
		return true
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return false
	}
	if u.Path != "" && u.Path != "/" {
		return false
	}
	addr, err := netip.ParseAddr(u.Hostname())
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	if addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return false
	}
	return addr.IsLoopback() || (addr.Is4() && addr.IsPrivate())
}

func (ls *laneState) isStale(now time.Time) bool {
	return ls.lastHeartbeat.IsZero() || now.Sub(ls.lastHeartbeat) > DefaultHeartbeatTimeout
}

func (ls *laneState) isOverloaded(now time.Time) bool {
	if ls.isStale(now) {
		return false
	}
	return ls.caps.MaxUploadMbps > 0 && ls.telemetry.MeasuredUploadMbps >= 0.90*float64(ls.caps.MaxUploadMbps)
}

func (ls *laneState) telemetrySource() string {
	if !ls.usable() {
		return ""
	}
	if ls.worker != nil {
		return "local-worker"
	}
	return "peer-reported"
}

func validTelemetry(t WorkerTelemetry) bool {
	if t.CPUPercentMeasured != nil {
		v := *t.CPUPercentMeasured
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 100 {
			return false
		}
	}
	return t.CachedBytes >= 0 && t.BytesFetched >= 0 && t.BytesRelayed >= 0 &&
		t.SegmentsRelayed >= 0 && t.ChatMessagesRelayed >= 0 && t.ChatBytesRelayed >= 0 &&
		t.DiskWrites >= 0 && t.SegmentsCached >= 0 &&
		validNonNegFinite(t.MeasuredUploadMbps) &&
		validNonNegFinite(t.LastSegmentLatencyMs) &&
		validNonNegFinite(t.LastChatLatencyMs) &&
		validNonNegFinite(t.LastLatencyMs) && validNonNegFinite(t.UptimeSec)
}

// HelperSessionManager tracks authenticated native helper sessions with strictly isolated
// System A and System B worker lanes so System A can never borrow System B's higher limits
// and stopping one lane never interrupts the other (FR-166, FR-174, FR-179).
type HelperSessionManager struct {
	mu         sync.Mutex
	sessions   map[string]*helperSession
	peerClient *http.Client
}

// NewHelperSessionManager constructs an empty bounded HelperSessionManager.
func NewHelperSessionManager() *HelperSessionManager {
	dialer := &net.Dialer{Timeout: 2 * time.Second}
	return &HelperSessionManager{
		sessions: make(map[string]*helperSession),
		peerClient: &http.Client{
			Timeout: 3 * time.Second,
			Transport: &http.Transport{
				Proxy: nil,
				DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
					host, _, err := net.SplitHostPort(address)
					if err != nil {
						return nil, err
					}
					addr, err := netip.ParseAddr(host)
					if err != nil {
						return nil, ErrSessionEndpoint
					}
					addr = addr.Unmap()
					if addr.IsLinkLocalUnicast() || !(addr.IsLoopback() || (addr.Is4() && addr.IsPrivate())) {
						return nil, ErrSessionEndpoint
					}
					return dialer.DialContext(ctx, network, address)
				},
			},
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return ErrSessionEndpoint
			},
		},
	}
}

// Register validates protocol compatibility, platform eligibility, consent, endpoint safety,
// and strict lane ceilings (System A strictly <= 20% CPU / 1,024 MiB RAM / 50 Mbps).
func (m *HelperSessionManager) Register(req SessionRegisterRequest, now time.Time) (HelperSessionSnapshot, error) {
	id := strings.TrimSpace(req.Client.ID)
	if !validIdentifier(id, MaxClientIDLen) {
		return HelperSessionSnapshot{}, ErrSessionInvalid
	}
	lane, err := NormalizeLane(req.Lane)
	if err != nil {
		return HelperSessionSnapshot{}, err
	}
	if req.Client.ProtocolVersion != ProtocolVersion {
		return HelperSessionSnapshot{}, ErrIncompatibleVersion
	}
	el := EvaluateEligibility(req.Client)
	if el.BlockedPolicy || el.FuturePlatform {
		return HelperSessionSnapshot{}, ErrClientIneligible
	}
	if !IsSafeLANPeerEndpoint(req.Endpoint) {
		return HelperSessionSnapshot{}, ErrSessionEndpoint
	}
	relayAuth := strings.TrimSpace(req.RelayAuthToken)
	if relayAuth != "" && (len(relayAuth) < 32 || len(relayAuth) > 128 || strings.ContainsAny(relayAuth, " \t\r\n")) {
		return HelperSessionSnapshot{}, ErrSessionInvalid
	}
	var scopes []ServiceScope
	if len(req.Scopes) > 0 {
		clean, err := canonicalScopes(req.Scopes)
		if err != nil {
			return HelperSessionSnapshot{}, err
		}
		scopes = clean
	}
	caps := SystemACaps()
	if lane == LaneSystemA {
		// System A is structurally locked to its fixed ceilings — never borrows System B limits!
		if req.MaxCPUPercent > 0 && req.MaxCPUPercent <= SystemAMaxCPUPercent {
			caps.MaxCPUPercent = req.MaxCPUPercent
		}
		if req.MaxRAMBytes > 0 && req.MaxRAMBytes <= SystemAMaxRAMBytes {
			caps.MaxRAMBytes = req.MaxRAMBytes
		}
		if req.MaxUploadMbps > 0 && req.MaxUploadMbps <= SystemAMaxUploadMbps {
			caps.MaxUploadMbps = req.MaxUploadMbps
		}
	} else {
		if req.MaxCPUPercent > 0 && req.MaxCPUPercent <= 100 {
			caps.MaxCPUPercent = req.MaxCPUPercent
		}
		if req.MaxRAMBytes > 0 && req.MaxRAMBytes <= MaxSystemBRAMBytes {
			caps.MaxRAMBytes = req.MaxRAMBytes
		}
		if req.MaxUploadMbps > 0 && req.MaxUploadMbps <= MaxSystemBUploadMbps {
			caps.MaxUploadMbps = req.MaxUploadMbps
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	hs := m.sessions[id]
	if hs == nil {
		if len(m.sessions) >= MaxHelpers {
			return HelperSessionSnapshot{}, ErrHelperLimitReached
		}
		hs = &helperSession{
			id:              id,
			platform:        Platform(strings.ToLower(strings.TrimSpace(string(req.Client.Platform)))),
			runtime:         RuntimeKind(strings.ToLower(strings.TrimSpace(string(req.Client.Runtime)))),
			protocolVersion: req.Client.ProtocolVersion,
			consented:       req.Client.SystemAConsent,
			eligible:        el.SystemAEligible || el.SystemBEligible,
		}
		m.sessions[id] = hs
	}
	// Admission-time combined-budget enforcement (FR-054, FR-175): refuse conflicting new
	// lane allocations that exceed device-level combined ceilings WITHOUT stopping the
	// already-authorized independent lane.
	other := &hs.sysB
	if lane == LaneSystemB {
		other = &hs.sysA
	}
	if other.usable() {
		combCPU := caps.MaxCPUPercent + other.caps.MaxCPUPercent
		combRAM := caps.MaxRAMBytes + other.caps.MaxRAMBytes
		combMbps := caps.MaxUploadMbps + other.caps.MaxUploadMbps
		if combCPU > 100 || combRAM > MaxSystemBRAMBytes || combMbps > MaxSystemBUploadMbps {
			return HelperSessionSnapshot{}, ErrCombinedBudgetExceeded
		}
	}
	hs.consented = req.Client.SystemAConsent || hs.consented
	hs.eligible = el.SystemAEligible || el.SystemBEligible || hs.eligible
	hs.lastHeartbeat = now
	if len(scopes) > 0 {
		hs.scopes = scopes
	}
	ep := strings.TrimRight(strings.TrimSpace(req.Endpoint), "/")
	target := &hs.sysA
	if lane == LaneSystemB {
		target = &hs.sysB
	}
	target.active = true
	target.healthy = true
	target.endpoint = ep
	target.relayAuth = relayAuth
	target.caps = caps
	target.lastHeartbeat = now
	return snapshotSession(hs), nil
}

// AttachWorker binds a supervised ManagedWorker process to helperID's System A lane.
func (m *HelperSessionManager) AttachWorker(helperID string, w *ManagedWorker) error {
	if w == nil {
		return ErrSessionInvalid
	}
	m.mu.Lock()
	hs := m.sessions[helperID]
	if hs == nil {
		m.mu.Unlock()
		return ErrHelperNotFound
	}
	old := hs.sysA.worker
	hs.sysA.worker = w
	hs.sysA.active = true
	hs.sysA.healthy = true
	hs.sysA.caps = SystemACaps()
	hs.sysA.telemetry.PID = w.PID()
	hs.sysA.telemetry.InJobObject = w.InJobObject()
	m.mu.Unlock()
	if old != nil && old != w {
		_ = old.Close()
	}
	return nil
}

// Heartbeat refreshes liveness and real OS-measured worker metrics for helperID's specific lane.
func (m *HelperSessionManager) Heartbeat(helperID string, t WorkerTelemetry, now time.Time) (HelperSessionSnapshot, error) {
	return m.HeartbeatLane(helperID, LaneSystemA, t, now)
}

func (m *HelperSessionManager) HeartbeatLane(helperID, rawLane string, t WorkerTelemetry, now time.Time) (HelperSessionSnapshot, error) {
	if !validTelemetry(t) {
		return HelperSessionSnapshot{}, ErrSessionInvalid
	}
	lane, err := NormalizeLane(rawLane)
	if err != nil {
		return HelperSessionSnapshot{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	hs := m.sessions[helperID]
	if hs == nil {
		return HelperSessionSnapshot{}, ErrHelperNotFound
	}
	hs.lastHeartbeat = now
	target := &hs.sysA
	if lane == LaneSystemB {
		target = &hs.sysB
	}
	if !target.active {
		return HelperSessionSnapshot{}, ErrHelperNotFound
	}
	target.lastHeartbeat = now
	target.healthy = true
	if target.worker != nil {
		t.PID = target.worker.PID()
		t.InJobObject = target.worker.InJobObject()
	}
	target.telemetry = t
	return snapshotSession(hs), nil
}

// DisableSystemA clears and shuts down ONLY System A lanes, leaving accepted System B lanes untouched.
func (m *HelperSessionManager) DisableSystemA() {
	m.mu.Lock()
	var workers []*ManagedWorker
	for _, hs := range m.sessions {
		if w := hs.sysA.clear(); w != nil {
			workers = append(workers, w)
		}
		hs.activeMovieID = ""
		hs.assignedSegments = 0
		hs.activeMbps = 0
	}
	m.mu.Unlock()
	for _, w := range workers {
		_ = w.Close()
	}
}

// RemoveLane stops ONLY the requested lane ("system-a" or "system-b") for helperID,
// preserving the other lane completely undisturbed.
func (m *HelperSessionManager) RemoveLane(helperID, rawLane string) bool {
	if strings.TrimSpace(rawLane) == "" {
		return m.Remove(helperID)
	}
	lane, err := NormalizeLane(rawLane)
	if err != nil {
		return false
	}
	m.mu.Lock()
	hs := m.sessions[helperID]
	if hs == nil {
		m.mu.Unlock()
		return false
	}
	var w *ManagedWorker
	if lane == LaneSystemB {
		w = hs.sysB.clear()
	} else {
		w = hs.sysA.clear()
		hs.activeMovieID = ""
		hs.assignedSegments = 0
		hs.activeMbps = 0
	}
	if !hs.sysA.active && !hs.sysB.active {
		delete(m.sessions, helperID)
	}
	m.mu.Unlock()
	if w != nil {
		_ = w.Close()
	}
	return true
}

// LiveWorkerMap returns helper IDs with an active healthy System A or System B worker/relay.
func (m *HelperSessionManager) LiveWorkerMap() map[string]bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]bool, len(m.sessions))
	for id, hs := range m.sessions {
		if hs.sysA.usable() || hs.sysB.usable() {
			out[id] = true
		}
	}
	return out
}

// LiveSystemBWorkerMap returns helper IDs with an active healthy System B worker lane ONLY.
func (m *HelperSessionManager) LiveSystemBWorkerMap() map[string]bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]bool, len(m.sessions))
	for id, hs := range m.sessions {
		if hs.sysB.usable() {
			out[id] = true
		}
	}
	return out
}

// OnlineMap returns helper IDs with at least one healthy lane.
func (m *HelperSessionManager) OnlineMap() map[string]bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]bool, len(m.sessions))
	for id, hs := range m.sessions {
		if hs.sysA.healthy || hs.sysB.healthy {
			out[id] = true
		}
	}
	return out
}

// Disconnect marks both lanes unhealthy, clears secrets, and closes attached workers outside lock.
func (m *HelperSessionManager) Disconnect(helperID string) bool {
	return m.DisconnectLane(helperID, "")
}

// DisconnectLane marks one lane (or both if empty) unhealthy and closes its worker outside lock.
func (m *HelperSessionManager) DisconnectLane(helperID, rawLane string) bool {
	m.mu.Lock()
	hs := m.sessions[helperID]
	if hs == nil {
		m.mu.Unlock()
		return false
	}
	var workers []*ManagedWorker
	if rawLane == "" || rawLane == LaneSystemA {
		if w := hs.sysA.clear(); w != nil {
			workers = append(workers, w)
		}
		hs.activeMovieID = ""
		hs.assignedSegments = 0
		hs.activeMbps = 0
	}
	if rawLane == "" || rawLane == LaneSystemB {
		if w := hs.sysB.clear(); w != nil {
			workers = append(workers, w)
		}
	}
	m.mu.Unlock()
	for _, w := range workers {
		_ = w.Close()
	}
	return true
}

// Detach synchronously removes helperID from the session table and returns any attached workers.
func (m *HelperSessionManager) Detach(helperID string) *ManagedWorker {
	m.mu.Lock()
	defer m.mu.Unlock()
	hs := m.sessions[helperID]
	if hs == nil {
		return nil
	}
	w := hs.sysA.worker
	if hs.sysB.worker != nil && hs.sysB.worker != w {
		w2 := hs.sysB.worker
		go func() { _ = w2.Close() }()
	}
	delete(m.sessions, helperID)
	return w
}

// Remove deletes helperID and shuts down all attached worker processes outside lock.
func (m *HelperSessionManager) Remove(helperID string) bool {
	m.mu.Lock()
	hs := m.sessions[helperID]
	if hs == nil {
		m.mu.Unlock()
		return false
	}
	w1 := hs.sysA.clear()
	w2 := hs.sysB.clear()
	delete(m.sessions, helperID)
	m.mu.Unlock()
	if w1 != nil {
		_ = w1.Close()
	}
	if w2 != nil && w2 != w1 {
		_ = w2.Close()
	}
	return true
}

// Clear terminates all attached child workers and empties the session table (room shutdown).
func (m *HelperSessionManager) Clear() {
	m.mu.Lock()
	var workers []*ManagedWorker
	for _, hs := range m.sessions {
		if w := hs.sysA.clear(); w != nil {
			workers = append(workers, w)
		}
		if w := hs.sysB.clear(); w != nil {
			workers = append(workers, w)
		}
	}
	m.sessions = make(map[string]*helperSession)
	m.mu.Unlock()
	for _, w := range workers {
		_ = w.Close()
	}
}

// Sweep marks stale lanes unhealthy when their heartbeat exceeds timeout.
func (m *HelperSessionManager) Sweep(now time.Time, timeout time.Duration) []string {
	if timeout <= 0 {
		timeout = DefaultHeartbeatTimeout
	}
	m.mu.Lock()
	staleSet := make(map[string]bool)
	var workers []*ManagedWorker
	for id, hs := range m.sessions {
		if hs.sysA.active && hs.sysA.healthy && now.Sub(hs.sysA.lastHeartbeat) >= timeout {
			if w := hs.sysA.clear(); w != nil {
				workers = append(workers, w)
			}
			hs.activeMovieID = ""
			hs.assignedSegments = 0
			hs.activeMbps = 0
			staleSet[id] = true
		}
		if hs.sysB.active && hs.sysB.healthy && now.Sub(hs.sysB.lastHeartbeat) >= timeout {
			if w := hs.sysB.clear(); w != nil {
				workers = append(workers, w)
			}
			staleSet[id] = true
		}
	}
	m.mu.Unlock()
	for _, w := range workers {
		_ = w.Close()
	}
	stale := make([]string, 0, len(staleSet))
	for id := range staleSet {
		stale = append(stale, id)
	}
	sort.Strings(stale)
	return stale
}

// WorkersActive reports whether any healthy System A OR System B worker lane is live.
func (m *HelperSessionManager) WorkersActive() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, hs := range m.sessions {
		if hs.sysA.usable() || hs.sysB.usable() {
			return true
		}
	}
	return false
}

// SystemAWorkersActive reports whether any healthy System A lane is live.
func (m *HelperSessionManager) SystemAWorkersActive() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, hs := range m.sessions {
		if hs.sysA.usable() {
			return true
		}
	}
	return false
}

// Snapshot returns deterministic, path-free, secret-free session telemetry.
func (m *HelperSessionManager) Snapshot() []HelperSessionSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]HelperSessionSnapshot, 0, len(m.sessions))
	for _, hs := range m.sessions {
		out = append(out, snapshotSession(hs))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].HelperID < out[j].HelperID })
	return out
}

// CapacityStates merges System A lane usage with accepted System B commitments
// from sb (zero double counting) for adaptive System A allocation (FR-167, FR-175).
func (m *HelperSessionManager) CapacityStates(sb *SystemBManager, requireTransport bool) []HelperCapacityState {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	out := make([]HelperCapacityState, 0, len(m.sessions))
	for _, hs := range m.sessions {
		if requireTransport && !hs.sysA.usable() {
			continue
		}
		var bCPU, bMbps float64
		var bRAM int64
		if sb != nil {
			bCPU, bRAM, bMbps = sb.AcceptedHelperCommitments(hs.id)
		}
		safeCPU := 100.0
		safeRAM := SystemAMaxRAMBytes
		safeMbps := float64(SystemAMaxUploadMbps)
		if hs.sysB.active && hs.sysB.caps.MaxCPUPercent > 0 {
			safeRAM = max(safeRAM, hs.sysB.caps.MaxRAMBytes)
			safeMbps = math.Max(safeMbps, float64(hs.sysB.caps.MaxUploadMbps))
		}
		var aCPU float64
		if hs.sysA.usable() && !hs.sysA.isStale(now) {
			if hs.sysA.telemetry.CPUPercentMeasured != nil {
				aCPU = *hs.sysA.telemetry.CPUPercentMeasured
			} else {
				aCPU = float64(hs.sysA.caps.MaxCPUPercent)
			}
		}
		healthy := hs.sysA.healthy && !hs.sysA.isStale(now)
		out = append(out, HelperCapacityState{
			ID:                  hs.id,
			Healthy:             healthy,
			Consented:           hs.consented,
			Eligible:            hs.eligible,
			SystemAActiveMbps:   hs.activeMbps,
			SystemBReservedMbps: bMbps,
			SystemAAllocatedCPU: aCPU,
			SystemBReservedCPU:  bCPU,
			SystemAAllocatedRAM: hs.sysA.telemetry.CachedBytes,
			SystemBReservedRAM:  bRAM,
			SafeTotalCPU:        safeCPU,
			SafeTotalRAM:        safeRAM,
			SafeTotalUploadMbps: safeMbps,
			LatencyMs:           hs.sysA.telemetry.LastLatencyMs,
			AssignedSegments:    hs.assignedSegments,
		})
	}
	return out
}

// ResolveRoute determines the safest Stage 6 delivery path for one segment.
// Mixed-content guard: TLS (https://) viewers NEVER receive a plain http:// peer URL.
func (m *HelperSessionManager) ResolveRoute(req SegmentAllocRequest, sb *SystemBManager, isTLS bool, fallbackURL string) SegmentRouteDecision {
	out := SegmentRouteDecision{
		Source:      SourceDirectHost,
		URL:         fallbackURL,
		FallbackURL: fallbackURL,
		MovieID:     req.MovieID,
		Generation:  req.ActiveGeneration,
		AssetName:   req.AssetName,
	}
	if isTLS {
		out.Reason = "https-same-origin-no-mixed-content"
		return out
	}
	states := m.CapacityStates(sb, false)
	res := AllocateSegment(req, states)
	out.Source = res.Source
	out.HelperID = res.HelperID
	out.Failover = res.Failover
	out.Reason = res.Reason
	if res.Source == SourceHelperPeer {
		m.mu.Lock()
		hs := m.sessions[res.HelperID]
		endpoint := ""
		hasWorker := false
		if hs != nil {
			endpoint = hs.sysA.endpoint
			hasWorker = hs.sysA.worker != nil
		}
		m.mu.Unlock()
		if endpoint != "" {
			out.URL = endpoint + "/segment/" + req.MovieID + "/g" + formatUint64(req.ActiveGeneration) + "/" + req.AssetName
		} else if hasWorker {
			out.URL = fallbackURL
			out.Reason = "adaptive-host-supervised-worker"
		} else {
			out.Source = SourceDirectHost
			out.HelperID = ""
			out.Failover = true
			out.Reason = "helper-no-transport-fallback-host"
		}
	}
	return out
}

// PickAndRelaySegment executes one real Stage 6 relay strictly on the authorized lane:
//   - System A ("helper-peer") uses ONLY hs.sysA (20%/1,024 MiB/50 Mbps Job Object).
//   - System B ("system-b-helper") uses ONLY hs.sysB (independent accepted Job Object).
// Stopping or crashing one lane never borrows or corrupts the other lane.
func (m *HelperSessionManager) PickAndRelaySegment(
	ctx context.Context,
	sb *SystemBManager,
	req SegmentAllocRequest,
	sourceURL string,
	issueToken func(helperID, lane string) (string, error),
	expectedSHA string,
) (helperID string, sourceMode string, data []byte, shaHex string, failover bool, err error) {
	exclude := make(map[string]bool)
	for k, v := range req.ExcludeHelperIDs {
		exclude[k] = v
	}
	for attempt := 0; attempt < 4; attempt++ {
		pickedID := ""
		lane := LaneSystemA
		sourceMode = "helper-peer"
		if req.HostSystemAEnabled {
			states := m.CapacityStates(sb, true)
			if len(states) > 0 {
				tryReq := req
				tryReq.ExcludeHelperIDs = exclude
				res := AllocateSegment(tryReq, states)
				if res.Source == SourceHelperPeer && res.HelperID != "" {
					pickedID = res.HelperID
				}
			}
			if pickedID == "" {
				pickedID = m.pickSystemBRelayLocked(sb, req.AssetName, exclude)
				lane = LaneSystemB
				sourceMode = "system-b-helper"
			}
		} else {
			pickedID = m.pickSystemBRelayLocked(sb, req.AssetName, exclude)
			lane = LaneSystemB
			sourceMode = "system-b-helper"
		}
		if pickedID == "" {
			return "", "", nil, "", failover || len(exclude) > 0, ErrNoActiveWorker
		}
		m.mu.Lock()
		hs := m.sessions[pickedID]
		var w *ManagedWorker
		var ep, rAuth string
		var cli *http.Client
		if hs != nil {
			ls := &hs.sysA
			if lane == LaneSystemB {
				ls = &hs.sysB
			}
			if ls.usable() {
				w = ls.worker
				ep = ls.endpoint
				rAuth = ls.relayAuth
				cli = m.peerClient
			}
		}
		m.mu.Unlock()
		if w == nil && (ep == "" || rAuth == "" || cli == nil) {
			exclude[pickedID] = true
			failover = true
			continue
		}
		tok, terr := issueToken(pickedID, lane)
		if terr != nil {
			exclude[pickedID] = true
			failover = true
			continue
		}
		start := time.Now()
		callCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		var ferr error
		var latMs float64
		if w != nil {
			var fetchSHA string
			_, fetchSHA, latMs, ferr = w.FetchAndCache(callCtx, sourceURL, tok, req.MovieID, req.ActiveGeneration, req.AssetName, expectedSHA)
			if ferr == nil {
				data, shaHex, ferr = w.RelayRead(callCtx, req.MovieID, req.ActiveGeneration, req.AssetName)
			}
			if shaHex == "" {
				shaHex = fetchSHA
			}
		} else {
			relayURL := ep + "/relay/" + req.MovieID + "/g" + formatUint64(req.ActiveGeneration) + "/" + req.AssetName
			hreq, rerr := http.NewRequestWithContext(callCtx, http.MethodGet, relayURL, nil)
			if rerr != nil {
				ferr = rerr
			} else {
				hreq.Header.Set("X-VibeSync-Relay-Auth", rAuth)
				hreq.Header.Set("X-VibeSync-Source-Token", tok)
				resp, derr := cli.Do(hreq)
				if derr != nil {
					ferr = derr
				} else {
					func() {
						defer resp.Body.Close()
						if resp.StatusCode != http.StatusOK {
							ferr = errors.New("peer relay non-200")
							return
						}
						b, berr := io.ReadAll(io.LimitReader(resp.Body, MaxHelperSegmentBytes+1))
						if berr != nil || len(b) == 0 || int64(len(b)) > MaxHelperSegmentBytes {
							ferr = errors.New("peer relay read error")
							return
						}
						sum := sha256.Sum256(b)
						actual := hex.EncodeToString(sum[:])
						hdrSHA := strings.TrimSpace(resp.Header.Get("X-VibeSync-SHA256"))
						if hdrSHA == "" || VerifySHA256(hdrSHA, actual) != nil {
							ferr = errors.New("peer relay digest mismatch")
							return
						}
						if strings.TrimSpace(expectedSHA) != "" && VerifySHA256(expectedSHA, actual) != nil {
							ferr = errors.New("peer relay expected digest mismatch")
							return
						}
						data = b
						shaHex = actual
						latMs = float64(time.Since(start).Microseconds()) / 1000.0
					}()
				}
			}
		}
		cancel()
		if ferr != nil {
			// Disconnect ONLY the failing lane — never kill the healthy sibling lane!
			m.DisconnectLane(pickedID, lane)
			exclude[pickedID] = true
			failover = true
			continue
		}
		if w != nil {
			if stats, serr := w.Stats(ctx); serr == nil {
				m.mu.Lock()
				if cur := m.sessions[pickedID]; cur != nil {
					cur.activeMovieID = req.MovieID
					cur.assignedSegments++
					cur.lastHeartbeat = time.Now()
					stats.PID = w.PID()
					stats.InJobObject = w.InJobObject()
					if stats.LastLatencyMs <= 0 {
						stats.LastLatencyMs = latMs
					}
					cur.sysA.telemetry = stats
				}
				m.mu.Unlock()
			}
		} else {
			m.mu.Lock()
			if cur := m.sessions[pickedID]; cur != nil {
				cur.activeMovieID = req.MovieID
				cur.assignedSegments++
				cur.lastHeartbeat = time.Now()
				target := &cur.sysA
				if lane == LaneSystemB {
					target = &cur.sysB
				}
				target.telemetry.BytesRelayed += int64(len(data))
				target.telemetry.SegmentsRelayed++
				target.telemetry.LastLatencyMs = latMs
			}
			m.mu.Unlock()
		}
		return pickedID, sourceMode, data, shaHex, failover || len(exclude) > 0, nil
	}
	return "", "", nil, "", true, ErrNoActiveWorker
}

// RelayChatMessage sends one host-sealed, digest-only chat verification envelope through an
// explicitly accepted, allowHelper-permitted System B chat-delivery helper (laneB only),
// weighted by Equal/Custom shares (FR-049, FR-050, FR-170, FR-176). Plaintext chat never leaves
// the host over this lane. Validation/permission rejections (400/403/409/429) skip only chat for
// that helper so a healthy System B movie-relay laneB is never torn down collaterally.
func (m *HelperSessionManager) RelayChatMessage(
	ctx context.Context,
	sb *SystemBManager,
	env ChatRelayEnvelope,
	allowHelper func(string) bool,
) (helperID string, receipt ChatRelayReceipt, failover bool, err error) {
	if sb == nil || env.MsgID == 0 || env.PayloadBytes <= 0 || env.PayloadBytes > MaxChatPayloadBytes || len(env.PayloadSHA256) != 64 {
		return "", ChatRelayReceipt{}, false, ErrNoActiveWorker
	}
	_, wantSHA := ComputeChatEnvelopeDigest(env)
	env.SHA256 = wantSHA
	payload, merr := json.Marshal(env)
	if merr != nil {
		return "", ChatRelayReceipt{}, false, merr
	}
	exclude := make(map[string]bool)
	for attempt := 0; attempt < 4; attempt++ {
		pickedID := m.pickSystemBChatLocked(sb, exclude, allowHelper)
		if pickedID == "" {
			return "", ChatRelayReceipt{}, failover || len(exclude) > 0, ErrNoActiveWorker
		}
		m.mu.Lock()
		hs := m.sessions[pickedID]
		var w *ManagedWorker
		var ep, rAuth string
		var cli *http.Client
		if hs != nil && hs.sysB.usable() {
			w = hs.sysB.worker
			ep = hs.sysB.endpoint
			rAuth = hs.sysB.relayAuth
			cli = m.peerClient
		}
		m.mu.Unlock()
		if w == nil && (ep == "" || rAuth == "" || cli == nil) {
			exclude[pickedID] = true
			failover = true
			continue
		}
		start := time.Now()
		callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		var rec ChatRelayReceipt
		var rerr error
		if w != nil {
			rec, rerr = w.RelayChat(callCtx, env)
		} else {
			hreq, hErr := http.NewRequestWithContext(callCtx, http.MethodPost, ep+"/relay-chat", bytes.NewReader(payload))
			if hErr != nil {
				rerr = hErr
			} else {
				hreq.Header.Set("Content-Type", "application/json")
				hreq.Header.Set("X-VibeSync-Relay-Auth", rAuth)
				resp, derr := cli.Do(hreq)
				if derr != nil {
					rerr = derr
				} else {
					func() {
						defer resp.Body.Close()
						if resp.StatusCode != http.StatusOK {
							rerr = &ChatRelayStatusError{Code: resp.StatusCode}
							return
						}
						if derr := json.NewDecoder(io.LimitReader(resp.Body, 2048)).Decode(&rec); derr != nil {
							rerr = derr
						}
					}()
				}
			}
		}
		cancel()
		if rerr != nil || !rec.OK || rec.MsgID != env.MsgID || VerifySHA256(wantSHA, rec.SHA256) != nil {
			// Do NOT kill healthy laneB movie-relay on 400/403/409/429 chat-scoped rejections.
			var se *ChatRelayStatusError
			if !errors.As(rerr, &se) || (se.Code != http.StatusBadRequest && se.Code != http.StatusForbidden && se.Code != http.StatusConflict && se.Code != http.StatusTooManyRequests) {
				m.DisconnectLane(pickedID, LaneSystemB)
			}
			exclude[pickedID] = true
			failover = true
			continue
		}
		latMs := rec.LatencyMs
		if latMs <= 0 {
			latMs = float64(time.Since(start).Microseconds()) / 1000.0
		}
		m.mu.Lock()
		if cur := m.sessions[pickedID]; cur != nil {
			cur.lastHeartbeat = time.Now()
			if !rec.Duplicate {
				cur.sysB.telemetry.ChatMessagesRelayed++
				cur.sysB.telemetry.ChatBytesRelayed += int64(len(payload))
			}
			cur.sysB.telemetry.LastLatencyMs = latMs
		}
		m.mu.Unlock()
		return pickedID, rec, failover || len(exclude) > 0, nil
	}
	return "", ChatRelayReceipt{}, true, ErrNoActiveWorker
}

func (m *HelperSessionManager) pickSystemBChatLocked(sb *SystemBManager, exclude map[string]bool, allowHelper func(string) bool) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	bestID := ""
	bestScore := -1.0
	for id, hs := range m.sessions {
		if exclude[id] || !hs.sysB.usable() || !sb.HasAcceptedChatScope(id) || (allowHelper != nil && !allowHelper(id)) {
			continue
		}
		share := sb.ChatShareWeight(id)
		if share <= 0 {
			share = 1.0
		}
		score := share / float64(1+hs.sysB.telemetry.ChatMessagesRelayed)
		if score > bestScore || (score == bestScore && (bestID == "" || id < bestID)) {
			bestScore = score
			bestID = id
		}
	}
	return bestID
}

func (m *HelperSessionManager) pickSystemBRelayLocked(sb *SystemBManager, asset string, exclude map[string]bool) string {
	if sb == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// FR-050: Prefer already-accepting compatible helpers with fresh upload headroom (<90% cap);
	// stale/overloaded telemetry is deprioritized behind healthy fresh peers.
	now := time.Now()
	bestID := ""
	bestScore := -1.0
	bestTier := 3 // 0=fresh+headroom, 1=stale, 2=overloaded
	for id, hs := range m.sessions {
		if exclude[id] || !hs.sysB.usable() {
			continue
		}
		if !sb.HasAcceptedRelayScope(id, asset) {
			continue
		}
		tier := 0
		if hs.sysB.isOverloaded(now) {
			tier = 2
		} else if hs.sysB.isStale(now) {
			tier = 1
		}
		share := sb.RelayShareWeight(id, asset)
		if share <= 0 {
			share = 1.0
		}
		score := share / float64(1+max(0, hs.assignedSegments))
		if bestID == "" || tier < bestTier || (tier == bestTier && (score > bestScore || (score == bestScore && id < bestID))) {
			bestID = id
			bestScore = score
			bestTier = tier
		}
	}
	return bestID
}

func snapshotSession(hs *helperSession) HelperSessionSnapshot {
	telA := hs.sysA.telemetry
	if hs.sysA.worker != nil {
		telA.PID = hs.sysA.worker.PID()
		telA.InJobObject = hs.sysA.worker.InJobObject()
	}
	telB := hs.sysB.telemetry
	// Combine only primary display fields safely without hiding per-lane truth.
	primaryTel := telA
	inJob := telA.InJobObject
	if !hs.sysA.usable() && hs.sysB.usable() {
		primaryTel = telB
		inJob = telB.InJobObject
	}
	budget := CombinedBudget{}
	if hs.sysA.usable() {
		budget.CombinedCPUPercent += hs.sysA.caps.MaxCPUPercent
		budget.CombinedRAMBytes += hs.sysA.caps.MaxRAMBytes
		budget.CombinedUploadMbps += hs.sysA.caps.MaxUploadMbps
	}
	if hs.sysB.usable() {
		budget.CombinedCPUPercent += hs.sysB.caps.MaxCPUPercent
		budget.CombinedRAMBytes += hs.sysB.caps.MaxRAMBytes
		budget.CombinedUploadMbps += hs.sysB.caps.MaxUploadMbps
	}
	now := time.Now()
	staleA := hs.sysA.usable() && hs.sysA.isStale(now)
	staleB := hs.sysB.usable() && hs.sysB.isStale(now)
	budget.Overcommitted = budget.CombinedCPUPercent > 100 || budget.CombinedRAMBytes > MaxSystemBRAMBytes || budget.CombinedUploadMbps > MaxSystemBUploadMbps
	telSrc := hs.sysA.telemetrySource()
	if !hs.sysA.usable() && hs.sysB.usable() {
		telSrc = hs.sysB.telemetrySource()
	}
	return HelperSessionSnapshot{
		HelperID:               hs.id,
		Platform:               hs.platform,
		Runtime:                hs.runtime,
		ProtocolVersion:        hs.protocolVersion,
		Healthy:                hs.sysA.healthy || hs.sysB.healthy,
		Overloaded:             (hs.sysA.usable() && hs.sysA.isOverloaded(now)) || (hs.sysB.usable() && hs.sysB.isOverloaded(now)),
		Consented:              hs.consented,
		Eligible:               hs.eligible,
		WorkerAttached:         hs.sysA.usable() || hs.sysB.usable(),
		SystemAActive:          hs.sysA.usable(),
		SystemBActive:          hs.sysB.usable(),
		InJobObject:            inJob,
		PID:                    telA.PID,
		SystemBPID:             telB.PID,
		SystemACaps:            hs.sysA.caps,
		SystemBCaps:            hs.sysB.caps,
		CombinedBudget:         budget,
		AssignedSegments:       hs.assignedSegments,
		ActiveMovieID:          hs.activeMovieID,
		LastHeartbeat:          hs.lastHeartbeat.Unix(),
		TelemetrySource:        telSrc,
		SystemBTelemetrySource: hs.sysB.telemetrySource(),
		TelemetryStale:         staleA || staleB,
		Telemetry:              primaryTel,
		SystemBTelemetry:       telB,
	}
}

func formatUint64(v uint64) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
