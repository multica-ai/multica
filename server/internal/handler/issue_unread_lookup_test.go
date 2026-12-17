package handler

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type unreadLookupDB struct {
	db.DBTX
	sql  string
	args []any
}

func (d *unreadLookupDB) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	d.sql, d.args = sql, args
	return d.DBTX.Query(ctx, sql, args...)
}

type unreadPlanNode struct {
	Relation string `json:"Relation Name"`
	Loops    int    `json:"Actual Loops"`
	Plans    []unreadPlanNode
}

func (p unreadPlanNode) commentScans() int {
	n := 0
	if p.Relation == "comment" {
		n = p.Loops
	}
	for _, child := range p.Plans {
		n += child.commentScans()
	}
	return n
}

func TestIssueUnreadSkipsCommentScanForManualMarkers(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	user := dbfx.User(t, "Unread lookup", uuid.NewString()+"@example.test")
	issue := dbfx.Issue(t, "Manual then completed")
	run := uuid.NewString()
	comment := dbfx.Comment(t, issue, "result", testutil.Cols{"source_task_id": run})
	dbfx.Cleanup(t, "DELETE FROM issue_unread WHERE user_id=$1", user)
	dbfx.Exec(t, "INSERT INTO issue_unread (workspace_id,user_id,issue_id,outcome) VALUES ($1,$2,$3,'manual')", testWorkspaceID, user, issue)
	capture := &unreadLookupDB{DBTX: testPool}
	q := db.New(capture)
	check := func(wantComment string) {
		t.Helper()
		rows, err := q.ListIssueUnread(ctx, db.ListIssueUnreadParams{WorkspaceID: parseUUID(testWorkspaceID), UserID: parseUUID(user), PageLimit: 501})
		if err != nil || len(rows) != 1 || uuidToString(rows[0].CommentID) != wantComment {
			t.Fatalf("want comment %q, got %v, err=%v", wantComment, rows, err)
		}
		// A null result alone cannot distinguish skipping the lookup from
		// reading every comment on the issue and rejecting them all.
		var raw []byte
		if err := testPool.QueryRow(ctx, "EXPLAIN (ANALYZE, TIMING OFF, FORMAT JSON) "+capture.sql, capture.args...).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var plan []struct{ Plan unreadPlanNode }
		if err := json.Unmarshal(raw, &plan); err != nil || len(plan) != 1 {
			t.Fatalf("invalid plan: %s", raw)
		}
		if scans := plan[0].Plan.commentScans(); (scans > 0) != (wantComment != "") {
			t.Errorf("comment %q: got %d comment scans", wantComment, scans)
		}
	}
	check("")
	dbfx.Exec(t, "UPDATE issue_unread SET task_id=$1,outcome='completed' WHERE user_id=$2", run, user)
	check(comment)
}
