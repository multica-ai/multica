package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/internal/util"
)

const (
	// DefaultGCClaudeSessionTTL is the idle retention window before orphan
	// Claude project transcript directories (whose Multica task workdir no
	// longer exists) are reclaimed.
	DefaultGCClaudeSessionTTL = 14 * 24 * time.Hour

	// DefaultGCClaudeSessionGrace prevents racing with a task whose workdir
	// was just created or rotated even if TTL is configured very low.
	DefaultGCClaudeSessionGrace = 1 * time.Hour

	// claudeOrphanSweepMaxPerCycle bounds work per GC pass so a massive
	// ~/.claude/projects directory never stalls the daemon GC loop.
	claudeOrphanSweepMaxPerCycle = 200

	// Ownership checks read transcript contents. These caps bound one sweep
	// (GC cycle, storage preview or manual cleanup) across all candidates, so
	// many old or retained histories cannot stall the disk-usage request or
	// hold the GC lock. Running out of budget only defers candidates to a
	// later sweep; it never makes anything eligible.
	claudeOwnershipMaxBytesPerDir = int64(64 << 20)

	// Cap transcript cwd length and directory depth before parent-prefix
	// matching so pathologically deep cwd strings cannot trigger quadratic
	// re-encoding stalls; exceeding either limit retains the folder.
	claudeOwnershipMaxCwdBytes = 4096
	claudeOwnershipMaxCwdDepth = 64
)

// Sweep-wide inspection caps; variables so tests can shrink them.
var (
	claudeOwnershipMaxBytesPerSweep = int64(256 << 20)
	claudeOwnershipMaxDirsPerSweep  = 1000
	claudeOwnershipSweepTimeout     = 10 * time.Second

	// Test hook invoked right after measuring size and right before re-verifying
	// a candidate directory's snapshot prior to os.RemoveAll. Always nil in
	// production.
	beforePruneClaudeOrphanDir func(dir string)
)

type claudeDirEntrySnapshot struct {
	relPath string
	info    os.FileInfo
}

type claudeOrphanCandidate struct {
	dir      string
	snapshot []claudeDirEntrySnapshot
}

// claudeOwnershipBudget is the shared inspection budget for one sweep.
type claudeOwnershipBudget struct {
	bytes    int64
	dirs     int
	deadline time.Time
}

func newClaudeOwnershipBudget(now time.Time) *claudeOwnershipBudget {
	return &claudeOwnershipBudget{
		bytes:    claudeOwnershipMaxBytesPerSweep,
		dirs:     claudeOwnershipMaxDirsPerSweep,
		deadline: now.Add(claudeOwnershipSweepTimeout),
	}
}

func (b *claudeOwnershipBudget) exhausted() bool {
	return b.dirs <= 0 || b.readExhausted()
}

func (b *claudeOwnershipBudget) readExhausted() bool {
	return b.bytes <= 0 || !time.Now().Before(b.deadline)
}

var errClaudeOwnershipBudgetExhausted = errors.New("claude ownership sweep budget exhausted")

// Pruning resumes after the last inspected name, including retained histories.
// Preview reads do not advance this position. Positions are process-local: a
// restart begins a new sweep without writing metadata into shared Claude data.
var claudeOrphanPrunePositions sync.Map

type claudeOrphanPrunePosition struct {
	mu    sync.Mutex
	after string
}

func claudePrunePosition(configDir, workspacesRoot string) *claudeOrphanPrunePosition {
	key := [2]string{filepath.Clean(configDir), filepath.Clean(workspacesRoot)}
	position, _ := claudeOrphanPrunePositions.LoadOrStore(key, &claudeOrphanPrunePosition{})
	return position.(*claudeOrphanPrunePosition)
}

// resolveDefaultClaudeConfigDir locates the user's Claude config directory,
// honoring an absolute CLAUDE_CONFIG_DIR override and otherwise defaulting to
// ~/.claude.
func resolveDefaultClaudeConfigDir() string {
	if configured := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); filepath.IsAbs(configured) {
		return filepath.Clean(configured)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".claude")
}

// claudeEncodedRootPrefixes returns encoded candidate prefixes
// ("<encoded-root>-") for both the raw and symlink-resolved forms of
// workspacesRoot. Encoding is lossy, so a match does not establish ownership.
func claudeEncodedRootPrefixes(workspacesRoot string) []string {
	if workspacesRoot == "" {
		return nil
	}
	seen := map[string]struct{}{}
	var out []string
	add := func(p string) {
		clean := filepath.Clean(p)
		if clean == "" || clean == "." || clean == string(filepath.Separator) {
			return
		}
		prefix := encodeTranscriptCwd(clean) + "-"
		if _, dup := seen[prefix]; dup {
			return
		}
		seen[prefix] = struct{}{}
		out = append(out, prefix)
	}
	add(workspacesRoot)
	if abs, err := filepath.Abs(workspacesRoot); err == nil {
		add(abs)
		if resolved, err := util.ResolveSymlinks(abs); err == nil && resolved != "" {
			add(resolved)
		}
	}
	return out
}

// collectLiveClaudeEncodedCwds forward-encodes every existing task path under
// workspacesRoot (taskDir, workdir, workdir/*, worktree) plus any activeRoots.
// Forward encoding avoids lossy reverse-decoding of "-" back to path separators
// because Multica workspace and task directory names themselves contain hyphens.
func collectLiveClaudeEncodedCwds(workspacesRoot string, activeRoots []string) map[string]struct{} {
	live := map[string]struct{}{}
	addPath := func(p string) {
		if p == "" {
			return
		}
		clean := filepath.Clean(p)
		live[encodeTranscriptCwd(clean)] = struct{}{}
		if resolved, err := util.ResolveSymlinks(clean); err == nil && resolved != "" {
			live[encodeTranscriptCwd(filepath.Clean(resolved))] = struct{}{}
		}
	}

	for _, r := range activeRoots {
		addPath(r)
	}

	wsEntries, err := os.ReadDir(workspacesRoot)
	if err != nil {
		return live
	}
	for _, ws := range wsEntries {
		if !ws.IsDir() || strings.HasPrefix(ws.Name(), ".") {
			continue
		}
		wsDir := filepath.Join(workspacesRoot, ws.Name())
		taskEntries, err := os.ReadDir(wsDir)
		if err != nil {
			continue
		}
		for _, t := range taskEntries {
			if !t.IsDir() || strings.HasPrefix(t.Name(), ".") {
				continue
			}
			taskDir := filepath.Join(wsDir, t.Name())
			addPath(taskDir)
			addPath(filepath.Join(taskDir, "worktree"))
			workdir := filepath.Join(taskDir, "workdir")
			addPath(workdir)
			if repos, err := os.ReadDir(workdir); err == nil {
				for _, r := range repos {
					if r.IsDir() && !strings.HasPrefix(r.Name(), ".") {
						addPath(filepath.Join(workdir, r.Name()))
					}
				}
			}
		}
	}
	return live
}

// claudeOrphanCandidates returns orphan transcript directories under
// `<claudeConfigDir>/projects` that strictly belong to workspacesRoot, have no
// corresponding live working directory or active task, and have been untouched
// longer than max(ttl, grace).
func claudeOrphanCandidates(
	ctx context.Context,
	claudeConfigDir string,
	workspacesRoot string,
	activeRoots []string,
	ttl time.Duration,
	grace time.Duration,
	now time.Time,
	maxItems int,
	after string,
) ([]claudeOrphanCandidate, string) {
	if claudeConfigDir == "" || workspacesRoot == "" || ttl <= 0 {
		return nil, after
	}
	projectsDir := filepath.Join(claudeConfigDir, "projects")
	pInfo, err := os.Lstat(projectsDir)
	if err != nil || pInfo.Mode()&linkedDirModes != 0 || !pInfo.IsDir() {
		return nil, after
	}
	prefixes := claudeEncodedRootPrefixes(workspacesRoot)
	if len(prefixes) == 0 {
		return nil, after
	}
	liveEncoded := collectLiveClaudeEncodedCwds(workspacesRoot, activeRoots)
	activePrefixes := make([]string, 0, len(activeRoots)*2)
	for _, r := range activeRoots {
		if r == "" {
			continue
		}
		clean := filepath.Clean(r)
		activePrefixes = append(activePrefixes, encodeTranscriptCwd(clean))
		if resolved, err := util.ResolveSymlinks(clean); err == nil && resolved != "" {
			activePrefixes = append(activePrefixes, encodeTranscriptCwd(filepath.Clean(resolved)))
		}
	}

	cutoffAge := ttl
	if grace > cutoffAge {
		cutoffAge = grace
	}
	cutoff := now.Add(-cutoffAge)

	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		return nil, after
	}

	budget := newClaudeOwnershipBudget(time.Now())
	var orphans []claudeOrphanCandidate
	inspected := 0
	start := sort.Search(len(entries), func(i int) bool { return entries[i].Name() > after })
	for offset := 0; offset < len(entries); offset++ {
		entry := entries[(start+offset)%len(entries)]
		if ctx.Err() != nil {
			break
		}
		if maxItems > 0 && len(orphans) >= maxItems {
			break
		}
		name := entry.Name()
		if !hasAnyPrefix(name, prefixes) {
			continue
		}
		if _, isLive := liveEncoded[name]; isLive {
			continue
		}
		if matchesAnyActivePrefix(name, activePrefixes) {
			continue
		}
		fullPath := filepath.Join(projectsDir, name)
		info, statErr := os.Lstat(fullPath)
		if statErr != nil || info.Mode()&linkedDirModes != 0 || !info.IsDir() {
			continue
		}
		// Cheap pre-filter on the directory and its direct children, so a
		// history in recent use costs no inspection budget. The ownership walk
		// below applies the same cutoff to every entry at any depth.
		latestMtime := newestTranscriptMtime(fullPath, info.ModTime())
		if latestMtime.After(cutoff) {
			continue
		}
		if budget.exhausted() {
			break
		}
		snapshot, owned, err := claudeTranscriptDirectoryIsOwnedOrphan(ctx, fullPath, workspacesRoot, cutoff, budget)
		// A spent budget can cut a read short and leave a truncated line that
		// looks malformed. Retry such a directory first next sweep with a fresh
		// budget; only the first directory of a sweep is passed over, since the
		// full budget already failed to finish it.
		incomplete := errors.Is(err, errClaudeOwnershipBudgetExhausted) ||
			(!owned && (ctx.Err() != nil || budget.readExhausted()))
		if incomplete && inspected > 0 {
			break
		}
		inspected++
		after = name
		if incomplete {
			break
		}
		if !owned {
			continue
		}
		orphans = append(orphans, claudeOrphanCandidate{dir: fullPath, snapshot: snapshot})
	}
	return orphans, after
}

// Shared Claude storage also contains projects whose encoded paths collide with
// Multica's prefix. Require recorded cwd evidence from every transcript before
// deleting a whole directory; missing or ambiguous evidence retains it, and so
// does any entry, at any depth, modified after cutoff. Bytes read are charged
// to the sweep budget; running out returns errClaudeOwnershipBudgetExhausted so
// the caller stops the sweep.
func claudeTranscriptDirectoryIsOwnedOrphan(ctx context.Context, dir, workspacesRoot string, cutoff time.Time, budget *claudeOwnershipBudget) ([]claudeDirEntrySnapshot, bool, error) {
	rawRoot, err := filepath.Abs(workspacesRoot)
	if err != nil {
		return nil, false, err
	}
	rawRoot = filepath.Clean(rawRoot)
	root, err := util.ResolveSymlinks(rawRoot)
	if err != nil {
		return nil, false, err
	}
	root = filepath.Clean(root)
	budget.dirs--
	seenTranscript := false
	checked := map[string]bool{}
	var snapshot []claudeDirEntrySnapshot
	// Bound inspection of a single large history; exceeding it retains it.
	remaining := claudeOwnershipMaxBytesPerDir
	err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if walkErr != nil {
			return walkErr
		}
		linfo, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if linfo.Mode()&linkedDirModes != 0 {
			return errors.New("linked transcript entry")
		}
		// A session keeps subagent transcripts and tool results in nested
		// directories and can write them long after the top-level files went
		// idle. Checking the stat that also goes into the snapshot means the
		// pre-delete comparison re-verifies this same mtime.
		if linfo.ModTime().After(cutoff) {
			return errors.New("transcript entry modified within retention")
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		snapshot = append(snapshot, claudeDirEntrySnapshot{relPath: rel, info: linfo})
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			return nil
		}
		if !linfo.Mode().IsRegular() || linfo.Size() > remaining {
			return errors.New("transcript inspection limit")
		}
		remaining -= linfo.Size()
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		openInfo, err := f.Stat()
		if err != nil {
			return err
		}
		if !claudeSameFileSnapshot(linfo, openInfo) {
			return errors.New("transcript changed before read")
		}
		// Read lines within the already-verified file size and sweep budget so
		// large JSONL records (e.g., >1 MiB tool outputs or images) do not fail
		// with bufio.ErrTooLong and permanently pin orphan directories on disk.
		reader := bufio.NewReaderSize(&budgetedReader{r: io.LimitReader(f, openInfo.Size()+1), budget: budget}, 64<<10)
		foundCwd := false
		var fileRead int64
		for {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			rawLine, readErr := reader.ReadBytes('\n')
			if readErr != nil && !errors.Is(readErr, io.EOF) {
				return readErr
			}
			fileRead += int64(len(rawLine))
			if fileRead > openInfo.Size() {
				return errors.New("transcript changed during read")
			}
			if len(rawLine) == 0 && errors.Is(readErr, io.EOF) {
				break
			}
			line := bytes.TrimSuffix(rawLine, []byte{'\n'})
			line = bytes.TrimSuffix(line, []byte{'\r'})
			var record struct {
				Cwd string `json:"cwd"`
			}
			if err := json.Unmarshal(line, &record); err != nil {
				return err
			}
			if record.Cwd != "" {
				foundCwd = true
				if !checked[record.Cwd] {
					if err := verifyClaudeTranscriptCwdOwnedOrphan(ctx, record.Cwd, filepath.Base(dir), rawRoot, root, budget); err != nil {
						return err
					}
					checked[record.Cwd] = true
				}
			}
			if errors.Is(readErr, io.EOF) {
				break
			}
		}
		afterFDInfo, err := f.Stat()
		if err != nil {
			return err
		}
		afterPathInfo, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if !claudeSameFileSnapshot(openInfo, afterFDInfo) || !claudeSameFileSnapshot(openInfo, afterPathInfo) {
			return errors.New("transcript changed after read")
		}
		if !foundCwd {
			return errors.New("transcript has no cwd evidence")
		}
		seenTranscript = true
		return nil
	})
	if errors.Is(err, errClaudeOwnershipBudgetExhausted) {
		return nil, false, err
	}
	if err != nil || !seenTranscript {
		return nil, false, nil
	}
	return snapshot, true, nil
}

func verifyClaudeTranscriptCwdOwnedOrphan(
	ctx context.Context,
	rawCwd string,
	projectDirName string,
	rawRoot string,
	resolvedRoot string,
	budget *claudeOwnershipBudget,
) error {
	if len(rawCwd) > claudeOwnershipMaxCwdBytes {
		return errors.New("transcript cwd exceeds length limit")
	}
	if !filepath.IsAbs(rawCwd) {
		return errors.New("transcript cwd does not match project directory")
	}
	if claudeHasParentDirSegment(rawCwd) {
		return errors.New("transcript cwd contains parent directory segment")
	}
	cleanCwd := filepath.Clean(rawCwd)
	if claudePathDepth(cleanCwd) > claudeOwnershipMaxCwdDepth {
		return errors.New("transcript cwd exceeds depth limit")
	}
	projectDir, ok, err := claudeMatchedProjectDir(ctx, cleanCwd, projectDirName, budget)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("transcript cwd does not match project directory")
	}
	if err := claudeOwnedOrphanPathIsGone(rawRoot, resolvedRoot, cleanCwd); err != nil {
		return err
	}
	if projectDir != cleanCwd {
		if err := claudeOwnedOrphanPathIsGone(rawRoot, resolvedRoot, projectDir); err != nil {
			return err
		}
	}
	return nil
}

// claudeOwnedOrphanPathIsGone verifies both the unresolved path (so a symlink
// at <root>/<ws>/<task> is caught by Lstat rather than followed away to a
// missing target) and the symlink-resolved path (so a link cannot point outside
// workspacesRoot or into a live task).
func claudeOwnedOrphanPathIsGone(rawRoot, resolvedRoot, cleanPath string) error {
	rel, ok := claudeUnresolvedRelToRoot(rawRoot, resolvedRoot, cleanPath)
	if !ok {
		return errors.New("transcript cwd outside workspaces")
	}
	if err := claudeTaskRootIsGone(resolvedRoot, filepath.Join(resolvedRoot, rel)); err != nil {
		return err
	}
	resolved, err := util.ResolveSymlinksBestEffort(cleanPath)
	if err != nil {
		return err
	}
	if !isPathWithin(resolvedRoot, resolved) {
		return errors.New("transcript cwd outside workspaces")
	}
	return claudeTaskRootIsGone(resolvedRoot, resolved)
}

// claudeUnresolvedRelToRoot extracts the path relative to workspacesRoot
// without resolving symlinked workspace or task components beneath the root,
// while still accepting a workspacesRoot that is itself a symlink alias.
func claudeUnresolvedRelToRoot(rawRoot, resolvedRoot, cleanPath string) (string, bool) {
	if isPathWithin(resolvedRoot, cleanPath) {
		rel, err := filepath.Rel(resolvedRoot, cleanPath)
		return rel, err == nil
	}
	if rawRoot != "" && isPathWithin(rawRoot, cleanPath) {
		rel, err := filepath.Rel(rawRoot, cleanPath)
		return rel, err == nil
	}
	// Handle an alternate alias of workspacesRoot whose encoded path matches
	// the encoded root (e.g. /a-b -> /a/b). Walk all ancestors so an alias
	// beneath the root (such as a task symlink pointing back to the root)
	// cannot hijack the match; retain if more than one ancestor could be the
	// root or if the matched ancestor's encoded path does not match the root.
	encodedRoots := map[string]struct{}{
		encodeTranscriptCwd(resolvedRoot): {},
	}
	if rawRoot != "" {
		encodedRoots[encodeTranscriptCwd(rawRoot)] = struct{}{}
	}
	var matchedAncestor string
	resolvedMatches := 0
	for p := filepath.Dir(cleanPath); ; {
		if r, err := util.ResolveSymlinks(p); err == nil && filepath.Clean(r) == resolvedRoot {
			resolvedMatches++
			if resolvedMatches > 1 {
				return "", false
			}
			if _, ok := encodedRoots[encodeTranscriptCwd(p)]; ok {
				matchedAncestor = p
			}
		}
		parent := filepath.Dir(p)
		if parent == p {
			break
		}
		p = parent
	}
	if matchedAncestor == "" {
		return "", false
	}
	rel, err := filepath.Rel(matchedAncestor, cleanPath)
	return rel, err == nil
}

func claudeHasParentDirSegment(rawPath string) bool {
	for _, seg := range strings.FieldsFunc(rawPath, func(r rune) bool {
		return r == '/' || r == '\\'
	}) {
		if seg == ".." {
			return true
		}
	}
	return false
}

func claudePathDepth(cleanPath string) int {
	trimmed := strings.TrimPrefix(cleanPath, filepath.VolumeName(cleanPath))
	trimmed = strings.Trim(trimmed, string(filepath.Separator))
	if trimmed == "" {
		return 0
	}
	return strings.Count(trimmed, string(filepath.Separator)) + 1
}

// claudeMatchedProjectDir returns cleanCwd or the nearest parent directory
// whose encoded name equals projectDirName. Claude Code records the shell's
// current working directory in each JSONL entry, so once an agent runs `cd`
// into a checked-out repo subdirectory, later entries point beneath the project
// folder while still belonging to the same task transcript.
func claudeMatchedProjectDir(ctx context.Context, cleanCwd, projectDirName string, budget *claudeOwnershipBudget) (string, bool, error) {
	for p := cleanCwd; ; {
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
		if budget != nil && budget.readExhausted() {
			return "", false, errClaudeOwnershipBudgetExhausted
		}
		if encodeTranscriptCwd(p) == projectDirName {
			return p, true, nil
		}
		parent := filepath.Dir(p)
		if parent == p {
			return "", false, nil
		}
		p = parent
	}
}

func claudeSameFileSnapshot(a, b os.FileInfo) bool {
	return os.SameFile(a, b) &&
		a.Mode() == b.Mode() &&
		a.Size() == b.Size() &&
		a.ModTime().Equal(b.ModTime())
}

// claudeDirSnapshotUnchanged re-walks dir right before deletion and verifies
// every entry (identity, mode, size, mtime) and the set of relative paths match
// what the ownership scan verified. Any concurrent append, replacement, or new
// file causes the directory to be retained.
func claudeDirSnapshotUnchanged(dir string, expected []claudeDirEntrySnapshot) bool {
	if len(expected) == 0 {
		return false
	}
	var current []claudeDirEntrySnapshot
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		linfo, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if linfo.Mode()&linkedDirModes != 0 {
			return errors.New("linked transcript entry")
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		current = append(current, claudeDirEntrySnapshot{relPath: rel, info: linfo})
		return nil
	})
	if err != nil || len(current) != len(expected) {
		return false
	}
	for i := range expected {
		if current[i].relPath != expected[i].relPath || !claudeSameFileSnapshot(expected[i].info, current[i].info) {
			return false
		}
	}
	return true
}

// claudeTaskRootIsGone proves that cwd (already resolved and within root)
// belongs to a <root>/<workspace>/<task> directory that no longer exists. It
// uses Lstat so a dangling link at either level counts as present, not gone,
// and it rejects daemon-internal dot directories such as .repos or .gc-trash.
func claudeTaskRootIsGone(root, cwd string) error {
	rel, err := filepath.Rel(root, cwd)
	if err != nil {
		return err
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) < 2 {
		return errors.New("transcript cwd outside a task")
	}
	if strings.HasPrefix(parts[0], ".") || strings.HasPrefix(parts[1], ".") {
		return errors.New("transcript cwd inside an internal directory")
	}
	wsInfo, err := os.Lstat(filepath.Join(root, parts[0]))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if wsInfo.Mode()&linkedDirModes != 0 || !wsInfo.IsDir() {
		return errors.New("workspace entry is not a plain directory")
	}
	if _, err := os.Lstat(filepath.Join(root, parts[0], parts[1])); !errors.Is(err, os.ErrNotExist) {
		return errors.New("task still exists or cannot be inspected")
	}
	return nil
}

// budgetedReader charges bytes read to the sweep budget and stops reading
// once the budget (bytes or wall-clock) is spent.
type budgetedReader struct {
	r      io.Reader
	budget *claudeOwnershipBudget
}

func (b *budgetedReader) Read(p []byte) (int, error) {
	if b.budget.bytes <= 0 || !time.Now().Before(b.budget.deadline) {
		return 0, errClaudeOwnershipBudgetExhausted
	}
	if int64(len(p)) > b.budget.bytes {
		p = p[:b.budget.bytes]
	}
	n, err := b.r.Read(p)
	b.budget.bytes -= int64(n)
	return n, err
}

// PruneClaudeOrphanSessions removes bounded orphan Claude project transcript
// directories under `<claudeConfigDir>/projects` belonging exclusively to
// destroyed task workdirs under workspacesRoot.
func PruneClaudeOrphanSessions(
	ctx context.Context,
	claudeConfigDir string,
	workspacesRoot string,
	activeRoots []string,
	ttl time.Duration,
	grace time.Duration,
	now time.Time,
	maxPerCycle int,
	logger *slog.Logger,
) (removed int, bytesReclaimed int64) {
	if maxPerCycle <= 0 {
		maxPerCycle = claudeOrphanSweepMaxPerCycle
	}
	position := claudePrunePosition(claudeConfigDir, workspacesRoot)
	position.mu.Lock()
	after := position.after
	position.mu.Unlock()
	orphans, after := claudeOrphanCandidates(ctx, claudeConfigDir, workspacesRoot, activeRoots, ttl, grace, now, maxPerCycle, after)
	position.mu.Lock()
	position.after = after
	position.mu.Unlock()
	for _, candidate := range orphans {
		if ctx.Err() != nil {
			break
		}
		size := physicalReclaimableDirBytesContext(ctx, candidate.dir)
		if ctx.Err() != nil {
			break
		}
		if beforePruneClaudeOrphanDir != nil {
			beforePruneClaudeOrphanDir(candidate.dir)
		}
		if !claudeDirSnapshotUnchanged(candidate.dir, candidate.snapshot) {
			if logger != nil {
				logger.Info("gc: retaining claude session dir that changed after scan", "dir", candidate.dir)
			}
			continue
		}
		if err := os.RemoveAll(candidate.dir); err != nil {
			if logger != nil {
				logger.Warn("gc: remove orphan claude session dir failed", "dir", candidate.dir, "error", err)
			}
			continue
		}
		removed++
		bytesReclaimed += size
		if logger != nil {
			logger.Info("gc: removed orphan claude session dir", "dir", candidate.dir, "bytes", size)
		}
	}
	return removed, bytesReclaimed
}

// MeasureClaudeOrphanSessions reports the count and reclaimable bytes of
// eligible orphan Claude transcript directories without deleting them.
func MeasureClaudeOrphanSessions(
	ctx context.Context,
	claudeConfigDir string,
	workspacesRoot string,
	activeRoots []string,
	ttl time.Duration,
	grace time.Duration,
	now time.Time,
) (count int, bytes int64) {
	orphans, _ := claudeOrphanCandidates(ctx, claudeConfigDir, workspacesRoot, activeRoots, ttl, grace, now, claudeOrphanSweepMaxPerCycle, "")
	for _, candidate := range orphans {
		if ctx.Err() != nil {
			break
		}
		count++
		bytes += physicalReclaimableDirBytesContext(ctx, candidate.dir)
	}
	return count, bytes
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

func matchesAnyActivePrefix(encoded string, activeEncoded []string) bool {
	for _, a := range activeEncoded {
		if a == "" {
			continue
		}
		if encoded == a || strings.HasPrefix(encoded, a+"-") {
			return true
		}
	}
	return false
}

func newestTranscriptMtime(dir string, dirMtime time.Time) time.Time {
	newest := dirMtime
	entries, err := os.ReadDir(dir)
	if err != nil {
		return newest
	}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
	}
	return newest
}

// activeEnvRootsSnapshot returns a point-in-time slice of active task env
// roots held by the daemon so orphan session scanners never touch a running
// task's transcript directory.
func (d *Daemon) activeEnvRootsSnapshot() []string {
	d.activeEnvRootsMu.Lock()
	defer d.activeEnvRootsMu.Unlock()
	out := make([]string, 0, len(d.activeEnvRoots))
	for root := range d.activeEnvRoots {
		out = append(out, root)
	}
	return out
}
