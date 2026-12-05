package service

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/fieldlimit"
	"github.com/multica-ai/multica/server/internal/dispatch"
)

// Comments the system writes on its own are cut to the comment limit, never
// refused: a run's failure or a runtime refusal must still reach the issue.
func TestSystemCommentsAreTruncatedToTheLimit(t *testing.T) {
	f, owner := newPrincipalFixture(t)
	issue := f.Issue(t, "comment limit")
	agent := f.privateAgentOwnedBy(t, owner, "limit")
	f.Cleanup(t, "DELETE FROM comment WHERE issue_id=$1", issue)

	stored := func(t *testing.T, authorType string) string {
		t.Helper()
		var content string
		if err := f.Pool.QueryRow(context.Background(), `SELECT content FROM comment WHERE issue_id=$1 AND author_type=$2`, issue, authorType).Scan(&content); err != nil {
			t.Fatalf("load %s comment: %v", authorType, err)
		}
		return content
	}
	wantTruncated := func(t *testing.T, content string) {
		t.Helper()
		if n := len([]rune(content)); n != fieldlimit.CommentContentMaxChars {
			t.Fatalf("stored %d characters, want %d", n, fieldlimit.CommentContentMaxChars)
		}
		if !strings.HasSuffix(content, "(truncated)") {
			t.Fatalf("truncated comment is not marked: ...%q", content[len(content)-40:])
		}
	}

	// An agent failure comment carries the error the daemon reported.
	f.svc.TaskSvc.createAgentComment(context.Background(), parseTestUUID(t, issue), parseTestUUID(t, agent),
		strings.Repeat("界", fieldlimit.CommentContentMaxChars+500), "system", pgtype.UUID{}, pgtype.UUID{})
	wantTruncated(t, stored(t, "agent"))

	// A runtime refusal carries the repair command the daemon reported.
	f.Exec(t, `UPDATE issue SET assignee_type='agent', assignee_id=$2 WHERE id=$1`, issue, agent)
	issueRow, err := f.q.GetIssue(context.Background(), parseTestUUID(t, issue))
	if err != nil {
		t.Fatal(err)
	}
	(&IssueService{Queries: f.q}).noteRuntimeUnusable(context.Background(), issueRow, AgentVerdict{
		Reason: dispatch.ReasonRuntimeUnusable,
		Repair: &RuntimeRepair{Command: strings.Repeat("x", fieldlimit.CommentContentMaxChars), Shell: "bash"},
	})
	wantTruncated(t, stored(t, "system"))
}
