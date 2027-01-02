package helper

import (
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// MaxHelpers bounds the in-memory registry against unbounded growth.
	MaxHelpers = 64

	// DefaultHeartbeatTimeout and DefaultDisconnectGrace bound stale-helper recovery (FR-187).
	DefaultHeartbeatTimeout = 10 * time.Second
	DefaultDisconnectGrace  = 20 * time.Second
)

var (
	ErrHelperLimitReached = errors.New("Maximum tracked helper limit reached.")
	ErrHelperNotFound     = errors.New("Helper is not registered in this room.")
)

// HelperHealth truthfully reports each helper's lifecycle state without hiding loss or mismatch.
type HelperHealth string

const (
	HealthHealthy      HelperHealth = "healthy"
	HealthDegraded     HelperHealth = "degraded"
	HealthLost         HelperHealth = "lost"
	HealthIncompatible HelperHealth = "incompatible"
	HealthDisconnected HelperHealth = "disconnected"
	HealthStopped      HelperHealth = "stopped"
)

// HelperRecord is a path-free, secret-free lifecycle snapshot of one helper participant.
type HelperRecord struct {
	ID                     string       `json:"id"`
	Platform               Platform     `json:"platform"`
	Runtime                RuntimeKind  `json:"runtime"`
	ProtocolVersion        int          `json:"protocolVersion"`
	Health                 HelperHealth `json:"health"`
	LastHeartbeatUnix      int64        `json:"lastHeartbeatUnix"`
	GraceUntilUnix         int64        `json:"graceUntilUnix,omitempty"`
	SystemAActive          bool         `json:"systemAActive"`
	SystemBActive          bool         `json:"systemBActive"`
	SystemBConsentValid    bool         `json:"systemBConsentValid"`
	SystemBAssignmentValid bool         `json:"systemBAssignmentValid"`
	ActiveMovieID          string       `json:"activeMovieId,omitempty"`
	LastEvent              string       `json:"lastEvent,omitempty"`
	Notice                 string       `json:"notice,omitempty"`
}

// RecoveryEvent describes a deterministic transition emitted by HelperRegistry.
type RecoveryEvent struct {
	HelperID        string       `json:"helperId"`
	From            HelperHealth `json:"from"`
	To              HelperHealth `json:"to"`
	Reason          string       `json:"reason"`
	SystemAReleased bool         `json:"systemAReleased,omitempty"`
	SystemBStopped  bool         `json:"systemBStopped,omitempty"`
	CaptureTouched  bool         `json:"captureTouched"` // always false invariant
}

// ReconnectOutcome enforces FR-052 / FR-187 / AC-091 semantics on reconnect.
type ReconnectOutcome struct {
	ResumedAsViewer     bool   `json:"resumedAsViewer"`
	SystemAEligible     bool   `json:"systemAEligible"`
	SystemBResumed      bool   `json:"systemBResumed"`
	CaptureReactivated  bool   `json:"captureReactivated"` // always false invariant
	Reason              string `json:"reason"`
}

// HelperRegistry tracks bounded helper lifecycle, heartbeat timeouts, version mismatches,
// short disconnects, movie transitions, and safe room-shutdown cleanup (FR-187).
type HelperRegistry struct {
	mu      sync.Mutex
	records map[string]*HelperRecord
}

// NewHelperRegistry constructs an empty bounded HelperRegistry.
func NewHelperRegistry() *HelperRegistry {
	return &HelperRegistry{records: make(map[string]*HelperRecord)}
}

// Register records a helper candidate, flagging incompatible protocol versions explicitly.
func (r *HelperRegistry) Register(client ClientDescriptor, now time.Time) (HelperRecord, error) {
	if !validIdentifier(client.ID, MaxClientIDLen) {
		return HelperRecord{}, ErrInvalidTask
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.records[client.ID]; !exists && len(r.records) >= MaxHelpers {
		return HelperRecord{}, ErrHelperLimitReached
	}
	rec := &HelperRecord{
		ID:                client.ID,
		Platform:          Platform(strings.ToLower(strings.TrimSpace(string(client.Platform)))),
		Runtime:           RuntimeKind(strings.ToLower(strings.TrimSpace(string(client.Runtime)))),
		ProtocolVersion:   client.ProtocolVersion,
		Health:            HealthHealthy,
		LastHeartbeatUnix: now.Unix(),
		LastEvent:         "registered",
	}
	if client.ProtocolVersion != ProtocolVersion {
		rec.Health = HealthIncompatible
		rec.LastEvent = "version-mismatch"
		rec.Notice = "Incompatible helper protocol version; movie playback remains unaffected."
	} else {
		el := EvaluateEligibility(client)
		if el.BlockedPolicy || el.FuturePlatform {
			rec.Health = HealthStopped
			rec.LastEvent = el.Reason
			rec.Notice = "Client is not eligible for helper work."
		}
	}
	r.records[client.ID] = rec
	return *rec, nil
}

// Heartbeat refreshes liveness for a compatible helper.
func (r *HelperRegistry) Heartbeat(helperID string, now time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec := r.records[helperID]
	if rec == nil {
		return ErrHelperNotFound
	}
	rec.LastHeartbeatUnix = now.Unix()
	if rec.Health == HealthDegraded || rec.Health == HealthDisconnected {
		rec.Health = HealthHealthy
		rec.GraceUntilUnix = 0
		rec.LastEvent = "heartbeat-recovered"
		rec.Notice = ""
	}
	return nil
}

// SetActiveWork marks System A/B flags for lifecycle cleanup tests and runtime integration.
func (r *HelperRegistry) SetActiveWork(helperID string, systemAActive, systemBActive, consentB, assignB bool, movieID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec := r.records[helperID]
	if rec == nil {
		return ErrHelperNotFound
	}
	rec.SystemAActive = systemAActive
	rec.SystemBActive = systemBActive
	rec.SystemBConsentValid = consentB
	rec.SystemBAssignmentValid = assignB
	rec.ActiveMovieID = movieID
	return nil
}

// HandleDisconnect enters a bounded short-interruption grace period without enrolling other peers.
func (r *HelperRegistry) HandleDisconnect(helperID string, now time.Time, grace time.Duration) (RecoveryEvent, error) {
	if grace <= 0 {
		grace = DefaultDisconnectGrace
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	rec := r.records[helperID]
	if rec == nil {
		return RecoveryEvent{}, ErrHelperNotFound
	}
	from := rec.Health
	rec.Health = HealthDisconnected
	rec.GraceUntilUnix = now.Add(grace).Unix()
	rec.LastEvent = "disconnected"
	rec.Notice = "Temporary disconnect; awaiting reconnect within grace window."
	return RecoveryEvent{HelperID: helperID, From: from, To: HealthDisconnected, Reason: "disconnect", CaptureTouched: false}, nil
}

// Sweep enforces heartbeat loss and expired disconnect grace with bounded cleanup.
func (r *HelperRegistry) Sweep(now time.Time, hbTimeout, grace time.Duration) []RecoveryEvent {
	if hbTimeout <= 0 {
		hbTimeout = DefaultHeartbeatTimeout
	}
	if grace <= 0 {
		grace = DefaultDisconnectGrace
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var events []RecoveryEvent
	nowUnix := now.Unix()
	for id, rec := range r.records {
		if rec.Health == HealthIncompatible || rec.Health == HealthStopped || rec.Health == HealthLost {
			continue
		}
		elapsed := time.Duration(nowUnix-rec.LastHeartbeatUnix) * time.Second
		if rec.Health == HealthHealthy && elapsed >= hbTimeout {
			rec.Health = HealthDegraded
			rec.GraceUntilUnix = now.Add(grace).Unix()
			rec.LastEvent = "heartbeat-missed"
			rec.Notice = "Heartbeat missed; watching grace window."
			events = append(events, RecoveryEvent{HelperID: id, From: HealthHealthy, To: HealthDegraded, Reason: "heartbeat-missed"})
			continue
		}
		if (rec.Health == HealthDegraded || rec.Health == HealthDisconnected) && rec.GraceUntilUnix > 0 && nowUnix >= rec.GraceUntilUnix {
			ev := RecoveryEvent{
				HelperID:        id,
				From:            rec.Health,
				To:              HealthLost,
				Reason:          "grace-expired",
				SystemAReleased: rec.SystemAActive,
				SystemBStopped:  rec.SystemBActive,
			}
			rec.Health = HealthLost
			rec.GraceUntilUnix = 0
			rec.SystemAActive = false
			rec.SystemBActive = false
			rec.ActiveMovieID = ""
			rec.LastEvent = "helper-lost"
			rec.Notice = "Helper lost; movie playback continues via host or authorized sources."
			events = append(events, ev)
		}
	}
	sort.Slice(events, func(i, j int) bool { return events[i].HelperID < events[j].HelperID })
	return events
}

// HandleReconnect enforces FR-052 / FR-187 / AC-091: reconnecting participants return
// as viewers; System B only resumes with valid prior consent AND assignment; capture never resumes.
func (r *HelperRegistry) HandleReconnect(helperID string, client ClientDescriptor, hostSystemAEnabled, systemBConsentValid, systemBAssignmentValid bool, now time.Time) (HelperRecord, ReconnectOutcome, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec := r.records[helperID]
	if rec == nil {
		return HelperRecord{}, ReconnectOutcome{}, ErrHelperNotFound
	}
	rec.LastHeartbeatUnix = now.Unix()
	rec.GraceUntilUnix = 0
	rec.ProtocolVersion = client.ProtocolVersion
	rec.SystemBConsentValid = systemBConsentValid
	rec.SystemBAssignmentValid = systemBAssignmentValid

	outcome := ReconnectOutcome{
		ResumedAsViewer:    true,
		CaptureReactivated: false,
	}
	if client.ProtocolVersion != ProtocolVersion {
		rec.Health = HealthIncompatible
		rec.SystemAActive = false
		rec.SystemBActive = false
		rec.LastEvent = "version-mismatch"
		rec.Notice = "Incompatible protocol version on reconnect."
		outcome.Reason = "version-mismatch"
		return *rec, outcome, nil
	}
	el := EvaluateEligibility(client)
	if el.BlockedPolicy || el.FuturePlatform {
		rec.Health = HealthStopped
		rec.SystemAActive = false
		rec.SystemBActive = false
		rec.SystemBAssignmentValid = false
		rec.LastEvent = el.Reason
		rec.Notice = "Client is not eligible for helper work."
		outcome.Reason = el.Reason
		return *rec, outcome, nil
	}
	rec.Health = HealthHealthy
	outcome.SystemAEligible = hostSystemAEnabled && el.SystemAEligible && client.ActiveRoom && client.JoinedAsParticipant
	outcome.SystemBResumed = el.SystemBEligible && systemBConsentValid && systemBAssignmentValid
	rec.SystemBActive = outcome.SystemBResumed
	if !outcome.SystemBResumed {
		rec.SystemBAssignmentValid = false
		outcome.Reason = "viewer-only-no-silent-system-b-resume"
	} else {
		outcome.Reason = "system-b-valid-consent-and-assignment"
	}
	rec.LastEvent = "reconnected"
	rec.Notice = ""
	return *rec, outcome, nil
}

// HandleMovieTransition cleans up stale helper movie tasks on Stop Movie, Change Movie,
// Host Disable System A, or Room Shutdown without leaving orphan work (FR-187).
func (r *HelperRegistry) HandleMovieTransition(reason string, newMovieID string) []RecoveryEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	var events []RecoveryEvent
	for id, rec := range r.records {
		relA := rec.SystemAActive
		relB := false
		if reason == "room-shutdown" {
			relB = rec.SystemBActive
			rec.SystemBActive = false
			rec.SystemBAssignmentValid = false
			rec.Health = HealthStopped
			rec.GraceUntilUnix = 0
		}
		if reason == "host-disable-system-a" || reason == "stop-movie" || reason == "change-movie" || reason == "room-shutdown" {
			rec.SystemAActive = false
			if reason != "host-disable-system-a" {
				rec.ActiveMovieID = newMovieID
			}
		}
		rec.LastEvent = reason
		if relA || relB || reason == "room-shutdown" {
			events = append(events, RecoveryEvent{
				HelperID:        id,
				From:            rec.Health,
				To:              rec.Health,
				Reason:          reason,
				SystemAReleased: relA,
				SystemBStopped:  relB,
			})
		}
	}
	if reason == "room-shutdown" {
		r.records = make(map[string]*HelperRecord)
	}
	sort.Slice(events, func(i, j int) bool { return events[i].HelperID < events[j].HelperID })
	return events
}

// Remove deletes a departed or kicked helper cleanly without leaving stale state.
func (r *HelperRegistry) Remove(helperID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.records, helperID)
}

// Snapshot returns a deterministic, path-free, secret-free slice of helper states.
func (r *HelperRegistry) Snapshot() []HelperRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]HelperRecord, 0, len(r.records))
	for _, rec := range r.records {
		out = append(out, *rec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
