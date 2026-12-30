package updater

import (
	"strings"

	"vibesync/internal/version"
)

func normalizeVer(raw string) string {
	return strings.TrimPrefix(strings.TrimSpace(raw), "v")
}

func revocationMap(list []Revocation) map[string]Revocation {
	out := make(map[string]Revocation, len(list))
	for _, r := range list {
		out[normalizeVer(r.Version)] = r
	}
	return out
}

func isVersionApproved(p ReleasePolicy, rawVer, channel, platform, arch string) bool {
	want := normalizeVer(rawVer)
	for _, r := range p.Releases {
		if normalizeVer(r.Version) == want &&
			r.Platform == platform &&
			r.Arch == arch &&
			channelAllowed(channel, r.Channel) {
			return true
		}
	}
	return false
}

// Stable clients never accept beta releases unless explicitly opted into beta.
func channelAllowed(clientChannel, releaseChannel string) bool {
	if clientChannel == version.ChannelBeta {
		return releaseChannel == version.ChannelStable || releaseChannel == version.ChannelBeta
	}
	return releaseChannel == version.ChannelStable
}

// selectTarget picks the highest approved, non-revoked release matching the client's
// channel, platform, and architecture. Prereleases are never selected on stable.
func selectTarget(p ReleasePolicy, installed version.Metadata) (best *ReleaseEntry, found bool) {
	revoked := revocationMap(p.Revocations)
	var bestSV version.SemVer
	for i := range p.Releases {
		entry := &p.Releases[i]
		if entry.Platform != installed.Platform || entry.Arch != installed.Arch {
			continue
		}
		if !channelAllowed(installed.Channel, entry.Channel) {
			continue
		}
		sv, err := version.ParseSemVer(entry.Version)
		if err != nil {
			continue
		}
		if installed.Channel == version.ChannelStable && !sv.IsStable() {
			continue
		}
		if _, isRevoked := revoked[normalizeVer(entry.Version)]; isRevoked {
			continue
		}
		if !found || sv.Compare(bestSV) > 0 {
			found = true
			best = entry
			bestSV = sv
		}
	}
	return best, found
}

// applyPolicy populates an UpdateStatus snapshot from a verified policy without ever
// permitting an automatic downgrade to an older version.
func applyPolicy(status *UpdateStatus, vp *VerifiedPolicy, installed version.Metadata, source SourceKind, fresh bool) {
	status.PolicyVerified = true
	status.PolicySequence = vp.Policy.Sequence
	status.PolicyExpiresAt = vp.Policy.ExpiresAt
	status.Fresh = fresh && !vp.Expired
	status.Source = source

	revoked := revocationMap(vp.Policy.Revocations)
	if rev, isRevoked := revoked[normalizeVer(installed.AppVersion)]; isRevoked {
		status.InstalledRevoked = true
		status.RevocationReason = rev.Reason
	} else {
		status.InstalledRevoked = false
		status.RevocationReason = ""
	}

	target, found := selectTarget(vp.Policy, installed)
	if found {
		status.TargetVersion = normalizeVer(target.Version)
		status.TargetChannel = target.Channel
		status.TargetProtocol = target.ProtocolVersion
		status.AssetName = target.Asset.Name
		status.AssetSizeBytes = target.Asset.SizeBytes
		status.AssetSHA256 = strings.ToLower(target.Asset.SHA256)
		status.ReleaseNotes = target.Notes
	}

	if status.InstalledRevoked {
		status.State = StateRevoked
		if found {
			cmp, err := version.CompareSemVer(target.Version, installed.AppVersion)
			if err != nil || cmp <= 0 {
				// Never downgrade to an older version; forward rollback requires a higher SemVer.
				status.TargetVersion = ""
				status.AssetName = ""
				status.AssetSizeBytes = 0
				status.AssetSHA256 = ""
				status.ReleaseNotes = ""
			}
		}
		return
	}

	if found {
		cmp, err := version.CompareSemVer(target.Version, installed.AppVersion)
		if err == nil && cmp > 0 {
			status.State = StateUpdateAvailable
			if source == SourceGitHub {
				status.SourceLabel = "GitHub Releases"
			}
			return
		}
	}

	// Only report up-to-date when verified metadata is genuinely fresh.
	if status.Fresh {
		status.State = StateUpToDate
	}
}
