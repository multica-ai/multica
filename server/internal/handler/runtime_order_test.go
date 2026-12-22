package handler

import (
	"context"
	"github.com/multica-ai/multica/server/internal/testutil"
	"testing"
	"time"
)

func TestLocalRuntimeOrder(t *testing.T) {
	if testHandler == nil {
		t.Skip("database unavailable")
	}
	ctx := context.Background()
	h, _ := newWorkbenchHandler(t, true)
	local := testutil.Cols{"runtime_mode": "local"}
	a := dbfx.Runtime(t, "A", local)
	b := dbfx.Runtime(t, "B", local)
	cloud := dbfx.Runtime(t, "Cloud")
	id := dbfx.Agent(t, "Portable", a, local)
	key := book{parseUUID(testWorkspaceID), "agent", parseUUID(id)}
	user := parseUUID(testUserID)
	queued := dbfx.Task(t, id, testutil.Cols{"runtime_id": a})
	running := dbfx.Task(t, id, testutil.Cols{"runtime_id": a, "status": "running"})
	defer testPool.Exec(ctx, "DELETE FROM notebook_preference WHERE subject_id=$1", id)
	route := func(ids ...string) {
		t.Helper()
		if err := h.routeDevices(ctx, key, user, ids); err != nil {
			t.Fatal(err)
		}
	}
	check := func(target string) {
		t.Helper()
		agent, e := h.Queries.GetAgent(ctx, key.id)
		if e != nil || uuidToString(agent.RuntimeID) != target {
			t.Fatal("wrong route", e)
		}
		for task, want := range map[string]string{queued: target, running: a} {
			row, e := h.Queries.GetAgentTask(ctx, parseUUID(task))
			if e != nil || uuidToString(row.RuntimeID) != want {
				t.Fatalf("task %s moved incorrectly %v", task, e)
			}
		}
	}
	if h.routeDevices(ctx, key, user, []string{cloud, a}) == nil || h.routeDevices(ctx, key, key.id, []string{a, b}) == nil {
		t.Fatal("accepted incompatible device or caller")
	}
	route(b, a)
	check(a)
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='failed' WHERE id=$1", running)
	route()
	check(b)
	dbfx.Exec(t, "UPDATE agent_runtime SET status='offline' WHERE id=$1", b)
	route()
	check(a)
	dbfx.Exec(t, "UPDATE agent_runtime SET status='offline' WHERE id=$1", a)
	route()
	check(a)
	dbfx.Exec(t, "UPDATE agent_runtime SET status='online' WHERE id=$1", b)
	route()
	check(b)
}

// A send already holding the agent may need a key-share lock on the
// destination runtime while routing waits. Neither side may deadlock.
func TestLocalRuntimeOrderConcurrentEnqueue(t *testing.T) {
	if testHandler == nil {
		t.Skip("database unavailable")
	}
	ctx := t.Context()
	h, _ := newWorkbenchHandler(t, true)
	local := testutil.Cols{"runtime_mode": "local"}
	from := dbfx.Runtime(t, "Source", local)
	to := dbfx.Runtime(t, "Destination", local)
	id := dbfx.Agent(t, "Concurrently routed", from, local)
	b := book{parseUUID(testWorkspaceID), "agent", parseUUID(id)}
	defer testPool.Exec(context.Background(), "DELETE FROM notebook_preference WHERE subject_id=$1", id)
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	var pid int
	if err = tx.QueryRow(ctx, "SELECT pg_backend_pid() FROM agent WHERE id=$1 FOR UPDATE", id).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- h.routeDevices(ctx, b, parseUUID(testUserID), []string{to, from}) }()
	if !waitForWaiterBlockedBy(t, pid, 5*time.Second) {
		t.Fatal("route did not wait for agent")
	}
	if _, err = tx.Exec(ctx, "SELECT id FROM agent_runtime WHERE id=$1 FOR KEY SHARE NOWAIT", to); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
}
