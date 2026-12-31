//go:build darwin

package worktreemat

import (
	"context"
	"errors"

	"golang.org/x/sys/unix"
)

// tryCloneTree attempts an APFS copy-on-write clone of src to dst using
// clonefile(2), which clones both regular files and directory trees atomically
// on the same APFS volume without allocating additional physical blocks.
//
// Returns (true, nil) on success, (false, nil) when the filesystem or volume
// topology does not support cloning (triggering bounded-copy fallback), or
// (false, err) on unexpected errors. clonefile(2) is a single system call, so
// the context cannot interrupt it.
func tryCloneTree(_ context.Context, src, dst string) (bool, error) {
	err := unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, unix.EXDEV) ||
		errors.Is(err, unix.ENOTSUP) ||
		errors.Is(err, unix.EOPNOTSUPP) ||
		errors.Is(err, unix.EINVAL) ||
		errors.Is(err, unix.ENOSYS) {
		return false, nil
	}
	return false, err
}
