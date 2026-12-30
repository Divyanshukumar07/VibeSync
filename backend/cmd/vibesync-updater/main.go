// Command vibesync-updater is an internal helper spawned detached by VibeSync.exe
// to safely apply a verified Windows installer after the running app exits (SRS FR-227, FR-232, NFR-068).
// It is NOT a second user-facing application.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"vibesync/internal/updater"
	"vibesync/internal/version"
)

func main() {
	handoffPath := flag.String("handoff", "", "path to handoff JSON produced by VibeSync.exe")
	noRestart := flag.Bool("no-restart", false, "skip launching updated app after verification (test harnesses)")
	flag.Parse()
	if *handoffPath == "" {
		os.Exit(2)
	}
	if err := run(*handoffPath, *noRestart); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(handoffPath string, forceNoRestart bool) error {
	spec, err := updater.LoadAndValidateHandoff(handoffPath)
	if err != nil {
		return fmt.Errorf("invalid handoff: %w", err)
	}
	writeFail := func(msg string, code int, cancelled bool) error {
		_ = updater.SaveInstallResult(spec.ResultPath, updater.InstallResult{
			OK:              false,
			ExpectedVersion: spec.ExpectedVersion,
			Cancelled:       cancelled,
			ExitCode:        code,
			Error:           msg,
		})
		return fmt.Errorf("%s", msg)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	// Re-verify size, SHA-256, and optional Authenticode right before executing (TOCTOU defense).
	if _, err := updater.ValidateStagedFile(ctx, spec.InstallerPath, spec.ExpectedSHA256, spec.ExpectedSizeBytes, spec.RequireAuthenticode); err != nil {
		return writeFail("Installer verification failed before launch: "+err.Error(), 1, false)
	}

	// Wait for the running VibeSync process to exit cleanly; never overwrite a running executable.
	if err := updater.WaitForPIDExit(spec.ParentPID, 20*time.Second); err != nil {
		return writeFail(err.Error()+"; existing installation was left untouched.", 1, false)
	}

	scopeFlag := "/CURRENTUSER"
	for _, envKey := range []string{"ProgramFiles", "ProgramW6432"} {
		pf := strings.TrimSpace(os.Getenv(envKey))
		if pf != "" {
			if rel, rerr := filepath.Rel(strings.ToLower(filepath.Clean(pf)), strings.ToLower(filepath.Clean(spec.InstallDir))); rerr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
				scopeFlag = "/ALLUSERS"
				break
			}
		}
	}
	args := []string{
		"/SILENT",
		scopeFlag,
		"/NORESTART",
		"/CLOSEAPPLICATIONS",
		"/RESTARTAPPLICATIONS=no",
		"/DIR=" + spec.InstallDir,
	}
	if spec.SkipShortcuts {
		args = append(args, "/NOICONS")
	}
	if spec.LogPath != "" {
		args = append(args, "/LOG="+spec.LogPath)
	}
	cmd := exec.CommandContext(ctx, spec.InstallerPath, args...)
	if err := cmd.Run(); err != nil {
		exitCode := 1
		if ee, ok := err.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		}
		if exitCode == 2 || exitCode == 5 {
			return writeFail("Installation was cancelled; existing version preserved.", exitCode, true)
		}
		return writeFail(fmt.Sprintf("Installer exited with code %d; check %s.", exitCode, spec.LogPath), exitCode, false)
	}

	// Verify installed binary exists and reports expected version via -version-json health check.
	appPath := filepath.Join(spec.InstallDir, spec.AppExeName)
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer probeCancel()
	probe := exec.CommandContext(probeCtx, appPath, "-version-json")
	var out bytes.Buffer
	probe.Stdout = &out
	if err := probe.Run(); err != nil {
		return writeFail("Updated application failed post-install health probe: "+err.Error(), 1, false)
	}
	var meta version.Metadata
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &meta); err != nil || meta.AppVersion != spec.ExpectedVersion {
		return writeFail(fmt.Sprintf("Post-install version mismatch: got %q, want %q", meta.AppVersion, spec.ExpectedVersion), 1, false)
	}

	if !spec.RetainStaged {
		_ = os.Remove(spec.InstallerPath)
	}
	_ = os.Remove(handoffPath)

	_ = updater.SaveInstallResult(spec.ResultPath, updater.InstallResult{
		OK:               true,
		ExpectedVersion:  spec.ExpectedVersion,
		InstalledVersion: meta.AppVersion,
		VerifiedHealth:   true,
	})

	if !forceNoRestart && !spec.NoRestart {
		restarted := exec.Command(appPath)
		restarted.Dir = spec.InstallDir
		if err := restarted.Start(); err != nil {
			return writeFail("Installed v"+meta.AppVersion+" successfully, but automatic restart failed: "+err.Error(), 1, false)
		}
	}
	return nil
}
