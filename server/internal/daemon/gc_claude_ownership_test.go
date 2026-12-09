package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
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
