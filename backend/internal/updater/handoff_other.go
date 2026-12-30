//go:build !windows

package updater

import (
	"errors"
	"os/exec"
	"time"
)

func WaitForPIDExit(int, time.Duration) error {
	return nil
}

func spawnDetached(exePath string, args ...string) error {
	cmd := exec.Command(exePath, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	return nil
}

var _ = errors.New
