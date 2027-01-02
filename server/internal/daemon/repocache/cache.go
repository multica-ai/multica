// Package repocache manages bare git clone caches for workspace repositories.
// The daemon uses these caches as the source for creating per-task worktrees.
package repocache

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/processtree"
	"github.com/multica-ai/multica/server/internal/daemon/worktreemat"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/redact"
)

// gitEnv returns an environment for git subprocesses that contact remotes.
// It passes the full daemon environment so credential helpers (e.g. gh) can
// locate their config, and disables TTY prompting so auth failures produce
// clear errors instead of blocking on a non-existent terminal.
//
// GIT_TERMINAL_PROMPT=0 does not stop GUI credential helpers: on Windows the
// Git Credential Manager (credential.helper=manager) opens a login window —
// for GitLab hosts a browser OAuth page — for every clone/fetch that has no
// stored credential. Startup runs one sync goroutine per workspace in
// parallel, so a first open on a fresh machine sprayed dozens of GCM dialogs
// at once. GCM_INTERACTIVE=never keeps stored-credential lookup working but
// makes GCM fail fast instead of prompting, so background sync reports a
// clear error and the user authenticates deliberately once; the next sync
// cycle picks up the stored credential automatically.
//
// safe.directory=* is set via GIT_CONFIG_* env vars so git trusts all
// directories regardless of ownership. The daemon manages its own bare
// caches and worktrees, so the ownership check adds no security value
// and breaks CI environments where the runner UID differs from the
// directory owner.
func gitEnv() []string {
	return gitEnvWithConfig(nil)
}

// gitEnvWithConfig is gitEnv plus extra per-command config entries, appended
// after safe.directory so they apply to this one Git process only.
func gitEnvWithConfig(extra [][2]string) []string {
	base := withCMessages(os.Environ())

	// Find the existing GIT_CONFIG_COUNT so we append at the next index
	// rather than overwriting any env-scoped git config (auth, URL
	// rewrites, extra headers, etc.).
	existing := 0
	for _, e := range base {
		if strings.HasPrefix(e, "GIT_CONFIG_COUNT=") {
			if n, err := strconv.Atoi(strings.TrimPrefix(e, "GIT_CONFIG_COUNT=")); err == nil {
				existing = n
			}
		}
	}

	idx := strconv.Itoa(existing)
	env := append(base,
		"GIT_TERMINAL_PROMPT=0",
		"GCM_INTERACTIVE=never",
		"GIT_CONFIG_COUNT="+strconv.Itoa(existing+1+len(extra)),
		"GIT_CONFIG_KEY_"+idx+"=safe.directory",
		"GIT_CONFIG_VALUE_"+idx+"=*",
	)
	for i, kv := range extra {
		n := strconv.Itoa(existing + 1 + i)
		env = append(env, "GIT_CONFIG_KEY_"+n+"="+kv[0], "GIT_CONFIG_VALUE_"+n+"="+kv[1])
	}
	return env
}

// localeCategories are the locale variables LC_ALL overrides, except
// LC_MESSAGES.
var localeCategories = []string{
	"LC_ADDRESS", "LC_COLLATE", "LC_CTYPE", "LC_IDENTIFICATION",
	"LC_MEASUREMENT", "LC_MONETARY", "LC_NAME", "LC_NUMERIC",
	"LC_PAPER", "LC_TELEPHONE", "LC_TIME",
}

// withCMessages pins git's messages to untranslated English, because the cache
// matches git output to decide what to do next. Only LC_MESSAGES changes:
// checkout hooks, smudge filters and credential helpers inherit this
// environment, and LC_ALL=C would make them treat UTF-8 content as raw bytes.
//
// A non-empty LC_ALL overrides LC_MESSAGES, so it is emptied, which counts as
// unset, and its value is given to every other category. Entries are appended
// rather than replaced: os/exec keeps the last one, ignoring case on Windows.
func withCMessages(env []string) []string {
	if lcAll := os.Getenv("LC_ALL"); lcAll != "" {
		env = append(env, "LC_ALL=", "LANG="+lcAll)
		for _, name := range localeCategories {
			env = append(env, name+"="+lcAll)
		}
	}
	return append(env, "LC_MESSAGES=C")
}

var agentGitExcludePatterns = []string{
	".agent_context",
	"CLAUDE.md",
	"AGENTS.md",
	".claude",
	".opencode",
	".codeartsdoer",
	".deveco",
	"CODEBUDDY.md",
	".codebuddy",
	".pi",
	".omp",
	".zcode",
}

const repoCacheGitTimeout = 10 * time.Minute

func newGitCommand(args ...string) *exec.Cmd {
	return newGitCommandContext(context.Background(), args...)
}

// newGitCommandContext builds a Git command carrying any per-command config the
// context holds (see withRemoteAuthFor). The context does not bound the
// process; callers run it through processtree with their own deadline.
func newGitCommandContext(ctx context.Context, args ...string) *exec.Cmd {
	cmdArgs := args
	if noLazyFetchFromContext(ctx) {
		// Pass --no-lazy-fetch explicitly in addition to GIT_NO_LAZY_FETCH=1 so
		// older Git binaries that ignore the env var fail closed on the unknown
		// option and fall back to a normal fetch rather than lazy-fetching.
		cmdArgs = make([]string, 0, len(args)+1)
		cmdArgs = append(cmdArgs, "--no-lazy-fetch")
		cmdArgs = append(cmdArgs, args...)
	}
	cmd := exec.Command("git", cmdArgs...)
	// A daemon can outlive the checkout it was launched from. Run Git from the
	// filesystem root instead of inheriting a cwd that may have been deleted.
	cmd.Dir = filepath.VolumeName(os.TempDir()) + string(os.PathSeparator)
	cmd.Env = gitEnvForContext(ctx)
	return cmd
}

func runGitCombinedOutput(args ...string) ([]byte, error) {
	return runGitCombinedOutputContext(context.Background(), args...)
}

func runGitCombinedOutputContext(ctx context.Context, args ...string) ([]byte, error) {
	return runGitCombinedOutputWithTimeoutContext(ctx, repoCacheGitTimeout, args...)
}

func runGitCombinedOutputWithTimeoutContext(parent context.Context, timeout time.Duration, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	cmd := newGitCommandContext(ctx, args...)
	out, err := processtree.CombinedOutput(ctx, cmd, 5*time.Second)
	out = scrubRemoteAuth(ctx, out)
	if ctx.Err() == context.DeadlineExceeded {
		return out, fmt.Errorf("git command timed out after %s: %w", timeout, ctx.Err())
	}
	return out, err
}

func runGitOutput(args ...string) ([]byte, error) {
	return runGitOutputContext(context.Background(), args...)
}

func runGitOutputContext(ctx context.Context, args ...string) ([]byte, error) {
	return runGitOutputWithTimeoutContext(ctx, repoCacheGitTimeout, args...)
}

func runGitOutputWithTimeout(timeout time.Duration, args ...string) ([]byte, error) {
	return runGitOutputWithTimeoutContext(context.Background(), timeout, args...)
}

func runGitOutputWithTimeoutContext(parent context.Context, timeout time.Duration, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	cmd := newGitCommandContext(ctx, args...)
	out, err := processtree.Output(ctx, cmd, 5*time.Second)
	out = scrubRemoteAuth(ctx, out)
	if ctx.Err() == context.DeadlineExceeded {
		return out, fmt.Errorf("git command timed out after %s: %w", timeout, ctx.Err())
	}
	return out, err
}

func runGit(args ...string) error {
	return runGitContext(context.Background(), args...)
}

func runGitContext(ctx context.Context, args ...string) error {
	return runGitWithTimeoutContext(ctx, repoCacheGitTimeout, args...)
}

func runGitWithTimeoutContext(parent context.Context, timeout time.Duration, args ...string) error {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	cmd := newGitCommandContext(ctx, args...)
	err := processtree.Run(ctx, cmd, 5*time.Second)
	if ctx.Err() == context.DeadlineExceeded {
		return fmt.Errorf("git command timed out after %s: %w", timeout, ctx.Err())
	}
	return err
}

// RepoInfo describes a repository to cache.
type RepoInfo struct {
	URL string
}

// CachedRepo describes a cached bare clone ready for worktree creation.
type CachedRepo struct {
	URL       string // remote URL
	LocalPath string // absolute path to the bare clone
}

// Cache manages bare git clones for workspace repositories.
type Cache struct {
	root        string // base directory for all caches (e.g. ~/multica_workspaces/.repos)
	logger      *slog.Logger
	renameCache func(string, string) error
	// repoLocks maps bare repo path → dedicated mutex. Any mutating operation
	// on a given bare repo (clone, fetch, worktree add, ref update) must
	// hold its lock — git's own lockfiles (packed-refs.lock, config.lock,
	// worktree admin dirs) don't tolerate parallel mutations on the same
	// repo. Separate repos are independent and run concurrently.
	repoLocks    sync.Map // barePath -> *repoLock
	cloneLocks   sync.Map // bareDirName(remote URL) -> *repoLock, across workspaces
	caMu         sync.Mutex
	partialClone atomic.Bool
}

// ErrRepoBusy means a foreground checkout could not acquire its repository
// within the caller's bounded wait. Callers that advertised retry support can
// turn this into a retryable HTTP response instead of waiting until their
// transport deadline expires.
var ErrRepoBusy = errors.New("repository is busy")

// ErrCheckoutPathTaken means an existing file, directory, or checkout of a
// different repository occupies the target path.
var ErrCheckoutPathTaken = errors.New("checkout path is already in use")

// Activity is the path-free repository coordination state exposed through the
// daemon health endpoint. It is diagnostic only.
type Activity struct {
	MaintenanceActive int
	ForegroundWaiters int
}

// repoLock is a foreground-priority mutex. Ordinary cache mutations serialize
// exactly as they did with sync.Mutex. Low-priority maintenance is different:
// it only starts on an idle repository and receives a context that is cancelled
// as soon as a foreground operation queues. The maintenance holder remains
// responsible for stopping its Git process tree before unlocking.
type repoLock struct {
	mu                sync.Mutex
	held              bool
	maintenance       bool
	maintenanceCancel context.CancelCauseFunc
	foregroundWaiters int
	changed           chan struct{}
}

// ErrMaintenancePreempted is the cancellation cause delivered to a running
// maintenance callback when foreground work needs the same repository.
var ErrMaintenancePreempted = errors.New("repository maintenance preempted by foreground work")

func newRepoLock() *repoLock {
	return &repoLock{changed: make(chan struct{})}
}

func (l *repoLock) LockContext(ctx context.Context) error {
	l.mu.Lock()
	l.foregroundWaiters++
	for {
		if err := ctx.Err(); err != nil {
			l.foregroundWaiters--
			l.signalLocked()
			l.mu.Unlock()
			return context.Cause(ctx)
		}
		if l.maintenanceCancel != nil {
			l.maintenanceCancel(ErrMaintenancePreempted)
		}
		if !l.held {
			l.held = true
			l.maintenance = false
			l.foregroundWaiters--
			l.mu.Unlock()
			return nil
		}
		changed := l.changed
		l.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-changed:
		}
		l.mu.Lock()
	}
}

func (l *repoLock) Lock() {
	_ = l.LockContext(context.Background())
}

func (l *repoLock) Unlock() {
	l.mu.Lock()
	if !l.held {
		l.mu.Unlock()
		panic("repocache: unlock of unlocked repository")
	}
	if l.maintenanceCancel != nil {
		l.maintenanceCancel(nil)
		l.maintenanceCancel = nil
	}
	l.held = false
	l.maintenance = false
	l.signalLocked()
	l.mu.Unlock()
}

func (l *repoLock) tryLockMaintenance(parent context.Context) (context.Context, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if parent.Err() != nil || l.held || l.foregroundWaiters > 0 {
		return nil, false
	}
	ctx, cancel := context.WithCancelCause(parent)
	l.held = true
	l.maintenance = true
	l.maintenanceCancel = cancel
	return ctx, true
}

func (l *repoLock) signalLocked() {
	close(l.changed)
	l.changed = make(chan struct{})
}

func (l *repoLock) activity() (maintenance bool, waiters int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.held && l.maintenance, l.foregroundWaiters
}

func (l *repoLock) cancelMaintenanceAndWait() {
	l.mu.Lock()
	for l.maintenance {
		if l.maintenanceCancel != nil {
			l.maintenanceCancel(ErrMaintenancePreempted)
		}
		changed := l.changed
		l.mu.Unlock()
		<-changed
		l.mu.Lock()
	}
	l.mu.Unlock()
}

// New creates a new repo cache rooted at the given directory.
func New(root string, logger *slog.Logger) *Cache {
	return &Cache{root: root, logger: logger, renameCache: os.Rename}
}

// SetPartialClone configures whether newly cloned bare caches attempt
// `--filter=blob:none` partial clones (with automatic fallback to a full clone
// when the remote does not support object filtering).
func (c *Cache) SetPartialClone(enabled bool) {
	c.partialClone.Store(enabled)
}

// PartialCloneEnabled reports whether new bare clones request `--filter=blob:none`.
func (c *Cache) PartialCloneEnabled() bool {
	return c.partialClone.Load()
}

// lockForRepo returns the mutex dedicated to the given bare repo path. See
// the Cache.repoLocks field comment for semantics.
func (c *Cache) lockForRepo(barePath string) *repoLock {
	if l, ok := c.repoLocks.Load(barePath); ok {
		return l.(*repoLock)
	}
	newLock := newRepoLock()
	actual, _ := c.repoLocks.LoadOrStore(barePath, newLock)
	return actual.(*repoLock)
}

// URL-based operations hold both path locks, always short then legacy. This
// serializes a rename with callers already waiting on either path and with
// GC, whose maintenance callbacks lock the directory they found on disk.
func (c *Cache) lockRepoURLContext(ctx context.Context, workspaceID, repoURL string) (func(), error) {
	shortPath := filepath.Join(c.root, workspaceID, bareDirName(repoURL))
	legacyPath := filepath.Join(c.root, workspaceID, legacyBareDirName(repoURL))
	shortLock := c.lockForRepo(shortPath)
	if err := shortLock.LockContext(ctx); err != nil {
		return nil, err
	}
	if shortPath == legacyPath {
		return shortLock.Unlock, nil
	}
	legacyLock := c.lockForRepo(legacyPath)
	if err := legacyLock.LockContext(ctx); err != nil {
		shortLock.Unlock()
		return nil, err
	}
	return func() {
		legacyLock.Unlock()
		shortLock.Unlock()
	}, nil
}

// Activity reports aggregate repository coordination without exposing cache
// paths. It is safe to call while operations are starting or finishing.
func (c *Cache) Activity() Activity {
	var activity Activity
	c.repoLocks.Range(func(_, value any) bool {
		maintenance, waiters := value.(*repoLock).activity()
		if maintenance {
			activity.MaintenanceActive++
		}
		activity.ForegroundWaiters += waiters
		return true
	})
	return activity
}

// CancelMaintenance stops every active low-priority repository operation and
// waits for it to release repository ownership. Task dispatch uses this as a
// barrier before launching an agent because a task may reuse an existing
// worktree and never pass through CreateWorktree's gate. Waiting also ensures
// interrupted-maintenance lock cleanup completes before direct agent Git work
// can create its own lock files.
func (c *Cache) CancelMaintenance() {
	c.repoLocks.Range(func(_, value any) bool {
		value.(*repoLock).cancelMaintenanceAndWait()
		return true
	})
}

// Sync ensures all repos for a workspace are cloned (or fetched if already cached).
// Repos no longer in the list are left in place (cheap to keep, avoids re-cloning
// if a repo is temporarily removed and re-added).
//
// Per-repo mutation serializes against CreateWorktree on the same bare path
// via lockForRepo. Across workspaces, only initial clones of the same remote
// serialize; fetches and clones of different remotes can proceed concurrently.
func (c *Cache) Sync(workspaceID string, repos []RepoInfo) error {
	return c.SyncContext(context.Background(), workspaceID, repos)
}

// SyncContext is Sync with cancellation propagated through repo lock waits,
// clone, fetch, and ref-layout migration.
func (c *Cache) SyncContext(ctx context.Context, workspaceID string, repos []RepoInfo) error {
	wsDir := filepath.Join(c.root, workspaceID)
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		return fmt.Errorf("create workspace cache dir: %w", err)
	}

	var firstErr error
	for _, repo := range repos {
		if err := ctx.Err(); err != nil {
			return context.Cause(ctx)
		}
		if repo.URL == "" {
			continue
		}
		unlock, err := c.lockRepoURLContext(ctx, workspaceID, repo.URL)
		if err != nil {
			return err
		}
		barePath, err := c.prepareBarePathContext(ctx, workspaceID, repo.URL)
		if err != nil {
			unlock()
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if isBareRepo(barePath) {
			// Already cached — fetch latest.
			c.logger.Info("repo cache: fetching", "url", repo.URL, "path", barePath)
			c.configureRepoCABundleLogged(ctx, barePath)
			if err := gitFetchContext(withRemoteAuthForCache(ctx, barePath), barePath); err != nil {
				c.logger.Warn("repo cache: fetch failed", "url", repo.URL, "error", err)
				if firstErr == nil {
					firstErr = err
				}
			}
		} else {
			// Keep each workspace's origin and objects separate while giving
			// one initial clone at a time the bandwidth to finish.
			value, _ := c.cloneLocks.LoadOrStore(bareDirName(repo.URL), newRepoLock())
			cloneLock := value.(*repoLock)
			if err := cloneLock.LockContext(ctx); err != nil {
				unlock()
				return err
			}
			c.logger.Info("repo cache: cloning", "url", repo.URL, "path", barePath, "partial_clone", c.partialClone.Load())
			if err := gitCloneBareWithOptionsContext(withRemoteAuthFor(ctx, repo.URL), repo.URL, barePath, c.partialClone.Load(), c.logger); err != nil {
				c.logger.Error("repo cache: clone failed", "url", repo.URL, "error", err)
				if firstErr == nil {
					firstErr = err
				}
			}
			cloneLock.Unlock()
		}
		unlock()
	}
	return firstErr
}

// Lookup returns the local bare clone path for a repo URL within a workspace.
// Returns "" if not cached.
func (c *Cache) Lookup(workspaceID, url string) string {
	barePath := c.BarePath(workspaceID, url)
	if isBareRepo(barePath) {
		return barePath
	}
	return ""
}

// BarePath returns where a repo's bare cache lives, whether or not it exists
// yet. Lookup is the "is it cached?" question; this is the "where would it be?"
// question, which the GC needs to map a set of live repo URLs onto the
// directories it is about to consider evicting.
func (c *Cache) BarePath(workspaceID, url string) string {
	// Existing worktrees contain absolute pointers into the legacy cache.
	// Reuse it in place so upgrades never break running tasks.
	legacyPath := filepath.Join(c.root, workspaceID, legacyBareDirName(url))
	if isBareRepo(legacyPath) {
		return legacyPath
	}
	return filepath.Join(c.root, workspaceID, bareDirName(url))
}

// prepareBarePathContext must run with both URL path locks held. Resolve the
// path after taking the locks: another caller may have migrated it while we
// waited. Registered worktrees contain absolute pointers into their cache,
// so only an unused cache can be renamed, and an existing destination wins.
// Migration is best-effort; failures must not block a usable legacy cache.
func (c *Cache) prepareBarePathContext(ctx context.Context, workspaceID, repoURL string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", context.Cause(ctx)
	}
	path := c.BarePath(workspaceID, repoURL)
	shortPath := filepath.Join(c.root, workspaceID, bareDirName(repoURL))
	if path == shortPath {
		return path, nil
	}
	keepLegacy := func(err error) (string, error) {
		if ctx.Err() != nil {
			return "", context.Cause(ctx)
		}
		c.logger.Warn("repo cache: migration deferred; continuing with legacy cache", "path", path, "error", err)
		return path, nil
	}
	if _, err := os.Lstat(shortPath); err == nil {
		return path, nil
	} else if !os.IsNotExist(err) {
		return keepLegacy(fmt.Errorf("inspect short cache path: %w", err))
	}
	if out, err := runGitCombinedOutputContext(ctx, "-C", path, "worktree", "prune", "--expire=now"); err != nil {
		return keepLegacy(fmt.Errorf("prune worktrees before cache migration: %s: %w", strings.TrimSpace(string(out)), err))
	}
	entries, err := os.ReadDir(filepath.Join(path, "worktrees"))
	if err != nil && !os.IsNotExist(err) {
		return keepLegacy(fmt.Errorf("inspect worktrees before cache migration: %w", err))
	}
	if len(entries) != 0 {
		return path, nil
	}
	if err := ctx.Err(); err != nil {
		return "", context.Cause(ctx)
	}
	if err := c.renameCache(path, shortPath); err != nil {
		return keepLegacy(fmt.Errorf("migrate unused repo cache from %s to %s: %w", path, shortPath, err))
	}
	c.logger.Info("repo cache: shortened unused legacy cache path", "old_path", path, "path", shortPath)
	return shortPath, nil
}

// lastUsedFile records the last time a task asked for a worktree from this
// bare repo. It lives inside the bare repo so it is removed with it.
//
// Directory mtime cannot answer this question. Every daemon restart re-syncs
// each registered workspace's full repo list, and that path fetches every
// cached repo (see Sync), refreshing the mtime of repos no task has checked
// out in months. atime is worse: noatime is common on Linux and Windows
// disables it by default. So the signal has to be written explicitly, at the
// one place that means a repo was really used — CreateWorktree.
const lastUsedFile = ".multica_last_used"

// MarkUsed records that this bare repo was just used for a checkout. Callers
// must already hold the repo lock. Best-effort: a failed stamp only risks the
// repo looking idle later, and the GC's own missing-stamp grace period
// (see LastUsed) absorbs that.
func MarkUsed(barePath string, logger *slog.Logger) {
	if barePath == "" {
		return
	}
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	if err := os.WriteFile(filepath.Join(barePath, lastUsedFile), []byte(stamp), 0o644); err != nil && logger != nil {
		logger.Warn("repo cache: write last-used stamp failed", "repo", barePath, "error", err)
	}
}

// LastUsed reports when this bare repo was last used for a checkout, and
// whether a stamp existed at all.
//
// ok=false means "unknown", never "ancient". Every cache created before this
// stamp existed reports unknown, so treating it as infinitely old would make
// the first GC cycle after an upgrade wipe every repo cache on the machine and
// force a full re-clone of each. Callers must stamp an unknown repo and let it
// age from now.
func LastUsed(barePath string) (time.Time, bool) {
	data, err := os.ReadFile(filepath.Join(barePath, lastUsedFile))
	if err != nil {
		return time.Time{}, false
	}
	stamp, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(data)))
	if err != nil {
		return time.Time{}, false
	}
	return stamp, true
}

// WithRepoLock serializes caller-supplied mutations on a bare repo against all
// other same-repo operations that use the cache's lock (Sync, Fetch,
// CreateWorktree, and daemon GC maintenance).
func (c *Cache) WithRepoLock(barePath string, fn func() error) error {
	return c.WithRepoLockContext(context.Background(), barePath, fn)
}

// WithRepoLockContext is the cancellable form of WithRepoLock.
func (c *Cache) WithRepoLockContext(ctx context.Context, barePath string, fn func() error) error {
	repoLock := c.lockForRepo(barePath)
	if err := repoLock.LockContext(ctx); err != nil {
		return err
	}
	defer repoLock.Unlock()
	return fn()
}

// WithRepoMaintenance runs fn only when the repository is idle. A foreground
// waiter cancels the context passed to fn, then waits for fn to stop its process
// tree and release the repository. ran=false means maintenance was skipped
// because foreground work already owned or was waiting for the repository.
func (c *Cache) WithRepoMaintenance(ctx context.Context, barePath string, fn func(context.Context) error) (ran bool, err error) {
	repoLock := c.lockForRepo(barePath)
	maintenanceCtx, ok := repoLock.tryLockMaintenance(ctx)
	if !ok {
		return false, nil
	}
	defer repoLock.Unlock()
	return true, fn(maintenanceCtx)
}

// Fetch runs `git fetch origin` on a cached bare clone to get latest refs.
func (c *Cache) Fetch(barePath string) error {
	return c.WithRepoLock(barePath, func() error {
		return gitFetch(barePath)
	})
}

// bareDirName bounds the cache name to 33 ASCII bytes, leaving room for
// Git's worktree administration files on Windows. Hash the legacy identity
// so equivalent HTTPS and SSH URLs still share one cache on every platform.
func bareDirName(rawURL string) string {
	identity := legacyBareDirName(rawURL)
	hash := sha256.Sum256([]byte(identity))
	name := strings.TrimSuffix(identity, ".git")
	name = name[strings.LastIndex(name, "+")+1:]
	name = strings.Map(func(ch rune) rune {
		if ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_' {
			return ch
		}
		return '-'
	}, name)
	if len(name) > 16 {
		name = name[:16]
	}
	if name = strings.Trim(name, "-"); name == "" {
		name = "repo"
	}
	return fmt.Sprintf("%s-%x.git", name, hash[:6])
}

// BareDirMatchesURL recognizes both cache naming schemes without requiring
// either directory to exist. GC must protect both if old and new daemons
// have populated caches for the same repository.
func BareDirMatchesURL(dirName, repoURL string) bool {
	return repoURL != "" && (dirName == bareDirName(repoURL) || dirName == legacyBareDirName(repoURL))
}

// legacyBareDirName preserves the identity and on-disk names used before
// bounded cache names. The name is built from the host plus each
// path segment, joined by '+'. '+' is disallowed in GitHub and GitLab
// path segments, so two URLs produce the same name only if they point at
// the same repository on the same host.
//
// Examples:
//
//	https://github.com/org/my-repo.git           -> github.com+org+my-repo.git
//	git@github.com:org/my-repo                   -> github.com+org+my-repo.git
//	git@github.com:foo/bar-baz.git               -> github.com+foo+bar-baz.git
//	git@github.com:foo-bar/baz.git               -> github.com+foo-bar+baz.git
//	git@github.com:org/repo.git                  -> github.com+org+repo.git
//	git@gitlab.example.com:org/repo.git          -> gitlab.example.com+org+repo.git
//	ssh://git@gitlab.example.com:22/g/s/r.git    -> gitlab.example.com%3A22+g+s+r.git
//	git@gitlab.example.com-22:org/repo.git       -> gitlab.example.com-22+org+repo.git
//	my-repo                                      -> my-repo.git (bare name fallback)
func legacyBareDirName(rawURL string) string {
	rawURL = strings.TrimRight(rawURL, "/")

	host, path := splitHostAndPath(rawURL)
	host = strings.ToLower(strings.TrimSpace(host))
	// Encode ':' as '%3A' so host:port is lossless. A naive ':'->'-' rewrite
	// would collapse `gitlab.example.com:22` onto a literal hostname
	// `gitlab.example.com-22`, reintroducing the silent wrong-remote class
	// this function exists to prevent. '%' is forbidden in valid hostnames
	// (RFC 952 / RFC 1123), and in GitHub/GitLab path segments, so the
	// encoded marker can never come from a legal input.
	host = strings.ReplaceAll(host, ":", "%3A")

	var parts []string
	if host != "" {
		parts = append(parts, host)
	}
	for _, seg := range strings.Split(path, "/") {
		if seg != "" {
			parts = append(parts, seg)
		}
	}

	name := strings.Join(parts, "+")
	if !strings.HasSuffix(name, ".git") {
		name += ".git"
	}
	if name == "" || name == ".git" {
		name = "repo.git"
	}
	return name
}

// splitHostAndPath extracts the host and path-with-namespace from the
// supported git URL forms:
//
//   - URL form (ssh://user@host[:port]/path, https://host/path) — returns
//     u.Host verbatim (may include :port) and u.Path without the leading slash.
//   - scp-style ([user@]host:path) — splits on the first ':' after the
//     optional 'user@'.
//   - Anything else (bare repo names, absolute filesystem paths) — returns
//     an empty host and the raw input as the path.
func splitHostAndPath(rawURL string) (host, path string) {
	if u, err := url.Parse(rawURL); err == nil && u.Scheme != "" && u.Host != "" {
		return u.Host, strings.TrimPrefix(u.Path, "/")
	}
	s := rawURL
	if i := strings.Index(s, "@"); i >= 0 {
		s = s[i+1:]
	}
	if i := strings.Index(s, ":"); i >= 0 {
		return s[:i], s[i+1:]
	}
	return "", s
}

// isBareRepo checks if a path looks like a bare git repository.
func isBareRepo(path string) bool {
	// A bare repo has a HEAD file at the root.
	_, err := os.Stat(filepath.Join(path, "HEAD"))
	return err == nil
}

// modernFetchRefspec is the remote-tracking refspec that keeps fetched heads
// out of the bare repo's refs/heads/* namespace. That namespace is reserved
// for per-task worktree branches created by `git worktree add -b ...`, and any
// mirror-style fetch that targets refs/heads/* can collide with those locked
// refs and abort the entire fetch.
const modernFetchRefspec = "+refs/heads/*:refs/remotes/origin/*"

func gitCloneBareContext(ctx context.Context, url, dest string) error {
	return gitCloneBareWithOptionsContext(ctx, url, dest, false, nil)
}

func gitCloneBareWithOptionsContext(ctx context.Context, url, dest string, partialClone bool, logger *slog.Logger) error {
	if partialClone {
		args := append(caCloneArgs(), "clone", "--bare", "--filter="+partialCloneFilter, url, dest)
		out, err := runGitCombinedOutputContext(ctx, args...)
		if err != nil {
			os.RemoveAll(dest)
			if ctx.Err() == nil && isPartialCloneUnsupportedOutput(string(out)) {
				if logger != nil {
					logger.Info("repo cache: remote rejected partial clone, falling back to full bare clone", "url", url)
				}
				return gitCloneBareFullContext(ctx, url, dest)
			}
			return fmt.Errorf("git clone --bare --filter=%s: %s: %w", partialCloneFilter, strings.TrimSpace(string(out)), err)
		}
		// Some servers ignore --filter without failing the clone while Git
		// still records promisor config in the destination repo. Clear those
		// keys when Git reports the filter was ignored so isPartialClone stays
		// accurate and later operations do not treat a full clone as partial.
		if isPartialCloneIgnoredOutput(string(out)) {
			if logger != nil {
				logger.Info("repo cache: remote ignored partial clone filter, continuing with full bare clone", "url", url)
			}
			_ = clearPromisorConfigContext(ctx, dest)
		}
		return finishBareCloneContext(ctx, dest)
	}
	return gitCloneBareFullContext(ctx, url, dest)
}

func gitCloneBareFullContext(ctx context.Context, url, dest string) error {
	args := append(caCloneArgs(), "clone", "--bare", url, dest)
	if out, err := runGitCombinedOutputContext(ctx, args...); err != nil {
		// Clean up partial clone.
		os.RemoveAll(dest)
		return fmt.Errorf("git clone --bare: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return finishBareCloneContext(ctx, dest)
}

func finishBareCloneContext(ctx context.Context, dest string) error {
	// Record the CA bundle before the refspec migration below fetches again.
	if err := configureRepoCABundleContext(ctx, dest); err != nil {
		os.RemoveAll(dest)
		return err
	}
	// Local bare caches never serve remote upload-pack clients. Git defaults
	// repack.writeBitmaps=true in bare repos, which makes both `git gc --auto`
	// and manual/daemon `git gc` fail with "fatal: failed to write bitmap index"
	// once a partial-clone cache holds local commits from linked worktrees.
	if out, err := runGitCombinedOutputContext(ctx, "-C", dest, "config", "repack.writeBitmaps", "false"); err != nil {
		os.RemoveAll(dest)
		return fmt.Errorf("configure repack.writeBitmaps: %s: %w", strings.TrimSpace(string(out)), err)
	}
	// `git clone --bare` populates refs/heads/* as a snapshot and defaults to
	// a mirror-style fetch refspec. Convert the bare repo to the standard
	// remote-tracking layout immediately so subsequent fetches write to
	// refs/remotes/origin/* and can't conflict with worktree-locked heads.
	if err := ensureRemoteTrackingLayoutContext(ctx, dest); err != nil {
		os.RemoveAll(dest)
		return fmt.Errorf("configure fetch refspec: %w", err)
	}
	return nil
}

func isPartialCloneUnsupportedOutput(output string) bool {
	lower := strings.ToLower(output)
	return strings.Contains(lower, "filter") &&
		(strings.Contains(lower, "not supported") ||
			strings.Contains(lower, "unsupported") ||
			strings.Contains(lower, "not recognized") ||
			strings.Contains(lower, "allowfilter") ||
			strings.Contains(lower, "invalid filter") ||
			strings.Contains(lower, "does not support"))
}

func isPartialCloneIgnoredOutput(output string) bool {
	lower := strings.ToLower(output)
	return strings.Contains(lower, "filtering not recognized by server") ||
		strings.Contains(lower, "--filter is ignored")
}

func clearPromisorConfigContext(ctx context.Context, repoPath string) error {
	for _, key := range []string{"remote.origin.promisor", "remote.origin.partialclonefilter"} {
		_ = runGitContext(ctx, "-C", repoPath, "config", "--unset-all", key)
	}
	return nil
}

// gitFetch runs `git fetch origin` on a bare cache, migrating its fetch
// refspec to the remote-tracking layout first if it's still using the legacy
// mirror-style layout from an older version of this package. After a
// successful fetch it also refreshes refs/remotes/origin/HEAD so a remote
// default-branch change (e.g. master→main on an existing repo) actually
// takes effect in getRemoteDefaultBranch. Plain `git fetch origin` never
// touches that symref on its own, so without this call an existing cache
// would keep basing new worktrees on the original default branch forever
// after the remote flipped.
func gitFetch(barePath string) error {
	return gitFetchContext(context.Background(), barePath)
}

func gitFetchContext(ctx context.Context, barePath string) error {
	if err := ensureRemoteTrackingLayoutContext(ctx, barePath); err != nil {
		return fmt.Errorf("ensure refspec: %w", err)
	}
	if err := runGitFetchContext(ctx, barePath); err != nil {
		return err
	}
	// Refresh refs/remotes/origin/HEAD after every successful fetch.
	// set-head --auto is lightweight (a single ls-remote HEAD round-trip)
	// and non-fatal: if it fails we still have the step 2-5 fallbacks in
	// getRemoteDefaultBranch, but the modern-cache default-branch-change
	// path (the only path that can't be recovered any other way) relies
	// on this call.
	_ = runGitContext(ctx, "-C", barePath, "remote", "set-head", "origin", "--auto")
	return nil
}

// runGitFetch is the raw `git fetch --prune origin` wrapper. Callers should go
// through gitFetch, which migrates legacy caches first.
func runGitFetch(barePath string) error {
	return runGitFetchContext(context.Background(), barePath)
}

func runGitFetchContext(ctx context.Context, barePath string) error {
	// Disable bitmap writes for fetch's own `gc --auto` on pre-existing bare
	// caches that predate finishBareCloneContext setting repack.writeBitmaps=false.
	if out, err := runGitCombinedOutputContext(ctx, "-C", barePath, "-c", "repack.writeBitmaps=false", "fetch", "--prune", "origin"); err != nil {
		return fmt.Errorf("git fetch: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

// ensureRemoteTrackingLayout upgrades a bare repo from the legacy mirror
// refspec (+refs/heads/*:refs/heads/*) to the standard remote-tracking refspec
// (+refs/heads/*:refs/remotes/origin/*). It's idempotent: on an already-modern
// cache it's a single `git config --get` call. On legacy caches it rewrites
// the refspec, performs a backfill fetch to populate refs/remotes/origin/*,
// and runs `git remote set-head origin --auto` so getRemoteDefaultBranch can
// resolve the remote's default branch.
func ensureRemoteTrackingLayout(barePath string) error {
	return ensureRemoteTrackingLayoutContext(context.Background(), barePath)
}

func ensureRemoteTrackingLayoutContext(ctx context.Context, barePath string) error {
	cur, err := readFetchRefspecContext(ctx, barePath)
	if err != nil {
		return err
	}
	if cur == modernFetchRefspec || cur == strings.TrimPrefix(modernFetchRefspec, "+") {
		return nil // already modern
	}
	if err := setFetchRefspecContext(ctx, barePath, modernFetchRefspec); err != nil {
		return err
	}
	// Backfill refs/remotes/origin/* by fetching with the new refspec. This
	// writes to the origin/* namespace, so even worktree-locked refs/heads/*
	// branches can't collide.
	if err := runGitFetchContext(ctx, barePath); err != nil {
		return fmt.Errorf("backfill fetch after refspec migration: %w", err)
	}
	// Set refs/remotes/origin/HEAD so getRemoteDefaultBranch can read it.
	// Non-fatal: if this fails we fall back to origin/main, origin/master.
	_ = runGitContext(ctx, "-C", barePath, "remote", "set-head", "origin", "--auto")
	return nil
}

// readFetchRefspec returns the current remote.origin.fetch config value, or
// the empty string if it's not set. Distinguishes "missing" (exit 1) from
// real git errors.
func readFetchRefspec(barePath string) (string, error) {
	return readFetchRefspecContext(context.Background(), barePath)
}

func readFetchRefspecContext(ctx context.Context, barePath string) (string, error) {
	out, err := runGitOutputContext(ctx, "-C", barePath, "config", "--get", "remote.origin.fetch")
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
			return "", nil // key missing, not an error
		}
		return "", fmt.Errorf("read remote.origin.fetch: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func setFetchRefspec(barePath, refspec string) error {
	return setFetchRefspecContext(context.Background(), barePath, refspec)
}

func setFetchRefspecContext(ctx context.Context, barePath, refspec string) error {
	out, err := runGitCombinedOutputContext(ctx, "-C", barePath, "config", "remote.origin.fetch", refspec)
	if err != nil {
		return fmt.Errorf("set remote.origin.fetch: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

// WorktreeParams holds inputs for creating a worktree from a cached bare clone.
type WorktreeParams struct {
	WorkspaceID         string // workspace that owns the repo
	RepoURL             string // remote URL to look up in the cache
	WorkDir             string // parent directory for the worktree (e.g. task workdir)
	Ref                 string // optional branch, tag, or commit to base the worktree on
	AgentName           string // for branch naming
	TaskID              string // for branch naming uniqueness
	CoAuthoredByEnabled bool   // install prepare-commit-msg hook for non-managed Co-authored-by trailer
	GitHubPaused        bool   // master github_enabled=false pauses all Co-authored-by trailers (including Managed Bot)
	// LockWaitTimeout bounds only the wait for another same-repository
	// operation. Zero preserves the historical unbounded wait for internal and
	// older callers; retry-aware HTTP checkout requests set a finite value.
	LockWaitTimeout time.Duration
	// IsolatedGitMetadata creates a local clone whose .git directory lives
	// inside WorkDir instead of a linked worktree whose gitdir lives under the
	// shared cache. Codex tasks need this because workspace-write keeps a
	// resolved external worktree gitdir read-only even when it is explicitly
	// listed as a writable root — on Linux (multica-ai/multica#2925) and on the
	// Windows native sandbox (multica-ai/multica#6449).
	IsolatedGitMetadata bool
	// Fresh discards what an existing checkout at the target path holds —
	// uncommitted changes, untracked files, its branch position — and starts
	// over on a new branch from the base ref. It deletes no branch holding
	// unpushed commits. Without it, an existing checkout that holds work or is
	// already on this task's branch is kept as it is.
	Fresh bool
	// WorkspacesRoot is the daemon's workspaces root directory, used to locate
	// lockfile-matched sibling worktree donors for copy-on-write dependency
	// materialization on newly created checkouts.
	WorkspacesRoot string
	// SparsePaths optionally restricts the worktree to Git cone-mode sparse
	// checkout for these repository-relative directories (plus root files).
	// Empty means a standard full checkout.
	SparsePaths    []string
	WorktreeShared *util.WorktreeShared
	// GitIdentity configures worktree-private Managed Bot identity, dynamic
	// remote credentials, and per-worktree Co-authored-by trailer (MUL-10855).
	// Nil preserves host compatibility identity.
	GitIdentity *GitIdentityConfig
}

// WorktreeResult describes a successfully created worktree.
type WorktreeResult struct {
	Path       string `json:"path"`        // absolute path to the worktree
	BranchName string `json:"branch_name"` // branch checked out; empty for a kept checkout on a detached HEAD
	// Kept is set when an existing checkout was left exactly as it was — not
	// reset, cleaned, switched, or pruned — and only its remote refs were
	// fetched. It names why: KeptTaskBranch or KeptLocalWork.
	Kept string `json:"kept,omitempty"`
	// UncommittedFiles and UnpushedCommits describe a kept checkout: the paths
	// `git status` reports, untracked files included, and the commits on HEAD
	// that no remote-tracking ref reaches.
	UncommittedFiles int `json:"uncommitted_files,omitempty"`
	UnpushedCommits  int `json:"unpushed_commits,omitempty"`
	// FetchError is set when refreshing the cache from the remote failed and
	// the checkout was based on what the cache already held, so it may be
	// behind the remote. It carries the redacted git error for the caller.
	FetchError string `json:"fetch_error,omitempty"`
	// RefreshSkipped is set when the requested ref was a full commit ID the
	// cache already held, so the cache was not fetched from the remote. The
	// checkout is exactly that commit, but its remote-tracking refs (origin/*)
	// are as of the cache's last fetch.
	RefreshSkipped bool `json:"refresh_skipped,omitempty"`
	// SparsePaths lists the active cone-mode sparse-checkout directories when
	// the resulting checkout is sparse. Omitted for full checkouts.
	SparsePaths []string `json:"sparse_paths,omitempty"`
}

// Reasons CreateWorktree keeps an existing checkout, reported in
// WorktreeResult.Kept.
const (
	// KeptTaskBranch: the checkout is already on this task's branch, so the
	// checkout was already done.
	KeptTaskBranch = "task_branch"
	// KeptLocalWork: the checkout holds uncommitted changes, untracked files,
	// or unpushed commits that moving it to a new branch would lose.
	KeptLocalWork = "local_work"
)

// CreateWorktree looks up the bare cache for a repo, fetches latest, and creates
// a git worktree in the agent's working directory. If a checkout already exists
// at the target path (reused environment), updateExistingCheckoutContext
// decides what happens to it.
func (c *Cache) CreateWorktree(params WorktreeParams) (*WorktreeResult, error) {
	return c.CreateWorktreeContext(context.Background(), params)
}

// CreateWorktreeContext is CreateWorktree with cancellation propagated through
// lock acquisition and every Git subprocess. Git work begins only after the
// lock is held, so a client that times out behind maintenance cannot leave a
// late, unwanted checkout.
func (c *Cache) CreateWorktreeContext(ctx context.Context, params WorktreeParams) (*WorktreeResult, error) {
	sparsePaths, err := NormalizeSparsePaths(params.SparsePaths)
	if err != nil {
		return nil, err
	}

	// Serialize concurrent CreateWorktree calls on the same bare repo. Git's
	// own lockfiles (packed-refs.lock, config.lock, worktree admin dirs)
	// can't tolerate parallel fetch + worktree mutations on the same repo.
	lockCtx := ctx
	cancel := func() {}
	if params.LockWaitTimeout > 0 {
		lockCtx, cancel = context.WithTimeout(ctx, params.LockWaitTimeout)
	}
	unlock, err := c.lockRepoURLContext(lockCtx, params.WorkspaceID, params.RepoURL)
	cancel()
	if err != nil {
		if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("%w: %s", ErrRepoBusy, params.RepoURL)
		}
		return nil, err
	}
	defer unlock()
	if err := ctx.Err(); err != nil {
		return nil, context.Cause(ctx)
	}
	barePath, err := c.prepareBarePathContext(ctx, params.WorkspaceID, params.RepoURL)
	if err != nil {
		return nil, err
	}
	if !isBareRepo(barePath) {
		return nil, fmt.Errorf("repo not found in cache: %s (workspace: %s)", params.RepoURL, params.WorkspaceID)
	}

	// Stamp before doing the work, not after: a task asking for a worktree is
	// what "this cache is still wanted" means, whether or not the checkout
	// ultimately succeeds. Stamping only on success would let a repo whose
	// checkouts keep failing age out from under the tasks still trying to use it.
	MarkUsed(barePath, c.logger)
	c.configureRepoCABundleLogged(ctx, barePath)
	// Every Git command below may contact the remote — the refresh fetch, and
	// on a partial-clone cache the on-demand blob fetches of `worktree add`
	// and `checkout` — so all of them carry the remote credentials, if any.
	ctx = withRemoteAuthForCache(ctx, barePath)

	// Derive directory name from repo URL early so we know whether an existing
	// checkout will be inspected against remote-tracking refs. Reused checkouts
	// must keep refreshing origin so unpushed-commit checks and kept-checkout
	// fetch semantics stay accurate; only fresh (or --fresh) checkouts may skip
	// the refresh for a locally cached full commit ID.
	dirName := repoNameFromURL(params.RepoURL)
	worktreePath := filepath.Join(params.WorkDir, dirName)
	hasExistingCheckout := isGitWorktree(worktreePath) || isIsolatedCheckoutContext(ctx, worktreePath)

	// Fetch latest from origin. This also migrates the bare cache's refspec
	// to the modern remote-tracking layout on first run, so subsequent fetches
	// never collide with the refs/heads/agent/* branches that worktree creation
	// locks in this same bare repo.
	//
	// A full commit ID the cache already holds is the one request the fetch
	// cannot change, so a fresh checkout skips the fetch and does not hold the
	// lock across a network round trip (MUL-11508).
	var fetchErr string
	refreshSkipped, err := refreshForCheckoutContext(ctx, barePath, params.Ref, !hasExistingCheckout || params.Fresh)
	if err != nil {
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		// Non-fatal: preserve cached state and continue. The agent will
		// receive an older snapshot than the remote head, so the result
		// carries the error back to the CLI as well as the daemon log.
		fetchErr = redact.Text(err.Error())
		c.logger.Warn("repo checkout: fetch failed, agent will see possibly stale code",
			"url", params.RepoURL,
			"error", err,
		)
	}
	if err := ctx.Err(); err != nil {
		return nil, context.Cause(ctx)
	}

	// Determine the ref to base the worktree on. By default this is the remote's
	// default branch (resolved internally via getRemoteDefaultBranch, which walks
	// origin/HEAD → origin/main, origin/master → bare-HEAD hint into origin/<same>
	// → single-entry scan of origin/* → bare HEAD when origin/* is empty).
	// Callers may request a specific branch, tag, or commit so review/QA agents
	// can inspect the exact revision without trying to mutate the daemon-owned
	// worktree metadata themselves.
	baseRef, err := resolveBaseRefContext(ctx, barePath, params.Ref)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, context.Cause(ctx)
	}

	// Empty here means params.Ref was unset and getRemoteDefaultBranch couldn't
	// resolve a default — the cache is in a state we refuse to guess from (no
	// origin/HEAD, no main/master, bare HEAD doesn't match any origin/* entry,
	// and origin/* has multiple candidates). The requested-ref path returns an
	// explicit error before reaching here, so this branch only fires for the
	// default-branch case.
	if baseRef == "" {
		return nil, fmt.Errorf("cannot resolve default branch for %s: bare cache at %s has no usable refs (origin/* is empty or ambiguous and bare HEAD has no match). The cache may be corrupted; delete it and retry", params.RepoURL, barePath)
	}

	// Build branch name: agent/{sanitized-name}/{task-id}
	branchName := fmt.Sprintf("agent/%s/%s", sanitizeName(params.AgentName), taskKey(params.TaskID))

	if reason := orphanedWorktreeReason(worktreePath); reason != "" {
		movedTo, err := moveAside(worktreePath)
		if err != nil {
			return nil, fmt.Errorf("move orphaned worktree aside: %w", err)
		}
		c.logger.Warn("repo checkout: moved orphaned worktree aside",
			"url", params.RepoURL,
			"path", worktreePath,
			"reason", reason,
			"moved_to", movedTo,
		)
	}

	// Two repositories with the same basename map to the same path. Every
	// branch below rewrites what it finds there — origin, reset, clean — so
	// another repository's checkout must be refused before any of them runs.
	if other := otherRepoCheckout(ctx, barePath, worktreePath); other != "" {
		return nil, fmt.Errorf("%w: %s already holds %s, not %s",
			ErrCheckoutPathTaken, worktreePath, other, redact.Text(params.RepoURL))
	}

	// Once a workdir has moved to isolated metadata, keep using that safer
	// shape even if a later task comes from an older CLI or a different runtime
	// that omits the mode hint. This also makes provider transitions on a reused
	// workdir backward compatible.
	isolated := params.IsolatedGitMetadata || isIsolatedCheckoutContext(ctx, worktreePath)

	// Repair before any git command runs in a linked worktree of this cache:
	// with core.bare in the common config, reset/status in a reused worktree
	// and post-checkout hooks in a new one fail as "must be run in a work
	// tree". An isolated clone has its own config and does not need it, unless
	// it is about to replace a linked worktree whose state must be inspected.
	if !isolated || isGitWorktree(worktreePath) {
		if err := repairWorktreeConfigContext(ctx, barePath); err != nil {
			return nil, fmt.Errorf("repair worktree config: %w", err)
		}
	}

	if isolated {
		result, err := c.createOrUpdateIsolatedCheckoutWithSparseContext(
			ctx,
			barePath,
			params.RepoURL,
			worktreePath,
			branchName,
			baseRef,
			params.Fresh,
			sparsePaths,
		)
		if err != nil {
			return nil, fmt.Errorf("create isolated checkout: %w", err)
		}

		for _, pattern := range agentGitExcludePatterns {
			_ = excludeFromGitContext(ctx, worktreePath, pattern)
		}
		if err := isolateWorktreeIdentityContext(ctx, barePath, worktreePath, params.GitIdentity); err != nil {
			return nil, fmt.Errorf("isolate checkout Git identity: %w", err)
		}
		c.applyCoAuthoredBySettingContext(ctx, barePath, worktreePath, params)
		if err := ctx.Err(); err != nil {
			return nil, context.Cause(ctx)
		}

		if result.Kept == "" {
			c.materializeWorktreeDeps(ctx, params, barePath, dirName, worktreePath, baseRef)
		}

		result.FetchError = fetchErr
		result.RefreshSkipped = refreshSkipped
		c.logCheckoutReady("repo checkout: isolated checkout ready", params.RepoURL, baseRef, result)
		return result, nil
	}

	// If worktree already exists (reused environment from a prior task),
	// reuse it instead of creating a new one.
	if isGitWorktree(worktreePath) {
		result, err := updateExistingCheckoutContext(ctx, barePath, worktreePath, branchName, baseRef, params.Fresh, sparsePaths, false)
		if err != nil {
			return nil, fmt.Errorf("update existing worktree: %w", err)
		}

		for _, pattern := range agentGitExcludePatterns {
			_ = excludeFromGitContext(ctx, worktreePath, pattern)
		}

		if err := isolateWorktreeIdentityContext(ctx, barePath, worktreePath, params.GitIdentity); err != nil {
			return nil, fmt.Errorf("isolate checkout Git identity: %w", err)
		}

		// Reconcile the Co-authored-by hook and the workspace's recorded
		// setting. The hook lives in the bare repo's shared hooks dir, so we
		// must actively remove it when disabled — otherwise a previously
		// installed hook keeps appending the trailer to every commit even
		// after the user toggles the setting off.
		c.applyCoAuthoredBySettingContext(ctx, barePath, worktreePath, params)
		if err := ctx.Err(); err != nil {
			return nil, context.Cause(ctx)
		}

		if result.Kept == "" {
			c.materializeWorktreeDeps(ctx, params, barePath, dirName, worktreePath, baseRef)
		}
		result.FetchError = fetchErr
		result.RefreshSkipped = refreshSkipped
		c.logCheckoutReady("repo checkout: existing worktree updated", params.RepoURL, baseRef, result)
		return result, nil
	}

	// Create a new worktree. createWorktreeWithSparseContext may rename the branch to avoid
	// collisions with stale per-task refs left over from previous runs.
	actualBranch, err := createWorktreeWithSparseContext(ctx, barePath, worktreePath, branchName, baseRef, sparsePaths)
	if err != nil {
		return nil, fmt.Errorf("create worktree: %w", err)
	}

	// Exclude agent context files from git tracking.
	for _, pattern := range agentGitExcludePatterns {
		_ = excludeFromGitContext(ctx, worktreePath, pattern)
	}

	if err := isolateWorktreeIdentityContext(ctx, barePath, worktreePath, params.GitIdentity); err != nil {
		return nil, fmt.Errorf("isolate checkout Git identity: %w", err)
	}

	// Reconcile the Co-authored-by hook and the workspace's recorded setting.
	// See the existing-worktree branch above for why removal is required when
	// the setting is disabled.
	c.applyCoAuthoredBySettingContext(ctx, barePath, worktreePath, params)
	if err := ctx.Err(); err != nil {
		return nil, context.Cause(ctx)
	}

	c.materializeWorktreeDeps(ctx, params, barePath, dirName, worktreePath, baseRef)

	c.logger.Info("repo checkout: worktree created",
		"url", params.RepoURL,
		"path", worktreePath,
		"branch", actualBranch,
		"base", baseRef,
		"sparse_paths", sparsePaths,
	)

	return &WorktreeResult{
		Path:           worktreePath,
		BranchName:     actualBranch,
		FetchError:     fetchErr,
		RefreshSkipped: refreshSkipped,
		SparsePaths:    sparsePaths,
	}, nil
}

// Merge once. The same effective policy controls donor selection and linking.
func (c *Cache) materializeWorktreeDeps(ctx context.Context, params WorktreeParams, barePath, dirName, worktreePath, baseRef string) {
	cfg, err := worktreemat.LoadConfig(worktreePath)
	if err != nil {
		c.logger.Warn("repo checkout: invalid worktree config", "error", err)
	}
	policy, err := params.WorktreeShared.Normalize()
	if err != nil {
		c.logger.Warn("repo checkout: invalid sharing policy", "error", err)
		return
	}
	sources := mergeSharedPaths(&cfg, policy)
	if cfg.IsEmpty() {
		return
	}
	var cowSource string
	if params.WorkspacesRoot != "" && len(cfg.Cow) > 0 {
		cowSource = worktreemat.FindSiblingDonor(params.WorkspacesRoot, params.WorkspaceID, dirName, worktreePath, cfg.Cow)
	}

	var resolve func(string) string
	if len(cfg.Shared) > 0 {
		store, err := openSharedStore(ctx, barePath, worktreePath, baseRef, params.Ref == "")
		if err == nil {
			defer store.close()
			// Only the operator can raise the budget for the initial snapshot.
			var seed worktreemat.Config
			if policy != nil && policy.CopyBudget != nil {
				seed.CopyBudget = worktreemat.CopyBudget{MaxBytes: policy.CopyBudget.MaxBytes, MaxEntries: policy.CopyBudget.MaxEntries}
			}
			resolve = func(rel string) string {
				src, err := store.source(ctx, rel, policy, sources[rel] == "resource", seed.EffectiveCopyBudget())
				if err != nil {
					c.logger.Warn("repo checkout: shared path skipped", "path", rel, "source", sources[rel], "error", err)
				}
				return src
			}
		} else {
			c.logger.Warn("repo checkout: shared store unavailable", "error", err)
		}
	}
	if cowSource == "" && resolve == nil {
		return
	}
	res, matErr := worktreemat.Materialize(ctx, worktreemat.MaterializeOptions{
		WorktreeDir:  worktreePath,
		CowSourceDir: cowSource,
		Config:       &cfg,
		SharedSource: resolve,
		Logger:       c.logger,
	})
	if matErr != nil {
		return
	}
	for _, rel := range res.Linked {
		c.logger.Info("repo checkout: materialized worktree path", "path", rel, "source", sources[rel], "ref", baseRef)
	}
	if len(res.Cloned) > 0 || len(res.Copied) > 0 || len(res.Linked) > 0 || len(res.BudgetExceeded) > 0 {
		c.logger.Info("repo checkout: materialized worktree paths",
			"url", params.RepoURL,
			"path", worktreePath,
			"donor", cowSource,
			"cloned", len(res.Cloned),
			"copied", len(res.Copied),
			"linked", len(res.Linked),
			"budget_exceeded", len(res.BudgetExceeded),
		)
	}
}

// logCheckoutReady logs how CreateWorktree left an existing or isolated
// checkout, naming a kept one as such so the log never reads as if its work
// had moved to baseRef.
func (c *Cache) logCheckoutReady(msg, repoURL, baseRef string, result *WorktreeResult) {
	if result.Kept != "" {
		c.logger.Info("repo checkout: existing checkout kept",
			"url", repoURL,
			"path", result.Path,
			"branch", result.BranchName,
			"reason", result.Kept,
			"uncommitted_files", result.UncommittedFiles,
			"unpushed_commits", result.UnpushedCommits,
		)
		return
	}
	c.logger.Info(msg,
		"url", repoURL,
		"path", result.Path,
		"branch", result.BranchName,
		"base", baseRef,
	)
}

const (
	isolatedCheckoutConfigKey   = "multica.checkout-mode"
	isolatedCheckoutConfigValue = "isolated"
	isolatedCacheRemoteName     = "multica-cache"
)

func (c *Cache) createOrUpdateIsolatedCheckoutContext(ctx context.Context, barePath, repoURL, checkoutPath, branchName, baseRef string, fresh bool) (*WorktreeResult, error) {
	return c.createOrUpdateIsolatedCheckoutWithSparseContext(ctx, barePath, repoURL, checkoutPath, branchName, baseRef, fresh, nil)
}

func (c *Cache) createOrUpdateIsolatedCheckoutWithSparseContext(ctx context.Context, barePath, repoURL, checkoutPath, branchName, baseRef string, fresh bool, sparsePaths []string) (*WorktreeResult, error) {
	baseCommit, err := resolveCommitContext(ctx, barePath, baseRef)
	if err != nil {
		return nil, err
	}

	if isIsolatedCheckoutContext(ctx, checkoutPath) {
		if err := setIsolatedCheckoutOriginContext(ctx, checkoutPath, repoURL); err != nil {
			return nil, err
		}
		if err := configureRepoCABundleContext(ctx, checkoutPath); err != nil {
			return nil, err
		}
		// Idempotent, and required for a workdir that was first created while
		// the cache was still a full clone: without it, a checkout backed by a
		// blobless cache resolves missing blobs to nothing instead of fetching.
		if isPartialCloneContext(ctx, barePath) {
			if err := configurePromisorRemoteContext(ctx, checkoutPath); err != nil {
				return nil, err
			}
		}
		// Refresh the remote refs before inspecting the checkout: a kept
		// checkout still gets them, and they decide which commits are unpushed.
		if err := syncIsolatedCheckoutRefsContext(ctx, barePath, checkoutPath, baseRef); err != nil {
			return nil, err
		}
		result, err := updateExistingCheckoutContext(ctx, barePath, checkoutPath, branchName, baseCommit, fresh, sparsePaths, true)
		if err != nil || result.Kept != "" {
			return result, err
		}
		// Drop earlier tasks' agent/* heads so a reused workdir doesn't grow a
		// new local branch on every checkout. Non-fatal: leftover branches are
		// harmless clutter and must never fail the checkout.
		if err := deleteStaleAgentBranchesContext(ctx, checkoutPath, result.BranchName); err != nil {
			c.logger.Warn("repo checkout: prune stale branches failed (non-fatal)", "error", err)
		}
		return result, nil
	}
	// A daemon upgrade can resume a pre-fix Codex workdir that still has a
	// linked worktree. Remove it through Git (so the shared admin record is
	// cleaned too), then recreate the same checkout path with local metadata.
	// Removing it deletes its working tree, so one keepReason claims stays a
	// linked worktree until the caller asks for fresh. Even then its branch
	// comes along when it holds unpushed commits: fresh discards the working
	// tree, not commits, and left in the shared cache the branch would be
	// out of the agent's reach and dropped by the next GC.
	var carryBranch string
	if isGitWorktree(checkoutPath) {
		state, err := inspectCheckoutContext(ctx, checkoutPath)
		if err != nil {
			return nil, err
		}
		if !fresh {
			if state.Kept = keepReason(state, branchName); state.Kept != "" {
				if activeSparse, sparseErr := readSparseCheckoutPathsContext(ctx, checkoutPath); sparseErr == nil {
					state.SparsePaths = activeSparse
				}
				return state, nil
			}
		}
		if state.BranchName != "" && state.UnpushedCommits > 0 {
			carryBranch = state.BranchName
		}
		if err := removeLinkedWorktreeContext(ctx, barePath, checkoutPath); err != nil {
			return nil, err
		}
	}
	if _, err := os.Lstat(checkoutPath); err == nil {
		return nil, fmt.Errorf("%w: %s is not a Multica isolated checkout", ErrCheckoutPathTaken, checkoutPath)
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("stat checkout path: %w", err)
	}

	actualBranch, err := createIsolatedCheckoutContext(ctx, barePath, repoURL, checkoutPath, branchName, baseRef, baseCommit, carryBranch, sparsePaths)
	if err != nil {
		return nil, err
	}
	return &WorktreeResult{Path: checkoutPath, BranchName: actualBranch, SparsePaths: sparsePaths}, nil
}

// CheckoutBelongsTo reports whether path holds a Multica checkout of the
// repository cached at barePath: a linked worktree of that cache, or an
// isolated checkout whose origin is cached there.
func CheckoutBelongsTo(ctx context.Context, barePath, path string) bool {
	if isGitWorktree(path) {
		commonDir, err := linkedWorktreeCommonDirContext(ctx, path)
		return err == nil && sameResolvedPath(commonDir, barePath)
	}
	if isIsolatedCheckoutContext(ctx, path) {
		origin, err := isolatedCheckoutOriginContext(ctx, path)
		return err == nil && isolatedOriginCachedAt(origin, barePath)
	}
	return false
}

// otherRepoCheckout describes the repository a Multica checkout at path
// belongs to when that is not the one cached at barePath. It returns "" when
// the checkout is this repository's, when path holds no Multica checkout, or
// when its owner cannot be read — the update path then fails on its own.
func otherRepoCheckout(ctx context.Context, barePath, path string) string {
	if isGitWorktree(path) {
		commonDir, err := linkedWorktreeCommonDirContext(ctx, path)
		if err == nil && !sameResolvedPath(commonDir, barePath) {
			return "a worktree of the cache at " + commonDir
		}
		return ""
	}
	if isIsolatedCheckoutContext(ctx, path) {
		origin, err := isolatedCheckoutOriginContext(ctx, path)
		if err == nil && !isolatedOriginCachedAt(origin, barePath) {
			return "a checkout of " + redact.Text(origin)
		}
	}
	return ""
}

func isolatedCheckoutOriginContext(ctx context.Context, path string) (string, error) {
	out, err := runGitOutputContext(ctx, "-C", path, "config", "--get", "remote.origin.url")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// isolatedOriginCachedAt reports whether origin is a URL whose bare cache is
// barePath. Caches are keyed by bareDirName, so URL spellings that share a
// cache count as the same repository.
func isolatedOriginCachedAt(origin, barePath string) bool {
	return BareDirMatchesURL(filepath.Base(barePath), origin)
}

func linkedWorktreeCommonDirContext(ctx context.Context, checkoutPath string) (string, error) {
	out, err := runGitOutputContext(ctx, "-C", checkoutPath, "rev-parse", "--git-common-dir")
	if err != nil {
		return "", err
	}
	commonDir := strings.TrimSpace(string(out))
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(checkoutPath, commonDir)
	}
	return commonDir, nil
}

func removeLinkedWorktreeContext(ctx context.Context, barePath, checkoutPath string) error {
	commonDir, err := linkedWorktreeCommonDirContext(ctx, checkoutPath)
	if err != nil {
		return fmt.Errorf("resolve linked worktree common dir: %w", err)
	}
	if !sameResolvedPath(commonDir, barePath) {
		return fmt.Errorf("linked worktree common dir %s does not match cache %s", commonDir, barePath)
	}
	if out, err := runGitCombinedOutputContext(ctx, "-C", barePath, "worktree", "remove", "--force", checkoutPath); err != nil {
		return fmt.Errorf("remove linked worktree: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

// sameResolvedPath reports whether a and b denote the same location after
// resolving to absolute, symlink-free, cleaned form. It is a path-equality
// check (not a same-device check): the migration guard uses it to confirm a
// linked worktree's git-common-dir really points at this cache bare repo
// before removing the worktree.
func sameResolvedPath(a, b string) bool {
	clean := func(path string) string {
		abs, err := filepath.Abs(path)
		if err == nil {
			path = abs
		}
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			path = resolved
		}
		return filepath.Clean(path)
	}
	return clean(a) == clean(b)
}

// localCloneArgs seeds a fresh isolated checkout from the shared bare cache.
// Git uses its local optimization automatically for a filesystem path. Leaving
// --local implicit lets Git copy objects when a hard link fails across devices
// and still hardlink on the same filesystem.
//
// On Windows the clone also passes --no-hardlinks. A local clone hardlinks
// .git/objects whenever it can, but an NTFS hard link only exists within a
// single volume and every link shares one underlying file *and* one security
// descriptor. Copying the objects instead keeps a cache and workdir that live
// on different drives working, and stops a task checkout — whose tree the
// sandbox makes writable — from re-permissioning the daemon-owned cache's
// object files. The cost is extra disk and a slower first checkout on Windows.
func localCloneArgs(goos, barePath, checkoutPath string) []string {
	args := []string{"clone", "--no-checkout", "--no-tags"}
	if goos == "windows" {
		args = append(args, "--no-hardlinks")
	}
	return append(args, "--origin", isolatedCacheRemoteName, barePath, checkoutPath)
}

// createIsolatedCheckout seeds a new isolated checkout from the cache. A
// non-empty carryBranch names a cache branch to import as a local branch of
// the same name — the branch of the linked worktree this checkout replaces.
func createIsolatedCheckout(barePath, repoURL, checkoutPath, branchName, baseRef, baseCommit, carryBranch string) (_ string, retErr error) {
	return createIsolatedCheckoutContext(context.Background(), barePath, repoURL, checkoutPath, branchName, baseRef, baseCommit, carryBranch, nil)
}

func createIsolatedCheckoutContext(ctx context.Context, barePath, repoURL, checkoutPath, branchName, baseRef, baseCommit, carryBranch string, sparsePaths []string) (_ string, retErr error) {
	if out, err := runGitCombinedOutputContext(
		ctx,
		localCloneArgs(runtime.GOOS, barePath, checkoutPath)...,
	); err != nil {
		// Do not remove checkoutPath here. A different repository with the
		// same basename could have won the path race after our pre-check; Git
		// then fails safely, and deleting the path would destroy its checkout.
		return "", fmt.Errorf("git clone from cache: %s: %w", strings.TrimSpace(string(out)), err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(checkoutPath)
		}
	}()

	// The origin swap has to happen before the first checkout when the cache
	// is a partial clone. A local clone links or copies the available objects
	// and does NOT inherit the promisor configuration, so a blobless cache
	// yields a checkout whose blobs are unreachable — and git reports that as
	// success with every file "deleted" rather than as an error. Pointing
	// origin at the real remote and restoring the promisor config first lets
	// the checkout below lazily fetch what it needs.
	if out, err := runGitCombinedOutputContext(ctx, "-C", checkoutPath, "remote", "remove", isolatedCacheRemoteName); err != nil {
		return "", fmt.Errorf("remove cache remote: %s: %w", strings.TrimSpace(string(out)), err)
	}
	if out, err := runGitCombinedOutputContext(ctx, "-C", checkoutPath, "remote", "add", "origin", repoURL); err != nil {
		return "", fmt.Errorf("add origin remote: %s: %w", strings.TrimSpace(string(out)), err)
	}
	// Before the first checkout, which may lazily fetch from origin.
	if err := configureRepoCABundleContext(ctx, checkoutPath); err != nil {
		return "", err
	}
	if isPartialCloneContext(ctx, barePath) {
		if err := configurePromisorRemoteContext(ctx, checkoutPath); err != nil {
			return "", err
		}
	}
	// A shallow bare cache can have a freshly fetched base commit reachable
	// only from refs/remotes/origin/* while its copied refs/heads/* remain
	// stale. Git skips the local optimization for a shallow source and the clone can
	// therefore omit baseCommit even though it exists in the cache. Import the
	// cache refs and selected base before trying to check it out.
	if err := syncIsolatedCheckoutRefsContext(ctx, barePath, checkoutPath, baseRef); err != nil {
		return "", err
	}

	// Configure sparse checkout before the first working-tree checkout so
	// excluded directories are never materialized (and never lazily fetched
	// from a blobless promisor remote).
	if len(sparsePaths) > 0 {
		if err := sparseCheckoutApplier(ctx, checkoutPath, sparsePaths); err != nil {
			return "", err
		}
	}

	if out, err := runGitCombinedOutputContext(ctx, "-C", checkoutPath, "checkout", "--detach", baseCommit); err != nil {
		return "", fmt.Errorf("git checkout --detach: %s: %w", strings.TrimSpace(string(out)), err)
	}
	if err := deleteAllLocalBranchesContext(ctx, checkoutPath); err != nil {
		return "", err
	}
	// Import the carried branch before creating the task branch, so a carried
	// branch with the task branch's own name moves the new one to a
	// timestamped name instead of being overwritten.
	if carryBranch != "" {
		ref := "refs/heads/" + carryBranch
		if out, err := runGitCombinedOutputContext(ctx, "-C", checkoutPath, "fetch", "--no-tags", barePath, ref+":"+ref); err != nil {
			return "", fmt.Errorf("carry branch %s: %s: %w", carryBranch, strings.TrimSpace(string(out)), err)
		}
	}
	if out, err := runGitCombinedOutputContext(ctx, "-C", checkoutPath, "config", isolatedCheckoutConfigKey, isolatedCheckoutConfigValue); err != nil {
		return "", fmt.Errorf("mark isolated checkout: %s: %w", strings.TrimSpace(string(out)), err)
	}

	actualBranch, err := checkoutNewBranchContext(ctx, checkoutPath, branchName, baseCommit)
	if err != nil {
		return "", err
	}
	cleanup = false
	return actualBranch, nil
}

func resolveCommitContext(ctx context.Context, repoPath, ref string) (string, error) {
	out, err := runGitOutputContext(ctx, "-C", repoPath, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("resolve checkout base %q: %w", ref, err)
	}
	commit := strings.TrimSpace(string(out))
	if commit == "" {
		return "", fmt.Errorf("resolve checkout base %q: empty commit", ref)
	}
	return commit, nil
}

func isIsolatedCheckout(path string) bool {
	return isIsolatedCheckoutContext(context.Background(), path)
}

func isIsolatedCheckoutContext(ctx context.Context, path string) bool {
	info, err := os.Stat(filepath.Join(path, ".git"))
	if err != nil || !info.IsDir() {
		return false
	}
	out, err := runGitOutputContext(ctx, "-C", path, "config", "--get", isolatedCheckoutConfigKey)
	return err == nil && strings.TrimSpace(string(out)) == isolatedCheckoutConfigValue
}

// partialCloneFilter is the object filter a blobless partial clone is created
// with, and the value that has to be restored on any repository that inherits
// such a clone's incomplete object store.
const partialCloneFilter = "blob:none"

// isPartialClone reports whether a repository was created as a partial clone,
// i.e. whether git will lazily fetch missing objects from its promisor remote.
func isPartialClone(repoPath string) bool {
	return isPartialCloneContext(context.Background(), repoPath)
}

func isPartialCloneContext(ctx context.Context, repoPath string) bool {
	out, err := runGitOutputWithTimeoutContext(ctx, 30*time.Second, "-C", repoPath, "config", "--get", "remote.origin.promisor")
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(out)) == "true"
}

func configurePromisorRemoteContext(ctx context.Context, repoPath string) error {
	settings := [][2]string{
		{"remote.origin.promisor", "true"},
		{"remote.origin.partialclonefilter", partialCloneFilter},
	}
	for _, kv := range settings {
		if out, err := runGitCombinedOutputContext(ctx, "-C", repoPath, "config", kv[0], kv[1]); err != nil {
			return fmt.Errorf("set %s: %s: %w", kv[0], strings.TrimSpace(string(out)), err)
		}
	}
	return nil
}

func setIsolatedCheckoutOriginContext(ctx context.Context, path, repoURL string) error {
	out, err := runGitCombinedOutputContext(ctx, "-C", path, "remote", "set-url", "origin", repoURL)
	if err != nil {
		return fmt.Errorf("set origin remote: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

func syncIsolatedCheckoutRefsContext(ctx context.Context, barePath, checkoutPath, baseRef string) error {
	refspecs := []string{
		"+refs/remotes/origin/*:refs/remotes/origin/*",
		"+refs/tags/*:refs/tags/*",
	}
	args := []string{"-C", checkoutPath, "fetch", "--force", "--no-tags", barePath}
	args = append(args, refspecs...)
	if out, err := runGitCombinedOutputContext(ctx, args...); err != nil {
		return fmt.Errorf("sync cache refs: %s: %w", strings.TrimSpace(string(out)), err)
	}
	if out, err := runGitCombinedOutputContext(ctx, "-C", checkoutPath, "fetch", "--force", "--no-tags", barePath, baseRef); err != nil {
		return fmt.Errorf("fetch checkout base: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

func deleteAllLocalBranchesContext(ctx context.Context, repoPath string) error {
	return deleteLocalBranchesUnderContext(ctx, repoPath, "refs/heads/", nil)
}

func deleteStaleAgentBranchesContext(ctx context.Context, repoPath, keepBranch string) error {
	keepRef := "refs/heads/" + keepBranch
	return deleteLocalBranchesUnderContext(ctx, repoPath, "refs/heads/agent/", func(ref string) (bool, error) {
		if ref == keepRef {
			return true, nil
		}
		unpushed, err := countUnpushedCommitsContext(ctx, repoPath, ref)
		return unpushed > 0, err
	})
}

func deleteLocalBranchesUnderContext(ctx context.Context, repoPath, namespace string, keep func(ref string) (bool, error)) error {
	out, err := runGitOutputContext(ctx, "-C", repoPath, "for-each-ref", "--format=%(refname)", namespace)
	if err != nil {
		return fmt.Errorf("list local branches: %w", err)
	}
	for _, ref := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			continue
		}
		if keep != nil {
			kept, err := keep(ref)
			if err != nil {
				return err
			}
			if kept {
				continue
			}
		}
		if out, err := runGitCombinedOutputContext(ctx, "-C", repoPath, "update-ref", "-d", ref); err != nil {
			return fmt.Errorf("delete local branch %s: %s: %w", ref, strings.TrimSpace(string(out)), err)
		}
	}
	return nil
}

func checkoutNewBranchContext(ctx context.Context, repoPath, branchName, baseRef string) (string, error) {
	out, err := runGitCombinedOutputContext(ctx, "-C", repoPath, "checkout", "-b", branchName, baseRef)
	if err == nil {
		return branchName, nil
	}
	wrapped := fmt.Errorf("git checkout -b: %s: %w", strings.TrimSpace(string(out)), err)
	if !isBranchCollisionError(wrapped) {
		return "", wrapped
	}
	branchName = fmt.Sprintf("%s-%d", branchName, time.Now().Unix())
	if out2, err2 := runGitCombinedOutputContext(ctx, "-C", repoPath, "checkout", "-b", branchName, baseRef); err2 != nil {
		return "", fmt.Errorf("git checkout -b (retry): %s: %w", strings.TrimSpace(string(out2)), err2)
	}
	return branchName, nil
}

// fullObjectID matches a full SHA-1 or SHA-256 object name.
var fullObjectID = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// refreshForCheckoutContext fetches the cache before a checkout of ref, unless
// allowSkip is set and ref is a full commit ID (with its root tree) the cache
// already holds locally (MUL-11508); skipped reports that.
//
// Probing runs with --no-lazy-fetch and GIT_NO_LAZY_FETCH=1 so partial clones
// never lazily fetch a bare, treeless commit on cache miss, and older Git
// binaries that do not support --no-lazy-fetch fail closed and fall back to a
// normal fetch. Reused checkouts (allowSkip=false), missing objects,
// abbreviated IDs, branches/tags (including a branch or tag spelled like the
// commit ID), and caches still on the legacy refspec all keep fetching.
func refreshForCheckoutContext(ctx context.Context, barePath, ref string, allowSkip bool) (skipped bool, err error) {
	ref = strings.TrimSpace(ref)
	if allowSkip && fullObjectID.MatchString(ref) {
		noLazyCtx := withNoLazyFetch(ctx)
		resolved, resolveErr := resolveBaseRefContext(noLazyCtx, barePath, ref)
		spec, specErr := readFetchRefspecContext(noLazyCtx, barePath)
		if resolveErr == nil && resolved == ref && specErr == nil &&
			(spec == modernFetchRefspec || spec == strings.TrimPrefix(modernFetchRefspec, "+")) {
			// Compare the canonical full object ID (40 hex for SHA-1, 64 hex for
			// SHA-256) against ref so a 40-hex prefix in a SHA-256 repository is
			// recognized as an abbreviation and still fetches.
			oidOut, oidErr := runGitOutputContext(noLazyCtx, "-C", barePath, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
			if oidErr == nil && strings.TrimSpace(string(oidOut)) == ref {
				if treeTyp, err := runGitOutputContext(noLazyCtx, "-C", barePath, "cat-file", "-t", ref+"^{tree}"); err == nil && strings.TrimSpace(string(treeTyp)) == "tree" {
					return true, nil
				}
			}
		}
	}
	return false, gitFetchContext(ctx, barePath)
}

func resolveBaseRefContext(ctx context.Context, barePath, requestedRef string) (string, error) {
	ref := strings.TrimSpace(requestedRef)
	if ref == "" {
		return getRemoteDefaultBranchContext(ctx, barePath), nil
	}

	// Prefer remote-tracking branches for human branch names. Then allow full
	// local refs, tags, and raw commits that exist in the fetched bare cache.
	candidates := []string{
		"refs/remotes/origin/" + ref,
		"refs/tags/" + ref,
		ref,
	}
	for _, candidate := range candidates {
		if gitRefExistsContext(ctx, barePath, candidate+"^{commit}") {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("cannot resolve requested ref %q in repo cache at %s", ref, barePath)
}

func gitRefExistsContext(ctx context.Context, repoPath, ref string) bool {
	return runGitContext(ctx, "-C", repoPath, "rev-parse", "--verify", "--quiet", ref) == nil
}

// sparseCheckoutApplier is indirected for deterministic rollback testing.
var sparseCheckoutApplier = applySparseCheckoutContext

func createWorktreeContext(ctx context.Context, gitRoot, worktreePath, branchName, baseRef string) (string, error) {
	return createWorktreeWithSparseContext(ctx, gitRoot, worktreePath, branchName, baseRef, nil)
}

func createWorktreeWithSparseContext(ctx context.Context, gitRoot, worktreePath, branchName, baseRef string, sparsePaths []string) (string, error) {
	// Pre-check: if the worktree path already exists we would get a confusing
	// "already exists" error from `git worktree add` — which used to be
	// misclassified as a branch collision, causing the retry to leak branches
	// into the bare repo. Fail cleanly here instead. The caller is expected
	// to route reused workdirs through updateExistingWorktreeContext via isGitWorktree.
	if _, err := os.Lstat(worktreePath); err == nil {
		return "", fmt.Errorf("%w: %s is not a valid git worktree", ErrCheckoutPathTaken, worktreePath)
	}

	// Enable per-worktree config on the shared bare cache before sparse-checkout
	// init so core.bare is atomically relocated to config.worktree and sparse
	// settings stay isolated to this worktree without affecting sibling checkouts.
	if len(sparsePaths) > 0 {
		if err := enableWorktreeConfigContext(ctx, gitRoot); err != nil {
			return "", fmt.Errorf("enable worktree config for sparse checkout: %w", err)
		}
	}

	branchExisted, err := worktreeBranchExistsContext(ctx, gitRoot, branchName)
	if err != nil {
		return "", err
	}
	noCheckout := len(sparsePaths) > 0
	err = runWorktreeAddContext(ctx, gitRoot, worktreePath, branchName, baseRef, noCheckout)
	if err != nil && isBranchCollisionError(err) {
		// Branch name collision: append timestamp and retry once.
		branchName = fmt.Sprintf("%s-%d", branchName, time.Now().Unix())
		branchExisted, err = worktreeBranchExistsContext(ctx, gitRoot, branchName)
		if err != nil {
			return "", err
		}
		err = runWorktreeAddContext(ctx, gitRoot, worktreePath, branchName, baseRef, noCheckout)
	}
	if err == nil && len(sparsePaths) > 0 {
		err = sparseCheckoutApplier(ctx, worktreePath, sparsePaths)
		if err == nil {
			if out, checkoutErr := runGitCombinedOutputContext(ctx, "-C", worktreePath, "checkout", branchName); checkoutErr != nil {
				err = fmt.Errorf("git checkout sparse worktree: %s: %w", strings.TrimSpace(string(out)), checkoutErr)
			}
		}
	}
	if err != nil {
		// A cancelled git is killed before it can clean up, and the leftover
		// tree would otherwise be reused by every later checkout of this
		// workdir. For ordinary failures, remove only a checkout whose
		// registration proves it belongs to this cache and path: another cache
		// with the same basename may have created the path since the pre-check.
		if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			removePartialWorktree(gitRoot, worktreePath)
		} else if adminDir, ok := worktreeAdminDir(worktreePath); ok && samePath(filepath.Dir(adminDir), filepath.Join(gitRoot, "worktrees")) {
			if owner, ok := worktreeRegistrationOwner(adminDir); ok && samePath(owner, worktreePath) {
				removePartialWorktree(gitRoot, worktreePath)
			}
		}
		// worktree add -b can create its branch before failing. Never delete a
		// pre-existing branch, including a collision on the timestamp retry.
		// Use a fresh, bounded context so cancellation cannot skip rollback.
		if !branchExisted {
			_ = runGitWithTimeoutContext(context.Background(), 5*time.Second, "-C", gitRoot, "branch", "-D", branchName)
		}
		return "", err
	}
	return branchName, nil
}

// A failed/cancelled probe is not evidence that a branch was absent: rollback
// must never delete an existing branch because Git could not inspect it.
func worktreeBranchExistsContext(ctx context.Context, gitRoot, branchName string) (bool, error) {
	err := runGitContext(ctx, "-C", gitRoot, "show-ref", "--verify", "--quiet", "refs/heads/"+branchName)
	if err == nil {
		return true, nil
	}
	if ctx.Err() != nil {
		return false, context.Cause(ctx)
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return false, nil
	}
	return false, fmt.Errorf("inspect worktree branch: %w", err)
}

// removePartialWorktree removes a checkout a cancelled `git worktree add` left
// behind, with its registration in gitRoot. A tree whose .git file points into
// another bare cache belongs to someone else and is kept.
func removePartialWorktree(gitRoot, worktreePath string) {
	if adminDir, ok := worktreeAdminDir(worktreePath); !ok || samePath(filepath.Dir(adminDir), filepath.Join(gitRoot, "worktrees")) {
		_ = os.RemoveAll(worktreePath)
	}
	adminDirs, _ := filepath.Glob(filepath.Join(gitRoot, "worktrees", "*"))
	for _, adminDir := range adminDirs {
		if owner, ok := worktreeRegistrationOwner(adminDir); ok && samePath(owner, worktreePath) {
			_ = os.RemoveAll(adminDir)
		}
	}
}

// orphanedWorktreeReason reports why a linked worktree's .git file no longer
// leads back to it, or "" when it does (or the path is not a linked worktree).
// A checkout killed mid-add can lose its registration in the bare cache, and
// git then gives the registration's name, taken from the directory basename,
// to the next checkout with the same basename. Git commands in the orphan
// then read, and can rewrite, that other checkout's index and HEAD.
func orphanedWorktreeReason(worktreePath string) string {
	adminDir, ok := worktreeAdminDir(worktreePath)
	if !ok {
		return ""
	}
	owner, ok := worktreeRegistrationOwner(adminDir)
	if !ok {
		return "registration " + adminDir + " is missing"
	}
	if !samePath(owner, worktreePath) {
		return "registration " + adminDir + " belongs to " + owner
	}
	return ""
}

// worktreeAdminDir returns the registration a linked worktree's .git file
// points at.
func worktreeAdminDir(worktreePath string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(worktreePath, ".git"))
	if err != nil {
		return "", false
	}
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
	if !ok {
		return "", false
	}
	return resolveGitPath(worktreePath, strings.TrimSpace(gitdir)), true
}

// worktreeRegistrationOwner returns the worktree directory a registration in
// <bare>/worktrees/ points back to.
func worktreeRegistrationOwner(adminDir string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(adminDir, "gitdir"))
	if err != nil {
		return "", false
	}
	return filepath.Dir(resolveGitPath(adminDir, strings.TrimSpace(string(data)))), true
}

// resolveGitPath resolves a path git recorded, which is relative to base when
// worktree.useRelativePaths is set.
func resolveGitPath(base, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(base, path)
}

// samePath compares paths after resolving symlinks (git records /private/var
// for macOS's /var) and Windows junctions, including paths that no longer
// exist.
func samePath(a, b string) bool {
	canonical := func(path string) string {
		if resolved, err := util.ResolveSymlinksBestEffort(path); err == nil {
			return resolved
		}
		return filepath.Clean(path)
	}
	return canonical(a) == canonical(b)
}

// moveAside renames path to a sibling instead of deleting it: an orphaned tree
// can still hold files an agent wrote. Its .git file still points at a
// registration another checkout may now own, so it is renamed too, and git
// run in the moved tree cannot touch that checkout.
func moveAside(path string) (string, error) {
	dest := fmt.Sprintf("%s.orphaned-%d", path, time.Now().UnixNano())
	if err := os.Rename(path, dest); err != nil {
		return "", err
	}
	if err := os.Rename(filepath.Join(dest, ".git"), filepath.Join(dest, ".git.orphaned")); err != nil {
		return "", fmt.Errorf("moved to %s but could not disable its .git file: %w", dest, err)
	}
	return dest, nil
}

func runWorktreeAddContext(ctx context.Context, gitRoot, worktreePath, branchName, baseRef string, noCheckout bool) error {
	args := []string{"-C", gitRoot, "worktree", "add"}
	if noCheckout {
		args = append(args, "--no-checkout")
	}
	args = append(args, "-b", branchName, worktreePath, baseRef)
	if out, err := runGitCombinedOutputContext(ctx, args...); err != nil {
		return fmt.Errorf("git worktree add: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

// isBranchCollisionError returns true if err is specifically about a branch
// name already existing. Git's other "already exists" messages (notably path
// collisions from `git worktree add`) must NOT be treated as branch
// collisions, or the retry-with-timestamp logic will leak branches while
// still failing on the original path collision.
func isBranchCollisionError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	// Git's message is "fatal: a branch named 'X' already exists".
	return strings.Contains(msg, "a branch named")
}

// isGitWorktree checks if a path is an existing git worktree.
// Worktrees have a .git *file* (not directory) that points to the main repo.
func isGitWorktree(path string) bool {
	info, err := os.Stat(filepath.Join(path, ".git"))
	return err == nil && !info.IsDir()
}

// updateExistingCheckoutContext handles a checkout CreateWorktree finds already
// in place. Re-running checkout must never silently lose work (MUL-7284), and
// a reused workdir reaches here within one task (a repeated checkout), in a
// follow-up turn, and from a fresh session that has no memory of the directory.
// So unless fresh is set, a checkout keepReason claims is left exactly as it
// is. Only one with nothing to lose — or any, when fresh is set — is moved to a
// new branch from baseRef. The caller fetches beforehand, so a kept checkout
// still has current remote refs.
func updateExistingCheckoutContext(ctx context.Context, barePath, path, branchName, baseRef string, fresh bool, sparsePaths []string, isolated bool) (*WorktreeResult, error) {
	if !fresh {
		state, err := inspectCheckoutContext(ctx, path)
		if err != nil {
			return nil, err
		}
		if state.Kept = keepReason(state, branchName); state.Kept != "" {
			if activeSparse, sparseErr := readSparseCheckoutPathsContext(ctx, path); sparseErr == nil {
				state.SparsePaths = activeSparse
			}
			return state, nil
		}
	}
	if err := worktreemat.UnlinkRecordedLinks(ctx, path, barePath+".shared"); err != nil {
		return nil, fmt.Errorf("unlink previous worktree dependencies: %w", err)
	}
	if isolated {
		barePath = ""
	} // sparse checkout modifies only the private clone
	actualBranch, err := updateExistingWorktreeContext(ctx, barePath, path, branchName, baseRef, sparsePaths)
	if err != nil {
		return nil, err
	}
	return &WorktreeResult{Path: path, BranchName: actualBranch, SparsePaths: sparsePaths}, nil
}

// keepReason says why an existing checkout must be left as it is, or returns
// "" when moving it to a new branch loses nothing. It is kept when it is
// already on this task's branch — the checkout was already done — or when it
// holds uncommitted changes, untracked files, or unpushed commits.
func keepReason(state *WorktreeResult, branchName string) string {
	switch {
	case isTaskBranch(state.BranchName, branchName):
		return KeptTaskBranch
	case state.UncommittedFiles > 0 || state.UnpushedCommits > 0:
		return KeptLocalWork
	default:
		return ""
	}
}

// inspectCheckoutContext describes what an existing checkout holds: its branch
// (empty on a detached HEAD), the paths `git status` reports, untracked files
// included, and the commits on HEAD that no remote-tracking ref reaches.
func inspectCheckoutContext(ctx context.Context, path string) (*WorktreeResult, error) {
	result := &WorktreeResult{Path: path}
	// symbolic-ref fails on a detached HEAD, which leaves BranchName empty.
	if out, err := runGitOutputContext(ctx, "-C", path, "symbolic-ref", "--quiet", "HEAD"); err == nil {
		result.BranchName = strings.TrimPrefix(strings.TrimSpace(string(out)), "refs/heads/")
	}
	// Untracked files are counted one by one because `git clean -fd` would
	// delete each of them. Ignored files are not: nothing here deletes them.
	out, err := runGitOutputContext(ctx, "-C", path, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return nil, fmt.Errorf("inspect existing checkout %s: git status: %w", path, err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if line != "" {
			result.UncommittedFiles++
		}
	}
	if result.UnpushedCommits, err = countUnpushedCommitsContext(ctx, path, "HEAD"); err != nil {
		return nil, fmt.Errorf("inspect existing checkout %s: %w", path, err)
	}
	return result, nil
}

// countUnpushedCommitsContext counts the commits reachable from ref that no
// remote-tracking ref reaches: work whose only copy is this repository.
func countUnpushedCommitsContext(ctx context.Context, repoPath, ref string) (int, error) {
	out, err := runGitOutputContext(ctx, "-C", repoPath, "rev-list", "--count", ref, "--not", "--remotes")
	if err != nil {
		return 0, fmt.Errorf("count unpushed commits on %s: %w", ref, err)
	}
	count, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return 0, fmt.Errorf("count unpushed commits on %s: %w", ref, err)
	}
	return count, nil
}

// isTaskBranch reports whether branch is the one CreateWorktree gives the task
// that owns branchName: that name itself, or the timestamp-suffixed name a
// branch collision retry picks (see updateExistingWorktreeContext).
func isTaskBranch(branch, branchName string) bool {
	if branch == branchName {
		return true
	}
	suffix, ok := strings.CutPrefix(branch, branchName+"-")
	if !ok || suffix == "" {
		return false
	}
	for _, r := range suffix {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func updateExistingWorktreeContext(ctx context.Context, barePath, worktreePath, branchName, baseRef string, sparsePaths []string) (string, error) {
	// Discard any leftover uncommitted changes from the previous task.
	if out, err := runGitCombinedOutputContext(ctx, "-C", worktreePath, "reset", "--hard"); err != nil {
		return "", fmt.Errorf("git reset --hard: %s: %w", strings.TrimSpace(string(out)), err)
	}

	// Clean untracked files (e.g. build artifacts from previous task).
	if out, err := runGitCombinedOutputContext(ctx, "-C", worktreePath, "clean", "-fd"); err != nil {
		return "", fmt.Errorf("git clean -fd: %s: %w", strings.TrimSpace(string(out)), err)
	}

	// Reconcile sparse checkout state:
	// - When targeting sparse checkout, enable/set the cone BEFORE switching
	//   branches so `checkout -b` never materializes excluded directories.
	// - When targeting a full checkout on a previously sparse worktree, switch
	//   branches first while sparse and then disable sparse checkout once so the
	//   target commit's full tree is materialized only once.
	disableSparseAfterCheckout := false
	if len(sparsePaths) > 0 {
		if barePath != "" {
			if err := enableWorktreeConfigContext(ctx, barePath); err != nil {
				return "", fmt.Errorf("enable worktree config for sparse checkout: %w", err)
			}
		}
		if err := sparseCheckoutApplier(ctx, worktreePath, sparsePaths); err != nil {
			return "", err
		}
	} else {
		wasSparse, err := isSparseCheckoutEnabledContext(ctx, worktreePath)
		if err != nil {
			return "", err
		}
		disableSparseAfterCheckout = wasSparse
	}

	// Create a new branch from the resolved default-branch ref and switch to
	// it. baseRef is a ref path returned by getRemoteDefaultBranch — usually
	// "refs/remotes/origin/<branch>" but may be "refs/heads/<branch>" on a
	// legacy/migration-pending cache. Either form is valid as a checkout
	// startpoint.
	actualBranch, err := checkoutNewBranchContext(ctx, worktreePath, branchName, baseRef)
	if err != nil {
		return "", err
	}
	if disableSparseAfterCheckout {
		if err := disableSparseCheckoutContext(ctx, worktreePath); err != nil {
			return "", err
		}
	}
	return actualBranch, nil
}

// getRemoteDefaultBranch returns a ref path (e.g. "refs/remotes/origin/main")
// that points at the remote's default branch in a bare cache. The return value
// is usable directly as a `git worktree add` / `git checkout -b` startpoint.
//
// Resolution order:
//  1. refs/remotes/origin/HEAD (verified; set by `git remote set-head origin --auto`)
//  2. refs/remotes/origin/main, refs/remotes/origin/master (common defaults)
//  3. The bare repo's own HEAD mapped into refs/remotes/origin/<same name> —
//     `git clone --bare` sets HEAD to the remote's default, so this is a
//     reliable hint for custom default branches (trunk, develop, …) when
//     `git remote set-head --auto` failed to populate refs/remotes/origin/HEAD.
//  4. Scan refs/remotes/origin/* — returns a result ONLY when exactly one
//     non-HEAD ref exists. Multiple refs cannot be disambiguated from refname
//     order alone (git for-each-ref sorts alphabetically), so we refuse to
//     guess; returning a wrong default would silently base new agent work on
//     an arbitrary feature branch.
//  5. Legacy last-resort: the bare repo's own HEAD as a plain refs/heads/*
//     ref, for caches that haven't populated refs/remotes/origin/* at all
//     yet (e.g. a migration-pending cache whose backfill fetch failed).
//     Gated on refs/remotes/origin/* being completely empty so we don't fall
//     back to a stale snapshot when the cache has real remote-tracking refs
//     but we just can't pick between them.
//
// Returns "" only when none of the above resolve — which the caller treats
// as a hard error with a clear "cache has no usable refs" message.
func getRemoteDefaultBranch(barePath string) string {
	return getRemoteDefaultBranchContext(context.Background(), barePath)
}

func getRemoteDefaultBranchContext(ctx context.Context, barePath string) string {
	// 1) Primary: refs/remotes/origin/HEAD set by `git remote set-head
	//    origin --auto` during ensureRemoteTrackingLayout. Verify the
	//    target actually exists — a partial set-head or a manually-broken
	//    repo can leave a symref pointing at a deleted ref, and returning
	//    it here would later fail in `git worktree add` with a confusing
	//    "invalid reference" error.
	if out, err := runGitOutputContext(ctx, "-C", barePath, "symbolic-ref", "refs/remotes/origin/HEAD"); err == nil {
		ref := strings.TrimSpace(string(out))
		if ref != "" {
			if err := runGitContext(ctx, "-C", barePath, "rev-parse", "--verify", ref); err == nil {
				return ref
			}
		}
	}
	// 2) Common default branch names under the origin namespace.
	for _, candidate := range []string{"refs/remotes/origin/main", "refs/remotes/origin/master"} {
		if err := runGitContext(ctx, "-C", barePath, "rev-parse", "--verify", candidate); err == nil {
			return candidate
		}
	}
	// 3) Use the bare repo's own HEAD as a hint. `git clone --bare` sets HEAD
	//    to the remote's default branch, so this reliably identifies custom
	//    default branch names (trunk, develop, ...) when set-head --auto
	//    didn't populate refs/remotes/origin/HEAD. We only return when the
	//    matching origin/<name> exists, so we still pick up up-to-date code
	//    rather than a stale local head.
	bareRef := bareHeadBranchContext(ctx, barePath)
	if bareRef != "" {
		originRef := "refs/remotes/origin/" + strings.TrimPrefix(bareRef, "refs/heads/")
		if err := runGitContext(ctx, "-C", barePath, "rev-parse", "--verify", originRef); err == nil {
			return originRef
		}
	}
	// 4) Scan refs/remotes/origin/* — return a result ONLY when there's
	//    exactly one non-HEAD candidate. Multiple candidates cannot be
	//    disambiguated from refname order alone; returning the alphabetically-
	//    first entry would silently base new agent work on a feature branch
	//    instead of the real default. Count entries here so step 5 can tell
	//    "legacy empty" apart from "ambiguous".
	originCount := 0
	var singleton string
	if out, err := runGitOutputContext(ctx, "-C", barePath, "for-each-ref", "--format=%(refname)", "refs/remotes/origin/"); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || line == "refs/remotes/origin/HEAD" {
				continue
			}
			originCount++
			if singleton == "" {
				singleton = line
			}
		}
		if originCount == 1 {
			return singleton
		}
	}
	// 5) Last-resort fallback: legacy / migration-pending caches still have
	//    refs/heads/* and a bare HEAD from the mirror-style layout. Gate this
	//    on refs/remotes/origin/* being completely empty — if origin/* has
	//    multiple refs but none match bare HEAD, the cache is in an
	//    ambiguous state and returning the local head would mask the
	//    problem with a stale snapshot. Let the caller fail loudly instead.
	if originCount == 0 && bareRef != "" {
		return bareRef
	}
	return ""
}

// bareHeadBranch returns the bare repo's local HEAD ref (e.g.
// "refs/heads/main") if HEAD is a symbolic ref to an existing branch.
// Returns "" if HEAD is detached, missing, or points at a non-existent ref.
//
// Only used by getRemoteDefaultBranch as a last-resort fallback for caches
// that haven't successfully populated refs/remotes/origin/* yet. Healthy
// modern caches should never reach this path because origin/* resolution
// succeeds first.
func bareHeadBranch(barePath string) string {
	return bareHeadBranchContext(context.Background(), barePath)
}

func bareHeadBranchContext(ctx context.Context, barePath string) string {
	out, err := runGitOutputContext(ctx, "-C", barePath, "symbolic-ref", "HEAD")
	if err != nil {
		return ""
	}
	ref := strings.TrimSpace(string(out))
	if ref == "" {
		return ""
	}
	if err := runGitContext(ctx, "-C", barePath, "rev-parse", "--verify", ref); err != nil {
		return ""
	}
	return ref
}

// multicaHookMarker is a sentinel comment embedded in every prepare-commit-msg
// hook installed by the daemon. removeCoAuthoredByHookContext uses it to recognize
// hooks it owns so it never deletes a hook installed by the user or another
// tool. Do not change without bumping the recognition logic.
const multicaHookMarker = "# multica:prepare-commit-msg:co-authored-by"

// daemonInstalledHookSignatures lists substrings that identify a
// prepare-commit-msg hook as one the daemon installed. removeCoAuthoredByHookContext
// treats a hook as Multica-owned if its content contains ANY of these
// substrings. The list deliberately includes the legacy comment that the
// daemon used before multicaHookMarker existed, so disabling the toggle on
// existing installations still cleans up old hooks seeded by previous daemon
// versions. Add to this list — never remove from it — so future tweaks to
// prepareCommitMsgHook keep recognizing every previously-shipped variant.
var daemonInstalledHookSignatures = []string{
	multicaHookMarker,
	"# Installed by the Multica daemon.",
}

// coAuthoredByStateFile records the workspace's current Co-authored-by setting
// for hooks that are already on disk. It lives beside the workspace's bare
// caches (`<root>/<workspace-id>/`) and is rewritten every time the daemon
// learns the setting, so a checkout made before the toggle was flipped still
// commits under the current value. Without it the decision would be frozen
// into the hook file at checkout time (MUL-6921).
const (
	coAuthoredByStateFile     = ".multica_co_authored_by"
	githubEnabledStateFile    = ".multica_github_enabled"
	coAuthoredByStateEnabled  = "1"
	coAuthoredByStateDisabled = "0"
)

// CoAuthoredByStatePath returns the file the prepare-commit-msg hook consults
// at commit time for a workspace's non-managed Co-authored-by toggle. Empty
// when the workspace is unknown, which installs a hook with no gate — the
// pre-MUL-6921 behavior.
func (c *Cache) CoAuthoredByStatePath(workspaceID string) string {
	if workspaceID == "" {
		return ""
	}
	return filepath.Join(c.root, workspaceID, coAuthoredByStateFile)
}

// GitHubEnabledStatePath returns the file the prepare-commit-msg hook consults
// for the workspace's master `github_enabled` pause switch. When it holds "0",
// all Multica Co-authored-by trailers (both Managed Bot triggerer attribution
// and non-managed `multica-agent`) are suppressed.
func (c *Cache) GitHubEnabledStatePath(workspaceID string) string {
	if workspaceID == "" {
		return ""
	}
	return filepath.Join(c.root, workspaceID, githubEnabledStateFile)
}

func writeAtomicStateFile(path, tmpPattern string, enabled bool) error {
	if path == "" {
		return nil
	}
	value := coAuthoredByStateDisabled
	if enabled {
		value = coAuthoredByStateEnabled
	}
	if current, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(current)) == value {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create workspace cache dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, tmpPattern)
	if err != nil {
		return fmt.Errorf("create state temp file: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.WriteString(value + "\n"); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return fmt.Errorf("write state file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("write state file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("publish state file: %w", err)
	}
	return nil
}

func readAtomicStateFile(path string) (enabled, ok bool) {
	if path == "" {
		return false, false
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		return false, false
	}
	switch strings.TrimSpace(string(contents)) {
	case coAuthoredByStateEnabled:
		return true, true
	case coAuthoredByStateDisabled:
		return false, true
	default:
		return false, false
	}
}

// WriteGitHubEnabledState atomically publishes the workspace's master
// `github_enabled` switch for prepare-commit-msg hooks. Pausing ("0") takes
// precedence over per-worktree Managed Bot triggerer trailers so paused
// workspaces never write personal emails into subsequent commits (MUL-11664).
func (c *Cache) WriteGitHubEnabledState(workspaceID string, enabled bool) error {
	return writeAtomicStateFile(c.GitHubEnabledStatePath(workspaceID), githubEnabledStateFile+".*", enabled)
}

// WriteCoAuthoredByState publishes the workspace's current setting to every
// prepare-commit-msg hook the daemon has installed for it, including hooks in
// checkouts this call knows nothing about. The daemon calls it whenever it
// refreshes workspace settings, which is what makes the toggle apply without
// waiting for the repo to be checked out again.
//
// The write is atomic (temp file + rename) so a hook running concurrently
// reads either the old value or the new one, never a half-written file.
func (c *Cache) WriteCoAuthoredByState(workspaceID string, enabled bool) error {
	return writeAtomicStateFile(c.CoAuthoredByStatePath(workspaceID), coAuthoredByStateFile+".*", enabled)
}

// writeCoAuthoredByStateIfMissing atomically creates the state file only when
// absent (via temp file + os.Link) so a Managed Bot checkout installing the
// hook on a workspace with non-managed Co-authored-by disabled never lets a
// sibling host worktree fall back to the missing-state "enabled" default, while
// never overwriting a state already published by the daemon.
func (c *Cache) writeCoAuthoredByStateIfMissing(workspaceID string, enabled bool) error {
	path := c.CoAuthoredByStatePath(workspaceID)
	if path == "" {
		return nil
	}
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	value := coAuthoredByStateDisabled
	if enabled {
		value = coAuthoredByStateEnabled
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create workspace cache dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, coAuthoredByStateFile+".*")
	if err != nil {
		return fmt.Errorf("create co-authored-by state temp file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.WriteString(value + "\n"); err != nil {
		tmp.Close()
		return fmt.Errorf("write co-authored-by state: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write co-authored-by state: %w", err)
	}
	if err := os.Link(tmpName, path); err != nil && !os.IsExist(err) {
		return fmt.Errorf("seed co-authored-by state: %w", err)
	}
	return nil
}

// applyCoAuthoredBySettingContext reconciles this checkout's hook file with the
// workspace setting and any active Managed Bot triggerer trailer.
//
// In Managed Bot mode (MUL-11664), the human triggerer's Co-authored-by trailer
// is governed by the user's personal Git identity rather than the workspace's
// non-managed `multica-agent` toggle. Keep the hook installed whenever either
// non-managed Co-authored-by is enabled OR this checkout (or a live sibling
// linked worktree sharing barePath) has an active Managed Bot triggerer trailer.
//
// It deliberately does NOT overwrite a daemon-published state file.
// params.CoAuthoredByEnabled is a snapshot captured before fetch and lock
// waits; the daemon is the only authoritative publisher, and this reads what
// the daemon published, falling back to the snapshot only when nothing has
// been published yet.
func (c *Cache) applyCoAuthoredBySettingContext(ctx context.Context, barePath, worktreePath string, params WorktreeParams) {
	githubEnabled := !params.GitHubPaused
	if publishedGH, ok := c.readGitHubEnabledState(params.WorkspaceID); ok {
		githubEnabled = publishedGH
	}
	if !githubEnabled {
		if err := removeCoAuthoredByHookContext(ctx, worktreePath); err != nil {
			c.logger.Warn("repo checkout: remove co-authored-by hook failed (non-fatal)", "error", err)
		}
		return
	}

	nonManagedEnabled := params.CoAuthoredByEnabled
	published, hasPublished := c.readCoAuthoredByState(params.WorkspaceID)
	if hasPublished {
		nonManagedEnabled = published
	}
	needsManagedHook := hasActiveManagedCommitTrailer(params.GitIdentity)
	if !needsManagedHook && !params.IsolatedGitMetadata {
		needsManagedHook = bareHasManagedCommitTrailer(barePath)
	}
	if nonManagedEnabled || needsManagedHook {
		if !nonManagedEnabled && !hasPublished {
			if err := c.writeCoAuthoredByStateIfMissing(params.WorkspaceID, false); err != nil {
				c.logger.Warn("repo checkout: seed co-authored-by state failed (non-fatal)", "error", err)
			}
		}
		if err := installCoAuthoredByHookContext(
			ctx,
			worktreePath,
			c.CoAuthoredByStatePath(params.WorkspaceID),
			c.GitHubEnabledStatePath(params.WorkspaceID),
		); err != nil {
			c.logger.Warn("repo checkout: install co-authored-by hook failed (non-fatal)", "error", err)
		}
		return
	}
	if err := removeCoAuthoredByHookContext(ctx, worktreePath); err != nil {
		c.logger.Warn("repo checkout: remove co-authored-by hook failed (non-fatal)", "error", err)
	}
}

// readCoAuthoredByState reports the setting the daemon last published for a
// workspace. ok is false when nothing has been published — the caller decides
// what "unknown" means for it.
func (c *Cache) readCoAuthoredByState(workspaceID string) (enabled, ok bool) {
	return readAtomicStateFile(c.CoAuthoredByStatePath(workspaceID))
}

func (c *Cache) readGitHubEnabledState(workspaceID string) (enabled, ok bool) {
	return readAtomicStateFile(c.GitHubEnabledStatePath(workspaceID))
}

func (c *Cache) isWorkspaceGitHubPaused(workspaceID string) bool {
	enabled, ok := c.readGitHubEnabledState(workspaceID)
	return ok && !enabled
}

// ReconcileCoAuthoredByHooks brings the hooks in a workspace's bare caches in
// line with enabled, without waiting for those repos to be checked out again.
//
// This is the migration path for hooks installed by earlier daemon versions:
// they predate the state file and read nothing at commit time, so publishing a
// new value cannot reach them. Enabled rewrites them to the current gated
// script (a later toggle-off then applies at commit time); disabled deletes
// them. Hooks the daemon does not own are never touched.
//
// Only bare caches are enumerable here — the cache root is all this type
// knows. Isolated checkouts keep their hook inside a task workdir; the daemon
// finds those and reconciles them one at a time through
// ReconcileCoAuthoredByHookInCheckout.
func (c *Cache) ReconcileCoAuthoredByHooks(workspaceID string, enabled bool) error {
	if workspaceID == "" {
		return nil
	}
	wsDir := filepath.Join(c.root, workspaceID)
	entries, err := os.ReadDir(wsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read workspace cache dir: %w", err)
	}

	paused := c.isWorkspaceGitHubPaused(workspaceID)
	var firstErr error
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		barePath := filepath.Join(wsDir, entry.Name())
		if !isBareRepo(barePath) {
			continue
		}
		preserveForManaged := !paused && bareHasManagedCommitTrailer(barePath)
		if err := c.reconcileHookAt(filepath.Join(barePath, "hooks"), workspaceID, !paused && enabled, preserveForManaged); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ReconcileCoAuthoredByHookInCheckout applies the workspace setting to a single
// checkout that owns its git metadata — an isolated checkout, whose .git lives
// in the task workdir instead of the shared bare cache and is therefore
// invisible to ReconcileCoAuthoredByHooks. The daemon knows where those
// workdirs are and calls this for each one it finds.
//
// A linked worktree has a .git FILE pointing at the bare cache; it is skipped
// here because its hook is reconciled through the bare cache instead.
func (c *Cache) ReconcileCoAuthoredByHookInCheckout(checkoutPath, workspaceID string, enabled bool) error {
	if checkoutPath == "" || workspaceID == "" {
		return nil
	}
	gitDir := filepath.Join(checkoutPath, ".git")
	info, err := os.Stat(gitDir)
	if err != nil || !info.IsDir() {
		return nil
	}
	paused := c.isWorkspaceGitHubPaused(workspaceID)
	preserveForManaged := !paused && gitDirHasManagedCommitTrailer(gitDir)
	return c.reconcileHookAt(filepath.Join(gitDir, "hooks"), workspaceID, !paused && enabled, preserveForManaged)
}

// writeDaemonManagedHook installs or updates the daemon-owned
// prepare-commit-msg hook inside hooksDir, sharing the ownership guard across
// both checkout installation and workspace reconciliation so user or
// third-party hooks are never overwritten (MUL-11664).
func writeDaemonManagedHook(hooksDir, want string) error {
	hookPath := filepath.Join(hooksDir, "prepare-commit-msg")
	current, err := os.ReadFile(hookPath)
	switch {
	case err == nil && !isDaemonInstalledHook(current):
		return nil // user or third-party hook: never overwrite
	case err != nil && !os.IsNotExist(err):
		return fmt.Errorf("read prepare-commit-msg hook: %w", err)
	case err == nil && string(current) == want:
		return nil
	}
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		return fmt.Errorf("create hooks dir: %w", err)
	}
	if err := writeHookFile(hookPath, want); err != nil {
		return fmt.Errorf("write prepare-commit-msg hook: %w", err)
	}
	return nil
}

// reconcileHookAt applies the workspace setting to one hooks directory. It
// leaves a hook the daemon did not install alone, and preserves (upgrading in
// place when needed) daemon-installed hooks whenever preserveForManaged is true
// so Managed Bot triggerer trailers stay independent of the workspace's
// non-managed multica-agent toggle while still respecting GitHub pause.
func (c *Cache) reconcileHookAt(hooksDir, workspaceID string, enabled, preserveForManaged bool) error {
	hookPath := filepath.Join(hooksDir, "prepare-commit-msg")
	if !enabled && !preserveForManaged {
		current, err := os.ReadFile(hookPath)
		switch {
		case err == nil && !isDaemonInstalledHook(current):
			return nil // user or third-party hook: not ours to remove
		case os.IsNotExist(err):
			return nil
		case err != nil:
			return fmt.Errorf("read prepare-commit-msg hook: %w", err)
		}
		if err := os.Remove(hookPath); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove prepare-commit-msg hook: %w", err)
		}
		return nil
	}

	want := prepareCommitMsgHook(c.CoAuthoredByStatePath(workspaceID), c.GitHubEnabledStatePath(workspaceID))
	return writeDaemonManagedHook(hooksDir, want)
}

// prepareCommitMsgHook builds the prepare-commit-msg hook script that appends
// a Co-authored-by trailer to agent commits:
//   - Master GitHub pause switch (githubStatePath): "0" exits immediately,
//     suppressing BOTH Managed Bot triggerer attribution and non-managed
//     `multica-agent` trailers.
//   - Managed Bot worktrees (<gitDir>/multica-commit-trailer exists): uses the
//     human triggerer's personal Git identity trailer (or omits it cleanly for
//     "__NONE__"), independent of the workspace's non-managed toggle.
//   - Non-managed / host worktrees: checks statePath on every commit ("0"
//     means off) and appends `Co-authored-by: multica-agent <github@multica.ai>`
//     when enabled.
//
// Missing or unreadable state files default to active so legacy checkouts
// predating state files keep their prior behavior.
func prepareCommitMsgHook(statePath, githubStatePath string) string {
	var pauseGate string
	if githubStatePath != "" {
		pauseGate = fmt.Sprintf(`# Master GitHub pause switch, refreshed by the daemon. "0" pauses all
# Multica Co-authored-by trailers (both Managed Bot and non-managed).
GITHUB_STATE_FILE=%s
if [ -f "$GITHUB_STATE_FILE" ]; then
  case "$(cat "$GITHUB_STATE_FILE" 2>/dev/null)" in
    0) exit 0 ;;
  esac
fi

`, shellSingleQuoted(filepath.ToSlash(githubStatePath)))
	}
	var nonManagedGate string
	if statePath != "" {
		nonManagedGate = fmt.Sprintf(`  # Current workspace setting for non-managed repos, refreshed by the daemon.
  # "0" means the multica-agent Co-authored-by toggle is off — leave the message alone.
  STATE_FILE=%s
  if [ -f "$STATE_FILE" ]; then
    case "$(cat "$STATE_FILE" 2>/dev/null)" in
      0) exit 0 ;;
    esac
  fi
`, shellSingleQuoted(filepath.ToSlash(statePath)))
	}
	return `#!/bin/sh
# multica:prepare-commit-msg:co-authored-by
# Multica: add Co-authored-by trailer for the Multica Agent.
# Installed by the Multica daemon. Do not edit — it will be overwritten.

COMMIT_MSG_FILE="$1"
COMMIT_SOURCE="$2"

# Skip merge and squash commits.
case "$COMMIT_SOURCE" in
  merge|squash) exit 0 ;;
esac

` + pauseGate + `# Per-worktree trailer override (Managed Bot mode, MUL-10855 / MUL-11664):
# The agent is already the commit author, so the trailer attributes the human
# triggerer (or "__NONE__" when omitted for unlinked users / unattended runs)
# independently of the workspace's non-managed multica-agent toggle.
WORKTREE_GIT_DIR="$(git rev-parse --git-dir 2>/dev/null)"
if [ -n "$WORKTREE_GIT_DIR" ] && [ -f "$WORKTREE_GIT_DIR/multica-commit-trailer" ]; then
  CUSTOM_TRAILER="$(head -n 1 "$WORKTREE_GIT_DIR/multica-commit-trailer" 2>/dev/null)"
  case "$CUSTOM_TRAILER" in
    ""|__NONE__) exit 0 ;;
    *) TRAILER="$CUSTOM_TRAILER" ;;
  esac
else
` + nonManagedGate + `  TRAILER="Co-authored-by: multica-agent <github@multica.ai>"
fi

# Don't add if already present.
if grep -qF "$TRAILER" "$COMMIT_MSG_FILE"; then
  exit 0
fi

# Use git interpret-trailers for proper formatting.
git interpret-trailers --in-place --trailer "$TRAILER" "$COMMIT_MSG_FILE"
`
}

// shellSingleQuoted renders s as a POSIX shell single-quoted literal so a path
// with spaces or shell metacharacters survives being embedded in the hook.
func shellSingleQuoted(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func installCoAuthoredByHookContext(ctx context.Context, worktreePath, statePath, githubStatePath string) error {
	out, err := runGitOutputContext(ctx, "-C", worktreePath, "rev-parse", "--git-common-dir")
	if err != nil {
		return fmt.Errorf("resolve git common dir: %w", err)
	}
	commonDir := strings.TrimSpace(string(out))
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(worktreePath, commonDir)
	}

	hooksDir := filepath.Join(commonDir, "hooks")
	return writeDaemonManagedHook(hooksDir, prepareCommitMsgHook(statePath, githubStatePath))
}

// writeHookFile publishes a hook script by rename. A plain truncate-and-write
// would be visible to a commit running at that moment as a half-written
// script, and this path rewrites hooks in repos with checkouts live on them.
func writeHookFile(hookPath, contents string) error {
	dir := filepath.Dir(hookPath)
	tmp, err := os.CreateTemp(dir, ".multica-hook-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.WriteString(contents); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, 0o755); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, hookPath); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

// isDaemonInstalledHook reports whether a prepare-commit-msg hook on disk was
// installed by the Multica daemon (current or any previously released
// version). It returns false for hooks that don't carry any known daemon
// signature, so a user-installed hook at the same path is left alone.
func isDaemonInstalledHook(contents []byte) bool {
	body := string(contents)
	for _, sig := range daemonInstalledHookSignatures {
		if strings.Contains(body, sig) {
			return true
		}
	}
	return false
}

func removeCoAuthoredByHookContext(ctx context.Context, worktreePath string) error {
	out, err := runGitOutputContext(ctx, "-C", worktreePath, "rev-parse", "--git-common-dir")
	if err != nil {
		return fmt.Errorf("resolve git common dir: %w", err)
	}
	commonDir := strings.TrimSpace(string(out))
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(worktreePath, commonDir)
	}

	hookPath := filepath.Join(commonDir, "hooks", "prepare-commit-msg")
	contents, err := os.ReadFile(hookPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read prepare-commit-msg hook: %w", err)
	}
	if !isDaemonInstalledHook(contents) {
		// Unrelated hook (user or third-party): leave it alone.
		return nil
	}
	if err := os.Remove(hookPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove prepare-commit-msg hook: %w", err)
	}
	return nil
}

func excludeFromGitContext(ctx context.Context, worktreePath, pattern string) error {
	out, err := runGitOutputContext(ctx, "-C", worktreePath, "rev-parse", "--git-dir")
	if err != nil {
		return fmt.Errorf("resolve git dir: %w", err)
	}

	gitDir := strings.TrimSpace(string(out))
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(worktreePath, gitDir)
	}

	excludePath := filepath.Join(gitDir, "info", "exclude")

	if err := os.MkdirAll(filepath.Dir(excludePath), 0o755); err != nil {
		return fmt.Errorf("create info dir: %w", err)
	}

	existing, _ := os.ReadFile(excludePath)
	if strings.Contains(string(existing), pattern) {
		return nil
	}

	f, err := os.OpenFile(excludePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("open exclude file: %w", err)
	}
	defer f.Close()

	if _, err := fmt.Fprintf(f, "\n%s\n", pattern); err != nil {
		return fmt.Errorf("write exclude pattern: %w", err)
	}
	return nil
}

// repoNameFromURL extracts a short directory name from a git remote URL.
// e.g. "https://github.com/org/my-repo.git" → "my-repo"
func repoNameFromURL(url string) string {
	url = strings.TrimRight(url, "/")
	url = strings.TrimSuffix(url, ".git")

	if i := strings.LastIndex(url, "/"); i >= 0 {
		url = url[i+1:]
	}
	if i := strings.LastIndex(url, ":"); i >= 0 {
		url = url[i+1:]
		if j := strings.LastIndex(url, "/"); j >= 0 {
			url = url[j+1:]
		}
	}

	name := strings.TrimSpace(url)
	if name == "" {
		return "repo"
	}
	return name
}

var nonAlphanumeric = regexp.MustCompile(`[^a-z0-9]+`)

// sanitizeName produces a git-branch-safe name from a human-readable string.
func sanitizeName(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = nonAlphanumeric.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > 30 {
		s = s[:30]
		s = strings.TrimRight(s, "-")
	}
	if s == "" {
		s = "agent"
	}
	return s
}

// taskKeyLen mirrors execenv.taskKeyLen — see that constant for why the
// segment is short: a branch name becomes a path under .git/refs/heads/ inside
// the task checkout, and Windows enforces MAX_PATH there.
const taskKeyLen = 12

// taskKey returns the git-safe branch segment identifying a task: the LAST
// taskKeyLen hex chars of the id. Mirrors execenv.taskKey — a UUIDv7's LEADING
// 8 hex chars are timestamp bits that only advance every ~65.5s, so taking the
// front gave two concurrently created tasks the same branch name (#7326). The
// tail is random.
func taskKey(uuid string) string {
	s := strings.ReplaceAll(uuid, "-", "")
	if len(s) > taskKeyLen {
		return s[len(s)-taskKeyLen:]
	}
	return s
}
