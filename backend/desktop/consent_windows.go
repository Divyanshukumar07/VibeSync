//go:build windows

package main

import "golang.org/x/sys/windows/registry"

// readInstallerSystemAConsent recognizes one-time acceptance written by scripts/windows/VibeSync.iss.
func readInstallerSystemAConsent() (bool, int) {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\VibeSync`, registry.QUERY_VALUE)
	if err != nil {
		return false, 0
	}
	defer k.Close()
	val, _, err := k.GetIntegerValue("SystemAConsent")
	if err != nil || val != 1 {
		return false, 0
	}
	ver, _, verr := k.GetIntegerValue("SystemAConsentVersion")
	if verr != nil || ver < 1 {
		return true, 1
	}
	return true, int(ver)
}
