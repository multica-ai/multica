package worktreemat

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// SeedShared snapshots an existing install into private staging. Unlike
// best-effort CoW, never publish a partial copy, dereference an external
// symlink, or silently drop a package link that Windows cannot recreate.
func SeedShared(ctx context.Context, src, dst string, budget CopyBudget) error {
	info, err := os.Lstat(src)
	if err != nil || !info.IsDir() || isLinkMode(info.Mode()) {
		return os.ErrInvalid
	}
	root, err := os.OpenRoot(src)
	if err != nil {
		return err
	}
	defer root.Close()
	current, err := root.Stat(".")
	if err != nil || !os.SameFile(info, current) {
		return os.ErrInvalid
	}
	tracker := copyBudgetTracker{maxEntries: budget.MaxEntries, maxBytes: budget.MaxBytes}
	files := 0
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Localize(name)
		if err != nil {
			return err
		}
		fi, err := root.Lstat(rel)
		if err != nil {
			return err
		}
		var size int64
		if fi.Mode().IsRegular() {
			size = fi.Size()
		}
		if err := tracker.addEntry(size); err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		switch {
		case fi.Mode()&os.ModeSymlink != 0:
			link, err := root.Readlink(rel)
			if err != nil || filepath.IsAbs(link) || !filepath.IsLocal(filepath.Join(filepath.Dir(rel), link)) {
				return fmt.Errorf("unsafe dependency link %q", rel)
			}
			if _, err := root.Stat(rel); err != nil {
				return err
			}
			return os.Symlink(link, target)
		case isLinkMode(fi.Mode()):
			return os.ErrInvalid
		case fi.IsDir():
			return os.Mkdir(target, 0700)
		case !fi.Mode().IsRegular():
			return os.ErrInvalid
		}
		in, err := root.Open(rel)
		if err != nil {
			return err
		}
		defer in.Close()
		opened, err := in.Stat()
		if err != nil || !os.SameFile(fi, opened) {
			return os.ErrInvalid
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_EXCL, fi.Mode().Perm())
		if err != nil {
			return err
		}
		var n int64
		for n <= fi.Size() {
			if err = ctx.Err(); err != nil {
				break
			}
			var copied int64
			copied, err = io.CopyN(out, in, min(copyChunkBytes, fi.Size()-n+1))
			n += copied
			if err == io.EOF {
				err = nil
				break
			}
			if err != nil {
				break
			}
		}
		closeErr := out.Close()
		if err != nil {
			return err
		}
		final, statErr := in.Stat()
		if statErr != nil || n != fi.Size() || !final.ModTime().Equal(fi.ModTime()) {
			return fmt.Errorf("dependency changed during copy")
		}
		files++
		return closeErr
	})
	if err == nil && files == 0 {
		return fmt.Errorf("empty dependency directory")
	}
	return err
}
