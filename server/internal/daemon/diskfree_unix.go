//go:build !windows

package daemon

import "syscall"

// volumeSpace returns the bytes an unprivileged process can still write and
// the total size of the volume holding path.
func volumeSpace(path string) (free, total int64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	blockSize := int64(st.Bsize)
	return int64(st.Bavail) * blockSize, int64(st.Blocks) * blockSize, nil
}
