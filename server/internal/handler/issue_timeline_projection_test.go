package handler

import (
	"bytes"
	"context"
	"net/http"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Inspect actual rows before Go decoding. A compact HTTP response alone
// cannot tell whether the database sent the full provider output.
type timelineReadPool struct {
	*pgxpool.Pool
	reads int
	full  bool
}

type timelineReadRows struct {
	pgx.Rows
	pool *timelineReadPool
}

func (p *timelineReadPool) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	rows, err := p.Pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return &timelineReadRows{Rows: rows, pool: p}, nil
}

func (r *timelineReadRows) Next() bool {
	if !r.Rows.Next() {
		return false
	}
	for i, col := range r.FieldDescriptions() {
		if col.Name == "result" {
			r.pool.reads++
			if bytes.Contains(r.RawValues()[i], []byte("provider-only")) {
				r.pool.full = true
			}
		}
	}
	return true
}

func TestIssueTimelineReadsOnlyInlineReplies(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	f := newFamilyFixture(t)
	for _, v := range []string{`{"comment":"答复🚀","output":"provider-only"}`, `{"comment":"","output":"provider-only"}`, `{"comment":false}`, `{"comment":null}`, `{"output":"provider-only"}`, `null`, `[]`} {
		dbfx.Task(t, f.agentID, testutil.Cols{"issue_id": f.parentID, "status": "completed", "runtime_id": handlerTestRuntimeID(t), "result": v, "handoff_note": "private note"})
	}
	child := f.task(t, f.childA, "completed")
	active := f.task(t, f.parentID, "running")
	dbfx.Exec(t, `UPDATE agent_task_queue SET result='{"output":"provider-only","comment":"reply"}', handoff_note='note' WHERE id IN ($1,$2)`, child, active)
	f.task(t, f.unrelated, "completed")
	for _, scope := range []string{"", "scope=subtree", "active=true", "scope=subtree&active=true"} {
		history := runsRequest(t, f.parentID, scope)
		want := map[string]AgentTaskResponse{}
		for _, row := range history {
			if row.HandoffNote == "" {
				t.Fatal("full history lost handoff note")
			}
			want[row.ID] = issueTimelineTaskResponse(row)
		}
		primary, replica := &timelineReadPool{Pool: testPool}, &timelineReadPool{Pool: testPool}
		h := *testHandler
		h.Queries = db.New(primary)
		h.ReadSelector = dbreader.New(h.Queries, replica, nil)
		req := withURLParam(newRequest(http.MethodGet, "/api/issues/"+f.parentID+"/task-runs?view=timeline&"+scope, nil), "id", f.parentID)
		var got []AgentTaskResponse
		testutil.Call(t, h.ListTasksByIssue, req).Want(http.StatusOK).JSON(&got)
		for _, row := range got {
			if !reflect.DeepEqual(row, want[row.ID]) {
				t.Fatalf("%s: timeline differs from history projection for %s", scope, row.ID)
			}
			delete(want, row.ID)
		}
		if len(want) != 0 || len(got) == 0 {
			t.Fatalf("%s: missing runs", scope)
		}
		if primary.full || replica.full {
			t.Errorf("%s: timeline fetched provider output", scope)
		}
		if primary.reads+replica.reads != len(got) || (replica.reads > 0) != (scope == "") {
			t.Errorf("%s: got %d primary and %d replica result rows for %d tasks", scope, primary.reads, replica.reads, len(got))
		}
	}
}
