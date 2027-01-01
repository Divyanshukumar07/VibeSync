package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	// SystemAConsentVersion matches HKCU\Software\VibeSync\SystemAConsentVersion in scripts/windows/VibeSync.iss.
	SystemAConsentVersion = 1
	systemAConsentFile    = "system_a_consent.json"
	maxConsentFileBytes   = 4096
)

var (
	ErrSystemAConsentRequired = errors.New("Accept the System A automatic-movie-helper agreement before using the VibeSync Windows app. You can still watch in a web browser without accepting.")
	ErrSystemAConsentVersion  = errors.New("Invalid or outdated System A agreement version.")
)

// SystemAConsentStatus describes the one-time mandatory disclosure and acceptance state
// for Windows installed and portable/no-installer launches (FR-047, FR-163, BR-028, AC-074).
type SystemAConsentStatus struct {
	Required    bool   `json:"required"`
	Accepted    bool   `json:"accepted"`
	Version     int    `json:"version"`
	Source      string `json:"source,omitempty"` // "installer", "portable", or ""
	AcceptedAt  int64  `json:"acceptedAt,omitempty"`
	Title       string `json:"title"`
	Summary     string `json:"summary"`
	CPULimit    string `json:"cpuLimit"`
	RAMLimit    string `json:"ramLimit"`
	UploadLimit string `json:"uploadLimit"`
	BrowserNote string `json:"browserNote"`
}

type persistedConsent struct {
	Accepted   bool   `json:"accepted"`
	Version    int    `json:"version"`
	AcceptedAt int64  `json:"acceptedAt"`
	Source     string `json:"source"`
}

// DefaultConsentDir returns %LOCALAPPDATA%\VibeSync (or OS user cache/config dir)
// for storing portable/no-installer System A consent independently of room sessions.
func DefaultConsentDir() string {
	if base := os.Getenv("LOCALAPPDATA"); base != "" {
		return filepath.Join(base, "VibeSync")
	}
	if base, err := os.UserConfigDir(); err == nil && base != "" {
		return filepath.Join(base, "VibeSync")
	}
	return ""
}

// ConsentStore enforces one-time System A agreement acceptance for Windows native launches.
// Installed builds satisfy consent via HKCU\Software\VibeSync\SystemAConsent=1; portable
// launches persist explicit acceptance atomically to system_a_consent.json.
type ConsentStore struct {
	mu            sync.Mutex
	dir           string
	enforced      bool
	registryCheck func() (accepted bool, version int)
	nowFn         func() time.Time
}

func NewConsentStore(dir string, enforced bool, registryCheck func() (bool, int)) *ConsentStore {
	return &ConsentStore{
		dir:           dir,
		enforced:      enforced,
		registryCheck: registryCheck,
		nowFn:         time.Now,
	}
}

func baseConsentStatus() SystemAConsentStatus {
	return SystemAConsentStatus{
		Version:     SystemAConsentVersion,
		Title:       "System A Movie Helper Agreement (Required)",
		Summary:     "While watching in a room where the host enables Automatic Movie Helpers (OFF by default), VibeSync may use spare resources to relay authenticated movie segments for room members. This helper stops when you leave or close VibeSync.",
		CPULimit:    "Up to 20% additional CPU",
		RAMLimit:    "Up to 1,024 MB RAM",
		UploadLimit: "Up to 50 Mbps upload",
		BrowserNote: "Declining closes the native Windows app. You can still join VibeSync watch rooms from a web browser without installing or running this app.",
	}
}

func (c *ConsentStore) Status() SystemAConsentStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.statusLocked()
}

func (c *ConsentStore) statusLocked() SystemAConsentStatus {
	st := baseConsentStatus()
	if !c.enforced {
		st.Required = false
		st.Accepted = true
		return st
	}
	if c.registryCheck != nil {
		if ok, ver := c.registryCheck(); ok && ver >= SystemAConsentVersion {
			st.Required = false
			st.Accepted = true
			st.Version = ver
			st.Source = "installer"
			return st
		}
	}
	if c.dir != "" {
		raw, err := os.ReadFile(filepath.Join(c.dir, systemAConsentFile))
		if err == nil && len(raw) <= maxConsentFileBytes {
			var saved persistedConsent
			if json.Unmarshal(raw, &saved) == nil && saved.Accepted && saved.Version >= SystemAConsentVersion {
				st.Required = false
				st.Accepted = true
				st.Version = saved.Version
				st.Source = "portable"
				st.AcceptedAt = saved.AcceptedAt
				return st
			}
		}
	}
	st.Required = true
	st.Accepted = false
	return st
}

func (c *ConsentStore) HasAccepted() bool {
	if c == nil {
		return true
	}
	return c.Status().Accepted
}

func (c *ConsentStore) Accept(explicit bool, version int) (SystemAConsentStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !explicit {
		return c.statusLocked(), ErrSystemAConsentRequired
	}
	if version != SystemAConsentVersion {
		return c.statusLocked(), ErrSystemAConsentVersion
	}
	if c.dir == "" {
		return c.statusLocked(), errors.New("Consent storage directory is unavailable.")
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return c.statusLocked(), errors.New("Could not create local consent directory.")
	}
	now := c.nowFn().UnixMilli()
	payload := persistedConsent{
		Accepted:   true,
		Version:    SystemAConsentVersion,
		AcceptedAt: now,
		Source:     "portable",
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return c.statusLocked(), err
	}
	target := filepath.Join(c.dir, systemAConsentFile)
	tmp, err := os.CreateTemp(c.dir, ".consent-*.tmp")
	if err != nil {
		return c.statusLocked(), errors.New("Could not save System A agreement.")
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return c.statusLocked(), errors.New("Could not save System A agreement.")
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return c.statusLocked(), errors.New("Could not save System A agreement.")
	}
	if err := os.Rename(tmpName, target); err != nil {
		_ = os.Remove(tmpName)
		return c.statusLocked(), errors.New("Could not save System A agreement.")
	}
	return c.statusLocked(), nil
}
