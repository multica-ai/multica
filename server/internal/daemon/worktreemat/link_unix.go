//go:build !windows

package worktreemat

import "os"

func createSharedLink(src, dst string, _ bool) error {
	return os.Symlink(src, dst)
}

func isLinkMode(mode os.FileMode) bool {
	return mode&os.ModeSymlink != 0
}
