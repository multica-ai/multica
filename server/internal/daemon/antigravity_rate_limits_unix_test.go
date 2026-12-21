//go:build unix

package daemon

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

const fakeAgyUsage = `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"3p","buckets":[{"id":"3p-5h","window":"5h","remaining_fraction":1}]},{"name":"Gemini Pro","buckets":[{"id":"gemini-5h","window":"5h","remaining_fraction":0.75,"reset_time":"2026-12-11T21:31:00Z"}]}]}}}`

// rateLimitPosts records the rate-limit reports a daemon sends.
type rateLimitPosts struct {
	mu     sync.Mutex
	bodies []agent.RateLimitSnapshot
}

func (p *rateLimitPosts) all() []agent.RateLimitSnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]agent.RateLimitSnapshot(nil), p.bodies...)
}

func newRateLimitServer(t *testing.T) (*httptest.Server, *rateLimitPosts) {
	t.Helper()
	posts := &rateLimitPosts{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/tasks/task-agy/rate-limits") {
			body, _ := io.ReadAll(r.Body)
			var req struct {
				RateLimits agent.RateLimitSnapshot `json:"rate_limits"`
			}
			if err := json.Unmarshal(body, &req); err != nil {
				t.Errorf("rate limits body %q: %v", body, err)
			}
			posts.mu.Lock()
			posts.bodies = append(posts.bodies, req.RateLimits)
			posts.mu.Unlock()
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	return srv, posts
}

// The run's result must not wait for `agy usage`: the fake CLI answers the
// usage command only once the test has seen the run finish.
func TestRunTaskAntigravityReportsLimitsWithoutHoldingTheResult(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_TASK_CONFIG_ROOT", "")
	dir := t.TempDir()
	t.Setenv("AGY_DIR", dir)
	fakeBin := filepath.Join(dir, "agy")
	writeTestExecutable(t, fakeBin, []byte(`#!/bin/sh
case "$1" in
  --version) echo 1.5.29; exit 0 ;;
  usage)
    while [ ! -f "$AGY_DIR/run-finished" ]; do sleep 0.02; done
    printf '%s\n' '`+fakeAgyUsage+`'
    exit 0 ;;
esac
case " $* " in
  *" -p "*) printf '%s\n' '{"event":"result","result":{"conversation_id":"c1","status":"SUCCESS","response":"done"}}' ;;
esac
`))
	srv, posts := newRateLimitServer(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := &Daemon{
		client: NewClient(srv.URL), logger: logger,
		workspaces: make(map[string]*workspaceState), activeEnvRoots: make(map[string]int),
		agentVersions: map[string]string{"antigravity": "1.5.29"},
		runtimeIndex:  map[string]Runtime{"rt-agy": {ID: "rt-agy", Provider: "antigravity"}},
		cfg: Config{WorkspacesRoot: t.TempDir(), AgentTimeout: 30 * time.Second, ServerBaseURL: srv.URL,
			Agents: map[string]AgentEntry{"antigravity": {Path: fakeBin}}},
	}
	task := Task{
		ID: "task-agy", WorkspaceID: "ws-agy", RuntimeID: "rt-agy", IssueID: "issue-agy",
		AgentID: "agent-agy", AuthToken: "mat_agy_fixture",
		Agent: &AgentData{ID: "agent-agy", Name: "Antigravity Agent", CustomEnv: map[string]string{"AGY_DIR": dir}},
	}
	result, err := d.runTask(context.Background(), task, "antigravity", 0, logger)
	if err != nil || result.Status != "completed" {
		t.Fatalf("runTask = %+v, %v", result, err)
	}
	if got := posts.all(); len(got) != 0 {
		t.Fatalf("limits were posted before the run finished: %+v", got)
	}
	writeTestExecutable(t, filepath.Join(dir, "run-finished"), nil)
	d.waitBackgroundSyncs()

	got := posts.all()
	if len(got) != 1 || len(got[0].Windows) != 2 {
		t.Fatalf("posts = %+v, want one snapshot with both pools", got)
	}
	gemini, other := &got[0].Windows[0], &got[0].Windows[1]
	if gemini.Pool != "Gemini Pro" || other.Pool != "3p" ||
		gemini.Kind != agent.RateLimitWindowSession || gemini.UsedPercent == nil || *gemini.UsedPercent != 25 ||
		other.Kind != agent.RateLimitWindowSession || other.UsedPercent == nil || *other.UsedPercent != 0 {
		t.Fatalf("windows = %+v", got[0].Windows)
	}
}

func TestClaimUsageReadSpacesReadsPerRuntime(t *testing.T) {
	d := &Daemon{}
	start := time.Now()
	if !d.claimUsageRead("rt-1", start) {
		t.Fatal("first read refused")
	}
	if d.claimUsageRead("rt-1", start.Add(usageReadEvery-time.Second)) {
		t.Fatal("second read allowed inside the interval")
	}
	if !d.claimUsageRead("rt-2", start) {
		t.Fatal("another runtime was held back")
	}
	if !d.claimUsageRead("rt-1", start.Add(usageReadEvery)) {
		t.Fatal("read refused after the interval")
	}
}
