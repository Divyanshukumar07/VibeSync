// Package updater implements Phase U1 (SRS v2.7.3 FR-221..235) of the Windows
// signed GitHub release checker and future LAN Update Mesh foundation.
//
// In Phase U1, real installer execution and mandatory room version blocking are
// intentionally disabled behind explicit interfaces until Phase U2/U3 packaging,
// recovery, and multi-device verification are complete.
package updater

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"vibesync/internal/version"
)

const (
	PolicySchemaVersion = 1
	ExpectedPublisher   = "VibeSync"
	PolicyAssetName     = "vibesync-release-policy.json"
	DefaultGitHubOwner  = "Divyanshukumar07"
	DefaultGitHubRepo   = "VibeSync"
	DefaultGitHubAPI    = "https://api.github.com"
	MaxPolicyBytes      = 1 << 20 // 1 MiB cap for policy and API JSON bodies
)

var (
	ErrNoTrustAnchor      = errors.New("release signing key not configured for this build")
	ErrUnknownKey         = errors.New("unknown publisher signing key ID")
	ErrInvalidSignature   = errors.New("invalid publisher policy signature")
	ErrInvalidPolicy      = errors.New("invalid release policy metadata")
	ErrExpiredPolicy      = errors.New("release policy has expired")
	ErrRollbackSequence   = errors.New("release policy sequence is older than verified local state")
	ErrConflictingPolicy  = errors.New("conflicting release policy for same sequence number")
	ErrDigestMismatch     = errors.New("update package SHA-256 digest mismatch")
	ErrSizeMismatch       = errors.New("update package size mismatch")
	ErrUntrustedAssetURL  = errors.New("update package URL is not an allowed GitHub HTTPS release asset")
	ErrUntrustedPeerClaim = errors.New("peer version claim lacks valid signed publisher authorization")
	ErrInstallDisabled    = errors.New("automatic installer execution is disabled in Phase 1")
	ErrNoReleases         = errors.New("no published GitHub releases found")
	ErrUnsafePath         = errors.New("unsafe update cache path")
	ErrActiveRoom         = errors.New("an active room or movie is running; install after the movie or confirm shutdown")
	ErrNotStaged          = errors.New("no verified update installer is staged for installation")
	ErrLowDiskSpace       = errors.New("insufficient free disk space to safely download and install update")
	ErrHelperMissing      = errors.New("internal updater helper binary not found")
	ErrPolicyNotFresh     = errors.New("a fresh verified signed policy is required before downloading an update")
	ErrDownloadCancelled  = errors.New("update download cancelled")
)

// StageState reports the lifecycle of the verified Windows installer download.
type StageState string

const (
	StageNone        StageState = "none"
	StageDownloading StageState = "downloading"
	StageVerifying   StageState = "verifying"
	StageStaged      StageState = "staged"
	StageInstalling  StageState = "installing"
	StageFailed      StageState = "failed"
	StageCancelled   StageState = "cancelled"
)

// InstallResult is written by vibesync-updater.exe after an install attempt.
type InstallResult struct {
	OK               bool   `json:"ok"`
	ExpectedVersion  string `json:"expectedVersion,omitempty"`
	InstalledVersion string `json:"installedVersion,omitempty"`
	VerifiedHealth   bool   `json:"verifiedHealth,omitempty"`
	Cancelled        bool   `json:"cancelled,omitempty"`
	ExitCode         int    `json:"exitCode,omitempty"`
	Error            string `json:"error,omitempty"`
	Timestamp        string `json:"timestamp,omitempty"`
}

// HandoffSpec is written for the detached vibesync-updater.exe helper process.
// Every path and cryptographic expectation is re-verified inside the helper.
type HandoffSpec struct {
	ParentPID           int    `json:"parentPid"`
	InstallerPath       string `json:"installerPath"`
	StagedDir           string `json:"stagedDir"`
	ExpectedSHA256      string `json:"expectedSha256"`
	ExpectedSizeBytes   int64  `json:"expectedSizeBytes"`
	ExpectedVersion     string `json:"expectedVersion"`
	ExpectedProtocol    string `json:"expectedProtocol,omitempty"`
	InstallDir          string `json:"installDir"`
	AppExeName          string `json:"appExeName"`
	ResultPath          string `json:"resultPath"`
	LogPath             string `json:"logPath,omitempty"`
	RequireAuthenticode bool   `json:"requireAuthenticode,omitempty"`
	RetainStaged        bool   `json:"retainStaged,omitempty"`
	NoRestart           bool   `json:"noRestart,omitempty"`
	SkipShortcuts       bool   `json:"skipShortcuts,omitempty"`
}

// UpdateState summarizes the current trusted update state for the UI and future room gate.
type UpdateState string

const (
	StateIdle            UpdateState = "idle"
	StateChecking        UpdateState = "checking"
	StateUpToDate        UpdateState = "up-to-date"
	StateUpdateAvailable UpdateState = "update-available"
	StateRevoked         UpdateState = "revoked"
	StateOffline         UpdateState = "offline"
	StateUnavailable     UpdateState = "unavailable"
	StateNoReleases      UpdateState = "no-releases"
	StateInvalidPolicy   UpdateState = "invalid-policy"
	StateUnconfigured    UpdateState = "unconfigured"
)

// SourceKind identifies where a verified release artifact or policy came from.
type SourceKind string

const (
	SourceNone   SourceKind = "none"
	SourceGitHub SourceKind = "github"
	SourceLAN    SourceKind = "lan"
	SourceCache  SourceKind = "cache"
)

// SignedPolicyEnvelope wraps the exact raw JSON payload bytes that were signed
// with Ed25519 so verification never depends on JSON re-serialization order.
type SignedPolicyEnvelope struct {
	Algorithm string          `json:"algorithm"` // Must be "ed25519"
	KeyID     string          `json:"keyId"`
	Signature string          `json:"signature"` // Standard base64-encoded 64-byte Ed25519 signature
	Payload   json.RawMessage `json:"payload"`   // Exact signed UTF-8 JSON bytes of ReleasePolicy
}

// ReleasePolicy is the publisher-signed release authorization document.
type ReleasePolicy struct {
	Schema      int            `json:"schema"`
	Publisher   string         `json:"publisher"`
	Sequence    uint64         `json:"sequence"`
	IssuedAt    string         `json:"issuedAt"`
	ExpiresAt   string         `json:"expiresAt"`
	Releases    []ReleaseEntry `json:"releases"`
	Revocations []Revocation   `json:"revocations,omitempty"`
	KeyRotation *KeyRotation   `json:"keyRotation,omitempty"`
}

// ReleaseEntry authorizes one specific Windows release artifact.
type ReleaseEntry struct {
	Version           string    `json:"version"`
	Channel           string    `json:"channel"` // "stable" or "beta"
	Platform          string    `json:"platform"`
	Arch              string    `json:"arch"`
	ProtocolVersion   string    `json:"protocolVersion"`
	MinSupportedBuild string    `json:"minSupportedBuild,omitempty"`
	PublishedAt       string    `json:"publishedAt,omitempty"`
	Notes             string    `json:"notes,omitempty"`
	Asset             AssetInfo `json:"asset"`
}

// AssetInfo describes the immutable Windows installer artifact authorized by a release entry.
type AssetInfo struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"sizeBytes"`
}

// Revocation marks a previously published version as unsafe/defective.
// Forward rollback publishes a new higher SemVer release plus a revocation entry.
type Revocation struct {
	Version   string `json:"version"`
	Reason    string `json:"reason"`
	RevokedAt string `json:"revokedAt"`
}

// KeyRotation authorizes migrating trust to a new publisher public key (Phase 4 drill support).
type KeyRotation struct {
	NewKeyID     string `json:"newKeyId"`
	NewPublicKey string `json:"newPublicKey"` // base64-encoded 32-byte Ed25519 public key
	EffectiveAt  string `json:"effectiveAt"`
	ExpiresAt    string `json:"expiresAt"`
	Signature    string `json:"signature"` // Signed by previous trusted key over "rotate:<newKeyId>:<newPublicKey>:<effectiveAt>:<expiresAt>"
}

// PeerAdvertisement represents what an authenticated LAN Windows peer advertises in Phase U3 (SRS FR-224).
// Advertisements are NEVER trusted on their own: receivers independently verify Policy and package SHA-256.
type PeerAdvertisement struct {
	PeerID           string                `json:"peerId"`
	PeerName         string                `json:"peerName"`
	AppVersion       string                `json:"appVersion"`
	ProtocolVersion  string                `json:"protocolVersion"`
	Platform         string                `json:"platform"`
	Arch             string                `json:"arch"`
	PolicySequence   uint64                `json:"policySequence"`
	PackageID        string                `json:"packageId,omitempty"`
	PackageSHA256    string                `json:"packageSha256,omitempty"`
	PackageSizeBytes int64                 `json:"packageSizeBytes,omitempty"`
	HasCachedAsset   bool                  `json:"hasCachedAsset"`
	CachedVersion    string                `json:"cachedVersion,omitempty"`
	Policy           *SignedPolicyEnvelope `json:"policy,omitempty"`
}

// JoinClientInfo carries optional native desktop version evidence on POST /api/join.
// Browser and mobile guests omit this (or set Client="browser") and are never blocked.
type JoinClientInfo struct {
	Client         string                `json:"client,omitempty"` // "desktop" or "" / "browser"
	AppVersion     string                `json:"appVersion,omitempty"`
	Channel        string                `json:"channel,omitempty"`
	Platform       string                `json:"platform,omitempty"`
	Arch           string                `json:"arch,omitempty"`
	PolicySequence uint64                `json:"policySequence,omitempty"`
	Policy         *SignedPolicyEnvelope `json:"policy,omitempty"`
}

// UpdateOffer describes an authorized update source exposed to a mismatched native desktop peer.
type UpdateOffer struct {
	Available     bool   `json:"available"`
	Source        string `json:"source,omitempty"` // "github" or "lan"
	PackageID     string `json:"packageId,omitempty"`
	TargetVersion string `json:"targetVersion,omitempty"`
	SHA256        string `json:"sha256,omitempty"`
	SizeBytes     int64  `json:"sizeBytes,omitempty"`
	PeerToken     string `json:"peerToken,omitempty"`
}

// LANPeerSummary describes a discovered or queried LAN desktop update source for UI display.
type LANPeerSummary struct {
	Address          string `json:"address"`
	PeerName         string `json:"peerName,omitempty"`
	AppVersion       string `json:"appVersion,omitempty"`
	PolicySequence   uint64 `json:"policySequence"`
	PackageID        string `json:"packageId,omitempty"`
	CachedVersion    string `json:"cachedVersion,omitempty"`
	PackageSizeBytes int64  `json:"packageSizeBytes,omitempty"`
	Verified         bool   `json:"verified"`
	Available        bool   `json:"available"`
	Error            string `json:"error,omitempty"`
}

// RoomCompatibility reports advisory (Phase 1) or blocking (Phase 3) version compatibility.
type RoomCompatibility struct {
	Compatible            bool       `json:"compatible"`
	RequiredVersion       string     `json:"requiredVersion"`
	InstalledVersion      string     `json:"installedVersion"`
	MandatoryBlockEnabled bool       `json:"mandatoryBlockEnabled"`
	Blocked               bool       `json:"blocked"`
	Source                SourceKind `json:"source"`
	Reason                string     `json:"reason,omitempty"`
}

// UpdateStatus is the read-only snapshot returned by GET /api/update/status and /api/desktop/update/status.
type UpdateStatus struct {
	State                 UpdateState      `json:"state"`
	Installed             version.Metadata `json:"installed"`
	TargetVersion         string           `json:"targetVersion,omitempty"`
	TargetChannel         string           `json:"targetChannel,omitempty"`
	TargetProtocol        string           `json:"targetProtocol,omitempty"`
	Source                SourceKind       `json:"source"`
	SourceLabel           string           `json:"sourceLabel,omitempty"`
	AssetName             string           `json:"assetName,omitempty"`
	AssetSizeBytes        int64            `json:"assetSizeBytes,omitempty"`
	AssetSHA256           string           `json:"assetSha256,omitempty"`
	ReleaseNotes          string           `json:"releaseNotes,omitempty"`
	PolicySequence        uint64           `json:"policySequence"`
	PolicyExpiresAt       string           `json:"policyExpiresAt,omitempty"`
	PolicyVerified        bool             `json:"policyVerified"`
	Fresh                 bool             `json:"fresh"`
	InstalledRevoked      bool             `json:"installedRevoked"`
	RevocationReason      string           `json:"revocationReason,omitempty"`
	LastCheckedAt         *time.Time       `json:"lastCheckedAt,omitempty"`
	Error                 string           `json:"error,omitempty"`
	InstallerEnabled      bool              `json:"installerEnabled"`
	MandatoryBlockEnabled bool              `json:"mandatoryBlockEnabled"`
	RoomGateNote          string            `json:"roomGateNote"`
	CacheLocation         string            `json:"cacheLocation,omitempty"`
	StageState            StageState        `json:"stageState"`
	DownloadedBytes       int64             `json:"downloadedBytes,omitempty"`
	TotalBytes            int64             `json:"totalBytes,omitempty"`
	StagedVersion         string            `json:"stagedVersion,omitempty"`
	StagedPath            string            `json:"-"`
	StageError            string            `json:"stageError,omitempty"`
	Authenticode          *AuthenticodeInfo `json:"authenticode,omitempty"`
	RequireAuthenticode   bool              `json:"requireAuthenticode"`
	ActiveRoom             bool              `json:"activeRoom"`
	ActiveMovie            bool              `json:"activeMovie"`
	InstallAfterMovie      bool              `json:"installAfterMovie"`
	LastInstallResult      *InstallResult    `json:"lastInstallResult,omitempty"`
	CachedPackageCount     int               `json:"cachedPackageCount"`
	CachedPackageBytes     int64             `json:"cachedPackageBytes"`
	PackageCacheLimitBytes int64             `json:"packageCacheLimitBytes"`
	CachedPackageVersion   string            `json:"cachedPackageVersion,omitempty"`
	PendingPairRequests    int               `json:"pendingPairRequests"`
	LANPeers               []LANPeerSummary  `json:"lanPeers,omitempty"`
	VersionMismatch        string            `json:"versionMismatch,omitempty"`
}

// LocalState persists minimal anti-rollback and freshness evidence in the separate update cache dir.
type LocalState struct {
	HighestSequence uint64     `json:"highestSequence"`
	LastPayloadHash string     `json:"lastPayloadHash,omitempty"`
	LastCheckedAt   *time.Time `json:"lastCheckedAt,omitempty"`
	LastError       string     `json:"lastError,omitempty"`
}

// VerifiedPolicy binds a validated policy to its raw envelope and payload digest.
type VerifiedPolicy struct {
	Envelope    SignedPolicyEnvelope
	Policy      ReleasePolicy
	PayloadHash string
	KeyID       string
	Expired     bool
}

// InstallerHandoff defines the Phase 2 boundary for running a dedicated Windows
// bootstrapper after full signature, digest, disk-space, and OS consent checks.
type InstallerHandoff interface {
	Enabled() bool
	Install(ctx context.Context, artifactPath string, expected ReleaseEntry) error
}

// DisabledInstaller is the mandatory Phase 1 default so no unverified binary can execute.
type DisabledInstaller struct{}

func (DisabledInstaller) Enabled() bool { return false }

func (DisabledInstaller) Install(context.Context, string, ReleaseEntry) error {
	return ErrInstallDisabled
}
