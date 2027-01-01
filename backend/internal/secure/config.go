// Package secure manages optional host-owned HTTPS/WSS configuration,
// OS-protected TLS/DNS secrets, certificate validation, and encrypted backups.
// Offline LAN HTTP remains the default with zero domain or account requirements.
package secure

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	SchemaVersion    = 1
	DefaultHTTPSPort = 8443

	ProviderManual           = "manual"
	ProviderDNS01Cloudflare  = "dns01-cloudflare"
	DNSSyncModeDiagnostics   = "diagnostics-only"
	DNSSyncModePrivateLAN    = "cloudflare-private-lan"
	CertSourceImportedPEM    = "imported-pem"
	CertSourceACMEDNS01      = "acme-dns01"
	maxConfigFileBytes       = 16 * 1024
	maxSecretFileBytes       = 128 * 1024
	maxCertPEMBytes          = 64 * 1024
	maxKeyPEMBytes           = 16 * 1024
	maxDNSTokenBytes         = 2048
	maxNoteBytes             = 240
	maxHostnameLength        = 253
)

var (
	ErrInvalidHostname = errors.New("Enter a valid domain or subdomain (for example, watch.example.com), without http://, port, path, or wildcard.")
	ErrInvalidPort     = errors.New("HTTPS port must be between 1024 and 65535.")
	ErrInvalidProvider = errors.New("Choose Manual certificate or DNS-01 provider configuration.")
	ErrInvalidZoneID   = errors.New("Enter a valid 32-character Cloudflare Zone ID (hexadecimal letters and digits).")
	ErrInvalidEmail    = errors.New("Enter a valid contact email address or leave it blank.")
	ErrNotConfigured   = errors.New("Secure HTTPS is not configured yet. Open Settings > Advanced > Secure Guest Access.")
	ErrNotReady        = errors.New("Secure HTTPS is not ready or trusted yet. Check certificate and hostname status in Settings.")
)

// Config stores non-secret domain preferences on the host installation only.
// No room passwords, join codes, reconnect tokens, private keys, or DNS API tokens live here.
type Config struct {
	SchemaVersion    int    `json:"schemaVersion"`
	Enabled          bool   `json:"enabled"`
	Hostname         string `json:"hostname"`
	HTTPSPort        int    `json:"httpsPort"`
	ProviderMode     string `json:"providerMode"`
	CertSource       string `json:"certSource"`
	DNSRecordNote    string `json:"dnsRecordNote,omitempty"`
	DNSSyncMode      string `json:"dnsSyncMode,omitempty"`
	CloudflareZoneID string `json:"cloudflareZoneId,omitempty"`
	ACMEEmail        string `json:"acmeEmail,omitempty"`
	ACMEStaging      bool   `json:"acmeStaging,omitempty"`
	ACMEAccountURL   string `json:"acmeAccountUrl,omitempty"`
	ACMECertURL      string `json:"acmeCertUrl,omitempty"`
	LastRenewedAt    int64  `json:"lastRenewedAt,omitempty"`
	NextRenewalAt    int64  `json:"nextRenewalAt,omitempty"`
	InstallationID   string `json:"installationId"`
	LastUpdatedAt    int64  `json:"lastUpdatedAt"`
}

// Secrets is stored exclusively inside OS-protected secrets.bin (DPAPI on Windows).
// It is never serialized into ordinary config JSON, status replies, or logs.
type Secrets struct {
	CertChainPEM      string `json:"certChainPem,omitempty"`
	PrivateKeyPEM     string `json:"privateKeyPem,omitempty"`
	DNSToken          string `json:"dnsToken,omitempty"`
	ACMEAccountKeyPEM string `json:"acmeAccountKeyPem,omitempty"`
}

// DefaultDir returns the per-user Windows/OS configuration directory for Secure Guest Access.
func DefaultDir() string {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		if cache, cerr := os.UserCacheDir(); cerr == nil && cache != "" {
			base = cache
		} else {
			return ""
		}
	}
	return filepath.Join(base, "VibeSync", "secure")
}

func newInstallationID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func defaultConfig() Config {
	return Config{
		SchemaVersion:  SchemaVersion,
		Enabled:        false,
		Hostname:       "",
		HTTPSPort:      DefaultHTTPSPort,
		ProviderMode:   ProviderManual,
		CertSource:     CertSourceImportedPEM,
		InstallationID: newInstallationID(),
	}
}

// ValidateHostname enforces an exact lowercase FQDN suitable for a user-owned
// publicly trusted TLS certificate (rejecting IP literals, wildcards, schemes,
// ports, localhost, and .local multicast names).
func ValidateHostname(raw string) (string, error) {
	host := strings.ToLower(strings.TrimSpace(raw))
	host = strings.TrimSuffix(host, ".")
	if host == "" {
		return "", ErrInvalidHostname
	}
	if len(host) > maxHostnameLength || strings.ContainsAny(host, " \t\r\n/:?#@\\*") {
		return "", ErrInvalidHostname
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return "", ErrInvalidHostname
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || !strings.Contains(host, ".") {
		return "", ErrInvalidHostname
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return "", ErrInvalidHostname
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return "", ErrInvalidHostname
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
				return "", ErrInvalidHostname
			}
		}
	}
	// TLD cannot be purely numeric.
	tld := labels[len(labels)-1]
	allDigits := true
	for i := 0; i < len(tld); i++ {
		if tld[i] < '0' || tld[i] > '9' {
			allDigits = false
			break
		}
	}
	if allDigits || len(tld) < 2 {
		return "", ErrInvalidHostname
	}
	return host, nil
}

func validatePort(port int) error {
	if port < 1024 || port > 65535 {
		return ErrInvalidPort
	}
	return nil
}

func validateProvider(mode string) (string, error) {
	switch mode {
	case "", ProviderManual:
		return ProviderManual, nil
	case ProviderDNS01Cloudflare:
		return ProviderDNS01Cloudflare, nil
	default:
		return "", ErrInvalidProvider
	}
}

// ValidateZoneID enforces Cloudflare's 32-character lowercase hexadecimal Zone ID format.
func ValidateZoneID(raw string) (string, error) {
	z := strings.ToLower(strings.TrimSpace(raw))
	if len(z) != 32 {
		return "", ErrInvalidZoneID
	}
	for i := 0; i < len(z); i++ {
		c := z[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return "", ErrInvalidZoneID
		}
	}
	return z, nil
}

// ValidateEmail accepts an empty optional email or a simple bounded email address.
func ValidateEmail(raw string) (string, error) {
	email := strings.TrimSpace(raw)
	if email == "" {
		return "", nil
	}
	if len(email) > 254 || strings.ContainsAny(email, " \t\r\n<>\"'\\") {
		return "", ErrInvalidEmail
	}
	at := strings.IndexByte(email, '@')
	if at <= 0 || at != strings.LastIndexByte(email, '@') || at == len(email)-1 {
		return "", ErrInvalidEmail
	}
	domain := email[at+1:]
	if !strings.Contains(domain, ".") || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return "", ErrInvalidEmail
	}
	return email, nil
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func loadConfigFile(dir string) (Config, error) {
	cfg := defaultConfig()
	if dir == "" {
		return cfg, nil
	}
	path := filepath.Join(dir, "config.json")
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if info.Size() > maxConfigFileBytes {
		return cfg, errors.New("Saved Secure Guest Access config is too large.")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	var parsed Config
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&parsed); err != nil {
		return cfg, fmt.Errorf("parse saved Secure Guest Access config: %w", err)
	}
	if parsed.SchemaVersion != SchemaVersion {
		return cfg, fmt.Errorf("unsupported config schema version %d", parsed.SchemaVersion)
	}
	if parsed.HTTPSPort == 0 {
		parsed.HTTPSPort = DefaultHTTPSPort
	}
	if err := validatePort(parsed.HTTPSPort); err != nil {
		return cfg, err
	}
	if parsed.Hostname != "" {
		h, err := ValidateHostname(parsed.Hostname)
		if err != nil {
			return cfg, err
		}
		parsed.Hostname = h
	}
	p, err := validateProvider(parsed.ProviderMode)
	if err != nil {
		return cfg, err
	}
	parsed.ProviderMode = p
	if parsed.CertSource == "" {
		parsed.CertSource = CertSourceImportedPEM
	}
	if parsed.InstallationID == "" {
		parsed.InstallationID = newInstallationID()
	}
	if len(parsed.DNSRecordNote) > maxNoteBytes {
		parsed.DNSRecordNote = parsed.DNSRecordNote[:maxNoteBytes]
	}
	if parsed.CloudflareZoneID != "" {
		z, zerr := ValidateZoneID(parsed.CloudflareZoneID)
		if zerr != nil {
			return cfg, zerr
		}
		parsed.CloudflareZoneID = z
	}
	if parsed.ACMEEmail != "" {
		e, eerr := ValidateEmail(parsed.ACMEEmail)
		if eerr != nil {
			return cfg, eerr
		}
		parsed.ACMEEmail = e
	}
	return parsed, nil
}

func saveConfigFile(dir string, cfg Config) error {
	if dir == "" {
		return errors.New("Configuration directory unavailable.")
	}
	cfg.SchemaVersion = SchemaVersion
	if cfg.InstallationID == "" {
		cfg.InstallationID = newInstallationID()
	}
	cfg.LastUpdatedAt = time.Now().UnixMilli()
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(dir, "config.json"), raw, 0600)
}

func loadSecretsFile(dir string) (Secrets, error) {
	var sec Secrets
	if dir == "" {
		return sec, nil
	}
	path := filepath.Join(dir, "secrets.bin")
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return sec, nil
	}
	if err != nil {
		return sec, err
	}
	if info.Size() > maxSecretFileBytes {
		return sec, errors.New("Saved secrets file exceeds safe limit.")
	}
	cipher, err := os.ReadFile(path)
	if err != nil {
		return sec, err
	}
	plain, err := unprotectBytes(cipher)
	if err != nil {
		return sec, err
	}
	dec := json.NewDecoder(strings.NewReader(string(plain)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&sec); err != nil {
		return Secrets{}, errors.New("Saved Secure Guest Access secrets are unreadable.")
	}
	return sec, nil
}

func saveSecretsFile(dir string, sec Secrets) error {
	if dir == "" {
		return errors.New("Configuration directory unavailable.")
	}
	path := filepath.Join(dir, "secrets.bin")
	if sec.CertChainPEM == "" && sec.PrivateKeyPEM == "" && sec.DNSToken == "" && sec.ACMEAccountKeyPEM == "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	plain, err := json.Marshal(sec)
	if err != nil {
		return err
	}
	cipher, err := protectBytes(plain)
	if err != nil {
		return err
	}
	return atomicWriteFile(path, cipher, 0600)
}
