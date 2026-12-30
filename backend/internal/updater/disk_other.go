//go:build !windows

package updater

import "errors"

func AvailableDiskBytes(string) (uint64, error) {
	return 0, errors.New("disk free query unavailable on this platform")
}
