package helper

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

const (
	// MaxTokenTTL bounds lifetime of any helper segment token.
	MaxTokenTTL = 5 * time.Minute
	// MaxHelperSegmentBytes bounds segment hashing reads against unbounded IO (64 MiB).
	MaxHelperSegmentBytes = int64(64 * 1024 * 1024)
)

var (
	ErrTokenInvalid    = errors.New("Invalid or tampered helper segment token.")
	ErrTokenExpired    = errors.New("Helper segment token has expired.")
	ErrTokenScope      = errors.New("Helper segment token does not match the active room, movie or generation.")
	ErrDigestMismatch  = errors.New("Segment integrity check failed.")
	ErrSegmentTooLarge = errors.New("Segment exceeds maximum supported helper transfer size.")
)

// SegmentDescriptor exposes Stage 6 metadata for one immutable media artifact
// without leaking host filesystem paths or viewer session tokens (FR-186).
type SegmentDescriptor struct {
	MovieID        string  `json:"movieId"`
	Generation     uint64  `json:"generation"`
	Rendition      string  `json:"rendition,omitempty"`
	AssetName      string  `json:"assetName"`
	Kind           string  `json:"kind"`
	Seq            uint64  `json:"seq"`
	Batch          uint64  `json:"batch,omitempty"`
	SourceStartSec float64 `json:"sourceStartSec"`
	DurationSec    float64 `json:"durationSec"`
	SizeBytes      int64   `json:"sizeBytes"`
	Discontinuity  bool    `json:"discontinuity,omitempty"`
	CacheCovered   bool    `json:"cacheCovered"`
	SHA256         string  `json:"sha256,omitempty"`
}

// SegmentCatalog describes the active Stage 6 movie generation, source-relative
// coverage window, cache state, and published segments for future helper relays.
type SegmentCatalog struct {
	ActiveMovie         bool                `json:"activeMovie"`
	SystemAEnabled      bool                `json:"systemAEnabled"`
	MovieID             string              `json:"movieId,omitempty"`
	ActiveGeneration    uint64              `json:"activeGeneration,omitempty"`
	OffsetSec           float64             `json:"offsetSec,omitempty"`
	WindowStartSec      float64             `json:"windowStartSec,omitempty"`
	WindowEndSec        float64             `json:"windowEndSec,omitempty"`
	WorkerState         string              `json:"workerState,omitempty"`
	MultiAudio          bool                `json:"multiAudio,omitempty"`
	DefaultAudio        int                 `json:"defaultAudio,omitempty"`
	AllowAlternate      bool                `json:"allowAlternate,omitempty"`
	TotalCachedBytes    int64               `json:"totalCachedBytes,omitempty"`
	EffectiveLimitBytes int64               `json:"effectiveLimitBytes,omitempty"`
	LowDisk             bool                `json:"lowDisk,omitempty"`
	RetiredGenerations  []uint64            `json:"retiredGenerations,omitempty"`
	Segments            []SegmentDescriptor `json:"segments,omitempty"`
}

// SourceTokenClaims binds a helper segment authorization token strictly to one
// room epoch, helper identity, movie revision, HLS generation, and asset name (AC-087).
type SourceTokenClaims struct {
	RoomEpoch  uint64 `json:"roomEpoch"`
	HelperID   string `json:"helperId"`
	Lane       string `json:"lane,omitempty"` // "system-a" | "system-b" (prevents cross-lane token reuse)
	MovieID    string `json:"movieId"`
	Generation uint64 `json:"generation"`
	AssetName  string `json:"assetName"`
	ExpiresAt  int64  `json:"expiresAt"`
}

// TokenSigner signs and verifies scoped HMAC-SHA256 helper segment tokens.
type TokenSigner struct {
	secret []byte
}

// NewTokenSigner generates a fresh per-room CSPRNG signing key.
func NewTokenSigner() (*TokenSigner, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	return &TokenSigner{secret: key}, nil
}

// NewTokenSignerWithKey creates a signer from an explicit >= 32 byte key (for tests).
func NewTokenSignerWithKey(key []byte) (*TokenSigner, error) {
	if len(key) < 32 {
		return nil, errors.New("helper signing key must be at least 32 bytes")
	}
	copied := make([]byte, len(key))
	copy(copied, key)
	return &TokenSigner{secret: copied}, nil
}

// Sign encodes claims and appends a URL-safe HMAC-SHA256 tag.
func (ts *TokenSigner) Sign(claims SourceTokenClaims) (string, error) {
	if ts == nil || len(ts.secret) < 32 {
		return "", ErrTokenInvalid
	}
	if claims.RoomEpoch == 0 || !validIdentifier(claims.HelperID, MaxClientIDLen) || !validIdentifier(claims.MovieID, MaxClientIDLen) ||
		claims.Generation == 0 || !validIdentifier(claims.AssetName, 64) || claims.ExpiresAt <= 0 {
		return "", ErrTokenScope
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	encPayload := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, ts.secret)
	mac.Write([]byte(encPayload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return encPayload + "." + sig, nil
}

// Verify checks signature integrity (constant-time), expiration, and exact scope match.
func (ts *TokenSigner) Verify(token string, expectedRoomEpoch uint64, expectedMovieID string, expectedGen uint64, expectedAsset string, now time.Time) (SourceTokenClaims, error) {
	if ts == nil || len(ts.secret) < 32 {
		return SourceTokenClaims{}, ErrTokenInvalid
	}
	dot := strings.IndexByte(token, '.')
	if dot <= 0 || dot == len(token)-1 || strings.IndexByte(token[dot+1:], '.') >= 0 {
		return SourceTokenClaims{}, ErrTokenInvalid
	}
	encPayload, encSig := token[:dot], token[dot+1:]
	if len(encPayload) > 1024 || len(encSig) > 128 {
		return SourceTokenClaims{}, ErrTokenInvalid
	}
	gotSig, err := base64.RawURLEncoding.DecodeString(encSig)
	if err != nil {
		return SourceTokenClaims{}, ErrTokenInvalid
	}
	mac := hmac.New(sha256.New, ts.secret)
	mac.Write([]byte(encPayload))
	if !hmac.Equal(gotSig, mac.Sum(nil)) {
		return SourceTokenClaims{}, ErrTokenInvalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(encPayload)
	if err != nil {
		return SourceTokenClaims{}, ErrTokenInvalid
	}
	var claims SourceTokenClaims
	if err := json.Unmarshal(raw, &claims); err != nil {
		return SourceTokenClaims{}, ErrTokenInvalid
	}
	if claims.RoomEpoch == 0 || !validIdentifier(claims.HelperID, MaxClientIDLen) || claims.ExpiresAt <= 0 {
		return SourceTokenClaims{}, ErrTokenScope
	}
	if claims.ExpiresAt <= now.Unix() {
		return SourceTokenClaims{}, ErrTokenExpired
	}
	if claims.ExpiresAt > now.Add(MaxTokenTTL+time.Second).Unix() {
		return SourceTokenClaims{}, ErrTokenScope
	}
	if claims.RoomEpoch != expectedRoomEpoch ||
		claims.MovieID != expectedMovieID ||
		claims.Generation != expectedGen ||
		claims.AssetName != expectedAsset {
		return SourceTokenClaims{}, ErrTokenScope
	}
	return claims, nil
}

// ComputeSHA256 hashes r from offset 0 and rewinds r back to offset 0 so callers
// can continue serving the pinned segment handle without reopening the file.
func ComputeSHA256(r io.ReadSeeker) (string, int64, error) {
	if r == nil {
		return "", 0, ErrDigestMismatch
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return "", 0, err
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(r, MaxHelperSegmentBytes+1))
	if _, serr := r.Seek(0, io.SeekStart); serr != nil && err == nil {
		err = serr
	}
	if err != nil {
		return "", 0, err
	}
	if n > MaxHelperSegmentBytes {
		return "", 0, ErrSegmentTooLarge
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// VerifySHA256 compares an expected lowercase hex digest against actual bytes in constant time.
func VerifySHA256(expectedHex string, actualHex string) error {
	exp := strings.ToLower(strings.TrimSpace(expectedHex))
	act := strings.ToLower(strings.TrimSpace(actualHex))
	if len(exp) != 64 || len(act) != 64 || !hmac.Equal([]byte(exp), []byte(act)) {
		return fmt.Errorf("%w: digest mismatch", ErrDigestMismatch)
	}
	return nil
}

// SourceKind identifies whether a viewer should fetch a segment from the host or a helper peer.
type SourceKind string

const (
	SourceDirectHost SourceKind = "direct-host"
	SourceHelperPeer SourceKind = "helper-peer"
)

// FailoverRequest captures inputs for choosing helper delivery vs direct host failover.
type FailoverRequest struct {
	HostSystemAEnabled bool
	HelperID           string
	HelperHealthy      bool
	HelperConsented    bool
	MovieID            string
	ActiveGeneration   uint64
	AssetGeneration    uint64
	AssetName          string
	DigestFailed       bool
	CacheCovered       bool
}

// SourceResolution reports the authoritative segment delivery path without altering playback clock.
type SourceResolution struct {
	Source     SourceKind `json:"source"`
	HelperID   string     `json:"helperId,omitempty"`
	Failover   bool       `json:"failover"`
	Reason     string     `json:"reason"`
	MovieID    string     `json:"movieId,omitempty"`
	Generation uint64     `json:"generation,omitempty"`
	AssetName  string     `json:"assetName,omitempty"`
}

// ResolveSource selects an authorized helper only when all safety checks hold;
// otherwise it transparently falls back to direct host streaming (FR-186, AC-075, AC-089).
func ResolveSource(req FailoverRequest) SourceResolution {
	res := SourceResolution{
		Source:     SourceDirectHost,
		MovieID:    req.MovieID,
		Generation: req.ActiveGeneration,
		AssetName:  req.AssetName,
	}
	switch {
	case !req.HostSystemAEnabled:
		res.Failover = req.HelperID != ""
		res.Reason = "host-system-a-off"
	case req.HelperID == "":
		res.Reason = "no-helper-assigned"
	case !req.HelperConsented:
		res.Failover = true
		res.Reason = "helper-unconsented"
	case !req.HelperHealthy:
		res.Failover = true
		res.Reason = "helper-unavailable"
	case req.AssetGeneration == 0 || req.AssetGeneration != req.ActiveGeneration:
		res.Failover = true
		res.Reason = "generation-superseded"
	case req.DigestFailed:
		res.Failover = true
		res.Reason = "integrity-check-failed"
	case !req.CacheCovered:
		res.Failover = true
		res.Reason = "segment-not-cached"
	default:
		res.Source = SourceHelperPeer
		res.HelperID = req.HelperID
		res.Reason = "authorized-helper"
	}
	return res
}

// SegmentSourceProvider defines the minimal read-only Stage 6 source contract
// consumed by future helper coordinators and fakes without coupling to FFmpeg internals.
type SegmentSourceProvider interface {
	SnapshotSegmentCatalog(ownerToken string) (SegmentCatalog, error)
}
