package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

const directoryTestAgentID = "12ab5678-1234-4567-890a-123456789abc"

func TestParseAgentLocalDirectories(t *testing.T) {
	directory := t.TempDir()
	encoded, err := json.Marshal(map[string]string{strings.ToUpper(directoryTestAgentID): directory})
	if err != nil {
		t.Fatal(err)
	}
	pathJSON, err := json.Marshal(directory)
	if err != nil {
		t.Fatal(err)
	}
	duplicate := `{"` + directoryTestAgentID + `":` + string(pathJSON) + `,"` + directoryTestAgentID + `":` + string(pathJSON) + `}`
	malformedID := `{"` + strings.ReplaceAll(directoryTestAgentID, "-", "_") + `":` + string(pathJSON) + `}`
	for _, tc := range []struct {
		name, input string
		want        map[string]string
		bad         bool
	}{
		{name: "unset"},
		{name: "empty object", input: "{}", want: map[string]string{}},
		{name: "canonical agent ID", input: string(encoded), want: map[string]string{directoryTestAgentID: directory}},
		{name: "invalid JSON", input: "{", bad: true},
		{name: "duplicate UUID key", input: duplicate, bad: true},
		{name: "malformed UUID separators", input: malformedID, bad: true},
		{name: "null", input: "null", bad: true},
		{name: "array", input: "[]", bad: true},
		{name: "trailing object", input: "{}{}", bad: true},
		{name: "trailing garbage", input: "{} invalid", bad: true},
		{name: "string", input: `"directory"`, bad: true},
		{name: "invalid agent ID", input: `{"agent":"/tmp/work"}`, bad: true},
		{name: "non-string path", input: `{"` + directoryTestAgentID + `":42}`, bad: true},
		{name: "empty path", input: `{"` + directoryTestAgentID + `":""}`, bad: true},
		{name: "relative path", input: `{"` + directoryTestAgentID + `":"work"}`, bad: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseAgentLocalDirectories(tc.input)
			if (err != nil) != tc.bad {
				t.Fatalf("error = %v, want error %v", err, tc.bad)
			}
			if !tc.bad && !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("directories = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLoadConfigAgentLocalDirectories(t *testing.T) {
	stageFakeAgent(t)
	redirectTestHome(t, t.TempDir())
	t.Setenv("SHELL", filepath.Join(t.TempDir(), "missing-shell"))
	directory := t.TempDir()
	raw, _ := json.Marshal(map[string]string{directoryTestAgentID: directory})
	t.Setenv("MULTICA_AGENT_LOCAL_DIRECTORIES", string(raw))
	cfg, err := LoadConfig(Overrides{ServerURL: "http://localhost:0", WorkspacesRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AgentLocalDirectories[directoryTestAgentID] != directory {
		t.Fatalf("configured directory = %q, want %q", cfg.AgentLocalDirectories[directoryTestAgentID], directory)
	}
	t.Setenv("MULTICA_AGENT_LOCAL_DIRECTORIES", `{"bad":"relative"}`)
	if _, err := LoadConfig(Overrides{ServerURL: "http://localhost:0", WorkspacesRoot: t.TempDir()}); err == nil {
		t.Fatal("malformed directory mapping must reject startup")
	}
}

func TestLocalDirectoryAssignmentAgentDefault(t *testing.T) {
	t.Parallel()
	directory := t.TempDir()
	projectDirectory := t.TempDir()
	defaults := map[string]string{directoryTestAgentID: directory}
	const daemonID = "daemon-default-directory"
	ref := func(path, owner string) []ProjectResourceData {
		data, err := json.Marshal(localDirectoryRef{LocalPath: path, DaemonID: owner})
		if err != nil {
			t.Fatal(err)
		}
		return []ProjectResourceData{{ResourceType: localDirectoryResourceType, ResourceRef: data}}
	}
	for _, tc := range []struct {
		name     string
		task     Task
		defaults map[string]string
		want     string
		bad      bool
	}{
		{name: "issue without project", task: Task{AgentID: directoryTestAgentID}, defaults: defaults, want: directory},
		{name: "chat without project", task: Task{AgentID: directoryTestAgentID, ChatSessionID: "chat"}, defaults: defaults, want: directory},
		{name: "unset", task: Task{AgentID: directoryTestAgentID}},
		{name: "other agent", task: Task{AgentID: "other"}, defaults: defaults},
		{name: "project wins", task: Task{AgentID: directoryTestAgentID, ProjectResources: ref(projectDirectory, daemonID)}, defaults: defaults, want: projectDirectory},
		{name: "foreign project binding", task: Task{AgentID: directoryTestAgentID, ProjectResources: ref(projectDirectory, "other-daemon")}, defaults: defaults},
		{name: "non-directory project resource", task: Task{AgentID: directoryTestAgentID, ProjectResources: []ProjectResourceData{{ResourceType: "github_repo"}}}, defaults: defaults, want: directory},
		{name: "coordinator", task: Task{AgentID: directoryTestAgentID, IsLeaderTask: true}, defaults: defaults},
		{name: "quick create without project", task: Task{AgentID: directoryTestAgentID, QuickCreatePrompt: "File an issue"}, defaults: defaults},
		{name: "quick create with project", task: Task{AgentID: directoryTestAgentID, QuickCreatePrompt: "File an issue", ProjectResources: ref(projectDirectory, daemonID)}, defaults: defaults},
		{name: "malformed project binding", task: Task{AgentID: directoryTestAgentID, ProjectResources: []ProjectResourceData{{ResourceType: localDirectoryResourceType, ResourceRef: json.RawMessage(`{`)}}}, defaults: defaults, bad: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := localDirectoryAssignmentForTask(tc.task, daemonID, tc.defaults)
			if (err != nil) != tc.bad {
				t.Fatalf("error = %v, want error %v", err, tc.bad)
			}
			if tc.want == "" {
				if got != nil {
					t.Fatalf("unexpected assignment %+v", got)
				}
				return
			}
			if got == nil || got.AbsPath != tc.want {
				t.Fatalf("assignment = %+v, want directory %q", got, tc.want)
			}
			if got.UsesWorktree() {
				t.Fatal("default assignment must use existing in_place semantics")
			}
		})
	}
}

func TestAgentDefaultDirectoryUsesExistingPathLockAndChatExemption(t *testing.T) {
	t.Parallel()
	directory := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer srv.Close()
	d := &Daemon{cfg: Config{DaemonID: "default-daemon", AgentLocalDirectories: map[string]string{directoryTestAgentID: directory}}, client: NewClient(srv.URL), localPathLocks: NewLocalPathLocker(), logger: slog.Default(), cancelPollInterval: time.Hour}
	worker := Task{ID: "writer", AgentID: directoryTestAgentID, IssueID: "issue"}
	release, abortPhase := d.acquireLocalDirectoryLockIfNeeded(t.Context(), worker, slog.Default(), newTestTaskSlot(0))
	if abortPhase != "" || release == nil {
		t.Fatal("configured issue writer did not acquire its directory lock")
	}
	defer release()
	raw, _ := json.Marshal(localDirectoryRef{LocalPath: directory, DaemonID: d.cfg.DaemonID})
	project, err := findLocalDirectoryAssignment([]ProjectResourceData{{ResourceType: localDirectoryResourceType, ResourceRef: raw}}, d.cfg.DaemonID)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	waiting := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		r, e := d.localPathLocks.Acquire(ctx, project.RealPath, "project-writer", func(string) { close(waiting) })
		if r != nil {
			r()
		}
		done <- e
	}()
	select {
	case <-waiting:
	case e := <-done:
		t.Fatalf("project writer bypassed default writer's lock: %v", e)
	case <-time.After(5 * time.Second):
		t.Fatal("project writer never reached path lock")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("waiting writer error = %v", err)
	}
	chatCtx, chatCancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer chatCancel()
	chatRelease, abortPhase := d.acquireLocalDirectoryLockIfNeeded(chatCtx, Task{ID: "chat", AgentID: directoryTestAgentID, ChatSessionID: "session"}, slog.Default(), newTestTaskSlot(0))
	if chatRelease != nil {
		chatRelease()
	}
	if abortPhase != "" || chatRelease != nil {
		t.Fatal("chat did not retain its existing path-lock exemption")
	}
}

func TestAgentDefaultDirectoryMissingPathFailsBeforeExecution(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "missing")
	type failReport struct {
		Error         string `json:"error"`
		FailureReason string `json:"failure_reason"`
	}
	failures := make(chan failReport, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/fail") {
			var body failReport
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode failure report: %v", err)
			}
			failures <- body
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	d := &Daemon{cfg: Config{DaemonID: "default-daemon", AgentLocalDirectories: map[string]string{directoryTestAgentID: missing}}, client: NewClient(srv.URL), localPathLocks: NewLocalPathLocker(), logger: slog.Default()}
	release, abortPhase := d.acquireLocalDirectoryLockIfNeeded(t.Context(), Task{ID: "missing-directory-task", AgentID: directoryTestAgentID}, slog.Default(), newTestTaskSlot(0))
	if release != nil {
		release()
	}
	if abortPhase != "failed" {
		t.Fatal("missing configured directory silently fell back to managed execution")
	}
	select {
	case body := <-failures:
		if got := taskfailure.NormalizeDaemonReason(body.FailureReason, body.Error); got != "local_directory_error" {
			t.Fatalf("failure reason = %q, want local_directory_error", got)
		}
		if !strings.Contains(body.Error, agentLocalDirectoriesEnv) {
			t.Fatalf("missing agent-default directory diagnostic: %q", body.Error)
		}
	default:
		t.Fatal("missing configured directory was not reported as a run failure")
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("configured path must not be created: %v", err)
	}
}

func TestAgentDefaultDirectoryMissingAfterPathLockWait(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	dir := filepath.Join(parent, "agent-default")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	locker := NewLocalPathLocker()
	releaseHolder, err := locker.Acquire(ctx, realDir, "holder", nil)
	if err != nil {
		t.Fatal(err)
	}
	var finishHolder sync.Once
	defer finishHolder.Do(releaseHolder)

	type failure struct {
		Reason string `json:"failure_reason"`
		Error  string `json:"error"`
	}
	failures := make(chan failure, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case strings.HasSuffix(req.URL.Path, "/wait-local-directory"):
			if err := os.Rename(dir, filepath.Join(parent, "moved")); err != nil {
				t.Errorf("move agent-default directory while waiting: %v", err)
			}
			finishHolder.Do(releaseHolder)
		case strings.HasSuffix(req.URL.Path, "/fail"):
			var report failure
			if err := json.NewDecoder(req.Body).Decode(&report); err != nil {
				t.Errorf("decode terminal report: %v", err)
			}
			failures <- report
		default:
			t.Errorf("unexpected daemon call: %s %s", req.Method, req.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	d := &Daemon{
		cfg: Config{
			DaemonID:              "default-daemon",
			AgentLocalDirectories: map[string]string{directoryTestAgentID: dir},
		},
		client:         NewClient(srv.URL),
		localPathLocks: locker,
		logger:         slog.Default(),
	}
	task := Task{ID: "waiter", AgentID: directoryTestAgentID, IssueID: "issue"}
	release, abortPhase := d.acquireLocalDirectoryLockIfNeeded(ctx, task, slog.Default(), newTestTaskSlot(0))
	if release != nil {
		release()
		t.Error("waiter kept the lock for the missing directory")
	}
	if abortPhase != "failed" {
		t.Fatal("waiter continued after its agent-default directory moved")
	}
	select {
	case report := <-failures:
		if report.Reason != "local_directory_error" || !strings.Contains(report.Error, agentLocalDirectoriesEnv) {
			t.Errorf("failure should identify the agent-default setting: %+v", report)
		}
	default:
		t.Fatal("missing terminal failure report")
	}
	next, err := locker.Acquire(ctx, realDir, "next", nil)
	if err != nil {
		t.Fatalf("waiter did not release the path lock: %v", err)
	}
	next()
}
