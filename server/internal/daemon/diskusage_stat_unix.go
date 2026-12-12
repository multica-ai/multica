//go:build !windows

package daemon

import (
	"os"
	"syscall"
)

type filePhysicalMeta struct {
	allocatedBytes int64
	dev            uint64
	ino            uint64
	nlink          uint64
	valid          bool
}

// readFilePhysicalMeta extracts actual disk block allocation and hardlink
// identity from os.FileInfo on Unix platforms.
func readFilePhysicalMeta(info os.FileInfo, _ string) filePhysicalMeta {
	if info == nil {
		return filePhysicalMeta{}
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return filePhysicalMeta{allocatedBytes: info.Size(), nlink: 1, valid: false}
	}
	allocated := st.Blocks * 512
	if allocated < 0 {
		allocated = info.Size()
	}
	return filePhysicalMeta{
		allocatedBytes: allocated,
		dev:            uint64(st.Dev),
		ino:            uint64(st.Ino),
		nlink:          uint64(st.Nlink),
		valid:          true,
	}
}
