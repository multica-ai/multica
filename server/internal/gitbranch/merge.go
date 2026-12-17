package gitbranch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Merging a delivered branch into the branch the member is working on is the one
// place this package writes to their repository. What "safe" means here, in
// order:
//
//  1. Nothing runs on a detached HEAD: there is no branch to merge into and no
//     way to describe what happened afterwards.
//  2. Nothing runs while git itself is mid-operation (a lock file is present),
//     which is the honest local signal that another process — the daemon running
//     a task, or the member's own git — is working in that folder.
//  3. The member's uncommitted edits are not a reason to refuse: the merge runs
//     with git's autostash, which carries them across the merge and puts them
//     back afterwards. Asking someone to commit work they did not finish, just to
//     merge something else, is a worse answer than never asking.
//  4. What genuinely cannot be carried across is reported as such: untracked
//     files the branch would overwrite, and edits the autostash could not put
//     back on top of the merge result. Neither loses anything — the second keeps
//     the changes in the stash — and both say where the work went.
//  5. A failed merge is rolled back to the commit it started from, and the
//     result says so if that rollback did not work. Reporting "failed" while the
//     tree is half-merged would be worse than not merging at all.

// Outcomes. Reason is what the UI translates; Message carries the git output a
// human needs when the reason alone is not actionable.
const (
	ReasonMerged        = "merged"
	ReasonAlreadyMerged = "already_merged"
	// ReasonMergedCleanedUntracked: the merge needed files the folder already had
	// untracked, byte for byte. They were removed and the merge landed; the content
	// is now tracked, so nothing was lost.
	ReasonMergedCleanedUntracked = "merged_cleaned_untracked"
	// ReasonMergedStashConflict: the branch is in, but the member's uncommitted
	// edits could not be replayed on top of it. The merge must not be reported as
	// a clean success, and it must not be undone either.
	ReasonMergedStashConflict = "merged_stash_conflict"
	ReasonDetachedHead        = "detached_head"
	ReasonConflict            = "conflict"
	// ReasonUntrackedConflict: the folder holds untracked files the branch would
	// write. Nothing was touched; those files have to move first.
	ReasonUntrackedConflict = "untracked_conflict"
	ReasonBranchMissing     = "branch_missing"
	ReasonBusy              = "busy"
	ReasonRollbackFail      = "rollback_failed"
	ReasonGitError          = "git_error"
	ReasonPathMissing       = "path_unavailable"
)

// Result reports what a merge did.
type Result struct {
	// OK is true only when the branch is now in the working branch — including
	// the case where it already was.
	OK bool `json:"ok"`
	// Reason is one of the Reason* constants; empty on an unexpected early exit.
	Reason string `json:"reason,omitempty"`
	// Message is git's own output, for the cases a reason cannot explain.
	Message string `json:"message,omitempty"`
	// Paths are the untracked files that stand in the way, complete: Message is
	// capped for reading, so a client that wants to list or count them reads here.
	Paths []string `json:"paths,omitempty"`
	// Commit is the resulting HEAD.
	Commit string `json:"commit,omitempty"`
}

// Merge merges branch into the branch repoPath is checked out on.
func Merge(ctx context.Context, repoPath, branch string) Result {
	branch = strings.TrimSpace(branch)
	if !usablePath(repoPath) {
		return failure(ReasonPathMissing, "the folder is not available")
	}
	if branch == "" {
		return failure(ReasonBranchMissing, "no branch given")
	}
	return mergeIntoHead(ctx, repoPath, branch)
}

func failure(reason, message string) Result {
	return Result{Reason: reason, Message: message}
}

// untrackedConflict refuses a merge over the member's own files. The message
// names a few of them — a folder can hold dozens, and a wall of paths is not a
// sentence — while Paths carries the whole list for callers that show a count.
func untrackedConflict(paths []string) Result {
	return Result{
		Reason:  ReasonUntrackedConflict,
		Message: summarizePaths(paths, 5),
		Paths:   paths,
	}
}

// summarizePaths joins at most limit paths and says how many were left out.
func summarizePaths(paths []string, limit int) string {
	if len(paths) <= limit {
		return strings.Join(paths, ", ")
	}
	return fmt.Sprintf("%s, ... (+%d)", strings.Join(paths[:limit], ", "), len(paths)-limit)
}

func mergeIntoHead(ctx context.Context, repoPath, branch string) Result {
	ref := "refs/heads/" + branch
	if _, err := gitQuery(ctx, repoPath, "rev-parse", "--verify", "--quiet", ref); err != nil {
		if exitCode(err) == 1 {
			return failure(ReasonBranchMissing, "the branch no longer exists in this folder")
		}
		return failure(ReasonGitError, err.Error())
	}

	current, err := gitQuery(ctx, repoPath, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		// git prints "ref HEAD is not a symbolic ref" and exits 128 on a
		// detached HEAD; anything else is a real failure.
		if strings.Contains(err.Error(), "not a symbolic ref") {
			return failure(ReasonDetachedHead, "this folder is not on a branch")
		}
		return failure(ReasonGitError, err.Error())
	}
	if strings.TrimSpace(current) == branch {
		return failure(ReasonAlreadyMerged, "the folder is already on that branch")
	}

	if busy, detail := gitBusy(repoPath); busy {
		return failure(ReasonBusy, detail)
	}

	before, err := gitQuery(ctx, repoPath, "rev-parse", "HEAD")
	if err != nil {
		return failure(ReasonGitError, err.Error())
	}
	before = strings.TrimSpace(before)

	if _, err := gitQuery(ctx, repoPath, "merge-base", "--is-ancestor", ref, "HEAD"); err == nil {
		return Result{OK: true, Reason: ReasonAlreadyMerged, Commit: before}
	} else if exitCode(err) != 1 {
		return failure(ReasonGitError, err.Error())
	}

	// Fast-forward when history allows (the common case, and no merge commit to
	// explain); a real merge otherwise, so the result is one reviewable commit
	// instead of an interleaved history. Both carry the member's uncommitted work
	// across instead of asking them to file it away first.
	if mergeErr := runMerge(ctx, repoPath, ref); mergeErr != nil {
		// git refuses to write over untracked files. Two different situations hide
		// behind that refusal, and only one of them is ours to settle:
		//
		//   - the folder holds, untracked, byte for byte what the branch brings
		//     (the run's own leftovers). Removing the copy loses nothing — the
		//     merge recreates it as a tracked file — so the merge can go ahead.
		//   - the folder holds something else at that path. That is the member's
		//     work, and no amount of automated merging should overwrite it.
		paths := untrackedOverwritePaths(mergeErr.Error())
		copies, different, known := classifyUntrackedCollisions(ctx, repoPath, ref, paths)
		if len(different) > 0 || (known && len(copies) == 0 && len(paths) > 0) {
			// Refuse before touching anything: a partial cleanup followed by a
			// refusal would leave the folder quietly missing files.
			return untrackedConflict(different)
		}
		if len(copies) > 0 && known {
			removed := removeCopies(repoPath, copies)
			if err := runMerge(ctx, repoPath, ref); err == nil {
				return Result{
					OK:      true,
					Reason:  ReasonMergedCleanedUntracked,
					Commit:  headOrEmpty(ctx, repoPath),
					Message: strings.Join(removed, ", "),
				}
			} else {
				// Put the copies back: the merge did not happen, so the folder has
				// to look exactly as it did before this call.
				restoreCopies(ctx, repoPath, copies)
				mergeErr = err
			}
		}
		return rollBack(ctx, repoPath, before, mergeErr)
	}

	after, err := gitQuery(ctx, repoPath, "rev-parse", "HEAD")
	if err != nil {
		return Result{OK: true, Reason: ReasonMerged}
	}
	after = strings.TrimSpace(after)

	// A merge that succeeded can still have left the member's own edits
	// conflicted, because git replays the autostash on top of the result. The
	// branch is in, so this is not a failure — but calling it a clean success
	// would leave someone staring at conflict markers they never asked for.
	if files, err := unmergedPaths(ctx, repoPath); err == nil && len(files) > 0 {
		return Result{
			OK:      true,
			Reason:  ReasonMergedStashConflict,
			Commit:  after,
			Message: strings.Join(files, ", "),
		}
	}
	return Result{OK: true, Reason: ReasonMerged, Commit: after}
}

// runMerge attempts the merge the way this package always does — a
// fast-forward where history allows, one reviewable commit otherwise — and
// returns the error git gave.
func runMerge(ctx context.Context, repoPath, ref string) error {
	if _, err := gitQuery(ctx, repoPath, mergeArgs("--ff-only", ref)...); err == nil {
		return nil
	}
	_, err := gitQuery(ctx, repoPath, mergeArgs("--no-ff", ref)...)
	return err
}

func headOrEmpty(ctx context.Context, repoPath string) string {
	out, err := gitQuery(ctx, repoPath, "rev-parse", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// untrackedCopy is one untracked file that is byte for byte what the branch
// carries at that path.
type untrackedCopy struct {
	Path string
	Blob string
	Mode os.FileMode
}

// classifyUntrackedCollisions splits the paths git refused to write over into
// the ones identical to the branch's version and the ones that differ.
//
// The third return value is false when the question could not be asked (git
// failed, or the list is implausibly long): callers must then leave everything
// alone rather than guess which files are safe to remove.
func classifyUntrackedCollisions(ctx context.Context, repoPath, ref string, paths []string) ([]untrackedCopy, []string, bool) {
	if len(paths) == 0 {
		return nil, nil, true
	}
	if len(paths) > 200 {
		return nil, paths, true
	}
	args := append([]string{"ls-tree", "-r", ref, "--"}, paths...)
	tree, err := gitQuery(ctx, repoPath, args...)
	if err != nil {
		return nil, paths, false
	}
	incoming := make(map[string]untrackedCopy, len(paths))
	for _, line := range strings.Split(tree, "\n") {
		// "<mode> <type> <object>\t<path>"
		meta, path, ok := strings.Cut(strings.TrimRight(line, "\r"), "\t")
		if !ok {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) < 3 || fields[1] != "blob" {
			continue
		}
		incoming[path] = untrackedCopy{Path: path, Blob: fields[2], Mode: fileMode(fields[0])}
	}
	if len(incoming) == 0 {
		return nil, paths, true
	}

	candidates := make([]string, 0, len(incoming))
	for _, path := range paths {
		if _, ok := incoming[path]; ok {
			candidates = append(candidates, path)
		}
	}
	if len(candidates) == 0 {
		return nil, paths, true
	}
	hashArgs := append([]string{"hash-object", "--"}, candidates...)
	hashes, err := gitQuery(ctx, repoPath, hashArgs...)
	if err != nil {
		return nil, paths, false
	}
	local := strings.Split(strings.TrimRight(hashes, "\n"), "\n")

	identical := make([]untrackedCopy, 0, len(candidates))
	same := make(map[string]bool, len(candidates))
	for i, path := range candidates {
		copy := incoming[path]
		if i < len(local) && strings.TrimSpace(local[i]) == copy.Blob {
			// Only a regular file: a directory or a symlink in the way is not ours
			// to remove, whatever its content looks like.
			if info, statErr := os.Lstat(filepath.Join(repoPath, filepath.FromSlash(path))); statErr == nil && info.Mode().IsRegular() {
				same[path] = true
				identical = append(identical, copy)
			}
		}
	}
	var different []string
	for _, path := range paths {
		if !same[path] {
			different = append(different, path)
		}
	}
	return identical, different, true
}

// removeCopies deletes the files and returns the paths it actually removed.
func removeCopies(repoPath string, copies []untrackedCopy) []string {
	var removed []string
	for _, copy := range copies {
		if err := os.Remove(filepath.Join(repoPath, filepath.FromSlash(copy.Path))); err == nil {
			removed = append(removed, copy.Path)
		}
	}
	return removed
}

// restoreCopies puts the removed files back from the branch's blobs, which are
// the exact bytes that were there a moment ago.
func restoreCopies(ctx context.Context, repoPath string, copies []untrackedCopy) {
	for _, copy := range copies {
		content, err := gitQuery(ctx, repoPath, "cat-file", "blob", copy.Blob)
		if err != nil {
			continue
		}
		target := filepath.Join(repoPath, filepath.FromSlash(copy.Path))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			continue
		}
		_ = os.WriteFile(target, []byte(content), copy.Mode)
	}
}

// fileMode maps git's tree mode onto a permission for a restored file.
func fileMode(mode string) os.FileMode {
	if mode == "100755" {
		return 0o755
	}
	return 0o644
}

// mergeArgs is the shape every merge call takes: autostash so uncommitted edits
// travel across it, and no editor, because nothing here is interactive.
func mergeArgs(mode, ref string) []string {
	return []string{"-c", "merge.autoStash=true", "merge", mode, "--no-edit", ref}
}

// gitBusy reports whether another git process is working in the repository.
//
// A lock file is git's own exclusion record: while the daemon commits a task's
// work, or the member's editor runs a fetch, the file exists. Everything this
// package does is short, so waiting a moment is friendlier than a flat refusal —
// but not indefinitely, because the caller is a click waiting for an answer.
func gitBusy(repoPath string) (bool, string) {
	deadline := time.Now().Add(5 * time.Second)
	for {
		lock, err := lockPath(repoPath)
		if err != nil {
			// Cannot tell where .git is; let git report the real problem.
			return false, ""
		}
		if _, statErr := os.Stat(lock); statErr != nil {
			return false, ""
		}
		if time.Now().After(deadline) {
			return true, "another git operation is using this folder"
		}
		time.Sleep(150 * time.Millisecond)
	}
}

// lockPath resolves the index lock inside the repository git would use for
// repoPath, which is not always repoPath/.git (a linked worktree has a file
// there pointing elsewhere).
func lockPath(repoPath string) (string, error) {
	out, err := gitQuery(context.Background(), repoPath, "rev-parse", "--git-path", "index.lock")
	if err != nil {
		return "", err
	}
	path := strings.TrimSpace(out)
	if path == "" {
		return "", errors.New("no git path")
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(repoPath, path)
	}
	return path, nil
}

// rollBack restores the commit the merge started from and describes what went
// wrong. When the rollback itself fails the report names both commits and says
// so — that is the one state a human has to look at.
func rollBack(ctx context.Context, repoPath, before string, mergeErr error) Result {
	// Read the unmerged paths BEFORE aborting: --abort clears them, and they are
	// what makes the failure actionable.
	conflicted := false
	if conflicts, err := gitQuery(ctx, repoPath, "ls-files", "-u"); err == nil {
		conflicted = strings.TrimSpace(conflicts) != ""
	}
	// Only a merge git actually started has something to abort. When it refused
	// up front (untracked files standing in the way), the folder is untouched and
	// --abort would just add noise to the report.
	started, _ := mergeInProgress(ctx, repoPath)
	if started {
		_, _ = gitQuery(ctx, repoPath, "merge", "--abort")
	}

	after, err := gitQuery(ctx, repoPath, "rev-parse", "HEAD")
	if err != nil {
		return failure(ReasonRollbackFail, "the merge failed and the folder could not be inspected afterwards: "+mergeErr.Error())
	}
	after = strings.TrimSpace(after)
	if after != before {
		return failure(ReasonRollbackFail, "the merge failed and the folder is now at "+shortSHA(after)+" instead of "+shortSHA(before))
	}

	note := stashNote(ctx, repoPath)
	if paths := untrackedOverwritePaths(mergeErr.Error()); len(paths) > 0 {
		return untrackedConflict(paths)
	}
	if conflicted {
		return failure(ReasonConflict, firstLines(mergeErr.Error(), 3)+note)
	}
	return failure(ReasonGitError, firstLines(mergeErr.Error(), 3)+note)
}

// mergeInProgress reports whether git has a merge to finish or abort.
func mergeInProgress(ctx context.Context, repoPath string) (bool, error) {
	_, err := gitQuery(ctx, repoPath, "rev-parse", "--verify", "--quiet", "MERGE_HEAD")
	if err == nil {
		return true, nil
	}
	if exitCode(err) == 1 {
		return false, nil
	}
	return false, err
}

// unmergedPaths lists the paths left with conflicts in the working copy.
func unmergedPaths(ctx context.Context, repoPath string) ([]string, error) {
	out, err := gitQuery(ctx, repoPath, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			paths = append(paths, line)
		}
	}
	return paths, nil
}

// stashNote says where the member's uncommitted changes went when git could not
// put them back. On older git the abort leaves the autostash entry behind
// instead of restoring it, and silence there would look like lost work.
func stashNote(ctx context.Context, repoPath string) string {
	out, err := gitQuery(ctx, repoPath, "stash", "list")
	if err != nil || !strings.Contains(out, "autostash") {
		return ""
	}
	return "\nYour uncommitted changes are still in the stash (git stash pop)."
}

// untrackedOverwritePaths pulls the file list out of git's refusal to overwrite
// untracked files, so the report can name them instead of quoting git.
func untrackedOverwritePaths(output string) []string {
	const header = "would be overwritten by merge"
	lines := strings.Split(output, "\n")
	for i, line := range lines {
		if !strings.Contains(line, header) {
			continue
		}
		var paths []string
		for _, next := range lines[i+1:] {
			if !strings.HasPrefix(next, "\t") {
				break
			}
			if path := strings.TrimSpace(next); path != "" {
				paths = append(paths, path)
			}
		}
		return paths
	}
	return nil
}

func shortSHA(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

func firstLines(text string, limit int) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	lines := strings.Split(text, "\n")
	if len(lines) > limit {
		lines = lines[:limit]
	}
	return strings.Join(lines, "\n")
}
