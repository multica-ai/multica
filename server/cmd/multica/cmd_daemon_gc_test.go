package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon"
	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

func seedCLIGCTaskDir(t *testing.T, root, wsID, taskID string) string {
	t.Helper()
	taskDir := filepath.Join(root, wsID, taskID)
	if err := os.MkdirAll(filepath.Join(taskDir, "workdir", "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(taskDir, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	owner, _ := json.Marshal(execenv.EnvRootOwner{WorkspaceID: wsID, TaskID: taskID})
	if err := os.WriteFile(filepath.Join(taskDir, ".task_owner"), owner, 0o644); err != nil {
		t.Fatal(err)
	}
	meta, _ := json.Marshal(execenv.GCMeta{
		Kind:        execenv.GCKindIssue,
		IssueID:     "iss-1",
		WorkspaceID: wsID,
		TaskID:      taskID,
		CompletedAt: time.Now(),
	})
	if err := os.WriteFile(filepath.Join(taskDir, ".gc_meta.json"), meta, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taskDir, "workdir", "node_modules", "pkg.js"), bytes.Repeat([]byte("a"), 256), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taskDir, "logs", "run.log"), []byte("log"), 0o644); err != nil {
		t.Fatal(err)
	}
	return taskDir
}

func TestDaemonGC_DryRunAndArtifactsOnlyCLI(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MULTICA_TASK_ID", "")
	t.Setenv("MULTICA_DAEMON_PORT", "")

	root := t.TempDir()
	taskDir := seedCLIGCTaskDir(t, root, "ws-cli", "task1111")

	// 1. --dry-run --artifacts-only --output json must not touch disk.
	var dryOut bytes.Buffer
	origStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	rootCmd.SetArgs([]string{"daemon", "gc", "--dry-run", "--artifacts-only", "--workspaces-root", root, "--output", "json"})
	execErr := rootCmd.Execute()
	w.Close()
	os.Stdout = origStdout
	_, _ = dryOut.ReadFrom(r)
	r.Close()
	if execErr != nil {
		t.Fatalf("daemon gc --dry-run failed: %v", execErr)
	}

	var dryReport daemon.ManualGCReport
	if err := json.Unmarshal(dryOut.Bytes(), &dryReport); err != nil {
		t.Fatalf("unmarshal dry-run report (%q): %v", dryOut.String(), err)
	}
	if !dryReport.DryRun || !dryReport.ArtifactsOnly || dryReport.TotalBytesReclaimed != 256 {
		t.Fatalf("unexpected dry-run report: %+v", dryReport)
	}
	if _, err := os.Stat(filepath.Join(taskDir, "workdir", "node_modules", "pkg.js")); err != nil {
		t.Fatalf("dry-run deleted artifact on disk: %v", err)
	}

	// 2. Apply --artifacts-only --output json actually removes node_modules and preserves logs.
	var applyOut bytes.Buffer
	r2, w2, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w2
	rootCmd.SetArgs([]string{"daemon", "gc", "--dry-run=false", "--artifacts-only", "--workspaces-root", root, "--output", "json"})
	execErr = rootCmd.Execute()
	w2.Close()
	os.Stdout = origStdout
	_, _ = applyOut.ReadFrom(r2)
	r2.Close()
	if execErr != nil {
		t.Fatalf("daemon gc apply failed: %v", execErr)
	}

	var applyReport daemon.ManualGCReport
	if err := json.Unmarshal(applyOut.Bytes(), &applyReport); err != nil {
		t.Fatalf("unmarshal apply report (%q): %v", applyOut.String(), err)
	}
	if applyReport.DryRun || applyReport.TotalBytesReclaimed != 256 {
		t.Fatalf("unexpected apply report: %+v", applyReport)
	}
	if _, err := os.Stat(filepath.Join(taskDir, "workdir", "node_modules")); !os.IsNotExist(err) {
		t.Fatalf("expected node_modules removed, stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(taskDir, "logs", "run.log")); err != nil {
		t.Fatalf("expected logs preserved: %v", err)
	}
}

func TestDaemonGC_RejectsManagedTaskContext(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MULTICA_TASK_ID", "11111111-1111-1111-1111-111111111111")

	rootCmd.SetArgs([]string{"daemon", "gc", "--dry-run"})
	err := rootCmd.Execute()
	if err == nil {
		t.Fatal("expected daemon gc to fail inside a daemon-managed task")
	}
}

func TestDaemonGC_ForwardsToRunningDaemon(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MULTICA_TASK_ID", "")

	var gotOpts daemon.ManualGCOptions
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			json.NewEncoder(w).Encode(map[string]any{
				"status":  "running",
				"pid":     os.Getpid(),
				"profile": "",
			})
		case "/gc":
			_ = json.NewDecoder(r.Body).Decode(&gotOpts)
			json.NewEncoder(w).Encode(daemon.ManualGCReport{
				WorkspacesRoot:      "/fake/root",
				DryRun:              gotOpts.DryRun,
				ArtifactsOnly:       gotOpts.ArtifactsOnly,
				ViaDaemon:           true,
				TotalItems:          1,
				TotalBytesReclaimed: 1024,
				Items: []daemon.ManualGCItem{{
					Path:   "/fake/root/ws/t1",
					Action: "remove_artifacts",
					Reason: "manual artifacts-only cleanup",
					Bytes:  1024,
				}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	portStr := srv.URL[strings.LastIndex(srv.URL, ":")+1:]
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("parse port: %v", err)
	}
	if err := publishDaemonPort("", daemonPortRecord{Port: port, PID: os.Getpid()}); err != nil {
		t.Fatalf("publishDaemonPort: %v", err)
	}

	var out bytes.Buffer
	origStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	rootCmd.SetArgs([]string{"daemon", "gc", "--dry-run", "--artifacts-only=false", "--max-bytes", "10GB", "--workspaces-root=", "--output", "json"})
	execErr := rootCmd.Execute()
	w.Close()
	os.Stdout = origStdout
	_, _ = out.ReadFrom(r)
	r.Close()
	if execErr != nil {
		t.Fatalf("daemon gc via live daemon failed: %v", execErr)
	}

	if !gotOpts.DryRun || !gotOpts.HasMaxBytes || gotOpts.MaxBytes != 10*1000*1000*1000 {
		t.Fatalf("unexpected forwarded options: %+v", gotOpts)
	}
	var report daemon.ManualGCReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("unmarshal report: %v", err)
	}
	if !report.ViaDaemon || report.TotalBytesReclaimed != 1024 {
		t.Fatalf("unexpected report: %+v", report)
	}

	// Passing --workspaces-root equal to the running daemon's own workspaces
	// root must still forward to /gc rather than bypassing the live daemon.
	defaultRoot, err := resolveWorkspacesRootForProfile("", "")
	if err != nil {
		t.Fatalf("resolveWorkspacesRootForProfile: %v", err)
	}
	gotOpts = daemon.ManualGCOptions{}
	var out2 bytes.Buffer
	r2, w2, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w2
	rootCmd.SetArgs([]string{"daemon", "gc", "--dry-run", "--workspaces-root", defaultRoot, "--output", "json"})
	execErr = rootCmd.Execute()
	w2.Close()
	os.Stdout = origStdout
	_, _ = out2.ReadFrom(r2)
	r2.Close()
	if execErr != nil {
		t.Fatalf("daemon gc with explicit matching root failed: %v", execErr)
	}
	var report2 daemon.ManualGCReport
	if err := json.Unmarshal(out2.Bytes(), &report2); err != nil {
		t.Fatalf("unmarshal report2: %v", err)
	}
	if !report2.ViaDaemon {
		t.Fatalf("expected explicit --workspaces-root matching daemon root to forward via /gc, got %+v", report2)
	}
}

func TestDaemonGC_ProfileLockGuard(t *testing.T) {
	runGC := func(t *testing.T, profile string, dryRun bool, root string) (string, string, error) {
		var errBuf bytes.Buffer
		cmd := daemonStatusCmdFor(t, profile, "json")
		cmd.SetContext(t.Context())
		cmd.SetErr(&errBuf)
		cmd.Flags().Bool("dry-run", dryRun, "")
		cmd.Flags().Bool("artifacts-only", true, "")
		cmd.Flags().String("workspaces-root", root, "")
		out, err := captureStdout(t, func() error { return runDaemonGC(cmd, nil) })
		return out, errBuf.String(), err
	}
	assertDryRun := func(t *testing.T, profile, warn, artifact string) {
		out, errOut, err := runGC(t, profile, true, "")
		var r daemon.ManualGCReport
		if _, statErr := os.Stat(artifact); err != nil || statErr != nil || !strings.Contains(errOut, warn) || json.Unmarshal([]byte(out), &r) != nil || !r.DryRun || r.TotalBytesReclaimed != 256 {
			t.Fatalf("dry-run: err=%v, stat=%v, stderr=%q, stdout=%q", err, statErr, errOut, out)
		}
	}
	setup := func(t *testing.T, profile string, health map[string]any) (string, string) {
		clearDaemonTaskEnv(t)
		t.Setenv("MULTICA_WORKSPACES_ROOT", "")
		mkProfiles(t, profile)
		serveHealthAs(t, profile, health)
		root, _ := resolveWorkspacesRootForProfile(profile, "")
		return root, filepath.Join(seedCLIGCTaskDir(t, root, "ws-cli", "task1111"), "workdir", "node_modules", "pkg.js")
	}
	for _, tc := range []struct {
		name, profile string
		health        map[string]any
	}{
		{"held_lock", "gc-no-health-test", map[string]any{"status": "stopped"}},
		{"identity_mismatch", "gc-mismatch-test", map[string]any{"profile": "other-profile"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, artifact := setup(t, tc.profile, tc.health)
			child, release := startStopLockHolder(t, tc.profile, false)
			for _, arg := range []string{"", root} {
				if _, _, err := runGC(t, tc.profile, false, arg); err == nil || !strings.Contains(err.Error(), "profile lock") || !strings.Contains(err.Error(), "--dry-run") || !strings.Contains(err.Error(), "--force --profile "+tc.profile) {
					t.Fatalf("apply(root=%q) = %v, want profile-lock refusal", arg, err)
				}
			}
			if tc.name == "held_lock" {
				otherRoot := t.TempDir()
				otherMod := filepath.Join(seedCLIGCTaskDir(t, otherRoot, "ws-cli", "task2222"), "workdir", "node_modules")
				_, _, err := runGC(t, tc.profile, false, otherRoot)
				if _, statErr := os.Stat(otherMod); err != nil || !os.IsNotExist(statErr) {
					t.Fatalf("unrelated root apply: err=%v, stat=%v", err, statErr)
				}
			}
			assertDryRun(t, tc.profile, "profile lock", artifact)
			if err := os.WriteFile(release, nil, 0o600); err != nil || child.Wait() != nil {
				t.Fatalf("release lock holder: %v", err)
			}
			_, _, err := runGC(t, tc.profile, false, "")
			if _, statErr := os.Stat(artifact); err != nil || !os.IsNotExist(statErr) {
				t.Fatalf("apply after release: err=%v, stat=%v", err, statErr)
			}
		})
	}
	t.Run("lock_probe_error", func(t *testing.T) {
		_, artifact := setup(t, "gc-lock-err-test", map[string]any{"status": "stopped"})
		if err := os.MkdirAll(filepath.Join(daemonDirForProfile("gc-lock-err-test"), "daemon.lock"), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, _, err := runGC(t, "gc-lock-err-test", false, ""); err == nil || !strings.Contains(err.Error(), "check daemon profile lock") {
			t.Fatalf("apply with lock error = %v, want check daemon profile lock", err)
		}
		assertDryRun(t, "gc-lock-err-test", "could not check", artifact)
	})
}
