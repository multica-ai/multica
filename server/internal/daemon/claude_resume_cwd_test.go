package daemon

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

func TestClaudeResumeRecordedCwd(t *testing.T) {
	for _, tt := range []struct {
		name        string
		worktree    bool
		removePrior bool
		recorded    string
		previous    string
		longLine    bool
		custom      bool
		wantResume  bool
	}{
		{name: "reused workdir and existing recorded cwd", recorded: "current", wantResume: true},
		{name: "reused workdir and deleted recorded cwd", recorded: "deleted"},
		{name: "reused workdir and recorded cwd is a file", recorded: "file"},
		{name: "custom command retains resume", recorded: "deleted", custom: true, wantResume: true},
		{name: "continued worktree and deleted prior cwd", worktree: true, removePrior: true, recorded: "prior", wantResume: true},
		{name: "continued worktree without recorded cwd and deleted prior cwd", worktree: true, removePrior: true, wantResume: true},
		{name: "continued worktree with valid recorded cwd and deleted prior cwd", worktree: true, removePrior: true, recorded: "current", wantResume: true},
		{name: "continued worktree and existing prior cwd", worktree: true, recorded: "prior", wantResume: true},
		{name: "latest cwd supersedes deleted earlier cwd", recorded: "current", previous: "deleted", wantResume: true},
		{name: "latest deleted cwd supersedes existing earlier cwd", recorded: "deleted", previous: "current"},
		{name: "large entry before recorded cwd", recorded: "deleted", longLine: true},
		{name: "no recorded cwd", wantResume: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root, configDir := t.TempDir(), t.TempDir()
			priorDir := filepath.Join(root, "prior")
			if err := os.Mkdir(priorDir, 0o700); err != nil {
				t.Fatal(err)
			}
			workDir := priorDir
			if tt.worktree {
				workDir = filepath.Join(root, "current")
				if err := os.Mkdir(workDir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			filePath := filepath.Join(root, "file")
			if err := os.WriteFile(filePath, []byte("not a directory"), 0o600); err != nil {
				t.Fatal(err)
			}
			paths := map[string]string{
				"current": workDir,
				"prior":   priorDir,
				"deleted": filepath.Join(root, "deleted"),
				"file":    filePath,
			}
			line := func(cwd string) string {
				t.Helper()
				data, err := json.Marshal(map[string]string{"type": "user", "cwd": paths[cwd]})
				if err != nil {
					t.Fatal(err)
				}
				return string(data) + "\n"
			}
			transcript := "{\"type\":\"file-history-snapshot\"}\n"
			if tt.previous != "" {
				transcript += line(tt.previous)
			}
			if tt.longLine {
				transcript += `{"type":"assistant","message":"` + strings.Repeat("x", 2<<20) + `"}` + "\n"
			}
			if tt.recorded != "" {
				transcript += line(tt.recorded)
			}
			const sessionID = "session-cwd"
			transcriptPath := filepath.Join(configDir, "projects", encodeTranscriptCwd(priorDir), sessionID+".jsonl")
			if err := os.MkdirAll(filepath.Dir(transcriptPath), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(transcriptPath, []byte(transcript), 0o600); err != nil {
				t.Fatal(err)
			}
			if tt.removePrior {
				if err := os.RemoveAll(priorDir); err != nil {
					t.Fatal(err)
				}
			}
			task := Task{PriorSessionID: sessionID, PriorWorkDir: priorDir, Agent: &AgentData{CustomEnv: map[string]string{"CLAUDE_CONFIG_DIR": configDir}}}
			taskCtx := execenv.TaskContextForEnv{PriorSessionResumed: true}
			migrated := false
			if tt.worktree {
				env := &execenv.Environment{WorkDir: workDir, LocalWorktree: &execenv.LocalWorktree{Continued: true}}
				migrated = migrateWorktreeTranscript(testTranscriptStore("claude", task.Agent.CustomEnv, nil), env, sessionID, workDir, priorDir, slog.Default())
				if !migrated {
					t.Fatal("fixture transcript did not migrate")
				}
			}
			got := gateResumeToReachableSession(&task, &taskCtx, "claude", workDir, true, !tt.custom, false, migrated, slog.Default())
			if got != tt.wantResume || (task.PriorSessionID == sessionID) != tt.wantResume || taskCtx.PriorSessionResumed != tt.wantResume || task.PriorSessionResumeUnavailable == tt.wantResume || taskCtx.PriorSessionResumeUnavailable == tt.wantResume {
				t.Fatalf("reachable=%v session=%q resumed=%v taskUnavailable=%v ctxUnavailable=%v; want resume=%v", got, task.PriorSessionID, taskCtx.PriorSessionResumed, task.PriorSessionResumeUnavailable, taskCtx.PriorSessionResumeUnavailable, tt.wantResume)
			}
			if info, err := os.Stat(workDir); err != nil || !info.IsDir() {
				t.Fatalf("current workdir is not usable: %v", err)
			}
		})
	}
}

func TestClaudeResumeTranscriptLookup(t *testing.T) {
	for _, tt := range []struct {
		name           string
		local          string
		fallback       string
		wantResume     bool
		relativeConfig bool
	}{
		{name: "current project wins over newer stale copy", local: "current", fallback: "deleted", wantResume: true},
		{name: "other project contains stale cwd", fallback: "deleted"},
		{name: "other project contains valid cwd", fallback: "current", wantResume: true},
		{name: "missing transcript preserves existing behavior", wantResume: true},
		{name: "relative config uses launch workdir", local: "deleted", relativeConfig: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			workDir := t.TempDir()
			configDir := t.TempDir()
			configValue := configDir
			if tt.relativeConfig {
				configValue = ".claude-config"
				configDir = filepath.Join(workDir, configValue)
			}
			const sessionID = "session-lookup"
			paths := map[string]string{"current": workDir, "deleted": filepath.Join(t.TempDir(), "deleted")}
			writeTranscript := func(project, which string, mtime time.Time) {
				t.Helper()
				path := filepath.Join(configDir, "projects", project, sessionID+".jsonl")
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				data, err := json.Marshal(map[string]string{"type": "user", "cwd": paths[which]})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(path, mtime, mtime); err != nil {
					t.Fatal(err)
				}
			}
			now := time.Now()
			if tt.local != "" {
				writeTranscript(encodeTranscriptCwd(workDir), tt.local, now.Add(-time.Hour))
			}
			if tt.fallback != "" {
				writeTranscript("another-project", tt.fallback, now)
			}
			task := Task{PriorSessionID: sessionID, PriorWorkDir: workDir, Agent: &AgentData{CustomEnv: map[string]string{"CLAUDE_CONFIG_DIR": configValue}}}
			taskCtx := execenv.TaskContextForEnv{PriorSessionResumed: true}
			got := gateResumeToReachableSession(&task, &taskCtx, "claude", workDir, true, true, false, false, slog.Default())
			if got != tt.wantResume || (task.PriorSessionID == sessionID) != tt.wantResume {
				t.Fatalf("reachable=%v session=%q; want resume=%v", got, task.PriorSessionID, tt.wantResume)
			}
		})
	}
}
