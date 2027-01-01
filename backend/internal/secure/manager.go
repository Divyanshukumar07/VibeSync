package secure

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"vibesync/internal/discovery"
	"vibesync/internal/logs"
)

// Options configures the optional in-process HTTPS/WSS manager.
type Options struct {
	Dir             string
	Logger          *logs.Logger
	Handler         http.Handler
	LocalIPsFn      func() []string
	CustomRoots     *x509.CertPool // Test-only isolated root pool; nil uses OS trust store.
	LookupIPFn      func(ctx context.Context, host string) ([]netip.Addr, error)
	ConflictProbeFn func(ctx context.Context, hostHash, selfInstHash string) []string
	ACMEClient           ACMEClient
	ACMEIssuer           ACMEIssuer
	DNSProvider          DNS01Provider
	CFProviderFactory    func(zoneID, token, hostname string) (*CloudflareProvider, error)
	RenewalCheckInterval time.Duration
	RenewalBackoffBase   time.Duration
	RenewalBackoffMax    time.Duration
	NowFn                func() time.Time
}

// InterfaceInfo describes a usable private IPv4 interface (Wi-Fi, hotspot, Ethernet).
type InterfaceInfo struct {
	Name          string `json:"name"`
	IP            string `json:"ip"`
	PreferredWiFi bool   `json:"preferredWiFi"`
}

// HostnameConflict records duplicate Secure HTTPS hostname detection on the LAN.
// Multicast replies alone are unauthenticated advisory hints (UnverifiedPeers);
// only peers presenting a valid trusted certificate for this hostname enter ConfirmedPeers.
type HostnameConflict struct {
	Detected        bool     `json:"detected"`
	Confirmed       bool     `json:"confirmed"`
	PeerAddresses   []string `json:"peerAddresses,omitempty"`
	UnverifiedPeers []string `json:"unverifiedPeers,omitempty"`
	CheckedAt       int64    `json:"checkedAt,omitempty"`
	Message         string   `json:"message,omitempty"`
}

// ConfigUpdate carries optional updates from the host-only settings UI.
// Empty PEM/token fields preserve existing saved secrets unless explicitly cleared.
type ConfigUpdate struct {
	Enabled       bool   `json:"enabled"`
	Hostname      string `json:"hostname"`
	HTTPSPort     int    `json:"httpsPort"`
	ProviderMode  string `json:"providerMode"`
	CertSource    string `json:"certSource,omitempty"`
	DNSRecordNote string `json:"dnsRecordNote,omitempty"`
	DNSSyncMode   string `json:"dnsSyncMode,omitempty"`
	CertChainPEM  string `json:"certChainPem,omitempty"`
	PrivateKeyPEM string `json:"privateKeyPem,omitempty"`
	DNSToken      string `json:"dnsToken,omitempty"`
	ClearDNSToken bool   `json:"clearDnsToken,omitempty"`
}

// Status is safe to expose to the host settings UI and contains zero secrets.
type Status struct {
	Configured        bool       `json:"configured"`
	Enabled           bool       `json:"enabled"`
	ListenerRunning   bool       `json:"listenerRunning"`
	Ready             bool       `json:"ready"`
	BrowserMediaReady bool       `json:"browserMediaReady"`
	Hostname          string     `json:"hostname"`
	HTTPSPort         int        `json:"httpsPort"`
	ProviderMode      string     `json:"providerMode"`
	CertSource        string     `json:"certSource"`
	DNSRecordNote     string     `json:"dnsRecordNote,omitempty"`
	DNSSyncMode       string     `json:"dnsSyncMode,omitempty"`
	DNSSyncNote       string     `json:"dnsSyncNote,omitempty"`
	HasCertificate    bool       `json:"hasCertificate"`
	HasPrivateKey     bool       `json:"hasPrivateKey"`
	HasDNSToken       bool       `json:"hasDnsToken"`
	OSProtected       bool       `json:"osProtected"`
	StorageNote       string     `json:"storageNote"`
	StoragePath       string     `json:"storagePath"`
	SavedLocally      bool       `json:"savedLocally"`
	LastUpdatedAt     int64      `json:"lastUpdatedAt"`
	CloudflareZoneID  string           `json:"cloudflareZoneId,omitempty"`
	ACMEEmail         string           `json:"acmeEmail,omitempty"`
	ACMEStaging       bool             `json:"acmeStaging,omitempty"`
	HasACMEAccount    bool             `json:"hasAcmeAccount,omitempty"`
	TokenInvalid      bool             `json:"tokenInvalid,omitempty"`
	SetupProgress     SetupProgress    `json:"setupProgress"`
	DNSDiagnostics    *DNSDiagnostics  `json:"dnsDiagnostics,omitempty"`
	HTTPSAddresses    []string         `json:"httpsAddresses"`
	Interfaces        []InterfaceInfo  `json:"interfaces,omitempty"`
	Certificate       CertReport       `json:"certificate"`
	Renewal           RenewalStatus    `json:"renewal"`
	Conflict          HostnameConflict `json:"conflict"`
	LastError         string           `json:"lastError,omitempty"`
	OfflineNote       string           `json:"offlineNote"`
}

// ConnectionCheck is one human-readable diagnostic entry from TestConnection.
type ConnectionCheck struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	OK     bool   `json:"ok"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

// TestReport summarizes live verification of DNS, TLS trust, HTTPS, WSS, and capture readiness.
type TestReport struct {
	Ready             bool              `json:"ready"`
	BrowserMediaReady bool              `json:"browserMediaReady"`
	ResolvedIPs       []string          `json:"resolvedIps"`
	ExpectedLANIPs    []string          `json:"expectedLanIps"`
	Certificate       CertReport        `json:"certificate"`
	Checks            []ConnectionCheck `json:"checks"`
	CheckedAt         int64             `json:"checkedAt"`
	Summary           string            `json:"summary"`
}

// Manager runs optional trusted HTTPS/WSS inside the existing Go host process.
// Offline LAN HTTP continues unaffected regardless of TLS state.
type Manager struct {
	mu           sync.Mutex
	dir          string
	logger       *logs.Logger
	handler      http.Handler
	localIPsFn           func() []string
	customRoots          *x509.CertPool
	lookupIPFn           func(ctx context.Context, host string) ([]netip.Addr, error)
	conflictProbeFn      func(ctx context.Context, hostHash, selfInstHash string) []string
	acmeClient           ACMEClient
	acmeIssuer           ACMEIssuer
	dnsProvider          DNS01Provider
	cfProviderFactory    func(zoneID, token, hostname string) (*CloudflareProvider, error)
	renewalCheckInterval time.Duration
	renewalBackoffBase   time.Duration
	renewalBackoffMax    time.Duration
	consecutiveFailures  int
	nextRetryAt          time.Time
	tokenInvalid         bool
	setupBusy            bool
	setupStage           string
	setupMessage         string
	schedCtx             context.Context
	schedCancel          context.CancelFunc
	schedWG              sync.WaitGroup
	lifeCtx              context.Context
	lifeCancel           context.CancelFunc
	lastDNSDiag          *DNSDiagnostics
	lastDNSSyncNote      string
	lastRenewalAttemptAt int64
	lastRenewalResult    string
	lastRenewalError     string
	lastConflict         HostnameConflict
	nowFn                func() time.Time
	cfg                  Config
	sec                  Secrets
	savedLocally         bool
	lastErr              string
	srv                  *http.Server
	listener             net.Listener
	listenAddr           string
	activeHost           string
	activePort           int
	activePair           *tls.Certificate
	lastCert             CertReport
}

func Open(opts Options) *Manager {
	if opts.Dir == "" {
		opts.Dir = DefaultDir()
	}
	if opts.LocalIPsFn == nil {
		opts.LocalIPsFn = PrivateIPv4Addresses
	}
	if opts.LookupIPFn == nil {
		opts.LookupIPFn = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
		}
	}
	if opts.NowFn == nil {
		opts.NowFn = time.Now
	}
	if opts.RenewalCheckInterval <= 0 {
		opts.RenewalCheckInterval = 6 * time.Hour
	}
	if opts.RenewalBackoffBase <= 0 {
		opts.RenewalBackoffBase = 15 * time.Minute
	}
	if opts.RenewalBackoffMax <= 0 {
		opts.RenewalBackoffMax = 24 * time.Hour
	}
	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	m := &Manager{
		dir:                  opts.Dir,
		logger:               opts.Logger,
		handler:              opts.Handler,
		localIPsFn:           opts.LocalIPsFn,
		customRoots:          opts.CustomRoots,
		lookupIPFn:           opts.LookupIPFn,
		conflictProbeFn:      opts.ConflictProbeFn,
		acmeClient:           opts.ACMEClient,
		acmeIssuer:           opts.ACMEIssuer,
		dnsProvider:          opts.DNSProvider,
		cfProviderFactory:    opts.CFProviderFactory,
		renewalCheckInterval: opts.RenewalCheckInterval,
		renewalBackoffBase:   opts.RenewalBackoffBase,
		renewalBackoffMax:    opts.RenewalBackoffMax,
		lifeCtx:              lifeCtx,
		lifeCancel:           lifeCancel,
		nowFn:                opts.NowFn,
		cfg:                  defaultConfig(),
	}
	if cfg, err := loadConfigFile(opts.Dir); err == nil {
		m.cfg = cfg
		m.savedLocally = cfg.LastUpdatedAt > 0
	} else {
		m.lastErr = err.Error()
	}
	if sec, err := loadSecretsFile(opts.Dir); err == nil {
		m.sec = sec
	} else if m.lastErr == "" {
		m.lastErr = err.Error()
	}
	m.refreshCertLocked()
	if m.cfg.Enabled && m.handler != nil {
		_ = m.startListenerLocked()
	}
	return m
}

func (m *Manager) SetHandler(h http.Handler) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.handler = h
	if m.cfg.Enabled && m.srv == nil && m.handler != nil {
		_ = m.startListenerLocked()
	}
}

// HostAdvert returns non-secret hashed hostname/installation identity for LAN conflict checks.
func (m *Manager) HostAdvert() discovery.HostAdvert {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.srv == nil || m.activeHost == "" || m.cfg.InstallationID == "" {
		return discovery.HostAdvert{}
	}
	return discovery.HostAdvert{
		Active:   true,
		HostHash: discovery.HashHostname(m.activeHost),
		InstHash: discovery.HashInstallation(m.cfg.InstallationID),
		Port:     m.activePort,
	}
}

// LifecycleContext is canceled only when the Manager closes (app shutdown),
// allowing long-running ACME provisioning/renewal HTTP requests to finish cleanly
// even if a browser tab reloads mid-order.
func (m *Manager) LifecycleContext() context.Context {
	if m == nil {
		return context.Background()
	}
	m.mu.Lock()
	ctx := m.lifeCtx
	m.mu.Unlock()
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func (m *Manager) Close() {
	m.mu.Lock()
	cancel := m.schedCancel
	m.schedCancel = nil
	lifeCancel := m.lifeCancel
	m.lifeCancel = nil
	m.mu.Unlock()
	if lifeCancel != nil {
		lifeCancel()
	}
	if cancel != nil {
		cancel()
		m.schedWG.Wait()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopListenerLocked()
}

func (m *Manager) now() time.Time { return m.nowFn() }

func (m *Manager) refreshCertLocked() {
	if m.cfg.Hostname == "" && strings.TrimSpace(m.sec.CertChainPEM) == "" {
		m.lastCert = CertReport{}
		return
	}
	rep, _, _ := validateCertificate(m.cfg.Hostname, m.sec.CertChainPEM, m.sec.PrivateKeyPEM, m.now(), m.customRoots)
	m.lastCert = rep
}

func (m *Manager) stopListenerLocked() {
	srv := m.srv
	m.srv = nil
	m.listener = nil
	m.listenAddr = ""
	m.activeHost = ""
	m.activePort = 0
	m.activePair = nil
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			_ = srv.Close()
		}
	}
}

func (m *Manager) startListenerLocked() error {
	m.stopListenerLocked()
	if m.cfg.Hostname == "" {
		m.lastErr = ErrNotConfigured.Error()
		return ErrNotConfigured
	}
	if m.handler == nil {
		m.lastErr = "HTTPS handler is not attached."
		return errors.New(m.lastErr)
	}
	rep, pair, err := validateCertificate(m.cfg.Hostname, m.sec.CertChainPEM, m.sec.PrivateKeyPEM, m.now(), m.customRoots)
	m.lastCert = rep
	if err != nil {
		m.lastErr = rep.Error
		return err
	}
	if !rep.HostnameMatches || rep.Expired || rep.NotYetValid || !rep.Trusted {
		if rep.Error == "" {
			rep.Error = "Certificate is not trusted and valid for " + m.cfg.Hostname + "."
		}
		m.lastErr = rep.Error
		return errors.New(rep.Error)
	}
	ln, err := net.Listen("tcp4", fmt.Sprintf(":%d", m.cfg.HTTPSPort))
	if err != nil {
		m.lastErr = fmt.Sprintf("Could not listen on HTTPS port %d (%v).", m.cfg.HTTPSPort, err)
		return errors.New(m.lastErr)
	}
	cp := pair
	m.activePair = &cp
	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.activePair == nil {
				return nil, errors.New("TLS certificate unavailable")
			}
			return m.activePair, nil
		},
		NextProtos: []string{"http/1.1"},
	}
	srv := &http.Server{
		Handler:           m.handler,
		TLSConfig:         tlsCfg,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16384,
	}
	actualPort := ln.Addr().(*net.TCPAddr).Port
	m.srv = srv
	m.listener = tls.NewListener(ln, tlsCfg)
	m.listenAddr = ln.Addr().String()
	m.activeHost = m.cfg.Hostname
	m.activePort = actualPort
	m.lastErr = ""
	go func(s *http.Server, l net.Listener) {
		if err := s.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
			m.logger.Record(logs.ServiceError)
		}
	}(srv, m.listener)
	return nil
}

// AllowedTLSHost validates incoming TLS Host headers strictly against the
// configured Secure Guest Access hostname and active HTTPS port (anti-DNS-rebinding).
func (m *Manager) AllowedTLSHost(rawHost string, localPort int) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.srv == nil || m.activeHost == "" || m.activePort != localPort {
		return false
	}
	host, port, err := net.SplitHostPort(rawHost)
	if err != nil {
		return false
	}
	return strings.EqualFold(host, m.activeHost) && port == strconv.Itoa(m.activePort)
}

func (m *Manager) SecureAddresses() []string {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.srv == nil || m.activeHost == "" || !m.lastCert.Trusted || m.lastCert.Expired || !m.lastCert.HostnameMatches {
		return nil
	}
	return []string{"https://" + net.JoinHostPort(m.activeHost, strconv.Itoa(m.activePort))}
}

func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.refreshCertLocked()
	return m.statusLocked()
}

func (m *Manager) SaveConfig(upd ConfigUpdate) (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	nextCfg := m.cfg
	nextSec := m.sec

	if strings.TrimSpace(upd.Hostname) != "" {
		h, err := ValidateHostname(upd.Hostname)
		if err != nil {
			return m.statusLocked(), err
		}
		nextCfg.Hostname = h
	} else if upd.Enabled {
		return m.statusLocked(), ErrInvalidHostname
	} else {
		nextCfg.Hostname = ""
	}
	port := upd.HTTPSPort
	if port == 0 {
		port = nextCfg.HTTPSPort
	}
	if port == 0 {
		port = DefaultHTTPSPort
	}
	if err := validatePort(port); err != nil {
		return m.statusLocked(), err
	}
	nextCfg.HTTPSPort = port
	mode, err := validateProvider(upd.ProviderMode)
	if err != nil {
		return m.statusLocked(), err
	}
	nextCfg.ProviderMode = mode
	if upd.CertSource == CertSourceACMEDNS01 || upd.CertSource == CertSourceImportedPEM {
		nextCfg.CertSource = upd.CertSource
	} else if mode == ProviderDNS01Cloudflare {
		nextCfg.CertSource = CertSourceACMEDNS01
	} else {
		nextCfg.CertSource = CertSourceImportedPEM
	}
	if len(upd.DNSRecordNote) > maxNoteBytes {
		return m.statusLocked(), errors.New("DNS record note exceeds maximum length.")
	}
	nextCfg.DNSRecordNote = strings.TrimSpace(upd.DNSRecordNote)
	switch strings.TrimSpace(upd.DNSSyncMode) {
	case "":
		if nextCfg.DNSSyncMode == "" {
			nextCfg.DNSSyncMode = DNSSyncModeDiagnostics
		}
	case DNSSyncModeDiagnostics, DNSSyncModePrivateLAN:
		nextCfg.DNSSyncMode = strings.TrimSpace(upd.DNSSyncMode)
	default:
		return m.statusLocked(), errors.New("Invalid DNS sync mode.")
	}
	nextCfg.Enabled = upd.Enabled

	if strings.TrimSpace(upd.CertChainPEM) != "" {
		if len(upd.CertChainPEM) > maxCertPEMBytes || !isValidPEMInput(upd.CertChainPEM) {
			return m.statusLocked(), errors.New("Invalid certificate chain PEM.")
		}
		nextSec.CertChainPEM = strings.TrimSpace(upd.CertChainPEM) + "\n"
	}
	if strings.TrimSpace(upd.PrivateKeyPEM) != "" {
		if len(upd.PrivateKeyPEM) > maxKeyPEMBytes || !isValidPEMInput(upd.PrivateKeyPEM) {
			return m.statusLocked(), errors.New("Invalid private key PEM.")
		}
		nextSec.PrivateKeyPEM = strings.TrimSpace(upd.PrivateKeyPEM) + "\n"
	}
	if upd.ClearDNSToken {
		nextSec.DNSToken = ""
	} else if strings.TrimSpace(upd.DNSToken) != "" {
		if len(upd.DNSToken) > maxDNSTokenBytes {
			return m.statusLocked(), errors.New("DNS API credential exceeds maximum length.")
		}
		nextSec.DNSToken = strings.TrimSpace(upd.DNSToken)
	}

	// Validate updated cert/key pair before saving so broken imports do not clobber working secrets.
	if strings.TrimSpace(nextSec.CertChainPEM) != "" || strings.TrimSpace(nextSec.PrivateKeyPEM) != "" {
		rep, _, verr := validateCertificate(nextCfg.Hostname, nextSec.CertChainPEM, nextSec.PrivateKeyPEM, m.now(), m.customRoots)
		if verr != nil {
			return m.statusLocked(), errors.New(rep.Error)
		}
		if nextCfg.Enabled && (!rep.Trusted || !rep.HostnameMatches || rep.Expired || rep.NotYetValid) {
			return m.statusLocked(), errors.New(rep.Error)
		}
	} else if nextCfg.Enabled {
		return m.statusLocked(), errors.New("Import a trusted TLS certificate and private key before enabling Secure HTTPS.")
	}

	if err := saveSecretsFile(m.dir, nextSec); err != nil {
		return m.statusLocked(), err
	}
	if err := saveConfigFile(m.dir, nextCfg); err != nil {
		return m.statusLocked(), err
	}
	m.cfg = nextCfg
	m.sec = nextSec
	m.savedLocally = true
	m.refreshCertLocked()
	if m.cfg.Enabled {
		if err := m.startListenerLocked(); err != nil {
			m.cfg.Enabled = false
			_ = saveConfigFile(m.dir, m.cfg)
			return m.statusLocked(), err
		}
	} else {
		m.stopListenerLocked()
		m.lastErr = ""
	}
	m.logger.Record(logs.PermissionChanged)
	return m.statusLocked(), nil
}

func (m *Manager) SetEnabled(enabled bool) (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !enabled {
		m.cfg.Enabled = false
		m.stopListenerLocked()
		m.lastErr = ""
		if err := saveConfigFile(m.dir, m.cfg); err != nil {
			return m.statusLocked(), err
		}
		m.savedLocally = true
		return m.statusLocked(), nil
	}
	m.cfg.Enabled = true
	if err := m.startListenerLocked(); err != nil {
		m.cfg.Enabled = false
		_ = saveConfigFile(m.dir, m.cfg)
		return m.statusLocked(), err
	}
	if err := saveConfigFile(m.dir, m.cfg); err != nil {
		return m.statusLocked(), err
	}
	m.savedLocally = true
	return m.statusLocked(), nil
}

// Clear disables HTTPS and optionally removes saved TLS certificates and DNS credentials.
// Never touches room state, movie files, or Offline LAN operation.
func (m *Manager) Clear(clearSecrets bool) (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.setupBusy {
		return m.statusLocked(), errors.New("Cannot clear Secure HTTPS while setup or renewal is running.")
	}
	m.stopListenerLocked()
	m.cfg.Enabled = false
	m.lastErr = ""
	if clearSecrets {
		m.cfg = defaultConfig()
		m.sec = Secrets{}
		m.lastCert = CertReport{}
		m.tokenInvalid = false
		m.consecutiveFailures = 0
		m.nextRetryAt = time.Time{}
		m.lastRenewalResult = ""
		m.lastRenewalError = ""
		m.setupStage = StageIdle
		m.setupMessage = ""
		m.lastDNSDiag = nil
		if err := saveSecretsFile(m.dir, Secrets{}); err != nil {
			return m.statusLocked(), err
		}
	}
	if err := saveConfigFile(m.dir, m.cfg); err != nil {
		return m.statusLocked(), err
	}
	m.savedLocally = !clearSecrets
	m.logger.Record(logs.PermissionChanged)
	return m.statusLocked(), nil
}

func (m *Manager) ExportProfile() ShareableProfile {
	m.mu.Lock()
	defer m.mu.Unlock()
	return ExportShareableProfile(m.cfg)
}

func (m *Manager) ApplyProfile(raw []byte, apply bool) (ShareableProfile, Status, error) {
	prof, err := ParseShareableProfile(raw)
	if err != nil {
		return ShareableProfile{}, m.Status(), err
	}
	if !apply {
		return prof, m.Status(), nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.cfg
	next.Hostname = prof.Hostname
	next.HTTPSPort = prof.HTTPSPort
	next.ProviderMode = prof.ProviderMode
	next.DNSRecordNote = prof.DNSRecordNote
	next.Enabled = false // Importing a shareable profile NEVER declares HTTPS ready automatically.
	m.stopListenerLocked()
	if err := saveConfigFile(m.dir, next); err != nil {
		return prof, m.statusLocked(), err
	}
	m.cfg = next
	m.savedLocally = true
	m.lastErr = ""
	m.refreshCertLocked()
	return prof, m.statusLocked(), nil
}

func (m *Manager) ExportBackup(passphrase string, confirmed bool) (EncryptedBackup, error) {
	m.mu.Lock()
	cfg := m.cfg
	sec := m.sec
	m.mu.Unlock()
	return ExportEncryptedBackup(cfg, sec, passphrase, confirmed)
}

func (m *Manager) RestoreBackup(raw []byte, passphrase string, apply bool) (BackupPreview, Status, error) {
	cfg, sec, preview, err := DecryptEncryptedBackup(raw, passphrase)
	if err != nil {
		return BackupPreview{}, m.Status(), err
	}
	if !apply {
		return preview, m.Status(), nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	prevCfg, prevSec := m.cfg, m.sec
	// Preserve existing installationId when importing onto a fresh/different host only if missing.
	if cfg.InstallationID == "" {
		cfg.InstallationID = prevCfg.InstallationID
	}
	if err := saveSecretsFile(m.dir, sec); err != nil {
		return preview, m.statusLocked(), err
	}
	if err := saveConfigFile(m.dir, cfg); err != nil {
		// Roll back secrets so state remains consistent on disk failure.
		_ = saveSecretsFile(m.dir, prevSec)
		return preview, m.statusLocked(), err
	}
	m.stopListenerLocked()
	m.cfg = cfg
	m.sec = sec
	m.savedLocally = true
	m.lastErr = ""
	m.refreshCertLocked()
	return preview, m.statusLocked(), nil
}

func (m *Manager) statusLocked() Status {
	ready := m.srv != nil && m.lastCert.Trusted && !m.lastCert.Expired && !m.lastCert.NotYetValid && m.lastCert.HostnameMatches
	addrs := []string{}
	if ready && m.activeHost != "" {
		addrs = []string{"https://" + net.JoinHostPort(m.activeHost, strconv.Itoa(m.activePort))}
	}
	return Status{
		Configured:        m.cfg.Hostname != "",
		Enabled:           m.cfg.Enabled,
		ListenerRunning:   m.srv != nil,
		Ready:             ready,
		BrowserMediaReady: ready,
		Hostname:          m.cfg.Hostname,
		HTTPSPort:         m.cfg.HTTPSPort,
		ProviderMode:      m.cfg.ProviderMode,
		CertSource:        m.cfg.CertSource,
		DNSRecordNote:     m.cfg.DNSRecordNote,
		DNSSyncMode: func() string {
			if m.cfg.DNSSyncMode == DNSSyncModePrivateLAN {
				return DNSSyncModePrivateLAN
			}
			return DNSSyncModeDiagnostics
		}(),
		DNSSyncNote:       m.lastDNSSyncNote,
		HasCertificate:    strings.TrimSpace(m.sec.CertChainPEM) != "",
		HasPrivateKey:     strings.TrimSpace(m.sec.PrivateKeyPEM) != "",
		HasDNSToken:       strings.TrimSpace(m.sec.DNSToken) != "",
		HasACMEAccount:    strings.TrimSpace(m.sec.ACMEAccountKeyPEM) != "",
		CloudflareZoneID:  m.cfg.CloudflareZoneID,
		ACMEEmail:         m.cfg.ACMEEmail,
		ACMEStaging:       m.cfg.ACMEStaging,
		TokenInvalid:      m.tokenInvalid,
		SetupProgress:     SetupProgress{Busy: m.setupBusy, Stage: m.setupStage, Message: m.setupMessage},
		DNSDiagnostics: func() *DNSDiagnostics {
			if m.lastDNSDiag == nil {
				return nil
			}
			cp := *m.lastDNSDiag
			cp.Checks = append([]DNSResolverCheck(nil), m.lastDNSDiag.Checks...)
			return &cp
		}(),
		OSProtected:       osProtectedStorage,
		StorageNote:       storageProtectionNote,
		StoragePath:       m.dir,
		SavedLocally:      m.savedLocally,
		LastUpdatedAt:     m.cfg.LastUpdatedAt,
		HTTPSAddresses: addrs,
		Interfaces:     PrivateIPv4Interfaces(),
		Certificate:    m.lastCert,
		Renewal: RenewalStatus{
			AutomatedAvailable: (m.acmeIssuer != nil) || (m.acmeClient != nil && m.dnsProvider != nil),
			RenewalDue:         m.lastCert.Present && (m.lastCert.Expired || m.lastCert.DaysUntilExpiry <= renewalWindowDays),
			NextRenewalAt:      m.cfg.NextRenewalAt,
			LastRenewedAt:      m.cfg.LastRenewedAt,
			LastAttemptAt:      m.lastRenewalAttemptAt,
			LastResult:         m.lastRenewalResult,
			LastError:          m.lastRenewalError,
			TokenInvalid:       m.tokenInvalid,
			BackoffUntil: func() int64 {
				if m.nextRetryAt.IsZero() {
					return 0
				}
				return m.nextRetryAt.UnixMilli()
			}(),
			ManualSteps: manualDNS01Steps(m.cfg.Hostname),
		},
		Conflict:    m.lastConflict,
		LastError:   m.lastErr,
		OfflineNote: "Internet is normally needed to set up your domain and for new or returning guests to join. After everyone joins on the same Wi-Fi, movies, chat, and calls use your local network only.",
	}
}

// TestConnection performs honest read-only checks for DNS resolution, expected LAN IP,
// TLS certificate trust/validity, HTTPS /api/health, and WSS /api/probe reachability.
func (m *Manager) TestConnection(ctx context.Context) TestReport {
	m.mu.Lock()
	cfg := m.cfg
	sec := m.sec
	running := m.srv != nil
	activePort := m.activePort
	roots := m.customRoots
	lookup := m.lookupIPFn
	now := m.now()
	m.mu.Unlock()

	expectedIPs := m.localIPsFn()
	rep := TestReport{
		ResolvedIPs:    []string{},
		ExpectedLANIPs: expectedIPs,
		CheckedAt:      now.UnixMilli(),
	}

	if cfg.Hostname == "" {
		rep.Checks = []ConnectionCheck{{
			ID: "hostname", Label: "Hostname", OK: false, Status: "missing",
			Detail: "No custom hostname configured. Offline LAN remains ready without a domain.",
		}}
		rep.Summary = "Secure HTTPS is not configured. Offline LAN watching and chat remain ready."
		return rep
	}
	rep.Checks = append(rep.Checks, ConnectionCheck{
		ID: "hostname", Label: "Hostname", OK: true, Status: "ok", Detail: cfg.Hostname,
	})

	certRep, _, _ := validateCertificate(cfg.Hostname, sec.CertChainPEM, sec.PrivateKeyPEM, now, roots)
	rep.Certificate = certRep
	certOK := certRep.Present && certRep.KeyMatches && certRep.HostnameMatches && certRep.Trusted && !certRep.Expired && !certRep.NotYetValid
	certDetail := certRep.Error
	if certOK {
		certDetail = fmt.Sprintf("Trusted certificate valid for %d more days.", certRep.DaysUntilExpiry)
		if certRep.ExpiringSoon {
			certDetail += " Renew soon."
		}
	}
	rep.Checks = append(rep.Checks, ConnectionCheck{
		ID: "certificate", Label: "TLS certificate", OK: certOK, Status: map[bool]string{true: "trusted", false: "invalid"}[certOK], Detail: certDetail,
	})

	// DNS resolution check (never fails fatally — explains router DNS-rebinding risk).
	dctx, dcancel := context.WithTimeout(ctx, 3*time.Second)
	ips, derr := lookup(dctx, cfg.Hostname)
	dcancel()
	expectedSet := map[string]bool{}
	for _, s := range expectedIPs {
		expectedSet[s] = true
	}
	dnsMatchesLAN := false
	if derr != nil || len(ips) == 0 {
		detail := "Could not resolve hostname right now. Check DNS record, internet connection, or router DNS-rebinding filter."
		if derr != nil {
			detail += " (" + derr.Error() + ")"
		}
		rep.Checks = append(rep.Checks, ConnectionCheck{
			ID: "dns", Label: "DNS resolution", OK: false, Status: "unresolved", Detail: detail,
		})
	} else {
		for _, ip := range ips {
			s := ip.Unmap().String()
			rep.ResolvedIPs = append(rep.ResolvedIPs, s)
			if expectedSet[s] {
				dnsMatchesLAN = true
			}
		}
		status := "mismatch"
		detail := fmt.Sprintf("Resolved to %s; expected local LAN IPv4 %s.", strings.Join(rep.ResolvedIPs, ", "), strings.Join(expectedIPs, ", "))
		if dnsMatchesLAN {
			status = "ok"
			detail = fmt.Sprintf("Matches local LAN IP %s.", strings.Join(rep.ResolvedIPs, ", "))
		}
		rep.Checks = append(rep.Checks, ConnectionCheck{
			ID: "dns", Label: "DNS resolution", OK: dnsMatchesLAN, Status: status, Detail: detail,
		})
	}

	// HTTPS & WSS live check against the in-process TLS listener using strict certificate verification.
	httpsOK := false
	wssOK := false
	if running && certOK {
		port := activePort
		hostPort := net.JoinHostPort(cfg.Hostname, strconv.Itoa(port))
		dialTarget := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
		tlsClientCfg := &tls.Config{
			MinVersion: tls.VersionTLS12,
			ServerName: cfg.Hostname,
			RootCAs:    roots,
		}
		transport := &http.Transport{
			Proxy: nil,
			TLSClientConfig: tlsClientCfg,
			DialContext: func(c context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(c, "tcp4", dialTarget)
			},
		}
		client := &http.Client{Timeout: 4 * time.Second, Transport: transport}
		hreq, _ := http.NewRequestWithContext(ctx, "GET", "https://"+hostPort+"/api/health", nil)
		hreq.Header.Set("Origin", "https://"+hostPort)
		if res, err := client.Do(hreq); err == nil {
			var body struct {
				Service string `json:"service"`
				Status  string `json:"status"`
			}
			_ = json.NewDecoder(res.Body).Decode(&body)
			_ = res.Body.Close()
			httpsOK = res.StatusCode == 200 && body.Service == "VibeSync" && body.Status == "ok"
			rep.Checks = append(rep.Checks, ConnectionCheck{
				ID: "https", Label: "HTTPS reachability", OK: httpsOK, Status: map[bool]string{true: "ok", false: "error"}[httpsOK],
				Detail: map[bool]string{true: "Verified TLS /api/health responded 200 OK.", false: fmt.Sprintf("Unexpected HTTPS response (%d).", res.StatusCode)}[httpsOK],
			})
		} else {
			rep.Checks = append(rep.Checks, ConnectionCheck{
				ID: "https", Label: "HTTPS reachability", OK: false, Status: "error",
				Detail: "Verified TLS connection failed: " + err.Error(),
			})
		}

		dialer := websocket.Dialer{
			TLSClientConfig:  tlsClientCfg,
			HandshakeTimeout: 4 * time.Second,
			NetDialContext: func(c context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(c, "tcp4", dialTarget)
			},
		}
		hdr := http.Header{"Origin": {"https://" + hostPort}}
		if conn, _, err := dialer.DialContext(ctx, "wss://"+hostPort+"/api/probe", hdr); err == nil {
			_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			var probe map[string]string
			perr := conn.ReadJSON(&probe)
			_ = conn.Close()
			wssOK = perr == nil && probe["status"] == "ok" && probe["transport"] == "websocket"
			rep.Checks = append(rep.Checks, ConnectionCheck{
				ID: "wss", Label: "WSS signaling", OK: wssOK, Status: map[bool]string{true: "ok", false: "error"}[wssOK],
				Detail: map[bool]string{true: "Verified WSS /api/probe succeeded.", false: "WSS probe returned an unexpected reply."}[wssOK],
			})
		} else {
			rep.Checks = append(rep.Checks, ConnectionCheck{
				ID: "wss", Label: "WSS signaling", OK: false, Status: "error",
				Detail: "WSS connection failed: " + err.Error(),
			})
		}
	} else {
		rep.Checks = append(rep.Checks,
			ConnectionCheck{ID: "https", Label: "HTTPS reachability", OK: false, Status: "stopped", Detail: "HTTPS listener is not running."},
			ConnectionCheck{ID: "wss", Label: "WSS signaling", OK: false, Status: "stopped", Detail: "Requires a running trusted HTTPS listener."},
		)
	}

	// Duplicate hostname conflict check over LAN multicast + independent TLS verification.
	// Unauthenticated multicast replies NEVER hard-block BrowserMediaReady (prevents UDP spoof DoS).
	rawConflictPeers := []string{}
	if m.conflictProbeFn != nil {
		rawConflictPeers = m.conflictProbeFn(ctx, discovery.HashHostname(cfg.Hostname), discovery.HashInstallation(cfg.InstallationID))
	}
	confirmedPeers, unverifiedPeers := verifyConflictPeers(ctx, cfg.Hostname, activePort, expectedIPs, rawConflictPeers, roots)
	conflict := HostnameConflict{
		Detected:        len(confirmedPeers) > 0 || len(unverifiedPeers) > 0,
		Confirmed:       len(confirmedPeers) > 0,
		PeerAddresses:   confirmedPeers,
		UnverifiedPeers: unverifiedPeers,
		CheckedAt:       now.UnixMilli(),
	}
	conflictStatus := "ok"
	conflictOK := true
	conflictDetail := "No conflicting VibeSync host detected on this LAN."
	if len(confirmedPeers) > 0 {
		conflictOK = false
		conflictStatus = "confirmed-conflict"
		conflict.Message = fmt.Sprintf("Confirmed duplicate hostname: %s also presents a valid trusted certificate for %s. Resolve manually; certificates are never auto-transferred.", strings.Join(confirmedPeers, ", "), cfg.Hostname)
		conflictDetail = conflict.Message
	} else if len(unverifiedPeers) > 0 {
		// Advisory warning only: spoofed multicast datagrams cannot disable legitimate HTTPS.
		conflictStatus = "unverified-warning"
		conflict.Message = fmt.Sprintf("Unverified LAN notice: %s answered for this hostname over multicast, but TLS verification did not confirm a real duplicate host. Legitimate HTTPS remains enabled.", strings.Join(unverifiedPeers, ", "))
		conflictDetail = conflict.Message
	}
	m.mu.Lock()
	m.lastConflict = conflict
	m.mu.Unlock()
	rep.Checks = append(rep.Checks, ConnectionCheck{
		ID:     "conflict",
		Label:  "Duplicate hostname check",
		OK:     conflictOK,
		Status: conflictStatus,
		Detail: conflictDetail,
	})

	// Do not disable legitimate HTTPS/media readiness solely due to unauthenticated multicast traffic.
	mediaReady := certOK && httpsOK && wssOK
	rep.Checks = append(rep.Checks, ConnectionCheck{
		ID:     "media",
		Label:  "Browser mic & camera",
		OK:     mediaReady,
		Status: map[bool]string{true: "ready", false: "unavailable"}[mediaReady],
		Detail: map[bool]string{
			true:  "Trusted HTTPS/WSS origin verified. Guests still need to approve browser/OS permission prompts and host permissions.",
			false: "Unavailable until trusted HTTPS, matching hostname, and WSS checks pass. Offline LAN watch and chat remain available.",
		}[mediaReady],
	})
	rep.Ready = mediaReady
	rep.BrowserMediaReady = mediaReady
	if len(confirmedPeers) > 0 {
		rep.Summary = conflict.Message
	} else if mediaReady && len(unverifiedPeers) > 0 {
		rep.Summary = "Secure HTTPS and WSS are ready (with an unverified LAN multicast warning; see Duplicate hostname check)."
	} else if mediaReady && !dnsMatchesLAN {
		rep.Summary = "Local HTTPS/WSS passed, but DNS does not currently point to this PC's LAN IP. Guest devices may be unable to reach it (check router DNS-rebinding filter, dynamic IP, or hotspot subnet)."
	} else if mediaReady {
		rep.Summary = "Secure HTTPS and WSS are ready. Supported LAN browsers can prompt for microphone and camera when guests join."
	} else {
		rep.Summary = "Secure HTTPS is not ready yet. Offline LAN watching and text chat continue to work normally."
	}
	return rep
}

// verifyConflictPeers independently checks each multicast-reported address over verified TLS.
// Only a peer that actually holds a trusted certificate for hostname and answers VibeSync /api/health
// (and is not this host's own IP:port) is upgraded from unverified hint to confirmed conflict.
func verifyConflictPeers(ctx context.Context, hostname string, selfPort int, selfIPs, candidates []string, roots *x509.CertPool) (confirmed, unverified []string) {
	if len(candidates) == 0 {
		return nil, nil
	}
	selfSet := map[string]bool{}
	for _, ip := range selfIPs {
		selfSet[ip] = true
	}
	limit := len(candidates)
	if limit > 4 {
		limit = 4
	}
	for _, addr := range candidates[:limit] {
		host, portStr, err := net.SplitHostPort(addr)
		if err != nil {
			continue
		}
		if (selfSet[host] || host == "127.0.0.1") && portStr == strconv.Itoa(selfPort) {
			continue
		}
		tcfg := &tls.Config{
			MinVersion: tls.VersionTLS12,
			ServerName: hostname,
			RootCAs:    roots,
		}
		client := &http.Client{
			Timeout: 1500 * time.Millisecond,
			Transport: &http.Transport{
				Proxy:           nil,
				TLSClientConfig: tcfg,
				DialContext: func(c context.Context, _, _ string) (net.Conn, error) {
					return (&net.Dialer{Timeout: 1200 * time.Millisecond}).DialContext(c, "tcp4", addr)
				},
			},
		}
		req, _ := http.NewRequestWithContext(ctx, "GET", "https://"+net.JoinHostPort(hostname, portStr)+"/api/health", nil)
		res, err := client.Do(req)
		if err != nil {
			unverified = append(unverified, addr)
			continue
		}
		var body struct {
			Service string `json:"service"`
			Status  string `json:"status"`
		}
		_ = json.NewDecoder(res.Body).Decode(&body)
		_ = res.Body.Close()
		if res.StatusCode == 200 && body.Service == "VibeSync" && body.Status == "ok" {
			confirmed = append(confirmed, addr)
		} else {
			unverified = append(unverified, addr)
		}
	}
	return confirmed, unverified
}

// PrivateIPv4Interfaces lists active private IPv4 interfaces (Wi-Fi, hotspot, Ethernet).
func PrivateIPv4Interfaces() []InterfaceInfo {
	var wifi, other []InterfaceInfo
	interfaces, _ := net.Interfaces()
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			prefix, err := netip.ParsePrefix(a.String())
			if err != nil {
				continue
			}
			ip := prefix.Addr()
			if !ip.Is4() || !ip.IsPrivate() {
				continue
			}
			name := strings.ToLower(iface.Name)
			isWifi := strings.Contains(name, "wi-fi") || strings.Contains(name, "wlan")
			info := InterfaceInfo{Name: iface.Name, IP: ip.String(), PreferredWiFi: isWifi}
			if isWifi {
				wifi = append(wifi, info)
			} else {
				other = append(other, info)
			}
		}
	}
	return append(wifi, other...)
}

// PrivateIPv4Addresses returns active private IPv4 addresses (Wi-Fi preferred).
func PrivateIPv4Addresses() []string {
	ifaces := PrivateIPv4Interfaces()
	out := make([]string, 0, len(ifaces))
	for _, info := range ifaces {
		out = append(out, info.IP)
	}
	return out
}
