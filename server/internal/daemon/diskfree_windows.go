//go:build windows

package daemon

import "golang.org/x/sys/windows"

// volumeSpace returns the bytes this user can still write and the total size
// of the volume holding path.
func volumeSpace(path string) (free, total int64, err error) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, err
	}
	var available, size, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(ptr, &available, &size, &totalFree); err != nil {
		return 0, 0, err
	}
	return int64(available), int64(size), nil
}
