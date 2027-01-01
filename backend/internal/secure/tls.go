package secure

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"math"
	"strings"
	"time"
)

const expiryWarningDays = 14

// CertReport describes certificate validity without exposing private key material.
type CertReport struct {
	Present         bool     `json:"present"`
	KeyMatches      bool     `json:"keyMatches"`
	HostnameMatches bool     `json:"hostnameMatches"`
	SelfSigned      bool     `json:"selfSigned"`
	Trusted         bool     `json:"trusted"`
	Expired         bool     `json:"expired"`
	NotYetValid     bool     `json:"notYetValid"`
	ExpiringSoon    bool     `json:"expiringSoon"`
	DaysUntilExpiry int      `json:"daysUntilExpiry"`
	Subject         string   `json:"subject,omitempty"`
	Issuer          string   `json:"issuer,omitempty"`
	DNSNames        []string `json:"dnsNames,omitempty"`
	NotBefore       int64    `json:"notBefore,omitempty"`
	NotAfter        int64    `json:"notAfter,omitempty"`
	Error           string   `json:"error,omitempty"`
}

func validateCertificate(hostname, certChainPEM, privateKeyPEM string, now time.Time, customRoots *x509.CertPool) (CertReport, tls.Certificate, error) {
	report := CertReport{}
	if strings.TrimSpace(certChainPEM) == "" && strings.TrimSpace(privateKeyPEM) == "" {
		report.Error = "No TLS certificate imported yet."
		return report, tls.Certificate{}, errors.New(report.Error)
	}
	if strings.TrimSpace(certChainPEM) == "" || strings.TrimSpace(privateKeyPEM) == "" {
		report.Error = "Both certificate chain (PEM) and private key (PEM) are required."
		return report, tls.Certificate{}, errors.New(report.Error)
	}
	if len(certChainPEM) > maxCertPEMBytes || len(privateKeyPEM) > maxKeyPEMBytes {
		report.Error = "Certificate or key exceeds safe size limits."
		return report, tls.Certificate{}, errors.New(report.Error)
	}
	pair, err := tls.X509KeyPair([]byte(certChainPEM), []byte(privateKeyPEM))
	if err != nil {
		report.Error = "Certificate and private key do not match or are malformed PEM."
		return report, tls.Certificate{}, errors.New(report.Error)
	}
	if len(pair.Certificate) == 0 {
		report.Error = "Certificate chain contains no X.509 certificate."
		return report, tls.Certificate{}, errors.New(report.Error)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		report.Error = "Leaf certificate could not be parsed."
		return report, tls.Certificate{}, errors.New(report.Error)
	}
	pair.Leaf = leaf

	report.Present = true
	report.KeyMatches = true
	report.Subject = leaf.Subject.CommonName
	report.Issuer = leaf.Issuer.CommonName
	report.DNSNames = append([]string(nil), leaf.DNSNames...)
	report.NotBefore = leaf.NotBefore.UnixMilli()
	report.NotAfter = leaf.NotAfter.UnixMilli()

	// Build intermediates from remaining chain blocks.
	intermediates := x509.NewCertPool()
	for _, der := range pair.Certificate[1:] {
		if ic, perr := x509.ParseCertificate(der); perr == nil {
			intermediates.AddCert(ic)
		}
	}
	// Detect self-signed leaf certificate even if KeyUsageCertSign is omitted.
	if len(pair.Certificate) == 1 && (leaf.CheckSignatureFrom(leaf) == nil || (bytes.Equal(leaf.RawIssuer, leaf.RawSubject) && leaf.CheckSignature(leaf.SignatureAlgorithm, leaf.RawTBSCertificate, leaf.Signature) == nil)) {
		report.SelfSigned = true
	}

	if now.Before(leaf.NotBefore) {
		report.NotYetValid = true
	}
	if now.After(leaf.NotAfter) {
		report.Expired = true
	}
	remaining := leaf.NotAfter.Sub(now)
	report.DaysUntilExpiry = int(math.Floor(remaining.Hours() / 24))
	report.ExpiringSoon = !report.Expired && report.DaysUntilExpiry <= expiryWarningDays

	if hostname != "" {
		if err := leaf.VerifyHostname(hostname); err == nil {
			report.HostnameMatches = true
		} else {
			report.Error = "Certificate does not match hostname " + hostname + "."
		}
	}

	if report.Expired {
		report.Error = "Certificate has expired. Renew and re-import it to restore trusted HTTPS."
	} else if report.NotYetValid {
		report.Error = "Certificate is not valid yet. Check system clock and certificate dates."
	}

	verifyOpts := x509.VerifyOptions{
		CurrentTime:   now,
		Intermediates: intermediates,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		Roots:         customRoots, // nil means OS system trust store (default for production)
	}
	if hostname != "" {
		verifyOpts.DNSName = hostname
	}
	if _, err := leaf.Verify(verifyOpts); err == nil && (hostname == "" || report.HostnameMatches) && !report.Expired && !report.NotYetValid {
		report.Trusted = true
		// Even if a self-signed cert happened to be pinned in an isolated test pool, keep SelfSigned honest.
	} else if report.Error == "" {
		if report.SelfSigned {
			report.Error = "Self-signed certificate is not trusted by browsers. Use a publicly trusted certificate for your domain."
		} else {
			report.Error = "Certificate chain is not trusted by this system's root certificates."
		}
	}
	return report, pair, nil
}

// ValidatePEMBlockQuick ensures uploaded data resembles PEM blocks before accepting it.
func isValidPEMInput(raw string) bool {
	if strings.TrimSpace(raw) == "" {
		return true
	}
	block, _ := pem.Decode([]byte(raw))
	return block != nil
}
