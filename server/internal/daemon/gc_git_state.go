package daemon

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/internal/daemon/processtree"
)

// checkoutGitState classifies the local Git state of a task workdir checkout
// for GC safety decisions. Every uncertain or failing check resolves to
// checkoutStateUnknown (fail-closed) so live or unpushed work is never removed.
type checkoutGitState int

const (
	checkoutStateUnknown checkoutGitState = iota
	checkoutStateDirty
	checkoutStateUnpushed
	checkoutStatePushedUnmerged
	checkoutStateMerged
	checkoutStateUnchanged
)

func (s checkoutGitState) String() string {
	switch s {
	case checkoutStateDirty:
		return "dirty"
	case checkoutStateUnpushed:
		return "unpushed"
	case checkoutStatePushedUnmerged:
		return "pushed_unmerged"
	case checkoutStateMerged:
		return "merged"
	case checkoutStateUnchanged:
		return "unchanged"
	default:
		return "unknown"
	}
}

// isCleanAndPushed reports whether the checkout has a clean working tree and
// no unpushed local commits, making it safe to reclaim and re-checkout later.
func (s checkoutGitState) isCleanAndPushed() bool {
	return s == checkoutStateUnchanged || s == checkoutStateMerged || s == checkoutStatePushedUnmerged
}

type workdirCheckoutInfo struct {
	Path  string
	State checkoutGitState
}

// maxNestedGitScanEntries bounds the filesystem entries one discovery walk
// may visit while looking for repositories that a containing `git status`
// cannot describe. Running out fails closed: the directory is kept.
const maxNestedGitScanEntries = 100_000

var errNestedGitScanLimit = errors.New("nested git scan entry limit reached")

// regenerableCacheDirs are dependency and build caches that a checkout's
// ignored-directory search does not descend into. Package managers and build
// tools recreate them, and they are the largest trees in a typical checkout
// (a JavaScript monorepo's node_modules alone can exceed 150k entries).
var regenerableCacheDirs = buildPatternSet(DefaultGCArtifactPatterns)

// wrapperCacheDirs are the caches skipped while searching non-Git workdir
// directories. Without a .gitignore to confirm it, a generic name such as
// build or out may hold a task's checkouts, so like artifact cleanup this
// search only skips unambiguous cache names.
var wrapperCacheDirs = func() map[string]struct{} {
	dirs := buildPatternSet(DefaultGCArtifactPatterns)
	for name := range ambiguousArtifactPatterns {
		delete(dirs, name)
	}
	return dirs
}()

// taskWorkdirRepos is the result of one discovery pass over <taskDir>/workdir.
type taskWorkdirRepos struct {
	// checkouts are the workdir/<name> repositories GC may reclaim one by one.
	checkouts []workdirCheckoutInfo
	// others are a repository at workdir itself and repositories beneath
	// non-Git directories. Only whole-task removal has to account for them.
	others []workdirCheckoutInfo
	// hasNonCheckoutContent is set by any non-dot workdir entry that is not a
	// checkout, so whole-directory cleanup never discards standalone files
	// placed directly in workdir/.
	hasNonCheckoutContent bool
	// incomplete means discovery stopped early (entry limit, unreadable entry,
	// cancellation), so a repository may be missing from the lists above.
	incomplete bool
}

// allCleanAndPushed reports whether removing the whole workdir loses no Git
// work: discovery finished and every repository it found is clean and pushed.
func (r taskWorkdirRepos) allCleanAndPushed() bool {
	if r.incomplete {
		return false
	}
	for _, list := range [][]workdirCheckoutInfo{r.checkouts, r.others} {
		for _, c := range list {
			if !c.State.isCleanAndPushed() {
				return false
			}
		}
	}
	return true
}

// inspectTaskWorkdirCheckouts classifies the workdir/<name> checkouts that GC
// may reclaim individually.
func inspectTaskWorkdirCheckouts(ctx context.Context, taskDir string) (checkouts []workdirCheckoutInfo, hasNonCheckoutContent bool) {
	r := scanTaskWorkdir(ctx, taskDir, false)
	return r.checkouts, r.hasNonCheckoutContent
}

// inspectTaskWorkdir is the single discovery pass behind removing a whole task
// directory. Besides the workdir/<name> checkouts it inspects a repository at
// workdir itself and repositories beneath wrapper or hidden directories.
func inspectTaskWorkdir(ctx context.Context, taskDir string) taskWorkdirRepos {
	return scanTaskWorkdir(ctx, taskDir, true)
}

func scanTaskWorkdir(ctx context.Context, taskDir string, wholeTask bool) (r taskWorkdirRepos) {
	if ctx.Err() != nil {
		r.incomplete = true
		return r
	}
	if taskDir == "" {
		return r
	}
	workdirPath := filepath.Join(taskDir, "workdir")
	wdInfo, err := os.Lstat(workdirPath)
	if err != nil || wdInfo.Mode()&linkedDirModes != 0 || !wdInfo.IsDir() {
		// A missing workdir holds nothing, and removing a link never touches
		// its target.
		r.incomplete = err != nil && !errors.Is(err, os.ErrNotExist)
		return r
	}
	// A repository at workdir itself accounts for everything below it; its
	// submodules and nested repositories are not separate checkouts.
	if _, err := os.Lstat(filepath.Join(workdirPath, ".git")); err == nil {
		if wholeTask {
			r.others = append(r.others, workdirCheckoutInfo{Path: workdirPath, State: inspectCheckoutGitState(ctx, workdirPath)})
		}
		r.hasNonCheckoutContent = true
		return r
	} else if !errors.Is(err, os.ErrNotExist) {
		r.hasNonCheckoutContent = true
		r.incomplete = true
		return r
	}
	entries, err := os.ReadDir(workdirPath)
	if err != nil {
		r.incomplete = true
		return r
	}
	budget := maxNestedGitScanEntries
	for _, entry := range entries {
		if ctx.Err() != nil {
			r.hasNonCheckoutContent = true
			r.incomplete = true
			return r
		}
		name := entry.Name()
		entryPath := filepath.Join(workdirPath, name)
		info, statErr := os.Lstat(entryPath)
		if statErr == nil && info.Mode()&linkedDirModes == 0 && info.IsDir() {
			if _, gitErr := os.Lstat(filepath.Join(entryPath, ".git")); gitErr == nil {
				r.checkouts = append(r.checkouts, workdirCheckoutInfo{Path: entryPath, State: inspectCheckoutGitState(ctx, entryPath)})
				continue
			}
			if wholeTask {
				repos, ok := findGitRepos(ctx, entryPath, &budget, wrapperCacheDirs)
				r.incomplete = r.incomplete || !ok
				for _, repo := range repos {
					r.others = append(r.others, workdirCheckoutInfo{Path: repo, State: inspectCheckoutGitState(ctx, repo)})
				}
			}
		}
		r.incomplete = r.incomplete || (wholeTask && statErr != nil)
		if !strings.HasPrefix(name, ".") {
			r.hasNonCheckoutContent = true
		}
	}
	return r
}

// findGitRepos walks root for directories holding Git metadata (a `.git`
// directory or file) and returns them without descending into them; each is
// inspected as a repository of its own. Linked directories are not followed:
// removal deletes a link, never its target. Directories named in skipDirs are
// not searched below their own top level. ok is false when the walk did not
// finish (entry budget spent, unreadable directory, cancellation), so callers
// fail closed.
func findGitRepos(ctx context.Context, root string, budget *int, skipDirs map[string]struct{}) (repos []string, ok bool) {
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		if walkErr != nil {
			return walkErr
		}
		*budget--
		if *budget < 0 {
			return errNestedGitScanLimit
		}
		if !entry.IsDir() {
			return nil
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if info.Mode()&linkedDirModes != 0 {
			return filepath.SkipDir
		}
		if _, err := os.Lstat(filepath.Join(path, ".git")); err == nil {
			repos = append(repos, path)
			return filepath.SkipDir
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if _, skip := skipDirs[entry.Name()]; skip {
			return filepath.SkipDir
		}
		return nil
	})
	return repos, err == nil
}

// nestedGitRepos lists the repositories inside repoDir that its own `git
// status` does not fully describe: initialized submodules and embedded
// repositories (gitlinks, mode 160000), whose stash and unpushed commits the
// parent cannot see, and repositories under directories the checkout ignores.
// A repository anywhere else is untracked content and already makes the
// parent dirty.
func nestedGitRepos(ctx context.Context, repoDir string, ignoredDirs []string, budget *int) ([]string, bool) {
	out, err := runGitGCReadOnlyCommandContext(ctx, repoDir, "ls-files", "--stage", "-z")
	if err != nil {
		return nil, false
	}
	var repos []string
	for _, record := range strings.Split(out, "\x00") {
		meta, rel, found := strings.Cut(record, "\t")
		if !found || !strings.HasPrefix(meta, "160000 ") {
			continue
		}
		dir := filepath.Join(repoDir, filepath.FromSlash(rel))
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			repos = append(repos, dir)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, false
		}
	}
	for _, rel := range ignoredDirs {
		found, ok := findGitRepos(ctx, filepath.Join(repoDir, filepath.FromSlash(rel)), budget, regenerableCacheDirs)
		if !ok {
			return nil, false
		}
		repos = append(repos, found...)
	}
	return repos, true
}

// inspectCheckoutGitState determines whether repoDir is clean, unchanged,
// merged into the remote default branch, pushed to another remote branch, or
// holding local uncommitted/unpushed work. Repositories nested inside it
// (submodules, repositories in ignored directories) count as part of it. Any
// Git failure, lockfile, ambiguous ref state, or unfinished nested search
// returns checkoutStateUnknown (fail-closed).
func inspectCheckoutGitState(ctx context.Context, repoDir string) checkoutGitState {
	budget := maxNestedGitScanEntries
	return inspectRepoGitState(ctx, filepath.Clean(repoDir), &budget)
}

// inspectRepoGitState classifies repoDir itself first and searches inside it
// only when that is clean and pushed, so a known dirty or unpushed state is
// never replaced by a nested result and needs no extra scan. budget is shared
// by every nested search below the checkout being classified.
func inspectRepoGitState(ctx context.Context, repoDir string, budget *int) checkoutGitState {
	var ignoredDirs []string
	state := inspectOwnGitState(ctx, repoDir, &ignoredDirs)
	if !state.isCleanAndPushed() {
		return state
	}
	nested, ok := nestedGitRepos(ctx, repoDir, ignoredDirs, budget)
	if !ok {
		return checkoutStateUnknown
	}
	for _, dir := range nested {
		if nestedState := inspectRepoGitState(ctx, dir, budget); !nestedState.isCleanAndPushed() {
			return nestedState
		}
	}
	return state
}

// inspectOwnGitState classifies repoDir without looking into nested
// repositories, and appends the directories its status reports as ignored to
// ignoredDirs.
func inspectOwnGitState(ctx context.Context, repoDir string, ignoredDirs *[]string) checkoutGitState {
	if ctx.Err() != nil {
		return checkoutStateUnknown
	}
	info, err := os.Lstat(repoDir)
	if err != nil || info.Mode()&linkedDirModes != 0 || !info.IsDir() {
		return checkoutStateUnknown
	}
	gitMetaInfo, err := os.Lstat(filepath.Join(repoDir, ".git"))
	if err != nil || gitMetaInfo.Mode()&linkedDirModes != 0 {
		return checkoutStateUnknown
	}

	gitDirsRaw, err := runGitGCReadOnlyCommandContext(ctx, repoDir, "rev-parse", "--git-dir", "--git-common-dir")
	gitDir, commonDir, found := strings.Cut(gitDirsRaw, "\n")
	gitDir, commonDir = strings.TrimSpace(gitDir), strings.TrimSpace(commonDir)
	if err != nil || !found || gitDir == "" || commonDir == "" {
		return checkoutStateUnknown
	}
	gitDir = absGitPath(repoDir, gitDir)
	// A linked worktree shares refs and stash with its main repository. Any
	// other repository, including a submodule whose metadata lives under the
	// parent's .git/modules, loses them together with this directory.
	isIsolated := gitMetaInfo.IsDir() || gitDir == absGitPath(repoDir, commonDir)
	if checkoutHasActiveOperationOrLock(gitDir) {
		return checkoutStateUnknown
	}

	// --ignore-submodules=none overrides a repository's own submodule ignore
	// settings. Ignored directories are listed (not descended into) so nested
	// repositories hidden from this status can be searched afterwards.
	statusOut, err := runGitGCReadOnlyCommandContext(ctx, repoDir, "status", "--porcelain=v1", "-z", "--untracked-files=normal", "--ignored=matching", "--ignore-submodules=none")
	if err != nil {
		return checkoutStateUnknown
	}
	for _, record := range strings.Split(statusOut, "\x00") {
		if record == "" {
			continue
		}
		rel, ignored := strings.CutPrefix(record, "!! ")
		if !ignored {
			return checkoutStateDirty
		}
		if strings.HasSuffix(rel, "/") {
			*ignoredDirs = append(*ignoredDirs, rel)
		}
	}

	if isIsolated {
		stashOut, err := runGitGCReadOnlyCommandContext(ctx, repoDir, "stash", "list")
		if err != nil {
			return checkoutStateUnknown
		}
		if strings.TrimSpace(stashOut) != "" {
			return checkoutStateDirty
		}
	}

	headSHA, err := runGitGCReadOnlyCommandContext(ctx, repoDir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil || headSHA == "" {
		return checkoutStateUnknown
	}
	branch, _ := runGitGCReadOnlyCommandContext(ctx, repoDir, "symbolic-ref", "--quiet", "--short", "HEAD")

	baseRef := resolveCheckoutDefaultBaseRef(ctx, repoDir)
	if baseRef == "" {
		return checkoutStateUnknown
	}

	if isIsolated {
		// An isolated checkout owns its own refs/heads/* namespace. Refuse to
		// treat the checkout as clean/reclaimable if another local branch holds
		// unpushed commits that are not already merged into baseRef.
		if !isolatedOtherBranchesSafe(ctx, repoDir, branch, baseRef) {
			return checkoutStateUnpushed
		}
	}

	aheadStr, err := runGitGCReadOnlyCommandContext(ctx, repoDir, "rev-list", "--count", baseRef+"..HEAD")
	if err != nil {
		return checkoutStateUnknown
	}
	ahead, err := strconv.Atoi(strings.TrimSpace(aheadStr))
	if err != nil {
		return checkoutStateUnknown
	}

	if ahead == 0 {
		if checkoutHadLocalCommits(ctx, repoDir, branch, baseRef, headSHA) {
			return checkoutStateMerged
		}
		return checkoutStateUnchanged
	}

	if branchChangesOnBase(ctx, repoDir, baseRef, "HEAD") {
		return checkoutStateMerged
	}

	return classifyAheadCheckoutPushState(ctx, repoDir, branch)
}

func absGitPath(repoDir, gitPath string) string {
	if !filepath.IsAbs(gitPath) {
		gitPath = filepath.Join(repoDir, gitPath)
	}
	return filepath.Clean(gitPath)
}

func checkoutHasActiveOperationOrLock(gitDir string) bool {
	for _, name := range []string{
		"index.lock",
		"HEAD.lock",
		"MERGE_HEAD",
		"REBASE_HEAD",
		"CHERRY_PICK_HEAD",
		"REVERT_HEAD",
		"BISECT_LOG",
		"rebase-merge",
		"rebase-apply",
	} {
		if _, err := os.Lstat(filepath.Join(gitDir, name)); err == nil {
			return true
		}
	}
	return false
}

// resolveCheckoutDefaultBaseRef returns the remote-tracking default branch ref
// (e.g. "refs/remotes/origin/main") visible from repoDir, or "" if it cannot
// be determined reliably.
func resolveCheckoutDefaultBaseRef(ctx context.Context, repoDir string) string {
	if ref, err := runGitGCReadOnlyCommandContext(ctx, repoDir, "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD"); err == nil && ref != "" {
		if _, verifyErr := runGitGCReadOnlyCommandContext(ctx, repoDir, "rev-parse", "--verify", ref+"^{commit}"); verifyErr == nil {
			return ref
		}
	}
	for _, candidate := range []string{"refs/remotes/origin/main", "refs/remotes/origin/master"} {
		if _, err := runGitGCReadOnlyCommandContext(ctx, repoDir, "rev-parse", "--verify", candidate+"^{commit}"); err == nil {
			return candidate
		}
	}
	commonDir, err := runGitGCReadOnlyCommandContext(ctx, repoDir, "rev-parse", "--git-common-dir")
	if err == nil && commonDir != "" {
		if !filepath.IsAbs(commonDir) {
			commonDir = filepath.Join(repoDir, commonDir)
		}
		if bareHead, err := runGitGCReadOnlyCommandContext(ctx, commonDir, "symbolic-ref", "--quiet", "HEAD"); err == nil && strings.HasPrefix(bareHead, "refs/heads/") {
			candidate := "refs/remotes/origin/" + strings.TrimPrefix(bareHead, "refs/heads/")
			if _, verifyErr := runGitGCReadOnlyCommandContext(ctx, repoDir, "rev-parse", "--verify", candidate+"^{commit}"); verifyErr == nil {
				return candidate
			}
		}
	}
	return ""
}

func isolatedOtherBranchesSafe(ctx context.Context, repoDir, currentBranch, baseRef string) bool {
	out, err := runGitGCReadOnlyCommandContext(ctx, repoDir, "for-each-ref", "--format=%(refname:short)", "refs/heads/")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(out, "\n") {
		b := strings.TrimSpace(line)
		if b == "" || b == currentBranch {
			continue
		}
		ref := "refs/heads/" + b
		countStr, err := runGitGCReadOnlyCommandContext(ctx, repoDir, "rev-list", "--count", ref, "--not", "--remotes=origin")
		if err != nil {
			return false
		}
		n, err := strconv.Atoi(strings.TrimSpace(countStr))
		if err != nil {
			return false
		}
		if n > 0 && !branchChangesOnBase(ctx, repoDir, baseRef, ref) {
			return false
		}
	}
	return true
}

// checkoutHadLocalCommits distinguishes a branch whose commits were merged
// into baseRef from an unchanged read-only checkout sitting on an older
// commit of baseRef (or synchronized via pull/merge/rebase without authoring
// new commits).
func checkoutHadLocalCommits(ctx context.Context, repoDir, branch, baseRef, headSHA string) bool {
	// Only inspect the branch's own reflog (never HEAD, which also records
	// detached-HEAD review checkouts) and only match commit/cherry-pick
	// entries so read-only sync operations (pull/merge/rebase) are never
	// misclassified as authored commits.
	if branch != "" {
		out, err := runGitGCReadOnlyCommandContext(ctx, repoDir, "reflog", "show", "--format=%gs", "-n", "50", "refs/heads/"+branch)
		if err == nil && out != "" {
			for _, line := range strings.Split(out, "\n") {
				entry := strings.TrimSpace(line)
				if strings.HasPrefix(entry, "commit") || strings.HasPrefix(entry, "cherry-pick") {
					return true
				}
			}
		}
	}
	// If HEAD is reachable from baseRef (ahead == 0) but differs from baseRef
	// and is NOT on baseRef's first-parent lineage, it was merged as a side
	// branch via a merge commit.
	baseSHA, baseErr := runGitGCReadOnlyCommandContext(ctx, repoDir, "rev-parse", "--verify", baseRef+"^{commit}")
	if baseErr == nil && baseSHA != "" && baseSHA != headSHA {
		firstParentOut, err := runGitGCReadOnlyCommandContext(ctx, repoDir, "rev-list", "--first-parent", headSHA+"^.."+baseRef)
		if err == nil && firstParentOut != "" {
			onFirstParent := false
			for _, line := range strings.Split(firstParentOut, "\n") {
				if strings.TrimSpace(line) == headSHA {
					onFirstParent = true
					break
				}
			}
			if !onFirstParent {
				return true
			}
		}
	}
	return false
}

// isCheckoutPartialClone reports whether repoDir (or its shared bare cache) is
// configured with any promisor remote. Any lookup error fails closed (returns
// true) so callers skip commands that could trigger an unlocked lazy fetch.
func isCheckoutPartialClone(ctx context.Context, repoDir string) bool {
	out, err := runGitGCReadOnlyCommandContext(ctx, repoDir, "config", "--get-regexp", `^remote\..*\.promisor$`)
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return false
		}
		return true
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && strings.EqualFold(fields[len(fields)-1], "true") {
			return true
		}
	}
	return false
}

// allCommitsPatchMerged reports whether every commit in baseRef..targetRef has
// an equivalent patch already present on baseRef (e.g. single-commit squash or
// cherry-pick merge). Skipped for partial clones because `git cherry` computes
// patch-ids by lazily fetching missing blobs from the promisor remote without
// holding the bare repo lock (and would violate --dry-run read-only semantics).
func allCommitsPatchMerged(ctx context.Context, repoDir, baseRef, targetRef string) bool {
	if isCheckoutPartialClone(ctx, repoDir) {
		return false
	}
	out, err := runGitGCReadOnlyCommandContext(ctx, repoDir, "cherry", baseRef, targetRef)
	if err != nil || strings.TrimSpace(out) == "" {
		return false
	}
	seen := 0
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "- ") {
			return false
		}
		seen++
	}
	return seen > 0
}

// branchChangesOnBase reports whether the work in baseRef..targetRef already
// landed on baseRef, either commit by commit (cherry-pick, single-commit
// squash) or as one squash of several commits.
func branchChangesOnBase(ctx context.Context, repoDir, baseRef, targetRef string) bool {
	return allCommitsPatchMerged(ctx, repoDir, baseRef, targetRef) ||
		netChangeLandedOnBase(ctx, repoDir, baseRef, targetRef)
}

// maxSquashCandidates bounds how many baseRef commits netChangeLandedOnBase
// compares against, newest first.
const maxSquashCandidates = 20

// netChangeLandedOnBase reports whether one commit on baseRef's first-parent
// history introduced exactly the branch's net change: its full diff against
// its first parent lists the same paths, with the same old and new modes and
// object ids, as the branch's diff from the merge base. A squash merge of a
// multi-commit branch produces such a commit even though no individual branch
// commit matches it by patch-id, and later edits on baseRef do not erase the
// fact that the work landed. Requiring the whole change to match (not only the
// paths the branch still changes) keeps a local commit that undid part of an
// already-squashed change classified as unpushed.
//
// Only commit and tree objects are read (no blob contents, no rename
// detection), so this is safe on partial clones: it never needs a promisor
// lazy fetch. Any error or ambiguity returns false (fail-closed).
func netChangeLandedOnBase(ctx context.Context, repoDir, baseRef, targetRef string) bool {
	mbOut, err := runGitGCTreeOnlyCommandContext(ctx, repoDir, "merge-base", "--all", baseRef, targetRef)
	if err != nil {
		return false
	}
	mergeBases := strings.Fields(mbOut)
	if len(mergeBases) != 1 {
		return false
	}
	mergeBase := mergeBases[0]

	branchChange, err := rawTreeDiff(ctx, repoDir, mergeBase, targetRef)
	if err != nil || branchChange == "" {
		return false
	}
	firstPath, ok := firstRawDiffPath(branchChange)
	if !ok {
		return false
	}

	// A commit that landed the branch's change must have changed this path
	// relative to its first parent, so a path-limited walk finds candidates
	// without scanning every commit on baseRef.
	candidatesOut, err := runGitGCTreeOnlyCommandContext(ctx, repoDir, "--literal-pathspecs", "rev-list", "--first-parent",
		"--max-count="+strconv.Itoa(maxSquashCandidates), baseRef, "^"+mergeBase, "--", firstPath)
	if err != nil {
		return false
	}
	for _, candidate := range strings.Fields(candidatesOut) {
		if ctx.Err() != nil {
			return false
		}
		candidateChange, err := rawTreeDiff(ctx, repoDir, candidate+"^1", candidate)
		if err != nil {
			return false
		}
		if candidateChange == branchChange {
			return true
		}
	}
	return false
}

// rawTreeDiff returns the NUL-delimited raw diff between two trees: one
// record per changed path with old/new mode, full old/new object ids, status
// and path, in Git's path order. Two changes are identical exactly when their
// outputs are byte-for-byte equal.
func rawTreeDiff(ctx context.Context, repoDir, from, to string) (string, error) {
	return runGitGCTreeOnlyCommandContext(ctx, repoDir, "diff-tree", "-r", "-z", "--raw", "--no-renames", "--no-abbrev", from, to)
}

// firstRawDiffPath returns the path of the first record in rawTreeDiff
// output (":<modes> <ids> <status>\x00<path>\x00...").
func firstRawDiffPath(raw string) (string, bool) {
	fields := strings.SplitN(raw, "\x00", 3)
	if len(fields) < 2 || !strings.HasPrefix(fields[0], ":") || fields[1] == "" {
		return "", false
	}
	return fields[1], true
}

// runGitGCTreeOnlyCommandContext runs a read-only Git command that needs only
// commit and tree objects and returns its untrimmed stdout, so NUL-delimited
// paths survive intact. GIT_NO_LAZY_FETCH makes Git versions that support it
// error out instead of fetching a missing object from a promisor remote.
func runGitGCTreeOnlyCommandContext(parent context.Context, repoDir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, gitCmdTimeout)
	defer cancel()
	cmd := exec.Command("git", append([]string{"-C", repoDir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_TERMINAL_PROMPT=0",
		"GCM_INTERACTIVE=never",
		"GIT_NO_LAZY_FETCH=1",
	)
	out, err := processtree.Output(ctx, cmd, 5*time.Second)
	return string(out), err
}

func classifyAheadCheckoutPushState(ctx context.Context, repoDir, branch string) checkoutGitState {
	// Check the matching remote-tracking branch first: `git worktree add -b
	// <branch> <path> refs/remotes/origin/main` configures @{u} to track
	// origin/main, so checking @{u} first would misclassify a branch pushed
	// to origin/<branch> without `-u` as unpushed.
	if branch != "" {
		remoteRef := "refs/remotes/origin/" + branch
		if _, err := runGitGCReadOnlyCommandContext(ctx, repoDir, "rev-parse", "--verify", "--quiet", remoteRef); err == nil {
			countStr, err := runGitGCReadOnlyCommandContext(ctx, repoDir, "rev-list", "--count", remoteRef+"..HEAD")
			if err != nil {
				return checkoutStateUnknown
			}
			n, err := strconv.Atoi(strings.TrimSpace(countStr))
			if err != nil {
				return checkoutStateUnknown
			}
			if n == 0 {
				return checkoutStatePushedUnmerged
			}
		}
	}
	// Only treat @{u} as pushed when it resolves to an actual remote-tracking
	// ref (refs/remotes/...). A branch tracking another local branch
	// (refs/heads/...) has not been pushed to any remote.
	if upstreamRef, err := runGitGCReadOnlyCommandContext(ctx, repoDir, "rev-parse", "--symbolic-full-name", "--quiet", "@{u}"); err == nil && strings.HasPrefix(upstreamRef, "refs/remotes/") {
		countStr, err := runGitGCReadOnlyCommandContext(ctx, repoDir, "rev-list", "--count", upstreamRef+"..HEAD")
		if err != nil {
			return checkoutStateUnknown
		}
		n, err := strconv.Atoi(strings.TrimSpace(countStr))
		if err != nil {
			return checkoutStateUnknown
		}
		if n == 0 {
			return checkoutStatePushedUnmerged
		}
		return checkoutStateUnpushed
	}
	if branch != "" {
		return checkoutStateUnpushed
	}
	// Detached HEAD: verify whether HEAD is reachable from any origin ref.
	countStr, err := runGitGCReadOnlyCommandContext(ctx, repoDir, "rev-list", "--count", "HEAD", "--not", "--remotes=origin")
	if err != nil {
		return checkoutStateUnknown
	}
	n, err := strconv.Atoi(strings.TrimSpace(countStr))
	if err != nil {
		return checkoutStateUnknown
	}
	if n == 0 {
		return checkoutStatePushedUnmerged
	}
	return checkoutStateUnpushed
}

func allCheckoutsMatch(checkouts []workdirCheckoutInfo, allowed func(checkoutGitState) bool) bool {
	if len(checkouts) == 0 {
		return false
	}
	for _, c := range checkouts {
		if !allowed(c.State) {
			return false
		}
	}
	return true
}

func anyCheckoutMatches(checkouts []workdirCheckoutInfo, pred func(checkoutGitState) bool) bool {
	for _, c := range checkouts {
		if pred(c.State) {
			return true
		}
	}
	return false
}

// cleanWorkdirCheckouts removes matching checkout directories inside
// `<taskDir>/workdir`, preserving envRoot metadata, logs/, and output/.
// The caller must hold the env-root reservation. Each checkout is re-inspected
// immediately before deletion so concurrent local edits fail closed.
func (d *Daemon) cleanWorkdirCheckouts(ctx context.Context, taskDir string, shouldRemove func(checkoutGitState) bool, dryRun bool) (removed []ManualGCItem, totalBytes int64) {
	if ctx.Err() != nil || taskDir == "" {
		return nil, 0
	}
	absWorkdir, err := filepath.Abs(filepath.Join(taskDir, "workdir"))
	if err != nil {
		return nil, 0
	}
	checkouts, _ := inspectTaskWorkdirCheckouts(ctx, taskDir)
	for _, c := range checkouts {
		if ctx.Err() != nil {
			break
		}
		if !shouldRemove(c.State) {
			continue
		}
		absCheckout, err := filepath.Abs(c.Path)
		if err != nil || !isPathWithin(absWorkdir, absCheckout) || absCheckout == absWorkdir {
			continue
		}
		info, statErr := os.Lstat(absCheckout)
		if statErr != nil || info.Mode()&linkedDirModes != 0 || !info.IsDir() {
			continue
		}
		size, sizeErr := dirSizeContext(ctx, absCheckout)
		if sizeErr != nil {
			continue
		}
		if !dryRun {
			if rmErr := d.removeDirAsyncOrSync(absCheckout); rmErr != nil {
				d.logger.Warn("gc: remove workdir checkout failed", "path", absCheckout, "state", c.State.String(), "error", rmErr)
				continue
			}
			d.logger.Info("gc: removed workdir checkout", "path", absCheckout, "state", c.State.String(), "bytes_reclaimed", size)
		}
		totalBytes += size
		removed = append(removed, ManualGCItem{
			Path:   absCheckout,
			Action: "remove_checkout",
			Reason: "clean " + c.State.String() + " checkout",
			Bytes:  size,
		})
	}
	return removed, totalBytes
}

func taskDirIdleAt(taskDir string, meta *execenv.GCMeta) time.Time {
	if meta != nil && !meta.CompletedAt.IsZero() {
		return meta.CompletedAt
	}
	if info, err := os.Stat(filepath.Join(taskDir, ".gc_meta.json")); err == nil {
		return info.ModTime()
	}
	if info, err := os.Stat(taskDir); err == nil {
		return info.ModTime()
	}
	return time.Now()
}
