//go:build windows

package daemon

import (
	"errors"

	"golang.org/x/sys/windows"
)

// diskSpace reports the bytes available to the daemon's user and the volume's
// total size for the volume holding path.
func diskSpace(path string) (free, total uint64, err error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, err
	}
	var available, size, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(p, &available, &size, &totalFree); err != nil {
		return 0, 0, err
	}
	return available, size, nil
}

// isDiskFullErr reports whether err carries the OS's "disk is full".
func isDiskFullErr(err error) bool {
	return errors.Is(err, windows.ERROR_DISK_FULL) || errors.Is(err, windows.ERROR_HANDLE_DISK_FULL)
}
