package handler

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Capture the statements sqlc actually executes, including parameter types
// inferred from the queries, without depending on the fixture's session size.
type chatPageQuery struct {
	db.DBTX
	sql string
}

func (q *chatPageQuery) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	q.sql = sql
	return q.DBTX.Query(ctx, sql, args...)
}

func (q *chatPageQuery) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	q.sql = sql
	return q.DBTX.QueryRow(ctx, sql, args...)
}

func (q *chatPageQuery) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	q.sql = sql
	return q.DBTX.Exec(ctx, sql, args...)
}

func TestChatPageGenericPlanSeeksToCursor(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	// Small test databases may prefer a sequential scan. Check whether an
	// index scan can use the cursor, independent of the planner's cost choice.
	if _, err := tx.Exec(ctx, "SET LOCAL enable_seqscan = off; SET LOCAL enable_bitmapscan = off"); err != nil {
		t.Fatal(err)
	}
	for _, channel := range []bool{false, true} {
		capture := &chatPageQuery{DBTX: tx}
		q := db.New(capture)
		if channel {
			_, err = q.ListChatMessagesPageForChannelContext(ctx, db.ListChatMessagesPageForChannelContextParams{PageLimit: 52})
		} else {
			_, err = q.ListChatMessagesPage(ctx, db.ListChatMessagesPageParams{Limit: 52})
		}
		if err != nil {
			t.Fatal(err)
		}
		// A custom plan can fold away an optional-cursor OR and hide the full
		// rescan that starts once the connection switches to a generic plan.
		// Send placeholders verbatim. pgx.Query would try to bind them.
		plans, err := tx.Conn().PgConn().Exec(ctx, "EXPLAIN (GENERIC_PLAN, COSTS OFF) "+capture.sql).ReadAll()
		if err != nil {
			t.Fatal(err)
		}
		var lines []string
		found := false
		for _, row := range plans[0].Rows {
			line := string(row[0])
			lines = append(lines, line)
			if strings.Contains(line, "Index Cond:") && strings.Contains(line, "chat_session_id") && strings.Contains(line, "created_at") {
				found = true
			}
		}
		if !found {
			t.Errorf("channel=%t: cursor missing from index condition:\n%s", channel, strings.Join(lines, "\n"))
		}
	}
}
