package secure

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-acme/lego/v5/acme"
	"github.com/go-acme/lego/v5/certcrypto"
	"github.com/go-acme/lego/v5/certificate"
	"github.com/go-acme/lego/v5/challenge"
	"github.com/go-acme/lego/v5/challenge/dns01"
	"github.com/go-acme/lego/v5/lego"
	"github.com/go-acme/lego/v5/registration"
)

const (
	StageIdle             = "idle"
	StageVerifyingCF      = "verifying-cloudflare"
	StageCreatingDNS      = "creating-challenge"
	StageWaitingProp      = "waiting-propagation"
	StageRequestingCert   = "requesting-certificate"
	StageValidatingCert   = "validating-certificate"
	StageEnablingHTTPS    = "enabling-https"
	StageDone             = "done"
	StageFailed           = "failed"
)

// ACMEIssueRequest carries inputs for embedded lego/v5 certificate issuance or renewal.
type ACMEIssueRequest struct {
	Hostname          string
	Email             string
	Staging           bool
	AccountKeyPEM     string
	AccountURL        string
	ExistingCertPEM   string
	ExistingKeyPEM    string
	ExistingCertURL   string
	Provider          challenge.Provider
	RedactToken       string
	OnProgress        func(stage, message string)
}

// ACMEIssueResult returns PEM material + persistent ACME account/cert URLs (never logged).
type ACMEIssueResult struct {
	CertChainPEM  string
	PrivateKeyPEM string
	AccountKeyPEM string
	AccountURL    string
	CertURL       string
	Renewed       bool
}

// ACMEIssuer issues and renews certificates via an embedded ACME library.
type ACMEIssuer interface {
	IssueOrRenew(ctx context.Context, req ACMEIssueRequest) (ACMEIssueResult, error)
}

// LegoOptions configures the embedded github.com/go-acme/lego/v5 adapter.
type LegoOptions struct {
	DirectoryURL        string // Optional override (defaults to Let's Encrypt Prod/Staging by req.Staging).
	HTTPClient          *http.Client
	DNSOptions          []dns01.ChallengeOption
	PropagationTimeout  time.Duration
}

// LegoACMEAdapter integrates github.com/go-acme/lego/v5 directly in-process (no CLI subprocess).
type LegoACMEAdapter struct {
	dirURL             string
	httpClient         *http.Client
	dnsOptions         []dns01.ChallengeOption
	propagationTimeout time.Duration
}

// NewLegoACMEAdapter constructs the production/staging Let's Encrypt adapter.
func NewLegoACMEAdapter(opts LegoOptions) *LegoACMEAdapter {
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &LegoACMEAdapter{
		dirURL:             strings.TrimSpace(opts.DirectoryURL),
		httpClient:         client,
		dnsOptions:         append([]dns01.ChallengeOption(nil), opts.DNSOptions...),
		propagationTimeout: opts.PropagationTimeout,
	}
}

type legoUser struct {
	email string
	reg   *acme.ExtendedAccount
	key   crypto.Signer
}

func (u *legoUser) GetEmail() string                    { return u.email }
func (u *legoUser) GetRegistration() *acme.ExtendedAccount { return u.reg }
func (u *legoUser) GetPrivateKey() crypto.Signer        { return u.key }

func loadOrGenerateAccountKey(existingPEM string) (crypto.Signer, string, error) {
	if strings.TrimSpace(existingPEM) != "" {
		block, _ := pem.Decode([]byte(existingPEM))
		if block == nil {
			return nil, "", errors.New("Saved ACME account key is corrupted.")
		}
		if k, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
			return k, strings.TrimSpace(existingPEM) + "\n", nil
		}
		if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
			if signer, ok := k.(crypto.Signer); ok {
				return signer, strings.TrimSpace(existingPEM) + "\n", nil
			}
		}
		return nil, "", errors.New("Saved ACME account key format is unsupported.")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, "", err
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, "", err
	}
	outPEM := string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}))
	return key, outPEM, nil
}

// IssueOrRenew registers/reuses a persistent ACME account and obtains or renews a certificate
// using the supplied DNS-01 challenge provider (never invokes an external CLI).
func (a *LegoACMEAdapter) IssueOrRenew(ctx context.Context, req ACMEIssueRequest) (ACMEIssueResult, error) {
	cleanHost, err := ValidateHostname(req.Hostname)
	if err != nil {
		return ACMEIssueResult{}, err
	}
	cleanEmail, err := ValidateEmail(req.Email)
	if err != nil {
		return ACMEIssueResult{}, err
	}
	if req.Provider == nil {
		return ACMEIssueResult{}, errors.New("DNS-01 challenge provider is required.")
	}
	report := func(stage, msg string) {
		if req.OnProgress != nil {
			req.OnProgress(stage, msg)
		}
	}

	acctKey, acctKeyPEM, err := loadOrGenerateAccountKey(req.AccountKeyPEM)
	if err != nil {
		return ACMEIssueResult{}, err
	}
	user := &legoUser{email: cleanEmail, key: acctKey}
	if strings.TrimSpace(req.AccountURL) != "" {
		user.reg = &acme.ExtendedAccount{Location: strings.TrimSpace(req.AccountURL)}
	}

	dirURL := a.dirURL
	if dirURL == "" {
		if req.Staging {
			dirURL = lego.DirectoryURLLetsEncryptStaging
		} else {
			dirURL = lego.DirectoryURLLetsEncrypt
		}
	}

	cfg := lego.NewConfig(user)
	cfg.CADirURL = dirURL
	cfg.HTTPClient = a.httpClient
	cfg.UserAgent = "VibeSync/1.0"

	client, err := lego.NewClient(cfg)
	if err != nil {
		return ACMEIssueResult{}, redactSecrets(err.Error(), req.RedactToken, acctKeyPEM)
	}

	dnsOpts := append([]dns01.ChallengeOption(nil), a.dnsOptions...)
	dnsOpts = append(dnsOpts, dns01.WrapPreCheck(func(c context.Context, domain, fqdn, value string, check dns01.PreCheckFunc) (bool, error) {
		report(StageWaitingProp, "Waiting for DNS propagation…")
		return check(c, fqdn, value)
	}))
	if err := client.Challenge.SetDNS01Provider(req.Provider, dnsOpts...); err != nil {
		return ACMEIssueResult{}, redactSecrets(err.Error(), req.RedactToken, acctKeyPEM)
	}

	// Register account once (or resolve existing account URI from persisted key).
	if user.reg == nil {
		reg, rerr := client.Registration.Register(ctx, registration.RegisterOptions{TermsOfServiceAgreed: true})
		if rerr != nil {
			// If account already exists for this key, resolve it cleanly.
			resolved, resErr := client.Registration.ResolveAccountByKey(ctx)
			if resErr != nil {
				return ACMEIssueResult{}, redactSecrets("ACME account registration failed: "+rerr.Error(), req.RedactToken, acctKeyPEM)
			}
			user.reg = resolved
		} else {
			user.reg = reg
		}
	}

	report(StageCreatingDNS, "Creating DNS challenge…")
	var res *certificate.Resource
	renewed := false
	if strings.TrimSpace(req.ExistingCertPEM) != "" && strings.TrimSpace(req.ExistingCertURL) != "" {
		report(StageRequestingCert, "Requesting certificate renewal…")
		existing := certificate.Resource{
			Domains:     []string{cleanHost},
			Certificate: []byte(req.ExistingCertPEM),
			PrivateKey:  []byte(req.ExistingKeyPEM),
			CertURL:     strings.TrimSpace(req.ExistingCertURL),
			KeyType:     certcrypto.EC256,
		}
		renewedRes, rerr := client.Certificate.Renew(ctx, existing, &certificate.RenewOptions{
			Bundle:  true,
			KeyType: certcrypto.EC256,
		})
		if rerr == nil && renewedRes != nil && len(renewedRes.Certificate) > 0 {
			res = renewedRes
			renewed = true
		} else if isCFAuthOrPermissionError(rerr) || errors.Is(rerr, ErrCFRateLimited) || errors.Is(rerr, ErrCFUnavailable) || errors.Is(rerr, ErrCFZoneNotFound) || ctx.Err() != nil {
			return ACMEIssueResult{}, redactSecrets(rerr.Error(), req.RedactToken, acctKeyPEM)
		}
	}
	if res == nil {
		report(StageRequestingCert, "Requesting certificate…")
		obtained, oerr := client.Certificate.Obtain(ctx, certificate.ObtainRequest{
			Domains: []string{cleanHost},
			Bundle:  true,
			KeyType: certcrypto.EC256,
		})
		if oerr != nil {
			return ACMEIssueResult{}, redactSecrets("Certificate issuance failed: "+oerr.Error(), req.RedactToken, acctKeyPEM)
		}
		res = obtained
	}
	acctURL := ""
	if user.reg != nil {
		acctURL = user.reg.Location
	}
	return ACMEIssueResult{
		CertChainPEM:  string(res.Certificate),
		PrivateKeyPEM: string(res.PrivateKey),
		AccountKeyPEM: acctKeyPEM,
		AccountURL:    acctURL,
		CertURL:       res.CertURL,
		Renewed:       renewed,
	}, nil
}
