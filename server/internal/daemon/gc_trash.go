package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/worktreemat"
)

const (
	// gcTrashDirName is the daemon-managed trash staging directory inside
	// WorkspacesRoot. Being dot-prefixed keeps it invisible to workspace walks.
	gcTrashDirName = ".gc-trash"

	// gcTrashEntryPrefix strictly identifies directories staged by
	// trashManager so crash-recovery sweeps never touch unexpected files.
	gcTrashEntryPrefix = "gc-trash-"
)

// trashManager implements two-phase directory deletion:
//  1. Synchronous O(1) same-volume atomic rename into `<workspacesRoot>/.gc-trash/`
//     (immediately freeing the target path and unblocking GC / new checkouts).
//  2. Serialized background removal in a single worker goroutine (preventing
//     I/O storms on active builds) plus automatic crash-recovery sweep on daemon
//     startup.
type trashManager struct {
	workspacesRoot string
	logger         *slog.Logger

	notifyCh chan struct{}
	drainMu  sync.Mutex
}

func newTrashManager(workspacesRoot string, logger *slog.Logger) *trashManager {
	if logger == nil {
		logger = slog.Default()
	}
	return &trashManager{
		workspacesRoot: workspacesRoot,
		logger:         logger,
		notifyCh:       make(chan struct{}, 1),
	}
}

func (tm *trashManager) trashDir() string {
	if tm == nil || tm.workspacesRoot == "" {
		return ""
	}
	return filepath.Join(tm.workspacesRoot, gcTrashDirName)
}

// Start runs an immediate crash-recovery sweep of any entries left in
// `.gc-trash/` from a prior daemon exit, then drains newly enqueued entries
// serially until ctx is cancelled.
func (tm *trashManager) Start(ctx context.Context) {
	if tm == nil || tm.workspacesRoot == "" {
		return
	}
	// Crash recovery: drain any leftovers from an earlier run right away.
	tm.DrainOnce(ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case <-tm.notifyCh:
			tm.DrainOnce(ctx)
		}
	}
}

// Enqueue moves targetPath into `<workspacesRoot>/.gc-trash/` atomically on
// the same volume and wakes the background sweeper. If atomic rename fails
// (e.g. EXDEV across filesystems or Windows sharing lock), it falls back to
// synchronous link-safe removal so callers never observe a silently skipped
// deletion.
//
// Returns (queuedAsync, err).
func (tm *trashManager) Enqueue(targetPath string) (bool, error) {
	if targetPath == "" {
		return false, nil
	}
	info, err := os.Lstat(targetPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	// Never follow or move a symlink/junction target — unlink only the link.
	if info.Mode()&linkedDirModes != 0 {
		return false, os.Remove(targetPath)
	}

	// Safely unlink any materialized worktree shared links before staging or
	// removing so external targets can never be affected.
	if info.IsDir() {
		worktreemat.UnlinkAllWorktreeLinksUnder(targetPath)
		_, _ = worktreemat.UnlinkMaterializedLinks(targetPath)
	}

	trashDir := tm.trashDir()
	if trashDir == "" {
		return false, removeTreeLinkSafe(targetPath)
	}

	dst, err := tm.entryPathFor(targetPath)
	if err != nil {
		tm.logger.Warn("gc: trash dir unavailable; falling back to synchronous remove", "trash_dir", trashDir, "error", err)
		return false, removeTreeLinkSafe(targetPath)
	}

	if err := os.Rename(targetPath, dst); err != nil {
		// Cross-device rename (EXDEV), sharing violations, or permission quirks:
		// fall back to synchronous link-safe deletion.
		tm.logger.Debug("gc: rename-to-trash fell back to sync remove", "path", targetPath, "error", err)
		return false, removeTreeLinkSafe(targetPath)
	}

	// Wake background sweeper (non-blocking).
	select {
	case tm.notifyCh <- struct{}{}:
	default:
	}
	return true, nil
}

// entryPathFor returns a fresh path in the trash directory to move targetPath
// to. DrainOnce removes whatever is there, so a caller that deletes the entry
// itself may fail or never get to it.
func (tm *trashManager) entryPathFor(targetPath string) (string, error) {
	trashDir := tm.trashDir()
	if trashDir == "" {
		return "", errors.New("no trash directory")
	}
	if err := ensureNonSymlinkDir(trashDir); err != nil {
		return "", err
	}
	return filepath.Join(trashDir, newTrashEntryName(filepath.Base(targetPath))), nil
}

// DrainOnce removes all staged entries currently inside `.gc-trash/` serially.
// Safe to call concurrently (serialized via drainMu) and during daemon startup
// for crash recovery.
func (tm *trashManager) DrainOnce(ctx context.Context) (removed int, failed int) {
	if tm == nil {
		return 0, 0
	}
	trashDir := tm.trashDir()
	if trashDir == "" {
		return 0, 0
	}
	tm.drainMu.Lock()
	defer tm.drainMu.Unlock()

	tInfo, err := os.Lstat(trashDir)
	if err != nil {
		return 0, 0
	}
	if tInfo.Mode()&linkedDirModes != 0 || !tInfo.IsDir() {
		tm.logger.Warn("gc: refusing to sweep non-directory or symlinked trash root", "path", trashDir)
		return 0, 0
	}

	entries, err := os.ReadDir(trashDir)
	if err != nil {
		return 0, 0
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			break
		}
		name := entry.Name()
		if !strings.HasPrefix(name, gcTrashEntryPrefix) {
			continue
		}
		entryPath := filepath.Join(trashDir, name)
		eInfo, statErr := os.Lstat(entryPath)
		if statErr != nil {
			continue
		}
		if eInfo.Mode()&linkedDirModes != 0 {
			if rmErr := os.Remove(entryPath); rmErr == nil {
				removed++
			} else {
				failed++
			}
			continue
		}
		if rmErr := removeTreeLinkSafe(entryPath); rmErr != nil {
			failed++
			tm.logger.Warn("gc: async trash remove failed", "path", entryPath, "error", rmErr)
			continue
		}
		removed++
	}
	return removed, failed
}

// Stats returns the current number of pending entries and physical bytes in
// `<workspacesRoot>/.gc-trash/`.
func (tm *trashManager) Stats() (count int, bytes int64) {
	if tm == nil {
		return 0, 0
	}
	return measureTrashDir(tm.trashDir())
}

func measureTrashDir(trashDir string) (count int, bytes int64) {
	return measureTrashDirContext(context.Background(), trashDir)
}

func measureTrashDirContext(ctx context.Context, trashDir string) (count int, bytes int64) {
	if trashDir == "" || ctx.Err() != nil {
		return 0, 0
	}
	tInfo, err := os.Lstat(trashDir)
	if err != nil || tInfo.Mode()&linkedDirModes != 0 || !tInfo.IsDir() {
		return 0, 0
	}
	entries, err := os.ReadDir(trashDir)
	if err != nil {
		return 0, 0
	}
	for _, e := range entries {
		if ctx.Err() != nil {
			break
		}
		if !strings.HasPrefix(e.Name(), gcTrashEntryPrefix) {
			continue
		}
		count++
		bytes += physicalReclaimableDirBytesContext(ctx, filepath.Join(trashDir, e.Name()))
	}
	return count, bytes
}

func ensureNonSymlinkDir(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if info.Mode()&linkedDirModes != 0 || !info.IsDir() {
		return fmt.Errorf("%s is not a real directory", dir)
	}
	return nil
}

func newTrashEntryName(base string) string {
	var buf [4]byte
	_, _ = rand.Read(buf[:])
	sanitized := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			return r
		}
		return '_'
	}, base)
	if len(sanitized) > 40 {
		sanitized = sanitized[:40]
	}
	if sanitized == "" || sanitized == "." || sanitized == ".." {
		sanitized = "entry"
	}
	return fmt.Sprintf("%s%d-%s-%s", gcTrashEntryPrefix, time.Now().UnixNano(), hex.EncodeToString(buf[:]), sanitized)
}

// removeTreeLinkSafe unlinks any nested symlinks or Windows directory junctions
// before calling os.RemoveAll so link targets outside root can never be touched.
func removeTreeLinkSafe(root string) error {
	info, err := os.Lstat(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Mode()&linkedDirModes != 0 {
		return os.Remove(root)
	}
	if info.IsDir() {
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || p == root {
				return nil
			}
			if d.Type()&linkedDirModes != 0 {
				_ = os.Remove(p)
				if d.IsDir() {
					return filepath.SkipDir
				}
			}
			return nil
		})
	}
	return os.RemoveAll(root)
}
