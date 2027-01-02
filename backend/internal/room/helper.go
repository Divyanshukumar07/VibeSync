package room

import (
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

// HelperStatusView returns truthful, path-free, secret-free host helper status (FR-165, FR-178, FR-180, FR-187, BR-031).
type HelperStatusView struct {
	SystemAEnabled  bool                        `json:"systemAEnabled"`
	WorkersActive   bool                        `json:"workersActive"` // honest: no relay workers run yet
	Authority       helper.AuthoritySummary     `json:"authority"`
	Helpers         []helper.HelperRecord       `json:"helpers,omitempty"`
	Capacity        helper.SystemBCapacityReport `json:"capacity"`
	EnforcementNote string                      `json:"enforcementNote"`
}

// HelperStatus returns the host-only helper authority, lifecycle, and capacity summary.
func (s *Store) HelperStatus(ownerToken string) (HelperStatusView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.isOwner(ownerToken) {
		return HelperStatusView{}, ErrDenied
	}
	reg := s.ensureHelperRegistryLocked()
	capRep := helper.EvaluateSystemBCapacity(helper.SystemBCapacityInput{
		DemandMbps:           0,
		SystemBAcceptedMbps:  0,
		SystemARemainingMbps: 0,
		HostSystemAEnabled:   s.systemAEnabled,
	})
	return HelperStatusView{
		SystemAEnabled:  s.systemAEnabled,
		WorkersActive:   false,
		Authority:       helper.HostAuthoritySummary(),
		Helpers:         reg.Snapshot(),
		Capacity:        capRep,
		EnforcementNote: "No multi-PC relay workers run in this build; System A stays OFF until host enables it.",
	}, nil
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
	}
	s.event(logs.PermissionChanged, "System A automatic helpers", "")
	s.notify()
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
	if !s.systemAEnabled {
		s.mu.Unlock()
		return "", helper.SourceTokenClaims{}, helper.ErrSystemADisabled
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
	if !s.systemAEnabled {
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
	memberOK := s.systemAEnabled && s.helperEpoch == epoch && s.movie != nil && s.movie.compat == sess && s.helperMemberAdmittedLocked(claims.HelperID)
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
	stillValid := activeGenAfter == genID && s.systemAEnabled && s.helperEpoch == epoch && s.movie != nil && s.movie.compat == sess && s.helperMemberAdmittedLocked(claims.HelperID)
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
