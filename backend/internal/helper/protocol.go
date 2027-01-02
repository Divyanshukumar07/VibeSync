// Package helper defines the OS-neutral Systems A/B helper protocol,
// platform eligibility rules, resource caps, adapter interfaces, System A idle
// gate, and Stage 6-compatible authenticated segment-source contract.
//
// It intentionally contains zero Windows, WebView2, registry, or OS-specific
// dependencies so future native macOS/Linux clients can reuse the same room
// authority, task negotiation, and segment-source contracts without rewrites.
package helper

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

const (
	// ProtocolVersion identifies the versioned cross-platform helper schema.
	ProtocolVersion = 1

	// HelperRole is the only assignable helper role; helpers never gain owner authority (FR-180).
	HelperRole = "helper"

	// System A per-native-helper resource caps (FR-166).
	SystemAMaxCPUPercent = 20
	SystemAMaxRAMBytes   = int64(1024 * 1024 * 1024) // 1,024 MB
	SystemAMaxUploadMbps = 50

	// Bounded protocol field limits.
	MaxClientIDLen    = 64
	MaxTaskIDLen      = 64
	MaxSupportedTasks = 16
)

var (
	ErrHostOnly         = errors.New("Only the room host may change System A automatic helper policy.")
	ErrProtocolMismatch = errors.New("Incompatible helper protocol version.")
	ErrRoleForged       = errors.New("Helpers cannot claim host or owner authority.")
	ErrIneligibleClient = errors.New("This client is not eligible to run helper tasks.")
	ErrConsentRequired  = errors.New("Required helper consent has not been accepted.")
	ErrInvalidTask      = errors.New("Invalid helper task assignment.")
	ErrCapExceeded      = errors.New("Requested System A resources exceed fixed per-helper caps.")
	ErrSystemADisabled  = errors.New("System A automatic movie helpers are disabled by the host.")
)

// Platform identifies a client operating system in the OS-neutral protocol.
type Platform string

const (
	PlatformWindows Platform = "windows"
	PlatformDarwin  Platform = "darwin"
	PlatformLinux   Platform = "linux"
	PlatformAndroid Platform = "android"
	PlatformIOS     Platform = "ios"
	PlatformWeb     Platform = "web"
	PlatformUnknown Platform = "unknown"
)

// RuntimeKind distinguishes native desktop/mobile apps from browser sessions.
type RuntimeKind string

const (
	RuntimeNative  RuntimeKind = "native"
	RuntimeBrowser RuntimeKind = "browser"
)

// SystemKind distinguishes System A (automatic movie-only relay) from System B (opt-in jobs).
type SystemKind string

const (
	SystemA SystemKind = "system-a"
	SystemB SystemKind = "system-b"
)

// TaskKind enumerates bounded helper tasks carried by the shared protocol.
type TaskKind string

const (
	TaskMovieRelay TaskKind = "movie-relay"
	TaskAudioRelay TaskKind = "audio-relay"
	TaskComputeB   TaskKind = "compute-b"
)

// ResourceCaps bounds helper CPU, RAM, and upload bandwidth.
type ResourceCaps struct {
	MaxCPUPercent int   `json:"maxCpuPercent"`
	MaxRAMBytes   int64 `json:"maxRamBytes"`
	MaxUploadMbps int   `json:"maxUploadMbps"`
}

// SystemACaps returns the immutable per-native-helper caps for System A (FR-166).
func SystemACaps() ResourceCaps {
	return ResourceCaps{
		MaxCPUPercent: SystemAMaxCPUPercent,
		MaxRAMBytes:   SystemAMaxRAMBytes,
		MaxUploadMbps: SystemAMaxUploadMbps,
	}
}

// ClientDescriptor captures platform/runtime/consent metadata for helper eligibility.
type ClientDescriptor struct {
	ID                  string      `json:"id"`
	Platform            Platform    `json:"platform"`
	Runtime             RuntimeKind `json:"runtime"`
	AppVersion          string      `json:"appVersion,omitempty"`
	ProtocolVersion     int         `json:"protocolVersion"`
	SystemAConsent      bool        `json:"systemAConsent"`
	SystemBConsent      bool        `json:"systemBConsent"`
	ActiveRoom          bool        `json:"activeRoom"`
	JoinedAsParticipant bool        `json:"joinedAsParticipant"`
}

// Eligibility describes whether a client may participate in System A or System B.
type Eligibility struct {
	SystemAEligible bool   `json:"systemAEligible"`
	SystemBEligible bool   `json:"systemBEligible"`
	SchemaSupported bool   `json:"schemaSupported"`
	FuturePlatform  bool   `json:"futurePlatform,omitempty"`
	BlockedPolicy   bool   `json:"blockedPolicy,omitempty"`
	Reason          string `json:"reason"`
}

// EvaluateEligibility enforces the FR-184 / AC-090 policy matrix:
//   - Browser clients on any OS are strictly ineligible.
//   - Native Android/iOS apps are strictly ineligible unless policy changes later.
//   - Native macOS/Linux apps share the protocol schema but are marked future-only.
//   - Native Windows apps are eligible when their respective consent is accepted.
func EvaluateEligibility(c ClientDescriptor) Eligibility {
	runtime := RuntimeKind(strings.ToLower(strings.TrimSpace(string(c.Runtime))))
	platform := Platform(strings.ToLower(strings.TrimSpace(string(c.Platform))))

	if runtime == RuntimeBrowser || platform == PlatformWeb {
		return Eligibility{BlockedPolicy: true, Reason: "browser-ineligible"}
	}
	if runtime != RuntimeNative {
		return Eligibility{BlockedPolicy: true, Reason: "unknown-runtime"}
	}
	switch platform {
	case PlatformAndroid, PlatformIOS:
		return Eligibility{BlockedPolicy: true, Reason: "mobile-ineligible"}
	case PlatformDarwin, PlatformLinux:
		return Eligibility{
			SchemaSupported: true,
			FuturePlatform:  true,
			Reason:          "future-platform-release",
		}
	case PlatformWindows:
		el := Eligibility{
			SchemaSupported: true,
			SystemAEligible: c.SystemAConsent,
			SystemBEligible: c.SystemBConsent,
		}
		if !c.SystemAConsent {
			el.Reason = "system-a-consent-required"
		} else {
			el.Reason = "eligible"
		}
		return el
	default:
		return Eligibility{BlockedPolicy: true, Reason: "unknown-platform"}
	}
}

// CapabilityAnnouncement is sent by a candidate native helper during versioned negotiation.
type CapabilityAnnouncement struct {
	ProtocolVersion int              `json:"protocolVersion"`
	Role            string           `json:"role,omitempty"`
	Client          ClientDescriptor `json:"client"`
	SupportedTasks  []TaskKind       `json:"supportedTasks,omitempty"`
	MaxCaps         ResourceCaps     `json:"maxCaps"`
}

// NegotiatedCapabilities captures the host-validated outcome of capability negotiation.
type NegotiatedCapabilities struct {
	ProtocolVersion int          `json:"protocolVersion"`
	AssignedRole    string       `json:"assignedRole"`
	Eligibility     Eligibility  `json:"eligibility"`
	AllowedTasks    []TaskKind   `json:"allowedTasks,omitempty"`
	EffectiveACaps  ResourceCaps `json:"effectiveACaps"`
}

// TaskAssignment is a host-issued, bounded assignment tied to a specific room epoch and movie.
type TaskAssignment struct {
	TaskID          string       `json:"taskId"`
	ProtocolVersion int          `json:"protocolVersion"`
	System          SystemKind   `json:"system"`
	Kind            TaskKind     `json:"kind"`
	Role            string       `json:"role"`
	RoomEpoch       uint64       `json:"roomEpoch"`
	MovieID         string       `json:"movieId,omitempty"`
	Generation      uint64       `json:"generation,omitempty"`
	Caps            ResourceCaps `json:"caps"`
}

// validIdentifier bounds opaque IDs and blocks control/whitespace injection.
func validIdentifier(id string, maxLen int) bool {
	if id == "" || len(id) > maxLen || strings.TrimSpace(id) != id {
		return false
	}
	return strings.IndexFunc(id, func(r rune) bool {
		return unicode.IsControl(r) || unicode.IsSpace(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
	}) < 0 && utf8.ValidString(id)
}

// NegotiateCapabilities validates protocol version, prevents role forgery (FR-180),
// and computes host-permitted tasks without granting owner authority.
func NegotiateCapabilities(hostVersion int, ann CapabilityAnnouncement) (NegotiatedCapabilities, error) {
	if hostVersion <= 0 {
		hostVersion = ProtocolVersion
	}
	if ann.ProtocolVersion != hostVersion {
		return NegotiatedCapabilities{}, fmt.Errorf("%w: client=%d host=%d", ErrProtocolMismatch, ann.ProtocolVersion, hostVersion)
	}
	if ann.Client.ProtocolVersion != 0 && ann.Client.ProtocolVersion != hostVersion {
		return NegotiatedCapabilities{}, fmt.Errorf("%w: descriptor=%d host=%d", ErrProtocolMismatch, ann.Client.ProtocolVersion, hostVersion)
	}
	role := strings.ToLower(strings.TrimSpace(ann.Role))
	if role != "" && role != HelperRole {
		return NegotiatedCapabilities{}, ErrRoleForged
	}
	if ann.Client.ID != "" && !validIdentifier(ann.Client.ID, MaxClientIDLen) {
		return NegotiatedCapabilities{}, ErrInvalidTask
	}
	if ann.MaxCaps.MaxCPUPercent < 0 || ann.MaxCaps.MaxRAMBytes < 0 || ann.MaxCaps.MaxUploadMbps < 0 {
		return NegotiatedCapabilities{}, ErrCapExceeded
	}
	if len(ann.SupportedTasks) > MaxSupportedTasks {
		return NegotiatedCapabilities{}, ErrInvalidTask
	}
	el := EvaluateEligibility(ann.Client)
	if el.BlockedPolicy || el.FuturePlatform {
		return NegotiatedCapabilities{}, fmt.Errorf("%w: %s", ErrIneligibleClient, el.Reason)
	}
	var allowed []TaskKind
	seen := make(map[TaskKind]bool, len(ann.SupportedTasks))
	for _, tk := range ann.SupportedTasks {
		if seen[tk] {
			continue
		}
		seen[tk] = true
		switch tk {
		case TaskMovieRelay, TaskAudioRelay:
			if el.SystemAEligible || el.SystemBEligible {
				allowed = append(allowed, tk)
			}
		case TaskComputeB:
			if el.SystemBEligible {
				allowed = append(allowed, tk)
			}
		}
	}
	eff := SystemACaps()
	if ann.MaxCaps.MaxCPUPercent > 0 && ann.MaxCaps.MaxCPUPercent < eff.MaxCPUPercent {
		eff.MaxCPUPercent = ann.MaxCaps.MaxCPUPercent
	}
	if ann.MaxCaps.MaxRAMBytes > 0 && ann.MaxCaps.MaxRAMBytes < eff.MaxRAMBytes {
		eff.MaxRAMBytes = ann.MaxCaps.MaxRAMBytes
	}
	if ann.MaxCaps.MaxUploadMbps > 0 && ann.MaxCaps.MaxUploadMbps < eff.MaxUploadMbps {
		eff.MaxUploadMbps = ann.MaxCaps.MaxUploadMbps
	}
	return NegotiatedCapabilities{
		ProtocolVersion: hostVersion,
		AssignedRole:    HelperRole,
		Eligibility:     el,
		AllowedTasks:    allowed,
		EffectiveACaps:  eff,
	}, nil
}

// CapStatus reports whether a sampled System A workload stays within FR-166 limits.
type CapStatus struct {
	WithinCaps   bool   `json:"withinCaps"`
	CPUExceeded  bool   `json:"cpuExceeded,omitempty"`
	RAMExceeded  bool   `json:"ramExceeded,omitempty"`
	RateExceeded bool   `json:"rateExceeded,omitempty"`
	Summary      string `json:"summary"`
}

// ResourceManager enforces System A caps independently of System B allocations.
type ResourceManager struct {
	mu          sync.Mutex
	systemACaps ResourceCaps
	systemARes  ResourceCaps
	systemBRes  ResourceCaps
}

// NewResourceManager constructs an OS-neutral resource manager with fixed System A caps.
func NewResourceManager() *ResourceManager {
	return &ResourceManager{systemACaps: SystemACaps()}
}

// SystemACaps returns the active hard ceiling for System A tasks.
func (rm *ResourceManager) SystemACaps() ResourceCaps {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	return rm.systemACaps
}

// ValidateSystemARequest checks a requested System A allocation against fixed caps.
func (rm *ResourceManager) ValidateSystemARequest(req ResourceCaps) error {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	if req.MaxCPUPercent < 0 || req.MaxRAMBytes < 0 || req.MaxUploadMbps < 0 {
		return ErrCapExceeded
	}
	if req.MaxCPUPercent > rm.systemACaps.MaxCPUPercent ||
		req.MaxRAMBytes > rm.systemACaps.MaxRAMBytes ||
		req.MaxUploadMbps > rm.systemACaps.MaxUploadMbps {
		return ErrCapExceeded
	}
	rm.systemARes = req
	return nil
}

// ClearSystemA releases tracked System A reservation without touching System B.
func (rm *ResourceManager) ClearSystemA() {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	rm.systemARes = ResourceCaps{}
}

// SetSystemBAllocation records an independent System B agreement without altering System A caps.
func (rm *ResourceManager) SetSystemBAllocation(alloc ResourceCaps) {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	rm.systemBRes = alloc
}

// SystemBAllocation returns the currently tracked independent System B allocation.
func (rm *ResourceManager) SystemBAllocation() ResourceCaps {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	return rm.systemBRes
}

// CheckSystemASample evaluates measured System A usage against the fixed FR-166 limits.
// NaN, Inf, and negative values fail closed as cap violations.
func (rm *ResourceManager) CheckSystemASample(s ResourceSample) CapStatus {
	if math.IsNaN(s.CPUPercent) || math.IsInf(s.CPUPercent, 0) || s.CPUPercent < 0 ||
		s.RAMBytes < 0 ||
		math.IsNaN(s.UploadMbps) || math.IsInf(s.UploadMbps, 0) || s.UploadMbps < 0 {
		return CapStatus{
			WithinCaps:   false,
			CPUExceeded:  math.IsNaN(s.CPUPercent) || math.IsInf(s.CPUPercent, 0) || s.CPUPercent < 0,
			RAMExceeded:  s.RAMBytes < 0,
			RateExceeded: math.IsNaN(s.UploadMbps) || math.IsInf(s.UploadMbps, 0) || s.UploadMbps < 0,
			Summary:      "invalid-sample",
		}
	}
	rm.mu.Lock()
	caps := rm.systemACaps
	rm.mu.Unlock()
	cpuEx := s.CPUPercent > float64(caps.MaxCPUPercent)
	ramEx := s.RAMBytes > caps.MaxRAMBytes
	rateEx := s.UploadMbps > float64(caps.MaxUploadMbps)
	within := !cpuEx && !ramEx && !rateEx
	summary := "within-caps"
	if !within {
		var parts []string
		if cpuEx {
			parts = append(parts, "cpu")
		}
		if ramEx {
			parts = append(parts, "ram")
		}
		if rateEx {
			parts = append(parts, "upload")
		}
		summary = "exceeded:" + strings.Join(parts, ",")
	}
	return CapStatus{
		WithinCaps:   within,
		CPUExceeded:  cpuEx,
		RAMExceeded:  ramEx,
		RateExceeded: rateEx,
		Summary:      summary,
	}
}
