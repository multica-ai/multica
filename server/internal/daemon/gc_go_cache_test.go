package daemon

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/cli"
)

// writeGoCacheEntry creates one cache file of the given size, last used `idle` ago.
func writeGoCacheEntry(t *testing.T, cacheDir, shard, name string, size int, idle time.Duration) string {
	t.Helper()
	path := filepath.Join(cacheDir, shard, name)
	writeFile(t, path, size)
	used := time.Now().Add(-idle)
	if err := os.Chtimes(path, used, used); err != nil {
		t.Fatal(err)
	}
	return path
}

// writeGoCacheExecutable creates the directory `go run` caches a binary in.
func writeGoCacheExecutable(t *testing.T, cacheDir, shard, id string, size int, idle time.Duration) string {
	t.Helper()
	dir := filepath.Join(cacheDir, shard, id+"-d")
	bin := filepath.Join(dir, "server")
	writeFile(t, bin, size)
	used := time.Now().Add(-idle)
	for _, path := range []string{bin, dir} {
		if err := os.Chtimes(path, used, used); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func pathExists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return err == nil
}

func TestPruneGoBuildCacheEvictsLeastRecentlyUsedDownToTarget(t *testing.T) {
	t.Parallel()
	cache := t.TempDir()
	oldest := writeGoCacheEntry(t, cache, "0a", "aaaa-d", 4000, 30*time.Hour)
	older := writeGoCacheEntry(t, cache, "ff", "bbbb-d", 4000, 20*time.Hour)
	action := writeGoCacheEntry(t, cache, "ff", "bbbb-a", 100, 20*time.Hour)
	newer := writeGoCacheEntry(t, cache, "3c", "cccc-d", 4000, 5*time.Hour)

	// 12100 bytes held, 8100 allowed: only the oldest output has to go.
	got := pruneGoBuildCache(cache, 8100, 0, 2*time.Hour, time.Now(), nil)

	if got.removed != 1 || got.freedBytes != 4000 || got.remainingBytes != 8100 {
		t.Fatalf("prune = %+v, want 1 entry / 4000 bytes freed / 8100 remaining", got)
	}
	if pathExists(t, oldest) {
		t.Fatal("the least recently used entry survived")
	}
	for _, kept := range []string{older, action, newer} {
		if !pathExists(t, kept) {
			t.Fatalf("%s was evicted although the cache was already at its target", filepath.Base(kept))
		}
	}
}

func TestPruneGoBuildCacheNeverEvictsRecentlyUsedEntries(t *testing.T) {
	t.Parallel()
	cache := t.TempDir()
	stale := writeGoCacheEntry(t, cache, "00", "aaaa-d", 4000, 3*time.Hour)
	// A build that started within the last hour may still be reading these.
	inUse := writeGoCacheEntry(t, cache, "00", "bbbb-d", 4000, 90*time.Minute)
	fresh := writeGoCacheEntry(t, cache, "01", "cccc-d", 4000, time.Minute)

	got := pruneGoBuildCache(cache, 0, 0, 2*time.Hour, time.Now(), nil)

	if got.removed != 1 || got.remainingBytes != 8000 {
		t.Fatalf("prune = %+v, want only the entry idle past the floor removed", got)
	}
	if pathExists(t, stale) || !pathExists(t, inUse) || !pathExists(t, fresh) {
		t.Fatal("eviction did not stop at the idle floor")
	}
}

func TestPruneGoBuildCacheSkipsExecutablesInUseOrUnknown(t *testing.T) {
	t.Parallel()
	cache := t.TempDir()
	running := writeGoCacheExecutable(t, cache, "aa", "1111", 4000, 30*time.Hour)
	finished := writeGoCacheExecutable(t, cache, "bb", "2222", 4000, 29*time.Hour)

	// Without a way to tell, no executable is touched.
	if got := pruneGoBuildCache(cache, 0, 0, 2*time.Hour, time.Now(), nil); got.removed != 0 || got.skippedInUse != 2 {
		t.Fatalf("prune without a process check = %+v, want both executables skipped", got)
	}

	got := pruneGoBuildCache(cache, 0, 0, 2*time.Hour, time.Now(), func(dir string) bool { return dir == running })

	if got.removed != 1 || got.skippedInUse != 1 || got.freedBytes != 4000 {
		t.Fatalf("prune = %+v, want the finished executable removed and the running one skipped", got)
	}
	if !pathExists(t, filepath.Join(running, "server")) {
		t.Fatal("an executable a process is running was deleted")
	}
	if pathExists(t, finished) {
		t.Fatal("an executable nothing runs survived")
	}
}

func TestPruneGoBuildCacheOnlyTouchesCacheEntries(t *testing.T) {
	t.Parallel()
	cache := t.TempDir()
	old := 100 * time.Hour
	foreign := []string{
		writeGoCacheEntry(t, cache, "", "README", 4000, old),
		writeGoCacheEntry(t, cache, "", "trim.txt", 4000, old),
		writeGoCacheEntry(t, cache, "0a", "notes.txt", 4000, old),
		writeGoCacheEntry(t, cache, "fuzz", "corpus-d", 4000, old),
	}
	entry := writeGoCacheEntry(t, cache, "0a", "aaaa-d", 4000, old)

	got := pruneGoBuildCache(cache, 0, 0, 2*time.Hour, time.Now(), nil)

	if got.removed != 1 || pathExists(t, entry) {
		t.Fatalf("prune = %+v, want exactly the cache entry removed", got)
	}
	for _, path := range foreign {
		if !pathExists(t, path) {
			t.Fatalf("%s is not a cache entry and was deleted", path)
		}
	}
}

func TestPruneTaskGoCacheFreesExtraBytesBelowItsCap(t *testing.T) {
	t.Parallel()
	cache := t.TempDir()
	oldest := writeGoCacheEntry(t, cache, "0a", "aaaa-d", 4000, 30*time.Hour)
	newer := writeGoCacheEntry(t, cache, "0b", "bbbb-d", 4000, 10*time.Hour)
	d := &Daemon{
		cfg:        Config{GCGoCacheMaxBytes: 1 << 20},
		logger:     slog.Default(),
		goCacheDir: cache,
	}

	// Well under its cap, so a regular cycle leaves it alone.
	stats := &gcStats{byPattern: map[string]int{}}
	d.pruneTaskGoCache(context.Background(), 0, stats)
	if stats.goCacheEntriesReclaimed != 0 || !pathExists(t, oldest) {
		t.Fatalf("a cache under its cap was trimmed: %+v", stats)
	}

	// A low disk asks for 3000 bytes back; one entry covers it.
	d.pruneTaskGoCache(context.Background(), 3000, stats)
	if stats.goCacheEntriesReclaimed != 1 || stats.bytesReclaimed != 4000 {
		t.Fatalf("stats = %+v, want one entry / 4000 bytes reclaimed", stats)
	}
	if pathExists(t, oldest) || !pathExists(t, newer) {
		t.Fatal("disk pressure did not evict exactly the least recently used entry")
	}
}

func TestResolveTaskGoCacheDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(cli.TaskConfigRootEnv, "")
	t.Setenv("GOCACHE", "")
	t.Setenv("GOENV", "off")
	enabled := Config{GCEnabled: true, GCGoCacheMaxBytes: 1 << 30}

	want := filepath.Join(home, ".multica", "cache", "go-build")
	if got := resolveTaskGoCacheDir(enabled, slog.Default()); got != want {
		t.Fatalf("task go cache dir = %q, want %q", got, want)
	}
	if info, err := os.Stat(want); err != nil || !info.IsDir() {
		t.Fatalf("the task go cache dir was not created: %v", err)
	}

	for name, cfg := range map[string]Config{
		"cap of zero": {GCEnabled: true},
		"gc disabled": {GCGoCacheMaxBytes: 1 << 30},
	} {
		if got := resolveTaskGoCacheDir(cfg, slog.Default()); got != "" {
			t.Fatalf("%s: task go cache dir = %q, want none", name, got)
		}
	}

	// A cache the user chose stays in charge, whichever way they chose it.
	t.Setenv("GOCACHE", filepath.Join(home, "my-cache"))
	if got := resolveTaskGoCacheDir(enabled, slog.Default()); got != "" {
		t.Fatalf("GOCACHE in the environment was overridden with %q", got)
	}
	t.Setenv("GOCACHE", "")
	goEnv := filepath.Join(home, "go-env")
	if err := os.WriteFile(goEnv, []byte("GOFLAGS=-trimpath\nGOCACHE=/somewhere/else\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOENV", goEnv)
	if got := resolveTaskGoCacheDir(enabled, slog.Default()); got != "" {
		t.Fatalf("GOCACHE from `go env -w` was overridden with %q", got)
	}
	if err := os.WriteFile(goEnv, []byte("GOFLAGS=-trimpath\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := resolveTaskGoCacheDir(enabled, slog.Default()); got != want {
		t.Fatalf("a go env file without GOCACHE disabled the task cache: %q", got)
	}
}

// The cache only bounds anything if task processes actually build into it, and
// an agent that configured its own cache must keep it.
func TestRunTask_PointsGoBuildCacheAtDaemonOwnedDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	t.Parallel()

	daemonCache := filepath.Join(t.TempDir(), "task-go-build")
	for _, tc := range []struct {
		name      string
		customEnv map[string]string
		want      string
	}{
		{"daemon cache by default", nil, daemonCache},
		{"agent custom_env wins", map[string]string{"GOCACHE": "/agent/own/cache"}, "/agent/own/cache"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			captureFile := filepath.Join(t.TempDir(), "agent-env.txt")
			fakeBin := filepath.Join(t.TempDir(), "claude")
			script := `#!/bin/sh
printf '%s' "$GOCACHE" > "$CAPTURE_FILE"
IFS= read -r _
printf '%s\n' '{"type":"system","session_id":"sess-go-cache"}'
printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"session_id":"sess-go-cache","result":"done"}'
`
			writeTestExecutable(t, fakeBin, []byte(script))
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{}`))
			}))
			t.Cleanup(srv.Close)

			d := &Daemon{
				client:         NewClient(srv.URL),
				logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
				workspaces:     make(map[string]*workspaceState),
				runtimeIndex:   map[string]Runtime{"rt-1": {ID: "rt-1", Provider: "claude"}},
				activeEnvRoots: make(map[string]int),
				goCacheDir:     daemonCache,
				cfg: Config{
					WorkspacesRoot: t.TempDir(),
					AgentTimeout:   5 * time.Second,
					ServerBaseURL:  srv.URL,
					Agents:         map[string]AgentEntry{"claude": {Path: fakeBin}},
				},
			}
			customEnv := map[string]string{"CAPTURE_FILE": captureFile}
			for k, v := range tc.customEnv {
				customEnv[k] = v
			}
			task := Task{
				ID:          "task-go-cache",
				WorkspaceID: "ws-go-cache",
				RuntimeID:   "rt-1",
				IssueID:     "issue-go-cache",
				AgentID:     "agent-go-cache",
				AuthToken:   "mat_go_cache",
				Agent:       &AgentData{ID: "agent-go-cache", Name: "test-agent", CustomEnv: customEnv},
			}

			result, err := d.runTask(context.Background(), task, "claude", 0, slog.New(slog.NewTextHandler(io.Discard, nil)))
			if err != nil || result.Status != "completed" {
				t.Fatalf("runTask() = %q, %v (comment=%q)", result.Status, err, result.Comment)
			}
			raw, err := os.ReadFile(captureFile)
			if err != nil {
				t.Fatalf("read captured agent env: %v", err)
			}
			if got := strings.TrimSpace(string(raw)); got != tc.want {
				t.Fatalf("agent GOCACHE = %q, want %q", got, tc.want)
			}
		})
	}
}
