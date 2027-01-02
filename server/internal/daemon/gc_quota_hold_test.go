package daemon

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

// The child holds an empty marker until EOF. Leave it on disk when exiting.
func TestQuotaHoldWorker(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-2] != "--hold" {
		return
	}
	f := lockQuotaMarker(t, os.Args[len(os.Args)-1], false)
	defer f.Close()
	fmt.Print("ready")
	_, _ = io.Copy(io.Discard, os.Stdin)
}

func startQuotaWorker(t *testing.T, marker string) func() {
	t.Helper()
	writeFile(t, marker, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestQuotaHoldWorker$", "--", "--hold", marker)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop := sync.OnceFunc(func() {
		stdin.Close()
		if err := cmd.Wait(); err != nil {
			t.Errorf("worker exit: %v", err)
		}
	})
	t.Cleanup(stop)
	var buf [5]byte
	if _, err := io.ReadFull(stdout, buf[:]); err != nil || string(buf[:]) != "ready" {
		t.Fatalf("worker not ready: %q (%v)", buf, err)
	}
	return stop
}

func newQuotaDaemon(t *testing.T) *Daemon {
	t.Helper()
	return New(Config{
		WorkspacesRoot:     t.TempDir(),
		GCEnabled:          true,
		GCTTL:              24 * time.Hour,
		GCArtifactTTL:      12 * time.Hour,
		GCArtifactPatterns: []string{"node_modules"},
	}, slog.Default())
}

func quotaCheckout(t *testing.T, task, name string, pushed bool) string {
	t.Helper()
	repo := filepath.Join(task, "workdir", name)
	runGitForGC(t, "", "clone", createGCGitRepo(t), repo)
	if pushed {
		runGitForGC(t, repo, "checkout", "-b", "feature")
		writeFile(t, filepath.Join(repo, "feature.txt"), 16)
		runGitForGC(t, repo, "add", "feature.txt")
		runGitForGC(t, repo, "commit", "-m", "feature")
		runGitForGC(t, repo, "push", "-u", "origin", "feature")
	}
	return repo
}

func TestGCQuotaHold(t *testing.T) {
	for tier := 1; tier <= 4; tier++ {
		t.Run(fmt.Sprintf("tier %d", tier), func(t *testing.T) {
			d := newQuotaDaemon(t)
			root := d.cfg.WorkspacesRoot
			task := createTaskDir(t, root, "ws", "task", &execenv.GCMeta{
				WorkspaceID: "ws", TaskID: "task", Kind: execenv.GCKindDoc, DocID: "doc", CompletedAt: time.Now(),
			})
			target := task
			reportPath := task
			switch tier {
			case 2:
				target = filepath.Join(task, "workdir", "node_modules")
				writeFile(t, filepath.Join(target, "pkg.js"), 4096)
			case 3, 4:
				target = quotaCheckout(t, task, "repo", tier == 4)
				reportPath = target
			}
			marker := filepath.Join(task, "workdir", ".multica-hold")
			stop := startQuotaWorker(t, marker)
			other := createTaskDir(t, root, "ws", "other", nil)
			writeFile(t, filepath.Join(other, "workdir", "node_modules", "pkg.js"), 512)
			check := func(held, dry bool) {
				t.Helper()
				report := &ManualGCReport{DryRun: dry}
				rc := newGCRunContext(dry, 1, report)
				rc.terminalTaskDirs[task] = tier == 1
				wantPath, wantTier, wantBytes := reportPath, tier, dirSize(target)
				if held {
					wantPath, wantTier, wantBytes = other, 2, 512
				}
				d.enforceDiskQuota(t.Context(), root, rc, new(gcStats))
				if report.TotalItems != 1 || report.Items[0].Path != wantPath ||
					!strings.Contains(report.Items[0].Reason, fmt.Sprintf("tier %d", wantTier)) ||
					report.TotalBytesReclaimed != wantBytes || wantBytes <= 0 {
					t.Errorf("held=%t dry=%t: want only %s (%d bytes), got %+v", held, dry, wantPath, wantBytes, report)
				}
				if held || dry {
					assertKept(t, target, ".")
				} else {
					assertGone(t, target, ".")
				}
				if held && !dry {
					assertGone(t, other, "workdir/node_modules")
				}
			}
			check(true, true)
			check(true, false)
			stop()
			if info, err := os.Stat(marker); err != nil || info.Size() != 0 {
				t.Fatalf("missing or modified empty marker: %v", err)
			}
			check(false, true)
			check(false, false)
		})
	}
}

// Simulate work starting after candidate collection and again between
// checkouts. Both paths must preserve the accounting for earlier removals.
func TestGCQuotaHoldRecheck(t *testing.T) {
	for _, dry := range []bool{true, false} {
		t.Run(fmt.Sprintf("dry=%t", dry), func(t *testing.T) {
			d := newQuotaDaemon(t)
			root := d.cfg.WorkspacesRoot
			task := createTaskDir(t, root, "ws", "task", nil)
			first := quotaCheckout(t, task, "a", false)
			second := quotaCheckout(t, task, "b", false)
			writeFile(t, filepath.Join(task, "workdir", "node_modules", "pkg"), 512)
			marker := filepath.Join(task, "workdir", ".multica-hold")
			writeFile(t, marker, 0)
			ctx := t.Context()
			report := &ManualGCReport{DryRun: dry}
			rc := newGCRunContext(dry, 1, report)
			stats := new(gcStats)
			if got := d.collectQuotaCandidates(ctx, root, rc); len(got) != 1 {
				t.Fatalf("unlocked candidates: %v", got)
			}
			lock := lockQuotaMarker(t, marker, true)
			release := sync.OnceFunc(func() {
				if err := lock.Close(); err != nil {
					t.Error(err)
				}
			})
			t.Cleanup(release)
			if got := d.collectQuotaCandidates(ctx, root, rc); len(got) != 0 {
				t.Fatalf("held candidates: %v", got)
			}
			if n, ok := d.evictQuotaTaskDir(ctx, task, rc, "test"); ok || n != 0 {
				t.Fatal("late hold missed for task")
			}
			matcher := newArtifactMatcher(d.cfg.GCArtifactPatterns, nil)
			if n := d.evictQuotaArtifacts(ctx, task, matcher, rc, stats); n != 0 {
				t.Fatal("late hold missed for artifacts")
			}
			if report.TotalItems != 0 || stats.bytesReclaimed != 0 || stats.artifactRemoved != 0 || len(rc.dryRunArtifactByte) != 0 {
				t.Fatalf("charged for held work: %+v %+v", report, stats)
			}
			assertKept(t, task, "workdir/node_modules/pkg")
			release()

			before := dirSize(root)
			current := before
			size := dirSize(first)
			match := func(s checkoutGitState) bool {
				if rc.plannedCheckouts[first] {
					late := lockQuotaMarker(t, marker, true)
					t.Cleanup(func() { late.Close() })
				}
				return s == checkoutStateUnchanged
			}
			freed := d.evictQuotaCheckouts(ctx, task, rc, stats, match, "tier 3", &current)
			if freed != size || current != before-size || !rc.plannedCheckouts[first] || rc.plannedCheckouts[second] ||
				report.TotalItems != 1 || report.Items[0].Path != first || report.TotalBytesReclaimed != size {
				t.Fatalf("freed %d, remaining %d, report %+v", freed, current, report)
			}
			if dry {
				assertKept(t, first, ".git")
				if stats.bytesReclaimed != 0 || stats.checkoutsReclaimed != 0 {
					t.Fatalf("dry-run stats: %+v", stats)
				}
			} else {
				assertGone(t, task, "workdir/a")
				if stats.bytesReclaimed != size || stats.checkoutsReclaimed != 1 {
					t.Fatalf("stats: %+v", stats)
				}
			}
			assertKept(t, second, ".git")
		})
	}
}

func TestGCQuotaHoldScope(t *testing.T) {
	for _, tc := range []struct {
		name          string
		age           time.Duration
		artifactsOnly bool
		removed       string
	}{
		{"task TTL", 25 * time.Hour, false, "."},
		{"artifact TTL", 13 * time.Hour, false, "workdir/node_modules"},
		{"artifacts only", 0, true, "workdir/node_modules"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newQuotaDaemon(t)
			task := createTaskDir(t, d.cfg.WorkspacesRoot, "ws", "task", &execenv.GCMeta{
				WorkspaceID: "ws", TaskID: "task", Kind: execenv.GCKindDoc, DocID: "doc", CompletedAt: time.Now().Add(-tc.age),
			})
			writeFile(t, filepath.Join(task, "workdir", "node_modules", "pkg"), 128)
			startQuotaWorker(t, filepath.Join(task, "workdir", ".multica-hold"))
			if tc.artifactsOnly {
				d.RunManualGC(t.Context(), ManualGCOptions{ArtifactsOnly: true})
			} else {
				d.gcWorkspace(t.Context(), filepath.Dir(task), new(gcStats))
			}
			assertGone(t, task, tc.removed)
			if tc.removed != "." {
				assertKept(t, task, "workdir/.multica-hold")
				writeFile(t, filepath.Join(task, "workdir", "node_modules", "pkg"), 128)
				if res := d.cleanSingleTaskPath(t.Context(), task, "artifacts", false, false); !res.Removed {
					t.Fatalf("targeted cleanup failed: %+v", res)
				}
			}
		})
	}

	t.Run("workdir is a repository", func(t *testing.T) {
		d := newQuotaDaemon(t)
		task := createTaskDir(t, d.cfg.WorkspacesRoot, "ws", "task", nil)
		repo := quotaCheckout(t, task, ".", false)
		writeFile(t, filepath.Join(repo, ".multica-hold"), 0)
		if state := inspectCheckoutGitState(t.Context(), repo, nil); state != checkoutStateDirty {
			t.Fatalf("untracked marker: %s", state)
		}
		if _, ok := d.evictQuotaTaskDir(t.Context(), task, newGCRunContext(false, 1, nil), "test"); ok {
			t.Fatal("removed dirty repository")
		}
		assertKept(t, repo, ".multica-hold")
	})
	t.Run("local directory", func(t *testing.T) {
		d := newQuotaDaemon(t)
		root := d.cfg.WorkspacesRoot
		task := createTaskDir(t, root, "ws", "task", &execenv.GCMeta{LocalDirectory: true, WorkspaceID: "ws", TaskID: "task"})
		external := t.TempDir()
		startQuotaWorker(t, filepath.Join(external, ".multica-hold"))
		if err := os.Symlink(external, filepath.Join(task, "workdir")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		writeFile(t, filepath.Join(external, "node_modules", "pkg"), 512)
		writeFile(t, filepath.Join(task, sandboxBinRel, "tool"), 128)
		d.enforceDiskQuota(t.Context(), root, newGCRunContext(false, 1, nil), new(gcStats))
		assertGone(t, task, sandboxBinRel)
		assertKept(t, external, ".multica-hold", "node_modules/pkg")
	})
}
