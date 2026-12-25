package daemon

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/cli"
)

// goCacheMinIdle is how long an entry must go unused before the daemon may
// evict it. The Go toolchain refreshes an entry's mtime when a build uses it,
// at most once an hour, so everything a running build still reads is younger
// than this.
const goCacheMinIdle = 2 * time.Hour

// resolveTaskGoCacheDir returns the Go build cache that task processes are
// pointed at, or "" to leave GOCACHE alone.
//
// The toolchain's own cache has no size limit: it drops an entry only after
// five days without use. Concurrent tasks that each compile a different
// revision of a large module write far more than a disk holds in five days
// (MUL-12136). Tasks therefore share a cache the daemon owns and can cap,
// which also keeps the daemon from ever deleting from the user's own cache.
func resolveTaskGoCacheDir(cfg Config, logger *slog.Logger) string {
	if !cfg.GCEnabled || cfg.GCGoCacheMaxBytes <= 0 || userConfiguredGoCache() {
		return ""
	}
	base, err := cli.ProfileDir("")
	if err != nil {
		return ""
	}
	dir := filepath.Join(base, "cache", "go-build")
	// The toolchain exits when it cannot create GOCACHE, so a directory the
	// daemon cannot create must not reach a task.
	if err := os.MkdirAll(dir, 0o755); err != nil {
		if logger != nil {
			logger.Warn("gc: task go build cache unavailable; tasks keep the default GOCACHE", "error", err)
		}
		return ""
	}
	return dir
}

// userConfiguredGoCache reports whether the daemon's user chose a build cache
// themselves, through the environment or through `go env -w`. Either is left
// in charge: an injected GOCACHE would silently override the second.
func userConfiguredGoCache() bool {
	if strings.TrimSpace(os.Getenv("GOCACHE")) != "" {
		return true
	}
	path := strings.TrimSpace(os.Getenv("GOENV"))
	if path == "off" {
		return false
	}
	if path == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return false
		}
		path = filepath.Join(dir, "go", "env")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "GOCACHE=") {
			return true
		}
	}
	return false
}

// goCacheEntry is one evictable unit of a Go build cache: an action or output
// file, or the directory holding an executable cached by `go run`.
type goCacheEntry struct {
	path       string
	size       int64
	modTime    time.Time
	executable bool
}

// scanGoBuildCache lists the entries of a Go build cache and their total size.
// It reads only the layout the toolchain writes — <2 hex digits>/<id>-a and
// <id>-d — so pointing it at any other directory finds nothing to evict.
func scanGoBuildCache(dir string) ([]goCacheEntry, int64) {
	shards, err := os.ReadDir(dir)
	if err != nil {
		return nil, 0
	}
	var entries []goCacheEntry
	var total int64
	for _, shard := range shards {
		if !shard.IsDir() || !isGoCacheShard(shard.Name()) {
			continue
		}
		shardDir := filepath.Join(dir, shard.Name())
		items, err := os.ReadDir(shardDir)
		if err != nil {
			continue
		}
		for _, item := range items {
			name := item.Name()
			if !strings.HasSuffix(name, "-a") && !strings.HasSuffix(name, "-d") {
				continue
			}
			info, err := item.Info()
			if err != nil {
				continue
			}
			entry := goCacheEntry{path: filepath.Join(shardDir, name), modTime: info.ModTime()}
			switch {
			case info.IsDir():
				entry.executable = true
				entry.size, entry.modTime = goCacheExecutableUsage(entry.path, info.ModTime())
			case info.Mode().IsRegular():
				entry.size = info.Size()
			default:
				continue
			}
			entries = append(entries, entry)
			total += entry.size
		}
	}
	return entries, total
}

func isGoCacheShard(name string) bool {
	if len(name) != 2 {
		return false
	}
	for _, c := range name {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// goCacheExecutableUsage returns the size of a cached executable's directory
// and the most recent use of anything in it.
func goCacheExecutableUsage(dir string, newest time.Time) (int64, time.Time) {
	var size int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		size += info.Size()
		if info.ModTime().After(newest) {
			newest = info.ModTime()
		}
		return nil
	})
	return size, newest
}

type goCachePruneResult struct {
	removed        int
	freedBytes     int64
	remainingBytes int64
	skippedInUse   int
}

// pruneGoBuildCache evicts the least recently used entries of the cache at dir
// until it holds at most maxBytes and, when extraBytes is positive, until that
// much has been freed. Entries used within minIdle are never evicted, so the
// cache can stay above the target while builds are busy.
// executableInUse reports whether a process is running a cached executable;
// those are skipped, and so is every executable when it cannot tell.
func pruneGoBuildCache(dir string, maxBytes, extraBytes int64, minIdle time.Duration, now time.Time, executableInUse func(dir string) bool) goCachePruneResult {
	entries, total := scanGoBuildCache(dir)
	result := goCachePruneResult{remainingBytes: total}
	targetBytes := maxBytes
	if extraBytes > 0 {
		targetBytes = max(min(maxBytes, total-extraBytes), 0)
	}
	if total <= targetBytes {
		return result
	}
	sort.Slice(entries, func(i, j int) bool {
		if !entries[i].modTime.Equal(entries[j].modTime) {
			return entries[i].modTime.Before(entries[j].modTime)
		}
		return entries[i].path < entries[j].path
	})
	for _, entry := range entries {
		if result.remainingBytes <= targetBytes || now.Sub(entry.modTime) < minIdle {
			break
		}
		if entry.executable {
			if executableInUse == nil || executableInUse(entry.path) {
				result.skippedInUse++
				continue
			}
			if err := os.RemoveAll(entry.path); err != nil {
				continue
			}
		} else if err := os.Remove(entry.path); err != nil {
			continue
		}
		result.removed++
		result.freedBytes += entry.size
		result.remainingBytes -= entry.size
	}
	return result
}

// errProcessListUnavailable means the running processes could not be listed,
// so nothing can be said about which executables are in use.
var errProcessListUnavailable = errors.New("process list unavailable")

// runningCommandLines returns the command line of every running process.
func runningCommandLines(ctx context.Context) ([]string, error) {
	if runtime.GOOS == "windows" {
		return nil, errProcessListUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-A", "-ww", "-o", "args=").Output()
	if err != nil {
		return nil, errProcessListUnavailable
	}
	return strings.Split(string(out), "\n"), nil
}

// pruneTaskGoCache holds the task Go build cache to its configured size.
// extraBytes asks it to free that much beyond what the cap alone requires,
// which is how a low disk reclaims regenerable build output first.
func (d *Daemon) pruneTaskGoCache(ctx context.Context, extraBytes int64, stats *gcStats) {
	if d.goCacheDir == "" || ctx.Err() != nil {
		return
	}
	// Listed once, and only when an executable is actually up for eviction.
	var commandLines []string
	var listErr error
	listed := false
	executableInUse := func(dir string) bool {
		if !listed {
			commandLines, listErr = runningCommandLines(ctx)
			listed = true
		}
		if listErr != nil {
			return true
		}
		prefix := dir + string(os.PathSeparator)
		for _, line := range commandLines {
			if strings.Contains(line, prefix) {
				return true
			}
		}
		return false
	}
	result := pruneGoBuildCache(d.goCacheDir, d.cfg.GCGoCacheMaxBytes, extraBytes, goCacheMinIdle, time.Now(), executableInUse)
	if result.removed == 0 {
		return
	}
	stats.goCacheEntriesReclaimed += result.removed
	stats.bytesReclaimed += result.freedBytes
	d.logger.Info("gc: go build cache trimmed",
		"removed", result.removed,
		"bytes_reclaimed", result.freedBytes,
		"bytes_remaining", result.remainingBytes,
		"skipped_running_executables", result.skippedInUse,
		"max_bytes", d.cfg.GCGoCacheMaxBytes,
	)
}
