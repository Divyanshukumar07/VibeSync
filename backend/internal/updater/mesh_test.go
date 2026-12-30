package updater

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func seedPolicyAndInstaller(
	t *testing.T,
	s *Service,
	env SignedPolicyEnvelope,
	entry ReleaseEntry,
	body []byte,
	seq uint64,
) CachedPackage {
	t.Helper()
	vp, err := s.trust.VerifyEnvelope(env, LocalState{}, s.now(), false)
	if err != nil {
		t.Fatalf("seed verify failed: %v", err)
	}
	s.mu.Lock()
	s.cached = vp
	s.state.HighestSequence = seq
	s.state.LastPayloadHash = vp.PayloadHash
	s.mu.Unlock()
	tmpFile := filepath.Join(t.TempDir(), "seed-"+normalizeVer(entry.Version)+".exe")
	if err := os.WriteFile(tmpFile, body, 0o600); err != nil {
		t.Fatal(err)
	}
	cp, err := s.SeedVerifiedPackage(context.Background(), tmpFile, entry, seq)
	if err != nil {
		t.Fatalf("seed package failed: %v", err)
	}
	return cp
}

func makeSyntheticChunkServer(t *testing.T, svc *Service, token string, onRange func(offset int64, w http.ResponseWriter, r *http.Request) bool) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/update/peer/advert", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_ = json.NewEncoder(w).Encode(svc.PeerAdvertisement())
	})
	mux.HandleFunc("GET /api/update/peer/package/{pkgId}", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		f, pkg, rel, err := svc.OpenPackageForPeer(r.PathValue("pkgId"))
		if err != nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		defer rel()
		defer f.Close()
		var start, end int64 = 0, pkg.SizeBytes - 1
		if hdr := r.Header.Get("Range"); strings.HasPrefix(hdr, "bytes=") {
			parts := strings.SplitN(strings.TrimPrefix(hdr, "bytes="), "-", 2)
			start, _ = strconv.ParseInt(parts[0], 10, 64)
			if parts[1] != "" {
				end, _ = strconv.ParseInt(parts[1], 10, 64)
			}
			if end >= pkg.SizeBytes {
				end = pkg.SizeBytes - 1
			}
		}
		if onRange != nil && onRange(start, w, r) {
			return
		}
		length := end - start + 1
		w.Header().Set("ETag", `"`+pkg.SHA256+`"`)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, pkg.SizeBytes))
		w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = f.Seek(start, 0)
		buf := make([]byte, length)
		_, _ = f.Read(buf)
		_, _ = w.Write(buf)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestLANMeshConvergenceResumeAndActiveMovieDeferral(t *testing.T) {
	pub, priv := mustKeypair(t)
	now := time.Now().UTC()
	// > 1.5 MiB installer forces multiple resumable Range chunks.
	payload := bytes.Repeat([]byte("VibeSync-v1.4.0-chunk-data-01234"), 50*1024)
	digest := sha256Hex(payload)
	dlURL := "https://github.com/" + DefaultGitHubOwner + "/" + DefaultGitHubRepo + "/releases/download/v1.4.0/VibeSync-Setup-1.4.0.exe"
	entry := sampleRelease("1.4.0", "stable", dlURL, digest, int64(len(payload)))
	env := signPolicy(t, "root-1", priv, samplePolicy(10, now, []ReleaseEntry{entry}))

	// Peer A is already updated to v1.4.0 and retains verified v1.4.0 installer.
	peerA := Open(Config{
		Installed:            baseInstalled("1.4.0"),
		TrustStore:           newTestTrust(pub, "root-1"),
		UpdateDir:            filepath.Join(t.TempDir(), "a-updates"),
		MovieCacheDir:        filepath.Join(t.TempDir(), "a-compat"),
		PeerName:             "Host-PC",
		AllowLANTestLoopback: true,
		Now:                  func() time.Time { return now },
	})
	defer peerA.Close()
	seedPolicyAndInstaller(t, peerA, env, entry, payload, 10)
	tok := peerA.IssuePeerSession()

	// Drop the very first attempt at offset 1 MiB once, forcing retry & Range resume.
	var droppedOnce atomic.Bool
	var sawResumeOffset atomic.Bool
	srv := makeSyntheticChunkServer(t, peerA, tok, func(offset int64, w http.ResponseWriter, r *http.Request) bool {
		if offset == lanChunkBytes {
			sawResumeOffset.Store(true)
			if droppedOnce.CompareAndSwap(false, true) {
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						_ = conn.Close()
						return true
					}
				}
			}
		}
		return false
	})

	// Peer B is offline on v1.3.0 with an active movie playing.
	peerB := Open(Config{
		Installed:            baseInstalled("1.3.0"),
		TrustStore:           newTestTrust(pub, "root-1"),
		UpdateDir:            filepath.Join(t.TempDir(), "b-updates"),
		MovieCacheDir:        filepath.Join(t.TempDir(), "b-compat"),
		AllowLANTestLoopback: true,
		DownloadClient:       srv.Client(),
		ActiveRoomFn:         func() (bool, bool) { return true, true },
		DiskFreeFn:           func(string) (uint64, error) { return 512 * 1024 * 1024, nil },
		Now:                  func() time.Time { return now },
	})
	defer peerB.Close()

	st, err := peerB.StageFromLANPeer(context.Background(), srv.URL, tok, "Host-PC")
	if err != nil {
		t.Fatalf("LAN convergence stage failed: %v", err)
	}
	if !sawResumeOffset.Load() || !droppedOnce.Load() {
		t.Fatal("expected chunked Range resume after mid-transfer disconnect")
	}
	if st.StageState != StageStaged || st.StagedVersion != "1.4.0" || st.Source != SourceLAN || !st.InstallAfterMovie {
		t.Fatalf("unexpected peerB staged status: %+v", st)
	}
	if st.CachedPackageCount != 1 || st.CachedPackageVersion != "1.4.0" {
		t.Fatalf("peerB must retain verified v1.4.0 package for offline re-sharing: %+v", st)
	}
	// Active movie must defer installation!
	if _, err := peerB.PrepareAndLaunchInstall(context.Background(), false); !errors.Is(err, ErrActiveRoom) {
		t.Fatalf("expected ErrActiveRoom while movie active, got %v", err)
	}
}

func TestLANMeshRejectsCorruptInvalidFakeAndRevokedPackages(t *testing.T) {
	pub, priv := mustKeypair(t)
	_, roguePriv := mustKeypair(t)
	now := time.Now().UTC()
	payload := bytes.Repeat([]byte("good-bytes"), 1024)
	digest := sha256Hex(payload)
	dlURL := "https://github.com/" + DefaultGitHubOwner + "/" + DefaultGitHubRepo + "/releases/download/v1.4.0/VibeSync-Setup-1.4.0.exe"
	entry := sampleRelease("1.4.0", "stable", dlURL, digest, int64(len(payload)))
	env := signPolicy(t, "root-1", priv, samplePolicy(10, now, []ReleaseEntry{entry}))

	peerA := Open(Config{
		Installed:            baseInstalled("1.4.0"),
		TrustStore:           newTestTrust(pub, "root-1"),
		UpdateDir:            filepath.Join(t.TempDir(), "a-upd"),
		AllowLANTestLoopback: true,
		Now:                  func() time.Time { return now },
	})
	defer peerA.Close()
	seedPolicyAndInstaller(t, peerA, env, entry, payload, 10)
	tok := peerA.IssuePeerSession()

	// 1. Corrupt bytes served by peer A -> rejected with ErrDigestMismatch, never cached.
	corruptSrv := makeSyntheticChunkServer(t, peerA, tok, func(offset int64, w http.ResponseWriter, r *http.Request) bool {
		bad := append([]byte(nil), payload...)
		bad[0] ^= 0xFF
		w.Header().Set("Content-Length", strconv.Itoa(len(bad)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(bad)
		return true
	})
	peerB := Open(Config{
		Installed:            baseInstalled("1.3.0"),
		TrustStore:           newTestTrust(pub, "root-1"),
		UpdateDir:            filepath.Join(t.TempDir(), "b-upd"),
		AllowLANTestLoopback: true,
		DownloadClient:       corruptSrv.Client(),
		Now:                  func() time.Time { return now },
	})
	defer peerB.Close()
	if _, err := peerB.StageFromLANPeer(context.Background(), corruptSrv.URL, tok, "Bad-Peer"); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("expected ErrDigestMismatch, got %v", err)
	}
	if peerB.Status().CachedPackageCount != 0 {
		t.Fatal("corrupt installer must never be retained in package cache")
	}

	// 2. Source disconnect permanently aborts cleanly.
	deadSrv := makeSyntheticChunkServer(t, peerA, tok, func(offset int64, w http.ResponseWriter, r *http.Request) bool {
		if hj, ok := w.(http.Hijacker); ok {
			if conn, _, err := hj.Hijack(); err == nil {
				_ = conn.Close()
				return true
			}
		}
		return false
	})
	if _, err := peerB.StageFromLANPeer(context.Background(), deadSrv.URL, tok, "Dead-Peer"); err == nil {
		t.Fatal("disconnect must fail")
	}

	// 3. Invalid signature / fake peer advertisement rejected before download.
	rogueEnv := signPolicy(t, "root-1", roguePriv, samplePolicy(10, now, []ReleaseEntry{entry}))
	fakeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(PeerAdvertisement{
			PeerID: "evil", AppVersion: "999.0.0", Platform: "windows", Arch: "amd64",
			HasCachedAsset: true, CachedVersion: "999.0.0", Policy: &rogueEnv,
		})
	}))
	defer fakeSrv.Close()
	if _, err := peerB.StageFromLANPeer(context.Background(), fakeSrv.URL, tok, "Evil"); !errors.Is(err, ErrUntrustedPeerClaim) {
		t.Fatalf("rogue signed policy must fail, got %v", err)
	}

	// 4. Revoked release purged and never served or advertised.
	revEnv := signPolicy(t, "root-1", priv, samplePolicy(11, now, []ReleaseEntry{entry},
		Revocation{Version: "1.4.0", Reason: "Defective build", RevokedAt: now.Format(time.RFC3339)},
	))
	vpRev, _ := peerA.trust.VerifyEnvelope(revEnv, LocalState{}, now, false)
	peerA.mu.Lock()
	peerA.cached = vpRev
	removed := peerA.packages.purgeRevoked(vpRev.Policy.Revocations)
	peerA.mu.Unlock()
	if removed != 1 {
		t.Fatalf("expected 1 revoked package purged, got %d", removed)
	}
	if adv := peerA.PeerAdvertisement(); adv.HasCachedAsset {
		t.Fatalf("revoked package must never be advertised: %+v", adv)
	}
}

func TestVersionConvergenceRulesAndBoundedCacheEviction(t *testing.T) {
	pub, priv := mustKeypair(t)
	now := time.Now().UTC()
	dlBase := "https://github.com/" + DefaultGitHubOwner + "/" + DefaultGitHubRepo + "/releases/download/"
	pkg1 := bytes.Repeat([]byte("A"), 4096)
	pkg2 := bytes.Repeat([]byte("B"), 4096)
	pkg3 := bytes.Repeat([]byte("C"), 4096)
	e13 := sampleRelease("1.3.0", "stable", dlBase+"v1.3.0/1.3.exe", sha256Hex(pkg1), int64(len(pkg1)))
	e14 := sampleRelease("1.4.0", "stable", dlBase+"v1.4.0/1.4.exe", sha256Hex(pkg2), int64(len(pkg2)))
	e15 := sampleRelease("1.5.0", "stable", dlBase+"v1.5.0/1.5.exe", sha256Hex(pkg3), int64(len(pkg3)))

	// Bounded cache limit of 8 KiB fits at most 2 packages; storing 3rd evicts oldest non-protected.
	host := Open(Config{
		Installed:             baseInstalled("1.4.0"),
		TrustStore:            newTestTrust(pub, "root-1"),
		UpdateDir:             filepath.Join(t.TempDir(), "host-upd"),
		MaxPackageCacheBytes:  8192,
		MandatoryBlockEnabled: true, // Test-only enforcement flag.
		Now:                   func() time.Time { return now },
	})
	defer host.Close()
	env14 := signPolicy(t, "root-1", priv, samplePolicy(5, now, []ReleaseEntry{e13, e14}))
	seedPolicyAndInstaller(t, host, env14, e13, pkg1, 5)
	time.Sleep(5 * time.Millisecond)
	seedPolicyAndInstaller(t, host, env14, e14, pkg2, 5)
	time.Sleep(5 * time.Millisecond)
	env15 := signPolicy(t, "root-1", priv, samplePolicy(6, now, []ReleaseEntry{e13, e14, e15}))
	seedPolicyAndInstaller(t, host, env15, e15, pkg3, 6)
	count, total, _ := host.packages.stats()
	if count != 2 || total > 8192 {
		t.Fatalf("cache cap failed: count=%d total=%d", count, total)
	}
	if _, _, has14 := host.packages.get(MakePackageID("windows", "amd64", "1.4.0", e14.Asset.SHA256)); !has14 {
		t.Fatal("installed version v1.4.0 should be protected during eviction")
	}

	// Browser/mobile guest is never blocked even with MandatoryBlockEnabled=true.
	bc, _ := host.EvaluateJoinCompatibility(JoinClientInfo{Client: "browser"})
	if !bc.Compatible || bc.Blocked {
		t.Fatalf("browser guest must never be blocked: %+v", bc)
	}

	// Higher unapproved version v9.0.0 is NOT accepted.
	hc, _ := host.EvaluateJoinCompatibility(JoinClientInfo{Client: "desktop", AppVersion: "9.0.0", Platform: "windows", Arch: "amd64"})
	if hc.Compatible || !hc.Blocked || !strings.Contains(hc.Reason, "unapproved") {
		t.Fatalf("unapproved higher version must be blocked: %+v", hc)
	}

	// Offline matching version (both at v1.3.0 with no internet) succeeds cleanly.
	offHost := Open(Config{
		Installed:             baseInstalled("1.3.0"),
		TrustStore:            newTestTrust(pub, "root-1"),
		UpdateDir:             filepath.Join(t.TempDir(), "off-upd"),
		MandatoryBlockEnabled: true,
		Now:                   func() time.Time { return now },
	})
	defer offHost.Close()
	oc, _ := offHost.EvaluateJoinCompatibility(JoinClientInfo{Client: "desktop", AppVersion: "1.3.0", Platform: "windows", Arch: "amd64"})
	if !oc.Compatible || oc.Blocked {
		t.Fatalf("offline matching version must remain compatible: %+v", oc)
	}

	// Host at v1.4.0 with NO cached installer gives actionable mismatch message (no fake reconstruction).
	noPkgHost := Open(Config{
		Installed:             baseInstalled("1.4.0"),
		TrustStore:            newTestTrust(pub, "root-1"),
		UpdateDir:             filepath.Join(t.TempDir(), "nopkg-upd"),
		MandatoryBlockEnabled: true,
		Now:                   func() time.Time { return now },
	})
	defer noPkgHost.Close()
	mc, offer := noPkgHost.EvaluateJoinCompatibility(JoinClientInfo{Client: "desktop", AppVersion: "1.3.0", Platform: "windows", Arch: "amd64"})
	if mc.Compatible || !mc.Blocked || offer == nil || offer.Available || !strings.Contains(mc.Reason, "GitHub") {
		t.Fatalf("expected actionable no-cache mismatch, got c=%+v offer=%+v", mc, offer)
	}
}
