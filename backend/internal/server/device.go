package server

import (
	"strings"
	"vibesync/internal/room"
)

// Remote transport signals and user-agent strings are display-only. The local
// desktop cookie is verified by the host process; LAN clients cannot prove an
// installed binary with the current protocol. No helper privilege is granted.
func describeDevice(agent, transport string, verified bool) room.Device {
	if verified {
		return room.Device{Connection: "Windows app", Platform: "Windows", VerifiedLocal: true}
	}
	if transport == "desktop" {
		return room.Device{Connection: "Windows app (reported)", Platform: "Windows (reported)"}
	}
	d := room.Device{Connection: "Browser", Platform: "Unknown", Browser: "Unknown"}
	switch {
	case strings.Contains(agent, "Android"):
		d.Platform = "Android"
	case strings.Contains(agent, "iPhone") || strings.Contains(agent, "iPad"):
		d.Platform = "iOS"
	case strings.Contains(agent, "Windows"):
		d.Platform = "Windows"
	case strings.Contains(agent, "Macintosh"):
		d.Platform = "macOS / iPadOS"
	case strings.Contains(agent, "Linux"):
		d.Platform = "Linux"
	}
	switch {
	case strings.Contains(agent, "Edg"):
		d.Browser = "Edge"
	case strings.Contains(agent, "Firefox"):
		d.Browser = "Firefox"
	case strings.Contains(agent, "Chrome") || strings.Contains(agent, "Chromium"):
		d.Browser = "Chromium"
	case strings.Contains(agent, "Safari"):
		d.Browser = "Safari"
	}
	return d
}
