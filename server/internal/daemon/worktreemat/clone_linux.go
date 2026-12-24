//go:build linux

package worktreemat

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// tryCloneTree clones src to dst using Linux FICLONE (reflink) on filesystems
// that support extent sharing (e.g. Btrfs, XFS). If the first reflink fails
// with EXDEV/EOPNOTSUPP/EINVAL, any partial destination is removed and
// (false, nil) is returned so the caller can fall back to a bounded copy.
// Cancelling ctx stops the walk and removes the partial destination.
func tryCloneTree(ctx context.Context, src, dst string) (bool, error) {
	info, err := os.Lstat(src)
	if err != nil {
		return false, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return false, nil
	}
	if info.Mode().IsRegular() {
		return cloneRegularFileReflink(src, dst, info.Mode().Perm())
	}
	if !info.IsDir() {
		return false, nil
	}

	if err := os.MkdirAll(dst, info.Mode().Perm()); err != nil {
		return false, err
	}
	ok := true
	walkErr := filepath.WalkDir(src, func(srcPath string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, relErr := filepath.Rel(src, srcPath)
		if relErr != nil {
			return relErr
		}
		if rel == "." {
			return nil
		}
		dstPath := filepath.Join(dst, rel)
		fi, statErr := d.Info()
		if statErr != nil {
			return statErr
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			linkTarget, readErr := os.Readlink(srcPath)
			if readErr != nil {
				return readErr
			}
			return os.Symlink(linkTarget, dstPath)
		}
		if fi.IsDir() {
			return os.MkdirAll(dstPath, fi.Mode().Perm())
		}
		if fi.Mode().IsRegular() {
			cloned, cloneErr := cloneRegularFileReflink(srcPath, dstPath, fi.Mode().Perm())
			if cloneErr != nil {
				return cloneErr
			}
			if !cloned {
				ok = false
				return errReflinkUnsupported
			}
		}
		return nil
	})
	if errors.Is(walkErr, errReflinkUnsupported) || !ok {
		_ = os.RemoveAll(dst)
		return false, nil
	}
	if walkErr != nil {
		_ = os.RemoveAll(dst)
		return false, walkErr
	}
	return true, nil
}

var errReflinkUnsupported = errors.New("reflink unsupported")

func cloneRegularFileReflink(src, dst string, perm fs.FileMode) (bool, error) {
	in, err := os.Open(src)
	if err != nil {
		return false, err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return false, err
	}
	cloneErr := unix.IoctlFileClone(int(out.Fd()), int(in.Fd()))
	closeErr := out.Close()
	if cloneErr != nil {
		_ = os.Remove(dst)
		if errors.Is(cloneErr, unix.EXDEV) ||
			errors.Is(cloneErr, unix.EOPNOTSUPP) ||
			errors.Is(cloneErr, unix.ENOTSUP) ||
			errors.Is(cloneErr, unix.EINVAL) ||
			errors.Is(cloneErr, unix.ENOSYS) ||
			errors.Is(cloneErr, unix.ENOTTY) {
			return false, nil
		}
		return false, cloneErr
	}
	if closeErr != nil {
		_ = os.Remove(dst)
		return false, closeErr
	}
	return true, nil
}
