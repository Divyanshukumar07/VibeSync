package helper

import (
	"errors"
	"strings"
)

// Allowed relay-only actions that a helper may request (FR-180).
// Every room-ownership, admission, policy, playback, and capture verb is strictly denied.
const (
	RelayForwardSegment      = "forward-segment"
	RelayForwardAudioSegment = "forward-audio-segment"
	RelayHeartbeat           = "heartbeat"
)

var ErrAuthorityViolation = errors.New("Helpers cannot become room owner or alter room policy.")

// AuthoritySummary documents the invariant Go host authority model (FR-180).
type AuthoritySummary struct {
	OwnerAuthority         string   `json:"ownerAuthority"`
	HelpersCanOwnRoom      bool     `json:"helpersCanOwnRoom"`
	HelpersCanChangePolicy bool     `json:"helpersCanChangePolicy"`
	HelpersCanControlMedia bool     `json:"helpersCanControlMedia"`
	AllowedRelayActions    []string `json:"allowedRelayActions"`
}

// HostAuthoritySummary returns the immutable authority invariants enforced by VibeSync.
func HostAuthoritySummary() AuthoritySummary {
	return AuthoritySummary{
		OwnerAuthority:         "go-room-owner",
		HelpersCanOwnRoom:      false,
		HelpersCanChangePolicy: false,
		HelpersCanControlMedia: false,
		AllowedRelayActions: []string{
			RelayForwardSegment,
			RelayForwardAudioSegment,
			RelayHeartbeat,
		},
	}
}

// ValidateRelayAction enforces FR-180: only the helper role performing an explicit
// approved relay/heartbeat action is allowed; any ownership or policy action is rejected.
func ValidateRelayAction(role, action string) error {
	if strings.ToLower(strings.TrimSpace(role)) != HelperRole {
		return ErrRoleForged
	}
	switch strings.ToLower(strings.TrimSpace(action)) {
	case RelayForwardSegment, RelayForwardAudioSegment, RelayHeartbeat:
		return nil
	default:
		return ErrAuthorityViolation
	}
}
