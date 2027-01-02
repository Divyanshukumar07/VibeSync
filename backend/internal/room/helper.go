package room

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
	"vibesync/internal/compat"
	"vibesync/internal/helper"
	"vibesync/internal/logs"
)

func (s *Store) ensureHelperRegistryLocked() *helper.HelperRegistry {
	if s.helperRegistry == nil {
		s.helperRegistry = helper.NewHelperRegistry()
	}
	return s.helperRegistry
}

func (s *Store) ensureHelperSessionsLocked() *helper.HelperSessionManager {
	if s.helperSessions == nil {
		s.helperSessions = helper.NewHelperSessionManager()
	}
	return s.helperSessions
}

// HelperStatusView returns truthful, path-free, secret-free host helper status (FR-165, FR-178, FR-180, FR-183, FR-187, BR-031).
type HelperStatusView struct {
	SystemAEnabled  bool                           `json:"systemAEnabled"`
	WorkersActive   bool                           `json:"workersActive"`
	Authority       helper.AuthoritySummary        `json:"authority"`
	Helpers         []helper.HelperRecord          `json:"helpers,omitempty"`
	Sessions        []helper.HelperSessionSnapshot `json:"sessions,omitempty"`
	Capacity        helper.SystemBCapacityReport   `json:"capacity"`
	Loss            *helper.HelperLossSummary      `json:"loss,omitempty"`
	EnforcementNote string                         `json:"enforcementNote"`
}

// HelperStatus returns the host-only helper authority, lifecycle, live worker telemetry, loss continuity, and capacity summary.
func (s *Store) HelperStatus(ownerToken string) (HelperStatusView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.isOwner(ownerToken) {
		return HelperStatusView{}, ErrDenied
	}
	reg := s.ensureHelperRegistryLocked()
	sessions := s.ensureHelperSessionsLocked()
	workersActive := sessions.WorkersActive()
	note := "No active helper worker processes attached; System A stays OFF until host enables it."
	if workersActive {
		note = "Live helper worker process(es) active inside Windows Job Object containment (upload pacing in-process)."
	}
	records := reg.Snapshot()
	snaps := sessions.Snapshot()
	healthyWorkers := 0
	for _, sn := range snaps {
		if sn.Healthy && sn.WorkerAttached && !sn.Overloaded {
			healthyWorkers++
		}
	}
	var unavail []helper.ServiceScope
	if s.systemB != nil {
		sbSnap := s.systemB.Snapshot(s.systemAEnabled, "")
		for _, svc := range sbSnap.Services {
			if svc.State == "unavailable" || svc.State == "degraded" {
				unavail = append(unavail, svc.Scope)
			}
		}
	}
	capRep := helper.EvaluateSystemBCapacity(helper.SystemBCapacityInput{
		DemandMbps:           0,
		SystemBAcceptedMbps:  0,
		SystemARemainingMbps: 0,
		HostSystemAEnabled:   s.systemAEnabled,
	})
	return HelperStatusView{
		SystemAEnabled:  s.systemAEnabled,
		WorkersActive:   workersActive,
		Authority:       helper.HostAuthoritySummary(),
		Helpers:         records,
		Sessions:        snaps,
		Capacity:        capRep,
		Loss:            helper.BuildHelperLossSummary(records, healthyWorkers, unavail),
		EnforcementNote: note,
	}, nil
}

// ReactivateHelper allows ONLY the authenticated room host to reactivate a currently
// admitted, connected, non-expired, consented, protocol-compatible helper record (FR-033).
// Never reactivates kicked, disconnected, expired, or unconsented participants, and never
// bypasses System B acceptance or turns System A ON.
func (s *Store) ReactivateHelper(ownerToken, helperID string) (helper.HelperRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.isOwner(ownerToken) {
		return helper.HelperRecord{}, ErrDenied
	}
	id := strings.TrimSpace(helperID)
	var member *participant
	for _, p := range s.people {
		if p.ID == id {
			member = p
			break
		}
	}
	if member == nil || member.Host {
		return helper.HelperRecord{}, helper.ErrHelperNotFound
	}
	now := time.Now()
	if member.status != "admitted" || member.connections <= 0 || (!member.expiresAt.IsZero() && now.After(member.expiresAt)) {
		return helper.HelperRecord{}, ErrDenied
	}
	// Require verified prior consent in active helper sessions before reactivating.
	consented := false
	if s.helperSessions != nil {
		for _, sn := range s.helperSessions.Snapshot() {
			if sn.HelperID == id && sn.Consented {
				consented = true
				break
			}
		}
	}
	if !consented {
		return helper.HelperRecord{}, ErrDenied
	}
	rec, err := s.ensureHelperRegistryLocked().Reactivate(id, now)
	if err != nil {
		return rec, err
	}
	s.notify()
	return rec, nil
}

// EvaluateCapacityForHost evaluates System B shortfall vs remaining System A headroom
// using the room's authoritative System A flag — NEVER silently enabling System A (FR-178, BR-031, AC-080).
func (s *Store) EvaluateCapacityForHost(ownerToken string, in helper.SystemBCapacityInput) (helper.SystemBCapacityReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.isOwner(ownerToken) {
		return helper.SystemBCapacityReport{}, ErrDenied
	}
	in.HostSystemAEnabled = s.systemAEnabled
	return helper.EvaluateSystemBCapacity(in), nil
}

func (s *Store) setSystemAEnabledLocked(enabled bool) {
	if s.systemAEnabled == enabled {
		return
	}
	s.systemAEnabled = enabled
	if !enabled {
		s.ensureHelperRegistryLocked().HandleMovieTransition("host-disable-system-a", "")
		if s.helperSessions != nil {
			s.helperSessions.DisableSystemA()
		}
	}
	s.event(logs.PermissionChanged, "System A automatic helpers", "")
	s.notify()
}

// RegisterHelperSession authenticates an admitted, connected non-host member's native helper session (FR-056).
// Member identity is derived strictly from memberToken — never client-supplied IDs.
func (s *Store) RegisterHelperSession(memberToken string, req helper.SessionRegisterRequest) (helper.HelperSessionSnapshot, error) {
	s.mu.Lock()
	var member *participant
	for _, p := range s.people {
		if p.status == "admitted" && !p.Host && p.connections > 0 && EqualSecret(p.token, memberToken) {
			member = p
			break
		}
	}
	if member == nil {
		s.mu.Unlock()
		return helper.HelperSessionSnapshot{}, ErrDenied
	}
	// Validate lane authorization strictly: System B requires an explicitly accepted relay task;
	// System A is structurally locked to SystemACaps (20%/1,024 MiB/50 Mbps) and never borrows System B limits.
	lane, lerr := helper.NormalizeLane(req.Lane)
	if lerr != nil {
		s.mu.Unlock()
		return helper.HelperSessionSnapshot{}, lerr
	}
	req.Lane = lane
	if lane == helper.LaneSystemB {
		if s.systemB == nil || !s.systemB.HasAcceptedExecutableScope(member.ID) {
			s.mu.Unlock()
			return helper.HelperSessionSnapshot{}, ErrDenied
		}
		sbCom, ok := s.systemB.AcceptedRelayCommitment(member.ID)
		if !ok {
			s.mu.Unlock()
			return helper.HelperSessionSnapshot{}, ErrDenied
		}
		if req.MaxCPUPercent <= 0 || req.MaxCPUPercent > sbCom.MaxCPUPercent {
			req.MaxCPUPercent = sbCom.MaxCPUPercent
		}
		if req.MaxRAMBytes <= 0 || req.MaxRAMBytes > sbCom.MaxRAMBytes {
			req.MaxRAMBytes = sbCom.MaxRAMBytes
		}
		if req.MaxUploadMbps <= 0 || req.MaxUploadMbps > sbCom.MaxUploadMbps {
			req.MaxUploadMbps = sbCom.MaxUploadMbps
		}
	} else {
		ac := helper.SystemACaps()
		req.MaxCPUPercent = ac.MaxCPUPercent
		req.MaxRAMBytes = ac.MaxRAMBytes
		req.MaxUploadMbps = ac.MaxUploadMbps
	}
	req.Client.ID = member.ID
	req.Client.ActiveRoom = true
	req.Client.JoinedAsParticipant = true
	reg := s.ensureHelperRegistryLocked()
	sessions := s.ensureHelperSessionsLocked()
	s.mu.Unlock()

	now := time.Now()
	snap, err := sessions.Register(req, now)
	if err != nil {
		return helper.HelperSessionSnapshot{}, err
	}
	if _, err := reg.Register(req.Client, now); err != nil {
		sessions.Remove(member.ID)
		return helper.HelperSessionSnapshot{}, err
	}
	// Notify room host so Member.HelperEligible / HelperActive refresh immediately (FR-073).
	s.mu.Lock()
	s.notify()
	s.mu.Unlock()
	return snap, nil
}

// AttachHelperWorker attaches a host-supervised ManagedWorker child to an admitted helper session.
func (s *Store) AttachHelperWorker(ownerToken, helperID string, w *helper.ManagedWorker) error {
	s.mu.Lock()
	if !s.isOwner(ownerToken) {
		s.mu.Unlock()
		return ErrDenied
	}
	sessions := s.ensureHelperSessionsLocked()
	s.mu.Unlock()
	return sessions.AttachWorker(helperID, w)
}

// HeartbeatHelperSession updates live OS telemetry for memberToken's specific helper lane.
func (s *Store) HeartbeatHelperSession(memberToken, rawLane string, tel helper.WorkerTelemetry) (helper.HelperSessionSnapshot, bool, error) {
	s.mu.Lock()
	var memberID string
	for _, p := range s.people {
		if p.status == "admitted" && !p.Host && EqualSecret(p.token, memberToken) {
			memberID = p.ID
			break
		}
	}
	sysA := s.systemAEnabled
	sysBExec := memberID != "" && s.systemB != nil && s.systemB.HasAcceptedExecutableScope(memberID)
	reg := s.ensureHelperRegistryLocked()
	sessions := s.ensureHelperSessionsLocked()
	s.mu.Unlock()
	if memberID == "" {
		return helper.HelperSessionSnapshot{}, false, ErrDenied
	}
	now := time.Now()
	_ = reg.Heartbeat(memberID, now)
	snap, err := sessions.HeartbeatLane(memberID, rawLane, tel, now)
	if err != nil {
		return helper.HelperSessionSnapshot{}, sysA || sysBExec, err
	}
	return snap, sysA || sysBExec, nil
}

// DispatchChatRelaySync sends a digest-only, zero-PII verification envelope for a host-accepted
// ChatMessage to an explicitly accepted, chat-receive-permitted System B helper.
// Authoritative recipient delivery and chat history remain strictly at the room host.
func (s *Store) DispatchChatRelaySync(ctx context.Context, msg ChatMessage) (string, helper.ChatRelayReceipt, bool, bool) {
	s.mu.Lock()
	if s.systemB == nil || !s.systemB.HasAnyAcceptedChat() || s.helperSessions == nil || !s.helperSessions.WorkersActive() {
		s.mu.Unlock()
		return "", helper.ChatRelayReceipt{}, false, false
	}
	allowed := make(map[string]bool, len(s.people))
	for _, p := range s.people {
		if p.status == "admitted" && !p.Host && p.connections > 0 && s.canChatReceive(p) {
			allowed[p.ID] = true
		}
	}
	epoch := s.helperEpoch
	sessions := s.helperSessions
	sb := s.systemB
	s.mu.Unlock()
	if len(allowed) == 0 {
		return "", helper.ChatRelayReceipt{}, false, false
	}

	env := helper.SealChatEnvelope(epoch, msg.ID, msg.SenderID, msg.Name, msg.Text, msg.At)
	hid, rec, fo, err := sessions.RelayChatMessage(ctx, sb, env, func(id string) bool {
		return allowed[id]
	})
	if err != nil {
		return "", helper.ChatRelayReceipt{}, true, false
	}
	return hid, rec, fo, true
}

const maxAsyncChatRelayInFlight = 4

// DispatchChatRelayAsync opportunistically sends a digest-only verification envelope through
// an accepted System B helper with bounded concurrency (never blocking chat or playback sync).
func (s *Store) DispatchChatRelayAsync(msg ChatMessage) {
	s.mu.Lock()
	active := s.systemB != nil && s.systemB.HasAnyAcceptedChat() && s.helperSessions != nil && s.helperSessions.WorkersActive() && s.chatRelayActive < maxAsyncChatRelayInFlight
	if active {
		s.chatRelayActive++
	}
	s.mu.Unlock()
	if !active {
		return
	}
	go func() {
		defer func() {
			s.mu.Lock()
			s.chatRelayActive--
			s.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _, _, _ = s.DispatchChatRelaySync(ctx, msg)
	}()
}

// UnregisterHelperSession cleanly removes memberToken's requested lane ("system-a", "system-b",
// or both when empty). Accepted System B tasks redistribute ONLY when system-b or full session unregisters.
func (s *Store) UnregisterHelperSession(memberToken, rawLane string) error {
	s.mu.Lock()
	var memberID string
	for _, p := range s.people {
		if p.status == "admitted" && !p.Host && EqualSecret(p.token, memberToken) {
			memberID = p.ID
			break
		}
	}
	if memberID == "" {
		s.mu.Unlock()
		return ErrDenied
	}
	lane := strings.ToLower(strings.TrimSpace(rawLane))
	sessions := s.helperSessions
	if lane == "" && s.helperRegistry != nil {
		_, _ = s.helperRegistry.HandleDisconnect(memberID, time.Now(), helper.DefaultDisconnectGrace)
	}
	if (lane == "" || lane == helper.LaneSystemB) && s.systemB != nil && s.systemB.HasAcceptedExecutableScope(memberID) {
		s.systemB.RedistributeOnDisconnect(memberID, s.onlineAdmittedIDsLocked(memberID), nil, "Helper unregistered; attempted redistribution across already-accepting helpers.", time.Now())
		s.notify()
	}
	s.mu.Unlock()
	if sessions != nil {
		sessions.RemoveLane(memberID, lane)
	}
	return nil
}

// RouteMovieSegment computes the safe, mixed-content-free Stage 6 route decision for one viewer (FR-050, FR-168).
func (s *Store) RouteMovieSegment(viewerToken, movieID, genToken, asset string, isTLS bool, excludeID string) (helper.SegmentRouteDecision, error) {
	gm := compat.GenPattern.FindStringSubmatch(genToken)
	if gm == nil || !compat.AssetPattern.MatchString(asset) || strings.HasSuffix(asset, ".m3u8") {
		return helper.SegmentRouteDecision{}, compat.ErrInvalid
	}
	if !s.MediaAllowed(viewerToken) {
		return helper.SegmentRouteDecision{}, ErrDenied
	}
	genID, _ := strconv.ParseUint(gm[1], 10, 64)
	fallbackURL := fmt.Sprintf("/api/movie/%s/compat/%s/%s", movieID, genToken, asset)

	s.mu.Lock()
	if s.movie == nil || s.movie.ID != movieID || s.movie.compat == nil {
		s.mu.Unlock()
		return helper.SegmentRouteDecision{}, compat.ErrNotFound
	}
	if k, isAudio := compat.ParseAudioTrackAsset(asset); isAudio && !s.audioPolicyLocked().Allows(k) {
		s.mu.Unlock()
		return helper.SegmentRouteDecision{}, compat.ErrForbidden
	}
	sysA := s.systemAEnabled
	sess := s.movie.compat
	sessions := s.ensureHelperSessionsLocked()
	sb := s.systemB
	s.mu.Unlock()

	activeGen, _ := sess.ActiveStatus()
	req := helper.SegmentAllocRequest{
		HostSystemAEnabled: sysA,
		MovieID:            movieID,
		ActiveGeneration:   activeGen,
		AssetGeneration:    genID,
		AssetName:          asset,
		DemandMbps:         5.0,
		CacheCovered:       activeGen != 0 && genID == activeGen,
	}
	if strings.TrimSpace(excludeID) != "" {
		req.ExcludeHelperIDs = map[string]bool{strings.TrimSpace(excludeID): true}
	}
	return sessions.ResolveRoute(req, sb, isTLS, fallbackURL), nil
}

// ServeCompatSegmentViaHelper routes a Stage 6 segment request through a healthy consented
// helper worker when host System A is ON OR when a participant explicitly accepted a System B
// executable relay task (independent of System A, FR-171, FR-174, FR-179).
func (s *Store) ServeCompatSegmentViaHelper(ctx context.Context, viewerToken, movieID, genToken, asset, localBaseURL string) (helperID, sourceMode string, data []byte, sha string, failover, handled bool) {
	if localBaseURL == "" || !s.MediaAllowed(viewerToken) {
		return "", "", nil, "", false, false
	}
	gm := compat.GenPattern.FindStringSubmatch(genToken)
	if gm == nil || !compat.AssetPattern.MatchString(asset) || strings.HasSuffix(asset, ".m3u8") {
		return "", "", nil, "", false, false
	}
	genID, _ := strconv.ParseUint(gm[1], 10, 64)

	s.mu.Lock()
	hasB := s.systemB != nil && s.systemB.HasAnyAcceptedRelay()
	sysA := s.systemAEnabled
	if (!sysA && !hasB) || s.helperSessions == nil || !s.helperSessions.WorkersActive() || s.helperSigner == nil || s.movie == nil || s.movie.ID != movieID || s.movie.compat == nil {
		s.mu.Unlock()
		return "", "", nil, "", false, false
	}
	if k, isAudio := compat.ParseAudioTrackAsset(asset); isAudio && !s.audioPolicyLocked().Allows(k) {
		s.mu.Unlock()
		return "", "", nil, "", false, false
	}
	signer := s.helperSigner
	epoch := s.helperEpoch
	sess := s.movie.compat
	sessions := s.helperSessions
	sb := s.systemB
	s.mu.Unlock()

	activeGen, _ := sess.ActiveStatus()
	if activeGen == 0 || genID != activeGen {
		return "", "", nil, "", true, false
	}
	srcURL := fmt.Sprintf("%s/api/helper/segment/%s/g%d/%s", strings.TrimRight(localBaseURL, "/"), movieID, genID, asset)
	hid, mode, body, digest, fo, err := sessions.PickAndRelaySegment(
		ctx,
		sb,
		helper.SegmentAllocRequest{
			HostSystemAEnabled: sysA,
			MovieID:            movieID,
			ActiveGeneration:   activeGen,
			AssetGeneration:    genID,
			AssetName:          asset,
			DemandMbps:         5.0,
			CacheCovered:       true,
		},
		srcURL,
		func(targetHelperID, lane string) (string, error) {
			s.mu.Lock()
			var authorized bool
			if lane == helper.LaneSystemB {
				authorized = s.systemB != nil && s.systemB.HasAcceptedRelayScope(targetHelperID, asset)
			} else {
				authorized = s.systemAEnabled
			}
			ok := authorized && s.helperEpoch == epoch && s.movie != nil && s.movie.ID == movieID && s.helperMemberAdmittedLocked(targetHelperID)
			s.mu.Unlock()
			if !ok {
				return "", ErrDenied
			}
			return signer.Sign(helper.SourceTokenClaims{
				RoomEpoch:  epoch,
				HelperID:   targetHelperID,
				Lane:       lane,
				MovieID:    movieID,
				Generation: genID,
				AssetName:  asset,
				ExpiresAt:  time.Now().Add(30 * time.Second).Unix(),
			})
		},
		"",
	)
	if err != nil {
		return "", "", nil, "", true, false
	}
	return hid, mode, body, digest, fo, true
}

// SystemAEnabled returns the current host-controlled System A policy (defaults false).
func (s *Store) SystemAEnabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.systemAEnabled
}

// ApplySystemA updates the room's System A Automatic Movie Helpers policy (FR-165).
// Only the authenticated, admitted room host may change this setting.
func (sub *Subscription) ApplySystemA(enabled *bool) error {
	s, p := sub.store, sub.person
	s.mu.Lock()
	defer s.mu.Unlock()
	if sub.closed || p.status != "admitted" || !p.Host || !s.isOwner(p.token) {
		return ErrDenied
	}
	if enabled == nil {
		return ErrAction
	}
	s.setSystemAEnabledLocked(*enabled)
	return nil
}

// SnapshotSegmentCatalog returns a host-only, path-free Stage 6 segment-source snapshot (FR-186).
func (s *Store) SnapshotSegmentCatalog(ownerToken string) (helper.SegmentCatalog, error) {
	s.mu.Lock()
	if !s.isOwner(ownerToken) {
		s.mu.Unlock()
		return helper.SegmentCatalog{}, ErrDenied
	}
	out := helper.SegmentCatalog{
		SystemAEnabled: s.systemAEnabled,
	}
	if s.movie == nil || s.movie.compat == nil {
		if s.movie != nil {
			out.ActiveMovie = true
			out.MovieID = s.movie.ID
		}
		s.mu.Unlock()
		return out, nil
	}
	sess := s.movie.compat
	policy := s.audioPolicyLocked()
	s.mu.Unlock()

	snap := sess.SnapshotCatalog(policy)
	out.ActiveMovie = true
	out.MovieID = snap.MovieID
	out.ActiveGeneration = snap.ActiveGeneration
	out.OffsetSec = snap.Offset
	out.WindowStartSec = snap.WindowStart
	out.WindowEndSec = snap.WindowEnd
	out.WorkerState = string(snap.WorkerState)
	out.MultiAudio = snap.MultiAudio
	out.DefaultAudio = snap.DefaultAudio
	out.AllowAlternate = snap.AllowAlternate
	out.TotalCachedBytes = snap.TotalCachedBytes
	out.EffectiveLimitBytes = snap.EffectiveLimitBytes
	out.LowDisk = snap.LowDisk
	out.RetiredGenerations = snap.RetiredGenerations
	if len(snap.Segments) > 0 {
		out.Segments = make([]helper.SegmentDescriptor, len(snap.Segments))
		for i, seg := range snap.Segments {
			out.Segments[i] = helper.SegmentDescriptor{
				MovieID:        seg.MovieID,
				Generation:     seg.Generation,
				Rendition:      seg.Rendition,
				AssetName:      seg.AssetName,
				Kind:           string(seg.Kind),
				Seq:            seg.Seq,
				Batch:          seg.Batch,
				SourceStartSec: seg.SourceStart,
				DurationSec:    seg.Duration,
				SizeBytes:      seg.Size,
				Discontinuity:  seg.Discontinuity,
				CacheCovered:   seg.CacheCovered,
			}
		}
	}
	return out, nil
}

func (s *Store) helperMemberAdmittedLocked(memberID string) bool {
	if memberID == "" {
		return false
	}
	for _, p := range s.people {
		if p.ID == memberID && p.status == "admitted" && p.connections > 0 {
			return true
		}
	}
	return false
}

// IssueHelperSegmentToken mints a scoped HMAC-SHA256 token for one Stage 6 segment
// strictly when the host has enabled System A, helperID is an admitted online member,
// and the asset complies with MediaPermissions (FR-165, FR-186, AC-087).
func (s *Store) IssueHelperSegmentToken(ownerToken, helperID, asset string, ttl time.Duration) (string, helper.SourceTokenClaims, error) {
	if ttl <= 0 || ttl > helper.MaxTokenTTL {
		ttl = 30 * time.Second
	}
	helperID = strings.TrimSpace(helperID)
	if helperID == "" || !compat.AssetPattern.MatchString(asset) || strings.HasSuffix(asset, ".m3u8") {
		return "", helper.SourceTokenClaims{}, compat.ErrInvalid
	}
	s.mu.Lock()
	if !s.isOwner(ownerToken) {
		s.mu.Unlock()
		return "", helper.SourceTokenClaims{}, ErrDenied
	}
	if !s.systemAEnabled && (s.systemB == nil || !s.systemB.HasAcceptedRelayScope(helperID, asset)) {
		s.mu.Unlock()
		return "", helper.SourceTokenClaims{}, helper.ErrSystemADisabled
	}
	lane := helper.LaneSystemA
	if !s.systemAEnabled {
		lane = helper.LaneSystemB
	}
	if !s.helperMemberAdmittedLocked(helperID) {
		s.mu.Unlock()
		return "", helper.SourceTokenClaims{}, ErrDenied
	}
	if s.helperSigner == nil || s.movie == nil || s.movie.compat == nil {
		s.mu.Unlock()
		return "", helper.SourceTokenClaims{}, compat.ErrNotFound
	}
	if k, isAudio := compat.ParseAudioTrackAsset(asset); isAudio && !s.audioPolicyLocked().Allows(k) {
		s.mu.Unlock()
		return "", helper.SourceTokenClaims{}, compat.ErrForbidden
	}
	signer := s.helperSigner
	epoch := s.helperEpoch
	movieID := s.movie.ID
	sess := s.movie.compat
	s.mu.Unlock()

	genID, _ := sess.ActiveStatus()
	if genID == 0 {
		return "", helper.SourceTokenClaims{}, compat.ErrNotReady
	}
	claims := helper.SourceTokenClaims{
		RoomEpoch:  epoch,
		HelperID:   helperID,
		Lane:       lane,
		MovieID:    movieID,
		Generation: genID,
		AssetName:  asset,
		ExpiresAt:  time.Now().Add(ttl).Unix(),
	}
	tok, err := signer.Sign(claims)
	if err != nil {
		return "", helper.SourceTokenClaims{}, err
	}
	return tok, claims, nil
}

// OpenHelperSegment authenticates a scoped helper segment token against the active
// room epoch, System A toggle, movie ID, generation, and MediaPermissions, then pins
// the underlying Stage 6 SegmentHandle and attaches its verified SHA-256 digest (FR-186, AC-087).
func (s *Store) OpenHelperSegment(token, movieID, genToken, asset string) (*compat.SegmentHandle, helper.SegmentDescriptor, error) {
	gm := compat.GenPattern.FindStringSubmatch(genToken)
	if gm == nil || !compat.AssetPattern.MatchString(asset) || strings.HasSuffix(asset, ".m3u8") {
		return nil, helper.SegmentDescriptor{}, compat.ErrInvalid
	}
	genID, _ := strconv.ParseUint(gm[1], 10, 64)

	s.mu.Lock()
	if !s.systemAEnabled && (s.systemB == nil || !s.systemB.HasAnyAcceptedRelay()) {
		s.mu.Unlock()
		return nil, helper.SegmentDescriptor{}, helper.ErrSystemADisabled
	}
	if s.helperSigner == nil || s.movie == nil || s.movie.ID != movieID || s.movie.compat == nil {
		s.mu.Unlock()
		return nil, helper.SegmentDescriptor{}, ErrDenied
	}
	signer := s.helperSigner
	epoch := s.helperEpoch
	sess := s.movie.compat
	policy := s.audioPolicyLocked()
	s.mu.Unlock()

	claims, err := signer.Verify(token, epoch, movieID, genID, asset, time.Now())
	if err != nil {
		return nil, helper.SegmentDescriptor{}, fmt.Errorf("%w: %w", ErrDenied, err)
	}
	activeGen, _ := sess.ActiveStatus()
	if activeGen == 0 || genID != activeGen {
		return nil, helper.SegmentDescriptor{}, fmt.Errorf("%w: %w", ErrDenied, helper.ErrTokenScope)
	}
	s.mu.Lock()
	laneAuthorized := func(lane string) bool {
		// Fail closed: require an explicit lane claim so System A tokens can never
		// cross over and authorize System B (or vice versa) after a toggle change (FR-057).
		if lane == helper.LaneSystemB {
			return s.systemB != nil && s.systemB.HasAcceptedRelayScope(claims.HelperID, asset)
		}
		if lane == helper.LaneSystemA {
			return s.systemAEnabled
		}
		return false
	}
	memberOK := laneAuthorized(claims.Lane) && s.helperEpoch == epoch && s.movie != nil && s.movie.compat == sess && s.helperMemberAdmittedLocked(claims.HelperID)
	s.mu.Unlock()
	if !memberOK {
		return nil, helper.SegmentDescriptor{}, ErrDenied
	}
	h, err := sess.AcquireAssetWithPolicy(genToken, asset, policy)
	if err != nil {
		return nil, helper.SegmentDescriptor{}, err
	}

	activeGenAfter, _ := sess.ActiveStatus()
	s.mu.Lock()
	stillValid := activeGenAfter == genID && laneAuthorized(claims.Lane) && s.helperEpoch == epoch && s.movie != nil && s.movie.compat == sess && s.helperMemberAdmittedLocked(claims.HelperID)
	if k, isAudio := compat.ParseAudioTrackAsset(asset); stillValid && isAudio {
		stillValid = s.audioPolicyLocked().Allows(k)
	}
	s.mu.Unlock()
	if !stillValid {
		_ = h.Close()
		return nil, helper.SegmentDescriptor{}, ErrDenied
	}

	digest, sizeBytes, err := helper.ComputeSHA256(h.File)
	if err != nil {
		_ = h.Close()
		return nil, helper.SegmentDescriptor{}, err
	}
	desc := helper.SegmentDescriptor{
		MovieID:        h.Meta.Key.MovieID,
		Generation:     h.Meta.Key.Generation,
		Rendition:      h.Meta.Key.Rendition,
		AssetName:      h.Meta.Key.Name(),
		Kind:           string(h.Meta.Key.Kind),
		Seq:            h.Meta.Key.Seq,
		Batch:          h.Meta.Key.Batch,
		SourceStartSec: h.Meta.SourceStart,
		DurationSec:    h.Meta.Duration,
		SizeBytes:      sizeBytes,
		Discontinuity:  h.Meta.Discontinuity,
		CacheCovered:   true,
		SHA256:         digest,
	}
	return h, desc, nil
}
