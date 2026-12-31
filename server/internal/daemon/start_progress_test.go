package daemon

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// A server that announces the launch itself gets no progress report at all. An
// older one still gets the launch, which its chat channels depend on, and no
// longer the finishing report, which nothing reads.
func TestHandleTaskReportsLaunchOnlyToOlderServers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	for _, tc := range []struct {
		name, startResponse string
		wantSteps           []int
	}{
		{name: "older server", startResponse: `{"id":"task-1","status":"running"}`, wantSteps: []int{1}},
		{name: "server announces the launch", startResponse: `{"id":"task-1","status":"running","start_progress_published":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeBin := filepath.Join(t.TempDir(), "claude")
			writeTestExecutable(t, fakeBin, []byte(`#!/bin/sh
IFS= read -r _
printf '%s\n' '{"type":"system","session_id":"sess-start-progress"}'
printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"session_id":"sess-start-progress","result":"done"}'
`))

			var mu sync.Mutex
			var steps []int
			completed := false
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/start"):
					_, _ = io.WriteString(w, tc.startResponse)
					return
				case strings.HasSuffix(r.URL.Path, "/progress"):
					var body struct {
						Step int `json:"step"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Errorf("decode progress report: %v", err)
					}
					mu.Lock()
					steps = append(steps, body.Step)
					mu.Unlock()
				case strings.HasSuffix(r.URL.Path, "/complete"):
					mu.Lock()
					completed = true
					mu.Unlock()
				}
				_, _ = io.WriteString(w, `{}`)
			}))
			t.Cleanup(srv.Close)

			d := &Daemon{
				client:             NewClient(srv.URL),
				logger:             slog.New(slog.NewTextHandler(io.Discard, nil)),
				workspaces:         make(map[string]*workspaceState),
				runtimeIndex:       map[string]Runtime{"rt-1": {ID: "rt-1", Provider: "claude"}},
				activeEnvRoots:     make(map[string]int),
				cancelPollInterval: time.Hour,
				cfg: Config{
					WorkspacesRoot: t.TempDir(),
					AgentTimeout:   30 * time.Second,
					ServerBaseURL:  srv.URL,
					Agents:         map[string]AgentEntry{"claude": {Path: fakeBin}},
				},
			}
			d.runner = taskRunnerFunc(d.runTask)
			d.handleTask(t.Context(), Task{
				ID: "task-1", WorkspaceID: "workspace-1", RuntimeID: "rt-1", IssueID: "issue-1", AgentID: "agent-1",
				AuthToken: "mat_start_progress", Agent: &AgentData{ID: "agent-1", Name: "test-agent"},
			}, newTestTaskSlot(0))

			mu.Lock()
			defer mu.Unlock()
			if !completed {
				t.Fatal("the run did not complete, so the finishing report was never due")
			}
			if !slices.Equal(steps, tc.wantSteps) {
				t.Fatalf("reported steps = %v, want %v", steps, tc.wantSteps)
			}
		})
	}
}
