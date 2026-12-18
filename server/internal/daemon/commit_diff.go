package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/pkg/redact"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

const commitDiffTool = "multica_commit_diff"
const commitDiffMaxFiles = 50
const commitDiffMaxBytes = 256 << 10
const commitDiffMaxRepos = 8

type commitRepo struct {
	childRoot, marker              os.FileInfo
	problem                        string
	startBranch                    string
	branchChanged                  bool
	root, base, head, leftoverRef  string
	snapshotDir, baseTree, objects string
	scope                          string
}

// commitDiffRecorder observes only configured directories and authenticated
// checkout results. It never discovers repositories from prompts or tool text.
type commitDiffRecorder struct {
	mount      *diffMount
	scanFailed bool
	inPlace    bool

	mu                  sync.Mutex
	repos               map[string]commitRepo
	registeredRepos     map[string]struct{}
	registryPath        string
	workDir             string
	repositoriesOmitted bool
}

func newCommitDiffRecorder() *commitDiffRecorder {
	return &commitDiffRecorder{
		repos:           make(map[string]commitRepo),
		registeredRepos: make(map[string]struct{}),
	}
}

// restoreCheckouts retains checkout locations across environment reuse, but
// captures a fresh HEAD for each run rather than carrying the previous baseline.
func (r *commitDiffRecorder) restoreCheckouts(rootDir, workDir string) {
	if rootDir == "" || workDir == "" {
		return
	}
	canonical, err := filepath.EvalSymlinks(workDir)
	if err != nil {
		return
	}
	r.workDir = canonical
	r.registryPath = filepath.Join(rootDir, "commit-repositories.json")
	data, err := os.ReadFile(r.registryPath)
	if err != nil {
		return
	}
	var paths []string
	if json.Unmarshal(data, &paths) != nil {
		return
	}
	var restored []string
	for _, relative := range paths {
		if filepath.IsLocal(relative) {
			path := filepath.Join(canonical, relative)
			r.registeredRepos[path] = struct{}{}
			restored = append(restored, path)
		}
	}
	for index, path := range restored {
		r.record(path)
		if len(r.repos) == commitDiffMaxRepos {
			if index+1 < len(restored) {
				r.mu.Lock()
				r.repositoriesOmitted = true
				r.mu.Unlock()
			}
			break
		}
	}
}

func (r *commitDiffRecorder) persistCheckoutsLocked() error {
	if r.registryPath == "" {
		return nil
	}
	paths := make([]string, 0, len(r.registeredRepos))
	for root := range r.registeredRepos {
		relative, err := filepath.Rel(r.workDir, root)
		if err == nil && filepath.IsLocal(relative) {
			paths = append(paths, relative)
		}
	}
	sort.Strings(paths)
	data, err := json.Marshal(paths)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(r.registryPath), ".commit-repositories-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), r.registryPath)
}

func (r *commitDiffRecorder) record(dir string) {
	r.recordBaseline(dir, false)
}

// Replace a restored baseline only after checkout actually recreated or reset
// the directory. A kept checkout may already contain this run's agent work.
func (r *commitDiffRecorder) recordBaseline(dir string, replace bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	root, err, _ := commitGit(ctx, dir, 4096, "rev-parse", "--show-toplevel")
	if err != nil {
		return
	}
	path := strings.TrimSpace(string(root))
	canonicalDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return
	}
	canonicalDir, err = filepath.Abs(canonicalDir)
	if err != nil {
		return
	}
	scope, err := filepath.Rel(path, canonicalDir)
	if err != nil || !filepath.IsLocal(scope) {
		return
	}
	if r.workDir != "" {
		relative, err := filepath.Rel(r.workDir, path)
		if err != nil || !filepath.IsLocal(relative) {
			return
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	previous, exists := r.repos[path]
	if r.repos == nil || (exists && (!replace || previous.childRoot != nil)) {
		return
	}
	if _, registered := r.registeredRepos[path]; !registered {
		r.registeredRepos[path] = struct{}{}
		if err := r.persistCheckoutsLocked(); err != nil {
			slog.Warn("persist commit diff checkout registry failed", "error", err)
		}
	}
	if !exists && len(r.repos) >= commitDiffMaxRepos {
		r.repositoriesOmitted = true
		return
	}
	repo := commitRepo{root: path, scope: filepath.ToSlash(scope)}
	repo.captureStart(ctx, r.inPlace)
	r.repos[path] = repo
	if previous.snapshotDir != "" {
		_ = os.RemoveAll(previous.snapshotDir)
	}
}

func branchRef(ctx context.Context, root, head string) string {
	out, err, _ := commitGit(ctx, root, 4096, "symbolic-ref", "-q", "HEAD")
	if err == nil {
		return strings.TrimSpace(string(out))
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		// Detached checkouts have no branch name. Compare their commit IDs.
		return head
	}
	return ""
}

func (repo *commitRepo) captureStart(ctx context.Context, trackBranch bool) {
	path := repo.root
	head, err, _ := commitGit(ctx, path, 128, "rev-parse", "--verify", "HEAD^{commit}")
	// Keep confirmed repositories even when HEAD cannot supply a baseline.
	if err == nil {
		repo.base = strings.TrimSpace(string(head))
		if trackBranch {
			repo.startBranch = branchRef(ctx, path, repo.base)
		}
	} else if !trackBranch || !unborn(ctx, path) {
		return
	}
	if repo.openSnapshot(ctx) {
		if tree, err := repo.snapshot(ctx, repo.base); err == nil {
			repo.baseTree = tree
		}
	}
}

func (r *commitDiffRecorder) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, repo := range r.repos {
		if repo.snapshotDir != "" {
			_ = os.RemoveAll(repo.snapshotDir)
		}
	}
	r.repos = nil
}

// Snapshots use a disposable index and object database. The repository's
// object database supplies existing objects through an alternate.
func (repo *commitRepo) openSnapshot(ctx context.Context) bool {
	out, err, _ := commitGit(ctx, repo.root, 4096, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return false
	}
	dir, err := os.MkdirTemp("", "multica-run-diff-")
	if err != nil {
		return false
	}
	if err := os.Mkdir(filepath.Join(dir, "objects"), 0700); err != nil {
		_ = os.RemoveAll(dir)
		return false
	}
	repo.objects = strings.TrimSuffix(strings.TrimSuffix(string(out), "\n"), "\r")
	repo.snapshotDir = dir
	return true
}

func (repo commitRepo) snapshotEnv() []string {
	return []string{
		"GIT_INDEX_FILE=" + filepath.Join(repo.snapshotDir, "index"),
		"GIT_OBJECT_DIRECTORY=" + filepath.Join(repo.snapshotDir, "objects"),
		"GIT_ALTERNATE_OBJECT_DIRECTORIES=" + strconv.Quote(repo.objects),
		"GIT_OPTIONAL_LOCKS=0",
	}
}

func (repo commitRepo) snapshot(ctx context.Context, head string) (string, error) {
	env := repo.snapshotEnv()
	read := []string{"read-tree", "--reset", head}
	if head == "" {
		read = []string{"read-tree", "--empty"}
	}
	if _, err, _ := runDiffGit(ctx, repo.root, env, false, 128, read...); err != nil {
		return "", err
	}
	// Capture working copies without running repository clean filters such as
	// Git LFS, which can write to their own caches outside the scratch store.
	keys, err, _ := runDiffGit(ctx, repo.root, env, false, 16<<10, "config", "--null", "--name-only", "--get-regexp", `^filter\..*\.(clean|process|required)$`)
	var exitErr *exec.ExitError
	if err != nil && !(errors.As(err, &exitErr) && exitErr.ExitCode() == 1 && len(keys) == 0) {
		return "", err
	}
	var args []string
	for _, key := range strings.Split(strings.TrimSuffix(string(keys), "\x00"), "\x00") {
		if key == "" {
			continue
		}
		value := ""
		if strings.HasSuffix(key, ".required") {
			value = "false"
		}
		args = append(args, "-c", key+"="+value)
	}
	scope := "."
	if repo.scope != "" && repo.scope != "." {
		scope = ":(top,literal)" + repo.scope
	}
	args = append(args, "add", "-A", "--", scope, ":(exclude,glob)**/.agent_context/**", ":(exclude,glob)**/.multica/**")
	if _, err, _ := runDiffGit(ctx, repo.root, env, false, 128, args...); err != nil {
		return "", err
	}
	out, err, _ := runDiffGit(ctx, repo.root, env, false, 128, "write-tree")
	return strings.TrimSpace(string(out)), err
}

// The checkout may already be gone. Scope the receipt before publishing it.
// A preserved checkout has no scratch baseline, but may still have commits.
func (r *commitDiffRecorder) recordWorktree(w *execenv.LocalWorktree, cwd string, outcome execenv.LocalWorktreeOutcome, finalizeErr error) {
	repo := commitRepo{root: w.GitRoot, base: outcome.BaseCommit, head: outcome.HeadCommit, leftoverRef: outcome.LeftoverRef}
	if finalizeErr != nil {
		repo = commitRepo{root: w.Path, base: w.BaseCommit}
	}
	scope, err := filepath.Rel(w.Path, cwd)
	if err != nil || !filepath.IsLocal(scope) {
		repo.base, repo.leftoverRef = "", ""
	} else {
		repo.scope = filepath.ToSlash(scope)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.repos[repo.root] = repo
}

type commitOutput struct {
	buffer    bytes.Buffer
	limit     int
	truncated bool
	cancel    context.CancelFunc
}

func (b *commitOutput) Write(p []byte) (int, error) {
	n := len(p)
	remaining := b.limit - b.buffer.Len()
	if n > remaining {
		b.buffer.Write(p[:remaining])
		b.truncated = true
		b.cancel()
	} else {
		b.buffer.Write(p)
	}
	return n, nil
}

// Cancel the process when its output exceeds the budget, rather than reading
// an unbounded patch into memory and clipping it afterwards.
func commitGit(parent context.Context, dir string, limit int, args ...string) ([]byte, error, bool) {
	return runDiffGit(parent, dir, nil, true, limit, args...)
}

func runDiffGit(parent context.Context, dir string, env []string, literal bool, limit int, args ...string) ([]byte, error, bool) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	argv := []string{"-C", dir, "-c", "core.quotePath=false", "-c", "diff.noprefix=false", "-c", "diff.mnemonicPrefix=false"}
	if literal {
		argv = append(argv, "--literal-pathspecs")
	}
	if env != nil {
		argv = append(argv, "-c", "core.fsmonitor=false", "-c", "core.splitIndex=false", "-c", "core.untrackedCache=false", "-c", "core.hooksPath="+os.DevNull)
	}
	cmd := exec.CommandContext(ctx, "git", append(argv, args...)...)
	cmd.Env = append(os.Environ(), env...)
	out := &commitOutput{limit: limit, cancel: cancel}
	cmd.Stdout = out
	cmd.Stderr = io.Discard
	err := cmd.Run()
	return out.buffer.Bytes(), err, out.truncated
}

// Git's binary marker is an unprefixed metadata line. Hunk contents always
// have a space, + or - prefix, even when their text mentions "Binary files".
func isBinaryCommitPatch(patch []byte) bool {
	for _, line := range bytes.Split(patch, []byte{'\n'}) {
		if bytes.HasPrefix(line, []byte("Binary files ")) && bytes.HasSuffix(line, []byte(" differ")) {
			return true
		}
	}
	return false
}

const (
	diffCommits  = "commits"
	diffWorktree = "worktree"
	diffDraft    = "draft"
)

func repositoryDiff(repo commitRepo, kind string) map[string]any {
	identity := sha256.Sum256([]byte(repo.root))
	result := map[string]any{
		"repository": filepath.Base(repo.root), "repository_id": fmt.Sprintf("%x", identity[:8]),
		"kind": kind, "worktree": kind == diffWorktree, "changes": []map[string]any{},
	}
	if repo.branchChanged {
		result["branch_changed"] = true
	}
	if repo.base != "" {
		result["base"] = repo.base
	}
	if repo.head != "" {
		result["head"] = repo.head
	}
	return result
}

func unavailableDiff(repo commitRepo, kind string) map[string]any {
	result := repositoryDiff(repo, kind)
	result["unavailable"] = true
	return result
}

// Newly ignored files disappear from the scratch tree but still exist on disk.
// On case-insensitive volumes a rename also leaves the old spelling resolvable.
// Keep both sides when Git added the same file under a different spelling.
func skipSnapshotDeletion(root, path string, additions map[string][]string) bool {
	info, err := os.Lstat(filepath.Join(root, path))
	if err != nil || (!info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0) {
		return false
	}
	for _, candidate := range additions[strings.ToLower(path)] {
		added, err := os.Lstat(filepath.Join(root, candidate))
		if err == nil && os.SameFile(info, added) {
			return false
		}
	}
	return true
}

// Enumerate files first. Only repositories with files share the body budget.
// The queue order never changes the order of the reported comparisons.
type repoPatches struct {
	files       int
	comparisons []func(context.Context, *int)
}

func fillPatches(ctx context.Context, groups []*repoPatches, remaining int) {
	sort.SliceStable(groups, func(i, j int) bool { return groups[i].files < groups[j].files })
	for i, g := range groups {
		left := remaining / (len(groups) - i)
		for j, fill := range g.comparisons {
			available := left
			if j+1 < len(g.comparisons) {
				available -= left / 4
			}
			before := available
			fill(ctx, &available)
			left -= before - available
			remaining -= before - available
		}
	}
}

// A successful comparison can legitimately have zero changed files. Keep
// that result separate from an unavailable comparison and from other kinds.
func (g *repoPatches) plan(ctx context.Context, repo commitRepo, kind, from, to string, env []string) map[string]any {
	if from == to {
		return repositoryDiff(repo, kind)
	}

	scope := repo.scope
	if scope == "" {
		scope = "."
	}
	raw, err, overflow := runDiffGit(ctx, repo.root, env, true, 64<<10, "diff", "--name-status", "-z", "--no-renames", from, to, "--", scope)
	if err != nil && !overflow {
		return unavailableDiff(repo, kind)
	}
	changes := make([]map[string]any, 0)
	// Exclude a final partial path if Git was stopped by the output limit.
	complete := bytes.LastIndexByte(raw, 0) + 1
	fields := bytes.Split(raw[:complete], []byte{0})
	// Index additions once so a large ignore-rule change stays linear.
	additions := make(map[string][]string)
	if kind == diffWorktree {
		for i := 0; i+1 < len(fields); i += 2 {
			if string(fields[i]) == "A" {
				path := string(fields[i+1])
				key := strings.ToLower(path)
				additions[key] = append(additions[key], path)
			}
		}
	}
	var statuses []string
	truncated := overflow
	for i := 0; i+1 < len(fields) && len(fields[i]) > 0; i += 2 {
		status, path := string(fields[i]), string(fields[i+1])
		if path == "" {
			break
		}
		if kind == diffWorktree && status == "D" && skipSnapshotDeletion(repo.root, path, additions) {
			continue
		}
		if len(changes) == commitDiffMaxFiles {
			truncated = true
			break
		}
		kind := "modify"
		if status == "A" {
			kind = "add"
		} else if status == "D" {
			kind = "delete"
		}
		change := map[string]any{"path": path, "kind": kind}
		changes = append(changes, change)
		statuses = append(statuses, status)
	}
	result := repositoryDiff(repo, kind)
	result["changes"] = changes
	result["truncated"] = truncated
	if len(changes) == 0 {
		return result
	}
	g.files += len(changes)
	g.comparisons = append(g.comparisons, func(ctx context.Context, budget *int) {
		for i, change := range changes {
			path := change["path"].(string)
			status := statuses[i]
			limit := min(*budget, 64<<10)
			if limit <= 0 || ctx.Err() != nil {
				change["truncated"] = true
				result["truncated"] = true
			} else {
				// A literal path also matches descendants. For file/directory
				// replacements the descendants have the opposite status.
				patch, patchErr, cut := runDiffGit(ctx, repo.root, env, true, limit, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames", "--unified=3", "--diff-filter="+status, from, to, "--", path)
				switch {
				case cut:
					change["truncated"] = true
					result["truncated"] = true
				case patchErr != nil:
					change["unavailable"] = true
				case isBinaryCommitPatch(patch):
					change["binary"] = true
				default:
					// Oversized patches are discarded above. Scrub complete patch
					// bodies here so older servers never receive raw credentials.
					safe := redact.Text(string(patch))
					if len(safe) > limit {
						change["truncated"] = true
						result["truncated"] = true
					} else {
						*budget -= len(safe)
						change["diff"] = safe
					}
				}
			}
		}
	})
	return result
}

func (g *repoPatches) draft(ctx context.Context, repo commitRepo) map[string]any {
	delivered := repo.head
	repo.base = delivered
	repo.head = ""
	out, err, _ := commitGit(ctx, repo.root, 128, "rev-parse", "--verify", "--end-of-options", repo.leftoverRef+"^{commit}")
	if err != nil {
		return unavailableDiff(repo, diffDraft)
	}
	repo.head = strings.TrimSpace(string(out))
	return g.plan(ctx, repo, diffDraft, delivered, repo.head, nil)
}

func (g *repoPatches) worktree(ctx context.Context, repo commitRepo) map[string]any {
	if repo.baseTree == "" {
		return unavailableDiff(repo, diffWorktree)
	}
	// A lost HEAD is not an empty checkout. Only accept a still-unborn branch.
	if repo.head == "" && (repo.base != "" || !unborn(ctx, repo.root)) {
		return unavailableDiff(repo, diffWorktree)
	}
	snapshotCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	tree, err := repo.snapshot(snapshotCtx, repo.head)
	if err != nil || tree == "" {
		return unavailableDiff(repo, diffWorktree)
	}
	// Worktree comparisons can precede the first commit. Use tree IDs there.
	if repo.base == "" {
		repo.base = repo.baseTree
	}
	if repo.head == "" {
		repo.head = tree
	}
	return g.plan(ctx, repo, diffWorktree, repo.baseTree, tree, repo.snapshotEnv())
}

func collectRunDiffs(parent context.Context, repos []commitRepo, includeWorktree bool) []map[string]any {
	// Reserve time for readable patches even when later snapshots time out.
	ctx := parent
	if deadline, ok := parent.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(parent, deadline.Add(-min(time.Until(deadline)/5, 2*time.Second)))
		defer cancel()
	}
	var results []map[string]any
	var groups []*repoPatches
	for _, repo := range repos {
		if repo.childRoot != nil && !repo.validChild() {
			repo.problem = "repository"
		}
		if repo.problem != "" {
			result := unavailableDiff(repo, diffWorktree)
			result["scope_error"] = repo.problem
			results = append(results, result)
			continue
		}
		g := &repoPatches{}
		finalized := repo.head != ""
		if !finalized {
			out, err, _ := commitGit(ctx, repo.root, 128, "rev-parse", "--verify", "HEAD^{commit}")
			if err == nil {
				repo.head = strings.TrimSpace(string(out))
				if repo.startBranch != "" {
					end := branchRef(ctx, repo.root, repo.head)
					repo.branchChanged = end != "" && end != repo.startBranch
				}
			}
		}
		// Auto-discovered children and unborn baselines compare working trees only.
		if repo.childRoot == nil && (repo.base != "" || repo.baseTree == "") {
			if repo.base == "" || repo.head == "" {
				results = append(results, unavailableDiff(repo, diffCommits))
			} else if repo.base != repo.head {
				results = append(results, g.plan(ctx, repo, diffCommits, repo.base, repo.head, nil))
			}
			if repo.leftoverRef != "" {
				results = append(results, g.draft(ctx, repo))
			}
		}
		if !finalized {
			if !includeWorktree {
				repo.baseTree = ""
			}
			results = append(results, g.worktree(ctx, repo))
		}
		if g.files > 0 {
			groups = append(groups, g)
		}
	}
	fillPatches(parent, groups, commitDiffMaxBytes)
	return results
}

func (d *Daemon) reportCommitDiff(taskID string, r *commitDiffRecorder, seq *atomic.Int32, logger *slog.Logger, includeWorktree bool, failureReason string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// A provider may still be writing to a checkout after unconfirmed cleanup.
	inputs := r.results(ctx, includeWorktree && failureReason != taskfailure.ReasonProcessCleanupUnconfirmed.String())
	if len(inputs) == 0 {
		return
	}
	messages := make([]TaskMessageData, 0, len(inputs))
	for _, input := range inputs {
		messages = append(messages, TaskMessageData{Seq: int(seq.Add(1)), Type: "tool_use", Tool: commitDiffTool, Input: input, CreatedAt: time.Now().UTC()})
	}
	// The collector can exhaust its deadline and still have status records to send.
	reportCtx, stopReport := context.WithTimeout(context.Background(), 3*time.Second)
	defer stopReport()
	if _, err := d.client.ReportTaskMessages(reportCtx, taskID, messages, 0); err != nil {
		logger.Warn("report run diff failed", "error", err)
	}
}
