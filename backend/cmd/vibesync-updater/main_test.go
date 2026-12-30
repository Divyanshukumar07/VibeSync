package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"vibesync/internal/updater"
)

func TestUpdaterRejectsTamperedInstallerWithoutTouchingApp(t *testing.T) {
	tmp := t.TempDir()
	stagedDir := filepath.Join(tmp, "staged")
	installDir := filepath.Join(tmp, "app")
	if err := os.MkdirAll(stagedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(installDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(installDir, "VibeSync.exe")
	if err := os.WriteFile(sentinel, []byte("old-app"), 0o700); err != nil {
		t.Fatal(err)
	}
	badInstaller := filepath.Join(stagedDir, "1.2.0-deadbeef.exe")
	if err := os.WriteFile(badInstaller, []byte("tampered"), 0o700); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("expected-original"))
	resultPath := filepath.Join(tmp, "install-result.json")
	spec := updater.HandoffSpec{
		ParentPID:         0,
		InstallerPath:     badInstaller,
		StagedDir:         stagedDir,
		ExpectedSHA256:    hex.EncodeToString(sum[:]),
		ExpectedSizeBytes: int64(len("expected-original")),
		ExpectedVersion:   "1.2.0",
		InstallDir:        installDir,
		AppExeName:        "VibeSync.exe",
		ResultPath:        resultPath,
		NoRestart:         true,
	}
	handoffPath := filepath.Join(tmp, "handoff.json")
	b, _ := json.Marshal(spec)
	if err := os.WriteFile(handoffPath, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(handoffPath, true); err == nil {
		t.Fatal("tampered installer must fail")
	}
	gotApp, _ := os.ReadFile(sentinel)
	if string(gotApp) != "old-app" {
		t.Fatalf("existing app was modified: %q", string(gotApp))
	}
	resBytes, err := os.ReadFile(resultPath)
	if err != nil {
		t.Fatalf("expected failure install-result.json: %v", err)
	}
	var res updater.InstallResult
	if err := json.Unmarshal(resBytes, &res); err != nil || res.OK || res.Error == "" {
		t.Fatalf("unexpected install result: %+v err=%v", res, err)
	}
}
