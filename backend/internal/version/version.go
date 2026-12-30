// Package version holds centralized application version and separate network
// protocol compatibility metadata for VibeSync (SRS FR-235).
package version

import (
	"fmt"
	"runtime"
	"strconv"
	"strings"
)

// Build-time injectable metadata via -ldflags "-X vibesync/internal/version.<Var>=...".
var (
	AppVersion            = "0.1.0"
	BuildPolicySequence   = "0"
	Channel               = "stable"
	BuildDate             = ""
	ProtocolVersion       = "vibesync/1"
	MinCompatibleProtocol = "vibesync/1"
	// Optional JSON object {"keyId":"<base64-ed25519-pubkey>"} injected offline at release build time.
	// Never place private signing keys here or in the repository.
	EmbeddedPublicKeys = ""
)

const (
	ChannelStable = "stable"
	ChannelBeta   = "beta"
)

// Metadata is the read-only version snapshot exposed internally and to the UI.
type Metadata struct {
	AppVersion            string `json:"appVersion"`
	PolicySequence        uint64 `json:"policySequence"`
	Channel               string `json:"channel"`
	Platform              string `json:"platform"`
	Arch                  string `json:"arch"`
	ProtocolVersion       string `json:"protocolVersion"`
	MinCompatibleProtocol string `json:"minCompatibleProtocol"`
	BuildDate             string `json:"buildDate,omitempty"`
}

// Current returns the active build's version and protocol metadata.
func Current() Metadata {
	seq, err := strconv.ParseUint(strings.TrimSpace(BuildPolicySequence), 10, 64)
	if err != nil {
		seq = 0
	}
	ch := strings.ToLower(strings.TrimSpace(Channel))
	if ch != ChannelBeta {
		ch = ChannelStable
	}
	return Metadata{
		AppVersion:            strings.TrimPrefix(strings.TrimSpace(AppVersion), "v"),
		PolicySequence:        seq,
		Channel:               ch,
		Platform:              runtime.GOOS,
		Arch:                  runtime.GOARCH,
		ProtocolVersion:       ProtocolVersion,
		MinCompatibleProtocol: MinCompatibleProtocol,
		BuildDate:             strings.TrimSpace(BuildDate),
	}
}

// SemVer represents a strict MAJOR.MINOR.PATCH semantic version with optional prerelease.
type SemVer struct {
	Major      int
	Minor      int
	Patch      int
	Prerelease string
}

// ParseSemVer parses "MAJOR.MINOR.PATCH" or "MAJOR.MINOR.PATCH-prerelease"
// (optionally prefixed with a single "v"). Rejects leading zeros, build
// metadata injection, empty components, or non-numeric core parts.
func ParseSemVer(raw string) (SemVer, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return SemVer{}, fmt.Errorf("empty version")
	}
	if strings.HasPrefix(s, "v") {
		s = s[1:]
	}
	if strings.ContainsAny(s, " \t\r\n+/?#\\") {
		return SemVer{}, fmt.Errorf("invalid characters in version %q", raw)
	}
	core := s
	pre := ""
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		core = s[:idx]
		pre = s[idx+1:]
		if pre == "" || strings.Contains(pre, "..") || strings.HasPrefix(pre, ".") || strings.HasSuffix(pre, ".") {
			return SemVer{}, fmt.Errorf("invalid prerelease in version %q", raw)
		}
		for _, r := range pre {
			if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-') {
				return SemVer{}, fmt.Errorf("invalid prerelease char in version %q", raw)
			}
		}
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return SemVer{}, fmt.Errorf("expected MAJOR.MINOR.PATCH in %q", raw)
	}
	nums := [3]int{}
	for i, p := range parts {
		if p == "" || (len(p) > 1 && p[0] == '0') {
			return SemVer{}, fmt.Errorf("invalid numeric part %q in version %q", p, raw)
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return SemVer{}, fmt.Errorf("invalid numeric part %q in version %q", p, raw)
		}
		nums[i] = n
	}
	return SemVer{Major: nums[0], Minor: nums[1], Patch: nums[2], Prerelease: pre}, nil
}

// Compare returns -1 if a < b, 0 if a == b, +1 if a > b per SemVer 2.0.0.
func (a SemVer) Compare(b SemVer) int {
	if a.Major != b.Major {
		if a.Major < b.Major {
			return -1
		}
		return 1
	}
	if a.Minor != b.Minor {
		if a.Minor < b.Minor {
			return -1
		}
		return 1
	}
	if a.Patch != b.Patch {
		if a.Patch < b.Patch {
			return -1
		}
		return 1
	}
	if a.Prerelease == b.Prerelease {
		return 0
	}
	if a.Prerelease == "" {
		return 1
	}
	if b.Prerelease == "" {
		return -1
	}
	ap := strings.Split(a.Prerelease, ".")
	bp := strings.Split(b.Prerelease, ".")
	for i := 0; i < len(ap) && i < len(bp); i++ {
		if ap[i] == bp[i] {
			continue
		}
		an, aerr := strconv.Atoi(ap[i])
		bn, berr := strconv.Atoi(bp[i])
		switch {
		case aerr == nil && berr == nil:
			if an < bn {
				return -1
			}
			return 1
		case aerr == nil:
			return -1
		case berr == nil:
			return 1
		default:
			if ap[i] < bp[i] {
				return -1
			}
			return 1
		}
	}
	if len(ap) < len(bp) {
		return -1
	}
	return 1
}

// CompareSemVer parses and compares two SemVer strings.
func CompareSemVer(a, b string) (int, error) {
	va, err := ParseSemVer(a)
	if err != nil {
		return 0, err
	}
	vb, err := ParseSemVer(b)
	if err != nil {
		return 0, err
	}
	return va.Compare(vb), nil
}

// IsStable returns true if the version has no prerelease tag.
func (a SemVer) IsStable() bool {
	return a.Prerelease == ""
}
