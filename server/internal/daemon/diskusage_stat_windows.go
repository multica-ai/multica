//go:build windows

package daemon

import (
	"os"

	"golang.org/x/sys/windows"
)

type filePhysicalMeta struct {
	allocatedBytes int64
	dev            uint64
	ino            uint64
	nlink          uint64
	valid          bool
}

// readFilePhysicalMeta queries Windows file handle metadata for hardlink
// deduplication (volume serial + 64-bit file index + link count), falling back
// cleanly to apparent file size if the handle cannot be opened.
func readFilePhysicalMeta(info os.FileInfo, path string) filePhysicalMeta {
	if info == nil {
		return filePhysicalMeta{}
	}
	fallback := filePhysicalMeta{
		allocatedBytes: info.Size(),
		nlink:          1,
		valid:          false,
	}
	if path == "" || !info.Mode().IsRegular() {
		return fallback
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return fallback
	}
	h, err := windows.CreateFile(
		p,
		0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return fallback
	}
	defer windows.CloseHandle(h)

	var fi windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &fi); err != nil {
		return fallback
	}
	ino := (uint64(fi.FileIndexHigh) << 32) | uint64(fi.FileIndexLow)
	nlink := uint64(fi.NumberOfLinks)
	if nlink == 0 {
		nlink = 1
	}
	return filePhysicalMeta{
		allocatedBytes: info.Size(),
		dev:            uint64(fi.VolumeSerialNumber),
		ino:            ino,
		nlink:          nlink,
		valid:          ino != 0,
	}
}
