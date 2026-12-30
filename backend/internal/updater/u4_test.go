package updater

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBeforeRoomPairingAndIPBoundTokens(t *testing.T) {
	pub, _ := mustKeypair(t)
	now := time.Now().UTC()
	svc := Open(Config{
		Installed:  baseInstalled("1.4.0"),
		TrustStore: newTestTrust(pub, "root-1"),
		UpdateDir:  filepath.Join(t.TempDir(), "u"),
		Now:        func() time.Time { return now },
	})
	defer svc.Close()

	peerIP := netip.MustParseAddr("192.168.1.42")
	otherIP := netip.MustParseAddr("192.168.1.99")

	// Reject non-Windows pairing requests.
	if _, err := svc.RequestPair(peerIP, "Phone", "1.3.0", "android", "arm64"); !errors.Is(err, ErrPeerUnauthorized) {
		t.Fatalf("non-Windows pairing must fail, got %v", err)
	}

	// Valid request yields 6-digit verification code and NO token yet.
	req, err := svc.RequestPair(peerIP, "LivingRoom-PC", "1.3.0", "windows", "amd64")
	if err != nil || len(req.VerifyCode) != 6 || req.Status != "pending" {
		t.Fatalf("unexpected pair reply: %+v err=%v", req, err)
	}
	if _, err := svc.CheckPairStatus(otherIP, req.PairID, req.RequestSecret); !errors.Is(err, ErrPeerUnauthorized) {
		t.Fatalf("different IP polling pair status must fail, got %v", err)
	}
	if _, err := svc.CheckPairStatus(peerIP, req.PairID, "wrong-secret"); !errors.Is(err, ErrPeerUnauthorized) {
		t.Fatalf("wrong secret polling pair status must fail, got %v", err)
	}
	stPending, err := svc.CheckPairStatus(peerIP, req.PairID, req.RequestSecret)
	if err != nil || stPending.Status != "pending" || stPending.PeerToken != "" {
		t.Fatalf("pending request must not issue token: %+v err=%v", stPending, err)
	}

	// Denied request never mints a token.
	if _, err := svc.DecidePairRequest(req.PairID, false); err != nil {
		t.Fatal(err)
	}
	stDenied, err := svc.CheckPairStatus(peerIP, req.PairID, req.RequestSecret)
	if err != nil || stDenied.Status != "denied" || stDenied.PeerToken != "" {
		t.Fatalf("denied request must not issue token: %+v err=%v", stDenied, err)
	}

	// Approved request mints an IP-bound update-only token rejected from any other IP.
	req2, err := svc.RequestPair(peerIP, "Guest-PC", "1.3.0", "windows", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DecidePairRequest(req2.PairID, true); err != nil {
		t.Fatal(err)
	}
	stOK, err := svc.CheckPairStatus(peerIP, req2.PairID, req2.RequestSecret)
	if err != nil || stOK.Status != "approved" || stOK.PeerToken == "" {
		t.Fatalf("approved request must return token: %+v err=%v", stOK, err)
	}
	if !svc.ValidPeerTokenForIP(stOK.PeerToken, peerIP) {
		t.Fatal("IP-bound token failed for issuing IP")
	}
	if svc.ValidPeerTokenForIP(stOK.PeerToken, otherIP) {
		t.Fatal("IP-bound token must be rejected for different IP")
	}
}

func TestActiveTransferPinsProtectEvictionAndDeferRevokedDelete(t *testing.T) {
	pub, priv := mustKeypair(t)
	now := time.Now().UTC()
	dlBase := "https://github.com/" + DefaultGitHubOwner + "/" + DefaultGitHubRepo + "/releases/download/"
	b13 := bytes.Repeat([]byte("13"), 2048)
	b14 := bytes.Repeat([]byte("14"), 2048)
	e13 := sampleRelease("1.3.0", "stable", dlBase+"v1.3.0/1.3.exe", sha256Hex(b13), int64(len(b13)))
	e14 := sampleRelease("1.4.0", "stable", dlBase+"v1.4.0/1.4.exe", sha256Hex(b14), int64(len(b14)))
	env13 := signPolicy(t, "root-1", priv, samplePolicy(5, now, []ReleaseEntry{e13}))

	svc := Open(Config{
		Installed:            baseInstalled("1.3.0"),
		TrustStore:           newTestTrust(pub, "root-1"),
		UpdateDir:            filepath.Join(t.TempDir(), "u"),
		MaxPackageCacheBytes: 4096, // Fits only ONE 4 KiB package.
		Now:                  func() time.Time { return now },
	})
	defer svc.Close()
	cp13 := seedPolicyAndInstaller(t, svc, env13, e13, b13, 5)

	// Start active transfer -> acquires pin.
	f, _, release, err := svc.OpenPackageForPeer(cp13.PackageID)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	// Eviction must NOT remove pinned package even when cache is full.
	tmp14 := filepath.Join(t.TempDir(), "1.4.exe")
	_ = os.WriteFile(tmp14, b14, 0o600)
	if _, err := svc.SeedVerifiedPackage(context.Background(), tmp14, e14, 6); !errors.Is(err, ErrPackageCacheFull) {
		t.Fatalf("expected ErrPackageCacheFull while only slot is pinned, got %v", err)
	}

	// Revocation hides package from new downloads/adverts immediately, defers deletion until release.
	revEnv := signPolicy(t, "root-1", priv, samplePolicy(6, now, []ReleaseEntry{e13, e14},
		Revocation{Version: "1.3.0", Reason: "Buggy audio", RevokedAt: now.Format(time.RFC3339)},
	))
	vpRev, _ := svc.trust.VerifyEnvelope(revEnv, LocalState{}, now, false)
	svc.mu.Lock()
	svc.cached = vpRev
	removedNow := svc.packages.purgeRevoked(vpRev.Policy.Revocations)
	svc.mu.Unlock()
	if removedNow != 0 {
		t.Fatalf("pinned revoked package must not be deleted mid-transfer, removed=%d", removedNow)
	}
	if _, _, _, err := svc.OpenPackageForPeer(cp13.PackageID); !errors.Is(err, ErrPackageRevoked) {
		t.Fatalf("new download of revoked package must be blocked, got %v", err)
	}
	if adv := svc.PeerAdvertisement(); adv.HasCachedAsset {
		t.Fatalf("revoked package must not be advertised: %+v", adv)
	}

	// Releasing pin automatically deletes the revoked file and manifest entry.
	release()
	if _, _, ok := svc.packages.get(cp13.PackageID); ok {
		t.Fatal("revoked package should be removed once last pin releases")
	}
}

func TestRevocationForwardRollbackKeyRotationAndHostCreateGate(t *testing.T) {
	pub1, priv1 := mustKeypair(t)
	pub2, _ := mustKeypair(t)
	now := time.Now().UTC()
	dlBase := "https://github.com/" + DefaultGitHubOwner + "/" + DefaultGitHubRepo + "/releases/download/"
	b14 := bytes.Repeat([]byte("good14"), 512)
	e13 := sampleRelease("1.3.0", "stable", dlBase+"v1.3.0/1.3.exe", sha256Hex([]byte("old13")), 5)
	e14 := sampleRelease("1.4.0", "stable", dlBase+"v1.4.0/1.4.exe", sha256Hex(b14), int64(len(b14)))

	// Signed key rotation root-1 -> root-2 bundled inside revocation policy.
	pub2B64 := base64.StdEncoding.EncodeToString(pub2)
	eff := now.Add(-time.Minute).Format(time.RFC3339)
	exp := now.Add(time.Hour).Format(time.RFC3339)
	krMsg := "rotate:root-2:" + pub2B64 + ":" + eff + ":" + exp
	pol := samplePolicy(9, now, []ReleaseEntry{e13, e14},
		Revocation{Version: "1.3.0", Reason: "Broken sync", RevokedAt: now.Format(time.RFC3339)},
	)
	pol.KeyRotation = &KeyRotation{
		NewKeyID:     "root-2",
		NewPublicKey: pub2B64,
		EffectiveAt:  eff,
		ExpiresAt:    exp,
		Signature:    base64.StdEncoding.EncodeToString(ed25519.Sign(priv1, []byte(krMsg))),
	}
	env := signPolicy(t, "root-1", priv1, pol)

	// Host on revoked v1.3.0 with test-only enforcement ON is blocked from creating a NEW room.
	host13 := Open(Config{
		Installed:             baseInstalled("1.3.0"),
		TrustStore:            newTestTrust(pub1, "root-1"),
		UpdateDir:             filepath.Join(t.TempDir(), "h13"),
		MandatoryBlockEnabled: true,
		Now:                   func() time.Time { return now },
	})
	defer host13.Close()
	vp, err := host13.trust.VerifyEnvelope(env, LocalState{}, now, false)
	if err != nil {
		t.Fatalf("valid revocation+rotation policy rejected: %v", err)
	}
	host13.mu.Lock()
	host13.cached = vp
	applyPolicy(&host13.status, vp, host13.installed, SourceLAN, false)
	host13.mu.Unlock()
	if host13.Status().Fresh {
		t.Fatal("stale/unconfirmed offline policy must never report Fresh=true")
	}
	hc, _ := host13.EvaluateHostCreateCompatibility()
	if hc.Compatible || !hc.Blocked || hc.RequiredVersion != "1.4.0" {
		t.Fatalf("revoked host v1.3.0 must be blocked targeting v1.4.0: %+v", hc)
	}

	// Host on approved v1.4.0 is allowed to create rooms, and opposite arrangement (B=v1.2 -> A=v1.3) never downgrades A.
	host14 := Open(Config{
		Installed:             baseInstalled("1.4.0"),
		TrustStore:            newTestTrust(pub1, "root-1"),
		UpdateDir:             filepath.Join(t.TempDir(), "h14"),
		MandatoryBlockEnabled: true,
		Now:                   func() time.Time { return now },
	})
	defer host14.Close()
	seedPolicyAndInstaller(t, host14, env, e14, b14, 9)
	hc14, _ := host14.EvaluateHostCreateCompatibility()
	if !hc14.Compatible || hc14.Blocked {
		t.Fatalf("approved v1.4.0 host must be allowed: %+v", hc14)
	}
	// Peer claiming older v1.2.0 never downgrades v1.4.0.
	jc12, offer := host14.EvaluateJoinCompatibility(JoinClientInfo{Client: "desktop", AppVersion: "1.2.0", Platform: "windows", Arch: "amd64"})
	if jc12.Compatible || !jc12.Blocked || jc12.RequiredVersion != "1.4.0" || offer == nil || !offer.Available {
		t.Fatalf("older v1.2.0 must converge up to v1.4.0, got c=%+v offer=%+v", jc12, offer)
	}
}
