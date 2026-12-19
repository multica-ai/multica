package handler

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// workspaceFencedTables are the tables whose workspace_id the legacy
// <table>_workspace_id_fkey foreign keys checked (MUL-11574). Every insert into
// one of them takes the workspace write fence documented on
// LockWorkspaceForDelete, which is what keeps a write from landing in a
// workspace teardown has already swept once those keys are dropped.
var workspaceFencedTables = []string{
	"activity_log", "agent", "agent_runtime", "attachment", "autopilot",
	"chat_session", "comment", "comment_reaction", "daemon_token", "feedback",
	"github_installation", "github_pull_request", "inbox_item", "issue",
	"issue_label", "issue_reaction", "lark_binding_token", "lark_installation",
	"member", "notification_preference", "pinned_item", "project",
	"project_resource", "skill", "squad", "task_token", "webhook_delivery",
	"workspace_invitation",
}

// workspaceFenceExemptions are inserts fenced through another row that
// teardown locks before it deletes their table. Each must say which.
var workspaceFenceExemptions = map[string]string{
	// Both lock the comment's issue in the same statement (touched_issue).
	// Teardown locks every issue of the workspace FOR UPDATE before deleting
	// comments, and issues are themselves fenced, so no issue can appear.
	"CreateComment":        "issue row lock",
	"CreateTaskSupplement": "issue row lock",
}

var (
	sqlLineComment      = regexp.MustCompile(`--[^\n]*`)
	workspaceFenceQuery = regexp.MustCompile(`(?is)FROM\s+workspace\b[^;]*?\bFOR\s+KEY\s+SHARE\b`)
)

func workspaceFencedInsert() *regexp.Regexp {
	return regexp.MustCompile(`(?i)\bINSERT\s+INTO\s+(?:public\.)?"?(` +
		strings.Join(workspaceFencedTables, "|") + `)"?[\s(]`)
}

// TestWorkspaceScopedInsertsTakeTheWorkspaceFence keeps every write into a
// workspace-owned table on the workspace write fence. A new insert that
// forgets it would only show up as orphaned rows after a teardown raced it.
func TestWorkspaceScopedInsertsTakeTheWorkspaceFence(t *testing.T) {
	insert := workspaceFencedInsert()
	queryDir := filepath.Join("..", "..", "pkg", "db", "queries")
	files, err := filepath.Glob(filepath.Join(queryDir, "*.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("list query files: %v (found %d)", err, len(files))
	}

	var unfenced []string
	covered := map[string]bool{}
	exempted := map[string]bool{}
	for _, file := range files {
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		blocks := strings.Split(string(source), "-- name: ")
		for _, block := range blocks[1:] {
			name, body, _ := strings.Cut(block, "\n")
			name, _, _ = strings.Cut(name, " ")
			body = sqlLineComment.ReplaceAllString(body, "")
			for _, match := range insert.FindAllStringSubmatch(body, -1) {
				table := match[1]
				covered[table] = true
				if _, ok := workspaceFenceExemptions[name]; ok {
					exempted[name] = true
					continue
				}
				if !workspaceFenceQuery.MatchString(body) {
					unfenced = append(unfenced, filepath.Base(file)+": "+name+" inserts into "+table)
				}
			}
		}
	}
	sort.Strings(unfenced)
	for _, entry := range unfenced {
		t.Errorf("%s without the workspace write fence (see LockWorkspaceForDelete)", entry)
	}
	for name := range workspaceFenceExemptions {
		if !exempted[name] {
			t.Errorf("exemption %s no longer matches an insert; remove it", name)
		}
	}
	// A scan that finds nothing proves nothing: most tables must be written
	// somewhere. The two lark tables are legacy and have no writer left.
	for _, table := range workspaceFencedTables {
		if !covered[table] && table != "lark_installation" && table != "lark_binding_token" {
			t.Errorf("no insert into %s found; the scan is not seeing its writer", table)
		}
	}
}

// TestWorkspaceScopedTablesHaveNoRawInserts keeps writes into those tables in
// the query files, where the test above can see them.
func TestWorkspaceScopedTablesHaveNoRawInserts(t *testing.T) {
	insert := workspaceFencedInsert()
	root := filepath.Join("..", "..")
	var raw []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "generated" || d.Name() == "migrations" || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, match := range insert.FindAllStringSubmatch(string(source), -1) {
			raw = append(raw, path+": "+match[1])
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range raw {
		t.Errorf("raw INSERT outside pkg/db/queries: %s; write it as a fenced query", entry)
	}
}

// TestWorkspaceWriteFence_QueuedWriteWritesNothingAfterTeardown runs one
// write of each statement shape behind a workspace teardown: it parks on the
// workspace row, the teardown deletes the workspace and commits, and the write
// must then add no row. A write that came back with 23503 would mean the
// legacy foreign key refused it, not the fence, and the row would land once
// the key is gone.
func TestWorkspaceWriteFence_QueuedWriteWritesNothingAfterTeardown(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	user := parseUUID(testUserID)
	cases := []struct {
		name  string
		write func(ctx context.Context, q *db.Queries, ws, issue pgtype.UUID) error
	}{
		{"plain insert (CreateIssue)", func(ctx context.Context, q *db.Queries, ws, _ pgtype.UUID) error {
			_, err := q.CreateIssue(ctx, db.CreateIssueParams{
				WorkspaceID: ws, Title: "late issue", Status: "todo", Priority: "none",
				CreatorType: "member", CreatorID: user, Number: 2,
			})
			return err
		}},
		{"one-shot carrier (CreateOneShotAgent)", func(ctx context.Context, q *db.Queries, ws, _ pgtype.UUID) error {
			_, err := q.CreateOneShotAgent(ctx, db.CreateOneShotAgentParams{
				WorkspaceID: ws, Name: "late one-shot", RuntimeMode: "local", OwnerID: user,
				SystemKey: pgtype.Text{String: "oneshot:late", Valid: true},
			})
			return err
		}},
		{"upsert (UpsertNotificationPreference)", func(ctx context.Context, q *db.Queries, ws, _ pgtype.UUID) error {
			_, err := q.UpsertNotificationPreference(ctx, db.UpsertNotificationPreferenceParams{
				WorkspaceID: ws, UserID: user, Preferences: []byte(`{}`),
			})
			return err
		}},
		{"insert in a CTE (AddIssueReaction)", func(ctx context.Context, q *db.Queries, ws, issue pgtype.UUID) error {
			_, err := q.AddIssueReaction(ctx, db.AddIssueReactionParams{
				IssueID: issue, WorkspaceID: ws, ActorType: "member", ActorID: user, Emoji: "+1",
			})
			return err
		}},
		{"fence beside other conditions (CreateInboxItem)", func(ctx context.Context, q *db.Queries, ws, issue pgtype.UUID) error {
			_, err := q.CreateInboxItem(ctx, db.CreateInboxItemParams{
				WorkspaceID: ws, RecipientType: "member", RecipientID: user,
				Type: "mentioned", Severity: "info", IssueID: issue, Title: "late inbox",
				Details: []byte(`{}`),
			})
			return err
		}},
		{"audit row (CreateActivity)", func(ctx context.Context, q *db.Queries, ws, issue pgtype.UUID) error {
			_, err := q.CreateActivity(ctx, db.CreateActivityParams{
				WorkspaceID: ws, IssueID: issue, Action: "created", Details: []byte(`{}`),
			})
			return err
		}},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ws, issue := newFencedWorkspace(t, "write-fence-"+strconv.Itoa(i))
			err := raceWriteAgainstTeardown(t, ws, func(ctx context.Context, q *db.Queries) error {
				return tc.write(ctx, q, ws, issue)
			})
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23503" {
				t.Fatalf("the write was refused by a foreign key, not by the workspace fence: %v", err)
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				t.Fatalf("write error = %v, want pgx.ErrNoRows from the fence", err)
			}
		})
	}

	// Feedback outlives its workspace: the late write is kept, detached, the
	// way teardown leaves feedback written before it.
	t.Run("feedback is kept without the workspace", func(t *testing.T) {
		ws, _ := newFencedWorkspace(t, "write-fence-feedback")
		var feedbackID pgtype.UUID
		err := raceWriteAgainstTeardown(t, ws, func(ctx context.Context, q *db.Queries) error {
			fb, err := q.CreateFeedback(ctx, db.CreateFeedbackParams{
				UserID: user, Message: "late feedback", Metadata: []byte(`{}`), WorkspaceID: ws,
			})
			feedbackID = fb.ID
			return err
		})
		if err != nil {
			t.Fatalf("feedback write failed: %v", err)
		}
		t.Cleanup(func() {
			_, _ = testPool.Exec(context.Background(), `DELETE FROM feedback WHERE id = $1`, feedbackID)
		})
		var detached bool
		if err := testPool.QueryRow(context.Background(),
			`SELECT workspace_id IS NULL FROM feedback WHERE id = $1`, feedbackID).Scan(&detached); err != nil {
			t.Fatal(err)
		}
		if !detached {
			t.Fatal("feedback written after the teardown still names the deleted workspace")
		}
	})
}

// newFencedWorkspace creates a workspace with the test user as owner and one
// issue in it.
func newFencedWorkspace(t *testing.T, slug string) (ws, issue pgtype.UUID) {
	t.Helper()
	ctx := context.Background()
	_, _ = testPool.Exec(ctx, `DELETE FROM workspace WHERE slug = $1`, slug)
	wsID := dbfx.Workspace(t, "Write fence "+slug, slug)
	dbfx.Exec(t, `INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`, wsID, testUserID)
	var issueID string
	dbfx.QueryRow(t, `
INSERT INTO issue (workspace_id, title, creator_type, creator_id, number)
VALUES ($1, 'fenced', 'member', $2, 1) RETURNING id`, wsID, testUserID).Scan(&issueID)
	t.Cleanup(func() {
		// What the legacy cascades remove today; explicit so the cleanup
		// still works once they are dropped.
		bg := context.Background()
		for _, table := range []string{"activity_log", "inbox_item", "issue_reaction", "notification_preference", "issue", "member"} {
			_, _ = testPool.Exec(bg, `DELETE FROM `+table+` WHERE workspace_id = $1`, wsID)
		}
	})
	return parseUUID(wsID), parseUUID(issueID)
}

// raceWriteAgainstTeardown holds the workspace row the way teardown does, runs
// write on its own connection until it parks on that lock, then deletes the
// workspace, commits and returns the write's result.
func raceWriteAgainstTeardown(t *testing.T, ws pgtype.UUID, write func(context.Context, *db.Queries) error) error {
	t.Helper()
	ctx := context.Background()
	teardown, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer teardown.Rollback(ctx)
	if _, err := db.New(teardown).LockWorkspaceForDelete(ctx, ws); err != nil {
		t.Fatalf("lock workspace: %v", err)
	}

	conn, err := testPool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	var pid int32
	if err := conn.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { result <- write(ctx, db.New(conn)) }()

	waitForBlockedWriter(t, ctx, pid)
	if _, err := teardown.Exec(ctx, `DELETE FROM workspace WHERE id = $1`, ws); err != nil {
		t.Fatalf("delete workspace: %v", err)
	}
	if err := teardown.Commit(ctx); err != nil {
		t.Fatalf("commit teardown: %v", err)
	}
	select {
	case err := <-result:
		return err
	case <-time.After(time.Minute):
		t.Fatal("the write never returned after the teardown committed")
		return nil
	}
}
