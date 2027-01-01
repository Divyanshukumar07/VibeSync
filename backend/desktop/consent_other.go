//go:build !windows

package main

func readInstallerSystemAConsent() (bool, int) {
	return false, 0
}
