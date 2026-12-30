package updater

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"vibesync/internal/version"
)

const (
	defaultCheckInterval = 6 * time.Hour
	defaultCooldown      = 10 * time.Second
	roomGatePhase1Note   = "Mandatory same-version room blocking is disabled during Phase 1 (metadata & verification only)."
)

// Config configures the Phase 1 update service.
type Config struct {
	Installed             version.Metadata
	TrustStore            TrustStore
	UpdateDir             string
	MovieCacheDir         string
	GitHub                *GitHubClient
	Installer             InstallerHandoff
	CheckInterval         time.Duration
	Cooldown              time.Duration
	MandatoryBlockEnabled bool // Kept false in Phase 1 until Phase 2/3 verification finishes.
	Now                   func() time.Time
}

// Service coordinates nonblocking GitHub release checks, signed policy caching,
// anti-rollback state, and read-only status reporting for Windows desktop builds.
type Service struct {
	installed      version.Metadata
	trust          TrustStore
	store          *metadataStore
	github         *GitHubClient
	installer      InstallerHandoff
	checkInterval  time.Duration
	cooldown       time.Duration
	mandatoryBlock bool
	now            func() time.Time

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu          sync.Mutex
	state       LocalState
	cached      *VerifiedPolicy
	status      UpdateStatus
	checking    bool
	lastAttempt time.Time
	started     bool
	closed      bool
}

// Open initializes the updater service, loads any cached signed policy offline,
// and never blocks startup on network access.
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
	if cfg.GitHub == nil {
		cfg.GitHub = newDefaultGitHubClient(DefaultGitHubAPI, DefaultGitHubOwner, DefaultGitHubRepo, cfg.Installed.Channel == version.ChannelBeta)
	}
	dir := cfg.UpdateDir
	if dir == "" {
		dir = DefaultUpdateDir()
	}
	var store *metadataStore
	if ValidateSeparateDir(dir, cfg.MovieCacheDir) == nil {
		store = newMetadataStore(dir)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{
		installed:      cfg.Installed,
		trust:          cfg.TrustStore,
		store:          store,
		github:         cfg.GitHub,
		installer:      cfg.Installer,
		checkInterval:  cfg.CheckInterval,
		cooldown:       cfg.Cooldown,
		mandatoryBlock: cfg.MandatoryBlockEnabled,
		now:            cfg.Now,
		ctx:            ctx,
		cancel:         cancel,
	}
	if store != nil {
		s.state = store.loadState()
	}
	s.status = UpdateStatus{
		State:                 StateIdle,
		Installed:             s.installed,
		Source:                SourceNone,
		LastCheckedAt:         s.state.LastCheckedAt,
		InstallerEnabled:      s.installer.Enabled(),
		MandatoryBlockEnabled: s.mandatoryBlock,
		RoomGateNote:          roomGatePhase1Note,
		CacheLocation:         dir,
	}
	if !s.trust.Configured() {
		s.status.State = StateUnconfigured
		s.status.Error = ErrNoTrustAnchor.Error()
		return s
	}
	if s.store != nil {
		if env, err := s.store.loadPolicy(); err == nil {
			if vp, verr := s.trust.VerifyEnvelope(*env, s.state, s.now(), true); verr == nil {
				s.cached = vp
				applyPolicy(&s.status, vp, s.installed, SourceCache, false)
				if s.status.State == StateIdle || s.status.State == StateUpToDate {
					s.status.State = StateOffline
				}
			}
		}
	}
	return s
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
	s.cancel()
	s.mu.Unlock()
	s.wg.Wait()
}

// Status returns a thread-safe copy of the latest update status.
func (s *Service) Status() UpdateStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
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
