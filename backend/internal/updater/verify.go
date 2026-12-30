package updater

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"vibesync/internal/version"
)

// TrustStore holds verified publisher Ed25519 public keys only. Private keys
// are never embedded in or distributed with VibeSync clients.
type TrustStore struct {
	Keys            map[string]ed25519.PublicKey
	AllowedAssetURL func(*url.URL) bool // Optional test-only override for isolated httptest endpoints.
}

// DefaultTrustStore loads offline-provisioned Ed25519 public keys injected at
// release build time via version.EmbeddedPublicKeys. Development builds stay empty
// (fail-closed) and never contain private signing keys.
func DefaultTrustStore() TrustStore {
	raw := strings.TrimSpace(version.EmbeddedPublicKeys)
	if raw == "" {
		return TrustStore{Keys: nil}
	}
	if strings.HasPrefix(raw, "b64:") {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(raw, "b64:"))
		if err != nil {
			return TrustStore{Keys: nil}
		}
		raw = string(decoded)
	}
	var encoded map[string]string
	if json.Unmarshal([]byte(raw), &encoded) != nil {
		return TrustStore{Keys: nil}
	}
	keys := make(map[string]ed25519.PublicKey, len(encoded))
	for id, b64 := range encoded {
		id = strings.TrimSpace(id)
		pub, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
		if id != "" && err == nil && len(pub) == ed25519.PublicKeySize {
			keys[id] = ed25519.PublicKey(pub)
		}
	}
	if len(keys) == 0 {
		return TrustStore{Keys: nil}
	}
	return TrustStore{Keys: keys}
}

// Configured reports whether at least one valid Ed25519 public key is present.
func (ts TrustStore) Configured() bool {
	for _, k := range ts.Keys {
		if len(k) == ed25519.PublicKeySize {
			return true
		}
	}
	return false
}

// VerifyEnvelope cryptographically verifies a SignedPolicyEnvelope against the
// trust store, schema constraints, asset URL pinning, anti-rollback sequence,
// and expiration time.
//
// When allowExpired is true (e.g., offline startup loading cached evidence),
// Expired is set on the returned VerifiedPolicy instead of returning ErrExpiredPolicy,
// allowing the caller to display honest stale status without treating it as fresh.
func (ts TrustStore) VerifyEnvelope(
	env SignedPolicyEnvelope,
	state LocalState,
	now time.Time,
	allowExpired bool,
) (*VerifiedPolicy, error) {
	if !ts.Configured() {
		return nil, ErrNoTrustAnchor
	}
	if !strings.EqualFold(strings.TrimSpace(env.Algorithm), "ed25519") {
		return nil, ErrInvalidPolicy
	}
	keyID := strings.TrimSpace(env.KeyID)
	pub, ok := ts.Keys[keyID]
	if !ok || len(pub) != ed25519.PublicKeySize {
		return nil, ErrUnknownKey
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(env.Signature))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return nil, ErrInvalidSignature
	}
	if len(env.Payload) == 0 || len(env.Payload) > MaxPolicyBytes {
		return nil, ErrInvalidPolicy
	}
	if !ed25519.Verify(pub, env.Payload, sig) {
		return nil, ErrInvalidSignature
	}

	var policy ReleasePolicy
	dec := json.NewDecoder(bytes.NewReader(env.Payload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&policy); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPolicy, err)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return nil, ErrInvalidPolicy
	}

	if err := ts.validatePolicyFields(&policy); err != nil {
		return nil, err
	}
	if policy.KeyRotation != nil {
		if err := VerifyKeyRotation(pub, *policy.KeyRotation, now); err != nil {
			return nil, err
		}
	}

	expiresAt, err := time.Parse(time.RFC3339, policy.ExpiresAt)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid expiresAt", ErrInvalidPolicy)
	}
	issuedAt, err := time.Parse(time.RFC3339, policy.IssuedAt)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid issuedAt", ErrInvalidPolicy)
	}
	if !expiresAt.After(issuedAt) {
		return nil, fmt.Errorf("%w: expiresAt must follow issuedAt", ErrInvalidPolicy)
	}

	sum := sha256.Sum256(env.Payload)
	payloadHash := hex.EncodeToString(sum[:])

	if policy.Sequence < state.HighestSequence {
		return nil, ErrRollbackSequence
	}
	if policy.Sequence == state.HighestSequence && state.LastPayloadHash != "" &&
		subtle.ConstantTimeCompare([]byte(payloadHash), []byte(state.LastPayloadHash)) != 1 {
		return nil, ErrConflictingPolicy
	}

	expired := !now.Before(expiresAt)
	if expired && !allowExpired {
		return nil, ErrExpiredPolicy
	}

	return &VerifiedPolicy{
		Envelope:    env,
		Policy:      policy,
		PayloadHash: payloadHash,
		KeyID:       keyID,
		Expired:     expired,
	}, nil
}

func (ts TrustStore) validatePolicyFields(p *ReleasePolicy) error {
	if p.Schema != PolicySchemaVersion || p.Publisher != ExpectedPublisher || p.Sequence == 0 {
		return ErrInvalidPolicy
	}
	seen := make(map[string]struct{}, len(p.Releases))
	for _, r := range p.Releases {
		if _, err := version.ParseSemVer(r.Version); err != nil {
			return fmt.Errorf("%w: bad release version %q", ErrInvalidPolicy, r.Version)
		}
		if r.Channel != version.ChannelStable && r.Channel != version.ChannelBeta {
			return fmt.Errorf("%w: bad channel %q", ErrInvalidPolicy, r.Channel)
		}
		if r.Platform != "windows" || (r.Arch != "amd64" && r.Arch != "arm64") {
			return fmt.Errorf("%w: unsupported platform %s/%s", ErrInvalidPolicy, r.Platform, r.Arch)
		}
		if strings.TrimSpace(r.ProtocolVersion) == "" {
			return fmt.Errorf("%w: missing protocolVersion", ErrInvalidPolicy)
		}
		if r.MinSupportedBuild != "" {
			if _, err := version.ParseSemVer(r.MinSupportedBuild); err != nil {
				return fmt.Errorf("%w: bad minSupportedBuild", ErrInvalidPolicy)
			}
		}
		key := r.Channel + ":" + r.Platform + ":" + r.Arch + ":" + r.Version
		if _, dup := seen[key]; dup {
			return fmt.Errorf("%w: duplicate release %s", ErrInvalidPolicy, key)
		}
		seen[key] = struct{}{}
		if err := ts.validateAsset(r.Asset); err != nil {
			return err
		}
	}
	for _, rev := range p.Revocations {
		if _, err := version.ParseSemVer(rev.Version); err != nil {
			return fmt.Errorf("%w: bad revocation version %q", ErrInvalidPolicy, rev.Version)
		}
		if _, err := time.Parse(time.RFC3339, rev.RevokedAt); err != nil {
			return fmt.Errorf("%w: bad revocation timestamp", ErrInvalidPolicy)
		}
	}
	return nil
}

func (ts TrustStore) validateAsset(a AssetInfo) error {
	if strings.TrimSpace(a.Name) == "" || strings.ContainsAny(a.Name, `/\`) || strings.Contains(a.Name, "..") {
		return fmt.Errorf("%w: invalid asset name", ErrInvalidPolicy)
	}
	if a.SizeBytes <= 0 {
		return fmt.Errorf("%w: invalid asset size", ErrInvalidPolicy)
	}
	if !isHexSHA256(a.SHA256) {
		return fmt.Errorf("%w: invalid asset sha256", ErrInvalidPolicy)
	}
	u, err := url.Parse(strings.TrimSpace(a.URL))
	if err != nil || u.Scheme == "" || u.Host == "" || u.User != nil || u.Fragment != "" || strings.Contains(u.Path, "..") {
		return ErrUntrustedAssetURL
	}
	if ts.AllowedAssetURL != nil {
		if !ts.AllowedAssetURL(u) {
			return ErrUntrustedAssetURL
		}
		return nil
	}
	if u.Scheme != "https" || !strings.EqualFold(u.Hostname(), "github.com") {
		return ErrUntrustedAssetURL
	}
	prefix := "/" + DefaultGitHubOwner + "/" + DefaultGitHubRepo + "/releases/download/"
	if !strings.HasPrefix(u.Path, prefix) {
		return ErrUntrustedAssetURL
	}
	return nil
}

func isHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// VerifyAssetDigest streams r to verify both exact byte length and constant-time SHA-256 match.
func VerifyAssetDigest(r io.Reader, expectedSHA256 string, expectedSize int64) error {
	if !isHexSHA256(expectedSHA256) || expectedSize <= 0 {
		return ErrInvalidPolicy
	}
	want, _ := hex.DecodeString(strings.ToLower(expectedSHA256))
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(r, expectedSize+1))
	if err != nil {
		return err
	}
	if n != expectedSize {
		return ErrSizeMismatch
	}
	got := h.Sum(nil)
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return ErrDigestMismatch
	}
	return nil
}

// VerifyKeyRotation validates a signed publisher key-rotation declaration made by an existing trusted key.
func VerifyKeyRotation(prevPub ed25519.PublicKey, kr KeyRotation, now time.Time) error {
	if len(prevPub) != ed25519.PublicKeySize || strings.TrimSpace(kr.NewKeyID) == "" {
		return ErrInvalidPolicy
	}
	newPub, err := base64.StdEncoding.DecodeString(strings.TrimSpace(kr.NewPublicKey))
	if err != nil || len(newPub) != ed25519.PublicKeySize {
		return ErrInvalidPolicy
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(kr.Signature))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return ErrInvalidSignature
	}
	eff, err := time.Parse(time.RFC3339, kr.EffectiveAt)
	if err != nil {
		return ErrInvalidPolicy
	}
	exp, err := time.Parse(time.RFC3339, kr.ExpiresAt)
	if err != nil || !exp.After(eff) {
		return ErrInvalidPolicy
	}
	if !now.Before(exp) {
		return ErrExpiredPolicy
	}
	msg := "rotate:" + kr.NewKeyID + ":" + kr.NewPublicKey + ":" + kr.EffectiveAt + ":" + kr.ExpiresAt
	if !ed25519.Verify(prevPub, []byte(msg), sig) {
		return ErrInvalidSignature
	}
	return nil
}

// ValidatePeerAdvertisement verifies that a LAN peer's advertised version is backed
// by a valid signed publisher policy for the matching platform/arch/channel.
// Numeric version claims alone (e.g. "v999.0.0") are always rejected (SRS AC-132).
func (ts TrustStore) ValidatePeerAdvertisement(
	adv PeerAdvertisement,
	installed version.Metadata,
	state LocalState,
	now time.Time,
) (*VerifiedPolicy, error) {
	if adv.Policy == nil {
		return nil, ErrUntrustedPeerClaim
	}
	if adv.Platform != installed.Platform || adv.Arch != installed.Arch {
		return nil, errors.New("peer platform mismatch")
	}
	vp, err := ts.VerifyEnvelope(*adv.Policy, state, now, false)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUntrustedPeerClaim, err)
	}
	revoked := revocationMap(vp.Policy.Revocations)
	if _, isRevoked := revoked[normalizeVer(adv.AppVersion)]; isRevoked {
		return nil, ErrUntrustedPeerClaim
	}
	if !isVersionApproved(vp.Policy, adv.AppVersion, installed.Channel, installed.Platform, installed.Arch) {
		return nil, ErrUntrustedPeerClaim
	}
	if adv.HasCachedAsset && adv.CachedVersion != "" {
		if _, isRevoked := revoked[normalizeVer(adv.CachedVersion)]; isRevoked {
			return nil, ErrUntrustedPeerClaim
		}
		if !isVersionApproved(vp.Policy, adv.CachedVersion, installed.Channel, installed.Platform, installed.Arch) {
			return nil, ErrUntrustedPeerClaim
		}
	}
	return vp, nil
}
