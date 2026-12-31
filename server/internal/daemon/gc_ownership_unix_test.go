//go:build !windows

package daemon

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

// swapTaskDirDuringGit puts a git in front of PATH that, once its nth
// `ls-files <flag>` call has answered, replaces taskDir with replacement.
func swapTaskDirDuringGit(t *testing.T, flag string, nth int, taskDir, replacement string) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script := `#!/bin/sh
"$SWAP_GIT" "$@"
status=$?
case " $* " in
*" ls-files $SWAP_FLAG "*)
	echo x >> "$SWAP_BIN/calls"
	if [ "$(wc -l < "$SWAP_BIN/calls")" -eq "$SWAP_NTH" ]; then
		mv "$SWAP_DIR" "$SWAP_DIR.moved" && mv "$SWAP_NEW" "$SWAP_DIR"
	fi ;;
esac
exit $status
`
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"SWAP_GIT": git, "SWAP_BIN": bin, "SWAP_FLAG": flag, "SWAP_NTH": fmt.Sprint(nth),
		"SWAP_DIR": taskDir, "SWAP_NEW": replacement,
		"PATH": bin + string(os.PathListSeparator) + os.Getenv("PATH"),
	} {
		t.Setenv(k, v)
	}
}

// Once a directory turns out not to be the task's, the rest of the action must
// leave it alone too: every removal proves ownership itself, so a step after
// the one that noticed cannot go on deleting.
func TestGC_StopsWholeActionOnOwnershipLoss(t *testing.T) {
	issue := execenv.GCMeta{Kind: execenv.GCKindIssue, WorkspaceID: "ws1", TaskID: "task1", IssueID: "issue1"}
	chat := execenv.GCMeta{Kind: execenv.GCKindChat, WorkspaceID: "ws1", TaskID: "task1", ChatSessionID: "chat1"}
	for _, tc := range []struct {
		name   string
		meta   execenv.GCMeta
		action gcAction
		// The swap happens during the nth `git ls-files <flag>`.
		flag string
		nth  int
		// gone is what the action removes when nothing is swapped.
		gone string
	}{
		{"issue checkouts", issue, gcActionCleanWorkdirCheckouts, "--stage", 2, "workdir/repo"},
		{"idle chat checkouts", chat, gcActionCleanIdleChatCheckouts, "--stage", 2, "workdir/repo"},
		{"issue artifacts", issue, gcActionCleanArtifacts, "-z", 1, "workdir/repo/node_modules"},
		{"idle chat artifacts", chat, gcActionCleanChatArtifacts, "-z", 1, "workdir/repo/node_modules"},
	} {
		for _, swap := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/swapped=%v", tc.name, swap), func(t *testing.T) {
				d := newGCTestDaemon(t, http.NewServeMux())
				d.cfg.GCUnchangedCheckoutTTL = 24 * time.Hour
				d.cfg.GCTTL = 24 * time.Hour
				d.cfg.GCIdleChatCheckoutTTL = 24 * time.Hour
				meta := tc.meta
				meta.CompletedAt = time.Now().Add(-48 * time.Hour)
				taskDir := createTaskDir(t, d.cfg.WorkspacesRoot, "ws1", "task1", &meta)
				repo := filepath.Join(taskDir, "workdir", "repo")
				pushedGCRepo(t, repo)
				if tc.gone != "workdir/repo" {
					writeFile(t, filepath.Join(taskDir, tc.gone, "dep.js"), 64)
				}

				// The replacement looks like the task in every way but the owner.
				replacement := filepath.Join(t.TempDir(), "replacement")
				kept := []string{"workdir/repo/keep.txt", "workdir/repo/node_modules/keep.txt", "workdir/a/node_modules/keep.txt",
					filepath.FromSlash(sandboxBinRel) + "/keep.txt"}
				for _, rel := range kept {
					writeFile(t, filepath.Join(replacement, rel), 64)
				}
				mustWriteMeta(t, replacement, meta)

				if swap {
					swapTaskDirDuringGit(t, tc.flag, tc.nth, taskDir, replacement)
				}
				stats := &gcStats{byPattern: map[string]int{}}
				d.applyGCActionWithChatMeta(context.Background(), taskDir, tc.action, stats, &meta, gcRemovalDetails{})

				if !swap {
					assertGone(t, taskDir, tc.gone)
					return
				}
				if _, err := os.Stat(taskDir + ".moved"); err != nil {
					t.Fatalf("directory was not swapped: %v", err)
				}
				assertKept(t, taskDir, kept...)
				if stats.artifactRemoved != 0 || stats.checkoutsReclaimed != 0 || stats.bytesReclaimed != 0 {
					t.Fatalf("reported removals from a directory that is not the task's: %+v", stats)
				}
			})
		}
	}
}
