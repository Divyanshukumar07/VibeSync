package secure

import (
	"context"
	"errors"
	"fmt"
	"time"
)

const renewalWindowDays = 30

// DNS01Provider abstracts least-privilege TXT record updates for ACME DNS-01 challenges
// without embedding provider credentials or requiring router HTTP port forwarding.
type DNS01Provider interface {
	Name() string
	PresentTXT(ctx context.Context, fqdn, value string) (cleanup func(context.Context), err error)
}

// ACMEClient abstracts automated certificate issuance/renewal (e.g., via golang.org/x/crypto/acme
// once a host connects an owned domain and real provider credentials).
type ACMEClient interface {
	RenewCertificate(ctx context.Context, hostname string, provider DNS01Provider, dnsToken string) (certChainPEM, privateKeyPEM string, err error)
}

// RenewalStatus reports expiry guidance and non-secret renewal diagnostics.
type RenewalStatus struct {
	AutomatedAvailable bool   `json:"automatedAvailable"`
	RenewalDue         bool   `json:"renewalDue"`
	LastAttemptAt      int64  `json:"lastAttemptAt,omitempty"`
	LastResult         string `json:"lastResult,omitempty"`
	LastError          string `json:"lastError,omitempty"`
	ManualSteps        string `json:"manualSteps"`
}

var ErrACMEUnavailable = errors.New("Automated ACME DNS-01 issuance is not connected to a live CA/provider account yet. Use manual DNS-01 issuance and import fullchain.pem + privkey.pem.")

func manualDNS01Steps(hostname string) string {
	if hostname == "" {
		return "Configure your domain first, issue a publicly trusted TLS certificate via DNS-01 (no port forwarding), then import fullchain.pem and privkey.pem."
	}
	return fmt.Sprintf("Create TXT record _acme-challenge.%s during online DNS-01 validation (no port 80/443 forwarding required), then import fullchain.pem and privkey.pem under Settings > Advanced > Secure Guest Access.", hostname)
}

// AttemptRenewal tries automated renewal through the configured ACMEClient + DNS01Provider.
// If renewal fails or internet/DNS is unavailable, the currently valid working certificate
// is ALWAYS retained intact (never wiped or overwritten).
func (m *Manager) AttemptRenewal(ctx context.Context) (Status, error) {
	m.mu.Lock()
	cfg := m.cfg
	sec := m.sec
	acmeClient := m.acmeClient
	dnsProvider := m.dnsProvider
	m.lastRenewalAttemptAt = m.now().UnixMilli()
	m.mu.Unlock()

	if cfg.Hostname == "" {
		m.setRenewalOutcome("skipped", ErrNotConfigured.Error())
		return m.Status(), ErrNotConfigured
	}
	if acmeClient == nil || dnsProvider == nil {
		m.setRenewalOutcome("manual-required", ErrACMEUnavailable.Error())
		return m.Status(), ErrACMEUnavailable
	}
	if sec.DNSToken == "" {
		err := errors.New("Save a least-privilege DNS API token before running automated renewal.")
		m.setRenewalOutcome("missing-token", err.Error())
		return m.Status(), err
	}
	rctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	certPEM, keyPEM, err := acmeClient.RenewCertificate(rctx, cfg.Hostname, dnsProvider, sec.DNSToken)
	if err != nil {
		// Retain existing working certificate and secrets untouched.
		m.setRenewalOutcome("failed", "Renewal failed; existing certificate retained: "+err.Error())
		return m.Status(), err
	}
	rep, _, verr := validateCertificate(cfg.Hostname, certPEM, keyPEM, m.now(), m.customRoots)
	if verr != nil || !rep.Trusted || !rep.HostnameMatches || rep.Expired || rep.NotYetValid {
		msg := rep.Error
		if msg == "" {
			msg = "Renewed certificate failed validation."
		}
		m.setRenewalOutcome("invalid", "Renewal rejected; existing certificate retained: "+msg)
		return m.Status(), errors.New(msg)
	}
	m.mu.Lock()
	nextSec := m.sec
	nextSec.CertChainPEM = certPEM
	nextSec.PrivateKeyPEM = keyPEM
	if serr := saveSecretsFile(m.dir, nextSec); serr != nil {
		m.lastRenewalResult = "failed"
		m.lastRenewalError = serr.Error()
		st := m.statusLocked()
		m.mu.Unlock()
		return st, serr
	}
	m.sec = nextSec
	m.lastRenewalResult = "renewed"
	m.lastRenewalError = ""
	m.refreshCertLocked()
	if m.cfg.Enabled {
		_ = m.startListenerLocked()
	}
	st := m.statusLocked()
	m.mu.Unlock()
	return st, nil
}

func (m *Manager) setRenewalOutcome(result, errMsg string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastRenewalResult = result
	m.lastRenewalError = errMsg
}
