package handler

import (
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestIssueBucket(t *testing.T) {
	cases := []struct{ status, category, want string }{
		{"backlog", "unstarted", "todo"},
		{"todo", "unstarted", "todo"},
		{"in_progress", "started", "in_progress"},
		{"in_review", "started", "in_review"},
		{"blocked", "started", "blocked"},
		{"done", "done", "done"},
		{"cancelled", "closed", ""},
		{"qa", "started", "in_progress"},
		{"ideas", "unstarted", "todo"},
		{"shipped", "done", "done"},
		{"wontfix", "closed", ""},
	}
	for _, c := range cases {
		if got := issueBucket(c.status, c.category); got != c.want {
			t.Errorf("issueBucket(%q, %q) = %q, want %q", c.status, c.category, got, c.want)
		}
	}
}

func TestHandbackKind(t *testing.T) {
	cases := map[string]string{
		"Review needed: the copy":                 "review",
		"review needed":                           "review",
		"Decision needed — pick a host":           "decision",
		"Human action needed: tap approve":        "action",
		"  Review needed after the leading space": "review",
		"I think a review needed here":            "",
		"Looks good":                              "",
		"":                                        "",
	}
	for head, want := range cases {
		if got := handbackKind(head); got != want {
			t.Errorf("handbackKind(%q) = %q, want %q", head, got, want)
		}
	}
}

func warTableUUID(s string) pgtype.UUID { return util.MustParseUUID(s) }

func warTableTime(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

func TestBuildWarTableRules(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	viewer := "11111111-1111-1111-1111-111111111111"
	other := "22222222-2222-2222-2222-222222222222"
	parentID := "aaaaaaaa-0000-0000-0000-000000000001"
	childID := "aaaaaaaa-0000-0000-0000-000000000002"
	goneID := "aaaaaaaa-0000-0000-0000-00000000dead"
	intents := []db.Intent{
		{ID: warTableUUID(parentID), Title: "Parent", Status: "on_track"},
		{ID: warTableUUID(childID), Title: "Child", Status: "at_risk", ParentIntentID: warTableUUID(parentID)},
	}
	member := pgtype.Text{String: "member", Valid: true}
	issue := func(n int32, status, category, intent string, assignee string, head string, since time.Time) db.ListWarTableIssuesRow {
		row := db.ListWarTableIssuesRow{
			ID:                warTableUUID("bbbbbbbb-0000-0000-0000-" + pad12(n)),
			Number:            n,
			Title:             "Issue",
			Status:            status,
			StatusCategory:    category,
			StatusSince:       warTableTime(since),
			LatestCommentHead: head,
		}
		if intent != "" {
			row.IntentID = warTableUUID(intent)
		}
		if assignee != "" {
			row.AssigneeType = member
			row.AssigneeID = warTableUUID(assignee)
		}
		return row
	}
	in := warTableInput{
		Now:      now,
		ViewerID: viewer,
		Prefix:   "DEMO",
		Intents:  intents,
		Issues: []db.ListWarTableIssuesRow{
			issue(1, "in_review", "started", childID, other, "Review needed: x", now.Add(-time.Hour)),
			issue(2, "in_review", "started", childID, viewer, "", now.Add(-30*time.Minute)),
			issue(3, "blocked", "started", childID, viewer, "Human action needed: tap", now.Add(-2*time.Hour)),
			issue(4, "todo", "unstarted", childID, viewer, "", now),
			issue(5, "done", "done", childID, "", "", now.Add(-8*24*time.Hour)),
			issue(6, "todo", "unstarted", goneID, "", "", now),
			issue(7, "cancelled", "closed", childID, "", "", now),
		},
		Movements: []db.ListWarTableMovementsRow{
			{IssueID: warTableUUID("bbbbbbbb-0000-0000-0000-" + pad12(2)), Kind: "in_review", At: warTableTime(now.Add(-time.Minute))},
			{IssueID: warTableUUID("bbbbbbbb-0000-0000-0000-" + pad12(1)), Kind: "handback", At: warTableTime(now.Add(-time.Hour))},
		},
	}
	table, _ := buildWarTable(in)
	if len(table.Intents) != 2 || table.Intents[0].Intent.ID != parentID || table.Intents[1].Intent.ID != childID {
		t.Fatalf("cards keep the intents' order: %+v", table.Intents)
	}
	if got := table.Intents[0].Children; len(got) != 1 || got[0] != childID {
		t.Fatalf("parent children: %v", got)
	}
	child := table.Intents[1]
	if child.Counts.Open != 4 || child.Counts.Done7d != 0 {
		t.Fatalf("old done and cancelled issues must not count: %+v", child.Counts)
	}
	// The viewer's items come first, oldest first among them; the issue in
	// todo assigned to the viewer is not waiting on anyone.
	gotOrder := []int32{}
	for _, w := range child.Waiting {
		for n := int32(1); n <= 7; n++ {
			if w.IssueID == "bbbbbbbb-0000-0000-0000-"+pad12(n) {
				gotOrder = append(gotOrder, n)
			}
		}
	}
	if len(gotOrder) != 3 || gotOrder[0] != 3 || gotOrder[1] != 2 || gotOrder[2] != 1 {
		t.Fatalf("waiting order: %v (%+v)", gotOrder, child.Waiting)
	}
	if child.Waiting[0].Kind != "action" || child.Waiting[1].Kind != "review" || child.Waiting[0].IssueIdentifier != "DEMO-3" {
		t.Fatalf("waiting kinds: %+v", child.Waiting)
	}
	if child.LastMovement == nil || child.LastMovement.Kind != "in_review" {
		t.Fatalf("movements arrive newest first and the first one wins: %+v", child.LastMovement)
	}
	if child.Tokens7d != nil {
		t.Fatalf("no token rows means no figure, got %v", *child.Tokens7d)
	}
	// An issue pointing at an intent that is gone counts as unassigned.
	if table.Unassigned.Counts.Open != 1 {
		t.Fatalf("unassigned: %+v", table.Unassigned.Counts)
	}
	if len(table.Intents[0].Waiting) != 0 || table.Intents[0].Counts.Open != 0 {
		t.Fatalf("a parent's card does not absorb its children's issues: %+v", table.Intents[0])
	}
}

func pad12(n int32) string {
	s := "000000000000"
	d := []byte(s)
	v := int(n)
	for i := len(d) - 1; i >= 0 && v > 0; i-- {
		d[i] = byte('0' + v%10)
		v /= 10
	}
	return string(d)
}

func TestPlainExcerpt(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Decision needed** [@Sam Okafor](mention://member/0d7c3c3e-9a51-4a8e-8f0e-5b5f6f0d1d21): pick a **launch** date", "@Sam Okafor: pick a launch date"},
		{"Review needed: see [the PR](https://example.com/pr/1)\n\n- `go test` passes", "See the PR go test passes"},
		{"Human action needed — rotate the key", "Rotate the key"},
		{"plain text", "plain text"},
	}
	for _, c := range cases {
		if got := plainExcerpt(c.in, 160); got != c.want {
			t.Errorf("plainExcerpt(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if got := plainExcerpt("Review needed: "+strings.Repeat("a", 200), 20); len([]rune(got)) != 20 || !strings.HasSuffix(got, "…") {
		t.Errorf("long excerpt = %q, want 20 runes ending in an ellipsis", got)
	}
	if got := movementSummary("in_review", "todo -> in_review"); got != "" {
		t.Errorf("status change summary = %q, want none", got)
	}
	if got := movementSummary("pr_merged", "acme/web#7 Fix login"); got != "acme/web#7 Fix login" {
		t.Errorf("pull request summary changed: %q", got)
	}
}
