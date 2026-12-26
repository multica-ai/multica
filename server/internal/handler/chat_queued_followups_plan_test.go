package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// MUL-12314: the transcript queries hide queued follow-ups. As an EXISTS under
// NOT, that filter let PostgreSQL hash every queued task in the table on each
// read. The fixture copies the real tables with all their indexes into a
// scratch schema where thousands of queued tasks belong to other work, and
// leaves every planner setting at its default.
func TestChatTranscriptReadsOnlyItsSessionsQueuedTasks(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	schema := fmt.Sprintf("chat_queued_plan_%d", time.Now().UnixNano())
	if _, err := testPool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := testPool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Logf("drop schema %s: %v", schema, err)
		}
	})
	config := testPool.Config().ConnConfig.Copy()
	config.RuntimeParams["search_path"] = schema
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("fixture: %v\n%s", err, sql)
		}
	}
	exec(`CREATE TABLE agent_task_queue (LIKE public.agent_task_queue INCLUDING ALL)`)
	exec(`CREATE TABLE chat_message (LIKE public.chat_message INCLUDING ALL)`)
	exec(`INSERT INTO agent_task_queue (agent_id, runtime_id, issue_id, status)
		SELECT md5('agent-' || n % 300)::uuid, md5('runtime-' || n % 100)::uuid, gen_random_uuid(), 'queued'
		FROM generate_series(1, 5000) n`)
	exec(`INSERT INTO chat_message (chat_session_id, role, content, created_at)
		SELECT md5('long session')::uuid, CASE n % 2 WHEN 0 THEN 'user' ELSE 'assistant' END, 'message', now() - n * interval '1 minute'
		FROM generate_series(1, 600) n`)

	uuidOf := func(name string) pgtype.UUID {
		t.Helper()
		var id pgtype.UUID
		if err := conn.QueryRow(ctx, `SELECT md5($1)::uuid`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	// Each task owns one user message, named after it, a minute after the one
	// before. Every session also starts with a reply and a user message that
	// have no task.
	type task struct {
		name, status string
		priority     int
		regenerate   bool
	}
	cases := []struct {
		session string
		tasks   []task
		hidden  []string
	}{
		{"nothing queued", []task{{name: "done", status: "completed"}}, nil},
		{"queued head", []task{{name: "head", status: "queued"}}, nil},
		{"follow-ups behind a running head", []task{{name: "running", status: "running"}, {name: "next", status: "queued"}, {name: "later", status: "queued"}}, []string{"next", "later"}},
		{"follow-ups behind a deferred head", []task{{name: "queued", status: "queued"}, {name: "deferred", status: "deferred"}}, []string{"queued"}},
		{"follow-ups behind a prioritized head", []task{{name: "first", status: "queued"}, {name: "prioritized", status: "queued", priority: 4}}, []string{"first"}},
		{"only a quick-actions pass", []task{{name: "regenerate", status: "queued", regenerate: true}}, nil},
	}
	start := time.Now().Add(-time.Hour).Truncate(time.Second)
	for _, tc := range cases {
		session := uuidOf(tc.session)
		exec(`INSERT INTO chat_message (chat_session_id, role, content, created_at)
			VALUES ($1, 'assistant', 'opening', $2), ($1, 'user', 'no task', $2 + interval '1 second')`, session, start)
		for i, task := range tc.tasks {
			at := start.Add(time.Duration(i+1) * time.Minute)
			id := uuidOf(tc.session + task.name)
			exec(`INSERT INTO agent_task_queue (id, agent_id, runtime_id, chat_session_id, status, priority, created_at, regenerate_quick_actions_for)
				VALUES ($1, gen_random_uuid(), gen_random_uuid(), $2, $3, $4, $5, CASE WHEN $6 THEN gen_random_uuid() END)`,
				id, session, task.status, task.priority, at, task.regenerate)
			exec(`INSERT INTO chat_message (chat_session_id, role, content, task_id, created_at) VALUES ($1, 'user', $2, $3, $4)`,
				session, task.name, id, at)
		}
	}
	exec(`ANALYZE agent_task_queue, chat_message`)

	capture := &chatPageQuery{DBTX: conn}
	q := db.New(capture)
	statements := map[string]string{}
	contents := func(messages []db.ChatMessage, err error) []string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, m := range messages {
			got = append(got, m.Content)
		}
		return got
	}
	for _, tc := range cases {
		session := uuidOf(tc.session)
		all := []string{"opening", "no task"}
		for _, task := range tc.tasks {
			all = append(all, task.name)
		}
		want := slices.DeleteFunc(slices.Clone(all), func(name string) bool { return slices.Contains(tc.hidden, name) })
		newestFirst := slices.Clone(want)
		slices.Reverse(newestFirst)
		check := func(query string, got, want []string) {
			t.Helper()
			statements[query] = capture.sql
			if !slices.Equal(got, want) {
				t.Errorf("%s, %s: got %q, want %q", tc.session, query, got, want)
			}
		}
		at := func(offset time.Duration) pgtype.Timestamptz {
			return pgtype.Timestamptz{Time: start.Add(offset), Valid: true}
		}

		check("ListChatMessages", contents(q.ListChatMessages(ctx, session)), want)
		check("ListChatMessagesForLegacyTask", contents(q.ListChatMessagesForLegacyTask(ctx, session)), want)
		check("ListChatMessagesPage", contents(q.ListChatMessagesPage(ctx, db.ListChatMessagesPageParams{ChatSessionID: session, Limit: 50})), newestFirst)
		check("ListChatMessagesBeforeAnchor", contents(q.ListChatMessagesBeforeAnchor(ctx, db.ListChatMessagesBeforeAnchorParams{
			ChatSessionID: session, AnchorCreatedAt: at(time.Hour), AnchorID: session, RowLimit: 50})), newestFirst)
		check("ListChatMessagesAfterAnchor", contents(q.ListChatMessagesAfterAnchor(ctx, db.ListChatMessagesAfterAnchorParams{
			ChatSessionID: session, AnchorCreatedAt: at(-time.Hour), AnchorID: session, RowLimit: 50})), want)

		found, err := q.SearchChatSessionMessages(ctx, db.SearchChatSessionMessagesParams{ChatSessionID: session, Patterns: []string{"%"}, RowLimit: 50})
		if err != nil {
			t.Fatal(err)
		}
		var searched []string
		for _, row := range found {
			searched = append(searched, row.Content)
		}
		check("SearchChatSessionMessages", searched, newestFirst)

		var single []string
		for _, name := range all {
			var id pgtype.UUID
			if err := conn.QueryRow(ctx, `SELECT id FROM chat_message WHERE chat_session_id = $1 AND content = $2`, session, name).Scan(&id); err != nil {
				t.Fatal(err)
			}
			message, err := q.GetVisibleChatMessageInSession(ctx, db.GetVisibleChatMessageInSessionParams{ID: id, ChatSessionID: session})
			if err == nil {
				single = append(single, message.Content)
			} else if !errors.Is(err, pgx.ErrNoRows) {
				t.Fatal(err)
			}
		}
		check("GetVisibleChatMessageInSession", single, want)
	}

	// The follow-ups are newer than the running turn's input. They are hidden,
	// so claiming that turn must not move its input behind them.
	if err := q.ReanchorClaimedDirectChatInput(ctx, db.ReanchorClaimedDirectChatInputParams{
		DispatchedAt: pgtype.Timestamptz{Time: time.Now(), Valid: true},
		TaskID:       uuidOf("follow-ups behind a running head" + "running"),
	}); err != nil {
		t.Fatal(err)
	}
	statements["ReanchorClaimedDirectChatInput"] = capture.sql
	var inputAt time.Time
	if err := conn.QueryRow(ctx, `SELECT created_at FROM chat_message WHERE task_id = $1`, uuidOf("follow-ups behind a running head"+"running")).Scan(&inputAt); err != nil {
		t.Fatal(err)
	}
	if want := start.Add(time.Minute); !inputAt.Equal(want) {
		t.Errorf("claimed input moved to %s, want it to stay at %s", inputAt, want)
	}

	type planNode struct {
		Relation    string `json:"Relation Name"`
		IndexCond   string `json:"Index Cond"`
		RecheckCond string `json:"Recheck Cond"`
		Plans       []json.RawMessage
	}
	byKey := regexp.MustCompile(`\b(chat_session_id|id) = `)
	var unkeyed func(raw json.RawMessage) bool
	unkeyed = func(raw json.RawMessage) bool {
		var node planNode
		if err := json.Unmarshal(raw, &node); err != nil {
			t.Fatal(err)
		}
		return node.Relation == "agent_task_queue" && !byKey.MatchString(node.IndexCond+node.RecheckCond) ||
			slices.ContainsFunc(node.Plans, unkeyed)
	}
	for query, sql := range statements {
		// Send placeholders verbatim; pgx.Query would try to bind them.
		results, err := conn.PgConn().Exec(ctx, "EXPLAIN (GENERIC_PLAN, COSTS OFF, FORMAT JSON) "+sql).ReadAll()
		if err != nil {
			t.Fatalf("explain %s: %v", query, err)
		}
		raw := results[0].Rows[0][0]
		var plans []struct{ Plan json.RawMessage }
		if err := json.Unmarshal(raw, &plans); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "hashed SubPlan") || unkeyed(plans[0].Plan) {
			t.Errorf("%s reads queued tasks outside its session:\n%s", query, raw)
		}
	}
}
