//go:build windows

package helper

import (
	"errors"
	"fmt"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	jobObjectCPURateControlEnable  uint32 = 0x1
	jobObjectCPURateControlHardCap uint32 = 0x4
)

// Exact Win32 JOBOBJECT_CPU_RATE_CONTROL_INFORMATION layout (8 bytes).
type jobObjectCPURateControlInfo struct {
	ControlFlags uint32
	CpuRate      uint32 // 1..10000 (percentage * 100)
}

// JobLimitsSnapshot holds limits read back from the Windows kernel via QueryInformationJobObject.
type JobLimitsSnapshot struct {
	LimitFlags     uint32
	JobMemoryLimit uintptr
	CPUFlags       uint32
	CPURate        uint32
}

// WindowsLimiter enforces OS-level CPU hard cap and Job Memory cap strictly on a
// dedicated helper-only Windows Job Object (never on the VibeSync host process,
// movie playback, voice, or camera). Upload bandwidth is enforced by the paired
// in-process UploadRateLimiter because Job Objects do not reliably cap loopback/LAN rates.
type WindowsLimiter struct {
	mu            sync.Mutex
	job           windows.Handle
	appliedCaps   ResourceCaps
	uploadLimiter *UploadRateLimiter
}

// NewPlatformLimiter creates the concrete Windows Job Object limiter adapter.
func NewPlatformLimiter() *WindowsLimiter {
	return &WindowsLimiter{
		uploadLimiter: NewUploadRateLimiter(SystemAMaxUploadMbps),
	}
}

// ApplySystemACaps creates (if needed) and configures the dedicated helper-only Job Object
// strictly within the fixed System A ceilings (20% CPU / 1,024 MB RAM / 50 Mbps).
func (wl *WindowsLimiter) ApplySystemACaps(caps ResourceCaps) error {
	if caps.MaxCPUPercent <= 0 || caps.MaxCPUPercent > SystemAMaxCPUPercent ||
		caps.MaxRAMBytes <= 0 || caps.MaxRAMBytes > SystemAMaxRAMBytes ||
		caps.MaxUploadMbps <= 0 || caps.MaxUploadMbps > SystemAMaxUploadMbps {
		return ErrCapExceeded
	}
	return wl.applyJobCaps(caps)
}

// ApplySystemBCaps configures the dedicated helper-only Job Object using an explicitly
// accepted System B commitment independent of System A ceilings (FR-174).
func (wl *WindowsLimiter) ApplySystemBCaps(caps ResourceCaps) error {
	if caps.MaxCPUPercent <= 0 || caps.MaxCPUPercent > 100 ||
		caps.MaxRAMBytes <= 0 || caps.MaxRAMBytes > MaxSystemBRAMBytes ||
		caps.MaxUploadMbps <= 0 || caps.MaxUploadMbps > MaxSystemBUploadMbps {
		return ErrCapExceeded
	}
	return wl.applyJobCaps(caps)
}

func (wl *WindowsLimiter) applyJobCaps(caps ResourceCaps) error {
	wl.mu.Lock()
	defer wl.mu.Unlock()
	if wl.job == 0 {
		h, err := windows.CreateJobObject(nil, nil)
		if err != nil {
			return fmt.Errorf("create helper job object: %w", err)
		}
		wl.job = h
	}
	var ext windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	ext.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_JOB_MEMORY
	ext.JobMemoryLimit = uintptr(caps.MaxRAMBytes)
	if _, err := windows.SetInformationJobObject(
		wl.job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&ext)),
		uint32(unsafe.Sizeof(ext)),
	); err != nil {
		_ = windows.CloseHandle(wl.job)
		wl.job = 0
		return fmt.Errorf("set helper job memory limit: %w", err)
	}
	cpuInfo := jobObjectCPURateControlInfo{
		ControlFlags: jobObjectCPURateControlEnable | jobObjectCPURateControlHardCap,
		CpuRate:      uint32(caps.MaxCPUPercent * 100),
	}
	if _, err := windows.SetInformationJobObject(
		wl.job,
		windows.JobObjectCpuRateControlInformation,
		uintptr(unsafe.Pointer(&cpuInfo)),
		uint32(unsafe.Sizeof(cpuInfo)),
	); err != nil {
		_ = windows.CloseHandle(wl.job)
		wl.job = 0
		return fmt.Errorf("set helper job cpu hard cap: %w", err)
	}
	wl.appliedCaps = caps
	wl.uploadLimiter = NewUploadRateLimiter(caps.MaxUploadMbps)
	return nil
}

// AttachProcess assigns a dedicated future System A helper worker process to this Job Object.
// Callers MUST NOT pass the main VibeSync desktop process handle.
func (wl *WindowsLimiter) AttachProcess(proc windows.Handle) error {
	wl.mu.Lock()
	defer wl.mu.Unlock()
	if wl.job == 0 {
		return errors.New("helper job object is not active")
	}
	if proc == 0 || proc == windows.CurrentProcess() {
		return errors.New("refusing to throttle main VibeSync process")
	}
	if pid, err := windows.GetProcessId(proc); err == nil && pid == windows.GetCurrentProcessId() {
		return errors.New("refusing to throttle main VibeSync process")
	}
	return windows.AssignProcessToJobObject(wl.job, proc)
}

// QueryLimits reads the actual enforced limits back from the Windows kernel.
func (wl *WindowsLimiter) QueryLimits() (JobLimitsSnapshot, error) {
	wl.mu.Lock()
	defer wl.mu.Unlock()
	if wl.job == 0 {
		return JobLimitsSnapshot{}, errors.New("helper job object is not active")
	}
	var ext windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	var ret uint32
	if err := windows.QueryInformationJobObject(
		wl.job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&ext)),
		uint32(unsafe.Sizeof(ext)),
		&ret,
	); err != nil {
		return JobLimitsSnapshot{}, err
	}
	var cpu jobObjectCPURateControlInfo
	if err := windows.QueryInformationJobObject(
		wl.job,
		windows.JobObjectCpuRateControlInformation,
		uintptr(unsafe.Pointer(&cpu)),
		uint32(unsafe.Sizeof(cpu)),
		&ret,
	); err != nil {
		return JobLimitsSnapshot{}, err
	}
	return JobLimitsSnapshot{
		LimitFlags:     ext.BasicLimitInformation.LimitFlags,
		JobMemoryLimit: ext.JobMemoryLimit,
		CPUFlags:       cpu.ControlFlags,
		CPURate:        cpu.CpuRate,
	}, nil
}

// UploadLimiter returns the paired in-process upload token-bucket limiter.
func (wl *WindowsLimiter) UploadLimiter() *UploadRateLimiter {
	wl.mu.Lock()
	defer wl.mu.Unlock()
	return wl.uploadLimiter
}

// Report truthfully describes OS-enforced vs application-layer limits.
func (wl *WindowsLimiter) Report() EnforcementReport {
	wl.mu.Lock()
	defer wl.mu.Unlock()
	active := wl.job != 0
	caps := wl.appliedCaps
	if caps.MaxCPUPercent == 0 {
		caps = SystemACaps()
	}
	return EnforcementReport{
		CPUHardEnforced:       active,
		RAMHardEnforced:       active,
		UploadKernelEnforced:  false,
		UploadAppLimiterReady: wl.uploadLimiter != nil,
		CPUCapPercent:         caps.MaxCPUPercent,
		RAMCapBytes:           caps.MaxRAMBytes,
		UploadCapMbps:         caps.MaxUploadMbps,
		Mechanism:             "windows-job-object+token-bucket",
		Notes:                 "CPU hard cap and job memory limit enforce on attached System A child workers only (never main VibeSync host/playback/voice/camera). 50 Mbps upload uses in-process token-bucket limiter; kernel QoS bandwidth cap is not enabled.",
	}
}

var procIsProcessInJob = windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob")

// IsProcessAttached reports whether handle is assigned to this helper Job Object.
func (wl *WindowsLimiter) IsProcessAttached(proc windows.Handle) (bool, error) {
	wl.mu.Lock()
	defer wl.mu.Unlock()
	if wl.job == 0 {
		return false, nil
	}
	var inJob uint32
	r1, _, err := procIsProcessInJob.Call(uintptr(proc), uintptr(wl.job), uintptr(unsafe.Pointer(&inJob)))
	if r1 == 0 {
		return false, err
	}
	return inJob != 0, nil
}

// Release closes the helper Job Object, terminating any attached worker processes via KILL_ON_JOB_CLOSE.
func (wl *WindowsLimiter) Release() error {
	wl.mu.Lock()
	defer wl.mu.Unlock()
	if wl.job != 0 {
		err := windows.CloseHandle(wl.job)
		wl.job = 0
		return err
	}
	return nil
}
