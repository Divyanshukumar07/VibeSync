package helper

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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

var (
	ErrSessionInvalid      = errors.New("Invalid helper session registration.")
	ErrSessionEndpoint     = errors.New("Helper endpoint must be a literal loopback or private IPv4 HTTP(S) URL.")
	ErrIncompatibleVersion = errors.New("Incompatible helper protocol version.")
	ErrClientIneligible    = errors.New("Client is not eligible to run as a helper.")
	ErrNoActiveWorker      = errors.New("No supervised helper worker attached.")
	ErrWorkerCacheMiss     = errors.New("worker cache miss")
)

// SessionRegisterRequest describes an authenticated native helper joining the room data plane (FR-056).
// RelayAuthToken is an ephemeral per-session secret used strictly server-to-peer and never returned or logged.
type SessionRegisterRequest struct {
	Client         ClientDescriptor `json:"client"`
	Endpoint       string           `json:"endpoint,omitempty"`
	RelayAuthToken string           `json:"relayAuthToken,omitempty"`
	Scopes         []ServiceScope   `json:"scopes,omitempty"`
	MaxRAMBytes    int64            `json:"maxRamBytes,omitempty"`
	MaxUploadMbps  int              `json:"maxUploadMbps,omitempty"`
	MaxCPUPercent  int              `json:"maxCpuPercent,omitempty"`
}

// HelperSessionSnapshot is a path-free, secret-free telemetry view of one registered helper session (FR-183).
type HelperSessionSnapshot struct {
	HelperID         string          `json:"helperId"`
	Platform         Platform        `json:"platform"`
	Runtime          RuntimeKind     `json:"runtime"`
	ProtocolVersion  int             `json:"protocolVersion"`
	Healthy          bool            `json:"healthy"`
	Consented        bool            `json:"consented"`
	Eligible         bool            `json:"eligible"`
	WorkerAttached   bool            `json:"workerAttached"`
	InJobObject      bool            `json:"inJobObject"`
	PID              int             `json:"pid,omitempty"`
	AssignedSegments int             `json:"assignedSegments"`
	ActiveMovieID    string          `json:"activeMovieId,omitempty"`
	LastHeartbeat    int64           `json:"lastHeartbeatUnix"`
	Telemetry        WorkerTelemetry `json:"telemetry"`
}

// SegmentRouteDecision is the server-authoritative route decision returned to players (FR-050, FR-168).
// Mixed-content safety: HTTPS guests NEVER receive a plain http:// helper relay URL.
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

type helperSession struct {
	id               string
	platform         Platform
	runtime          RuntimeKind
	protocolVersion  int
	endpoint         string
	relayAuth        string
	scopes           []ServiceScope
	consented        bool
	eligible         bool
	healthy          bool
	maxCPU           float64
	maxRAM           int64
	maxMbps          float64
	lastHeartbeat    time.Time
	activeMovieID    string
	assignedSegments int
	activeMbps       float64
	telemetry        WorkerTelemetry
	worker           *ManagedWorker
}

// IsSafeLANPeerEndpoint strictly permits http/https URLs with literal loopback or
// private RFC1918 IPv4 hosts (no DNS rebinding, no 169.254.0.0/16 metadata, no userinfo).
func IsSafeLANPeerEndpoint(raw string) bool {
	if strings.TrimSpace(raw) == "" {
		return true // local/host-supervised worker needs no advertised remote URL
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

func validTelemetry(t WorkerTelemetry) bool {
	return t.CachedBytes >= 0 && t.BytesFetched >= 0 && t.BytesRelayed >= 0 &&
		t.SegmentsRelayed >= 0 && t.DiskWrites >= 0 && t.SegmentsCached >= 0 &&
		validNonNegFinite(t.LastLatencyMs) && validNonNegFinite(t.UptimeSec)
}

// HelperSessionManager tracks authenticated native helper sessions, optional host-supervised
// isolated worker children, real OS telemetry, System A assignment/failover, and clean shutdown.
// Zero OS-specific code lives here so macOS/Linux native clients share the same protocol (FR-056).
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

// Register validates protocol compatibility, platform eligibility, consent, and endpoint safety.
func (m *HelperSessionManager) Register(req SessionRegisterRequest, now time.Time) (HelperSessionSnapshot, error) {
	id := strings.TrimSpace(req.Client.ID)
	if !validIdentifier(id, MaxClientIDLen) {
		return HelperSessionSnapshot{}, ErrSessionInvalid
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
	maxCPU := float64(caps.MaxCPUPercent)
	maxRAM := caps.MaxRAMBytes
	maxMbps := float64(caps.MaxUploadMbps)
	if req.MaxCPUPercent > 0 && req.MaxCPUPercent <= 100 {
		maxCPU = float64(req.MaxCPUPercent)
	}
	if req.MaxRAMBytes > 0 && req.MaxRAMBytes <= MaxSystemBRAMBytes {
		maxRAM = req.MaxRAMBytes
	}
	if req.MaxUploadMbps > 0 && req.MaxUploadMbps <= MaxSystemBUploadMbps {
		maxMbps = float64(req.MaxUploadMbps)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.sessions[id]; !exists && len(m.sessions) >= MaxHelpers {
		return HelperSessionSnapshot{}, ErrHelperLimitReached
	}
	prev := m.sessions[id]
	var prevWorker *ManagedWorker
	if prev != nil {
		prevWorker = prev.worker
	}
	hs := &helperSession{
		id:              id,
		platform:        Platform(strings.ToLower(strings.TrimSpace(string(req.Client.Platform)))),
		runtime:         RuntimeKind(strings.ToLower(strings.TrimSpace(string(req.Client.Runtime)))),
		protocolVersion: req.Client.ProtocolVersion,
		endpoint:        strings.TrimRight(strings.TrimSpace(req.Endpoint), "/"),
		relayAuth:       relayAuth,
		scopes:          scopes,
		consented:       req.Client.SystemAConsent,
		eligible:        el.SystemAEligible || el.SystemBEligible,
		healthy:         true,
		maxCPU:          maxCPU,
		maxRAM:          maxRAM,
		maxMbps:         maxMbps,
		lastHeartbeat:   now,
		worker:          prevWorker,
	}
	m.sessions[id] = hs
	return snapshotSession(hs), nil
}

// AttachWorker binds a supervised ManagedWorker process to an already-registered helper session.
// Replacing an existing worker closes the previous child process cleanly.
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
	old := hs.worker
	hs.worker = w
	hs.healthy = true
	hs.telemetry.PID = w.PID()
	hs.telemetry.InJobObject = w.InJobObject()
	m.mu.Unlock()
	if old != nil && old != w {
		_ = old.Close()
	}
	return nil
}

// Heartbeat refreshes liveness and real OS-measured worker metrics for helperID.
func (m *HelperSessionManager) Heartbeat(helperID string, t WorkerTelemetry, now time.Time) (HelperSessionSnapshot, error) {
	if !validTelemetry(t) {
		return HelperSessionSnapshot{}, ErrSessionInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	hs := m.sessions[helperID]
	if hs == nil {
		return HelperSessionSnapshot{}, ErrHelperNotFound
	}
	hs.lastHeartbeat = now
	hs.healthy = true
	if hs.worker != nil {
		t.PID = hs.worker.PID()
		t.InJobObject = hs.worker.InJobObject()
	}
	hs.telemetry = t
	return snapshotSession(hs), nil
}

// DisableSystemA clears all active System A movie assignments without stopping accepted System B work.
func (m *HelperSessionManager) DisableSystemA() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, hs := range m.sessions {
		hs.activeMovieID = ""
		hs.assignedSegments = 0
		hs.activeMbps = 0
	}
}

// OnlineMap returns currently healthy helper session IDs.
func (m *HelperSessionManager) OnlineMap() map[string]bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]bool, len(m.sessions))
	for id, hs := range m.sessions {
		if hs.healthy {
			out[id] = true
		}
	}
	return out
}

// Disconnect marks helperID unhealthy, clears its System A load, and closes any attached worker outside lock.
func (m *HelperSessionManager) Disconnect(helperID string) bool {
	m.mu.Lock()
	hs := m.sessions[helperID]
	if hs == nil {
		m.mu.Unlock()
		return false
	}
	hs.healthy = false
	hs.relayAuth = ""
	hs.activeMovieID = ""
	hs.assignedSegments = 0
	hs.activeMbps = 0
	w := hs.worker
	hs.worker = nil
	m.mu.Unlock()
	if w != nil {
		_ = w.Close()
	}
	return true
}

// Detach synchronously removes helperID from the session table and returns any
// attached ManagedWorker so the caller can close the child process outside its own lock.
func (m *HelperSessionManager) Detach(helperID string) *ManagedWorker {
	m.mu.Lock()
	defer m.mu.Unlock()
	hs := m.sessions[helperID]
	if hs == nil {
		return nil
	}
	w := hs.worker
	delete(m.sessions, helperID)
	return w
}

// Remove deletes helperID and shuts down any attached worker process outside lock.
func (m *HelperSessionManager) Remove(helperID string) bool {
	m.mu.Lock()
	hs := m.sessions[helperID]
	if hs == nil {
		m.mu.Unlock()
		return false
	}
	w := hs.worker
	delete(m.sessions, helperID)
	m.mu.Unlock()
	if w != nil {
		_ = w.Close()
	}
	return true
}

// Clear terminates all attached child workers and empties the session table (room shutdown).
func (m *HelperSessionManager) Clear() {
	m.mu.Lock()
	var workers []*ManagedWorker
	for _, hs := range m.sessions {
		if hs.worker != nil {
			workers = append(workers, hs.worker)
		}
	}
	m.sessions = make(map[string]*helperSession)
	m.mu.Unlock()
	for _, w := range workers {
		_ = w.Close()
	}
}

// Sweep marks sessions stale when their heartbeat exceeds timeout and closes crashed/stale workers.
func (m *HelperSessionManager) Sweep(now time.Time, timeout time.Duration) []string {
	if timeout <= 0 {
		timeout = DefaultHeartbeatTimeout
	}
	m.mu.Lock()
	var stale []string
	var workers []*ManagedWorker
	for id, hs := range m.sessions {
		if hs.healthy && now.Sub(hs.lastHeartbeat) >= timeout {
			hs.healthy = false
			hs.activeMovieID = ""
			hs.assignedSegments = 0
			hs.activeMbps = 0
			if hs.worker != nil {
				workers = append(workers, hs.worker)
				hs.worker = nil
			}
			stale = append(stale, id)
		}
	}
	m.mu.Unlock()
	for _, w := range workers {
		_ = w.Close()
	}
	sort.Strings(stale)
	return stale
}

// WorkersActive reports whether any healthy session currently supervises a live worker child
// or exposes an authenticated native peer relay transport.
func (m *HelperSessionManager) WorkersActive() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, hs := range m.sessions {
		if hs.healthy && (hs.worker != nil || (hs.endpoint != "" && hs.relayAuth != "")) {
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

// CapacityStates merges live System A session usage with accepted System B commitments
// from sb (zero double counting) for adaptive allocation (FR-167, FR-175).
func (m *HelperSessionManager) CapacityStates(sb *SystemBManager, requireTransport bool) []HelperCapacityState {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]HelperCapacityState, 0, len(m.sessions))
	for _, hs := range m.sessions {
		if requireTransport && hs.worker == nil && (hs.endpoint == "" || hs.relayAuth == "") {
			continue
		}
		var bCPU, bMbps float64
		var bRAM int64
		if sb != nil {
			bCPU, bRAM, bMbps = sb.AcceptedHelperCommitments(hs.id)
		}
		out = append(out, HelperCapacityState{
			ID:                  hs.id,
			Healthy:             hs.healthy,
			Consented:           hs.consented,
			Eligible:            hs.eligible,
			SystemAActiveMbps:   hs.activeMbps,
			SystemBReservedMbps: bMbps,
			SystemBReservedCPU:  bCPU,
			SystemAAllocatedRAM: hs.telemetry.CachedBytes,
			SystemBReservedRAM:  bRAM,
			SafeTotalCPU:        math.Max(hs.maxCPU, float64(SystemAMaxCPUPercent)),
			SafeTotalRAM:        max(hs.maxRAM, SystemAMaxRAMBytes),
			SafeTotalUploadMbps: math.Max(hs.maxMbps, float64(SystemAMaxUploadMbps)),
			LatencyMs:           hs.telemetry.LastLatencyMs,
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
			endpoint = hs.endpoint
			hasWorker = hs.worker != nil
		}
		m.mu.Unlock()
		if endpoint != "" {
			out.URL = endpoint + "/segment/" + req.MovieID + "/g" + formatUint64(req.ActiveGeneration) + "/" + req.AssetName
		} else if hasWorker {
			// Host-supervised worker relays via same-origin Stage 6 URL without exposing worker secrets.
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

// PickAndRelaySegment executes one real Stage 6 relay via either an attached local ManagedWorker
// OR an authenticated remote native helper participant's peer relay listener (running its own
// isolated vibesync-helper.exe inside a Windows Job Object). On any error/crash/digest mismatch,
// it marks the helper unhealthy and retries another healthy consented helper or returns failover=true.
func (m *HelperSessionManager) PickAndRelaySegment(
	ctx context.Context,
	sb *SystemBManager,
	req SegmentAllocRequest,
	sourceURL string,
	issueToken func(helperID string) (string, error),
	expectedSHA string,
) (helperID string, data []byte, shaHex string, failover bool, err error) {
	exclude := make(map[string]bool)
	for k, v := range req.ExcludeHelperIDs {
		exclude[k] = v
	}
	for attempt := 0; attempt < 3; attempt++ {
		states := m.CapacityStates(sb, true)
		if len(states) == 0 {
			return "", nil, "", failover || len(exclude) > 0, ErrNoActiveWorker
		}
		tryReq := req
		tryReq.ExcludeHelperIDs = exclude
		res := AllocateSegment(tryReq, states)
		if res.Source != SourceHelperPeer || res.HelperID == "" {
			return "", nil, "", failover || res.Failover, ErrNoActiveWorker
		}
		m.mu.Lock()
		hs := m.sessions[res.HelperID]
		var w *ManagedWorker
		var ep, rAuth string
		var cli *http.Client
		if hs != nil && hs.healthy {
			w = hs.worker
			ep = hs.endpoint
			rAuth = hs.relayAuth
			cli = m.peerClient
		}
		m.mu.Unlock()
		if w == nil && (ep == "" || rAuth == "" || cli == nil) {
			exclude[res.HelperID] = true
			failover = true
			continue
		}
		tok, terr := issueToken(res.HelperID)
		if terr != nil {
			return "", nil, "", failover, terr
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
			// Mark crashed/unreachable helper unhealthy and retry another consented healthy helper.
			m.Disconnect(res.HelperID)
			exclude[res.HelperID] = true
			failover = true
			continue
		}
		if w != nil {
			if stats, serr := w.Stats(ctx); serr == nil {
				m.mu.Lock()
				if cur := m.sessions[res.HelperID]; cur != nil {
					cur.activeMovieID = req.MovieID
					cur.assignedSegments++
					cur.lastHeartbeat = time.Now()
					stats.PID = w.PID()
					stats.InJobObject = w.InJobObject()
					if stats.LastLatencyMs <= 0 {
						stats.LastLatencyMs = latMs
					}
					cur.telemetry = stats
				}
				m.mu.Unlock()
			}
		} else {
			m.mu.Lock()
			if cur := m.sessions[res.HelperID]; cur != nil {
				cur.activeMovieID = req.MovieID
				cur.assignedSegments++
				cur.lastHeartbeat = time.Now()
				cur.telemetry.BytesRelayed += int64(len(data))
				cur.telemetry.SegmentsRelayed++
				cur.telemetry.LastLatencyMs = latMs
			}
			m.mu.Unlock()
		}
		return res.HelperID, data, shaHex, failover || len(exclude) > 0, nil
	}
	return "", nil, "", true, ErrNoActiveWorker
}

func snapshotSession(hs *helperSession) HelperSessionSnapshot {
	tel := hs.telemetry
	inJob := tel.InJobObject
	if hs.worker != nil {
		tel.PID = hs.worker.PID()
		tel.InJobObject = hs.worker.InJobObject()
		inJob = tel.InJobObject
	}
	return HelperSessionSnapshot{
		HelperID:         hs.id,
		Platform:         hs.platform,
		Runtime:          hs.runtime,
		ProtocolVersion:  hs.protocolVersion,
		Healthy:          hs.healthy,
		Consented:        hs.consented,
		Eligible:         hs.eligible,
		WorkerAttached:   hs.worker != nil || (hs.endpoint != "" && hs.relayAuth != ""),
		InJobObject:      inJob,
		PID:              tel.PID,
		AssignedSegments: hs.assignedSegments,
		ActiveMovieID:    hs.activeMovieID,
		LastHeartbeat:    hs.lastHeartbeat.Unix(),
		Telemetry:        tel,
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
