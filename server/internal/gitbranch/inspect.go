// Package gitbranch answers questions about the branches Multica delivered into
// a member's own repository, using only read-only git queries plus one
// explicitly requested merge.
//
// It exists outside the daemon because the answer belongs to the machine, not
// to the server: which branches a folder received, whether each one was merged,
// and merging one are all local facts. The desktop app asks through the bundled
// `multica` CLI, and a member can ask the same way from a terminal.
package gitbranch

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// States a delivered branch can be in. They are also what the UI switches on, so
// they are stable strings rather than an enum with a second spelling.
const (
	// StatePending: the branch is not contained in any branch we compare
	// against yet. This is the state a forgotten merge shows up as.
	StatePending = "pending"
	// StateMerged: the branch is an ancestor of MergedInto.
	StateMerged = "merged"
	// StateMissing: the repository no longer has the branch at all.
	StateMissing = "missing"
	// StateUnknown: the ref exists but ancestry cannot answer. The usual cause
	// is a squash or rebase merge, which rewrites the commits; the work is
	// almost certainly already in, so reporting "pending" would be wrong.
	StateUnknown = "unknown"
)

// FileChange is one file a branch touches relative to where it would land.
type FileChange struct {
	Path string `json:"path"`
	// Status is added, modified, deleted, renamed, or other.
	Status string `json:"status"`
}

// File statuses, spelled the way the UI labels them.
const (
	FileAdded    = "added"
	FileModified = "modified"
	FileDeleted  = "deleted"
	FileRenamed  = "renamed"
	FileOther    = "other"
)

// maxListedFiles caps the file list one branch carries. A branch touching more
// than this is a rewrite, and the count says so without shipping the list.
const maxListedFiles = 50

// Branch is one branch Multica delivered into a folder.
type Branch struct {
	// Name is the ref name as it appears in `git branch`, e.g. agent/x/eng-21.
	Name string `json:"branch"`
	// State is one of the State* constants.
	State string `json:"state"`
	// MergedInto names the branch that contains it, set for merged and unknown.
	MergedInto string `json:"merged_into,omitempty"`
	// Commit is the branch tip.
	Commit string `json:"commit,omitempty"`
	// DeliveredAt is when the branch tip was committed, i.e. the last time a run
	// delivered work onto it.
	DeliveredAt string `json:"delivered_at,omitempty"`
	// Files is what merging this branch would bring in, against the branch it
	// would land in. Capped at maxListedFiles; FilesTotal is the real count.
	Files []FileChange `json:"files,omitempty"`
	// FilesTotal counts every changed file, listed or not.
	FilesTotal int `json:"files_total,omitempty"`
	// Additions and Deletions are the line totals across those files.
	Additions int `json:"additions,omitempty"`
	Deletions int `json:"deletions,omitempty"`
}

// Observation is what Inspect established about one branch.
type Observation struct {
	State      string
	MergedInto string
	// Target is the branch this one would land in, by short name, and TargetRef
	// its full ref. Set whenever a comparison was possible, so a file list is
	// measured against the same place the state was.
	Target    string
	TargetRef string
}

// List enumerates the branches Multica delivered into repoPath with where each
// one stands now.
//
// The delivered set comes from the ownership refs the daemon writes
// (refs/multica/local-state/<branch>), not from every agent/* branch in the
// repository: a branch the member created themselves happens to be named the
// same way is theirs, not a delivery, and listing it as outstanding work would
// be wrong.
func List(ctx context.Context, repoPath string) ([]Branch, error) {
	if !usablePath(repoPath) {
		return nil, errors.New("the folder is not available")
	}
	if _, err := gitQuery(ctx, repoPath, "rev-parse", "--git-dir"); err != nil {
		return nil, errors.New("the folder is not a git repository")
	}

	records, err := gitQuery(ctx, repoPath,
		"for-each-ref",
		"--format=%(refname)%00%(objectname)%00%(committerdate:iso-strict)",
		refPrefix,
	)
	if err != nil {
		return nil, err
	}

	type record struct{ commit, at string }
	delivered := make(map[string]record)
	for _, line := range strings.Split(records, "\n") {
		fields := strings.Split(strings.TrimRight(line, "\r"), "\x00")
		if len(fields) < 3 {
			continue
		}
		name := strings.TrimPrefix(fields[0], refPrefix+"/")
		if name == "" || name == fields[0] {
			continue
		}
		delivered[name] = record{commit: fields[1], at: fields[2]}
	}
	if len(delivered) == 0 {
		return []Branch{}, nil
	}

	branches := make([]Branch, 0, len(delivered))
	for name, rec := range delivered {
		observation, ok := Inspect(ctx, repoPath, name)
		item := Branch{
			Name:        name,
			Commit:      rec.commit,
			DeliveredAt: rec.at,
			State:       StateMissing,
		}
		if ok {
			item.State = observation.State
			item.MergedInto = observation.MergedInto
			// Only work still to come in needs a file list: a merged or missing
			// branch has nothing left to review, and the diff would cost three
			// git calls apiece for an answer nobody reads.
			if observation.State != StateMerged && observation.TargetRef != "" {
				if changes, ok := changedFiles(ctx, repoPath, observation.TargetRef, "refs/heads/"+name); ok {
					item.Files = changes.Files
					item.FilesTotal = changes.Total
					item.Additions = changes.Additions
					item.Deletions = changes.Deletions
				}
			}
		}
		branches = append(branches, item)
	}
	sortBranches(branches)
	return branches, nil
}

// sortBranches puts outstanding work first, newest delivery first within a
// state, so a member scanning the list meets the merge they owe before the ones
// already in.
func sortBranches(branches []Branch) {
	rank := map[string]int{
		StatePending: 0,
		StateUnknown: 1,
		StateMissing: 2,
		StateMerged:  3,
	}
	for i := 1; i < len(branches); i++ {
		for j := i; j > 0; j-- {
			left, right := branches[j-1], branches[j]
			if rank[left.State] < rank[right.State] ||
				(rank[left.State] == rank[right.State] && left.Name <= right.Name) {
				break
			}
			branches[j-1], branches[j] = right, left
		}
	}
}

// Inspect answers where one delivered branch stands, using only read-only git
// queries inside repoPath.
//
// The second return value is false when the question could not be asked at all
// (bad path, not a repository, git failed). Callers must not turn that into a
// state: an unanswered question is not an observation.
func Inspect(ctx context.Context, repoPath, branch string) (Observation, bool) {
	branch = strings.TrimSpace(branch)
	if !usablePath(repoPath) || branch == "" {
		return Observation{}, false
	}

	ref := "refs/heads/" + branch
	if _, err := gitQuery(ctx, repoPath, "rev-parse", "--verify", "--quiet", ref); err != nil {
		// No such local ref. Distinguish "the branch is gone" from "git itself
		// failed" so a broken repository is not reported as a pile of missing
		// branches.
		if exitCode(err) == 1 {
			return Observation{State: StateMissing}, true
		}
		return Observation{}, false
	}

	refs := comparisonRefs(ctx, repoPath, branch)
	compared := 0
	for _, target := range refs {
		compared++
		_, err := gitQuery(ctx, repoPath, "merge-base", "--is-ancestor", ref, target.ref)
		if err == nil {
			return Observation{State: StateMerged, MergedInto: target.name, Target: target.name, TargetRef: target.ref}, true
		}
		if exitCode(err) != 1 {
			return Observation{}, false
		}
		// Not an ancestor. A squash or rebase merge rewrites the commits, so
		// ancestry stays false even though the work is in — compare patches to
		// recognize that instead of reporting a finished merge as outstanding.
		if applied, ok := contentApplied(ctx, repoPath, target.ref, ref); ok && applied {
			return Observation{State: StateUnknown, MergedInto: target.name, Target: target.name, TargetRef: target.ref}, true
		}
	}

	if compared == 0 {
		// Nothing to compare against: the repository has no current branch and
		// no origin HEAD. Reporting pending would claim the branch is unmerged
		// without having checked it.
		return Observation{}, false
	}
	// Outstanding work lands in the first ref we compare against — the branch
	// this folder is on — and that is what the file list is measured from.
	return Observation{State: StatePending, Target: refs[0].name, TargetRef: refs[0].ref}, true
}

type comparisonRef struct {
	name string // short name for display, e.g. "main"
	ref  string // full ref
}

// comparisonRefs lists what a delivered branch should be contained in: the
// branch the repository is checked out on now, and the remote's default branch.
// Both, because the member may have switched away from the branch they will
// merge into.
func comparisonRefs(ctx context.Context, repoPath, branch string) []comparisonRef {
	var refs []comparisonRef
	seen := map[string]bool{}

	add := func(name, full string) {
		if full == "" || seen[full] || name == branch || strings.HasSuffix(name, "/"+branch) {
			return
		}
		seen[full] = true
		refs = append(refs, comparisonRef{name: name, ref: full})
	}

	if head, err := gitQuery(ctx, repoPath, "symbolic-ref", "--short", "HEAD"); err == nil {
		name := strings.TrimSpace(head)
		if name != "" {
			add(name, "refs/heads/"+name)
		}
	}
	if out, err := gitQuery(ctx, repoPath, "symbolic-ref", "-q", "--short", "refs/remotes/origin/HEAD"); err == nil {
		name := strings.TrimSpace(out)
		if short, ok := strings.CutPrefix(name, "origin/"); ok && short != "" {
			add(short, "refs/remotes/origin/"+short)
		}
	}
	return refs
}

// contentApplied reports whether every commit unique to headname is already
// applied on target with a different hash — what a squash or rebase merge
// leaves behind. git cherry prints "- <sha>" for such commits and "+ <sha>" for
// ones still missing.
func contentApplied(ctx context.Context, repoPath, target, headRef string) (bool, bool) {
	out, err := gitQuery(ctx, repoPath, "cherry", target, headRef)
	if err != nil {
		return false, false
	}
	pending, applied := 0, 0
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "+"):
			pending++
		case strings.HasPrefix(line, "-"):
			applied++
		}
	}
	return applied > 0 && pending == 0, true
}

// fileSummary is what one branch would bring into its target.
type fileSummary struct {
	Files     []FileChange
	Total     int
	Additions int
	Deletions int
}

// changedFiles lists what headRef adds on top of where it would land, with the
// line totals of the whole change.
//
// The comparison point is the merge base, not the target tip: a target that moved
// on since the branch was cut would otherwise report the target's own work as
// something this branch changes.
func changedFiles(ctx context.Context, repoPath, targetRef, headRef string) (fileSummary, bool) {
	base, err := gitQuery(ctx, repoPath, "merge-base", targetRef, headRef)
	if err != nil {
		return fileSummary{}, false
	}
	base = strings.TrimSpace(base)
	if base == "" {
		return fileSummary{}, false
	}

	status, err := gitQuery(ctx, repoPath, "diff", "--name-status", "-M", base, headRef)
	if err != nil {
		return fileSummary{}, false
	}
	summary := fileSummary{Files: []FileChange{}}
	for _, line := range strings.Split(status, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) < 2 {
			continue
		}
		// "R100\told\tnew" names the new path: that is the file a reader wants
		// to open afterwards.
		path := fields[len(fields)-1]
		summary.Total++
		if len(summary.Files) < maxListedFiles {
			summary.Files = append(summary.Files, FileChange{Path: path, Status: fileStatus(fields[0])})
		}
	}

	// Line counts come from numstat, which is per file and would need its own
	// rename parsing; only the totals are read, so the rename form does not
	// matter here.
	if numstat, err := gitQuery(ctx, repoPath, "diff", "--numstat", "-M", base, headRef); err == nil {
		for _, line := range strings.Split(numstat, "\n") {
			fields := strings.Split(strings.TrimRight(line, "\r"), "\t")
			if len(fields) < 3 {
				continue
			}
			summary.Additions += atoiOrZero(fields[0])
			summary.Deletions += atoiOrZero(fields[1])
		}
	}
	return summary, true
}

// fileStatus maps git's status letter to the word the UI shows.
func fileStatus(letter string) string {
	switch {
	case strings.HasPrefix(letter, "A"):
		return FileAdded
	case strings.HasPrefix(letter, "M"):
		return FileModified
	case strings.HasPrefix(letter, "D"):
		return FileDeleted
	case strings.HasPrefix(letter, "R"):
		return FileRenamed
	default:
		return FileOther
	}
}

// atoiOrZero reads a numstat column, which is "-" for a binary file.
func atoiOrZero(value string) int {
	n := 0
	for _, r := range value {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
	}
	return n
}

// usablePath rejects anything git must not be run in. Paths reach this package
// from a member's saved folder, so they still have to look like one.
func usablePath(path string) bool {
	if path == "" || !filepath.IsAbs(path) {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// refPrefix is where the daemon records ownership of the branches it delivered.
const refPrefix = "refs/multica/local-state"

// gitQuery runs one git command inside dir and returns its stdout.
func gitQuery(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", &gitError{err: err, stderr: strings.TrimSpace(stderr.String())}
	}
	return stdout.String(), nil
}

// gitError keeps the exit status so callers can tell git's "no" (exit 1, a real
// answer) from git's "failed" (anything else).
type gitError struct {
	err    error
	stderr string
}

func (e *gitError) Error() string {
	if e.stderr == "" {
		return e.err.Error()
	}
	return e.stderr
}

func (e *gitError) Unwrap() error { return e.err }

// exitCode returns the process exit code, or -1 when the command never ran.
func exitCode(err error) int {
	var ge *gitError
	if !errors.As(err, &ge) {
		return -1
	}
	var exitErr *exec.ExitError
	if errors.As(ge.err, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}
