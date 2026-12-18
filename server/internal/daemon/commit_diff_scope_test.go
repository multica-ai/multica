package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func productRoot(t *testing.T) string {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}
func childRepo(t *testing.T, root, name string) string {
	dest := filepath.Join(root, name)
	if err := os.Rename(commitTestRepo(t), dest); err != nil {
		t.Fatal(err)
	}
	return dest
}
func startProduct(t *testing.T, root string) *commitDiffRecorder {
	r := newCommitDiffRecorder()
	t.Cleanup(r.close)
	r.recordLocal(t.Context(), &localDirectoryAssignment{AbsPath: root})
	return r
}

func TestCommitDiffProduct(t *testing.T) {
	root := productRoot(t)
	api := childRepo(t, root, "api")
	web := childRepo(t, root, "web")
	childRepo(t, root, "clean")
	if err := os.Mkdir(filepath.Join(root, "services"), 0700); err != nil {
		t.Fatal(err)
	}
	childRepo(t, root, "services/nested")
	if runtime.GOOS != "windows" {
		if err := os.Symlink(commitTestRepo(t), filepath.Join(root, "link")); err != nil {
			t.Fatal(err)
		}
	}
	commitTestWrite(t, api, "old", "pre-existing\n")
	r := startProduct(t, root)
	if len(r.repos) != 3 {
		t.Fatal(r.repos)
	}
	commitTestWrite(t, api, "file.txt", "api change\n")
	commitTestCommit(t, api)
	commitTestWrite(t, web, "file.txt", "web change\n")
	r.recordBaseline(web, true)
	out := r.results(t.Context(), true)
	b, _ := json.Marshal(out)
	if len(out) != 2 || out[0]["repository"] != "api" || out[1]["repository"] != "web" || !strings.Contains(string(b), "+api change") || !strings.Contains(string(b), "+web change") || strings.Contains(string(b), "pre-existing") {
		t.Fatal(string(b))
	}
}

func TestCommitDiffNewRepositories(t *testing.T) {
	root := productRoot(t)
	existing := filepath.Join(root, "existing")
	if err := os.Mkdir(existing, 0700); err != nil {
		t.Fatal(err)
	}
	commitTestWrite(t, existing, "old", "old contents")
	r := startProduct(t, root)
	commitTestGit(t, existing, "init")
	commitTestGit(t, root, "clone", "--local", commitTestRepo(t), "clone")
	commitTestGit(t, root, "init", "fresh")
	commitTestWrite(t, filepath.Join(root, "fresh"), "app", "brand new")
	commitTestGit(t, root, "clone", "--local", commitTestRepo(t), "registered")
	registered := filepath.Join(root, "registered")
	r.recordBaseline(registered, false)
	commitTestWrite(t, registered, "later", "registered patch")
	out := r.results(t.Context(), true)
	if len(out) != 4 {
		t.Fatal(out)
	}
	for _, i := range []int{0, 1, 2} {
		if out[i]["scope_error"] != "new" || len(out[i]["changes"].([]map[string]any)) != 0 {
			t.Fatal(out[i])
		}
	}
	b, _ := json.Marshal(out)
	if strings.Contains(string(b), "brand new") || !strings.Contains(string(b), "+registered patch") || strings.Contains(string(b), "old contents") || strings.Contains(string(b), "original") {
		t.Fatal(string(b))
	}
}

func TestCommitDiffRenamedFolderHasNoBaseline(t *testing.T) {
	root := productRoot(t)
	old := filepath.Join(root, "documents")
	if err := os.Mkdir(old, 0700); err != nil {
		t.Fatal(err)
	}
	commitTestWrite(t, old, "old.txt", "pre-existing local content")
	r := startProduct(t, root)
	if err := os.Rename(old, filepath.Join(root, "sdk")); err != nil {
		t.Fatal(err)
	}
	commitTestGit(t, root, "init", "sdk")
	out := r.results(t.Context(), true)
	if len(out) != 1 || out[0]["scope_error"] != "new" || len(out[0]["changes"].([]map[string]any)) != 0 {
		t.Fatal(out)
	}
}

func TestCommitDiffIgnoredSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink privileges vary")
	}
	root := productRoot(t)
	app := childRepo(t, root, "app")
	for _, name := range []string{"kept", "removed"} {
		if err := os.Symlink("missing-target", filepath.Join(app, name)); err != nil {
			t.Fatal(err)
		}
	}
	r := startProduct(t, root)
	commitTestWrite(t, app, ".gitignore", "kept\nremoved\n")
	if err := os.Remove(filepath.Join(app, "removed")); err != nil {
		t.Fatal(err)
	}
	out := r.results(t.Context(), true)
	if len(out) != 1 {
		t.Fatal(out)
	}
	changes := out[0]["changes"].([]map[string]any)
	if len(changes) != 2 || changes[0]["path"] != ".gitignore" || changes[1]["path"] != "removed" || changes[1]["kind"] != "delete" {
		t.Fatal(changes)
	}
}

func TestCommitDiffUnbornBaseline(t *testing.T) {
	root := productRoot(t)
	commitTestGit(t, root, "init", "app")
	app := filepath.Join(root, "app")
	commitTestWrite(t, app, "before", "already here")
	r := startProduct(t, root)
	commitTestWrite(t, app, "after", "new content")
	commitTestGit(t, app, "add", "-A")
	commitTestGit(t, app, "-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "commit", "-m", "first")
	out := r.results(t.Context(), true)
	b, _ := json.Marshal(out)
	if len(out) != 1 || !strings.Contains(string(b), "+new content") || strings.Contains(string(b), "already here") {
		t.Fatal(string(b))
	}
}

func TestCommitDiffProductReplacement(t *testing.T) {
	root := productRoot(t)
	app := childRepo(t, root, "app")
	r := startProduct(t, root)
	if err := os.Rename(filepath.Join(app, ".git"), filepath.Join(t.TempDir(), "old")); err != nil {
		t.Fatal(err)
	}
	commitTestGit(t, app, "init")
	out := r.results(t.Context(), true)
	if len(out) != 1 || out[0]["scope_error"] != "repository" {
		t.Fatal(out)
	}
}

func TestCommitDiffProductLimitAndCancellation(t *testing.T) {
	root := productRoot(t)
	for i := 0; i <= commitDiffMaxRepos; i++ {
		childRepo(t, root, fmt.Sprintf("repo%d", i))
	}
	r := startProduct(t, root)
	if len(r.repos) != commitDiffMaxRepos || !r.repositoriesOmitted {
		t.Fatal(len(r.repos))
	}
	out := r.results(t.Context(), true)
	if len(out) != 1 || out[0]["repositories_omitted"] != true || out[0]["scope_error"] != "limit" {
		t.Fatal(out)
	}
	stopped := newCommitDiffRecorder()
	defer stopped.close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	stopped.recordLocal(ctx, &localDirectoryAssignment{AbsPath: root})
	if !stopped.scanFailed || len(stopped.repos) > 0 {
		t.Fatal("cancelled baseline")
	}
}

func TestCommitDiffProductBudget(t *testing.T) {
	root := productRoot(t)
	big := childRepo(t, root, "a-big")
	small := childRepo(t, root, "z-small")
	childRepo(t, root, "clean")
	r := startProduct(t, root)
	for i := 0; i < 6; i++ {
		commitTestWrite(t, big, fmt.Sprintf("large%d", i), strings.Repeat("x", 60000))
	}
	commitTestWrite(t, small, "small", "small patch")
	out := r.results(t.Context(), true)
	if len(out) != 2 || out[0]["repository"] != "a-big" || out[0]["truncated"] != true || out[1]["truncated"] == true {
		t.Fatal("missing or reordered repository")
	}
	used := 0
	for _, result := range out {
		for _, change := range result["changes"].([]map[string]any) {
			patch, _ := change["diff"].(string)
			used += len(patch)
			if result["repository"] == "z-small" && !strings.Contains(patch, "+small patch") {
				t.Fatal("small repository starved")
			}
		}
	}
	if used < 240000 || used > commitDiffMaxBytes {
		t.Fatalf("budget not redistributed: %d", used)
	}
}

func TestCommitDiffSharesBudgetPerRepository(t *testing.T) {
	// A repository with two comparisons still gets a single share.
	var limits []int
	take := func(_ context.Context, limit *int) {
		limits = append(limits, *limit)
		*limit = 0
	}
	groups := []*repoPatches{
		{files: 10, comparisons: []func(context.Context, *int){take}},
		{files: 3, comparisons: []func(context.Context, *int){take, take}},
		{files: 7, comparisons: []func(context.Context, *int){take}},
	}
	fillPatches(t.Context(), groups, 120)
	if fmt.Sprint(limits) != "[30 10 40 40]" {
		t.Fatal(limits)
	}
}
