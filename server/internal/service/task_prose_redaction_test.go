package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func splitJoin(parts ...string) string {
	return strings.Join(parts, "")
}

func TestWriteChatCompletionOutcomeProseRedaction(t *testing.T) {
	pool := newResolveOriginatorPool(t)
	ctx := context.Background()
	q := db.New(pool)
	workspaceID, userID, agentID, _ := seedAttributionFixture(t, pool)
	svc := &TaskService{Queries: q, TxStarter: pool}

	ghp := splitJoin("ghp_", "abcdefghijklmnopqrstuvwxyz0123456789AB")
	mat := splitJoin("mat_", "0123456789abcdef0123456789abcdef01234567")
	openAI := splitJoin("sk-", "ant-", "abcdefghijklmnopqrstuvwxyz")
	dbPass := splitJoin("Hunter2-", "Prod-9")
	whsec := splitJoin("whsec_", "live_", "q8Zr0aPp")
	opaqueBearer := splitJoin("7f3c9a1e5b2d4f6a", "8c0e1b3d5f7a9c2e")
	redissURL := splitJoin("rediss://:", "Pa55word", "@cache:6380")

	cases := []struct {
		name   string
		output string
		want   string
	}{
		{
			name:   "preserves URL query params and code snippets",
			output: "[Join](https://example.com/add?link_token=abc123)\nhttps://api.example.com/list?page_token=xyz\n`token := r.Header.Get(\"X-Token\")`",
			want:   "[Join](https://example.com/add?link_token=abc123)\nhttps://api.example.com/list?page_token=xyz\n`token := r.Header.Get(\"X-Token\")`",
		},
		{
			name:   "preserves link while redacting real credential shapes",
			output: "[Join](https://example.com/add?link_token=abc123)\n" + ghp + " " + mat + " " + openAI,
			want:   "[Join](https://example.com/add?link_token=abc123)\n[REDACTED GITHUB TOKEN] [REDACTED_MULTICA_TOKEN] [REDACTED API KEY]",
		},
		{
			name: "preserves link while redacting uppercase env, opaque bearer, and rediss",
			output: "[Join](https://example.com/add?link_token=abc123)\n" +
				"DB_PASSWORD=" + dbPass + "\n" +
				splitJoin("DB_PASSWORD=", "sample") + "<br>next\n" +
				"<code>" + splitJoin("DB_PASSWORD=", "sample") + "</code>\n" +
				`DB_PASSWORD="` + splitJoin("s3c<", "ret") + `"` + "\n" +
				"DB_PASSWORD=<your-password>\n" +
				"STRIPE_WEBHOOK_SECRET=" + whsec + "\n" +
				"Authorization: Bearer " + opaqueBearer + "\n" +
				"REDIS_URL=" + redissURL + "\n" +
				redissURL,
			want: "[Join](https://example.com/add?link_token=abc123)\n" +
				"DB_PASSWORD=[REDACTED CREDENTIAL]\n" +
				"DB_PASSWORD=[REDACTED CREDENTIAL]<br>next\n" +
				"<code>DB_PASSWORD=[REDACTED CREDENTIAL]</code>\n" +
				"DB_PASSWORD=[REDACTED CREDENTIAL]\n" +
				"DB_PASSWORD=<your-password>\n" +
				"STRIPE_WEBHOOK_SECRET=[REDACTED CREDENTIAL]\n" +
				"Authorization: Bearer [REDACTED]\n" +
				"REDIS_URL=[REDACTED CREDENTIAL]\n" +
				"[REDACTED CONNECTION STRING]@cache:6380",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var chatSessionID, taskID string
			if err := pool.QueryRow(ctx, `
				INSERT INTO chat_session (workspace_id, agent_id, creator_id)
				VALUES ($1, $2, $3) RETURNING id`, workspaceID, agentID, userID).Scan(&chatSessionID); err != nil {
				t.Fatalf("seed chat session: %v", err)
			}
			t.Cleanup(func() {
				pool.Exec(context.Background(), `DELETE FROM chat_message WHERE chat_session_id = $1`, chatSessionID)
				pool.Exec(context.Background(), `DELETE FROM chat_session WHERE id = $1`, chatSessionID)
			})
			if err := pool.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&taskID); err != nil {
				t.Fatalf("new task id: %v", err)
			}

			result, _ := json.Marshal(protocol.TaskCompletedPayload{Output: tc.output})
			row, err := svc.writeChatCompletionOutcome(ctx, q, db.AgentTaskQueue{
				ID:            util.MustParseUUID(taskID),
				ChatSessionID: util.MustParseUUID(chatSessionID),
				AgentID:       util.MustParseUUID(agentID),
			}, result)
			if err != nil {
				t.Fatalf("writeChatCompletionOutcome: %v", err)
			}
			if row == nil {
				t.Fatal("writeChatCompletionOutcome wrote no row")
			}
			var got string
			if err := pool.QueryRow(ctx, `SELECT content FROM chat_message WHERE id = $1`, row.ID).Scan(&got); err != nil {
				t.Fatalf("read chat message: %v", err)
			}
			if got != tc.want {
				t.Errorf("stored chat content = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCompleteTaskFallbackCommentProseRedaction(t *testing.T) {
	f, s, issue, agent := conditionFixture(t)
	ctx := context.Background()
	f.Cleanup(t, "DELETE FROM comment WHERE issue_id=$1", issue)

	ghp := splitJoin("ghp_", "abcdefghijklmnopqrstuvwxyz0123456789AB")
	mat := splitJoin("mat_", "0123456789abcdef0123456789abcdef01234567")
	cases := []struct {
		name   string
		output string
		want   string
	}{
		{
			name:   "preserves link_token and code",
			output: "[Join](https://example.com/add?link_token=abc123) and `token := r.Header.Get(\"X-Token\")`",
			want:   "[Join](https://example.com/add?link_token=abc123) and `token := r.Header.Get(\"X-Token\")`",
		},
		{
			name:   "preserves link while redacting credentials",
			output: "[Join](https://example.com/add?link_token=abc123) " + ghp + " " + mat,
			want:   "[Join](https://example.com/add?link_token=abc123) [REDACTED GITHUB TOKEN] [REDACTED_MULTICA_TOKEN]",
		},
		{
			name: "preserves link and HTML tags while redacting uppercase env",
			output: "[Join](https://example.com/add?link_token=abc123)\n" +
				splitJoin("DB_PASSWORD=", "sample") + "<br>next\n" +
				"<code>" + splitJoin("DB_PASSWORD=", "sample") + "</code>\n" +
				`DB_PASSWORD="` + splitJoin("s3c<", "ret") + `"` + "\n" +
				"DB_PASSWORD=<your-password>",
			want: "[Join](https://example.com/add?link_token=abc123)\n" +
				"DB_PASSWORD=[REDACTED CREDENTIAL]<br>next\n" +
				"<code>DB_PASSWORD=[REDACTED CREDENTIAL]</code>\n" +
				"DB_PASSWORD=[REDACTED CREDENTIAL]\n" +
				"DB_PASSWORD=<your-password>",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			output, _ := json.Marshal(protocol.TaskCompletedPayload{Output: tc.output})
			taskID := parseTestUUID(t, f.Task(t, agent, testutil.Cols{
				"issue_id":   issue,
				"status":     "running",
				"started_at": testutil.Raw("now()"),
				"context":    "{}",
				"runtime_id": testutil.Raw("(SELECT runtime_id FROM agent WHERE id='" + agent + "')"),
			}))
			if _, err := s.Tasks.CompleteTask(ctx, taskID, output, "", "", "", false, "", ""); err != nil {
				t.Fatalf("CompleteTask: %v", err)
			}
			var got string
			f.QueryRow(t, "SELECT content FROM comment WHERE issue_id=$1 AND source_task_id=$2", issue, taskID).Scan(&got)
			if got != tc.want {
				t.Errorf("stored fallback comment = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestEnsureDocReplyProseRedaction(t *testing.T) {
	pool := newResolveOriginatorPool(t)
	ctx := context.Background()
	q := db.New(pool)
	workspaceID, userID, agentID, _ := seedAttributionFixture(t, pool)
	svc := &TaskService{Queries: q, TxStarter: pool, Bus: events.New()}

	var docID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO doc (workspace_id, title, content, created_by_type, created_by_id, updated_by_type, updated_by_id)
		VALUES ($1, 'Prose Redact Doc', 'body', 'member', $2, 'member', $2)
		RETURNING id`, workspaceID, userID).Scan(&docID); err != nil {
		t.Fatalf("seed doc: %v", err)
	}
	t.Cleanup(func() {
		pool.Exec(context.Background(), `DELETE FROM doc_comment WHERE doc_id = $1`, docID)
		pool.Exec(context.Background(), `DELETE FROM doc WHERE id = $1`, docID)
	})

	ghp := splitJoin("ghp_", "abcdefghijklmnopqrstuvwxyz0123456789AB")
	openAI := splitJoin("sk-", "ant-", "abcdefghijklmnopqrstuvwxyz")
	cases := []struct {
		name   string
		output string
		want   string
	}{
		{
			name:   "preserves link_token and code",
			output: "[Join](https://example.com/add?link_token=abc123) and `password: string`",
			want:   "[Join](https://example.com/add?link_token=abc123) and `password: string`",
		},
		{
			name:   "preserves link while redacting credentials",
			output: "[Join](https://example.com/add?link_token=abc123) " + ghp + " " + openAI,
			want:   "[Join](https://example.com/add?link_token=abc123) [REDACTED GITHUB TOKEN] [REDACTED API KEY]",
		},
		{
			name: "preserves link and HTML tags while redacting uppercase env",
			output: "[Join](https://example.com/add?link_token=abc123)\n" +
				splitJoin("DB_PASSWORD=", "sample") + "<br>next\n" +
				"<code>" + splitJoin("DB_PASSWORD=", "sample") + "</code>\n" +
				`DB_PASSWORD="` + splitJoin("s3c<", "ret") + `"` + "\n" +
				"DB_PASSWORD=<your-password>",
			want: "[Join](https://example.com/add?link_token=abc123)\n" +
				"DB_PASSWORD=[REDACTED CREDENTIAL]<br>next\n" +
				"<code>DB_PASSWORD=[REDACTED CREDENTIAL]</code>\n" +
				"DB_PASSWORD=[REDACTED CREDENTIAL]\n" +
				"DB_PASSWORD=<your-password>",
		},
	}

	docCtx, _ := json.Marshal(DocCommentContext{Type: DocCommentContextType, WorkspaceID: workspaceID})
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var rootID, taskID string
			if err := pool.QueryRow(ctx, `
				INSERT INTO doc_comment (workspace_id, doc_id, author_type, author_id, content)
				VALUES ($1, $2, 'member', $3, 'Check link')
				RETURNING id`, workspaceID, docID, userID).Scan(&rootID); err != nil {
				t.Fatalf("seed doc_comment: %v", err)
			}
			if err := pool.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&taskID); err != nil {
				t.Fatalf("new task id: %v", err)
			}

			result, _ := json.Marshal(protocol.TaskCompletedPayload{Output: tc.output})
			svc.ensureDocReply(ctx, db.AgentTaskQueue{
				ID:           util.MustParseUUID(taskID),
				AgentID:      util.MustParseUUID(agentID),
				DocID:        util.MustParseUUID(docID),
				DocThreadID:  util.MustParseUUID(rootID),
				DocCommentID: util.MustParseUUID(rootID),
				Context:      docCtx,
			}, result)

			var got string
			if err := pool.QueryRow(ctx, `
				SELECT content FROM doc_comment WHERE doc_id = $1 AND parent_id = $2 AND source_task_id = $3`,
				docID, rootID, taskID).Scan(&got); err != nil {
				t.Fatalf("read doc fallback reply: %v", err)
			}
			if got != tc.want {
				t.Errorf("stored doc reply = %q, want %q", got, tc.want)
			}
		})
	}
}
