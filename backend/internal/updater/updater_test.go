package updater

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"vibesync/internal/version"
)

func mustKeypair(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func signPolicy(t *testing.T, keyID string, priv ed25519.PrivateKey, policy ReleasePolicy) SignedPolicyEnvelope {
	t.Helper()
	raw, err := json.Marshal(policy)
	if err != nil {
		t.Fatal(err)
	}
	sig := ed25519.Sign(priv, raw)
	return SignedPolicyEnvelope{
		Algorithm: "ed25519",
		KeyID:     keyID,
		Signature: base64.StdEncoding.EncodeToString(sig),
		Payload:   raw,
	}
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func baseInstalled(ver string) version.Metadata {
	return version.Metadata{
		AppVersion:            ver,
		PolicySequence:        1,
		Channel:               version.ChannelStable,
		Platform:              "windows",
		Arch:                  "amd64",
		ProtocolVersion:       "vibesync/1",
		MinCompatibleProtocol: "vibesync/1",
	}
}

func samplePolicy(seq uint64, now time.Time, releases []ReleaseEntry, revs ...Revocation) ReleasePolicy {
	return ReleasePolicy{
		Schema:      PolicySchemaVersion,
		Publisher:   ExpectedPublisher,
		Sequence:    seq,
		IssuedAt:    now.Add(-time.Minute).UTC().Format(time.RFC3339),
		ExpiresAt:   now.Add(24 * time.Hour).UTC().Format(time.RFC3339),
		Releases:    releases,
		Revocations: revs,
	}
}

func sampleRelease(ver, channel, assetURL string, digest string, size int64) ReleaseEntry {
	return ReleaseEntry{
		Version:         ver,
		Channel:         channel,
		Platform:        "windows",
		Arch:            "amd64",
		ProtocolVersion: "vibesync/1",
		Notes:           "Release " + ver,
		Asset: AssetInfo{
			Name:      "VibeSync-Setup-" + ver + ".exe",
			URL:       assetURL,
			SHA256:    digest,
			SizeBytes: size,
		},
	}
}

func testGHServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(handler))
	t.Cleanup(srv.Close)
	return srv
}

func newTestTrust(pub ed25519.PublicKey, keyID string) TrustStore {
	return TrustStore{
		Keys:            map[string]ed25519.PublicKey{keyID: pub},
		AllowedAssetURL: func(u *url.URL) bool { return u.Scheme == "https" || u.Hostname() == "127.0.0.1" },
	}
}

func newTestGH(srv *httptest.Server, allowBeta bool) *GitHubClient {
	c := newDefaultGitHubClient(srv.URL, DefaultGitHubOwner, DefaultGitHubRepo, allowBeta)
	c.AllowInsecureTestHosts = true
	return c
}

func TestUpdateAvailableAndIgnoresDraftPrereleaseAndOrdering(t *testing.T) {
	pub, priv := mustKeypair(t)
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	artifact := []byte("synthetic-windows-installer-v1.4.0")
	digest := sha256Hex(artifact)
	env := signPolicy(t, "root-1", priv, samplePolicy(5, now, []ReleaseEntry{
		sampleRelease("1.2.0", "stable", "https://github.com/"+DefaultGitHubOwner+"/"+DefaultGitHubRepo+"/releases/download/v1.2.0/VibeSync-Setup-1.2.0.exe", digest, int64(len(artifact))),
		sampleRelease("1.5.0-beta.1", "beta", "https://github.com/"+DefaultGitHubOwner+"/"+DefaultGitHubRepo+"/releases/download/v1.5.0-beta.1/VibeSync-Setup-1.5.0-beta.1.exe", digest, int64(len(artifact))),
		sampleRelease("1.4.0", "stable", "https://github.com/"+DefaultGitHubOwner+"/"+DefaultGitHubRepo+"/releases/download/v1.4.0/VibeSync-Setup-1.4.0.exe", digest, int64(len(artifact))),
	}))
	envBytes, _ := json.Marshal(env)

	var srv *httptest.Server
	srv = testGHServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/" + DefaultGitHubOwner + "/" + DefaultGitHubRepo + "/releases":
			// Put draft, prerelease, and older tag FIRST to prove ordering/latest are never trusted.
			_ = json.NewEncoder(w).Encode([]githubRelease{
				{TagName: "v9.9.9", Draft: true, Assets: []githubAsset{{Name: PolicyAssetName, BrowserDownloadURL: srv.URL + "/bad-draft", Size: int64(len(envBytes))}}},
				{TagName: "v1.5.0-beta.1", Prerelease: true, Assets: []githubAsset{{Name: PolicyAssetName, BrowserDownloadURL: srv.URL + "/bad-beta", Size: int64(len(envBytes))}}},
				{TagName: "v1.2.0", Assets: []githubAsset{{Name: PolicyAssetName, BrowserDownloadURL: srv.URL + "/policy.json", Size: int64(len(envBytes))}}},
			})
		case "/policy.json":
			_, _ = w.Write(envBytes)
		default:
			http.NotFound(w, r)
		}
	})

	svc := Open(Config{
		Installed:     baseInstalled("1.2.0"),
		TrustStore:    newTestTrust(pub, "root-1"),
		UpdateDir:     filepath.Join(t.TempDir(), "updates"),
		MovieCacheDir: filepath.Join(t.TempDir(), "compat"),
		GitHub:        newTestGH(srv, false),
		Now:           func() time.Time { return now },
	})
	defer svc.Close()

	st := svc.CheckNow(context.Background())
	if st.State != StateUpdateAvailable || st.TargetVersion != "1.4.0" || !st.Fresh || !st.PolicyVerified {
		t.Fatalf("unexpected status: %+v", st)
	}
	if st.MandatoryBlockEnabled || st.InstallerEnabled {
		t.Fatalf("Phase 1 must keep install and mandatory block disabled: %+v", st)
	}
	if err := svc.Install(context.Background(), "fake.exe", ReleaseEntry{}); !errors.Is(err, ErrInstallDisabled) {
		t.Fatalf("expected ErrInstallDisabled, got %v", err)
	}
}

func TestAlreadyUpToDateAndNoDowngradeOnDeletedRelease(t *testing.T) {
	pub, priv := mustKeypair(t)
	now := time.Now().UTC()
	artifact := []byte("v1.2.0")
	digest := sha256Hex(artifact)
	env := signPolicy(t, "root-1", priv, samplePolicy(2, now, []ReleaseEntry{
		sampleRelease("1.2.0", "stable", "https://github.com/"+DefaultGitHubOwner+"/"+DefaultGitHubRepo+"/releases/download/v1.2.0/a.exe", digest, int64(len(artifact))),
	}))
	envBytes, _ := json.Marshal(env)
	var srv *httptest.Server
	srv = testGHServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/releases") {
			_ = json.NewEncoder(w).Encode([]githubRelease{{TagName: "v1.2.0", Assets: []githubAsset{{Name: PolicyAssetName, BrowserDownloadURL: srv.URL + "/p.json", Size: int64(len(envBytes))}}}})
			return
		}
		_, _ = w.Write(envBytes)
	})
	svc := Open(Config{
		Installed:  baseInstalled("1.3.0"), // Installed newer than remaining release (e.g. deleted release).
		TrustStore: newTestTrust(pub, "root-1"),
		UpdateDir:  filepath.Join(t.TempDir(), "u"),
		GitHub:     newTestGH(srv, false),
		Now:        func() time.Time { return now },
	})
	defer svc.Close()
	st := svc.CheckNow(context.Background())
	if st.State != StateUpToDate {
		t.Fatalf("must never downgrade when installed > listed release: %+v", st)
	}
}

func TestOfflineTimeoutAndNoReleases(t *testing.T) {
	pub, priv := mustKeypair(t)
	now := time.Now().UTC()
	tmp := t.TempDir()
	uDir := filepath.Join(tmp, "updates")
	artifact := []byte("v1.4.0")
	digest := sha256Hex(artifact)
	env := signPolicy(t, "root-1", priv, samplePolicy(3, now, []ReleaseEntry{
		sampleRelease("1.4.0", "stable", "https://github.com/"+DefaultGitHubOwner+"/"+DefaultGitHubRepo+"/releases/download/v1.4.0/a.exe", digest, int64(len(artifact))),
	}))
	envBytes, _ := json.Marshal(env)

	// 1. Prime cache while online.
	var onlineSrv *httptest.Server
	onlineSrv = testGHServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/releases") {
			_ = json.NewEncoder(w).Encode([]githubRelease{{TagName: "v1.4.0", Assets: []githubAsset{{Name: PolicyAssetName, BrowserDownloadURL: onlineSrv.URL + "/p.json", Size: int64(len(envBytes))}}}})
			return
		}
		_, _ = w.Write(envBytes)
	})
	s1 := Open(Config{Installed: baseInstalled("1.2.0"), TrustStore: newTestTrust(pub, "root-1"), UpdateDir: uDir, GitHub: newTestGH(onlineSrv, false), Now: func() time.Time { return now }})
	if got := s1.CheckNow(context.Background()); got.State != StateUpdateAvailable || !got.Fresh {
		t.Fatalf("prime failed: %+v", got)
	}
	s1.Close()

	// 2. Restart offline -> loads cached verified metadata honestly as non-fresh.
	deadClient := newDefaultGitHubClient("http://127.0.0.1:1", DefaultGitHubOwner, DefaultGitHubRepo, false)
	deadClient.AllowInsecureTestHosts = true
	deadClient.HTTP.Timeout = 200 * time.Millisecond
	s2 := Open(Config{Installed: baseInstalled("1.2.0"), TrustStore: newTestTrust(pub, "root-1"), UpdateDir: uDir, GitHub: deadClient, Now: func() time.Time { return now }})
	defer s2.Close()
	if got := s2.Status(); got.Fresh || !got.PolicyVerified || got.TargetVersion != "1.4.0" {
		t.Fatalf("cached offline load wrong: %+v", got)
	}
	if got := s2.CheckNow(context.Background()); got.State != StateUpdateAvailable || got.Fresh || got.Source != SourceCache {
		t.Fatalf("offline check should stay stale cache target: %+v", got)
	}

	// 3. Timeout on slow GitHub endpoint.
	slowSrv := testGHServer(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(400 * time.Millisecond)
		w.WriteHeader(200)
	})
	slowGH := newTestGH(slowSrv, false)
	slowGH.HTTP.Timeout = 80 * time.Millisecond
	s3 := Open(Config{Installed: baseInstalled("1.2.0"), TrustStore: newTestTrust(pub, "root-1"), UpdateDir: filepath.Join(t.TempDir(), "u3"), GitHub: slowGH, Now: func() time.Time { return now }})
	defer s3.Close()
	if got := s3.CheckNow(context.Background()); got.State != StateOffline || got.Fresh {
		t.Fatalf("timeout expected offline state: %+v", got)
	}

	// 4. No GitHub releases yet (404 and []).
	for _, code := range []int{http.StatusNotFound, http.StatusOK} {
		emptySrv := testGHServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(code)
			if code == 200 {
				_, _ = w.Write([]byte("[]"))
			}
		})
		s4 := Open(Config{Installed: baseInstalled("0.1.0"), TrustStore: newTestTrust(pub, "root-1"), UpdateDir: filepath.Join(t.TempDir(), "u4"), GitHub: newTestGH(emptySrv, false), Now: func() time.Time { return now }})
		got := s4.CheckNow(context.Background())
		s4.Close()
		if got.State != StateNoReleases || got.Fresh {
			t.Fatalf("code=%d expected no-releases, got %+v", code, got)
		}
	}
}

func TestInvalidSignatureRollbackRevocationAndForwardRollback(t *testing.T) {
	pub, priv := mustKeypair(t)
	_, roguePriv := mustKeypair(t)
	now := time.Now().UTC()
	artifact := []byte("installer-bytes")
	digest := sha256Hex(artifact)
	ts := newTestTrust(pub, "root-1")
	dlBase := "https://github.com/" + DefaultGitHubOwner + "/" + DefaultGitHubRepo + "/releases/download/"

	// Invalid signature (signed by rogue key).
	rogue := signPolicy(t, "root-1", roguePriv, samplePolicy(10, now, []ReleaseEntry{sampleRelease("2.0.0", "stable", dlBase+"v2.0.0/a.exe", digest, int64(len(artifact)))}))
	if _, err := ts.VerifyEnvelope(rogue, LocalState{}, now, false); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature, got %v", err)
	}
	// Unknown key ID.
	unknown := signPolicy(t, "root-99", priv, samplePolicy(10, now, nil))
	if _, err := ts.VerifyEnvelope(unknown, LocalState{}, now, false); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("expected ErrUnknownKey, got %v", err)
	}
	// Tampered payload bytes.
	valid := signPolicy(t, "root-1", priv, samplePolicy(10, now, nil))
	tampered := valid
	tampered.Payload = bytes.ReplaceAll(append([]byte(nil), valid.Payload...), []byte("10"), []byte("11"))
	if _, err := ts.VerifyEnvelope(tampered, LocalState{}, now, false); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("tampered payload must fail signature: %v", err)
	}
	// Anti-rollback sequence rejection.
	older := signPolicy(t, "root-1", priv, samplePolicy(4, now, nil))
	if _, err := ts.VerifyEnvelope(older, LocalState{HighestSequence: 5}, now, false); !errors.Is(err, ErrRollbackSequence) {
		t.Fatalf("expected ErrRollbackSequence, got %v", err)
	}
	// Expired policy rejected when allowExpired=false.
	expPol := samplePolicy(12, now.Add(-48*time.Hour), nil)
	expired := signPolicy(t, "root-1", priv, expPol)
	if _, err := ts.VerifyEnvelope(expired, LocalState{}, now, false); !errors.Is(err, ErrExpiredPolicy) {
		t.Fatalf("expected ErrExpiredPolicy, got %v", err)
	}

	// Revoked v1.3 + forward rollback v1.4 (never downgrades to v1.2).
	revEnv := signPolicy(t, "root-1", priv, samplePolicy(8, now, []ReleaseEntry{
		sampleRelease("1.2.0", "stable", dlBase+"v1.2.0/a.exe", digest, int64(len(artifact))),
		sampleRelease("1.3.0", "stable", dlBase+"v1.3.0/a.exe", digest, int64(len(artifact))),
		sampleRelease("1.4.0", "stable", dlBase+"v1.4.0/a.exe", digest, int64(len(artifact))),
	}, Revocation{Version: "1.3.0", Reason: "Audio sync defect", RevokedAt: now.Format(time.RFC3339)}))
	revBytes, _ := json.Marshal(revEnv)
	var srv *httptest.Server
	srv = testGHServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/releases") {
			_ = json.NewEncoder(w).Encode([]githubRelease{{TagName: "v1.4.0", Assets: []githubAsset{{Name: PolicyAssetName, BrowserDownloadURL: srv.URL + "/p.json", Size: int64(len(revBytes))}}}})
			return
		}
		_, _ = w.Write(revBytes)
	})
	svc := Open(Config{Installed: baseInstalled("1.3.0"), TrustStore: ts, UpdateDir: filepath.Join(t.TempDir(), "u"), GitHub: newTestGH(srv, false), Now: func() time.Time { return now }})
	defer svc.Close()
	st := svc.CheckNow(context.Background())
	if st.State != StateRevoked || !st.InstalledRevoked || st.TargetVersion != "1.4.0" {
		t.Fatalf("expected revoked v1.3 -> forward rollback v1.4, got %+v", st)
	}
}

func TestAssetChecksumFakeLANPeerAndURLPinning(t *testing.T) {
	data := []byte("verified-installer-payload")
	goodHash := sha256Hex(data)
	if err := VerifyAssetDigest(bytes.NewReader(data), goodHash, int64(len(data))); err != nil {
		t.Fatalf("valid digest failed: %v", err)
	}
	if err := VerifyAssetDigest(bytes.NewReader([]byte("tampered-installer-payload")), goodHash, int64(len(data))); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("expected ErrDigestMismatch, got %v", err)
	}
	if err := VerifyAssetDigest(bytes.NewReader(data[:4]), goodHash, int64(len(data))); !errors.Is(err, ErrSizeMismatch) {
		t.Fatalf("expected ErrSizeMismatch, got %v", err)
	}

	// Production TrustStore pins GitHub HTTPS release URLs only (blocks HTTP / foreign hosts / open redirects).
	pub, priv := mustKeypair(t)
	now := time.Now().UTC()
	prodTS := TrustStore{Keys: map[string]ed25519.PublicKey{"root-1": pub}}
	badURL := signPolicy(t, "root-1", priv, samplePolicy(1, now, []ReleaseEntry{
		sampleRelease("1.4.0", "stable", "https://evil.example/VibeSync.exe", goodHash, int64(len(data))),
	}))
	if _, err := prodTS.VerifyEnvelope(badURL, LocalState{}, now, false); !errors.Is(err, ErrUntrustedAssetURL) {
		t.Fatalf("foreign asset URL must be rejected, got %v", err)
	}
	httpURL := signPolicy(t, "root-1", priv, samplePolicy(1, now, []ReleaseEntry{
		sampleRelease("1.4.0", "stable", "http://github.com/"+DefaultGitHubOwner+"/"+DefaultGitHubRepo+"/releases/download/v1.4.0/a.exe", goodHash, int64(len(data))),
	}))
	if _, err := prodTS.VerifyEnvelope(httpURL, LocalState{}, now, false); !errors.Is(err, ErrUntrustedAssetURL) {
		t.Fatalf("plain HTTP asset URL must be rejected, got %v", err)
	}

	// Fake LAN advertisement (v999.0.0 with no signed policy or mismatched policy) must be rejected.
	installed := baseInstalled("1.2.0")
	if _, err := prodTS.ValidatePeerAdvertisement(PeerAdvertisement{
		PeerID: "evil", AppVersion: "999.0.0", Platform: "windows", Arch: "amd64",
	}, installed, LocalState{}, now); !errors.Is(err, ErrUntrustedPeerClaim) {
		t.Fatalf("unsigned v999 claim must be rejected, got %v", err)
	}
	signed14 := signPolicy(t, "root-1", priv, samplePolicy(2, now, []ReleaseEntry{
		sampleRelease("1.4.0", "stable", "https://github.com/"+DefaultGitHubOwner+"/"+DefaultGitHubRepo+"/releases/download/v1.4.0/a.exe", goodHash, int64(len(data))),
	}))
	if _, err := prodTS.ValidatePeerAdvertisement(PeerAdvertisement{
		PeerID: "evil", AppVersion: "999.0.0", Platform: "windows", Arch: "amd64", Policy: &signed14,
	}, installed, LocalState{}, now); !errors.Is(err, ErrUntrustedPeerClaim) {
		t.Fatalf("spoofed v999 claim with valid v1.4 policy must be rejected, got %v", err)
	}
	if _, err := prodTS.ValidatePeerAdvertisement(PeerAdvertisement{
		PeerID: "good", AppVersion: "1.4.0", Platform: "windows", Arch: "amd64", HasCachedAsset: true, CachedVersion: "1.4.0", Policy: &signed14,
	}, installed, LocalState{}, now); err != nil {
		t.Fatalf("valid signed LAN peer advertisement rejected: %v", err)
	}
}

func TestKeyRotationSeparateDirAndRaceSafety(t *testing.T) {
	oldPub, oldPriv := mustKeypair(t)
	newPub, _ := mustKeypair(t)
	now := time.Now().UTC()
	newPubB64 := base64.StdEncoding.EncodeToString(newPub)
	eff := now.Add(-time.Minute).Format(time.RFC3339)
	exp := now.Add(time.Hour).Format(time.RFC3339)
	msg := "rotate:root-2:" + newPubB64 + ":" + eff + ":" + exp
	kr := KeyRotation{
		NewKeyID:     "root-2",
		NewPublicKey: newPubB64,
		EffectiveAt:  eff,
		ExpiresAt:    exp,
		Signature:    base64.StdEncoding.EncodeToString(ed25519.Sign(oldPriv, []byte(msg))),
	}
	if err := VerifyKeyRotation(oldPub, kr, now); err != nil {
		t.Fatalf("valid key rotation rejected: %v", err)
	}
	kr.NewKeyID = "root-3"
	if err := VerifyKeyRotation(oldPub, kr, now); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("tampered rotation must fail: %v", err)
	}

	// Update dir must never overlap movie compat cache dir.
	movieDir := filepath.Join(t.TempDir(), "compat")
	if err := ValidateSeparateDir(movieDir, movieDir); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("identical update/movie dir must be rejected: %v", err)
	}
	if err := ValidateSeparateDir(filepath.Join(movieDir, "nested"), movieDir); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("nested update dir inside movie cache must be rejected: %v", err)
	}

	// Concurrent StartAsync / Status / CheckNow / Close under -race.
	srv := testGHServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	svc := Open(Config{
		Installed:     baseInstalled("0.1.0"),
		TrustStore:    newTestTrust(oldPub, "root-1"),
		UpdateDir:     filepath.Join(t.TempDir(), "updates"),
		MovieCacheDir: movieDir,
		GitHub:        newTestGH(srv, false),
		Cooldown:      5 * time.Millisecond,
	})
	svc.StartAsync()
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = svc.Status()
			_ = svc.CheckNow(context.Background())
			_ = svc.EvaluateRoomCompatibility(nil)
		}()
	}
	wg.Wait()
	svc.Close()
}
