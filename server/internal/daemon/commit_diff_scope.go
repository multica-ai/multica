package daemon

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Only direct children of an in-place non-Git mount qualify.
type diffMount struct {
	root string
	info os.FileInfo
}

func (r *commitDiffRecorder) recordLocal(ctx context.Context, local *localDirectoryAssignment) {
	r.inPlace = local != nil && !local.UsesWorktree()
	if !r.inPlace {
		return
	}
	root, err := filepath.EvalSymlinks(local.AbsPath)
	if err != nil {
		return
	}
	for dir := root; ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); !os.IsNotExist(err) {
			r.record(local.AbsPath)
			return
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return
	}
	r.mount = &diffMount{root: root, info: info}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	r.discover(ctx, true)
}

func sameDirectory(path string, before os.FileInfo) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir() && os.SameFile(info, before)
}

func (r *commitDiffRecorder) discover(ctx context.Context, start bool) {
	m := r.mount
	if m == nil {
		return
	}
	if !sameDirectory(m.root, m.info) || ctx.Err() != nil {
		r.scanFailed = true
		return
	}
	entries, err := os.ReadDir(m.root)
	if err != nil {
		r.scanFailed = true
		return
	}
	var candidates []commitRepo
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || name == ".multica" || name == ".agent_context" || name == "node_modules" {
			continue
		}
		if ctx.Err() != nil {
			r.scanFailed = true
			break
		}
		root := filepath.Join(m.root, name)
		if _, ok := r.repos[root]; ok {
			continue
		}
		marker, err := os.Lstat(filepath.Join(root, ".git"))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			r.scanFailed = true
			continue
		}
		if !marker.IsDir() && !marker.Mode().IsRegular() {
			continue
		}
		if len(r.repos)+len(candidates) >= commitDiffMaxRepos {
			r.repositoriesOmitted = true
			break
		}
		info, err := os.Lstat(root)
		if err != nil || !info.IsDir() {
			r.scanFailed = true
			continue
		}
		candidates = append(candidates, commitRepo{root: root, scope: ".", childRoot: info, marker: marker})
	}
	var wg sync.WaitGroup
	jobs := make(chan *commitRepo, len(candidates))
	for i := range candidates {
		jobs <- &candidates[i]
	}
	close(jobs)
	for range min(2, len(candidates)) {
		wg.Go(func() {
			for repo := range jobs {
				repo.prepareChild(ctx, start)
			}
		})
	}
	wg.Wait()
	for _, repo := range candidates {
		r.repos[repo.root] = repo
	}
}

func (repo *commitRepo) prepareChild(parent context.Context, start bool) {
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	root, err, _ := commitGit(ctx, repo.root, 4096, "rev-parse", "--show-toplevel")
	if err != nil || filepath.Clean(strings.TrimSuffix(string(root), "\n")) != repo.root {
		repo.problem = "repository"
		return
	}
	if start {
		repo.captureStart(ctx, true)
		return
	}
	// A new path can be a renamed directory with pre-existing content.
	// Never infer an empty baseline, even for a repository without commits.
	repo.problem = "new"
}

func unborn(ctx context.Context, root string) bool {
	ref, err, _ := commitGit(ctx, root, 4096, "symbolic-ref", "-q", "HEAD")
	if err != nil || !strings.HasPrefix(string(ref), "refs/heads/") {
		return false
	}
	_, err, _ = commitGit(ctx, root, 128, "show-ref", "--verify", "--quiet", strings.TrimSpace(string(ref)))
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 1
}

func (repo commitRepo) validChild() bool {
	if !sameDirectory(repo.root, repo.childRoot) {
		return false
	}
	marker, err := os.Lstat(filepath.Join(repo.root, ".git"))
	return err == nil && os.SameFile(marker, repo.marker)
}

func (r *commitDiffRecorder) results(ctx context.Context, includeWorktree bool) []map[string]any {
	r.mu.Lock()
	if includeWorktree {
		r.discover(ctx, false)
	}
	repos := make([]commitRepo, 0, len(r.repos))
	for _, repo := range r.repos {
		repos = append(repos, repo)
	}
	omitted := r.repositoriesOmitted
	r.mu.Unlock()
	sort.Slice(repos, func(i, j int) bool { return repos[i].root < repos[j].root })
	inputs := collectRunDiffs(ctx, repos, includeWorktree)
	if r.mount != nil {
		visible := inputs[:0]
		for _, input := range inputs {
			changes, _ := input["changes"].([]map[string]any)
			if len(changes) > 0 || input["branch_changed"] == true || input["unavailable"] == true || input["truncated"] == true {
				visible = append(visible, input)
			}
		}
		inputs = visible
		if r.scanFailed || (omitted && len(inputs) == 0) {
			status := unavailableDiff(commitRepo{root: r.mount.root}, diffWorktree)
			if r.scanFailed {
				status["scope_error"] = "mount"
			} else {
				status["scope_error"] = "limit"
			}
			inputs = append(inputs, status)
		}
	}
	if omitted {
		for _, input := range inputs {
			input["repositories_omitted"] = true
		}
	}
	return inputs
}
