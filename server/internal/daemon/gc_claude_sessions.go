package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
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
)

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
) []string {
	if claudeConfigDir == "" || workspacesRoot == "" || ttl <= 0 {
		return nil
	}
	projectsDir := filepath.Join(claudeConfigDir, "projects")
	pInfo, err := os.Lstat(projectsDir)
	if err != nil || pInfo.Mode()&linkedDirModes != 0 || !pInfo.IsDir() {
		return nil
	}
	prefixes := claudeEncodedRootPrefixes(workspacesRoot)
	if len(prefixes) == 0 {
		return nil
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
		return nil
	}

	var orphans []string
	for _, entry := range entries {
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
		if !claudeTranscriptDirectoryIsOwnedOrphan(ctx, fullPath, workspacesRoot) {
			continue
		}
		orphans = append(orphans, fullPath)
	}
	return orphans
}

// Shared Claude storage also contains projects whose encoded paths collide with
// Multica's prefix. Require recorded cwd evidence from every transcript before
// deleting a whole directory; missing or ambiguous evidence retains it.
func claudeTranscriptDirectoryIsOwnedOrphan(ctx context.Context, dir, workspacesRoot string) bool {
	root, err := util.ResolveSymlinks(workspacesRoot)
	if err != nil {
		return false
	}
	seenTranscript := false
	checked := map[string]bool{}
	// Bound inspection of large histories; exceeding the budget retains them.
	remaining := int64(64 << 20)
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
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 64<<10), 1<<20)
		foundCwd := false
		for scanner.Scan() {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			var record struct {
				Cwd string `json:"cwd"`
			}
			if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
				return err
			}
			if record.Cwd == "" {
				continue
			}
			foundCwd = true
			if checked[record.Cwd] {
				continue
			}
			if !filepath.IsAbs(record.Cwd) || encodeTranscriptCwd(filepath.Clean(record.Cwd)) != filepath.Base(dir) {
				return errors.New("transcript cwd does not match project directory")
			}
			cwd, err := util.ResolveSymlinksBestEffort(record.Cwd)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, cwd)
			if err != nil || !isPathWithin(root, cwd) {
				return errors.New("transcript cwd outside workspaces")
			}
			parts := strings.Split(rel, string(filepath.Separator))
			if len(parts) < 2 {
				return errors.New("transcript cwd outside a task")
			}
			taskRoot := filepath.Join(root, parts[0], parts[1])
			if _, err := os.Stat(taskRoot); !errors.Is(err, os.ErrNotExist) {
				return errors.New("task still exists or cannot be inspected")
			}
			checked[record.Cwd] = true
		}
		if err := scanner.Err(); err != nil {
			return err
		}
		if !foundCwd {
			return errors.New("transcript has no cwd evidence")
		}
		seenTranscript = true
		return nil
	})
	return err == nil && seenTranscript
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
	orphans := claudeOrphanCandidates(ctx, claudeConfigDir, workspacesRoot, activeRoots, ttl, grace, now, maxPerCycle)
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
	orphans := claudeOrphanCandidates(ctx, claudeConfigDir, workspacesRoot, activeRoots, ttl, grace, now, claudeOrphanSweepMaxPerCycle)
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
