package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/internal/daemon/repocache"
)

func commitFileForGC(t *testing.T, dir, name, content, msg string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForGC(t, dir, "add", name)
	runGitForGC(t, dir, "-c", "commit.gpgsign=false", "commit", "-m", msg)
}

// squashMergeIntoRemote lands the net change of the checkout's branch on the
// remote's main as one squash commit, the way GitHub's "Squash and merge"
// does, without ever creating a remote branch for the PR.
func squashMergeIntoRemote(t *testing.T, remoteDir, checkoutDir string) {
	t.Helper()
	branch := strings.TrimSpace(runGitOutputForGC(t, checkoutDir, "symbolic-ref", "--short", "HEAD"))
	squashMergeBranchIntoRemote(t, remoteDir, checkoutDir, branch)
}

func squashMergeBranchIntoRemote(t *testing.T, remoteDir, checkoutDir, branch string) {
	t.Helper()
	runGitForGC(t, remoteDir, "fetch", checkoutDir, branch)
	runGitForGC(t, remoteDir, "merge", "--squash", "FETCH_HEAD")
	runGitForGC(t, remoteDir, "-c", "commit.gpgsign=false", "commit", "-m", "squash: PR")
}

func newSquashTestCheckout(t *testing.T, wsID string, partial, isolated bool) (remoteDir, barePath string, cache *repocache.Cache, checkout string) {
	t.Helper()
	d := newGCTestDaemon(t, http.NewServeMux())
	remoteDir = t.TempDir()
	runGitForGC(t, remoteDir, "init", "-b", "main")
	runGitForGC(t, remoteDir, "config", "uploadpack.allowFilter", "true")
	commitFileForGC(t, remoteDir, "README.md", "hello\n", "initial")
	commitFileForGC(t, remoteDir, "src/shared.go", "package src\n\n// v1\n", "shared")

	cache = repocache.New(filepath.Join(d.cfg.WorkspacesRoot, reposDirName), slog.New(slog.NewTextHandler(io.Discard, nil)))
	cache.SetPartialClone(partial)
	remoteURL := remoteDir
	if partial {
		remoteURL = "file://" + remoteDir
	}
	if err := cache.Sync(wsID, []repocache.RepoInfo{{URL: remoteURL}}); err != nil {
		t.Fatalf("cache.Sync: %v", err)
	}
	barePath = cache.Lookup(wsID, remoteURL)
	if barePath == "" {
		t.Fatal("expected bare repo cache")
	}
	res, err := cache.CreateWorktree(repocache.WorktreeParams{
		WorkspaceID:         wsID,
		RepoURL:             remoteURL,
		WorkDir:             t.TempDir(),
		AgentName:           "lambda",
		TaskID:              "11111111-1111-1111-1111-111111111111",
		IsolatedGitMetadata: isolated,
	})
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	return remoteDir, barePath, cache, res.Path
}

func headSHAForGC(t *testing.T, dir string) string {
	t.Helper()
	return strings.TrimSpace(runGitOutputForGC(t, dir, "rev-parse", "HEAD"))
}

func knownMergedPRs(heads ...string) mergedPRHeads {
	return func(context.Context) []string { return heads }
}

func assertCheckoutState(t *testing.T, checkout string, merged mergedPRHeads, want checkoutGitState) {
	t.Helper()
	if got := inspectCheckoutGitState(context.Background(), checkout, merged); got != want {
		t.Fatalf("state = %s, want %s", got, want)
	}
}

// GitHub #12832: a branch with several commits is pushed, squash-merged and
// deleted. Git alone cannot tell; the merged pull request's last commit can,
// also for a checkout that stopped at an earlier commit of the pull request,
// and whatever main does to the same files afterwards.
func TestInspectCheckoutGitState_SquashMergedPR(t *testing.T) {
	t.Parallel()

	remoteDir, barePath, cache, checkout := newSquashTestCheckout(t, "ws-squash", false, false)
	fetch := func() {
		t.Helper()
		if err := cache.Fetch(barePath); err != nil {
			t.Fatalf("cache.Fetch: %v", err)
		}
	}
	branch := strings.TrimSpace(runGitOutputForGC(t, checkout, "symbolic-ref", "--short", "HEAD"))
	commitFileForGC(t, checkout, "feature.txt", "one\n", "feat: part 1")
	commitFileForGC(t, checkout, "feature.txt", "one\ntwo\n", "feat: part 2")
	commitFileForGC(t, checkout, "src/shared.go", "package src\n\n// v2\n", "feat: part 3")
	merged := knownMergedPRs(headSHAForGC(t, checkout))

	runGitForGC(t, checkout, "push", "origin", "HEAD:refs/heads/"+branch)
	assertCheckoutState(t, checkout, nil, checkoutStatePushedUnmerged)

	squashMergeIntoRemote(t, remoteDir, checkout)
	runGitForGC(t, remoteDir, "branch", "-D", branch)
	fetch()
	assertCheckoutState(t, checkout, nil, checkoutStateUnpushed)
	assertCheckoutState(t, checkout, knownMergedPRs("--all", "HEAD", "1111111111111111111111111111111111111111"), checkoutStateUnpushed)
	assertCheckoutState(t, checkout, merged, checkoutStateMerged)

	commitFileForGC(t, remoteDir, "src/shared.go", "package src\n\n// v1\n", "main reverts part of the PR")
	fetch()
	assertCheckoutState(t, checkout, merged, checkoutStateMerged)

	runGitForGC(t, checkout, "reset", "--hard", "HEAD~1")
	assertCheckoutState(t, checkout, merged, checkoutStateMerged)

	// Work after the last push is on no remote, whichever file it touches.
	commitFileForGC(t, checkout, "followup.txt", "new work\n", "feat: follow-up")
	assertCheckoutState(t, checkout, merged, checkoutStateUnpushed)
}

// Local commits that were never pushed, and leave no trace in the files, are
// still work that exists only here.
func TestInspectCheckoutGitState_NetZeroLocalCommitsAreUnpushed(t *testing.T) {
	t.Parallel()

	_, _, _, checkout := newSquashTestCheckout(t, "ws-net-zero", false, false)
	merged := knownMergedPRs("1111111111111111111111111111111111111111")
	commitFileForGC(t, checkout, "src/shared.go", "package src\n\n// experiment\n", "experiment")
	commitFileForGC(t, checkout, "src/shared.go", "package src\n\n// v1\n", "undo experiment")
	assertCheckoutState(t, checkout, merged, checkoutStateUnpushed)
}

// A commit on main that looks like the local one is not proof that the local
// one was pushed: Git's patch comparison ignores whitespace, for example.
func TestInspectCheckoutGitState_SimilarCommitOnMainIsNotProof(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		isolated, side bool
	}{
		{name: "linked current branch"},
		{name: "isolated current branch", isolated: true},
		{name: "isolated other branch", isolated: true, side: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			remoteDir, barePath, cache, checkout := newSquashTestCheckout(t, "ws-similar", false, tc.isolated)
			taskBranch := strings.TrimSpace(runGitOutputForGC(t, checkout, "symbolic-ref", "--short", "HEAD"))
			if tc.side {
				runGitForGC(t, checkout, "checkout", "-b", "side")
			}
			commitFileForGC(t, checkout, "app.py", "print(\"a b\")\n", "local only")
			commitFileForGC(t, remoteDir, "app.py", "print(\"ab\")\n", "independent commit")
			if err := cache.Fetch(barePath); err != nil {
				t.Fatalf("cache.Fetch: %v", err)
			}
			if tc.isolated {
				runGitForGC(t, checkout, "fetch", "origin")
			}
			if out := runGitOutputForGC(t, checkout, "cherry", "origin/main", "HEAD"); !strings.HasPrefix(out, "- ") {
				t.Fatalf("git cherry = %q, want the fixture to match", out)
			}
			if tc.side {
				runGitForGC(t, checkout, "checkout", taskBranch)
			}
			assertCheckoutState(t, checkout, nil, checkoutStateUnpushed)
		})
	}
}

// Files left in worktree/ without Git metadata cannot be shown to be delivered,
// so they stay until they expire. An empty directory holds nothing.
func TestGC_WorktreeWithoutGitMetadata(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		file        bool
		idle        time.Duration
		wantRemoved bool
	}{
		{name: "files over quota", file: true, idle: time.Hour},
		{name: "files expired", file: true, idle: 48 * time.Hour, wantRemoved: true},
		{name: "empty over quota", idle: time.Hour, wantRemoved: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := newGCTestDaemon(t, gcParentServer(map[string]any{
				"id": "issue1", "found": true, "status": "done", "category": "done", "updated_at": time.Now().Add(-tc.idle),
			}, nil))
			d.cfg.GCTTL = DefaultGCTTL
			d.cfg.GCArtifactTTL = 0
			taskDir := createTaskDir(t, d.cfg.WorkspacesRoot, "ws1", "task1", &execenv.GCMeta{
				Kind: execenv.GCKindIssue, WorkspaceID: "ws1", IssueID: "issue1", TaskID: "task1", CompletedAt: time.Now().Add(-tc.idle),
			})
			worktree := filepath.Join(taskDir, execenv.LocalWorktreeDirName)
			if err := os.MkdirAll(worktree, 0o755); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(taskDir, "logs", "run.log"), 16)
			if tc.file {
				writeFile(t, filepath.Join(worktree, "work.txt"), 16)
			}
			if _, _, safe := classifyTaskStorageSafety(context.Background(), taskDir, nil); safe == tc.file {
				t.Fatalf("storage report safe = %v, want %v", safe, !tc.file)
			}
			d.RunManualGC(context.Background(), ManualGCOptions{HasMaxBytes: true, MaxBytes: 1})
			if _, err := os.Stat(worktree); (err != nil) != tc.wantRemoved {
				t.Fatalf("worktree removed = %v, want %v", err != nil, tc.wantRemoved)
			}
		})
	}
}

// Most reported commits were never in this cache. Looking for them must not
// make a partial clone (the default) fetch them, which the remote here would
// allow.
func TestInspectCheckoutGitState_MergedPRLookupNeverFetches(t *testing.T) {
	t.Parallel()

	remoteDir, barePath, cache, checkout := newSquashTestCheckout(t, "ws-squash-partial", true, false)
	runGitForGC(t, remoteDir, "config", "uploadpack.allowAnySHA1InWant", "true")
	commitFileForGC(t, checkout, "feature.txt", "one\n", "feat: part 1")
	commitFileForGC(t, checkout, "feature.txt", "one\ntwo\n", "feat: part 2")
	prHead := headSHAForGC(t, checkout)
	squashMergeIntoRemote(t, remoteDir, checkout)
	if err := cache.Fetch(barePath); err != nil {
		t.Fatalf("cache.Fetch: %v", err)
	}
	if !strings.Contains(runGitOutputForGC(t, checkout, "config", "--get-regexp", `^remote\..*\.promisor$`), "true") {
		t.Fatal("expected partial clone")
	}
	commitFileForGC(t, remoteDir, "other.txt", "other\n", "another PR, never fetched")
	remoteOnly := headSHAForGC(t, remoteDir)

	assertCheckoutState(t, checkout, knownMergedPRs(remoteOnly, prHead), checkoutStateMerged)
	assertCheckoutState(t, checkout, knownMergedPRs(remoteOnly), checkoutStateUnpushed)
	if objects := runGitOutputForGC(t, barePath, "cat-file", "--batch-all-objects", "--batch-check"); strings.Contains(objects, remoteOnly) {
		t.Fatal("inspection fetched a commit from the promisor remote")
	}
}

// gcParentServer answers every GC lookup with the same parent record and the
// given merged pull request commits.
func gcParentServer(parent map[string]any, heads []string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req WorkspaceGCCheckRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		items := []any{parent}
		resp := map[string]any{"issues": items, "chat_sessions": items, "autopilot_runs": items, "tasks": items}
		if req.IncludeMergedPRHeads {
			resp["merged_pr_heads"] = heads
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
}

// Local work done after a squash merge must survive an early cleanup even when
// it leaves the files looking landed: GC used to be able to match any of these
// against main.
func TestGC_KeepsUnpushedWorkAfterSquashMerge(t *testing.T) {
	t.Parallel()
	const v1, v2 = "package src\n\n// v1\n", "package src\n\n// v2\n"
	afterMerge := map[string]func(t *testing.T, checkout string){
		"nothing": nil,
		"undo B": func(t *testing.T, checkout string) {
			commitFileForGC(t, checkout, "src/shared.go", v1, "undo B locally")
		},
		"experiment and restore": func(t *testing.T, checkout string) {
			commitFileForGC(t, checkout, "src/shared.go", "package src\n\n// experiment\n", "experiment")
			commitFileForGC(t, checkout, "src/shared.go", v2, "restore")
		},
		"undo B inside a merge of main": func(t *testing.T, checkout string) {
			runGitForGC(t, checkout, "merge", "--no-commit", "--no-ff", "origin/main")
			if err := os.WriteFile(filepath.Join(checkout, "src/shared.go"), []byte(v1), 0o644); err != nil {
				t.Fatal(err)
			}
			runGitForGC(t, checkout, "-c", "commit.gpgsign=false", "commit", "-am", "merge main, dropping B")
		},
	}
	for _, mode := range []struct {
		name           string
		isolated, side bool
	}{
		{name: "linked current branch"},
		{name: "isolated current branch", isolated: true},
		{name: "isolated other branch", isolated: true, side: true},
	} {
		for name, work := range afterMerge {
			t.Run(mode.name+"/"+name, func(t *testing.T) {
				t.Parallel()
				remote, bare, cache, checkout := newSquashTestCheckout(t, "ws-after-squash", false, mode.isolated)
				taskBranch := strings.TrimSpace(runGitOutputForGC(t, checkout, "symbolic-ref", "--short", "HEAD"))
				if mode.side {
					runGitForGC(t, checkout, "checkout", "-b", "side")
				}
				commitFileForGC(t, checkout, "a.txt", "A\n", "add A")
				// B takes two commits, so its squash matches neither patch.
				commitFileForGC(t, checkout, "src/shared.go", "package src\n\n// draft\n", "start B")
				commitFileForGC(t, checkout, "src/shared.go", v2, "finish B")
				prHead := headSHAForGC(t, checkout)
				// A also lands on its own, so undoing B leaves a net change
				// that main has seen before.
				commitFileForGC(t, remote, "a.txt", "A\n", "land A independently")
				squashMergeIntoRemote(t, remote, checkout)
				if err := cache.Fetch(bare); err != nil {
					t.Fatal(err)
				}
				if mode.isolated {
					runGitForGC(t, checkout, "fetch", "origin")
				}
				if work != nil {
					work(t, checkout)
				}
				if mode.side {
					runGitForGC(t, checkout, "checkout", taskBranch)
				}

				d := newGCTestDaemon(t, gcParentServer(map[string]any{"id": "issue1", "found": true, "status": "in_progress", "category": "started"}, []string{prHead}))
				d.cfg.GCTTL = time.Hour
				d.cfg.GCUnchangedCheckoutTTL = time.Hour
				d.cfg.GCArtifactTTL = 0
				d.cfg.GCRepoMaintenanceEnabled = false
				taskDir := createTaskDir(t, d.cfg.WorkspacesRoot, "ws1", "task1", &execenv.GCMeta{
					Kind: execenv.GCKindIssue, WorkspaceID: "ws1", IssueID: "issue1", TaskID: "task1",
					CompletedAt: time.Now().Add(-48 * time.Hour),
				})
				moved := filepath.Join(taskDir, "workdir", "repo")
				if err := os.MkdirAll(filepath.Dir(moved), 0o755); err != nil {
					t.Fatal(err)
				}
				if mode.isolated {
					if err := os.Rename(checkout, moved); err != nil {
						t.Fatal(err)
					}
				} else {
					runGitForGC(t, bare, "worktree", "move", checkout, moved)
				}
				d.runGC(context.Background())
				_, err := os.Stat(moved)
				if kept, want := err == nil, work != nil; kept != want {
					t.Fatalf("checkout kept = %v, want %v", kept, want)
				}
			})
		}
	}
}

// The two ways a checkout goes away, for every kind of run. Past its retention
// it is removed whatever it holds. Before that, or under disk pressure, it is
// removed only when all of its work is known to be pushed.
func TestGC_ExpiryAndEarlyCleanupByRunKind(t *testing.T) {
	t.Parallel()
	const day = 24 * time.Hour
	const prHead, unpushed, dirty = "merged PR", "unpushed", "dirty"
	open := map[string]any{"status": "in_progress", "category": "started"}
	done := map[string]any{"status": "done", "category": "done"}
	for _, tc := range []struct {
		name    string
		kind    execenv.GCMetaKind
		parent  map[string]any
		idle    time.Duration
		quota   bool
		dir     string
		removed []string
	}{
		{name: "open issue in its first day", kind: execenv.GCKindIssue, parent: open, idle: time.Hour},
		{name: "open issue after a day", kind: execenv.GCKindIssue, parent: open, idle: 2 * day, removed: []string{prHead}},
		{name: "open issue expired", kind: execenv.GCKindIssue, parent: open, idle: 15 * day, removed: []string{prHead, unpushed, dirty}},
		{name: "open issue over quota", kind: execenv.GCKindIssue, parent: open, idle: time.Hour, quota: true, removed: []string{prHead}},
		{name: "done issue expired", kind: execenv.GCKindIssue, parent: done, idle: 2 * day, removed: []string{prHead, unpushed, dirty}},
		{name: "done issue over quota", kind: execenv.GCKindIssue, parent: done, idle: time.Hour, quota: true, removed: []string{prHead}},
		{name: "done issue over quota, undelivered worktree", kind: execenv.GCKindIssue, parent: done, idle: time.Hour, quota: true, dir: execenv.LocalWorktreeDirName, removed: []string{prHead}},
		{name: "active chat", kind: execenv.GCKindChat, parent: map[string]any{"status": "active"}, idle: 60 * day, removed: []string{prHead}},
		{name: "active chat over quota", kind: execenv.GCKindChat, parent: map[string]any{"status": "active"}, idle: time.Hour, quota: true, removed: []string{prHead}},
		{name: "archived chat expired", kind: execenv.GCKindChat, parent: map[string]any{"status": "archived"}, idle: 2 * day, removed: []string{prHead, unpushed, dirty}},
		{name: "finished autopilot run", kind: execenv.GCKindAutopilotRun, parent: map[string]any{"status": "completed"}, idle: time.Minute, removed: []string{prHead, unpushed, dirty}},
		{name: "finished quick create", kind: execenv.GCKindQuickCreate, parent: map[string]any{"status": "completed"}, idle: time.Minute, removed: []string{prHead, unpushed, dirty}},
		{name: "doc in its first day", kind: execenv.GCKindDoc, idle: time.Hour},
		{name: "doc over quota", kind: execenv.GCKindDoc, idle: time.Hour, quota: true, removed: []string{prHead}},
		{name: "doc expired", kind: execenv.GCKindDoc, idle: 2 * day, removed: []string{prHead, unpushed, dirty}},
	} {
		for _, work := range []string{prHead, unpushed, dirty} {
			t.Run(tc.name+"/"+work, func(t *testing.T) {
				t.Parallel()
				repo := createGCGitRepo(t)
				remote := filepath.Join(t.TempDir(), "remote.git")
				runGitForGC(t, "", "init", "--bare", remote)
				runGitForGC(t, repo, "remote", "add", "origin", remote)
				runGitForGC(t, repo, "push", "-u", "origin", "main")
				runGitForGC(t, repo, "checkout", "-b", "agent/task")
				var heads []string
				if work == dirty {
					if err := os.WriteFile(filepath.Join(repo, "work.txt"), []byte("work\n"), 0o644); err != nil {
						t.Fatal(err)
					}
				} else {
					commitFileForGC(t, repo, "work.txt", "work\n", "part 1")
					commitFileForGC(t, repo, "work.txt", "work\nmore\n", "part 2")
				}
				if work == prHead {
					heads = []string{headSHAForGC(t, repo)}
				}

				parent := map[string]any{"id": "parent1", "found": true, "updated_at": time.Now().Add(-tc.idle)}
				for k, v := range tc.parent {
					parent[k] = v
				}
				d := newGCTestDaemon(t, gcParentServer(parent, heads))
				d.cfg.GCTTL = DefaultGCTTL
				d.cfg.GCCompletedTaskTTL = DefaultGCCompletedTaskTTL
				d.cfg.GCUnchangedCheckoutTTL = DefaultGCUnchangedCheckoutTTL
				d.cfg.GCIdleChatCheckoutTTL = DefaultGCIdleChatCheckoutTTL
				d.cfg.GCArtifactTTL = 0
				taskDir := createTaskDir(t, d.cfg.WorkspacesRoot, "ws1", "task1", &execenv.GCMeta{
					Kind: tc.kind, WorkspaceID: "ws1", TaskID: "parent1", IssueID: "parent1", ChatSessionID: "parent1",
					AutopilotRunID: "parent1", DocID: "parent1", CompletedAt: time.Now().Add(-tc.idle),
				})
				checkout := filepath.Join(taskDir, "workdir", "repo")
				if tc.dir != "" {
					checkout = filepath.Join(taskDir, tc.dir)
				}
				if err := os.MkdirAll(filepath.Dir(checkout), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(repo, checkout); err != nil {
					t.Fatal(err)
				}
				opts := ManualGCOptions{HasMaxBytes: true}
				if tc.quota {
					opts.MaxBytes = 1
				}
				d.RunManualGC(context.Background(), opts)
				_, err := os.Stat(checkout)
				if removed, want := err != nil, slices.Contains(tc.removed, work); removed != want {
					t.Fatalf("checkout removed = %v, want %v", removed, want)
				}
			})
		}
	}
}

// One lookup serves every checkout of a workspace, a failed one is not
// repeated per checkout, and a server without the field changes nothing.
func TestMergedPRHeadsFor(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   []string
	}{
		{"reported", http.StatusOK, `{"merged_pr_heads":["abc"]}`, []string{"abc"}},
		{"older server without the field", http.StatusOK, `{"chat_sessions":[],"autopilot_runs":[],"tasks":[]}`, nil},
		{"older server without the route", http.StatusNotFound, "404 page not found\n", nil},
		{"failing server", http.StatusInternalServerError, `{"error":"boom"}`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var requests atomic.Int32
			d := newGCTestDaemon(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			for i := range 3 {
				taskDir := createTaskDir(t, d.cfg.WorkspacesRoot, "ws1", fmt.Sprintf("task%d", i), nil)
				if got := d.mergedPRHeadsFor(taskDir)(context.Background()); !slices.Equal(got, tc.want) {
					t.Fatalf("heads = %v, want %v", got, tc.want)
				}
			}
			if got := requests.Load(); got != 1 {
				t.Fatalf("server asked %d times, want 1", got)
			}
		})
	}
}

// Once an answer is too old to reuse, a failed refresh must not bring it back.
func TestMergedPRHeadsFor_FailedRefreshDropsOldAnswer(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	d := newGCTestDaemon(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	taskDir := createTaskDir(t, d.cfg.WorkspacesRoot, "ws1", "task1", nil)
	d.mergedPRHeads.byWorkspace = map[string]mergedPRHeadsEntry{
		"ws1": {heads: []string{"old"}, checked: time.Now().Add(-mergedPRHeadsTTL - time.Minute)},
	}
	for range 2 {
		if got := d.mergedPRHeadsFor(taskDir)(context.Background()); got != nil {
			t.Fatalf("heads = %v, want none", got)
		}
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("server asked %d times, want 1", got)
	}
}

// A repository can be told locally that a commit has other parents than the
// ones it was created with. That must not make work that was never pushed look
// reachable from main or from a merged pull request.
func TestInspectCheckoutGitState_RewrittenParentsAreNotProof(t *testing.T) {
	t.Parallel()
	for _, mode := range []struct {
		name           string
		isolated, side bool
	}{
		{name: "linked current branch"},
		{name: "isolated current branch", isolated: true},
		{name: "isolated other branch", isolated: true, side: true},
	} {
		for _, method := range []string{"replace", "grafts file"} {
			for _, child := range []string{"merged PR", "main"} {
				t.Run(mode.name+"/"+method+"/"+child, func(t *testing.T) {
					t.Parallel()
					remote, bare, cache, checkout := newSquashTestCheckout(t, "ws-rewritten", false, mode.isolated)
					taskBranch := strings.TrimSpace(runGitOutputForGC(t, checkout, "symbolic-ref", "--short", "HEAD"))
					if mode.side {
						runGitForGC(t, checkout, "checkout", "-b", "side")
					}
					commitFileForGC(t, checkout, "a.txt", "one\n", "part 1")
					commitFileForGC(t, checkout, "a.txt", "one\ntwo\n", "part 2")
					prHead := headSHAForGC(t, checkout)
					squashMergeIntoRemote(t, remote, checkout)
					if err := cache.Fetch(bare); err != nil {
						t.Fatal(err)
					}
					if mode.isolated {
						runGitForGC(t, checkout, "fetch", "origin")
					}
					runGitForGC(t, checkout, "reset", "--hard", "origin/main")
					commitFileForGC(t, checkout, "local.txt", "never pushed\n", "local only")

					target := prHead
					if child == "main" {
						target = strings.TrimSpace(runGitOutputForGC(t, checkout, "rev-parse", "origin/main"))
					}
					// The local commit becomes a parent of a commit that was pushed.
					if method == "replace" {
						runGitForGC(t, checkout, "replace", "--graft", target, "HEAD")
					} else {
						common := strings.TrimSpace(runGitOutputForGC(t, checkout, "rev-parse", "--path-format=absolute", "--git-common-dir"))
						writeFileContent(t, filepath.Join(common, "info", "grafts"), target+" "+headSHAForGC(t, checkout)+"\n")
						// Without the notice Git prints for a grafts file, nothing
						// else gives it away.
						runGitForGC(t, checkout, "config", "advice.graftFileDeprecated", "false")
					}
					if mode.side {
						runGitForGC(t, checkout, "checkout", taskBranch)
					}
					for _, merged := range []mergedPRHeads{nil, knownMergedPRs(prHead)} {
						if got := inspectCheckoutGitState(context.Background(), checkout, merged); got.isCleanAndPushed() {
							t.Fatalf("state = %s, want the checkout kept", got)
						}
					}
				})
			}
		}
	}
}

func writeFileContent(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Every early removal looks at the files once more right before it, so a file
// saved while GC was waiting for the server is kept.
func TestGC_KeepsFilesSavedDuringEarlyCleanup(t *testing.T) {
	t.Parallel()
	manual := func(maxBytes int64) func(*testing.T, *Daemon, string) {
		return func(_ *testing.T, d *Daemon, _ string) {
			d.RunManualGC(context.Background(), ManualGCOptions{HasMaxBytes: true, MaxBytes: maxBytes})
		}
	}
	for _, tc := range []struct {
		name     string
		category string
		idle     time.Duration
		run      func(t *testing.T, d *Daemon, taskDir string)
	}{
		{"periodic", "started", 48 * time.Hour, manual(0)},
		{"quota, one checkout", "started", time.Hour, manual(1)},
		{"quota, whole directory", "done", time.Hour, manual(1)},
		{"single checkouts", "started", time.Hour, func(_ *testing.T, d *Daemon, taskDir string) {
			d.cleanWorkdirCheckouts(context.Background(), taskDir, checkoutGitState.isCleanAndPushed, false)
		}},
		{"merged directory", "started", 48 * time.Hour, func(t *testing.T, d *Daemon, taskDir string) {
			meta, err := execenv.ReadGCMeta(taskDir)
			if err != nil {
				t.Fatal(err)
			}
			d.applyGCActionWithChatMeta(context.Background(), taskDir, gcActionClean, &gcStats{}, meta, gcRemovalDetails{verifyMergedBeforeClean: true})
		}},
		{"storage panel", "started", time.Hour, func(t *testing.T, d *Daemon, taskDir string) {
			d.cleanSingleTaskPath(context.Background(), taskDir, "delete", false, false)
		}},
	} {
		for _, save := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/file saved=%v", tc.name, save), func(t *testing.T) {
				t.Parallel()
				var checkout, prHead string
				var asked atomic.Int32
				parent := gcParentServer(map[string]any{
					"id": "issue1", "found": true, "status": "s", "category": tc.category, "updated_at": time.Now().Add(-tc.idle),
				}, nil)
				mux := http.NewServeMux()
				mux.Handle("/", parent)
				mux.HandleFunc("/api/daemon/workspaces/ws1/gc-check", func(w http.ResponseWriter, _ *http.Request) {
					asked.Add(1)
					if save {
						if err := os.WriteFile(filepath.Join(checkout, "new-work.txt"), []byte("just saved\n"), 0o644); err != nil {
							t.Error(err)
						}
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"merged_pr_heads": []string{prHead}})
				})
				d := newGCTestDaemon(t, mux)
				d.cfg.GCTTL = DefaultGCTTL
				d.cfg.GCArtifactTTL = 0
				taskDir := createTaskDir(t, d.cfg.WorkspacesRoot, "ws1", "task1", &execenv.GCMeta{
					Kind: execenv.GCKindIssue, WorkspaceID: "ws1", IssueID: "issue1", TaskID: "task1", CompletedAt: time.Now().Add(-tc.idle),
				})
				checkout = filepath.Join(taskDir, "workdir", "repo")
				pushedGCRepo(t, checkout)
				runGitForGC(t, checkout, "checkout", "-b", "pr")
				commitFileForGC(t, checkout, "a.txt", "one\n", "part 1")
				commitFileForGC(t, checkout, "a.txt", "one\ntwo\n", "part 2")
				prHead = headSHAForGC(t, checkout)

				tc.run(t, d, taskDir)
				if asked.Load() != 1 {
					t.Fatalf("server asked %d times, want 1", asked.Load())
				}
				if _, err := os.Stat(checkout); (err == nil) != save {
					t.Fatalf("checkout kept = %v, want %v", err == nil, save)
				}
			})
		}
	}
}

// The task directory can be moved away and another one put in its place while
// GC takes its last look at the files. Only a directory still proven to be the
// task's own may be removed.
func TestGC_KeepsDirectorySwappedInDuringLastLook(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// run starts the removal and calls lastLook during the inspection that
		// comes right before it.
		run func(d *Daemon, taskDir string, lastLook func())
	}{
		{"whole directory", func(d *Daemon, taskDir string, lastLook func()) {
			d.cleanTaskDirIf(taskDir, func() bool {
				safe := inspectTaskWorkdir(context.Background(), taskDir, nil).allCleanAndPushed()
				lastLook()
				return safe
			})
		}},
		{"single checkouts", func(d *Daemon, taskDir string, lastLook func()) {
			looks := 0
			d.cleanWorkdirCheckouts(context.Background(), taskDir, func(s checkoutGitState) bool {
				if looks++; looks == 2 {
					lastLook()
				}
				return s.isCleanAndPushed()
			}, false)
		}},
		{"quota, single checkouts", func(d *Daemon, taskDir string, lastLook func()) {
			looks, used := 0, int64(1<<30)
			rc := newGCRunContext(false, 1, &ManualGCReport{})
			d.evictQuotaCheckouts(context.Background(), taskDir, rc, nil, func(s checkoutGitState) bool {
				if looks++; looks == 2 {
					lastLook()
				}
				return s.isCleanAndPushed()
			}, "test", &used)
		}},
	} {
		for _, swap := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/swapped=%v", tc.name, swap), func(t *testing.T) {
				t.Parallel()
				d := newGCTestDaemon(t, http.NewServeMux())
				taskDir := createTaskDir(t, d.cfg.WorkspacesRoot, "ws1", "task1", nil)
				checkout := filepath.Join(taskDir, "workdir", "repo")
				pushedGCRepo(t, checkout)
				replacement := filepath.Join(t.TempDir(), "replacement")
				writeFile(t, filepath.Join(replacement, "workdir", "repo", "keep.txt"), 64)

				looked := false
				tc.run(d, taskDir, func() {
					looked = true
					if !swap {
						return
					}
					if err := os.Rename(taskDir, taskDir+".moved"); err != nil {
						t.Fatal(err)
					}
					if err := os.Rename(replacement, taskDir); err != nil {
						t.Fatal(err)
					}
				})
				if !looked {
					t.Fatal("no last look before the removal")
				}
				if swap {
					if _, err := os.Stat(filepath.Join(checkout, "keep.txt")); err != nil {
						t.Fatalf("removed a directory that is not the task's: %v", err)
					}
				} else if _, err := os.Stat(checkout); err == nil {
					t.Fatal("checkout was kept")
				}
			})
		}
	}
}
