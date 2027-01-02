//go:build windows

package helper

import (
	"errors"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsJobObjectHardEnforcementAndHostIsolation(t *testing.T) {
	wl := NewPlatformLimiter()
	defer wl.Release()

	// Reject over-cap requests.
	if err := wl.ApplySystemACaps(ResourceCaps{MaxCPUPercent: 21, MaxRAMBytes: SystemAMaxRAMBytes, MaxUploadMbps: 50}); !errors.Is(err, ErrCapExceeded) {
		t.Fatalf("expected ErrCapExceeded for 21%% CPU, got %v", err)
	}
	if err := wl.ApplySystemACaps(SystemACaps()); err != nil {
		t.Fatalf("ApplySystemACaps failed: %v", err)
	}
	snap, err := wl.QueryLimits()
	if err != nil {
		t.Fatalf("QueryLimits failed: %v", err)
	}
	wantFlags := uint32(windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_JOB_MEMORY)
	if snap.LimitFlags&wantFlags != wantFlags {
		t.Fatalf("expected KILL_ON_JOB_CLOSE | JOB_MEMORY flags, got 0x%x", snap.LimitFlags)
	}
	if snap.JobMemoryLimit != uintptr(SystemAMaxRAMBytes) {
		t.Fatalf("expected JobMemoryLimit=%d, got %d", SystemAMaxRAMBytes, snap.JobMemoryLimit)
	}
	wantCPUFlags := jobObjectCPURateControlEnable | jobObjectCPURateControlHardCap
	if snap.CPUFlags&wantCPUFlags != wantCPUFlags || snap.CPURate != 2000 {
		t.Fatalf("expected CPU hard cap 20%% (2000), got flags=0x%x rate=%d", snap.CPUFlags, snap.CPURate)
	}

	// Main process MUST NOT be attached or attachable to the helper Job Object.
	inJob, err := wl.IsProcessAttached(windows.CurrentProcess())
	if err != nil || inJob {
		t.Fatalf("main process must never be inside helper Job Object: inJob=%v err=%v", inJob, err)
	}
	if err := wl.AttachProcess(windows.CurrentProcess()); err == nil {
		t.Fatal("AttachProcess must refuse CurrentProcess()")
	}
	dup, err := windows.OpenProcess(windows.PROCESS_ALL_ACCESS, false, windows.GetCurrentProcessId())
	if err == nil {
		defer windows.CloseHandle(dup)
		if err := wl.AttachProcess(dup); err == nil {
			t.Fatal("AttachProcess must refuse duplicated handle to current process")
		}
	}

	// EnforcementReport honestly distinguishes OS-enforced CPU/RAM from token-bucket upload.
	rep := wl.Report()
	if !rep.CPUHardEnforced || !rep.RAMHardEnforced || rep.UploadKernelEnforced || !rep.UploadAppLimiterReady {
		t.Fatalf("unexpected EnforcementReport: %+v", rep)
	}
	if err := wl.Release(); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if repAfter := wl.Report(); repAfter.CPUHardEnforced || repAfter.RAMHardEnforced {
		t.Fatalf("released Job Object must report hard limits inactive: %+v", repAfter)
	}
}
