package worktreemat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	linksManifestFileName = "multica_worktree_links.json"
	gitCheckTimeout       = 15 * time.Second
)

// MaterializeOptions configures gitignored path materialization into a newly
// created worktree.
type MaterializeOptions struct {
	// WorktreeDir is the destination worktree root. Config is loaded from this
	// directory (`.multica/worktree.toml` and `.worktreeinclude`).
	WorktreeDir string
	// CowSourceDir is the source directory for `cow` entries (e.g. gitRoot for
	// local_directory worktrees, or a lockfile-matched sibling donor for bare
	// repo cache worktrees).
	CowSourceDir string
	// SharedSourceDir is the source directory for explicit `shared` symlink
	// entries in local_directory worktrees.
	SharedSourceDir string
	// Config and SharedSource allow the repository cache to merge a resource
	// policy once and resolve each eligible directory to its own partition.
	Config       *Config
	SharedSource func(rel string) string
	// DisableCoW forces the bounded-copy fallback (used in tests and on
	// configurations that explicitly opt out of CoW cloning).
	DisableCoW bool
	// Logger receives non-fatal warnings when entries are skipped or exceed
	// the copy budget.
	Logger *slog.Logger
}

// MaterializeResult summarizes what Materialize created or skipped.
type MaterializeResult struct {
	Cloned         []string
	Copied         []string
	Linked         []string
	Skipped        []string
	BudgetExceeded []string
	CopiedBytes    int64
	CopiedEntries  int
}

type linksManifest struct {
	Paths   []string          `json:"paths"`
	Targets map[string]string `json:"targets,omitempty"`
}

// Materialize populates configured gitignored paths into opts.WorktreeDir.
// Errors on individual entries are logged and recorded in Skipped/BudgetExceeded
// rather than failing worktree creation.
func Materialize(ctx context.Context, opts MaterializeOptions) (MaterializeResult, error) {
	var res MaterializeResult
	if opts.WorktreeDir == "" {
		return res, nil
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}

	var cfg Config
	var err error
	if opts.Config != nil {
		cfg = *opts.Config
	} else {
		cfg, err = LoadConfig(opts.WorktreeDir)
	}
	if err != nil {
		logger.Warn("worktreemat: failed to load config; skipping materialization",
			"worktree", opts.WorktreeDir,
			"error", err,
		)
		return res, err
	}
	if cfg.IsEmpty() {
		return res, nil
	}

	absDstRoot, err := filepath.Abs(opts.WorktreeDir)
	if err != nil {
		return res, err
	}
	absDstRoot = filepath.Clean(absDstRoot)
	resolvedDstRoot := resolvePathBestEffort(absDstRoot)

	// 1. Explicit shared links (symlink / Windows junction).
	targets := make(map[string]string)
	for _, rel := range cfg.Shared {
		if ctx.Err() != nil {
			break
		}
		if opts.SharedSource == nil && opts.SharedSourceDir == "" {
			break
		}
		src := sharedSource(ctx, opts, absDstRoot, rel)
		info, statErr := os.Lstat(src)
		if statErr != nil || isLinkMode(info.Mode()) || opts.SharedSource != nil && !info.IsDir() {
			res.Skipped = append(res.Skipped, rel)
			continue
		}
		dst := filepath.Join(absDstRoot, filepath.FromSlash(rel))
		if err := ensureSafeParentDir(absDstRoot, resolvedDstRoot, filepath.Dir(dst)); err != nil {
			res.Skipped = append(res.Skipped, rel)
			continue
		}
		// Record intent first. After a crash a reset can still identify the
		// exact link without removing any unrelated symlink at the same path.
		if opts.SharedSource != nil {
			targets[rel] = src
			if err := writeLinksManifest(context.WithoutCancel(ctx), absDstRoot, linksManifest{Paths: append(res.Linked, rel), Targets: targets}); err != nil {
				return res, err
			}
		}
		if err := createSharedLink(src, dst, info.IsDir()); err != nil {
			delete(targets, rel)
			logger.Warn("worktreemat: create shared link failed", "path", rel, "error", err)
			res.Skipped = append(res.Skipped, rel)
			continue
		}
		res.Linked = append(res.Linked, rel)
		targets[rel] = src
	}
	if len(res.Linked) > 0 && opts.SharedSource == nil {
		if err := writeLinksManifest(context.WithoutCancel(ctx), absDstRoot, linksManifest{Paths: res.Linked}); err != nil {
			logger.Warn("worktreemat: failed to write links manifest", "worktree", absDstRoot, "error", err)
		}
	}

	// 2. CoW paths (APFS clonefile / Linux FICLONE -> bounded copy fallback).
	if opts.CowSourceDir != "" && len(cfg.Cow) > 0 {
		absCowRoot, err := filepath.Abs(opts.CowSourceDir)
		if err == nil {
			resolvedCowRoot := resolvePathBestEffort(filepath.Clean(absCowRoot))
			budget := cfg.EffectiveCopyBudget()
			tracker := &copyBudgetTracker{
				maxBytes:   budget.MaxBytes,
				maxEntries: budget.MaxEntries,
			}

			for _, rel := range cfg.Cow {
				if ctx.Err() != nil {
					break
				}
				src := filepath.Join(absCowRoot, filepath.FromSlash(rel))
				srcInfo, statErr := os.Lstat(src)
				if statErr != nil || isLinkMode(srcInfo.Mode()) {
					res.Skipped = append(res.Skipped, rel)
					continue
				}
				if !canMaterializePath(ctx, absDstRoot, rel, srcInfo.IsDir()) {
					res.Skipped = append(res.Skipped, rel)
					continue
				}
				if !isStrictlyWithin(resolvedCowRoot, resolvePathBestEffort(src)) {
					res.Skipped = append(res.Skipped, rel)
					continue
				}
				dst := filepath.Join(absDstRoot, filepath.FromSlash(rel))
				if _, existsErr := os.Lstat(dst); existsErr == nil {
					res.Skipped = append(res.Skipped, rel)
					continue
				}
				if err := ensureSafeParentDir(absDstRoot, resolvedDstRoot, filepath.Dir(dst)); err != nil {
					res.Skipped = append(res.Skipped, rel)
					continue
				}

				if !opts.DisableCoW {
					cloned, cloneErr := tryCloneTree(ctx, src, dst)
					if cloned {
						res.Cloned = append(res.Cloned, rel)
						continue
					}
					if ctx.Err() != nil {
						res.Skipped = append(res.Skipped, rel)
						break
					}
					if cloneErr != nil {
						logger.Warn("worktreemat: CoW clone failed; falling back to bounded copy",
							"path", rel,
							"error", cloneErr,
						)
						_ = os.RemoveAll(dst)
					}
				}

				// Fallback: copy within CopyBudget.
				startBytes := tracker.bytes
				startEntries := tracker.entries
				copyErr := copyTreeBounded(ctx, src, dst, tracker)
				if errors.Is(copyErr, errCopyBudgetExceeded) {
					_ = os.RemoveAll(dst)
					// Roll back the failed entry's counters so a single oversized
					// directory does not block smaller subsequent entries.
					tracker.bytes = startBytes
					tracker.entries = startEntries
					res.BudgetExceeded = append(res.BudgetExceeded, rel)
					logger.Warn("worktreemat: fallback copy skipped due to copy budget",
						"path", rel,
						"max_bytes", budget.MaxBytes,
						"max_entries", budget.MaxEntries,
					)
					continue
				}
				if copyErr != nil {
					_ = os.RemoveAll(dst)
					tracker.bytes = startBytes
					tracker.entries = startEntries
					logger.Warn("worktreemat: fallback copy failed",
						"path", rel,
						"error", copyErr,
					)
					res.Skipped = append(res.Skipped, rel)
					continue
				}
				res.Copied = append(res.Copied, rel)
			}
			res.CopiedBytes = tracker.bytes
			res.CopiedEntries = tracker.entries
		}
	}

	return res, nil
}

func sharedSource(ctx context.Context, opts MaterializeOptions, root, rel string) string {
	dst := filepath.Join(root, filepath.FromSlash(rel))
	if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if opts.SharedSource != nil {
		if !canMaterializePath(ctx, root, rel, true) {
			return ""
		}
		return opts.SharedSource(rel)
	}
	base, err := filepath.Abs(opts.SharedSourceDir)
	if err != nil {
		return ""
	}
	src := filepath.Join(base, filepath.FromSlash(rel))
	info, err := os.Lstat(src)
	if err != nil || !canMaterializePath(ctx, root, rel, info.IsDir()) || !isStrictlyWithin(resolvePathBestEffort(base), resolvePathBestEffort(src)) {
		return ""
	}
	return src
}

// UnlinkRecordedLinks runs only when resetting a checkout. A kept checkout,
// an unrecorded symlink or a link replaced by the user must survive intact.
func UnlinkRecordedLinks(ctx context.Context, root, legacyRoot string) error {
	path := resolveLinksManifestPath(ctx, root)
	if path == "" {
		return fmt.Errorf("resolve worktree links manifest")
	}
	if fi, err := os.Lstat(path); err == nil && (!fi.Mode().IsRegular() || fi.Size() > 1<<20) {
		return os.ErrInvalid
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var m linksManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	for _, rel := range m.Paths {
		src := m.Targets[rel]
		// Pre-partition manifests only stored paths. Their only possible
		// source in a repository checkout was the sibling .shared directory.
		if src == "" {
			src = filepath.Join(legacyRoot, filepath.FromSlash(rel))
		}

		if err := removeRecordedLink(root, rel, src); err != nil {
			return err
		}
	}
	return os.Remove(path)
}

func removeRecordedLink(root, rel, src string) error {
	if norm, ok := NormalizeRelativePath(rel); !ok || norm != rel || !pathInsideRootWithoutLinkTraversal(root, rel) {
		return nil
	}
	dst := filepath.Join(root, filepath.FromSlash(rel))
	info, err := os.Lstat(dst)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !isLinkMode(info.Mode()) {
		return nil
	}
	target, err := os.Readlink(dst)
	if err != nil {
		return err
	}
	if filepath.Clean(target) != filepath.Clean(src) {
		return nil
	}
	return os.Remove(dst)
}

// UnlinkMaterializedLinks safely unlinks every shared link recorded for
// worktreeDir (and any top-level shared path declared in `.multica/worktree.toml`)
// BEFORE the worktree is removed. It strictly checks os.Lstat to ensure only
// symlinks or Windows directory junctions are unlinked, never touching regular
// files or directories or following link targets.
func UnlinkMaterializedLinks(worktreeDir string) (int, error) {
	if worktreeDir == "" {
		return 0, nil
	}
	absRoot, err := filepath.Abs(worktreeDir)
	if err != nil {
		return 0, err
	}
	absRoot = filepath.Clean(absRoot)

	seen := map[string]struct{}{}
	var candidates []string
	addCandidate := func(raw string) {
		norm, ok := NormalizeRelativePath(raw)
		if !ok {
			return
		}
		if _, dup := seen[norm]; dup {
			return
		}
		seen[norm] = struct{}{}
		candidates = append(candidates, norm)
	}

	// Read manifest stored in gitDir so links are cleaned even if worktree.toml
	// was modified or removed during the task.
	manifestPath := resolveLinksManifestPath(context.Background(), absRoot)
	if manifestPath != "" {
		if data, readErr := os.ReadFile(manifestPath); readErr == nil {
			var m linksManifest
			if json.Unmarshal(data, &m) == nil {
				for _, p := range m.Paths {
					addCandidate(p)
				}
			}
		}
	}
	// Also inspect configured shared paths in case manifest write failed.
	if cfg, cfgErr := LoadConfig(absRoot); cfgErr == nil {
		for _, p := range cfg.Shared {
			addCandidate(p)
		}
	}

	unlinked := 0
	var firstErr error
	for _, rel := range candidates {
		target := filepath.Join(absRoot, filepath.FromSlash(rel))
		// Verify no intermediate parent directory is a symlink escaping root.
		if !pathInsideRootWithoutLinkTraversal(absRoot, rel) {
			continue
		}
		info, statErr := os.Lstat(target)
		if statErr != nil {
			continue
		}
		if !isLinkMode(info.Mode()) {
			// Never touch regular files or real directories.
			continue
		}
		if rmErr := os.Remove(target); rmErr != nil {
			if firstErr == nil {
				firstErr = rmErr
			}
			continue
		}
		unlinked++
	}

	if manifestPath != "" {
		_ = os.Remove(manifestPath)
	}
	return unlinked, firstErr
}

// UnlinkAllWorktreeLinksUnder walks direct worktree locations inside taskDir
// (`<taskDir>/worktree` and `<taskDir>/workdir/*`) and unlinks materialized
// shared links prior to removing taskDir.
func UnlinkAllWorktreeLinksUnder(taskDir string) {
	if taskDir == "" {
		return
	}
	candidates := []string{filepath.Join(taskDir, "worktree")}
	workdir := filepath.Join(taskDir, "workdir")
	if entries, err := os.ReadDir(workdir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				candidates = append(candidates, filepath.Join(workdir, e.Name()))
			}
		}
	}
	for _, c := range candidates {
		if info, err := os.Lstat(c); err == nil && !isLinkMode(info.Mode()) && info.IsDir() {
			_, _ = UnlinkMaterializedLinks(c)
		}
	}
}

func canMaterializePath(ctx context.Context, worktreeRoot, rel string, isDir bool) bool {
	norm, ok := NormalizeRelativePath(rel)
	if !ok {
		return false
	}
	if !isGitIgnored(ctx, worktreeRoot, norm, isDir) {
		return false
	}
	if hasGitTrackedFiles(ctx, worktreeRoot, norm) {
		return false
	}
	return true
}

func isGitIgnored(ctx context.Context, repoDir, rel string, isDir bool) bool {
	probe := rel
	if isDir && !strings.HasSuffix(probe, "/") {
		probe += "/"
	}
	cmdCtx, cancel := context.WithTimeout(ctx, gitCheckTimeout)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, "git", "-C", repoDir, "check-ignore", "-q", "--no-index", "--", probe)
	if cmd.Run() == nil {
		return true
	}
	if isDir {
		cmdCtx2, cancel2 := context.WithTimeout(ctx, gitCheckTimeout)
		defer cancel2()
		cmd2 := exec.CommandContext(cmdCtx2, "git", "-C", repoDir, "check-ignore", "-q", "--no-index", "--", rel)
		return cmd2.Run() == nil
	}
	return false
}

func hasGitTrackedFiles(ctx context.Context, repoDir, rel string) bool {
	cmdCtx, cancel := context.WithTimeout(ctx, gitCheckTimeout)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, "git", "-C", repoDir, "ls-files", "--", rel)
	out, err := cmd.Output()
	if err != nil {
		// Fail closed: if git ls-files fails, refuse to materialize.
		return true
	}
	return len(bytes.TrimSpace(out)) > 0
}

func resolveLinksManifestPath(ctx context.Context, worktreeRoot string) string {
	cmdCtx, cancel := context.WithTimeout(ctx, gitCheckTimeout)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, "git", "-C", worktreeRoot, "rev-parse", "--git-dir")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	gitDir := strings.TrimSpace(string(out))
	if gitDir == "" {
		return ""
	}
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(worktreeRoot, gitDir)
	}
	return filepath.Join(gitDir, linksManifestFileName)
}

func writeLinksManifest(ctx context.Context, worktreeRoot string, manifest linksManifest) error {
	manifestPath := resolveLinksManifestPath(ctx, worktreeRoot)
	if manifestPath == "" {
		return errors.New("could not resolve git dir for links manifest")
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(manifestPath), ".links-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), manifestPath)
}

func resolvePathBestEffort(p string) string {
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(p)
}

func isStrictlyWithin(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return false
	}
	return true
}

func ensureSafeParentDir(absRoot, resolvedRoot, parentDir string) error {
	cleanParent := filepath.Clean(parentDir)
	if cleanParent == absRoot {
		return nil
	}
	rel, err := filepath.Rel(absRoot, cleanParent)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("parent directory %s escapes worktree root", parentDir)
	}
	// Walk every segment from absRoot downward and verify no existing component
	// is a symlink/junction before creating any subdirectory on disk.
	cur := absRoot
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("invalid parent directory segment in %s", parentDir)
		}
		cur = filepath.Join(cur, seg)
		info, statErr := os.Lstat(cur)
		if statErr == nil {
			if isLinkMode(info.Mode()) || !info.IsDir() {
				return fmt.Errorf("parent directory component %s is not a real directory", cur)
			}
			continue
		}
		if !errors.Is(statErr, os.ErrNotExist) {
			return statErr
		}
		if mkErr := os.Mkdir(cur, 0o755); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
			return mkErr
		}
	}
	resolvedParent := resolvePathBestEffort(cleanParent)
	if resolvedParent != resolvedRoot && !isStrictlyWithin(resolvedRoot, resolvedParent) {
		return fmt.Errorf("parent directory %s escapes worktree root", parentDir)
	}
	return nil
}

func pathInsideRootWithoutLinkTraversal(absRoot, relSlash string) bool {
	parts := strings.Split(relSlash, "/")
	cur := absRoot
	for i := 0; i < len(parts)-1; i++ {
		cur = filepath.Join(cur, parts[i])
		info, err := os.Lstat(cur)
		if err != nil || isLinkMode(info.Mode()) || !info.IsDir() {
			return false
		}
	}
	return true
}

var errCopyBudgetExceeded = errors.New("copy budget exceeded")

type copyBudgetTracker struct {
	maxBytes   int64
	maxEntries int
	bytes      int64
	entries    int
}

func (b *copyBudgetTracker) addEntry(size int64) error {
	b.entries++
	if b.maxEntries > 0 && b.entries > b.maxEntries {
		return errCopyBudgetExceeded
	}
	if size > 0 {
		b.bytes += size
		if b.maxBytes > 0 && b.bytes > b.maxBytes {
			return errCopyBudgetExceeded
		}
	}
	return nil
}

func copyTreeBounded(ctx context.Context, src, dst string, budget *copyBudgetTracker) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if isLinkMode(info.Mode()) {
		return nil
	}
	if info.Mode().IsRegular() {
		if err := budget.addEntry(info.Size()); err != nil {
			return err
		}
		return copyRegularFile(ctx, src, dst, info.Mode().Perm())
	}
	if !info.IsDir() {
		return nil
	}
	if err := budget.addEntry(0); err != nil {
		return err
	}
	if err := os.MkdirAll(dst, info.Mode().Perm()); err != nil {
		return err
	}

	return filepath.WalkDir(src, func(srcPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, err := filepath.Rel(src, srcPath)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		dstPath := filepath.Join(dst, rel)
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if isLinkMode(fi.Mode()) {
			if err := budget.addEntry(0); err != nil {
				return err
			}
			// Preserve internal symlinks as symlinks without dereferencing.
			if target, readErr := os.Readlink(srcPath); readErr == nil {
				_ = os.Symlink(target, dstPath)
			}
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if fi.IsDir() {
			if err := budget.addEntry(0); err != nil {
				return err
			}
			return os.MkdirAll(dstPath, fi.Mode().Perm())
		}
		if fi.Mode().IsRegular() {
			if err := budget.addEntry(fi.Size()); err != nil {
				return err
			}
			return copyRegularFile(ctx, srcPath, dstPath, fi.Mode().Perm())
		}
		return nil
	})
}

// copyChunkBytes is how much of a file is copied between two looks at the
// context, so that a time limit also stops one large file.
const copyChunkBytes = 4 << 20

func copyRegularFile(ctx context.Context, src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	for err == nil {
		if err = ctx.Err(); err == nil {
			_, err = io.CopyN(out, in, copyChunkBytes)
		}
	}
	if err != io.EOF {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}
