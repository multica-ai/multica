package daemon

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPruneClaudeOrphanSessionsPreservesHyphenatedSibling(t *testing.T) {
	base := t.TempDir()
	workspacesRoot := filepath.Join(base, "workspaces")
	claudeDir := filepath.Join(base, "claude")
	outsideCwd := filepath.Join(base, "workspaces-personal", "repo")
	if err := os.MkdirAll(outsideCwd, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workspacesRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	old := now.Add(-20 * 24 * time.Hour)
	makeTranscript := func(cwd string) string {
		dir := filepath.Join(claudeDir, "projects", encodeTranscriptCwd(cwd))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, "session.jsonl")
		if err := os.WriteFile(file, transcriptOwnershipLine(t, cwd), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{file, dir} {
			if err := os.Chtimes(p, old, old); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	outsideTranscript := makeTranscript(outsideCwd)
	orphanTranscript := makeTranscript(filepath.Join(workspacesRoot, "ws", "gone", "workdir", "repo"))
	PruneClaudeOrphanSessions(context.Background(), claudeDir, workspacesRoot, nil,
		14*24*time.Hour, time.Hour, now, 100, nil)
	if _, err := os.Stat(outsideTranscript); err != nil {
		t.Errorf("unrelated existing project transcript must survive: %v", err)
	}
	if _, err := os.Stat(orphanTranscript); !os.IsNotExist(err) {
		t.Errorf("eligible orphan must be reclaimed: %v", err)
	}
}

func transcriptOwnershipLine(t *testing.T, cwd string) []byte {
	t.Helper()
	line, err := json.Marshal(map[string]string{"type": "user", "cwd": cwd})
	if err != nil {
		t.Fatal(err)
	}
	return append(line, '\n')
}

func TestClaudeOrphanSessionsRequireRecordedOwnership(t *testing.T) {
	for _, scenario := range []string{"owned", "missing_cwd", "malformed", "wrong_project", "mixed_sessions", "live_task", "linked_transcript", "linked_workspace", "dangling_workspace_link", "dangling_task_link", "internal_dir"} {
		t.Run(scenario, func(t *testing.T) {
			base := t.TempDir()
			root, config := filepath.Join(base, "workspaces"), filepath.Join(base, "claude")
			if err := os.MkdirAll(root, 0o700); err != nil {
				t.Fatal(err)
			}
			cwd := filepath.Join(root, "ws", "gone", "workdir")
			if scenario == "internal_dir" {
				cwd = filepath.Join(root, ".repos", "gone", "workdir")
			}
			dir := filepath.Join(config, "projects", encodeTranscriptCwd(cwd))
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			content := transcriptOwnershipLine(t, cwd)
			switch scenario {
			case "missing_cwd":
				content = []byte("{\"type\":\"user\"}\n")
			case "malformed":
				content = []byte("{\"cwd\":")
			case "wrong_project":
				content = transcriptOwnershipLine(t, filepath.Join(base, "personal"))
			case "mixed_sessions":
				// The second cwd encodes to exactly the same project name.
				outside := filepath.Join(base, "workspaces-ws", "gone", "workdir")
				if encodeTranscriptCwd(outside) != encodeTranscriptCwd(cwd) {
					t.Fatal("fixture must collide")
				}
				if err := os.WriteFile(filepath.Join(dir, "other.jsonl"), transcriptOwnershipLine(t, outside), 0o600); err != nil {
					t.Fatal(err)
				}
			case "live_task":
				if err := os.MkdirAll(filepath.Dir(cwd), 0o700); err != nil {
					t.Fatal(err)
				}
			case "dangling_workspace_link":
				if err := os.Symlink(filepath.Join(base, "unmounted"), filepath.Join(root, "ws")); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			case "dangling_task_link":
				if err := os.Mkdir(filepath.Join(root, "ws"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(base, "unmounted"), filepath.Join(root, "ws", "gone")); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			case "linked_workspace":
				outside := filepath.Join(base, "personal")
				if err := os.Mkdir(outside, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, filepath.Join(root, "ws")); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			}
			file := filepath.Join(dir, "session.jsonl")
			if scenario == "linked_transcript" {
				outside := filepath.Join(base, "other.jsonl")
				if err := os.WriteFile(outside, content, 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, file); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			} else if err := os.WriteFile(file, content, 0o600); err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			old := now.Add(-20 * 24 * time.Hour)
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				if err := os.Chtimes(filepath.Join(dir, entry.Name()), old, old); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Chtimes(dir, old, old); err != nil {
				t.Fatal(err)
			}
			count, _ := MeasureClaudeOrphanSessions(t.Context(), config, root, nil, 14*24*time.Hour, time.Hour, now)
			want := 0
			if scenario == "owned" {
				want = 1
			}
			if count != want {
				t.Errorf("preview count = %d, want %d", count, want)
			}
			removed, _ := PruneClaudeOrphanSessions(t.Context(), config, root, nil, 14*24*time.Hour, time.Hour, now, 100, nil)
			if removed != want {
				t.Errorf("removed = %d, want %d", removed, want)
			}
			_, err = os.Stat(dir)
			if want == 1 && !os.IsNotExist(err) {
				t.Errorf("owned orphan retained: %v", err)
			}
			if want == 0 && err != nil {
				t.Errorf("ambiguous transcript removed: %v", err)
			}
		})
	}
}

func TestClaudeOrphanSessionsSweepBudgetStopsInspection(t *testing.T) {
	for _, tc := range []struct {
		name      string
		bytes     int64
		dirs      int
		wantFound int
	}{
		{name: "unbounded", bytes: 1 << 20, dirs: 100, wantFound: 3},
		{name: "dir_cap", bytes: 1 << 20, dirs: 2, wantFound: 2},
		{name: "byte_cap", bytes: 8, dirs: 100, wantFound: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			oldBytes, oldDirs := claudeOwnershipMaxBytesPerSweep, claudeOwnershipMaxDirsPerSweep
			claudeOwnershipMaxBytesPerSweep, claudeOwnershipMaxDirsPerSweep = tc.bytes, tc.dirs
			t.Cleanup(func() {
				claudeOwnershipMaxBytesPerSweep, claudeOwnershipMaxDirsPerSweep = oldBytes, oldDirs
			})
			base := t.TempDir()
			root, config := filepath.Join(base, "workspaces"), filepath.Join(base, "claude")
			if err := os.MkdirAll(root, 0o700); err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			old := now.Add(-20 * 24 * time.Hour)
			for _, task := range []string{"a", "b", "c"} {
				cwd := filepath.Join(root, "ws", task, "workdir")
				dir := filepath.Join(config, "projects", encodeTranscriptCwd(cwd))
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				file := filepath.Join(dir, "session.jsonl")
				if err := os.WriteFile(file, transcriptOwnershipLine(t, cwd), 0o600); err != nil {
					t.Fatal(err)
				}
				for _, p := range []string{file, dir} {
					if err := os.Chtimes(p, old, old); err != nil {
						t.Fatal(err)
					}
				}
			}
			count, _ := MeasureClaudeOrphanSessions(t.Context(), config, root, nil, 14*24*time.Hour, time.Hour, now)
			if count != tc.wantFound {
				t.Errorf("preview count = %d, want %d", count, tc.wantFound)
			}
			removed, _ := PruneClaudeOrphanSessions(t.Context(), config, root, nil, 14*24*time.Hour, time.Hour, now, 100, nil)
			if removed != tc.wantFound {
				t.Errorf("removed = %d, want %d", removed, tc.wantFound)
			}
		})
	}
}

func TestClaudeOwnershipBudgetMakesProgressPastRetainedHistory(t *testing.T) {
	for _, limit := range []string{"directories", "bytes"} {
		t.Run(limit, func(t *testing.T) {
			oldDirs, oldBytes := claudeOwnershipMaxDirsPerSweep, claudeOwnershipMaxBytesPerSweep
			if limit == "directories" {
				claudeOwnershipMaxDirsPerSweep = 1
			} else {
				claudeOwnershipMaxBytesPerSweep = 1024
			}
			t.Cleanup(func() { claudeOwnershipMaxDirsPerSweep, claudeOwnershipMaxBytesPerSweep = oldDirs, oldBytes })
			base := t.TempDir()
			root, config := filepath.Join(base, "workspaces"), filepath.Join(base, "claude")
			if err := os.MkdirAll(root, 0700); err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			aged := now.Add(-20 * 24 * time.Hour)
			var ownedDir, retainedDir string
			for _, task := range []string{"a-retained", "b-owned"} {
				cwd := filepath.Join(root, "ws", task, "workdir")
				dir := filepath.Join(config, "projects", encodeTranscriptCwd(cwd))
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				data := []byte("{}\n")
				if task == "a-retained" {
					retainedDir = dir
				}
				if limit == "bytes" {
					data = []byte("{\"padding\":\"" + strings.Repeat("x", 1100) + "\"}\n")
				}
				if task == "b-owned" {
					data = transcriptOwnershipLine(t, cwd)
					ownedDir = dir
				}
				file := filepath.Join(dir, "session.jsonl")
				if err := os.WriteFile(file, data, 0600); err != nil {
					t.Fatal(err)
				}
				for _, path := range []string{file, dir} {
					if err := os.Chtimes(path, aged, aged); err != nil {
						t.Fatal(err)
					}
				}
			}
			removed := 0
			for pass := 0; pass < 3; pass++ {
				// Repeated previews must not move the pruning position.
				MeasureClaudeOrphanSessions(t.Context(), config, root, nil, 14*24*time.Hour, time.Hour, now)
				n, _ := PruneClaudeOrphanSessions(t.Context(), config, root, nil, 14*24*time.Hour, time.Hour, now, 100, nil)
				want := 0
				if pass == 1 {
					want = 1
				}
				if n != want {
					t.Fatalf("sweep %d removed %d, want %d after preview", pass+1, n, want)
				}
				removed += n
			}
			if removed != 1 {
				t.Fatalf("three bounded sweeps removed %d, want owned history reclaimed once", removed)
			}
			if _, err := os.Stat(ownedDir); !os.IsNotExist(err) {
				t.Fatalf("owned history remains: %v", err)
			}
			if _, err := os.Stat(retainedDir); err != nil {
				t.Fatalf("retained history lost: %v", err)
			}
		})
	}
}

func TestClaudeOwnershipBudgetRetriesHistoryCutShort(t *testing.T) {
	oldBytes := claudeOwnershipMaxBytesPerSweep
	claudeOwnershipMaxBytesPerSweep = 1024
	t.Cleanup(func() { claudeOwnershipMaxBytesPerSweep = oldBytes })
	base := t.TempDir()
	root, config := filepath.Join(base, "workspaces"), filepath.Join(base, "claude")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	aged := now.Add(-20 * 24 * time.Hour)
	padding := []byte("{\"padding\":\"" + strings.Repeat("x", 600) + "\"}\n")
	var ownedDir, retainedDir string
	for _, task := range []string{"a-retained", "b-owned"} {
		cwd := filepath.Join(root, "ws", task, "workdir")
		dir := filepath.Join(config, "projects", encodeTranscriptCwd(cwd))
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		// The retained history fits the budget; the owned one is then cut
		// short mid-line by what is left.
		data := padding
		if task == "a-retained" {
			retainedDir = dir
		} else {
			data = append(append([]byte{}, padding...), transcriptOwnershipLine(t, cwd)...)
			ownedDir = dir
		}
		file := filepath.Join(dir, "session.jsonl")
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{file, dir} {
			if err := os.Chtimes(path, aged, aged); err != nil {
				t.Fatal(err)
			}
		}
	}
	removed := 0
	for pass := 0; pass < 4; pass++ {
		n, _ := PruneClaudeOrphanSessions(t.Context(), config, root, nil, 14*24*time.Hour, time.Hour, now, 100, nil)
		removed += n
	}
	if removed != 1 {
		t.Fatalf("four bounded sweeps removed %d, want history cut short reclaimed once", removed)
	}
	if _, err := os.Stat(ownedDir); !os.IsNotExist(err) {
		t.Fatalf("owned history remains: %v", err)
	}
	if _, err := os.Stat(retainedDir); err != nil {
		t.Fatalf("retained history lost: %v", err)
	}
}

func TestClaudeOrphanSessionsHandleTranscriptLinesOver1MiB(t *testing.T) {
	largePayload := strings.Repeat("x", 1536<<10) // 1.5 MiB: exceeds 1 MiB bufio.Scanner cap, well within 64 MiB dir cap.
	for _, tc := range []struct {
		name        string
		buildFile   func(t *testing.T, base, cwd string) []byte
		wantRemoved int
	}{
		{
			name: "owned_large_line_is_reclaimed",
			buildFile: func(t *testing.T, _, cwd string) []byte {
				line, err := json.Marshal(map[string]string{
					"type":    "tool_result",
					"cwd":     cwd,
					"content": largePayload,
				})
				if err != nil {
					t.Fatal(err)
				}
				return append(line, '\n')
			},
			wantRemoved: 1,
		},
		{
			name: "foreign_cwd_on_large_line_is_retained",
			buildFile: func(t *testing.T, base, cwd string) []byte {
				outside := filepath.Join(base, "workspaces-ws", "gone", "workdir")
				if encodeTranscriptCwd(outside) != encodeTranscriptCwd(cwd) {
					t.Fatal("fixture must collide")
				}
				first := transcriptOwnershipLine(t, cwd)
				second, err := json.Marshal(map[string]string{
					"type":    "tool_result",
					"cwd":     outside,
					"content": largePayload,
				})
				if err != nil {
					t.Fatal(err)
				}
				return append(first, append(second, '\n')...)
			},
			wantRemoved: 0,
		},
		{
			name: "malformed_large_line_is_retained",
			buildFile: func(t *testing.T, _, cwd string) []byte {
				return append(transcriptOwnershipLine(t, cwd), []byte(`{"broken":"`+largePayload)...)
			},
			wantRemoved: 0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			root, config := filepath.Join(base, "workspaces"), filepath.Join(base, "claude")
			if err := os.MkdirAll(root, 0o700); err != nil {
				t.Fatal(err)
			}
			cwd := filepath.Join(root, "ws", "gone", "workdir")
			dir := filepath.Join(config, "projects", encodeTranscriptCwd(cwd))
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(dir, "session.jsonl")
			if err := os.WriteFile(file, tc.buildFile(t, base, cwd), 0o600); err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			aged := now.Add(-20 * 24 * time.Hour)
			for _, p := range []string{file, dir} {
				if err := os.Chtimes(p, aged, aged); err != nil {
					t.Fatal(err)
				}
			}

			count, _ := MeasureClaudeOrphanSessions(t.Context(), config, root, nil, 14*24*time.Hour, time.Hour, now)
			if count != tc.wantRemoved {
				t.Fatalf("preview count = %d, want %d", count, tc.wantRemoved)
			}
			removed, _ := PruneClaudeOrphanSessions(t.Context(), config, root, nil, 14*24*time.Hour, time.Hour, now, 100, nil)
			if removed != tc.wantRemoved {
				t.Fatalf("removed = %d, want %d", removed, tc.wantRemoved)
			}
			_, err := os.Stat(dir)
			if tc.wantRemoved == 1 && !os.IsNotExist(err) {
				t.Fatalf("owned orphan with >1MiB line retained: %v", err)
			}
			if tc.wantRemoved == 0 && err != nil {
				t.Fatalf("unverified transcript with >1MiB line removed: %v", err)
			}
		})
	}
}

func TestClaudeOrphanSessionsHandleSubdirectoryCwds(t *testing.T) {
	largePayload := strings.Repeat("x", 1536<<10) // >1 MiB
	for _, tc := range []struct {
		name        string
		projectCwd  func(root string) string
		setup       func(t *testing.T, base, root, projectCwd string) []byte
		wantRemoved int
	}{
		{
			name: "subdir_of_removed_task_is_reclaimed",
			projectCwd: func(root string) string {
				return filepath.Join(root, "ws", "gone", "workdir")
			},
			setup: func(t *testing.T, _, _, projectCwd string) []byte {
				return append(
					transcriptOwnershipLine(t, projectCwd),
					transcriptOwnershipLine(t, filepath.Join(projectCwd, "repo", "nested"))...,
				)
			},
			wantRemoved: 1,
		},
		{
			name: "subdir_of_removed_task_with_large_line_is_reclaimed",
			projectCwd: func(root string) string {
				return filepath.Join(root, "ws", "gone", "workdir")
			},
			setup: func(t *testing.T, _, _, projectCwd string) []byte {
				first := transcriptOwnershipLine(t, projectCwd)
				second, err := json.Marshal(map[string]string{
					"type":    "tool_result",
					"cwd":     filepath.Join(projectCwd, "repo"),
					"content": largePayload,
				})
				if err != nil {
					t.Fatal(err)
				}
				return append(first, append(second, '\n')...)
			},
			wantRemoved: 1,
		},
		{
			name: "subdir_of_colliding_path_outside_root_is_retained",
			projectCwd: func(root string) string {
				return filepath.Join(root, "ws", "gone", "workdir")
			},
			setup: func(t *testing.T, base, _, projectCwd string) []byte {
				collidingParent := filepath.Join(base, "workspaces-ws", "gone", "workdir")
				if encodeTranscriptCwd(collidingParent) != encodeTranscriptCwd(projectCwd) {
					t.Fatal("fixture must collide")
				}
				return append(
					transcriptOwnershipLine(t, projectCwd),
					transcriptOwnershipLine(t, filepath.Join(collidingParent, "repo"))...,
				)
			},
			wantRemoved: 0,
		},
		{
			name: "subdir_of_existing_task_is_retained",
			projectCwd: func(root string) string {
				// Use a deeper path under the live task so collectLiveClaudeEncodedCwds
				// does not pre-filter it and the ownership check itself must reject it.
				return filepath.Join(root, "ws", "live", "workdir", "repo")
			},
			setup: func(t *testing.T, _, root, projectCwd string) []byte {
				if err := os.MkdirAll(filepath.Join(root, "ws", "live"), 0o700); err != nil {
					t.Fatal(err)
				}
				return append(
					transcriptOwnershipLine(t, projectCwd),
					transcriptOwnershipLine(t, filepath.Join(projectCwd, "pkg"))...,
				)
			},
			wantRemoved: 0,
		},
		{
			name: "unrelated_directory_is_retained",
			projectCwd: func(root string) string {
				return filepath.Join(root, "ws", "gone", "workdir")
			},
			setup: func(t *testing.T, base, _, projectCwd string) []byte {
				return append(
					transcriptOwnershipLine(t, projectCwd),
					transcriptOwnershipLine(t, filepath.Join(base, "personal", "repo"))...,
				)
			},
			wantRemoved: 0,
		},
		{
			name: "workspace_level_project_dir_is_retained",
			projectCwd: func(root string) string {
				return filepath.Join(root, "ws")
			},
			setup: func(t *testing.T, _, root, _ string) []byte {
				return transcriptOwnershipLine(t, filepath.Join(root, "ws", "gone", "workdir"))
			},
			wantRemoved: 0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			root, config := filepath.Join(base, "workspaces"), filepath.Join(base, "claude")
			if err := os.MkdirAll(root, 0o700); err != nil {
				t.Fatal(err)
			}
			projectCwd := tc.projectCwd(root)
			dir := filepath.Join(config, "projects", encodeTranscriptCwd(projectCwd))
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(dir, "session.jsonl")
			if err := os.WriteFile(file, tc.setup(t, base, root, projectCwd), 0o600); err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			aged := now.Add(-20 * 24 * time.Hour)
			for _, p := range []string{file, dir} {
				if err := os.Chtimes(p, aged, aged); err != nil {
					t.Fatal(err)
				}
			}

			count, _ := MeasureClaudeOrphanSessions(t.Context(), config, root, nil, 14*24*time.Hour, time.Hour, now)
			if count != tc.wantRemoved {
				t.Fatalf("preview count = %d, want %d", count, tc.wantRemoved)
			}
			removed, _ := PruneClaudeOrphanSessions(t.Context(), config, root, nil, 14*24*time.Hour, time.Hour, now, 100, nil)
			if removed != tc.wantRemoved {
				t.Fatalf("removed = %d, want %d", removed, tc.wantRemoved)
			}
			_, err := os.Stat(dir)
			if tc.wantRemoved == 1 && !os.IsNotExist(err) {
				t.Fatalf("eligible orphan retained: %v", err)
			}
			if tc.wantRemoved == 0 && err != nil {
				t.Fatalf("unverified transcript removed: %v", err)
			}
		})
	}
}

func TestClaudeOrphanSessionsRetainSymlinkedTaskEntry(t *testing.T) {
	base := t.TempDir()
	realRoot := filepath.Join(base, "real-workspaces")
	aliasRoot := filepath.Join(base, "workspaces-alias")
	config := filepath.Join(base, "claude")
	if err := os.MkdirAll(filepath.Join(realRoot, "ws"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(realRoot, "other"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realRoot, aliasRoot); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	// <root>/ws/task -> <root>/other, where <root>/other/workdir does not exist.
	// Resolving cwd first would inspect <root>/other/workdir and miss that
	// <root>/ws/task itself is still present as a symlink.
	if err := os.Symlink(filepath.Join(realRoot, "other"), filepath.Join(realRoot, "ws", "task")); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	aged := now.Add(-20 * 24 * time.Hour)
	writeAgedTranscript := func(cwd string) string {
		dir := filepath.Join(config, "projects", encodeTranscriptCwd(cwd))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, "session.jsonl")
		if err := os.WriteFile(file, transcriptOwnershipLine(t, cwd), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{file, dir} {
			if err := os.Chtimes(p, aged, aged); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}

	linkedCwd := filepath.Join(aliasRoot, "ws", "task", "workdir")
	linkedDir := writeAgedTranscript(linkedCwd)

	count, _ := MeasureClaudeOrphanSessions(t.Context(), config, aliasRoot, nil, 14*24*time.Hour, time.Hour, now)
	if count != 0 {
		t.Fatalf("preview count for symlinked task entry = %d, want 0", count)
	}
	removed, _ := PruneClaudeOrphanSessions(t.Context(), config, aliasRoot, nil, 14*24*time.Hour, time.Hour, now, 100, nil)
	if removed != 0 {
		t.Fatalf("removed for symlinked task entry = %d, want 0", removed)
	}
	if _, err := os.Stat(linkedDir); err != nil {
		t.Fatalf("symlinked task transcript dir should be retained: %v", err)
	}

	// An alias workspacesRoot must still reclaim genuinely gone tasks.
	goneCwd := filepath.Join(aliasRoot, "ws", "gone", "workdir")
	goneDir := writeAgedTranscript(goneCwd)
	count, _ = MeasureClaudeOrphanSessions(t.Context(), config, aliasRoot, nil, 14*24*time.Hour, time.Hour, now)
	if count != 1 {
		t.Fatalf("preview count for gone task under aliased root = %d, want 1", count)
	}
	removed, _ = PruneClaudeOrphanSessions(t.Context(), config, aliasRoot, nil, 14*24*time.Hour, time.Hour, now, 100, nil)
	if removed != 1 {
		t.Fatalf("removed for gone task under aliased root = %d, want 1", removed)
	}
	if _, err := os.Stat(goneDir); !os.IsNotExist(err) {
		t.Fatalf("gone task transcript dir under aliased root should be removed: %v", err)
	}
	if _, err := os.Stat(linkedDir); err != nil {
		t.Fatalf("symlinked task transcript dir should still be retained: %v", err)
	}
}

func TestClaudeOrphanSessionsRetainFolderModifiedAfterScan(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(t *testing.T, dir, file, cwd string)
	}{
		{
			name: "append_record_after_scan",
			mutate: func(t *testing.T, _, file, cwd string) {
				f, err := os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0o600)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				if _, err := f.Write(transcriptOwnershipLine(t, cwd)); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "new_file_after_scan",
			mutate: func(t *testing.T, dir, _, cwd string) {
				extra := filepath.Join(dir, "session2.jsonl")
				if err := os.WriteFile(extra, transcriptOwnershipLine(t, cwd), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			root, config := filepath.Join(base, "workspaces"), filepath.Join(base, "claude")
			if err := os.MkdirAll(root, 0o700); err != nil {
				t.Fatal(err)
			}
			cwd := filepath.Join(root, "ws", "gone", "workdir")
			dir := filepath.Join(config, "projects", encodeTranscriptCwd(cwd))
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(dir, "session.jsonl")
			initial := transcriptOwnershipLine(t, cwd)
			if err := os.WriteFile(file, initial, 0o600); err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			aged := now.Add(-20 * 24 * time.Hour)
			for _, p := range []string{file, dir} {
				if err := os.Chtimes(p, aged, aged); err != nil {
					t.Fatal(err)
				}
			}

			prevHook := beforePruneClaudeOrphanDir
			beforePruneClaudeOrphanDir = func(candidateDir string) {
				if candidateDir == dir {
					tc.mutate(t, dir, file, cwd)
				}
			}
			t.Cleanup(func() { beforePruneClaudeOrphanDir = prevHook })

			removed, _ := PruneClaudeOrphanSessions(t.Context(), config, root, nil, 14*24*time.Hour, time.Hour, now, 100, nil)
			if removed != 0 {
				t.Fatalf("removed = %d, want 0 when directory changed after scan", removed)
			}
			if _, err := os.Stat(dir); err != nil {
				t.Fatalf("modified transcript dir should be retained: %v", err)
			}
		})
	}
}

func TestClaudeOrphanSessionsRetainOversizedOrDeepCwd(t *testing.T) {
	for _, tc := range []struct {
		name     string
		buildCwd func(projectCwd string) string
	}{
		{
			name: "64KiB_cwd",
			buildCwd: func(projectCwd string) string {
				return projectCwd + strings.Repeat(string(filepath.Separator)+"a", 32<<10)
			},
		},
		{
			name: "depth_over_limit_under_byte_limit",
			buildCwd: func(projectCwd string) string {
				return projectCwd + strings.Repeat(string(filepath.Separator)+"d", claudeOwnershipMaxCwdDepth+5)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			root, config := filepath.Join(base, "workspaces"), filepath.Join(base, "claude")
			if err := os.MkdirAll(root, 0o700); err != nil {
				t.Fatal(err)
			}
			projectCwd := filepath.Join(root, "ws", "gone", "workdir")
			dir := filepath.Join(config, "projects", encodeTranscriptCwd(projectCwd))
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(dir, "session.jsonl")
			content := append(
				transcriptOwnershipLine(t, projectCwd),
				transcriptOwnershipLine(t, tc.buildCwd(projectCwd))...,
			)
			if err := os.WriteFile(file, content, 0o600); err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			aged := now.Add(-20 * 24 * time.Hour)
			for _, p := range []string{file, dir} {
				if err := os.Chtimes(p, aged, aged); err != nil {
					t.Fatal(err)
				}
			}

			start := time.Now()
			count, _ := MeasureClaudeOrphanSessions(t.Context(), config, root, nil, 14*24*time.Hour, time.Hour, now)
			elapsed := time.Since(start)
			if count != 0 {
				t.Fatalf("preview count = %d, want 0", count)
			}
			if elapsed > 2*time.Second {
				t.Fatalf("deep/oversized cwd scan took %s, expected fast rejection", elapsed)
			}
			removed, _ := PruneClaudeOrphanSessions(t.Context(), config, root, nil, 14*24*time.Hour, time.Hour, now, 100, nil)
			if removed != 0 {
				t.Fatalf("removed = %d, want 0", removed)
			}
			if _, err := os.Stat(dir); err != nil {
				t.Fatalf("transcript dir with oversized/deep cwd should be retained: %v", err)
			}
		})
	}
}

func TestClaudeOrphanSessionsRetainParentDirSegmentCwd(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "workspaces")
	config := filepath.Join(base, "claude")
	outside := filepath.Join(base, "outside", "repo")
	if err := os.MkdirAll(filepath.Join(root, "ws"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "ws", "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	normalCwd := filepath.Join(root, "ws", "gone", "workdir")
	// Build the raw cwd without filepath.Clean so the ".." segment stays intact
	// after the symlink component.
	traversalCwd := filepath.Join(root, "ws", "link") + string(filepath.Separator) + ".." + string(filepath.Separator) + "gone" + string(filepath.Separator) + "workdir"
	dir := filepath.Join(config, "projects", encodeTranscriptCwd(normalCwd))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "session.jsonl")
	content := append(
		transcriptOwnershipLine(t, normalCwd),
		transcriptOwnershipLine(t, traversalCwd)...,
	)
	if err := os.WriteFile(file, content, 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	aged := now.Add(-20 * 24 * time.Hour)
	for _, p := range []string{file, dir} {
		if err := os.Chtimes(p, aged, aged); err != nil {
			t.Fatal(err)
		}
	}

	count, _ := MeasureClaudeOrphanSessions(t.Context(), config, root, nil, 14*24*time.Hour, time.Hour, now)
	if count != 0 {
		t.Fatalf("preview count = %d, want 0 when transcript mixes normal and .. cwd", count)
	}
	removed, _ := PruneClaudeOrphanSessions(t.Context(), config, root, nil, 14*24*time.Hour, time.Hour, now, 100, nil)
	if removed != 0 {
		t.Fatalf("removed = %d, want 0 when transcript mixes normal and .. cwd", removed)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("transcript dir with .. cwd segment should be retained: %v", err)
	}
}

func TestClaudeOrphanSessionsAliasWalkRejectsTaskSelfLink(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "a", "b")
	alias := filepath.Join(base, "a-b")
	config := filepath.Join(base, "claude")
	if err := os.MkdirAll(filepath.Join(root, "ws"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	// Task entry links back to the root itself.
	if err := os.Symlink(root, filepath.Join(root, "ws", "task")); err != nil {
		t.Fatal(err)
	}
	if encodeTranscriptCwd(alias) != encodeTranscriptCwd(root) {
		t.Fatal("fixture alias must share encoded root path")
	}

	now := time.Now()
	aged := now.Add(-20 * 24 * time.Hour)
	writeAgedTranscript := func(projectCwd, recordCwd string) string {
		dir := filepath.Join(config, "projects", encodeTranscriptCwd(projectCwd))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, "session.jsonl")
		if err := os.WriteFile(file, transcriptOwnershipLine(t, recordCwd), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{file, dir} {
			if err := os.Chtimes(p, aged, aged); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}

	selfLinkProject := filepath.Join(alias, "ws", "task", "workdir")
	selfLinkCwd := filepath.Join(selfLinkProject, "repo")
	selfLinkDir := writeAgedTranscript(selfLinkProject, selfLinkCwd)

	count, _ := MeasureClaudeOrphanSessions(t.Context(), config, root, nil, 14*24*time.Hour, time.Hour, now)
	if count != 0 {
		t.Fatalf("preview count = %d, want 0 when alias path traverses task symlink to root", count)
	}
	removed, _ := PruneClaudeOrphanSessions(t.Context(), config, root, nil, 14*24*time.Hour, time.Hour, now, 100, nil)
	if removed != 0 {
		t.Fatalf("removed = %d, want 0 when alias path traverses task symlink to root", removed)
	}
	if _, err := os.Stat(selfLinkDir); err != nil {
		t.Fatalf("transcript dir for task symlink back to root should be retained: %v", err)
	}

	// A genuinely gone task referenced via the same encoded-matching root alias
	// must still be reclaimed while keeping the self-linked task folder intact.
	goneCwd := filepath.Join(alias, "ws", "gone", "workdir")
	goneDir := writeAgedTranscript(goneCwd, goneCwd)
	count, _ = MeasureClaudeOrphanSessions(t.Context(), config, root, nil, 14*24*time.Hour, time.Hour, now)
	if count != 1 {
		t.Fatalf("preview count for gone task via encoded-matching alias = %d, want 1", count)
	}
	removed, _ = PruneClaudeOrphanSessions(t.Context(), config, root, nil, 14*24*time.Hour, time.Hour, now, 100, nil)
	if removed != 1 {
		t.Fatalf("removed for gone task via encoded-matching alias = %d, want 1", removed)
	}
	if _, err := os.Stat(goneDir); !os.IsNotExist(err) {
		t.Fatalf("gone task transcript dir via encoded-matching alias should be removed: %v", err)
	}
	if _, err := os.Stat(selfLinkDir); err != nil {
		t.Fatalf("self-linked task transcript dir should still be retained: %v", err)
	}
}

// Retention covers every entry of a project directory, not only its direct
// children: a session keeps subagent transcripts and tool results in nested
// directories and can write them long after the top-level files went idle.
func TestClaudeOrphanSessionsRetentionCoversNestedEntries(t *testing.T) {
	mainRecord := "session.jsonl"
	nestedRecord := filepath.Join("session", "subagents", "agent.jsonl")
	toolResult := filepath.Join("session", "tool-results", "output.txt")
	largePayload := strings.Repeat("x", 1536<<10) // >1 MiB
	for _, tc := range []struct {
		name string
		// nestedSubdirCwd records a checked-out repo subdirectory of the task
		// as the nested transcript's cwd instead of the task workdir itself.
		nestedSubdirCwd bool
		// largeMainLine makes the main transcript a single line over 1 MiB.
		largeMainLine bool
		// recent is the one entry modified 2 days ago; every other file and
		// directory is 21 days old.
		recent      string
		liveTask    bool
		wantRemoved int
	}{
		{name: "recent_nested_record_with_subdir_cwd", nestedSubdirCwd: true, recent: nestedRecord},
		{name: "recent_nested_record_beside_large_main_line", largeMainLine: true, recent: nestedRecord},
		{name: "recent_nested_record", recent: nestedRecord},
		{name: "recent_nested_tool_result", recent: toolResult},
		{name: "recent_main_record", recent: mainRecord},
		{name: "expired_with_live_task", liveTask: true},
		{name: "expired_with_subdir_cwd", nestedSubdirCwd: true, wantRemoved: 1},
		{name: "expired_with_large_main_line", largeMainLine: true, wantRemoved: 1},
		{name: "expired", wantRemoved: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			root, config := filepath.Join(base, "workspaces"), filepath.Join(base, "claude")
			if err := os.MkdirAll(root, 0o700); err != nil {
				t.Fatal(err)
			}
			taskDir := filepath.Join(root, "ws", "gone")
			if tc.liveTask {
				if err := os.MkdirAll(taskDir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			workdir := filepath.Join(taskDir, "workdir")
			dir := filepath.Join(config, "projects", encodeTranscriptCwd(workdir))

			mainContent := transcriptOwnershipLine(t, workdir)
			if tc.largeMainLine {
				line, err := json.Marshal(map[string]string{
					"type":    "tool_result",
					"cwd":     workdir,
					"content": largePayload,
				})
				if err != nil {
					t.Fatal(err)
				}
				mainContent = append(line, '\n')
			}
			nestedCwd := workdir
			if tc.nestedSubdirCwd {
				nestedCwd = filepath.Join(workdir, "repo", "src")
			}
			files := map[string][]byte{
				mainRecord:   mainContent,
				nestedRecord: transcriptOwnershipLine(t, nestedCwd),
				toolResult:   []byte("tool output\n"),
			}
			for rel, data := range files {
				path := filepath.Join(dir, rel)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, data, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			now := time.Now()
			aged := now.Add(-21 * 24 * time.Hour)
			if err := filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				return os.Chtimes(path, aged, aged)
			}); err != nil {
				t.Fatal(err)
			}
			if tc.recent != "" {
				recent := now.Add(-2 * 24 * time.Hour)
				if err := os.Chtimes(filepath.Join(dir, tc.recent), recent, recent); err != nil {
					t.Fatal(err)
				}
			}

			count, _ := MeasureClaudeOrphanSessions(t.Context(), config, root, nil, 14*24*time.Hour, time.Hour, now)
			if count != tc.wantRemoved {
				t.Errorf("preview count = %d, want %d", count, tc.wantRemoved)
			}
			removed, _ := PruneClaudeOrphanSessions(t.Context(), config, root, nil, 14*24*time.Hour, time.Hour, now, 100, nil)
			if removed != tc.wantRemoved {
				t.Errorf("removed = %d, want %d", removed, tc.wantRemoved)
			}
			if tc.wantRemoved == 1 {
				if _, err := os.Stat(dir); !os.IsNotExist(err) {
					t.Errorf("expired orphan retained: %v", err)
				}
				return
			}
			for rel := range files {
				if _, err := os.Stat(filepath.Join(dir, rel)); err != nil {
					t.Errorf("%s lost from a history that must be retained: %v", rel, err)
				}
			}
		})
	}
}
