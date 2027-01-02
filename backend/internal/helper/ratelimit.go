package helper

import (
	"context"
	"sync"
	"time"
)

// EnforcementReport truthfully distinguishes OS-enforced hard limits from
// application-layer rate limiters (FR-166).
type EnforcementReport struct {
	CPUHardEnforced       bool   `json:"cpuHardEnforced"`
	RAMHardEnforced       bool   `json:"ramHardEnforced"`
	UploadKernelEnforced  bool   `json:"uploadKernelEnforced"`
	UploadAppLimiterReady bool   `json:"uploadAppLimiterReady"`
	CPUCapPercent         int    `json:"cpuCapPercent"`
	RAMCapBytes           int64  `json:"ramCapBytes"`
	UploadCapMbps         int    `json:"uploadCapMbps"`
	Mechanism             string `json:"mechanism"`
	Notes                 string `json:"notes"`
}

// UploadRateLimiter enforces an in-process byte-per-second token bucket ceiling
// (e.g. 50 Mbps = 6,250,000 bytes/s) for future helper relay streams where OS
// Job Objects do not reliably cap loopback/LAN upload rates.
type UploadRateLimiter struct {
	mu        sync.Mutex
	rateBps   float64 // bytes per second
	burst     float64 // max buffered bytes
	tokens    float64
	lastCheck time.Time
}

// NewUploadRateLimiter constructs a token-bucket limiter for maxMbps megabits/second.
func NewUploadRateLimiter(maxMbps int) *UploadRateLimiter {
	if maxMbps <= 0 {
		maxMbps = SystemAMaxUploadMbps
	}
	rateBps := float64(maxMbps) * 1_000_000.0 / 8.0
	burst := rateBps / 4.0 // 250 ms burst ceiling prevents multi-second spikes
	if burst < 64*1024 {
		burst = 64 * 1024
	}
	return &UploadRateLimiter{
		rateBps:   rateBps,
		burst:     burst,
		tokens:    burst,
		lastCheck: time.Now(),
	}
}

// RateBps returns the configured ceiling in bytes per second.
func (l *UploadRateLimiter) RateBps() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return int64(l.rateBps)
}

func (l *UploadRateLimiter) refillLocked(now time.Time) {
	if now.After(l.lastCheck) {
		elapsed := now.Sub(l.lastCheck).Seconds()
		l.tokens += elapsed * l.rateBps
		if l.tokens > l.burst {
			l.tokens = l.burst
		}
		l.lastCheck = now
	}
}

// Allow consumes n bytes if immediately available within the token bucket.
func (l *UploadRateLimiter) Allow(n int, now time.Time) bool {
	if n <= 0 {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.refillLocked(now)
	if float64(n) > l.tokens {
		return false
	}
	l.tokens -= float64(n)
	return true
}

// Wait blocks until the full n bytes are permitted or ctx is cancelled.
// Requests larger than the burst window are paced cleanly in burst-sized chunks.
func (l *UploadRateLimiter) Wait(ctx context.Context, n int) error {
	if n <= 0 {
		return nil
	}
	rem := float64(n)
	for rem > 0 {
		l.mu.Lock()
		chunk := rem
		if chunk > l.burst {
			chunk = l.burst
		}
		l.refillLocked(time.Now())
		if l.tokens >= chunk {
			l.tokens -= chunk
			rem -= chunk
			l.mu.Unlock()
			continue
		}
		waitSec := (chunk - l.tokens) / l.rateBps
		l.mu.Unlock()
		timer := time.NewTimer(time.Duration(waitSec * float64(time.Second)))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return nil
}
