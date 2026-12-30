package updater

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func primeServiceWithServer(
	t *testing.T,
	assetBody []byte,
	assetSHA string,
	assetSize int64,
	assetHandler http.HandlerFunc,
	cfgFn func(*Config),
) (*Service, *httptest.Server, string) {
	t.Helper()
	pub, priv := mustKeypair(t)
	now := time.Now().UTC()
	var srv *httptest.Server
	srv = testGHServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/releases"):
			env := signPolicy(t, "root-1", priv, samplePolicy(10, now, []ReleaseEntry{
				sampleRelease("1.2.0", "stable", srv.URL+"/download/VibeSync-Setup-1.2.0.exe", assetSHA, assetSize),
			}))
			envBytes, _ := json.Marshal(env)
			_ = json.NewEncoder(w).Encode([]githubRelease{{
				TagName: "v1.2.0",
				Assets:  []githubAsset{{Name: PolicyAssetName, BrowserDownloadURL: srv.URL + "/policy.json", Size: int64(len(envBytes))}},
			}})
		case r.URL.Path == "/policy.json":
			env := signPolicy(t, "root-1", priv, samplePolicy(10, now, []ReleaseEntry{
				sampleRelease("1.2.0", "stable", srv.URL+"/download/VibeSync-Setup-1.2.0.exe", assetSHA, assetSize),
			}))
			_ = json.NewEncoder(w).Encode(env)
		case r.URL.Path == "/download/VibeSync-Setup-1.2.0.exe":
			if assetHandler != nil {
				assetHandler(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(assetBody)
		default:
			http.NotFound(w, r)
		}
	})
	updateDir := filepath.Join(t.TempDir(), "updates")
	cfg := Config{
		Installed:      baseInstalled("0.1.0"),
		TrustStore:     newTestTrust(pub, "root-1"),
		UpdateDir:      updateDir,
		MovieCacheDir:  filepath.Join(t.TempDir(), "compat"),
		GitHub:         newTestGH(srv, false),
		DownloadClient: srv.Client(),
		Now:            func() time.Time { return now },
	}
	if cfgFn != nil {
		cfgFn(&cfg)
	}
	svc := Open(cfg)
	t.Cleanup(svc.Close)
	if st := svc.CheckNow(context.Background()); st.State != StateUpdateAvailable || !st.Fresh {
		t.Fatalf("expected fresh update-available, got %+v", st)
	}
	return svc, srv, updateDir
}

func assertNoPartFiles(t *testing.T, updateDir string) {
	t.Helper()
	entries, err := os.ReadDir(StageDir(updateDir))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, e := range entries {
		t.Fatalf("leftover partial file in staging dir: %s", e.Name())
	}
}

func TestStageUpdateHappyPathAndActiveRoomDeferral(t *testing.T) {
	payload := []byte("MZ-synthetic-installer-payload-0123456789")
	digest := sha256Hex(payload)
	var active atomic.Bool
	active.Store(true)
	var installCalls atomic.Int32

	svc, _, updateDir := primeServiceWithServer(t, payload, digest, int64(len(payload)), nil, func(cfg *Config) {
		cfg.Installer = stubInstaller{enabled: true, onInstall: func() { installCalls.Add(1) }}
		cfg.ActiveRoomFn = func() (bool, bool) { return active.Load(), active.Load() }
		cfg.DiskFreeFn = func(string) (uint64, error) { return 512 * 1024 * 1024, nil }
	})

	st, err := svc.StageUpdate(context.Background())
	if err != nil {
		t.Fatalf("StageUpdate failed: %v", err)
	}
	if st.StageState != StageStaged || st.StagedVersion != "1.2.0" || !st.ActiveRoom || !st.InstallAfterMovie {
		t.Fatalf("unexpected staged status: %+v", st)
	}
	assertNoPartFiles(t, updateDir)

	// Active room must refuse install without explicit confirmShutdown=true.
	if _, err := svc.PrepareAndLaunchInstall(context.Background(), false); !errors.Is(err, ErrActiveRoom) {
		t.Fatalf("expected ErrActiveRoom, got %v", err)
	}
	if installCalls.Load() != 0 {
		t.Fatal("installer must not run while active room blocks install")
	}

	// Explicit confirmation permits handoff.
	st, err = svc.PrepareAndLaunchInstall(context.Background(), true)
	if err != nil {
		t.Fatalf("confirmed install handoff failed: %v", err)
	}
	if st.StageState != StageInstalling || installCalls.Load() != 1 {
		t.Fatalf("expected StageInstalling and 1 call, got %+v calls=%d", st, installCalls.Load())
	}
}

type stubInstaller struct {
	enabled   bool
	onInstall func()
}

func (s stubInstaller) Enabled() bool { return s.enabled }
func (s stubInstaller) Install(context.Context, string, ReleaseEntry) error {
	if s.onInstall != nil {
		s.onInstall()
	}
	return nil
}

func TestStageUpdateFailureRecovery(t *testing.T) {
	payload := []byte("valid-installer-bytes-for-failure-tests")
	digest := sha256Hex(payload)

	// 1. Interrupted download (connection hijacked/closed mid-stream) cleans .part file.
	svc1, _, dir1 := primeServiceWithServer(t, payload, digest, int64(len(payload)), func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "39")
		_, _ = w.Write(payload[:10])
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		if hj, ok := w.(http.Hijacker); ok {
			if conn, _, err := hj.Hijack(); err == nil {
				_ = conn.Close()
			}
		}
	}, nil)
	if st, err := svc1.StageUpdate(context.Background()); err == nil || st.StageState != StageFailed {
		t.Fatalf("interrupted download should fail cleanly, got st=%+v err=%v", st, err)
	}
	assertNoPartFiles(t, dir1)

	// 2. Corrupted installer (same length, wrong bytes) rejected and cleaned up.
	bad := append([]byte(nil), payload...)
	bad[0] ^= 0xFF
	svc2, _, dir2 := primeServiceWithServer(t, bad, digest, int64(len(payload)), nil, nil)
	if st, err := svc2.StageUpdate(context.Background()); !errors.Is(err, ErrDigestMismatch) || st.StageState != StageFailed {
		t.Fatalf("corrupted installer expected ErrDigestMismatch, got st=%+v err=%v", st, err)
	}
	assertNoPartFiles(t, dir2)
	if entries, _ := os.ReadDir(StagedDir(dir2)); len(entries) != 0 {
		t.Fatalf("corrupted installer must never enter staged dir: %v", entries)
	}

	// 3. Insufficient disk space fails before download.
	svc3, _, dir3 := primeServiceWithServer(t, payload, digest, int64(len(payload)), nil, func(cfg *Config) {
		cfg.DiskFreeFn = func(string) (uint64, error) { return 1024, nil }
	})
	if st, err := svc3.StageUpdate(context.Background()); !errors.Is(err, ErrLowDiskSpace) || st.StageState != StageFailed {
		t.Fatalf("low disk expected ErrLowDiskSpace, got st=%+v err=%v", st, err)
	}
	assertNoPartFiles(t, dir3)

	// 4. Download cancellation deletes .part and records StageCancelled.
	started := make(chan struct{})
	svc4, _, dir4 := primeServiceWithServer(t, payload, digest, int64(len(payload)), func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload[:5])
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		close(started)
		<-r.Context().Done()
	}, nil)
	done := make(chan error, 1)
	go func() {
		_, err := svc4.StageUpdate(context.Background())
		done <- err
	}()
	<-started
	svc4.CancelStage()
	if err := <-done; !errors.Is(err, ErrDownloadCancelled) {
		t.Fatalf("expected ErrDownloadCancelled, got %v", err)
	}
	if st := svc4.Status(); st.StageState != StageCancelled {
		t.Fatalf("expected StageCancelled, got %+v", st)
	}
	assertNoPartFiles(t, dir4)

	// 5. Stale/expired cached policy refuses to stage.
	pub, priv := mustKeypair(t)
	now := time.Now().UTC()
	staleDir := filepath.Join(t.TempDir(), "stale-updates")
	stStore := newMetadataStore(staleDir)
	expPolicy := samplePolicy(9, now.Add(-48*time.Hour), []ReleaseEntry{
		sampleRelease("1.2.0", "stable", "https://github.com/"+DefaultGitHubOwner+"/"+DefaultGitHubRepo+"/releases/download/v1.2.0/a.exe", digest, int64(len(payload))),
	})
	_ = stStore.savePolicy(signPolicy(t, "root-1", priv, expPolicy))
	staleSvc := Open(Config{
		Installed:  baseInstalled("0.1.0"),
		TrustStore: newTestTrust(pub, "root-1"),
		UpdateDir:  staleDir,
		Now:        func() time.Time { return now },
	})
	defer staleSvc.Close()
	if _, err := staleSvc.StageUpdate(context.Background()); !errors.Is(err, ErrPolicyNotFresh) {
		t.Fatalf("stale policy must refuse StageUpdate, got %v", err)
	}
}

func TestLoadAndValidateHandoffRejectsUnsafeSpecs(t *testing.T) {
	tmp := t.TempDir()
	stagedDir := filepath.Join(tmp, "staged")
	installDir := filepath.Join(tmp, "app")
	valid := HandoffSpec{
		ParentPID:         os.Getpid(),
		InstallerPath:     filepath.Join(stagedDir, "1.2.0-abcdef.exe"),
		StagedDir:         stagedDir,
		ExpectedSHA256:    strings.Repeat("a", 64),
		ExpectedSizeBytes: 1234,
		ExpectedVersion:   "1.2.0",
		InstallDir:        installDir,
		AppExeName:        "VibeSync.exe",
		ResultPath:        filepath.Join(tmp, "install-result.json"),
	}
	write := func(name string, obj any) string {
		p := filepath.Join(tmp, name)
		b, _ := json.Marshal(obj)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if _, err := LoadAndValidateHandoff(write("ok.json", valid)); err != nil {
		t.Fatalf("valid handoff rejected: %v", err)
	}
	trav := valid
	trav.InstallerPath = filepath.Join(tmp, "outside.exe")
	if _, err := LoadAndValidateHandoff(write("trav.json", trav)); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("path traversal outside staged dir must fail, got %v", err)
	}
	notExe := valid
	notExe.InstallerPath = filepath.Join(stagedDir, "1.2.0.bat")
	if _, err := LoadAndValidateHandoff(write("bat.json", notExe)); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("non-exe installer must fail, got %v", err)
	}
	badExeName := valid
	badExeName.AppExeName = `..\evil.exe`
	if _, err := LoadAndValidateHandoff(write("badapp.json", badExeName)); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("appExeName traversal must fail, got %v", err)
	}
	badSHA := valid
	badSHA.ExpectedSHA256 = "not-a-sha"
	if _, err := LoadAndValidateHandoff(write("badsha.json", badSHA)); !errors.Is(err, ErrInvalidPolicy) {
		t.Fatalf("invalid SHA must fail, got %v", err)
	}
	relPath := valid
	relPath.InstallDir = "relative/dir"
	if _, err := LoadAndValidateHandoff(write("rel.json", relPath)); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("relative installDir must fail, got %v", err)
	}
	unknownPath := filepath.Join(tmp, "unknown.json")
	_ = os.WriteFile(unknownPath, []byte(`{"extra":true}`), 0o600)
	if _, err := LoadAndValidateHandoff(unknownPath); err == nil {
		t.Fatal("unknown handoff fields must be rejected")
	}
}

func TestWaitForPIDExitTimesOutOnLiveProcess(t *testing.T) {
	if err := WaitForPIDExit(os.Getpid(), 120*time.Millisecond); err == nil {
		t.Fatal("expected timeout waiting for current live PID")
	}
}
