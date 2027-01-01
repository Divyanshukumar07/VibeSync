package secure

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
)

const (
	shareableProfileKind = "vibesync-domain-profile"
	encryptedBackupKind  = "vibesync-secure-backup"

	// New backups always use Argon2id (OWASP-aligned memory-hard parameters).
	backupKDFArgon2id       = "argon2id"
	argon2Time              = 3
	argon2MemoryKiB         = 64 * 1024 // 64 MiB
	argon2Threads           = 4
	maxArgon2Time           = 10
	minArgon2MemoryKiB      = 8 * 1024
	maxArgon2MemoryKiB      = 128 * 1024 // Strict bound prevents attacker-controlled OOM on import
	maxArgon2Threads        = 8

	// Legacy PBKDF2 backups remain import-only for safe migration; never exported anew.
	backupKDFLegacyPBKDF2 = "pbkdf2-hmac-sha256"
	minLegacyIterations   = 100000
	maxLegacyIterations   = 2000000

	backupSaltBytes     = 16
	backupNonceBytes    = 12
	backupKeyBytes      = 32
	minPassphraseLen    = 12
	maxProfileJSONBytes = 16 * 1024
	maxBackupJSONBytes  = 128 * 1024
)

var (
	ErrWeakPassphrase   = errors.New("Use a passphrase of at least 12 characters.")
	ErrConsentRequired  = errors.New("Confirm backup disclosure before exporting secrets.")
	ErrBackupInvalid    = errors.New("Backup file is invalid, tampered, or uses an unsupported format.")
	ErrBackupPassphrase = errors.New("Wrong passphrase or tampered encrypted backup.")
)

// ShareableProfile exports ONLY non-secret domain metadata (never keys, tokens, or room credentials).
type ShareableProfile struct {
	Kind          string `json:"kind"`
	SchemaVersion int    `json:"schemaVersion"`
	Hostname      string `json:"hostname"`
	HTTPSPort     int    `json:"httpsPort"`
	ProviderMode  string `json:"providerMode"`
	DNSRecordNote string `json:"dnsRecordNote,omitempty"`
	ExportedAt    int64  `json:"exportedAt"`
	Disclosure    string `json:"disclosure"`
}

// EncryptedBackup wraps host-owned TLS/DNS configuration with Argon2id + AES-256-GCM.
// Legacy pbkdf2-hmac-sha256 backups remain readable during import for smooth migration.
// Zero room codes, tokens, or local movie paths are ever included.
type EncryptedBackup struct {
	Kind          string `json:"kind"`
	SchemaVersion int    `json:"schemaVersion"`
	KDF           string `json:"kdf"`
	// Argon2id parameters (new exports):
	Time      uint32 `json:"time,omitempty"`
	MemoryKiB uint32 `json:"memoryKiB,omitempty"`
	Threads   uint8  `json:"threads,omitempty"`
	// Legacy PBKDF2 parameter (import compatibility only):
	Iterations int    `json:"iterations,omitempty"`
	Salt       string `json:"salt"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
	ExportedAt int64  `json:"exportedAt"`
	Warning    string `json:"warning"`
}

type backupPayload struct {
	Config  Config  `json:"config"`
	Secrets Secrets `json:"secrets"`
}

// BackupPreview summarizes validated backup contents before explicit user overwrite confirmation.
type BackupPreview struct {
	Hostname       string `json:"hostname"`
	HTTPSPort      int    `json:"httpsPort"`
	ProviderMode   string `json:"providerMode"`
	HasCertificate bool   `json:"hasCertificate"`
	HasPrivateKey  bool   `json:"hasPrivateKey"`
	HasDNSToken    bool   `json:"hasDnsToken"`
	HasACMEAccount bool   `json:"hasAcmeAccount,omitempty"`
	SchemaVersion  int    `json:"schemaVersion"`
	InstallationID string `json:"installationId,omitempty"`
	KDF            string `json:"kdf"`
	LegacyKDF      bool   `json:"legacyKdf,omitempty"`
	Disclosure     string `json:"disclosure"`
}

func ExportShareableProfile(cfg Config) ShareableProfile {
	return ShareableProfile{
		Kind:          shareableProfileKind,
		SchemaVersion: SchemaVersion,
		Hostname:      cfg.Hostname,
		HTTPSPort:     cfg.HTTPSPort,
		ProviderMode:  cfg.ProviderMode,
		DNSRecordNote: cfg.DNSRecordNote,
		ExportedAt:    time.Now().UnixMilli(),
		Disclosure:    "Public non-secret domain profile only. Grants no DNS editing rights, TLS private key, room ownership, or host authorization.",
	}
}

func ParseShareableProfile(raw []byte) (ShareableProfile, error) {
	var p ShareableProfile
	if len(raw) == 0 || len(raw) > maxProfileJSONBytes {
		return p, errors.New("Profile file is empty or exceeds the 16 KiB limit.")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil || dec.Decode(new(any)) != io.EOF {
		return ShareableProfile{}, errors.New("Invalid shareable domain profile format.")
	}
	if p.Kind != shareableProfileKind || p.SchemaVersion != SchemaVersion {
		return ShareableProfile{}, errors.New("Unsupported domain profile type or version.")
	}
	if p.Hostname != "" {
		h, err := ValidateHostname(p.Hostname)
		if err != nil {
			return ShareableProfile{}, err
		}
		p.Hostname = h
	}
	if p.HTTPSPort == 0 {
		p.HTTPSPort = DefaultHTTPSPort
	}
	if err := validatePort(p.HTTPSPort); err != nil {
		return ShareableProfile{}, err
	}
	mode, err := validateProvider(p.ProviderMode)
	if err != nil {
		return ShareableProfile{}, err
	}
	p.ProviderMode = mode
	if len(p.DNSRecordNote) > maxNoteBytes {
		return ShareableProfile{}, errors.New("DNS record note exceeds maximum length.")
	}
	p.Disclosure = "Public non-secret domain profile only. Applying it does not import secrets or enable trusted HTTPS automatically."
	return p, nil
}

func argon2AAD(schemaVersion int, t, memKiB uint32, threads uint8) []byte {
	return []byte(fmt.Sprintf("%s|v%d|%s|t=%d|m=%d|p=%d", encryptedBackupKind, schemaVersion, backupKDFArgon2id, t, memKiB, threads))
}

func legacyPBKDF2AAD(schemaVersion int, iterations int) []byte {
	return []byte(fmt.Sprintf("%s|v%d|%s|%d", encryptedBackupKind, schemaVersion, backupKDFLegacyPBKDF2, iterations))
}

func ExportEncryptedBackup(cfg Config, sec Secrets, passphrase string, confirmed bool) (EncryptedBackup, error) {
	if !confirmed {
		return EncryptedBackup{}, ErrConsentRequired
	}
	if len(passphrase) < minPassphraseLen {
		return EncryptedBackup{}, ErrWeakPassphrase
	}
	var salt [backupSaltBytes]byte
	if _, err := rand.Read(salt[:]); err != nil {
		return EncryptedBackup{}, err
	}
	var nonce [backupNonceBytes]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return EncryptedBackup{}, err
	}
	key := argon2.IDKey([]byte(passphrase), salt[:], argon2Time, argon2MemoryKiB, argon2Threads, backupKeyBytes)
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return EncryptedBackup{}, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return EncryptedBackup{}, err
	}
	// Never include active room tokens, passwords, join codes, or local movie paths.
	payload, err := json.Marshal(backupPayload{
		Config: Config{
			SchemaVersion:    SchemaVersion,
			Enabled:          false, // Restore safely disabled until user explicitly verifies/enables.
			Hostname:         cfg.Hostname,
			HTTPSPort:        cfg.HTTPSPort,
			ProviderMode:     cfg.ProviderMode,
			CertSource:       cfg.CertSource,
			DNSRecordNote:    cfg.DNSRecordNote,
			CloudflareZoneID: cfg.CloudflareZoneID,
			ACMEEmail:        cfg.ACMEEmail,
			ACMEStaging:      cfg.ACMEStaging,
			ACMEAccountURL:   cfg.ACMEAccountURL,
			ACMECertURL:      cfg.ACMECertURL,
			LastRenewedAt:    cfg.LastRenewedAt,
			NextRenewalAt:    cfg.NextRenewalAt,
			InstallationID:   cfg.InstallationID,
		},
		Secrets: sec,
	})
	if err != nil {
		return EncryptedBackup{}, err
	}
	aad := argon2AAD(SchemaVersion, argon2Time, argon2MemoryKiB, argon2Threads)
	ct := gcm.Seal(nil, nonce[:], payload, aad)
	clear(payload)
	return EncryptedBackup{
		Kind:          encryptedBackupKind,
		SchemaVersion: SchemaVersion,
		KDF:           backupKDFArgon2id,
		Time:          argon2Time,
		MemoryKiB:     argon2MemoryKiB,
		Threads:       argon2Threads,
		Salt:          base64.StdEncoding.EncodeToString(salt[:]),
		Nonce:         base64.StdEncoding.EncodeToString(nonce[:]),
		Ciphertext:    base64.StdEncoding.EncodeToString(ct),
		ExportedAt:    time.Now().UnixMilli(),
		Warning:       "Sensitive Argon2id encrypted backup: may grant domain/certificate control. Store offline and never share with guests or upload automatically.",
	}, nil
}

func DecryptEncryptedBackup(raw []byte, passphrase string) (Config, Secrets, BackupPreview, error) {
	if len(raw) == 0 || len(raw) > maxBackupJSONBytes {
		return Config{}, Secrets{}, BackupPreview{}, ErrBackupInvalid
	}
	var env EncryptedBackup
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&env); err != nil || dec.Decode(new(any)) != io.EOF {
		return Config{}, Secrets{}, BackupPreview{}, ErrBackupInvalid
	}
	if env.Kind != encryptedBackupKind || env.SchemaVersion != SchemaVersion {
		return Config{}, Secrets{}, BackupPreview{}, ErrBackupInvalid
	}
	salt, err := base64.StdEncoding.DecodeString(env.Salt)
	if err != nil || len(salt) != backupSaltBytes {
		return Config{}, Secrets{}, BackupPreview{}, ErrBackupInvalid
	}
	nonce, err := base64.StdEncoding.DecodeString(env.Nonce)
	if err != nil || len(nonce) != backupNonceBytes {
		return Config{}, Secrets{}, BackupPreview{}, ErrBackupInvalid
	}
	ct, err := base64.StdEncoding.DecodeString(env.Ciphertext)
	if err != nil || len(ct) < 16 {
		return Config{}, Secrets{}, BackupPreview{}, ErrBackupInvalid
	}
	if len(passphrase) == 0 {
		return Config{}, Secrets{}, BackupPreview{}, ErrBackupPassphrase
	}

	var key []byte
	var aad []byte
	legacyKDF := false
	switch env.KDF {
	case backupKDFArgon2id:
		if env.Time < 1 || env.Time > maxArgon2Time ||
			env.MemoryKiB < minArgon2MemoryKiB || env.MemoryKiB > maxArgon2MemoryKiB ||
			env.Threads < 1 || env.Threads > maxArgon2Threads ||
			env.Iterations != 0 {
			return Config{}, Secrets{}, BackupPreview{}, ErrBackupInvalid
		}
		key = argon2.IDKey([]byte(passphrase), salt, env.Time, env.MemoryKiB, env.Threads, backupKeyBytes)
		aad = argon2AAD(env.SchemaVersion, env.Time, env.MemoryKiB, env.Threads)
	case backupKDFLegacyPBKDF2:
		if env.Iterations < minLegacyIterations || env.Iterations > maxLegacyIterations ||
			env.Time != 0 || env.MemoryKiB != 0 || env.Threads != 0 {
			return Config{}, Secrets{}, BackupPreview{}, ErrBackupInvalid
		}
		key, err = pbkdf2.Key(sha256.New, passphrase, salt, env.Iterations, backupKeyBytes)
		if err != nil {
			return Config{}, Secrets{}, BackupPreview{}, ErrBackupInvalid
		}
		aad = legacyPBKDF2AAD(env.SchemaVersion, env.Iterations)
		legacyKDF = true
	default:
		return Config{}, Secrets{}, BackupPreview{}, ErrBackupInvalid
	}
	defer clear(key)

	block, err := aes.NewCipher(key)
	if err != nil {
		return Config{}, Secrets{}, BackupPreview{}, ErrBackupInvalid
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return Config{}, Secrets{}, BackupPreview{}, ErrBackupInvalid
	}
	plain, err := gcm.Open(nil, nonce, ct, aad)
	if err != nil {
		return Config{}, Secrets{}, BackupPreview{}, ErrBackupPassphrase
	}
	defer clear(plain)

	var payload backupPayload
	pdec := json.NewDecoder(bytes.NewReader(plain))
	pdec.DisallowUnknownFields()
	if err := pdec.Decode(&payload); err != nil || pdec.Decode(new(any)) != io.EOF {
		return Config{}, Secrets{}, BackupPreview{}, ErrBackupInvalid
	}
	if payload.Config.SchemaVersion != SchemaVersion {
		return Config{}, Secrets{}, BackupPreview{}, ErrBackupInvalid
	}
	if payload.Config.Hostname != "" {
		h, herr := ValidateHostname(payload.Config.Hostname)
		if herr != nil {
			return Config{}, Secrets{}, BackupPreview{}, herr
		}
		payload.Config.Hostname = h
	}
	if payload.Config.HTTPSPort == 0 {
		payload.Config.HTTPSPort = DefaultHTTPSPort
	}
	if err := validatePort(payload.Config.HTTPSPort); err != nil {
		return Config{}, Secrets{}, BackupPreview{}, err
	}
	mode, err := validateProvider(payload.Config.ProviderMode)
	if err != nil {
		return Config{}, Secrets{}, BackupPreview{}, err
	}
	payload.Config.ProviderMode = mode
	if len(payload.Secrets.CertChainPEM) > maxCertPEMBytes || len(payload.Secrets.PrivateKeyPEM) > maxKeyPEMBytes || len(payload.Secrets.DNSToken) > maxDNSTokenBytes || len(payload.Secrets.ACMEAccountKeyPEM) > maxKeyPEMBytes {
		return Config{}, Secrets{}, BackupPreview{}, ErrBackupInvalid
	}
	if !isValidPEMInput(payload.Secrets.CertChainPEM) || !isValidPEMInput(payload.Secrets.PrivateKeyPEM) || !isValidPEMInput(payload.Secrets.ACMEAccountKeyPEM) {
		return Config{}, Secrets{}, BackupPreview{}, ErrBackupInvalid
	}
	if payload.Config.CloudflareZoneID != "" {
		z, zerr := ValidateZoneID(payload.Config.CloudflareZoneID)
		if zerr != nil {
			return Config{}, Secrets{}, BackupPreview{}, zerr
		}
		payload.Config.CloudflareZoneID = z
	}
	if payload.Config.ACMEEmail != "" {
		em, eerr := ValidateEmail(payload.Config.ACMEEmail)
		if eerr != nil {
			return Config{}, Secrets{}, BackupPreview{}, eerr
		}
		payload.Config.ACMEEmail = em
	}
	payload.Config.Enabled = false // Never silently auto-enable restored secrets without user action.
	disclosure := "Restoring replaces saved domain configuration and secrets on this host only. HTTPS remains disabled until you verify and enable it."
	if legacyKDF {
		disclosure += " Imported from legacy PBKDF2 format — re-export a fresh Argon2id backup after restoring."
	}
	preview := BackupPreview{
		Hostname:       payload.Config.Hostname,
		HTTPSPort:      payload.Config.HTTPSPort,
		ProviderMode:   payload.Config.ProviderMode,
		HasCertificate: strings.TrimSpace(payload.Secrets.CertChainPEM) != "",
		HasPrivateKey:  strings.TrimSpace(payload.Secrets.PrivateKeyPEM) != "",
		HasDNSToken:    strings.TrimSpace(payload.Secrets.DNSToken) != "",
		HasACMEAccount: strings.TrimSpace(payload.Secrets.ACMEAccountKeyPEM) != "",
		SchemaVersion:  payload.Config.SchemaVersion,
		InstallationID: payload.Config.InstallationID,
		KDF:            env.KDF,
		LegacyKDF:      legacyKDF,
		Disclosure:     disclosure,
	}
	return payload.Config, payload.Secrets, preview, nil
}
