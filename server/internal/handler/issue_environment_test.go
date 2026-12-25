package handler

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func issueEnvironmentFixture(t *testing.T) (issueID, taskID string) {
	t.Helper()
	runtimeID := dbfx.Runtime(t, "issue-environment runtime")
	agentID := dbfx.Agent(t, "issue-environment agent", runtimeID)
	issueID = dbfx.Issue(t, "issue-environment issue")
	taskID = dbfx.Task(t, agentID, testutil.Cols{"issue_id": issueID, "runtime_id": runtimeID, "status": "running"})
	dbfx.Cleanup(t, `DELETE FROM issue_environment WHERE task_id = $1`, taskID)
	return issueID, taskID
}

func reportEnvironments(t *testing.T, taskID string, envs ...map[string]any) *testutil.Response {
	t.Helper()
	req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/environments",
		map[string]any{"environments": envs}), "taskId", taskID)
	return testutil.Call(t, testHandler.ReportTaskEnvironments, req)
}

func listEnvironments(t *testing.T, issueID string) map[string]IssueEnvironmentResponse {
	t.Helper()
	var out IssueEnvironmentsResponse
	testutil.Call(t, testHandler.ListIssueEnvironments,
		withURLParam(newRequest(http.MethodGet, "/api/issues/"+issueID+"/environments", nil), "id", issueID)).
		Want(http.StatusOK).JSON(&out)
	byKey := make(map[string]IssueEnvironmentResponse, len(out.Environments))
	for _, env := range out.Environments {
		byKey[env.Name] = env
	}
	return byKey
}

func webEnvironment(state string) map[string]any {
	return map[string]any{
		"key": "config:web", "source": "config", "name": "web", "label": "Web app",
		"url": "http://localhost:41000", "port": 41000, "state": state,
		"started_at": time.Now().Add(-time.Minute).UTC().Format(time.RFC3339),
		"expires_at": time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339),
	}
}

func TestReportTaskEnvironments_SnapshotLifecycle(t *testing.T) {
	issueID, taskID := issueEnvironmentFixture(t)
	vite := map[string]any{"key": "detected:abc", "source": "detected", "name": "node", "url": "http://localhost:5173", "port": 5173, "state": "running"}

	reportEnvironments(t, taskID, webEnvironment("running"), vite).Want(http.StatusOK)
	envs := listEnvironments(t, issueID)
	if len(envs) != 2 || envs["web"].State != "running" || envs["node"].State != "running" {
		t.Fatalf("after first snapshot = %+v", envs)
	}
	if envs["web"].Label != "Web app" || envs["web"].URL != "http://localhost:41000" || envs["web"].Port == nil || *envs["web"].Port != 41000 {
		t.Fatalf("web environment = %+v", envs["web"])
	}
	if envs["web"].ExpiresAt == nil || envs["web"].EndedAt != nil {
		t.Fatalf("web environment times = %+v", envs["web"])
	}

	// The detected server is gone from the next snapshot: it has stopped.
	reportEnvironments(t, taskID, webEnvironment("running")).Want(http.StatusOK)
	envs = listEnvironments(t, issueID)
	if envs["node"].State != "stopped" || envs["node"].EndedAt == nil {
		t.Fatalf("omitted environment = %+v, want stopped and ended", envs["node"])
	}
	if envs["web"].State != "running" || envs["web"].EndedAt != nil {
		t.Fatalf("still-reported environment = %+v", envs["web"])
	}

	// A crashed environment keeps saying so after the daemon drops it.
	reportEnvironments(t, taskID, webEnvironment("exited")).Want(http.StatusOK)
	reportEnvironments(t, taskID).Want(http.StatusOK)
	envs = listEnvironments(t, issueID)
	if envs["web"].State != "exited" || envs["web"].EndedAt == nil {
		t.Fatalf("exited environment = %+v, want exited and ended", envs["web"])
	}
}

func TestReportTaskEnvironments_Kinds(t *testing.T) {
	issueID, taskID := issueEnvironmentFixture(t)
	app := map[string]any{"key": "detected:app", "source": "detected", "kind": "app", "name": "Multica Canary", "state": "running", "detail": "DevTools on localhost:9724"}
	future := map[string]any{"key": "detected:new", "source": "detected", "kind": "tunnel", "name": "future", "url": "http://localhost:4000", "port": 4000, "state": "running"}

	reportEnvironments(t, taskID, webEnvironment("running"), app, future).Want(http.StatusOK)
	envs := listEnvironments(t, issueID)
	if got := envs["Multica Canary"]; got.Kind != "app" || got.LocalKey != "detected:app" || got.URL != "" || got.Port != nil {
		t.Fatalf("app environment = %+v", got)
	}
	// A daemon older than kinds sends none; one newer may send a kind this
	// server does not know. Both read back as a server.
	if envs["web"].Kind != "server" || envs["future"].Kind != "server" {
		t.Fatalf("kinds = web %q, future %q; want server for both", envs["web"].Kind, envs["future"].Kind)
	}
}

func TestReportTaskEnvironments_RestartReopensRow(t *testing.T) {
	issueID, taskID := issueEnvironmentFixture(t)
	reportEnvironments(t, taskID, webEnvironment("running")).Want(http.StatusOK)
	reportEnvironments(t, taskID).Want(http.StatusOK)
	reportEnvironments(t, taskID, webEnvironment("running")).Want(http.StatusOK)

	envs := listEnvironments(t, issueID)
	if len(envs) != 1 || envs["web"].State != "running" || envs["web"].EndedAt != nil {
		t.Fatalf("restarted environment = %+v, want one live row", envs)
	}
}

// MUL-11493: a daemon no longer re-reports an unchanged snapshot every
// minute, so a live environment is unreachable when its runtime is offline,
// not when its own row has not been written for a while.
func TestListIssueEnvironments_UnreachableFollowsTheRuntime(t *testing.T) {
	issueID, taskID := issueEnvironmentFixture(t)
	var runtimeID string
	dbfx.QueryRow(t, `SELECT runtime_id FROM agent_task_queue WHERE id = $1`, taskID).Scan(&runtimeID)
	vite := map[string]any{"key": "detected:abc", "source": "detected", "name": "node", "url": "http://localhost:5173", "port": 5173, "state": "running"}
	reportEnvironments(t, taskID, webEnvironment("running"), vite).Want(http.StatusOK)
	reportEnvironments(t, taskID, webEnvironment("running")).Want(http.StatusOK)
	dbfx.Exec(t, `UPDATE issue_environment SET last_seen_at = now() - interval '10 minutes' WHERE task_id = $1`, taskID)

	if got := listEnvironments(t, issueID)["web"].State; got != "running" {
		t.Fatalf("state of a quiet environment on an online runtime = %q, want running", got)
	}

	dbfx.Exec(t, `UPDATE agent_runtime SET status = 'offline', last_seen_at = now() - interval '4 minutes' WHERE id = $1`, runtimeID)
	envs := listEnvironments(t, issueID)
	if envs["web"].State != "unreachable" {
		t.Fatalf("state on an offline runtime = %q, want unreachable", envs["web"].State)
	}
	// The runtime's heartbeat is newer than the row's last report.
	if seen, err := time.Parse(time.RFC3339, envs["web"].LastSeenAt); err != nil || time.Since(seen) > 5*time.Minute {
		t.Fatalf("last_seen_at = %q, want the runtime's last heartbeat", envs["web"].LastSeenAt)
	}
	if envs["node"].State != "stopped" {
		t.Fatalf("an ended environment on an offline runtime = %q, want stopped", envs["node"].State)
	}

	dbfx.Exec(t, `UPDATE agent_runtime SET status = 'online', last_seen_at = now() WHERE id = $1`, runtimeID)
	dbfx.Exec(t, `UPDATE issue_environment SET runtime_id = gen_random_uuid() WHERE task_id = $1`, taskID)
	if got := listEnvironments(t, issueID)["web"].State; got != "unreachable" {
		t.Fatalf("state on a runtime that is gone = %q, want unreachable", got)
	}
}

// beginSpy counts the transactions a handler opens.
type beginSpy struct {
	pool  *pgxpool.Pool
	count atomic.Int32
}

func (b *beginSpy) Begin(ctx context.Context) (pgx.Tx, error) {
	b.count.Add(1)
	return b.pool.Begin(ctx)
}

// MUL-11493: older daemons re-send every live snapshot once a minute. One that
// repeats what is stored is answered from a single read, with no transaction
// and no write.
func TestReportTaskEnvironments_UnchangedSnapshotWritesNothing(t *testing.T) {
	issueID, taskID := issueEnvironmentFixture(t)
	// Daemons send nanoseconds; Postgres keeps microseconds.
	started := time.Now().Add(-time.Minute).Format(time.RFC3339Nano)
	vite := map[string]any{"key": "detected:abc", "source": "detected", "name": "node", "url": "http://localhost:5173", "port": 5173, "state": "running", "started_at": started}
	web := webEnvironment("running")
	web["expires_at"] = time.Now().Add(24 * time.Hour).Format(time.RFC3339Nano)
	reportEnvironments(t, taskID, web, vite).Want(http.StatusOK)
	var updatedAt time.Time
	dbfx.QueryRow(t, `SELECT max(updated_at) FROM issue_environment WHERE task_id = $1`, taskID).Scan(&updatedAt)

	// Report as a daemon token does in production, so the round trips below
	// are the real ones.
	daemonID := "env-heartbeat-" + taskID
	dbfx.Exec(t, `UPDATE agent_runtime SET daemon_id = $2 WHERE id = (SELECT runtime_id FROM agent_task_queue WHERE id = $1)`, taskID, daemonID)

	spy := &roundTripSpy{pool: testPool}
	tx := &beginSpy{pool: testPool}
	h := *testHandler
	h.Queries = db.New(spy)
	h.TxStarter = tx
	report := func(envs ...map[string]any) ReportTaskEnvironmentsResponse {
		t.Helper()
		var resp ReportTaskEnvironmentsResponse
		req := withURLParam(newDaemonTokenRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/environments",
			map[string]any{"environments": envs, "controllable": true}, testWorkspaceID, daemonID), "taskId", taskID)
		testutil.Call(t, h.ReportTaskEnvironments, req).Want(http.StatusOK).JSON(&resp)
		return resp
	}

	// The first report above was not controllable; this one changes that.
	report(web, vite)
	if tx.count.Load() != 1 {
		t.Fatalf("a changed snapshot opened %d transactions, want 1", tx.count.Load())
	}
	dbfx.QueryRow(t, `SELECT max(updated_at) FROM issue_environment WHERE task_id = $1`, taskID).Scan(&updatedAt)
	spy.take()

	resp := report(vite, web)
	if !resp.ChangesOnly || resp.Accepted != 2 {
		t.Fatalf("response = %+v, want changes_only and 2 accepted", resp)
	}
	if tx.count.Load() != 1 {
		t.Fatalf("an unchanged snapshot opened a transaction")
	}
	// The task's issue is read through the task service, outside this spy:
	// four round trips in all.
	want := []string{"GetAgentTask", "GetAgentRuntime", "ListOpenIssueEnvironmentsByTask"}
	if got := spy.take(); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("round trips = %v, want %v", got, want)
	}
	var after time.Time
	dbfx.QueryRow(t, `SELECT max(updated_at) FROM issue_environment WHERE task_id = $1`, taskID).Scan(&after)
	if !after.Equal(updatedAt) {
		t.Fatalf("an unchanged snapshot wrote rows: updated_at %s -> %s", updatedAt, after)
	}

	// Any stored field that differs still goes through.
	web["label"] = "Web app (renamed)"
	report(web, vite)
	if tx.count.Load() != 2 || listEnvironments(t, issueID)["web"].Label != "Web app (renamed)" {
		t.Fatalf("a changed label was not stored")
	}
	report(web)
	if tx.count.Load() != 3 || listEnvironments(t, issueID)["node"].State != "stopped" {
		t.Fatalf("an environment missing from the snapshot was not ended")
	}
}

func TestReportTaskEnvironments_RejectsInvalidSnapshot(t *testing.T) {
	_, taskID := issueEnvironmentFixture(t)
	cases := map[string]map[string]any{
		"script url":     {"key": "a", "source": "config", "name": "web", "url": "javascript:alert(1)", "state": "running"},
		"unknown source": {"key": "a", "source": "cloud", "name": "web", "state": "running"},
		"unknown state":  {"key": "a", "source": "config", "name": "web", "state": "healthy"},
		"empty name":     {"key": "a", "source": "config", "name": " ", "state": "running"},
		"bad port":       {"key": "a", "source": "config", "name": "web", "port": 70000, "state": "running"},
	}
	for name, env := range cases {
		t.Run(name, func(t *testing.T) {
			reportEnvironments(t, taskID, env).Want(http.StatusBadRequest)
		})
	}
	t.Run("duplicate key", func(t *testing.T) {
		reportEnvironments(t, taskID, webEnvironment("running"), webEnvironment("running")).Want(http.StatusBadRequest)
	})
	if n := dbfx.Count(t, `SELECT count(*) FROM issue_environment WHERE task_id = $1`, taskID); n != 0 {
		t.Fatalf("rejected snapshots stored %d rows", n)
	}
}

func TestReportTaskEnvironments_OtherWorkspaceDaemonCannotReport(t *testing.T) {
	issueID, taskID := issueEnvironmentFixture(t)
	req := withURLParam(newDaemonTokenRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/environments",
		map[string]any{"environments": []any{webEnvironment("running")}},
		"00000000-0000-0000-0000-000000000000", "attacker-daemon"), "taskId", taskID)
	testutil.Call(t, testHandler.ReportTaskEnvironments, req).Want(http.StatusNotFound)

	if envs := listEnvironments(t, issueID); len(envs) != 0 {
		t.Fatalf("environments after a foreign daemon's report = %+v", envs)
	}
}

func TestReportTaskEnvironments_TaskWithoutIssueIsIgnored(t *testing.T) {
	runtimeID := dbfx.Runtime(t, "issue-environment chat runtime")
	agentID := dbfx.Agent(t, "issue-environment chat agent", runtimeID)
	taskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "status": "running"})
	dbfx.Cleanup(t, `DELETE FROM issue_environment WHERE task_id = $1`, taskID)

	// A task with no issue may not resolve to a workspace at all; either way it
	// must not store anything.
	reportEnvironments(t, taskID, webEnvironment("running")).WantOneOf(http.StatusOK, http.StatusNotFound)
	if n := dbfx.Count(t, `SELECT count(*) FROM issue_environment WHERE task_id = $1`, taskID); n != 0 {
		t.Fatalf("issue-less task stored %d environments", n)
	}
}
