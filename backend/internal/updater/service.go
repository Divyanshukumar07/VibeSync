package updater

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"vibesync/internal/version"
)

const (
	defaultCheckInterval = 6 * time.Hour
	defaultCooldown      = 10 * time.Second
	roomGatePhase3Note   = "Mandatory same-version room blocking is OFF by default until production signing keys and two-machine physical LAN tests pass."
)

// Config configures the update service.
type Config struct {
	Installed             version.Metadata
	TrustStore            TrustStore
	UpdateDir             string
	MovieCacheDir         string
	GitHub                *GitHubClient
	DownloadClient        *http.Client
	Installer             InstallerHandoff
	HelperPath            string
	InstallDir            string
	AppExeName            string
	PeerName              string
	MaxPackageCacheBytes  int64
	LANRateBytesPerSec    int64
	AllowLANTestLoopback  bool
	RequireAuthenticode   bool
	ActiveRoomFn          func() (activeRoom, activeMovie bool)
	RequestShutdownFn     func()
	DiskFreeFn            func(string) (uint64, error)
	SkipShortcuts         bool
	NoRestart             bool
	CheckInterval         time.Duration
	Cooldown              time.Duration
	MandatoryBlockEnabled bool // Kept false by default; test-only flag until production readiness.
	Now                   func() time.Time
}

// Service coordinates nonblocking GitHub release checks, signed policy caching,
// bounded verified installer retention, LAN update mesh transfer, active-movie
// deferral, and external updater handoff.
type Service struct {
	installed            version.Metadata
	trust                TrustStore
	store                *metadataStore
	packages             *packageCache
	github               *GitHubClient
	downloadClient       *http.Client
	installer            InstallerHandoff
	helperPath           string
	installDir           string
	appExeName           string
	peerID               string
	peerName             string
	lanRateBytes         int64
	allowLANTestLoopback bool
	lanSlots             chan struct{}
	requireAuthenticode  bool
	activeRoomFn         func() (bool, bool)
	requestShutdownFn    func()
	diskFreeFn           func(string) (uint64, error)
	skipShortcuts        bool
	noRestart            bool
	checkInterval        time.Duration
	cooldown             time.Duration
	mandatoryBlock       bool
	now                  func() time.Time

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu           sync.Mutex
	state        LocalState
	cached       *VerifiedPolicy
	status       UpdateStatus
	peerTokens   []peerTokenEntry
	pairRequests []*pairRequest
	stagedEntry  *ReleaseEntry
	stagedPath  string
	stageCancel context.CancelFunc
	checking    bool
	lastAttempt time.Time
	started     bool
	closed      bool
}

// Open initializes the updater service, cleans old temp helpers, loads any cached
// signed policy offline, and never blocks startup on network access.
func Open(cfg Config) *Service {
	if cfg.Installed.AppVersion == "" {
		cfg.Installed = version.Current()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.CheckInterval <= 0 {
		cfg.CheckInterval = defaultCheckInterval
	}
	if cfg.Cooldown <= 0 {
		cfg.Cooldown = defaultCooldown
	}
	if cfg.Installer == nil {
		cfg.Installer = DisabledInstaller{}
	}
	if cfg.DiskFreeFn == nil {
		cfg.DiskFreeFn = AvailableDiskBytes
	}
	if cfg.AppExeName == "" {
		cfg.AppExeName = "VibeSync.exe"
	}
	if cfg.InstallDir == "" {
		if exe, err := os.Executable(); err == nil {
			cfg.InstallDir = filepath.Dir(exe)
		}
	}
	if cfg.HelperPath == "" && cfg.InstallDir != "" {
		candidate := filepath.Join(cfg.InstallDir, "vibesync-updater.exe")
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			cfg.HelperPath = candidate
		}
	}
	if cfg.GitHub == nil {
		cfg.GitHub = newDefaultGitHubClient(DefaultGitHubAPI, DefaultGitHubOwner, DefaultGitHubRepo, cfg.Installed.Channel == version.ChannelBeta)
	}
	dir := cfg.UpdateDir
	if dir == "" {
		dir = DefaultUpdateDir()
	}
	var store *metadataStore
	var pkgCache *packageCache
	if ValidateSeparateDir(dir, cfg.MovieCacheDir) == nil {
		store = newMetadataStore(dir)
		pkgCache = newPackageCache(dir, cfg.MaxPackageCacheBytes)
		cleanupOldHelpers(dir)
	}
	var idBytes [8]byte
	_, _ = rand.Read(idBytes[:])
	peerName := cfg.PeerName
	if peerName == "" {
		if hn, err := os.Hostname(); err == nil && hn != "" {
			peerName = hn
		} else {
			peerName = "VibeSync PC"
		}
	}
	lanRate := cfg.LANRateBytesPerSec
	if lanRate <= 0 {
		lanRate = DefaultLANRateBytes
	}
	ctx, cancel := context.WithCancel(context.Background())
	helperAvailable := cfg.HelperPath != "" || cfg.Installer.Enabled()
	s := &Service{
		installed:            cfg.Installed,
		trust:                cfg.TrustStore,
		store:                store,
		packages:             pkgCache,
		github:               cfg.GitHub,
		downloadClient:       cfg.DownloadClient,
		installer:            cfg.Installer,
		helperPath:           cfg.HelperPath,
		installDir:           cfg.InstallDir,
		appExeName:           cfg.AppExeName,
		peerID:               hex.EncodeToString(idBytes[:]),
		peerName:             peerName,
		lanRateBytes:         lanRate,
		allowLANTestLoopback: cfg.AllowLANTestLoopback,
		lanSlots:             make(chan struct{}, maxPeerDownloads),
		requireAuthenticode:  cfg.RequireAuthenticode,
		activeRoomFn:         cfg.ActiveRoomFn,
		requestShutdownFn:    cfg.RequestShutdownFn,
		diskFreeFn:           cfg.DiskFreeFn,
		skipShortcuts:        cfg.SkipShortcuts,
		noRestart:            cfg.NoRestart,
		checkInterval:        cfg.CheckInterval,
		cooldown:             cfg.Cooldown,
		mandatoryBlock:       cfg.MandatoryBlockEnabled,
		now:                  cfg.Now,
		ctx:                  ctx,
		cancel:               cancel,
	}
	if store != nil {
		s.state = store.loadState()
	}
	s.status = UpdateStatus{
		State:                  StateIdle,
		Installed:              s.installed,
		Source:                 SourceNone,
		LastCheckedAt:          s.state.LastCheckedAt,
		InstallerEnabled:       helperAvailable && s.trust.Configured(),
		RequireAuthenticode:    s.requireAuthenticode,
		StageState:             StageNone,
		LastInstallResult:      loadInstallResult(dir),
		MandatoryBlockEnabled:  s.mandatoryBlock,
		RoomGateNote:           roomGatePhase3Note,
		CacheLocation:          dir,
		PackageCacheLimitBytes: DefaultPackageCacheMaxBytes,
	}
	if s.packages != nil {
		s.refreshCacheStatsLocked()
	}
	s.refreshRoomLocked()
	if !s.trust.Configured() {
		s.status.State = StateUnconfigured
		s.status.Error = ErrNoTrustAnchor.Error()
		return s
	}
	if s.store != nil {
		if env, err := s.store.loadPolicy(); err == nil {
			if vp, verr := s.trust.VerifyEnvelope(*env, s.state, s.now(), true); verr == nil {
				s.cached = vp
				s.packages.purgeRevoked(vp.Policy.Revocations)
				s.refreshCacheStatsLocked()
				applyPolicy(&s.status, vp, s.installed, SourceCache, false)
				if s.status.State == StateIdle || s.status.State == StateUpToDate {
					s.status.State = StateOffline
				}
			}
		}
	}
	return s
}

func (s *Service) refreshCacheStatsLocked() {
	if s.packages == nil {
		s.status.CachedPackageCount = 0
		s.status.CachedPackageBytes = 0
		s.status.PackageCacheLimitBytes = DefaultPackageCacheMaxBytes
		s.status.CachedPackageVersion = ""
		return
	}
	count, total, limit := s.packages.stats()
	s.status.CachedPackageCount = count
	s.status.CachedPackageBytes = total
	s.status.PackageCacheLimitBytes = limit
	var revMap map[string]Revocation
	if s.cached != nil {
		revMap = revocationMap(s.cached.Policy.Revocations)
	}
	if pkg, _, ok := s.packages.latestMatching(s.installed.Channel, s.installed.Platform, s.installed.Arch, revMap); ok {
		s.status.CachedPackageVersion = pkg.Version
	} else {
		s.status.CachedPackageVersion = ""
	}
}

func (s *Service) refreshPairCountLocked() {
	s.prunePairRequestsLocked(s.now())
	count := 0
	for _, pr := range s.pairRequests {
		if pr.status == "pending" {
			count++
		}
	}
	s.status.PendingPairRequests = count
}

func (s *Service) refreshRoomLocked() {
	if s.activeRoomFn == nil {
		return
	}
	activeRoom, activeMovie := s.activeRoomFn()
	s.status.ActiveRoom = activeRoom
	s.status.ActiveMovie = activeMovie
	s.status.InstallAfterMovie = activeRoom && (s.status.State == StateUpdateAvailable || s.status.State == StateRevoked || s.status.StageState == StageStaged)
}

// StartAsync launches the nonblocking startup check and conservative periodic loop.
func (s *Service) StartAsync() {
	s.mu.Lock()
	if s.started || s.closed {
		s.mu.Unlock()
		return
	}
	s.started = true
	s.wg.Add(1)
	s.mu.Unlock()

	go func() {
		defer s.wg.Done()
		s.CheckNow(s.ctx)
		ticker := time.NewTicker(s.checkInterval)
		defer ticker.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
				s.CheckNow(s.ctx)
			}
		}
	}()
}

// Close cancels any in-flight update check and waits for background goroutines to exit.
func (s *Service) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	if s.stageCancel != nil {
		s.stageCancel()
	}
	s.cancel()
	s.mu.Unlock()
	s.wg.Wait()
}

// Status returns a thread-safe copy of the latest update status.
func (s *Service) Status() UpdateStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshPairCountLocked()
	s.refreshRoomLocked()
	return s.status
}

// StageUpdate downloads and cryptographically verifies the target approved installer
// into the isolated update cache without interrupting active movie playback.
func (s *Service) StageUpdate(ctx context.Context) (UpdateStatus, error) {
	s.mu.Lock()
	if !s.trust.Configured() {
		st := s.status
		s.mu.Unlock()
		return st, ErrNoTrustAnchor
	}
	if s.cached == nil || s.cached.Expired {
		st := s.status
		s.mu.Unlock()
		return st, ErrPolicyNotFresh
	}
	if s.status.State != StateUpdateAvailable && s.status.State != StateRevoked {
		st := s.status
		s.mu.Unlock()
		return st, ErrNotStaged
	}
	target, ok := selectTarget(s.cached.Policy, s.installed)
	if !ok {
		st := s.status
		s.mu.Unlock()
		return st, ErrNotStaged
	}
	cmp, err := version.CompareSemVer(target.Version, s.installed.AppVersion)
	if err != nil || cmp <= 0 {
		st := s.status
		s.mu.Unlock()
		return st, ErrRollbackSequence
	}
	if s.status.StageState == StageDownloading || s.status.StageState == StageVerifying {
		st := s.status
		s.mu.Unlock()
		return st, nil
	}
	targetCopy := *target
	dlCtx, dlCancel := context.WithCancel(ctx)
	s.stageCancel = dlCancel
	s.status.StageState = StageDownloading
	s.status.StageError = ""
	s.status.DownloadedBytes = 0
	s.status.TotalBytes = targetCopy.Asset.SizeBytes
	s.mu.Unlock()

	stagedPath, auth, err := s.downloadAndStage(dlCtx, targetCopy, s.diskFreeFn)

	s.mu.Lock()
	defer s.mu.Unlock()
	dlCancel()
	s.stageCancel = nil
	if err != nil {
		if errors.Is(err, ErrDownloadCancelled) {
			s.status.StageState = StageCancelled
		} else {
			s.status.StageState = StageFailed
		}
		s.status.StageError = err.Error()
		s.refreshRoomLocked()
		return s.status, err
	}
	// Also retain the verified GitHub installer in the bounded offline package cache (SRS FR-228).
	if s.packages != nil && s.cached != nil {
		if _, cachedPath, perr := s.packages.storeVerified(dlCtx, stagedPath, targetCopy, s.cached.Policy.Sequence, s.installed.AppVersion, s.requireAuthenticode, s.now()); perr == nil {
			_ = os.Remove(stagedPath)
			stagedPath = cachedPath
		}
	}
	s.stagedEntry = &targetCopy
	s.stagedPath = stagedPath
	s.status.StageState = StageStaged
	s.status.StagedVersion = normalizeVer(targetCopy.Version)
	s.status.StagedPath = stagedPath
	s.status.DownloadedBytes = targetCopy.Asset.SizeBytes
	s.status.TotalBytes = targetCopy.Asset.SizeBytes
	s.status.Authenticode = &auth
	s.status.StageError = ""
	s.status.VersionMismatch = ""
	s.refreshCacheStatsLocked()
	s.refreshRoomLocked()
	return s.status, nil
}

// CancelStage cancels any active update download and deletes its partial temp file.
func (s *Service) CancelStage() UpdateStatus {
	s.mu.Lock()
	if s.stageCancel != nil {
		s.stageCancel()
	}
	s.refreshRoomLocked()
	st := s.status
	s.mu.Unlock()
	return st
}

// PrepareAndLaunchInstall re-verifies the staged installer, enforces active-room
// deferral unless confirmShutdown is explicitly true, launches the detached helper
// from a temporary copy, and triggers graceful application shutdown.
func (s *Service) PrepareAndLaunchInstall(ctx context.Context, confirmShutdown bool) (UpdateStatus, error) {
	s.mu.Lock()
	s.refreshRoomLocked()
	if s.status.ActiveRoom && !confirmShutdown {
		st := s.status
		s.mu.Unlock()
		return st, ErrActiveRoom
	}
	if s.stagedEntry == nil || s.stagedPath == "" {
		st := s.status
		s.mu.Unlock()
		return st, ErrNotStaged
	}
	if s.store == nil || (s.helperPath == "" && !s.installer.Enabled()) {
		st := s.status
		s.mu.Unlock()
		return st, ErrHelperMissing
	}
	entry := *s.stagedEntry
	stagedPath := s.stagedPath
	updateDir := s.store.dir
	helperPath := s.helperPath
	installDir := s.installDir
	appExeName := s.appExeName
	requireAuth := s.requireAuthenticode
	skipShortcuts := s.skipShortcuts
	noRestart := s.noRestart
	shutdownFn := s.requestShutdownFn
	customInstaller := s.installer
	s.mu.Unlock()

	// Re-verify right before handoff (TOCTOU protection).
	if _, err := ValidateStagedFile(ctx, stagedPath, entry.Asset.SHA256, entry.Asset.SizeBytes, requireAuth); err != nil {
		s.mu.Lock()
		s.status.StageState = StageFailed
		s.status.StageError = err.Error()
		st := s.status
		s.mu.Unlock()
		return st, err
	}

	// Support injected custom InstallerHandoff for tests without spawning an external binary.
	if customInstaller.Enabled() && helperPath == "" {
		if err := customInstaller.Install(ctx, stagedPath, entry); err != nil {
			s.mu.Lock()
			s.status.StageState = StageFailed
			s.status.StageError = err.Error()
			st := s.status
			s.mu.Unlock()
			return st, err
		}
		s.mu.Lock()
		s.status.StageState = StageInstalling
		st := s.status
		s.mu.Unlock()
		return st, nil
	}

	// Copy helper to temp location so Inno Setup can safely overwrite the installed helper executable.
	hDir := HelperDir(updateDir)
	if err := os.MkdirAll(hDir, 0o700); err != nil {
		return s.Status(), err
	}
	copiedHelper := filepath.Join(hDir, fmt.Sprintf("vibesync-updater-%d.exe", os.Getpid()))
	if err := copyFile(helperPath, copiedHelper); err != nil {
		return s.Status(), err
	}
	// Preserve verified installers in packages\ so this device can share them offline (SRS FR-228).
	retainStaged := false
	if s.packages != nil && s.store != nil {
		rel, rerr := filepath.Rel(PackagesDir(updateDir), stagedPath)
		if rerr == nil && rel != "." && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) {
			retainStaged = true
		}
	}
	stagedDir := StagedDir(updateDir)
	if retainStaged {
		stagedDir = PackagesDir(updateDir)
	}
	spec := HandoffSpec{
		ParentPID:           os.Getpid(),
		InstallerPath:       stagedPath,
		ExpectedSHA256:      strings.ToLower(entry.Asset.SHA256),
		ExpectedSizeBytes:   entry.Asset.SizeBytes,
		ExpectedVersion:     normalizeVer(entry.Version),
		ExpectedProtocol:    entry.ProtocolVersion,
		InstallDir:          installDir,
		AppExeName:          appExeName,
		ResultPath:          ResultPath(updateDir),
		LogPath:             filepath.Join(updateDir, installLogFileName),
		RequireAuthenticode: requireAuth,
		RetainStaged:        retainStaged,
		NoRestart:           noRestart,
		SkipShortcuts:       skipShortcuts,
		StagedDir:           stagedDir,
	}
	specBytes, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		return s.Status(), err
	}
	if err := writeAtomicRegular(updateDir, handoffFileName, specBytes); err != nil {
		return s.Status(), err
	}
	handoffPath := filepath.Join(updateDir, handoffFileName)
	if err := spawnDetached(copiedHelper, "-handoff", handoffPath); err != nil {
		return s.Status(), err
	}

	s.mu.Lock()
	s.status.StageState = StageInstalling
	s.status.StageError = ""
	st := s.status
	s.mu.Unlock()

	if shutdownFn != nil {
		go func() {
			time.Sleep(150 * time.Millisecond)
			shutdownFn()
		}()
	}
	return st, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}

// CheckNow performs one bounded release-policy check against GitHub (rate-limited by cooldown).
// External failure never erases cached verified evidence or reports up-to-date.
func (s *Service) CheckNow(ctx context.Context) UpdateStatus {
	s.mu.Lock()
	if s.closed {
		st := s.status
		s.mu.Unlock()
		return st
	}
	if !s.trust.Configured() {
		s.status.State = StateUnconfigured
		s.status.Error = ErrNoTrustAnchor.Error()
		st := s.status
		s.mu.Unlock()
		return st
	}
	if s.checking || (!s.lastAttempt.IsZero() && s.now().Sub(s.lastAttempt) < s.cooldown) {
		st := s.status
		s.mu.Unlock()
		return st
	}
	s.checking = true
	s.lastAttempt = s.now()
	prevState := s.state
	s.mu.Unlock()

	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	env, fetchErr := s.github.FetchSignedPolicy(checkCtx)
	checkedAt := s.now()

	s.mu.Lock()
	defer s.mu.Unlock()
	s.checking = false
	if s.closed {
		return s.status
	}
	s.state.LastCheckedAt = &checkedAt
	s.status.LastCheckedAt = &checkedAt
	s.status.Fresh = false

	if fetchErr != nil {
		s.handleFetchErrorLocked(fetchErr)
		if s.store != nil {
			_ = s.store.saveState(s.state)
		}
		return s.status
	}

	vp, verr := s.trust.VerifyEnvelope(*env, prevState, checkedAt, false)
	if verr != nil {
		s.state.LastError = verr.Error()
		s.status.State = StateInvalidPolicy
		s.status.Error = verr.Error()
		s.status.Fresh = false
		if s.store != nil {
			_ = s.store.saveState(s.state)
		}
		return s.status
	}

	s.cached = vp
	s.state.HighestSequence = vp.Policy.Sequence
	s.state.LastPayloadHash = vp.PayloadHash
	s.state.LastError = ""
	s.status.Error = ""
	s.packages.purgeRevoked(vp.Policy.Revocations)
	s.refreshCacheStatsLocked()
	if s.store != nil {
		_ = s.store.savePolicy(*env)
		_ = s.store.saveState(s.state)
	}
	applyPolicy(&s.status, vp, s.installed, SourceGitHub, true)
	return s.status
}

func (s *Service) handleFetchErrorLocked(err error) {
	s.state.LastError = err.Error()
	s.status.Error = err.Error()
	switch {
	case errors.Is(err, ErrNoReleases):
		s.status.State = StateNoReleases
	case errors.Is(err, ErrInvalidPolicy), errors.Is(err, ErrUntrustedAssetURL):
		s.status.State = StateInvalidPolicy
	case isOfflineOrTimeout(err):
		s.status.State = StateOffline
	default:
		s.status.State = StateUnavailable
	}
	// Preserve cached verified target info honestly as stale when offline/unavailable.
	if s.cached != nil && s.status.State != StateInvalidPolicy {
		applyPolicy(&s.status, s.cached, s.installed, SourceCache, false)
		if !s.status.InstalledRevoked && s.status.State != StateUpdateAvailable {
			if errors.Is(err, ErrNoReleases) {
				s.status.State = StateNoReleases
			} else if isOfflineOrTimeout(err) {
				s.status.State = StateOffline
			} else {
				s.status.State = StateUnavailable
			}
		}
	}
}

func isOfflineOrTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	var httpErr *http.MaxBytesError
	return errors.As(err, &httpErr)
}

// EvaluateRoomCompatibility evaluates whether this installed Windows app matches
// the required approved version from local policy and optional authenticated LAN peer evidence.
// In Phase 1, Blocked is always false while MandatoryBlockEnabled is false.
func (s *Service) EvaluateRoomCompatibility(peer *PeerAdvertisement) RoomCompatibility {
	s.mu.Lock()
	installed := s.installed
	status := s.status
	state := s.state
	s.mu.Unlock()

	required := normalizeVer(installed.AppVersion)
	source := status.Source
	if status.TargetVersion != "" {
		if cmp, err := version.CompareSemVer(status.TargetVersion, required); err == nil && cmp > 0 {
			required = status.TargetVersion
		}
	}
	if peer != nil {
		if vp, err := s.trust.ValidatePeerAdvertisement(*peer, installed, state, s.now()); err == nil {
			if target, ok := selectTarget(vp.Policy, installed); ok {
				if cmp, cerr := version.CompareSemVer(target.Version, required); cerr == nil && cmp > 0 {
					required = normalizeVer(target.Version)
					source = SourceLAN
				}
			}
		}
	}
	cmp, err := version.CompareSemVer(installed.AppVersion, required)
	compatible := err == nil && cmp >= 0 && !status.InstalledRevoked
	reason := ""
	if status.InstalledRevoked {
		reason = "Installed release was revoked by publisher policy."
	} else if !compatible {
		reason = "Approved newer release " + required + " is available."
	}
	return RoomCompatibility{
		Compatible:            compatible,
		RequiredVersion:       required,
		InstalledVersion:      installed.AppVersion,
		MandatoryBlockEnabled: s.mandatoryBlock,
		Blocked:               s.mandatoryBlock && !compatible,
		Source:                source,
		Reason:                reason,
	}
}

// Install is deliberately disabled in Phase 1 and returns ErrInstallDisabled.
func (s *Service) Install(ctx context.Context, artifactPath string, expected ReleaseEntry) error {
	return s.installer.Install(ctx, artifactPath, expected)
}
