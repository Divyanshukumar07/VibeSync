package helper

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

const (
	// MaxChatPayloadBytes caps the canonical serialized chat message byte size reported
	// in digest-only chat verification envelopes (500 Unicode runes max <= 2,000 UTF-8 bytes + metadata).
	MaxChatPayloadBytes = 4096
)

// ChatRelayStatusError preserves HTTP status codes (400/403/409/429) returned by the
// isolated worker's /relay-chat endpoint so validation or scope rejections do not tear
// down a healthy movie-relay System B lane.
type ChatRelayStatusError struct {
	Code int
}

func (e *ChatRelayStatusError) Error() string {
	return fmt.Sprintf("worker relay-chat returned %d", e.Code)
}

// ChatRelayEnvelope is a digest-only, zero-PII verification packet sent to an explicitly
// accepted, chat-receive-permitted System B helper (FR-049, FR-170).
// Plaintext chat text, sender IDs, and display names NEVER leave the authoritative host
// over this lane, preventing plaintext LAN eavesdropping or exposure to volunteer helpers.
type ChatRelayEnvelope struct {
	RoomEpoch     uint64 `json:"roomEpoch"`
	MsgID         uint64 `json:"msgId"`
	PayloadBytes  int    `json:"payloadBytes"`
	AtUnixMs      int64  `json:"atUnixMs"`
	PayloadSHA256 string `json:"payloadSha256"`
	SHA256        string `json:"sha256"`
}

// ChatRelayReceipt confirms the worker verified, deduplicated, and paced one digest-only
// chat verification envelope. Actual recipient delivery remains authoritative at the host.
type ChatRelayReceipt struct {
	OK        bool    `json:"ok"`
	MsgID     uint64  `json:"msgId"`
	SHA256    string  `json:"sha256"`
	Duplicate bool    `json:"duplicate,omitempty"`
	LatencyMs float64 `json:"latencyMs"`
}

// SealChatEnvelope computes a SHA-256 commitment over the host-authoritative chat message
// locally and returns a digest-only ChatRelayEnvelope containing zero plaintext or PII.
func SealChatEnvelope(roomEpoch, msgID uint64, senderID, senderName, text string, atUnixMs int64) ChatRelayEnvelope {
	inner := struct {
		RoomEpoch  uint64 `json:"roomEpoch"`
		MsgID      uint64 `json:"msgId"`
		SenderID   string `json:"senderId"`
		SenderName string `json:"senderName"`
		Text       string `json:"text"`
		AtUnixMs   int64  `json:"atUnixMs"`
	}{
		RoomEpoch:  roomEpoch,
		MsgID:      msgID,
		SenderID:   senderID,
		SenderName: senderName,
		Text:       text,
		AtUnixMs:   atUnixMs,
	}
	ib, _ := json.Marshal(inner)
	psum := sha256.Sum256(ib)
	env := ChatRelayEnvelope{
		RoomEpoch:     roomEpoch,
		MsgID:         msgID,
		PayloadBytes:  len(ib),
		AtUnixMs:      atUnixMs,
		PayloadSHA256: hex.EncodeToString(psum[:]),
	}
	_, env.SHA256 = ComputeChatEnvelopeDigest(env)
	return env
}

// ComputeChatEnvelopeDigest returns the canonical envelope bytes (excluding SHA256) and hex SHA-256.
func ComputeChatEnvelopeDigest(env ChatRelayEnvelope) ([]byte, string) {
	canonical := struct {
		RoomEpoch     uint64 `json:"roomEpoch"`
		MsgID         uint64 `json:"msgId"`
		PayloadBytes  int    `json:"payloadBytes"`
		AtUnixMs      int64  `json:"atUnixMs"`
		PayloadSHA256 string `json:"payloadSha256"`
	}{
		RoomEpoch:     env.RoomEpoch,
		MsgID:         env.MsgID,
		PayloadBytes:  env.PayloadBytes,
		AtUnixMs:      env.AtUnixMs,
		PayloadSHA256: env.PayloadSHA256,
	}
	b, _ := json.Marshal(canonical)
	sum := sha256.Sum256(b)
	return b, hex.EncodeToString(sum[:])
}
