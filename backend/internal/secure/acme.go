package secure

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"strings"
	"time"
)

// SyncARecordRequest requests updating the configured Cloudflare A record to one of this PC's LAN IPv4 addresses.
type SyncARecordRequest struct {
	TargetIP          string `json:"targetIp,omitempty"`
	Hostname          string `json:"hostname,omitempty"`
	CloudflareZoneID  string `json:"cloudflareZoneId,omitempty"`
	DNSToken          string `json:"dnsToken,omitempty"`
	ConfirmPrivateLAN bool   `json:"confirmPrivateLan"`
	AllowCreate       bool   `json:"allowCreate,omitempty"`
}

// SyncARecordResult describes the outcome of synchronizing the Cloudflare A record with the host LAN IP.
type SyncARecordResult struct {
	OK             bool     `json:"ok"`
	Action         string   `json:"action"`
	Hostname       string   `json:"hostname"`
	TargetIP       string   `json:"targetIp"`
	PreviousIPs    []string `json:"previousIps,omitempty"`
	ExpectedLANIPs []string `json:"expectedLanIps"`
	Message        string   `json:"message"`
	TokenInvalid   bool     `json:"tokenInvalid,omitempty"`
}

const renewalWindowDays = 30

// DNS01Provider abstracts least-privilege TXT record updates for ACME DNS-01 challenges
// without embedding provider credentials or requiring router HTTP port forwarding.
type DNS01Provider interface {
	Name() string
	PresentTXT(ctx context.Context, fqdn, value string) (cleanup func(context.Context), err error)
}

// ACMEClient abstracts automated certificate issuance/renewal for legacy/mock adapters.
type ACMEClient interface {
	RenewCertificate(ctx context.Context, hostname string, provider DNS01Provider, dnsToken string) (certChainPEM, privateKeyPEM string, err error)
}

// SetupProgress reports live non-secret provisioning progress to the host Settings UI.
type SetupProgress struct {
	Busy    bool   `json:"busy"`
	Stage   string `json:"stage,omitempty"`
	Message string `json:"message,omitempty"`
}

// RenewalStatus reports expiry guidance and non-secret renewal diagnostics.
type RenewalStatus struct {
	AutomatedAvailable bool   `json:"automatedAvailable"`
	RenewalDue         bool   `json:"renewalDue"`
	NextRenewalAt      int64  `json:"nextRenewalAt,omitempty"`
	LastRenewedAt      int64  `json:"lastRenewedAt,omitempty"`
	LastAttemptAt      int64  `json:"lastAttemptAt,omitempty"`
	LastResult         string `json:"lastResult,omitempty"`
	LastError          string `json:"lastError,omitempty"`
	TokenInvalid       bool   `json:"tokenInvalid,omitempty"`
	BackoffUntil       int64  `json:"backoffUntil,omitempty"`
	ManualSteps        string `json:"manualSteps"`
}

// CloudflareVerifyRequest carries inputs to test DNS Write-only token + Zone ID + LAN A record.
type CloudflareVerifyRequest struct {
	Hostname         string `json:"hostname"`
	CloudflareZoneID string `json:"cloudflareZoneId"`
	DNSToken         string `json:"dnsToken,omitempty"`
}

// CloudflareVerifyResult summarizes token/zone checks and LAN DNS diagnostics (zero secrets).
type CloudflareVerifyResult struct {
	OK             bool                     `json:"ok"`
	Message        string                   `json:"message"`
	TokenInvalid   bool                     `json:"tokenInvalid,omitempty"`
	ARecord        CloudflareARecordSummary `json:"aRecord"`
	ResolvedIPs    []string                 `json:"resolvedIps"`
	ExpectedLANIPs []string                 `json:"expectedLanIps"`
	MatchesLAN     bool                     `json:"matchesLan"`
	ProxyWarning   string                   `json:"proxyWarning,omitempty"`
	DNSWarning     string                   `json:"dnsWarning,omitempty"`
}

// ProvisionRequest carries the simplified one-time Secure HTTPS setup parameters.
type ProvisionRequest struct {
	Hostname         string `json:"hostname"`
	HTTPSPort        int    `json:"httpsPort,omitempty"`
	CloudflareZoneID string `json:"cloudflareZoneId"`
	DNSToken         string `json:"dnsToken,omitempty"`
	ACMEEmail        string `json:"acmeEmail,omitempty"`
	ACMEStaging      bool   `json:"acmeStaging,omitempty"`
}

var ErrACMEUnavailable = errors.New("Automated ACME DNS-01 issuance is not configured on this build. Use Advanced > Import Existing Certificate as a fallback.")

func manualDNS01Steps(hostname string) string {
	if hostname == "" {
		return "Configure your domain, Cloudflare Zone ID, and a DNS Write-only API token for automatic Let's Encrypt issuance — or import an existing PEM certificate under Advanced."
	}
	return fmt.Sprintf("Automatic renewal manages _acme-challenge.%s via Cloudflare DNS-01 (no port 80/443 forwarding required). Manual PEM import remains available under Advanced > Import Existing Certificate.", hostname)
}

func (m *Manager) setSetupProgress(busy bool, stage, msg string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.setupBusy = busy
	m.setupStage = stage
	m.setupMessage = msg
}

func (m *Manager) buildCloudflareProvider(zoneID, token, hostname string) (*CloudflareProvider, error) {
	if m.cfProviderFactory != nil {
		return m.cfProviderFactory(zoneID, token, hostname)
	}
	return NewCloudflareProvider(CloudflareOptions{
		ZoneID:          zoneID,
		Token:           token,
		AllowedHostname: hostname,
	})
}

// VerifyCloudflare tests the DNS Write-only token + explicit Zone ID without calling Zone Read
// and checks whether hostname resolves to a reachable LAN IPv4 address (reporting orange-cloud
// proxy and DNS-rebinding mismatches clearly).
func (m *Manager) VerifyCloudflare(ctx context.Context, req CloudflareVerifyRequest) (CloudflareVerifyResult, error) {
	cleanHost, err := ValidateHostname(req.Hostname)
	if err != nil {
		return CloudflareVerifyResult{}, err
	}
	cleanZone, err := ValidateZoneID(req.CloudflareZoneID)
	if err != nil {
		return CloudflareVerifyResult{}, err
	}
	m.mu.Lock()
	tok := req.DNSToken
	if tok == "" {
		tok = m.sec.DNSToken
	}
	lookup := m.lookupIPFn
	localIPs := m.localIPsFn()
	m.mu.Unlock()
	if tok == "" {
		return CloudflareVerifyResult{OK: false, TokenInvalid: true, Message: "Enter a Cloudflare API token with DNS Edit permission for this zone."}, ErrCFAuthInvalid
	}
	prov, err := m.buildCloudflareProvider(cleanZone, tok, cleanHost)
	if err != nil {
		return CloudflareVerifyResult{OK: false, Message: err.Error()}, err
	}
	vctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	aSum, verr := prov.VerifyAccess(vctx, cleanHost)
	if verr != nil {
		invalid := isCFAuthOrPermissionError(verr)
		if invalid {
			m.mu.Lock()
			m.tokenInvalid = true
			m.mu.Unlock()
		}
		return CloudflareVerifyResult{OK: false, TokenInvalid: invalid, Message: verr.Error()}, verr
	}
	m.mu.Lock()
	m.tokenInvalid = false
	m.mu.Unlock()

	res := CloudflareVerifyResult{
		OK:             true,
		ARecord:        aSum,
		ResolvedIPs:    []string{},
		ExpectedLANIPs: localIPs,
	}
	if aSum.HasPublicIP {
		res.DNSWarning = fmt.Sprintf("Cloudflare A record points to a public IP (%s). VibeSync will not overwrite public DNS records with a private LAN IP; use a dedicated same-Wi-Fi LAN subdomain or update Cloudflare manually.", joinIPs(aSum.IPs))
	} else if aSum.HasCNAME || aSum.HasAAAA || aSum.MultipleA {
		var kinds []string
		if aSum.HasCNAME {
			kinds = append(kinds, "CNAME")
		}
		if aSum.HasAAAA {
			kinds = append(kinds, "AAAA")
		}
		if aSum.MultipleA {
			kinds = append(kinds, "multiple A records")
		}
		res.DNSWarning = fmt.Sprintf("Conflicting DNS records detected (%s). VibeSync will not modify this hostname automatically; update Cloudflare DNS manually.", strings.Join(kinds, ", "))
	} else if !aSum.Found {
		res.DNSWarning = "No Cloudflare A record exists for this hostname yet. Create a DNS-only (gray cloud) A record pointing to your Wi-Fi IP, or explicitly confirm creation for a dedicated same-Wi-Fi LAN subdomain."
	}
	if aSum.Proxied {
		res.ProxyWarning = "Cloudflare proxy (orange cloud) is enabled on this A record. Switch it to DNS only (gray cloud) for direct LAN access."
	}
	expectedSet := map[string]bool{}
	for _, ip := range localIPs {
		expectedSet[ip] = true
	}
	dctx, dcancel := context.WithTimeout(ctx, 4*time.Second)
	ips, derr := lookup(dctx, cleanHost)
	dcancel()
	if derr != nil || len(ips) == 0 {
		if res.DNSWarning == "" {
			res.DNSWarning = "Hostname did not resolve locally yet. Confirm your DNS-only A record exists and check for router DNS-rebinding protection."
		}
	} else {
		for _, ip := range ips {
			s := ip.Unmap().String()
			res.ResolvedIPs = append(res.ResolvedIPs, s)
			if expectedSet[s] {
				res.MatchesLAN = true
			}
		}
		if !res.MatchesLAN && res.DNSWarning == "" {
			res.DNSWarning = fmt.Sprintf("Hostname resolved to %s instead of this PC's LAN IP (%s). Update your A record or check router DNS-rebinding.", joinIPs(res.ResolvedIPs), joinIPs(localIPs))
		}
	}
	res.Message = "Cloudflare API token and Zone ID verified (DNS Write-only compatible; no Zone Read required)."
	if res.ProxyWarning != "" {
		res.Message += " " + res.ProxyWarning
	} else if res.DNSWarning != "" {
		res.Message += " " + res.DNSWarning
	}
	return res, nil
}

// SyncARecord updates (or creates, when explicitly permitted) the configured Cloudflare DNS-only
// A record to point to one of this host's active private IPv4 LAN addresses.
// Public IP A records, CNAME/AAAA conflicts, multi-A records, and unconfirmed requests are refused.
func (m *Manager) SyncARecord(ctx context.Context, req SyncARecordRequest) (SyncARecordResult, error) {
	return m.syncARecord(ctx, req, false)
}

func (m *Manager) syncARecord(ctx context.Context, req SyncARecordRequest, autoSync bool) (SyncARecordResult, error) {
	m.mu.Lock()
	hostRaw := strings.TrimSpace(req.Hostname)
	if hostRaw == "" {
		hostRaw = m.cfg.Hostname
	}
	zoneRaw := strings.TrimSpace(req.CloudflareZoneID)
	if zoneRaw == "" {
		zoneRaw = m.cfg.CloudflareZoneID
	}
	tok := strings.TrimSpace(req.DNSToken)
	if tok == "" {
		tok = m.sec.DNSToken
	}
	localIPs := m.localIPsFn()
	m.mu.Unlock()

	if !autoSync && !req.ConfirmPrivateLAN {
		return SyncARecordResult{
			ExpectedLANIPs: localIPs,
			Message:        ErrCFPrivateLANRequired.Error(),
		}, ErrCFPrivateLANRequired
	}
	cleanHost, err := ValidateHostname(hostRaw)
	if err != nil {
		return SyncARecordResult{ExpectedLANIPs: localIPs, Message: err.Error()}, err
	}
	cleanZone, err := ValidateZoneID(zoneRaw)
	if err != nil {
		return SyncARecordResult{Hostname: cleanHost, ExpectedLANIPs: localIPs, Message: err.Error()}, err
	}
	if tok == "" {
		return SyncARecordResult{
			Hostname:       cleanHost,
			ExpectedLANIPs: localIPs,
			TokenInvalid:   true,
			Message:        "Enter a Cloudflare API token with DNS Edit permission for this zone.",
		}, ErrCFAuthInvalid
	}
	if len(localIPs) == 0 {
		err := errors.New("No active private IPv4 LAN address was detected on this PC.")
		return SyncARecordResult{Hostname: cleanHost, ExpectedLANIPs: localIPs, Message: err.Error()}, err
	}

	prov, err := m.buildCloudflareProvider(cleanZone, tok, cleanHost)
	if err != nil {
		return SyncARecordResult{Hostname: cleanHost, ExpectedLANIPs: localIPs, Message: err.Error()}, err
	}
	uctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	expectedSet := map[string]bool{}
	for _, ip := range localIPs {
		expectedSet[ip] = true
	}

	var targetIP string
	if autoSync {
		// In background auto-sync, read first and NEVER guess across multiple active LAN adapters
		// or overwrite an A record that already matches ANY active local IP (e.g. Wi-Fi alongside VirtualBox).
		aSum, verr := prov.VerifyAccess(uctx, cleanHost)
		if verr != nil {
			invalid := isCFAuthOrPermissionError(verr)
			if invalid {
				m.mu.Lock()
				m.tokenInvalid = true
				m.lastDNSSyncNote = verr.Error()
				m.mu.Unlock()
			}
			return SyncARecordResult{OK: false, Hostname: cleanHost, ExpectedLANIPs: localIPs, TokenInvalid: invalid, Message: verr.Error()}, verr
		}
		if aSum.HasPublicIP || aSum.HasCNAME || aSum.HasAAAA || aSum.MultipleA || !aSum.Found {
			msg := "Skipped automatic A-record update because the hostname is missing, public, or has conflicting DNS records."
			m.mu.Lock()
			m.lastDNSSyncNote = msg
			m.mu.Unlock()
			return SyncARecordResult{OK: true, Action: "skipped", Hostname: cleanHost, ExpectedLANIPs: localIPs, Message: msg}, nil
		}
		if len(aSum.IPs) == 1 && expectedSet[aSum.IPs[0]] && !aSum.Proxied {
			return SyncARecordResult{OK: true, Action: "unchanged", Hostname: cleanHost, TargetIP: aSum.IPs[0], PreviousIPs: aSum.IPs, ExpectedLANIPs: localIPs, Message: "DNS A record already matches " + aSum.IPs[0] + " (DNS only)."}, nil
		}
		if len(aSum.IPs) == 1 && expectedSet[aSum.IPs[0]] && aSum.Proxied {
			targetIP = aSum.IPs[0]
		} else if len(localIPs) == 1 {
			targetIP = localIPs[0]
		} else {
			msg := "Multiple active LAN adapters detected — skipped automatic A-record update. Choose the correct Wi-Fi IP manually in Secure Guest Access."
			m.mu.Lock()
			m.lastDNSSyncNote = msg
			m.mu.Unlock()
			return SyncARecordResult{OK: true, Action: "skipped", Hostname: cleanHost, PreviousIPs: aSum.IPs, ExpectedLANIPs: localIPs, Message: msg}, nil
		}
	} else {
		targetIP = strings.TrimSpace(req.TargetIP)
		if targetIP == "" {
			if len(localIPs) == 1 {
				targetIP = localIPs[0]
			} else {
				err := errors.New("Select which active LAN IPv4 address should be used for this hostname.")
				return SyncARecordResult{Hostname: cleanHost, ExpectedLANIPs: localIPs, Message: err.Error()}, err
			}
		} else if !expectedSet[targetIP] || !isPrivateIPv4(targetIP) {
			err := errors.New("Selected IP must match an active private IPv4 address on this PC.")
			return SyncARecordResult{Hostname: cleanHost, ExpectedLANIPs: localIPs, Message: err.Error()}, err
		}
	}

	upd, uerr := prov.UpdateARecord(uctx, cleanHost, targetIP, UpdateARecordOptions{
		ConfirmPrivateLAN: autoSync || req.ConfirmPrivateLAN,
		AllowCreate:       !autoSync && req.AllowCreate,
		AutoSync:          autoSync,
	})
	if uerr != nil {
		invalid := isCFAuthOrPermissionError(uerr)
		m.mu.Lock()
		if invalid {
			m.tokenInvalid = true
		}
		m.lastDNSSyncNote = uerr.Error()
		m.mu.Unlock()
		return SyncARecordResult{
			OK:             false,
			Hostname:       cleanHost,
			TargetIP:       targetIP,
			ExpectedLANIPs: localIPs,
			TokenInvalid:   invalid,
			Message:        uerr.Error(),
		}, uerr
	}
	msg := "DNS A record already matches " + targetIP + " (DNS only)."
	switch upd.Action {
	case "updated":
		msg = "Updated DNS A record for " + cleanHost + " to " + targetIP + " (DNS only). Propagation may take a minute — click Verify Cloudflare or Test Connection to confirm local resolution."
	case "created":
		msg = "Created DNS-only A record for " + cleanHost + " pointing to " + targetIP + ". Propagation may take a minute — click Verify Cloudflare or Test Connection to confirm local resolution."
	case "skipped":
		msg = "Skipped automatic A-record update because the existing record is missing, public, or ambiguous."
	}
	m.mu.Lock()
	m.tokenInvalid = false
	m.lastDNSSyncNote = msg
	m.mu.Unlock()
	return SyncARecordResult{
		OK:             true,
		Action:         upd.Action,
		Hostname:       cleanHost,
		TargetIP:       targetIP,
		PreviousIPs:    upd.Previous,
		ExpectedLANIPs: localIPs,
		Message:        msg,
	}, nil
}

// syncARecordIfPrivateMismatch runs ONLY when the host explicitly opted into
// dnsSyncMode == "cloudflare-private-lan" (default "diagnostics-only" never writes DNS).
func (m *Manager) syncARecordIfPrivateMismatch(ctx context.Context) {
	m.mu.Lock()
	eligible := !m.setupBusy &&
		m.cfg.Enabled &&
		m.cfg.Hostname != "" &&
		m.cfg.ProviderMode == ProviderDNS01Cloudflare &&
		m.cfg.DNSSyncMode == DNSSyncModePrivateLAN &&
		m.cfg.CloudflareZoneID != "" &&
		m.sec.DNSToken != ""
	m.mu.Unlock()
	if !eligible {
		return
	}
	_, _ = m.syncARecord(ctx, SyncARecordRequest{ConfirmPrivateLAN: true}, true)
}

func joinIPs(ips []string) string {
	if len(ips) == 0 {
		return "none"
	}
	out := ips[0]
	for i := 1; i < len(ips); i++ {
		out += ", " + ips[i]
	}
	return out
}

// ProvisionAndEnableHTTPS executes the complete one-time Cloudflare DNS-01 + Let's Encrypt
// setup flow, reporting live stage progress and keeping existing HTTPS intact on any failure.
func (m *Manager) ProvisionAndEnableHTTPS(ctx context.Context, req ProvisionRequest) (Status, error) {
	m.mu.Lock()
	if m.setupBusy {
		st := m.statusLocked()
		m.mu.Unlock()
		return st, errors.New("Secure HTTPS setup is already running.")
	}
	issuer := m.acmeIssuer
	existingCfg := m.cfg
	existingSec := m.sec
	m.setupBusy = true
	m.setupStage = StageVerifyingCF
	m.setupMessage = "Verifying Cloudflare access…"
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		m.setupBusy = false
		m.mu.Unlock()
	}()

	cleanHost, err := ValidateHostname(req.Hostname)
	if err != nil {
		m.setSetupProgress(false, StageFailed, err.Error())
		return m.Status(), err
	}
	port := req.HTTPSPort
	if port == 0 {
		port = existingCfg.HTTPSPort
	}
	if port == 0 {
		port = DefaultHTTPSPort
	}
	if err := validatePort(port); err != nil {
		m.setSetupProgress(false, StageFailed, err.Error())
		return m.Status(), err
	}
	cleanZone, err := ValidateZoneID(req.CloudflareZoneID)
	if err != nil {
		m.setSetupProgress(false, StageFailed, err.Error())
		return m.Status(), err
	}
	cleanEmail, err := ValidateEmail(req.ACMEEmail)
	if err != nil {
		m.setSetupProgress(false, StageFailed, err.Error())
		return m.Status(), err
	}
	tok := req.DNSToken
	if tok == "" {
		tok = existingSec.DNSToken
	}
	if tok == "" {
		err = errors.New("Enter a Cloudflare API token with DNS Edit permission for this zone.")
		m.setSetupProgress(false, StageFailed, err.Error())
		return m.Status(), err
	}
	if issuer == nil {
		m.setSetupProgress(false, StageFailed, ErrACMEUnavailable.Error())
		return m.Status(), ErrACMEUnavailable
	}

	// Step 1: Verify Cloudflare access using DNS Write-only token + explicit Zone ID.
	if _, err := m.VerifyCloudflare(ctx, CloudflareVerifyRequest{
		Hostname:         cleanHost,
		CloudflareZoneID: cleanZone,
		DNSToken:         tok,
	}); err != nil {
		m.setRenewalOutcome("failed", err.Error())
		m.setSetupProgress(false, StageFailed, err.Error())
		return m.Status(), err
	}

	prov, err := m.buildCloudflareProvider(cleanZone, tok, cleanHost)
	if err != nil {
		m.setSetupProgress(false, StageFailed, err.Error())
		return m.Status(), err
	}

	// Persist non-destructive Cloudflare config + DPAPI token before issuing (keeps Enabled unchanged until cert validates).
	m.mu.Lock()
	prepPrevSec := m.sec
	prepCfg := m.cfg
	prepSec := m.sec
	prepCfg.Hostname = cleanHost
	prepCfg.HTTPSPort = port
	prepCfg.ProviderMode = ProviderDNS01Cloudflare
	prepCfg.CertSource = CertSourceACMEDNS01
	prepCfg.CloudflareZoneID = cleanZone
	prepCfg.ACMEEmail = cleanEmail
	prepCfg.ACMEStaging = req.ACMEStaging
	prepSec.DNSToken = tok
	if serr := saveSecretsFile(m.dir, prepSec); serr != nil {
		m.mu.Unlock()
		m.setSetupProgress(false, StageFailed, serr.Error())
		return m.Status(), serr
	}
	if cerr := saveConfigFile(m.dir, prepCfg); cerr != nil {
		_ = saveSecretsFile(m.dir, prepPrevSec)
		m.mu.Unlock()
		m.setSetupProgress(false, StageFailed, cerr.Error())
		return m.Status(), cerr
	}
	m.cfg = prepCfg
	m.sec = prepSec
	m.savedLocally = true
	m.mu.Unlock()

	// Step 2–4: Issue (or renew) certificate via embedded lego/v5.
	m.setSetupProgress(true, StageCreatingDNS, "Creating DNS challenge…")
	m.mu.Lock()
	m.lastDNSDiag = nil
	m.mu.Unlock()
	issueCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	// Reset account URL when switching between staging and production directories.
	acctURL := prepCfg.ACMEAccountURL
	certURL := prepCfg.ACMECertURL
	if existingCfg.ACMEStaging != req.ACMEStaging {
		acctURL = ""
		certURL = ""
	}
	issued, err := issuer.IssueOrRenew(issueCtx, ACMEIssueRequest{
		Hostname:        cleanHost,
		Email:           cleanEmail,
		Staging:         req.ACMEStaging,
		AccountKeyPEM:   prepSec.ACMEAccountKeyPEM,
		AccountURL:      acctURL,
		ExistingCertPEM: prepSec.CertChainPEM,
		ExistingKeyPEM:  prepSec.PrivateKeyPEM,
		ExistingCertURL: certURL,
		Provider:        prov,
		RedactToken:     tok,
		OnProgress: func(stage, msg string) {
			m.setSetupProgress(true, stage, msg)
		},
		OnDNSDiagnostics: func(diag DNSDiagnostics) {
			m.mu.Lock()
			cp := diag
			cp.Checks = append([]DNSResolverCheck(nil), diag.Checks...)
			m.lastDNSDiag = &cp
			m.mu.Unlock()
		},
	})
	if err != nil {
		msg := redactSecrets(err.Error(), tok).Error()
		m.mu.Lock()
		if isCFAuthOrPermissionError(err) {
			m.tokenInvalid = true
		}
		m.lastRenewalAttemptAt = m.now().UnixMilli()
		m.lastRenewalResult = "failed"
		m.lastRenewalError = msg
		m.mu.Unlock()
		m.setSetupProgress(false, StageFailed, msg)
		return m.Status(), errors.New(msg)
	}

	// Step 5: Validate cert chain, key match, hostname SAN, trust, and expiry before swapping.
	m.setSetupProgress(true, StageValidatingCert, "Validating certificate…")
	rep, pair, verr := validateCertificate(cleanHost, issued.CertChainPEM, issued.PrivateKeyPEM, m.now(), m.customRoots)
	if verr != nil || !rep.Trusted || !rep.HostnameMatches || rep.Expired || rep.NotYetValid {
		msg := rep.Error
		if msg == "" {
			msg = "Issued certificate failed validation."
		}
		m.setRenewalOutcome("invalid", "Issued certificate rejected; previous state retained: "+msg)
		m.setSetupProgress(false, StageFailed, msg)
		return m.Status(), errors.New(msg)
	}

	// Step 6: Persist atomically and enable/hot-reload HTTPS without dropping active users.
	m.setSetupProgress(true, StageEnablingHTTPS, "Enabling HTTPS…")
	now := m.now()
	nextRenewal := time.UnixMilli(rep.NotAfter).Add(-renewalWindowDays * 24 * time.Hour).UnixMilli()
	m.mu.Lock()
	prevCfg := m.cfg
	prevSec := m.sec
	nextSec := m.sec
	nextSec.CertChainPEM = issued.CertChainPEM
	nextSec.PrivateKeyPEM = issued.PrivateKeyPEM
	if issued.AccountKeyPEM != "" {
		nextSec.ACMEAccountKeyPEM = issued.AccountKeyPEM
	}
	nextCfg := m.cfg
	nextCfg.Enabled = true
	nextCfg.CertSource = CertSourceACMEDNS01
	nextCfg.ACMEAccountURL = issued.AccountURL
	nextCfg.ACMECertURL = issued.CertURL
	nextCfg.LastRenewedAt = now.UnixMilli()
	nextCfg.NextRenewalAt = nextRenewal
	if serr := saveSecretsFile(m.dir, nextSec); serr != nil {
		m.mu.Unlock()
		m.setSetupProgress(false, StageFailed, serr.Error())
		return m.Status(), serr
	}
	if cerr := saveConfigFile(m.dir, nextCfg); cerr != nil {
		_ = saveSecretsFile(m.dir, prevSec)
		m.mu.Unlock()
		m.setSetupProgress(false, StageFailed, cerr.Error())
		return m.Status(), cerr
	}
	m.sec = nextSec
	m.cfg = nextCfg
	m.savedLocally = true
	m.lastCert = rep
	m.tokenInvalid = false
	m.consecutiveFailures = 0
	m.nextRetryAt = time.Time{}
	m.lastRenewalAttemptAt = now.UnixMilli()
	m.lastRenewalResult = map[bool]string{true: "renewed", false: "issued"}[issued.Renewed]
	m.lastRenewalError = ""
	if err := m.applyCertificateLocked(pair); err != nil {
		m.cfg.Enabled = prevCfg.Enabled
		_ = saveConfigFile(m.dir, m.cfg)
		m.setupStage = StageFailed
		m.setupMessage = err.Error()
		st := m.statusLocked()
		m.mu.Unlock()
		return st, err
	}
	m.setupStage = StageDone
	m.setupMessage = "Secure HTTPS is active."
	st := m.statusLocked()
	m.mu.Unlock()
	return st, nil
}

// AttemptRenewal tries automated renewal through the configured ACMEIssuer (lego/v5) or legacy ACMEClient.
// If renewal fails or internet/DNS is unavailable, the currently valid working certificate
// is ALWAYS retained intact and active HTTPS stays online.
func (m *Manager) AttemptRenewal(ctx context.Context) (Status, error) {
	m.mu.Lock()
	if m.setupBusy {
		st := m.statusLocked()
		m.mu.Unlock()
		return st, errors.New("Secure HTTPS setup or renewal is already running.")
	}
	m.setupBusy = true
	cfg := m.cfg
	sec := m.sec
	acmeClient := m.acmeClient
	dnsProvider := m.dnsProvider
	acmeIssuer := m.acmeIssuer
	now := m.now()
	m.lastRenewalAttemptAt = now.UnixMilli()
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.setupBusy = false
		m.mu.Unlock()
	}()

	if cfg.Hostname == "" {
		m.setRenewalOutcome("skipped", ErrNotConfigured.Error())
		return m.Status(), ErrNotConfigured
	}
	if sec.DNSToken == "" {
		err := errors.New("Save a least-privilege Cloudflare API token before running automated renewal.")
		m.setRenewalOutcome("missing-token", err.Error())
		return m.Status(), err
	}

	var certPEM, keyPEM, acctKeyPEM, acctURL, certURL string
	var err error
	if acmeClient != nil && dnsProvider != nil {
		rctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		certPEM, keyPEM, err = acmeClient.RenewCertificate(rctx, cfg.Hostname, dnsProvider, sec.DNSToken)
	} else if acmeIssuer != nil && cfg.CloudflareZoneID != "" {
		var prov *CloudflareProvider
		prov, err = m.buildCloudflareProvider(cfg.CloudflareZoneID, sec.DNSToken, cfg.Hostname)
		if err == nil {
			rctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
			defer cancel()
			var issued ACMEIssueResult
			issued, err = acmeIssuer.IssueOrRenew(rctx, ACMEIssueRequest{
				Hostname:        cfg.Hostname,
				Email:           cfg.ACMEEmail,
				Staging:         cfg.ACMEStaging,
				AccountKeyPEM:   sec.ACMEAccountKeyPEM,
				AccountURL:      cfg.ACMEAccountURL,
				ExistingCertPEM: sec.CertChainPEM,
				ExistingKeyPEM:  sec.PrivateKeyPEM,
				ExistingCertURL: cfg.ACMECertURL,
				Provider:        prov,
				RedactToken:     sec.DNSToken,
				OnDNSDiagnostics: func(diag DNSDiagnostics) {
					m.mu.Lock()
					cp := diag
					cp.Checks = append([]DNSResolverCheck(nil), diag.Checks...)
					m.lastDNSDiag = &cp
					m.mu.Unlock()
				},
			})
			if err == nil {
				certPEM, keyPEM = issued.CertChainPEM, issued.PrivateKeyPEM
				acctKeyPEM, acctURL, certURL = issued.AccountKeyPEM, issued.AccountURL, issued.CertURL
			}
		}
	} else {
		m.setRenewalOutcome("manual-required", ErrACMEUnavailable.Error())
		return m.Status(), ErrACMEUnavailable
	}

	if err != nil {
		safeErr := redactSecrets(err.Error(), sec.DNSToken)
		m.mu.Lock()
		if isCFAuthOrPermissionError(err) {
			m.tokenInvalid = true
		}
		m.consecutiveFailures++
		backoff := m.renewalBackoffBase << (min(m.consecutiveFailures-1, 8))
		if backoff > m.renewalBackoffMax {
			backoff = m.renewalBackoffMax
		}
		m.nextRetryAt = now.Add(backoff)
		m.lastRenewalResult = "failed"
		m.lastRenewalError = "Renewal failed; existing certificate retained: " + safeErr.Error()
		st := m.statusLocked()
		m.mu.Unlock()
		return st, safeErr
	}

	rep, pair, verr := validateCertificate(cfg.Hostname, certPEM, keyPEM, now, m.customRoots)
	if verr != nil || !rep.Trusted || !rep.HostnameMatches || rep.Expired || rep.NotYetValid {
		msg := rep.Error
		if msg == "" {
			msg = "Renewed certificate failed validation."
		}
		m.setRenewalOutcome("invalid", "Renewal rejected; existing certificate retained: "+msg)
		return m.Status(), errors.New(msg)
	}
	nextRenewal := time.UnixMilli(rep.NotAfter).Add(-renewalWindowDays * 24 * time.Hour).UnixMilli()
	m.mu.Lock()
	prevSec := m.sec
	nextSec := m.sec
	nextSec.CertChainPEM = certPEM
	nextSec.PrivateKeyPEM = keyPEM
	if acctKeyPEM != "" {
		nextSec.ACMEAccountKeyPEM = acctKeyPEM
	}
	nextCfg := m.cfg
	if acctURL != "" {
		nextCfg.ACMEAccountURL = acctURL
	}
	if certURL != "" {
		nextCfg.ACMECertURL = certURL
	}
	nextCfg.LastRenewedAt = now.UnixMilli()
	nextCfg.NextRenewalAt = nextRenewal
	if serr := saveSecretsFile(m.dir, nextSec); serr != nil {
		m.lastRenewalResult = "failed"
		m.lastRenewalError = serr.Error()
		st := m.statusLocked()
		m.mu.Unlock()
		return st, serr
	}
	if cerr := saveConfigFile(m.dir, nextCfg); cerr != nil {
		_ = saveSecretsFile(m.dir, prevSec)
		m.lastRenewalResult = "failed"
		m.lastRenewalError = cerr.Error()
		st := m.statusLocked()
		m.mu.Unlock()
		return st, cerr
	}
	m.sec = nextSec
	m.cfg = nextCfg
	m.lastCert = rep
	m.tokenInvalid = false
	m.consecutiveFailures = 0
	m.nextRetryAt = time.Time{}
	m.lastRenewalResult = "renewed"
	m.lastRenewalError = ""
	if m.cfg.Enabled {
		_ = m.applyCertificateLocked(pair)
	}
	st := m.statusLocked()
	m.mu.Unlock()
	return st, nil
}

// applyCertificateLocked atomically replaces the active TLS cert in-place when the listener
// is already running on the configured host/port (zero dropped WebSockets or movie streams).
func (m *Manager) applyCertificateLocked(pair tls.Certificate) error {
	if m.srv != nil && m.activeHost == m.cfg.Hostname && m.activePort == m.cfg.HTTPSPort {
		cp := pair
		m.activePair = &cp
		m.lastErr = ""
		return nil
	}
	return m.startListenerLocked()
}

func (m *Manager) setRenewalOutcome(result, errMsg string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastRenewalResult = result
	m.lastRenewalError = errMsg
}

// StartRenewalScheduler launches a single cancellable background goroutine that checks
// certificate expiry periodically and renews within the 30-day renewal window using backoff.
// It never requests a new initial certificate on app launch.
func (m *Manager) StartRenewalScheduler() {
	m.mu.Lock()
	if m.schedCancel != nil {
		m.mu.Unlock()
		return
	}
	interval := m.renewalCheckInterval
	if interval <= 0 {
		interval = 6 * time.Hour
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.schedCtx = ctx
	m.schedCancel = cancel
	m.schedWG.Add(1)
	m.mu.Unlock()

	go func() {
		defer m.schedWG.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				m.runScheduledRenewal(ctx)
			}
		}
	}()
}

func (m *Manager) runScheduledRenewal(ctx context.Context) {
	m.mu.Lock()
	now := m.now()
	shouldRenew := !m.setupBusy &&
		m.cfg.Enabled &&
		m.cfg.Hostname != "" &&
		m.cfg.ProviderMode == ProviderDNS01Cloudflare &&
		m.sec.DNSToken != "" &&
		m.lastCert.Present &&
		(m.lastCert.Expired || m.lastCert.DaysUntilExpiry <= renewalWindowDays) &&
		(m.nextRetryAt.IsZero() || !now.Before(m.nextRetryAt)) &&
		((m.acmeIssuer != nil && m.cfg.CloudflareZoneID != "") || (m.acmeClient != nil && m.dnsProvider != nil))
	m.mu.Unlock()
	if shouldRenew {
		_, _ = m.AttemptRenewal(ctx)
	}
	m.syncARecordIfPrivateMismatch(ctx)
}
