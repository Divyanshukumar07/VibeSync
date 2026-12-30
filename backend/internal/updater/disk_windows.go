//go:build windows

package updater

import (
	"golang.org/x/sys/windows"
)

// AvailableDiskBytes returns free bytes available to the current user for dir.
func AvailableDiskBytes(dir string) (uint64, error) {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	var freeAvail, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(p, &freeAvail, &total, &totalFree); err != nil {
		return 0, err
	}
	return freeAvail, nil
}
