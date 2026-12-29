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
)

// Sweep-wide inspection caps; variables so tests can shrink them.
var (
	claudeOwnershipMaxBytesPerSweep = int64(256 << 20)
	claudeOwnershipMaxDirsPerSweep  = 1000
	claudeOwnershipSweepTimeout     = 10 * time.Second
)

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
) ([]string, string) {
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
	var orphans []string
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
		latestMtime := newestTranscriptMtime(fullPath, info.ModTime())
		if latestMtime.After(cutoff) {
			continue
		}
		if budget.exhausted() {
			break
		}
		owned, err := claudeTranscriptDirectoryIsOwnedOrphan(ctx, fullPath, workspacesRoot, budget)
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
		orphans = append(orphans, fullPath)
	}
	return orphans, after
}

// Shared Claude storage also contains projects whose encoded paths collide with
// Multica's prefix. Require recorded cwd evidence from every transcript before
// deleting a whole directory; missing or ambiguous evidence retains it. Bytes
// read are charged to the sweep budget; running out returns
// errClaudeOwnershipBudgetExhausted so the caller stops the sweep.
func claudeTranscriptDirectoryIsOwnedOrphan(ctx context.Context, dir, workspacesRoot string, budget *claudeOwnershipBudget) (bool, error) {
	root, err := util.ResolveSymlinks(workspacesRoot)
	if err != nil {
		return false, err
	}
	budget.dirs--
	seenTranscript := false
	checked := map[string]bool{}
	// Bound inspection of a single large history; exceeding it retains it.
	remaining := claudeOwnershipMaxBytesPerDir
	err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&linkedDirModes != 0 {
			return errors.New("linked transcript entry")
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() > remaining {
			return errors.New("transcript inspection limit")
		}
		remaining -= info.Size()
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		// Read lines within the already-verified file size and sweep budget so
		// large JSONL records (e.g., >1 MiB tool outputs or images) do not fail
		// with bufio.ErrTooLong and permanently pin orphan directories on disk.
		reader := bufio.NewReaderSize(&budgetedReader{r: io.LimitReader(f, info.Size()+1), budget: budget}, 64<<10)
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
			if fileRead > info.Size() {
				return errors.New("transcript inspection limit")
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
					if !filepath.IsAbs(record.Cwd) {
						return errors.New("transcript cwd does not match project directory")
					}
					cleanCwd := filepath.Clean(record.Cwd)
					projectDir, ok := claudeMatchedProjectDir(cleanCwd, filepath.Base(dir))
					if !ok {
						return errors.New("transcript cwd does not match project directory")
					}
					cwd, err := util.ResolveSymlinksBestEffort(record.Cwd)
					if err != nil {
						return err
					}
					if !isPathWithin(root, cwd) {
						return errors.New("transcript cwd outside workspaces")
					}
					if err := claudeTaskRootIsGone(root, cwd); err != nil {
						return err
					}
					if projectDir != cleanCwd {
						resolvedProject, err := util.ResolveSymlinksBestEffort(projectDir)
						if err != nil {
							return err
						}
						if !isPathWithin(root, resolvedProject) {
							return errors.New("transcript project directory outside workspaces")
						}
						if err := claudeTaskRootIsGone(root, resolvedProject); err != nil {
							return err
						}
					}
					checked[record.Cwd] = true
				}
			}
			if errors.Is(readErr, io.EOF) {
				break
			}
		}
		if !foundCwd {
			return errors.New("transcript has no cwd evidence")
		}
		seenTranscript = true
		return nil
	})
	if errors.Is(err, errClaudeOwnershipBudgetExhausted) {
		return false, err
	}
	return err == nil && seenTranscript, nil
}

// claudeMatchedProjectDir returns cleanCwd or the nearest parent directory
// whose encoded name equals projectDirName. Claude Code records the shell's
// current working directory in each JSONL entry, so once an agent runs `cd`
// into a checked-out repo subdirectory, later entries point beneath the project
// folder while still belonging to the same task transcript.
func claudeMatchedProjectDir(cleanCwd, projectDirName string) (string, bool) {
	for p := cleanCwd; ; {
		if encodeTranscriptCwd(p) == projectDirName {
			return p, true
		}
		parent := filepath.Dir(p)
		if parent == p {
			return "", false
		}
		p = parent
	}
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
	for _, dir := range orphans {
		if ctx.Err() != nil {
			break
		}
		size := physicalReclaimableDirBytes(dir)
		if err := os.RemoveAll(dir); err != nil {
			if logger != nil {
				logger.Warn("gc: remove orphan claude session dir failed", "dir", dir, "error", err)
			}
			continue
		}
		removed++
		bytesReclaimed += size
		if logger != nil {
			logger.Info("gc: removed orphan claude session dir", "dir", dir, "bytes", size)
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
	for _, dir := range orphans {
		count++
		bytes += physicalReclaimableDirBytes(dir)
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
