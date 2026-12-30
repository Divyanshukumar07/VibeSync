package updater

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"vibesync/internal/version"
)

const (
	peerTokenTTL         = 15 * time.Minute
	maxPeerTokens        = 64
	maxPeerDownloads     = 2
	lanChunkBytes        = int64(1024 * 1024)     // 1 MiB resumable Range chunks
	DefaultLANRateBytes  = int64(4 * 1024 * 1024) // 4 MiB/s (~32 Mbps) cap so HLS/WebRTC never starve
	maxLANChunkRetries   = 3
)

var (
	ErrPeerUnauthorized  = errors.New("authorized LAN desktop session required for update transfer")
	ErrPeerRateBusy      = errors.New("too many concurrent LAN update transfers; retry shortly")
	ErrNoVerifiedSource  = errors.New("no trusted compatible update source is currently available")
	ErrVersionMismatch   = errors.New("Windows app version does not match the approved room version")
	safePackageIDPattern = regexp.MustCompile(`^[a-z0-9]+-[a-z0-9]+-[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.\-]+)?-[0-9a-f]{12}$`)
)

type peerTokenEntry struct {
	token     string
	boundIP   netip.Addr
	expiresAt time.Time
}

// IsSafePackageID checks that a peer-supplied package identifier contains zero path syntax.
func IsSafePackageID(id string) bool {
	return len(id) <= 128 && safePackageIDPattern.MatchString(id)
}

func randomPeerToken() string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// IssuePeerSession mints a short-lived, read-only, update-scoped token for an eligible LAN desktop peer.
// This token grants ZERO room membership, ZERO movie access, and ZERO host/admin privileges.
func (s *Service) IssuePeerSession() string {
	return s.IssuePeerSessionForIP(netip.Addr{})
}

// IssuePeerSessionForIP mints an update-scoped token bound to the requesting peer's TCP IP address.
func (s *Service) IssuePeerSessionForIP(boundIP netip.Addr) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.issuePeerSessionLocked(boundIP, s.now())
}

func (s *Service) issuePeerSessionLocked(boundIP netip.Addr, now time.Time) string {
	s.prunePeerTokensLocked(now)
	if len(s.peerTokens) >= maxPeerTokens {
		// Evict oldest expiring token to remain strictly bounded in RAM.
		oldest := 0
		for i := 1; i < len(s.peerTokens); i++ {
			if s.peerTokens[i].expiresAt.Before(s.peerTokens[oldest].expiresAt) {
				oldest = i
			}
		}
		s.peerTokens = append(s.peerTokens[:oldest], s.peerTokens[oldest+1:]...)
	}
	tok := randomPeerToken()
	if boundIP.IsValid() {
		boundIP = boundIP.Unmap()
	}
	s.peerTokens = append(s.peerTokens, peerTokenEntry{token: tok, boundIP: boundIP, expiresAt: now.Add(peerTokenTTL)})
	return tok
}

// ValidPeerToken checks whether a bearer token is a currently valid update-scoped peer token.
func (s *Service) ValidPeerToken(token string) bool {
	return s.ValidPeerTokenForIP(token, netip.Addr{})
}

// ValidPeerTokenForIP enforces that IP-bound tokens can only be used from the issuing peer's TCP IP.
func (s *Service) ValidPeerTokenForIP(token string, callerIP netip.Addr) bool {
	if token == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.prunePeerTokensLocked(now)
	if callerIP.IsValid() {
		callerIP = callerIP.Unmap()
	}
	for _, entry := range s.peerTokens {
		if len(entry.token) == len(token) && subtle.ConstantTimeCompare([]byte(entry.token), []byte(token)) == 1 {
			if entry.boundIP.IsValid() && callerIP.IsValid() && entry.boundIP != callerIP {
				return false
			}
			return true
		}
	}
	return false
}

func (s *Service) prunePeerTokensLocked(now time.Time) {
	kept := s.peerTokens[:0]
	for _, entry := range s.peerTokens {
		if now.Before(entry.expiresAt) {
			kept = append(kept, entry)
		}
	}
	s.peerTokens = kept
}

// PeerAdvertisement returns this desktop app's non-secret signed update advertisement.
// Known revoked releases are NEVER advertised as downloadable packages.
func (s *Service) PeerAdvertisement() PeerAdvertisement {
	s.mu.Lock()
	defer s.mu.Unlock()
	adv := PeerAdvertisement{
		PeerID:          s.peerID,
		PeerName:        s.peerName,
		AppVersion:      s.installed.AppVersion,
		ProtocolVersion: s.installed.ProtocolVersion,
		Platform:        s.installed.Platform,
		Arch:            s.installed.Arch,
		PolicySequence:  s.state.HighestSequence,
	}
	var revMap map[string]Revocation
	if s.cached != nil {
		envCopy := s.cached.Envelope
		envCopy.Payload = append([]byte(nil), s.cached.Envelope.Payload...)
		adv.Policy = &envCopy
		adv.PolicySequence = s.cached.Policy.Sequence
		revMap = revocationMap(s.cached.Policy.Revocations)
	}
	if pkg, _, ok := s.packages.latestMatching(s.installed.Channel, s.installed.Platform, s.installed.Arch, revMap); ok {
		adv.HasCachedAsset = true
		adv.CachedVersion = pkg.Version
		adv.PackageID = pkg.PackageID
		adv.PackageSHA256 = pkg.SHA256
		adv.PackageSizeBytes = pkg.SizeBytes
	}
	return adv
}

// SeedVerifiedPackage installs an already-downloaded verified release installer into
// this node's bounded offline package cache (used by tests and after verified local staging).
func (s *Service) SeedVerifiedPackage(ctx context.Context, filePath string, entry ReleaseEntry, policySeq uint64) (CachedPackage, error) {
	s.mu.Lock()
	pc := s.packages
	protect := s.installed.AppVersion
	reqAuth := s.requireAuthenticode
	now := s.now()
	if s.cached != nil {
		if _, isRev := revocationMap(s.cached.Policy.Revocations)[normalizeVer(entry.Version)]; isRev {
			s.mu.Unlock()
			return CachedPackage{}, ErrPackageRevoked
		}
	}
	s.mu.Unlock()
	cp, _, err := pc.storeVerified(ctx, filePath, entry, policySeq, protect, reqAuth, now)
	if err == nil {
		s.mu.Lock()
		s.refreshCacheStatsLocked()
		s.mu.Unlock()
	}
	return cp, err
}

// OpenPackageForPeer acquires a bounded transfer slot and opens a verified, non-revoked
// cached installer for an authorized LAN peer download.
func (s *Service) OpenPackageForPeer(packageID string) (*os.File, CachedPackage, func(), error) {
	if !IsSafePackageID(packageID) {
		return nil, CachedPackage{}, nil, ErrUnsafePath
	}
	select {
	case s.lanSlots <- struct{}{}:
	default:
		return nil, CachedPackage{}, nil, ErrPeerRateBusy
	}
	release := func() { <-s.lanSlots }

	s.mu.Lock()
	pkg, path, ok := s.packages.get(packageID)
	if !ok {
		s.mu.Unlock()
		release()
		return nil, CachedPackage{}, nil, ErrPackageNotFound
	}
	if s.cached != nil {
		if _, isRev := revocationMap(s.cached.Policy.Revocations)[normalizeVer(pkg.Version)]; isRev {
			s.mu.Unlock()
			release()
			return nil, CachedPackage{}, nil, ErrPackageRevoked
		}
	}
	s.mu.Unlock()

	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != pkg.SizeBytes {
		release()
		return nil, CachedPackage{}, nil, ErrPackageNotFound
	}
	f, err := os.Open(path)
	if err != nil {
		release()
		return nil, CachedPackage{}, nil, err
	}
	s.mu.Lock()
	s.packages.pin(packageID)
	s.mu.Unlock()
	var once sync.Once
	releasePinned := func() {
		once.Do(func() {
			s.mu.Lock()
			var revMap map[string]Revocation
			if s.cached != nil {
				revMap = revocationMap(s.cached.Policy.Revocations)
			}
			s.packages.unpin(packageID, revMap)
			s.refreshCacheStatsLocked()
			s.mu.Unlock()
			release()
		})
	}
	return f, pkg, releasePinned, nil
}

// LANRateLimit returns the per-transfer streaming rate limit in bytes/sec (0 disables throttling).
func (s *Service) LANRateLimit() int64 {
	if s.lanRateBytes <= 0 {
		return DefaultLANRateBytes
	}
	return s.lanRateBytes
}

// EvaluateHostCreateCompatibility checks whether this desktop host may create a NEW room
// under trusted signed policy. Offline matching-version hosts are allowed cleanly; revoked
// or outdated hosts behind a verified approved target return Blocked=true only when the
// test-only MandatoryBlockEnabled flag is active (production default stays false).
func (s *Service) EvaluateHostCreateCompatibility() (RoomCompatibility, *UpdateOffer) {
	s.mu.Lock()
	installed := s.installed
	localVP := s.cached
	status := s.status
	revMap := map[string]Revocation{}
	if localVP != nil {
		revMap = revocationMap(localVP.Policy.Revocations)
	}
	required := normalizeVer(installed.AppVersion)
	source := status.Source
	if localVP != nil {
		if target, ok := selectTarget(localVP.Policy, installed); ok {
			if cmp, err := version.CompareSemVer(target.Version, required); err == nil && cmp > 0 {
				required = normalizeVer(target.Version)
			}
		}
	}
	pkg, _, hasPkg := s.packages.latestMatching(installed.Channel, installed.Platform, installed.Arch, revMap)
	s.mu.Unlock()

	hostVer := normalizeVer(installed.AppVersion)
	if _, isRev := revMap[hostVer]; isRev {
		return s.mismatchWithOffer(required, hostVer, source, fmt.Sprintf("Cannot host a new room: installed v%s is revoked by publisher policy; upgrade to v%s.", hostVer, required), hasPkg, pkg)
	}
	if cmp, err := version.CompareSemVer(hostVer, required); err == nil && cmp < 0 {
		reason := fmt.Sprintf("Update required before hosting a new room: installed v%s must upgrade to approved v%s.", hostVer, required)
		return s.mismatchWithOffer(required, hostVer, source, reason, hasPkg, pkg)
	}
	return RoomCompatibility{
		Compatible:            true,
		RequiredVersion:       required,
		InstalledVersion:      hostVer,
		MandatoryBlockEnabled: s.mandatoryBlock,
		Blocked:               false,
		Source:                source,
	}, nil
}

// EvaluateJoinCompatibility checks a native desktop join request against trusted signed
// evidence without ever trusting claimed higher versions or downgrading the host.
// Browser-only guests (Client != "desktop") are always permitted (AC-138).
func (s *Service) EvaluateJoinCompatibility(req JoinClientInfo) (RoomCompatibility, *UpdateOffer) {
	if !strings.EqualFold(strings.TrimSpace(req.Client), "desktop") {
		return RoomCompatibility{
			Compatible:            true,
			RequiredVersion:       normalizeVer(s.installed.AppVersion),
			InstalledVersion:      "",
			MandatoryBlockEnabled: s.mandatoryBlock,
			Blocked:               false,
			Source:                SourceNone,
		}, nil
	}

	s.mu.Lock()
	installed := s.installed
	state := s.state
	localVP := s.cached
	revMap := map[string]Revocation{}
	if localVP != nil {
		revMap = revocationMap(localVP.Policy.Revocations)
	}
	// Verify peer-supplied signed policy independently (never trust req.AppVersion alone).
	now := s.now()
	var verifiedPeer *VerifiedPolicy
	untrustedHigher := false
	if req.Policy != nil && s.trust.Configured() {
		if vp, err := s.trust.VerifyEnvelope(*req.Policy, state, now, false); err == nil {
			verifiedPeer = vp
			if vp.Policy.Sequence > state.HighestSequence && (localVP == nil || vp.Policy.Sequence > localVP.Policy.Sequence) {
				localVP = vp
				s.cached = vp
				s.state.HighestSequence = vp.Policy.Sequence
				s.state.LastPayloadHash = vp.PayloadHash
				s.packages.purgeRevoked(vp.Policy.Revocations)
				if s.store != nil {
					_ = s.store.savePolicy(vp.Envelope)
					_ = s.store.saveState(s.state)
				}
				applyPolicy(&s.status, vp, installed, SourceLAN, true)
				revMap = revocationMap(vp.Policy.Revocations)
			}
		}
	}

	required := normalizeVer(installed.AppVersion)
	source := s.status.Source
	if localVP != nil {
		if target, ok := selectTarget(localVP.Policy, installed); ok {
			if cmp, err := version.CompareSemVer(target.Version, required); err == nil && cmp > 0 {
				required = normalizeVer(target.Version)
			}
		}
	}
	if verifiedPeer != nil {
		if target, ok := selectTarget(verifiedPeer.Policy, installed); ok {
			if cmp, err := version.CompareSemVer(target.Version, required); err == nil && cmp > 0 {
				required = normalizeVer(target.Version)
				source = SourceLAN
			}
		}
	}

	peerVer := normalizeVer(req.AppVersion)
	if peerVer != "" {
		if cmp, err := version.CompareSemVer(peerVer, required); err == nil && cmp > 0 {
			// A higher version is NOT automatically approved: check signed policy!
			if localVP == nil || !isVersionApproved(localVP.Policy, peerVer, installed.Channel, installed.Platform, installed.Arch) {
				untrustedHigher = true
			}
		}
	}

	pkg, _, hasPkg := s.packages.latestMatching(installed.Channel, installed.Platform, installed.Arch, revMap)
	s.mu.Unlock()

	if _, err := version.ParseSemVer(peerVer); err != nil {
		return RoomCompatibility{
			Compatible:            false,
			RequiredVersion:       required,
			InstalledVersion:      peerVer,
			MandatoryBlockEnabled: s.mandatoryBlock,
			Blocked:               s.mandatoryBlock,
			Source:                source,
			Reason:                "Missing or invalid native desktop app version.",
		}, nil
	}
	if untrustedHigher {
		return RoomCompatibility{
			Compatible:            false,
			RequiredVersion:       required,
			InstalledVersion:      peerVer,
			MandatoryBlockEnabled: s.mandatoryBlock,
			Blocked:               s.mandatoryBlock,
			Source:                source,
			Reason:                fmt.Sprintf("Peer claims unapproved higher version v%s; only publisher-signed releases are accepted.", peerVer),
		}, nil
	}
	if _, isRev := revMap[peerVer]; isRev {
		return s.mismatchWithOffer(required, peerVer, source, fmt.Sprintf("Installed version v%s is revoked by publisher policy; upgrade to v%s.", peerVer, required), hasPkg, pkg)
	}
	cmp, err := version.CompareSemVer(peerVer, required)
	if err != nil || cmp < 0 {
		reason := fmt.Sprintf("Update required: native app v%s must upgrade to approved v%s.", peerVer, required)
		if !hasPkg {
			reason += " No cached installer is available on this host yet; update from GitHub or another LAN peer."
		}
		return s.mismatchWithOffer(required, peerVer, source, reason, hasPkg, pkg)
	}
	return RoomCompatibility{
		Compatible:            true,
		RequiredVersion:       required,
		InstalledVersion:      peerVer,
		MandatoryBlockEnabled: s.mandatoryBlock,
		Blocked:               false,
		Source:                source,
	}, nil
}

func (s *Service) mismatchWithOffer(required, peerVer string, source SourceKind, reason string, hasPkg bool, pkg CachedPackage) (RoomCompatibility, *UpdateOffer) {
	offer := &UpdateOffer{
		Available:     hasPkg && normalizeVer(pkg.Version) == required,
		TargetVersion: required,
	}
	if offer.Available {
		offer.Source = "lan"
		offer.PackageID = pkg.PackageID
		offer.SHA256 = pkg.SHA256
		offer.SizeBytes = pkg.SizeBytes
	}
	return RoomCompatibility{
		Compatible:            false,
		RequiredVersion:       required,
		InstalledVersion:      peerVer,
		MandatoryBlockEnabled: s.mandatoryBlock,
		Blocked:               s.mandatoryBlock,
		Source:                source,
		Reason:                reason,
	}, offer
}

// FetchAndVerifyPeerManifest retrieves non-secret signed update metadata BEFORE room
// admission or pairing and independently verifies its publisher signature.
func (s *Service) FetchAndVerifyPeerManifest(ctx context.Context, peerBaseURL string) (PeerAdvertisement, *VerifiedPolicy, error) {
	u, err := validateLANPeerBaseURL(peerBaseURL, s.allowInsecureLANTest())
	if err != nil {
		return PeerAdvertisement{}, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String()+"/api/update/peer/manifest", nil)
	if err != nil {
		return PeerAdvertisement{}, nil, err
	}
	res, err := s.lanClient().Do(req)
	if err != nil {
		return PeerAdvertisement{}, nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return PeerAdvertisement{}, nil, fmt.Errorf("peer manifest returned HTTP %d", res.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, MaxPolicyBytes*2))
	if err != nil {
		return PeerAdvertisement{}, nil, err
	}
	var adv PeerAdvertisement
	if err := json.Unmarshal(raw, &adv); err != nil {
		return PeerAdvertisement{}, nil, ErrInvalidPolicy
	}
	if adv.Policy == nil {
		return adv, nil, ErrUntrustedPeerClaim
	}
	s.mu.Lock()
	ts := s.trust
	installed := s.installed
	state := s.state
	now := s.now()
	s.mu.Unlock()
	vp, err := ts.ValidatePeerAdvertisement(adv, installed, state, now)
	if err != nil {
		return adv, nil, err
	}
	return adv, vp, nil
}

// FetchAndVerifyPeerAdvert retrieves a peer's advertisement over authenticated HTTP
// and independently verifies its signed policy envelope before returning it.
func (s *Service) FetchAndVerifyPeerAdvert(ctx context.Context, peerBaseURL, peerToken string) (PeerAdvertisement, *VerifiedPolicy, error) {
	u, err := validateLANPeerBaseURL(peerBaseURL, s.allowInsecureLANTest())
	if err != nil {
		return PeerAdvertisement{}, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String()+"/api/update/peer/advert", nil)
	if err != nil {
		return PeerAdvertisement{}, nil, err
	}
	if peerToken != "" {
		req.Header.Set("Authorization", "Bearer "+peerToken)
	}
	client := s.lanClient()
	res, err := client.Do(req)
	if err != nil {
		return PeerAdvertisement{}, nil, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return PeerAdvertisement{}, nil, ErrPeerUnauthorized
	}
	if res.StatusCode != http.StatusOK {
		return PeerAdvertisement{}, nil, fmt.Errorf("peer advert returned HTTP %d", res.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, MaxPolicyBytes*2))
	if err != nil {
		return PeerAdvertisement{}, nil, err
	}
	var adv PeerAdvertisement
	if err := json.Unmarshal(raw, &adv); err != nil {
		return PeerAdvertisement{}, nil, ErrInvalidPolicy
	}
	if adv.Policy == nil {
		return adv, nil, ErrUntrustedPeerClaim
	}
	s.mu.Lock()
	ts := s.trust
	installed := s.installed
	state := s.state
	now := s.now()
	s.mu.Unlock()
	vp, err := ts.ValidatePeerAdvertisement(adv, installed, state, now)
	if err != nil {
		return adv, nil, err
	}
	return adv, vp, nil
}

// StageFromLANPeer downloads a verified, signed Windows installer from an authorized LAN
// peer using resumable 1 MiB Range chunks, independent policy + SHA-256 verification,
// cancellation, retries, and bounded cache enforcement (SRS FR-224..228, FR-232).
func (s *Service) StageFromLANPeer(ctx context.Context, peerBaseURL, peerToken, peerName string) (UpdateStatus, error) {
	s.mu.Lock()
	if !s.trust.Configured() {
		st := s.status
		s.mu.Unlock()
		return st, ErrNoTrustAnchor
	}
	if s.status.StageState == StageDownloading || s.status.StageState == StageVerifying {
		st := s.status
		s.mu.Unlock()
		return st, nil
	}
	dlCtx, dlCancel := context.WithCancel(ctx)
	s.stageCancel = dlCancel
	s.status.StageState = StageDownloading
	s.status.StageError = ""
	s.status.DownloadedBytes = 0
	s.mu.Unlock()

	failStage := func(err error) (UpdateStatus, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		dlCancel()
		s.stageCancel = nil
		if errors.Is(err, ErrDownloadCancelled) {
			s.status.StageState = StageCancelled
		} else {
			s.status.StageState = StageFailed
		}
		s.status.StageError = err.Error()
		s.refreshRoomLocked()
		return s.status, err
	}

	adv, vp, err := s.FetchAndVerifyPeerAdvert(dlCtx, peerBaseURL, peerToken)
	if err != nil {
		return failStage(err)
	}
	if !adv.HasCachedAsset || !IsSafePackageID(adv.PackageID) {
		return failStage(ErrPackageNotFound)
	}
	// Independently pick the approved target from the verified signed policy — never trust adv.CachedVersion alone.
	s.mu.Lock()
	installed := s.installed
	diskFree := s.diskFreeFn
	reqAuth := s.requireAuthenticode
	s.mu.Unlock()

	target, ok := selectTarget(vp.Policy, installed)
	if !ok {
		return failStage(ErrNoVerifiedSource)
	}
	if _, isRev := revocationMap(vp.Policy.Revocations)[normalizeVer(adv.CachedVersion)]; isRev {
		return failStage(ErrPackageRevoked)
	}
	targetVer := normalizeVer(target.Version)
	if normalizeVer(adv.CachedVersion) != targetVer {
		return failStage(ErrUntrustedPeerClaim)
	}
	// Never downgrade to an older version.
	cmp, err := version.CompareSemVer(targetVer, installed.AppVersion)
	if err != nil || cmp <= 0 {
		return failStage(ErrRollbackSequence)
	}
	expectedPkgID := MakePackageID(target.Platform, target.Arch, targetVer, target.Asset.SHA256)
	if adv.PackageID != expectedPkgID || !strings.EqualFold(adv.PackageSHA256, target.Asset.SHA256) || adv.PackageSizeBytes != target.Asset.SizeBytes {
		return failStage(ErrUntrustedPeerClaim)
	}

	// Verify disk headroom and bounded package cache capacity before transferring bytes.
	if s.store == nil {
		return failStage(ErrUnsafePath)
	}
	stageDir := StageDir(s.store.dir)
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		return failStage(err)
	}
	if target.Asset.SizeBytes > s.packages.maxBytes {
		return failStage(ErrPackageCacheFull)
	}
	if diskFree != nil {
		if freeBytes, derr := diskFree(stageDir); derr == nil && freeBytes < MinRequiredDiskBytes(target.Asset.SizeBytes) {
			return failStage(fmt.Errorf("%w: need %d MiB free", ErrLowDiskSpace, MinRequiredDiskBytes(target.Asset.SizeBytes)/(1024*1024)))
		}
	}

	s.mu.Lock()
	s.status.TotalBytes = target.Asset.SizeBytes
	s.status.Source = SourceLAN
	if peerName != "" {
		s.status.SourceLabel = "LAN peer (" + peerName + ")"
	} else {
		s.status.SourceLabel = "LAN peer"
	}
	s.mu.Unlock()

	partPath := filepath.Join(stageDir, "lan-"+expectedPkgID+".part")
	if err := s.downloadChunksResumable(dlCtx, peerBaseURL, peerToken, expectedPkgID, target.Asset.SHA256, target.Asset.SizeBytes, partPath); err != nil {
		return failStage(err)
	}

	s.mu.Lock()
	s.status.StageState = StageVerifying
	s.mu.Unlock()

	auth, err := ValidateStagedFile(dlCtx, partPath, target.Asset.SHA256, target.Asset.SizeBytes, reqAuth)
	if err != nil {
		_ = os.Remove(partPath)
		return failStage(err)
	}

	// Promote into bounded verified package cache so this peer can also share it offline.
	pc := s.packages
	cp, finalPath, err := pc.storeVerified(dlCtx, partPath, *target, vp.Policy.Sequence, installed.AppVersion, reqAuth, s.now())
	if err != nil {
		_ = os.Remove(partPath)
		return failStage(err)
	}
	_ = os.Remove(partPath)

	// Persist verified newer policy only after policy + package succeed.
	s.mu.Lock()
	if vp.Policy.Sequence >= s.state.HighestSequence {
		s.cached = vp
		s.state.HighestSequence = vp.Policy.Sequence
		s.state.LastPayloadHash = vp.PayloadHash
		s.packages.purgeRevoked(vp.Policy.Revocations)
		if s.store != nil {
			_ = s.store.savePolicy(vp.Envelope)
			_ = s.store.saveState(s.state)
		}
		applyPolicy(&s.status, vp, s.installed, SourceLAN, true)
	}
	if peerName != "" {
		s.status.SourceLabel = "LAN peer (" + peerName + ")"
	} else {
		s.status.SourceLabel = "LAN peer"
	}
	s.stagedEntry = target
	s.stagedPath = finalPath
	s.status.StageState = StageStaged
	s.status.StagedVersion = cp.Version
	s.status.StagedPath = finalPath
	s.status.DownloadedBytes = cp.SizeBytes
	s.status.TotalBytes = cp.SizeBytes
	s.status.Authenticode = &auth
	s.status.StageError = ""
	s.status.VersionMismatch = ""
	s.refreshCacheStatsLocked()
	s.refreshRoomLocked()
	dlCancel()
	s.stageCancel = nil
	st := s.status
	s.mu.Unlock()
	return st, nil
}

func (s *Service) downloadChunksResumable(
	ctx context.Context,
	peerBaseURL, peerToken, pkgID, expectedSHA string,
	totalSize int64,
	partPath string,
) error {
	var offset int64
	if info, err := os.Lstat(partPath); err == nil && info.Mode().IsRegular() {
		if info.Size() > totalSize {
			_ = os.Remove(partPath)
		} else {
			offset = info.Size()
		}
	}
	f, err := os.OpenFile(partPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return err
	}
	s.mu.Lock()
	s.status.DownloadedBytes = offset
	s.mu.Unlock()

	pkgURL := strings.TrimRight(peerBaseURL, "/") + "/api/update/peer/package/" + url.PathEscape(pkgID)
	client := s.lanClient()
	etag := `"` + strings.ToLower(expectedSHA) + `"`

	for offset < totalSize {
		if ctx.Err() != nil {
			return ErrDownloadCancelled
		}
		end := offset + lanChunkBytes - 1
		if end >= totalSize {
			end = totalSize - 1
		}
		var chunkErr error
		for attempt := 0; attempt < maxLANChunkRetries; attempt++ {
			if ctx.Err() != nil {
				return ErrDownloadCancelled
			}
			req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, pkgURL, nil)
			if rerr != nil {
				return rerr
			}
			req.Header.Set("Authorization", "Bearer "+peerToken)
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", offset, end))
			req.Header.Set("If-Range", etag)
			res, doErr := client.Do(req)
			if doErr != nil {
				if errors.Is(doErr, context.Canceled) {
					return ErrDownloadCancelled
				}
				chunkErr = doErr
				time.Sleep(time.Duration(attempt+1) * 150 * time.Millisecond)
				continue
			}
			if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
				res.Body.Close()
				return ErrPeerUnauthorized
			}
			if res.StatusCode == http.StatusGone || res.StatusCode == http.StatusNotFound {
				res.Body.Close()
				return ErrPackageNotFound
			}
			if res.StatusCode != http.StatusPartialContent && !(offset == 0 && res.StatusCode == http.StatusOK) {
				res.Body.Close()
				chunkErr = fmt.Errorf("LAN chunk returned HTTP %d", res.StatusCode)
				time.Sleep(time.Duration(attempt+1) * 150 * time.Millisecond)
				continue
			}
			// Restart from 0 cleanly if server answered full 200 OK instead of 206.
			if res.StatusCode == http.StatusOK && offset != 0 {
				offset = 0
				_ = f.Truncate(0)
				_, _ = f.Seek(0, io.SeekStart)
			}
			expectedLen := end - offset + 1
			if res.StatusCode == http.StatusOK {
				expectedLen = totalSize
			}
			n, copyErr := io.Copy(f, io.LimitReader(res.Body, expectedLen+1))
			res.Body.Close()
			if copyErr != nil {
				if errors.Is(copyErr, context.Canceled) {
					return ErrDownloadCancelled
				}
				chunkErr = copyErr
				// Roll back partial failed write by seeking to persisted offset for clean retry.
				_, _ = f.Seek(offset, io.SeekStart)
				_ = f.Truncate(offset)
				time.Sleep(time.Duration(attempt+1) * 150 * time.Millisecond)
				continue
			}
			if n != expectedLen {
				chunkErr = io.ErrUnexpectedEOF
				_, _ = f.Seek(offset, io.SeekStart)
				_ = f.Truncate(offset)
				time.Sleep(time.Duration(attempt+1) * 150 * time.Millisecond)
				continue
			}
			offset += n
			s.mu.Lock()
			s.status.DownloadedBytes = offset
			s.mu.Unlock()
			chunkErr = nil
			break
		}
		if chunkErr != nil {
			return chunkErr
		}
	}
	return nil
}

func (s *Service) lanClient() *http.Client {
	if s.downloadClient != nil {
		return s.downloadClient
	}
	return &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			Proxy:                 nil,
			ResponseHeaderTimeout: 4 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("LAN update redirects are not allowed")
		},
	}
}

func (s *Service) allowInsecureLANTest() bool {
	return s.allowLANTestLoopback
}

// CachedPolicyEnvelope returns a defensive copy of the latest verified policy envelope, if any.
func (s *Service) CachedPolicyEnvelope() *SignedPolicyEnvelope {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cached == nil {
		return nil
	}
	cp := s.cached.Envelope
	cp.Payload = append([]byte(nil), s.cached.Envelope.Payload...)
	return &cp
}

func isPrivateIPv4Host(host string) bool {
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Is4() && (ip.IsPrivate() || ip.IsLinkLocalUnicast())
}

// RequestPeerSession asks an authenticated LAN host for a short-lived update-only
// peerToken (scoped to /api/update/peer/*; grants zero room or movie access).
func (s *Service) RequestPeerSession(ctx context.Context, peerBaseURL, code string) (string, error) {
	u, err := validateLANPeerBaseURL(peerBaseURL, s.allowInsecureLANTest())
	if err != nil {
		return "", err
	}
	payload, _ := json.Marshal(map[string]string{
		"code":       strings.ToUpper(strings.TrimSpace(code)),
		"appVersion": s.installed.AppVersion,
		"platform":   s.installed.Platform,
		"arch":       s.installed.Arch,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String()+"/api/update/peer/session", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", u.String())
	res, err := s.lanClient().Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusCreated {
		return "", ErrPeerUnauthorized
	}
	var reply struct {
		PeerToken string `json:"peerToken"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&reply); err != nil || reply.PeerToken == "" {
		return "", ErrPeerUnauthorized
	}
	return reply.PeerToken, nil
}

// ValidateLANAddress normalizes a LAN IPv4 host:port (or loopback when allowLoopback).
func ValidateLANAddress(raw string, allowLoopback bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := validateLANPeerBaseURL(raw, allowLoopback)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

func validateLANPeerBaseURL(raw string, allowLoopback bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "http" || u.Host == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
		return nil, ErrUntrustedAssetURL
	}
	host := u.Hostname()
	if allowLoopback && (host == "127.0.0.1" || host == "localhost") {
		return u, nil
	}
	if !isPrivateIPv4Host(host) {
		return nil, ErrUntrustedAssetURL
	}
	return u, nil
}
