//go:build !windows

package helper

import "sync"

// NoopLimiter implements ResourceLimiterAdapter on non-Windows platforms without
// falsely claiming OS-enforced CPU/RAM/network limits.
type NoopLimiter struct {
	mu            sync.Mutex
	appliedCaps   ResourceCaps
	uploadLimiter *UploadRateLimiter
}

func NewPlatformLimiter() *NoopLimiter {
	return &NoopLimiter{
		appliedCaps:   SystemACaps(),
		uploadLimiter: NewUploadRateLimiter(SystemAMaxUploadMbps),
	}
}

func (n *NoopLimiter) ApplySystemACaps(caps ResourceCaps) error {
	if caps.MaxCPUPercent <= 0 || caps.MaxCPUPercent > SystemAMaxCPUPercent ||
		caps.MaxRAMBytes <= 0 || caps.MaxRAMBytes > SystemAMaxRAMBytes ||
		caps.MaxUploadMbps <= 0 || caps.MaxUploadMbps > SystemAMaxUploadMbps {
		return ErrCapExceeded
	}
	n.mu.Lock()
	n.appliedCaps = caps
	n.uploadLimiter = NewUploadRateLimiter(caps.MaxUploadMbps)
	n.mu.Unlock()
	return nil
}

func (n *NoopLimiter) Release() error { return nil }

func (n *NoopLimiter) Report() EnforcementReport {
	n.mu.Lock()
	caps := n.appliedCaps
	n.mu.Unlock()
	return EnforcementReport{
		UploadAppLimiterReady: true,
		CPUCapPercent:         caps.MaxCPUPercent,
		RAMCapBytes:           caps.MaxRAMBytes,
		UploadCapMbps:         caps.MaxUploadMbps,
		Mechanism:             "token-bucket-only",
		Notes:                 "Non-Windows platform; concrete OS CPU/RAM enforcement adapters remain planned.",
	}
}
