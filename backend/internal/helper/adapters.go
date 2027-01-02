package helper

import (
	"context"
	"errors"
)

var ErrAdapterMissing = errors.New("Required helper platform adapter is missing.")

// ConsentState reports OS-neutral consent status obtained through ConsentAdapter.
type ConsentState struct {
	Accepted bool   `json:"accepted"`
	Version  int    `json:"version"`
	Source   string `json:"source,omitempty"`
}

// NetInterface describes a network interface discovered through NetworkAdapter.
type NetInterface struct {
	Name    string `json:"name"`
	IPv4    string `json:"ipv4,omitempty"`
	Private bool   `json:"private"`
	Up      bool   `json:"up"`
}

// ResourceSample reports current System A helper utilization measured through ResourceMeterAdapter.
type ResourceSample struct {
	CPUPercent float64 `json:"cpuPercent"`
	RAMBytes   int64   `json:"ramBytes"`
	UploadMbps float64 `json:"uploadMbps"`
}

// ConsentAdapter isolates consent storage and disclosure UI from coordinator logic (FR-185).
type ConsentAdapter interface {
	Status() (ConsentState, error)
}

// LifecycleAdapter isolates helper process start/stop from room and clock authority (FR-185).
type LifecycleAdapter interface {
	StartSystemA(ctx context.Context, task TaskAssignment) error
	StopSystemA(reason string) error
	Running() bool
}

// NetworkAdapter isolates OS network interface enumeration (FR-185).
type NetworkAdapter interface {
	LocalInterfaces() ([]NetInterface, error)
}

// ResourceMeterAdapter isolates OS CPU/RAM/upload sampling (FR-185).
type ResourceMeterAdapter interface {
	Sample() (ResourceSample, error)
}

// ResourceLimiterAdapter isolates OS resource cap enforcement (e.g., Job Objects, cgroups) (FR-185).
type ResourceLimiterAdapter interface {
	ApplySystemACaps(caps ResourceCaps) error
	Release() error
}

// PlatformAdapters bundles all OS-specific helper hooks behind replaceable interfaces.
type PlatformAdapters struct {
	Consent   ConsentAdapter
	Lifecycle LifecycleAdapter
	Network   NetworkAdapter
	Meter     ResourceMeterAdapter
	Limiter   ResourceLimiterAdapter
}

// Validate checks that all required adapters are installed before reconciling tasks.
func (p PlatformAdapters) Validate() error {
	if p.Consent == nil || p.Lifecycle == nil || p.Network == nil || p.Meter == nil || p.Limiter == nil {
		return ErrAdapterMissing
	}
	return nil
}
