package daemon

import (
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// persistedPath returns the PATH the operating system would give a process
// started now, or "" where there is no such record. Only Windows has one.
//
// A var so tests neither read the host's PATH nor write to it.
var persistedPath = readPersistedPath

var adoptPersistedPathMu sync.Mutex

// adoptPersistedPath appends directories that were added to the persisted PATH
// after this process started to the daemon's own PATH.
//
// Installers on Windows add their directory to the PATH stored in the registry.
// A running process keeps the copy it was started with, so without this a
// long-lived daemon never sees a CLI installed that way. macOS and Linux do not
// need it: the login-shell fallback covers the same gap there.
//
// The daemon's own PATH is updated, not just the lookup, because finding the
// CLI is not enough to run it: an npm `.cmd` shim also needs `node`, for the
// version probe as well as for tasks, and that can live in another new
// directory. Every child environment is built from this PATH.
//
// Append-only, so a command that already resolves keeps resolving to the same
// file and directories a task puts first (the gh proxy) stay first.
func adoptPersistedPath() {
	adoptPersistedPathMu.Lock()
	defer adoptPersistedPathMu.Unlock()

	persisted, err := persistedPath()
	if err != nil {
		slog.Warn("read the persisted PATH failed; newly installed agent CLIs may stay undetected until the daemon restarts", "error", err)
		return
	}
	merged, added := appendMissingPathDirs(os.Getenv("PATH"), persisted)
	if len(added) == 0 {
		return
	}
	if err := os.Setenv("PATH", merged); err != nil {
		slog.Warn("extend the daemon PATH failed", "error", err)
		return
	}
	slog.Info("added new PATH directories to the running daemon", "dirs", added)
}

// appendMissingPathDirs appends the absolute directories in persisted that
// current does not list, in order, and returns them separately as added.
// Relative entries are dropped: they would resolve against the daemon's working
// directory. A current value with an unclosed quote is returned as is: Windows
// would read anything appended to it as part of the quoted directory.
func appendMissingPathDirs(current, persisted string) (merged string, added []string) {
	if strings.Count(current, `"`)%2 != 0 {
		return current, nil
	}
	key := func(dir string) string {
		dir = filepath.Clean(dir)
		if runtime.GOOS == "windows" {
			dir = strings.ToLower(dir)
		}
		return dir
	}
	seen := map[string]bool{}
	for _, dir := range filepath.SplitList(current) {
		if dir != "" {
			seen[key(dir)] = true
		}
	}
	for _, dir := range filepath.SplitList(persisted) {
		// A directory containing the separator would need quoting to survive.
		if !filepath.IsAbs(dir) || strings.ContainsRune(dir, os.PathListSeparator) || seen[key(dir)] {
			continue
		}
		seen[key(dir)] = true
		added = append(added, dir)
	}
	if len(added) == 0 {
		return current, nil
	}
	sep := string(os.PathListSeparator)
	merged = strings.Join(added, sep)
	if current = strings.TrimRight(current, sep); current != "" {
		merged = current + sep + merged
	}
	return merged, added
}
