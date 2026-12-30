package handler

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/issueguard"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// MUL-12667: every issue create runs this lookup, and it read the whole
// workspace until the normalized title got an index.
func TestFindActiveDuplicateIssueLooksUpTitleByIndex(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())

	// The temp copy shadows the shared table, so the plan depends only on these
	// rows and on the migrated indexes.
	for _, statement := range []string{
		`CREATE TEMP TABLE issue (LIKE public.issue INCLUDING ALL) ON COMMIT DROP`,
		`INSERT INTO issue (workspace_id, title, status, creator_type, creator_id, number)
		 SELECT md5('ws-' || n % 2)::uuid, 'Issue ' || n, 'todo', 'member', md5('user')::uuid, n
		 FROM generate_series(1, 5000) n`,
		`ANALYZE issue`,
	} {
		if _, err := tx.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v\n%s", err, statement)
		}
	}

	capture := &resumeDeliveryDB{DBTX: tx}
	if _, err := db.New(capture).FindActiveDuplicateIssue(ctx, db.FindActiveDuplicateIssueParams{
		WorkspaceID:        parseUUID(uuid.NewString()),
		TerminalStatusKeys: []string{"done"},
		NormalizedTitle:    "issue 1",
	}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("capture query: %v", err)
	}
	// Send the placeholders verbatim; pgx.Query would try to bind them.
	results, err := tx.Conn().PgConn().Exec(ctx, "EXPLAIN (GENERIC_PLAN, COSTS OFF, FORMAT JSON) "+capture.sql).ReadAll()
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	raw := results[0].Rows[0][0]
	if !regexp.MustCompile(`"Index Cond": ".*md5\(`).Match(raw) {
		t.Fatalf("the title is not looked up by index:\n%s", raw)
	}
}

func TestLockAndFindActiveDuplicateMatches(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	project := dbfx.Project(t, "Duplicate lookup")
	parent := dbfx.Issue(t, "Duplicate lookup parent")
	// Too long for a B-tree entry, and random so it does not compress into one.
	var long strings.Builder
	for range 300 {
		long.WriteString(uuid.NewString())
	}

	for _, tc := range []struct {
		name            string
		stored          string
		cols            testutil.Cols
		asked           string
		project, parent string
		want            bool
	}{
		{name: "case and spacing differ", stored: "  Dup  Lookup\tCASE ", asked: "dup lookup case", want: true},
		{name: "different title", stored: "Dup lookup one", asked: "Dup lookup two"},
		{name: "same project", stored: "Dup lookup project", cols: testutil.Cols{"project_id": project}, asked: "Dup lookup project", project: project, want: true},
		{name: "only the stored issue has a project", stored: "Dup lookup other project", cols: testutil.Cols{"project_id": project}, asked: "Dup lookup other project"},
		{name: "same parent", stored: "Dup lookup child", cols: testutil.Cols{"parent_issue_id": parent}, asked: "Dup lookup child", parent: parent, want: true},
		{name: "only the new issue has a parent", stored: "Dup lookup top level", asked: "Dup lookup top level", parent: parent},
		{name: "closed", stored: "Dup lookup closed", cols: testutil.Cols{"status": "done"}, asked: "Dup lookup closed"},
		{name: "in triage", stored: "Dup lookup triage", cols: testutil.Cols{"triage_state": "pending"}, asked: "Dup lookup triage"},
		{name: "long title", stored: long.String(), asked: strings.ToUpper(long.String()), want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stored := dbfx.Issue(t, tc.stored, tc.cols)
			got, found, err := issueguard.LockAndFindActiveDuplicate(t.Context(), testHandler.Queries,
				parseUUID(testWorkspaceID), parseUUIDOrInvalid(tc.project), parseUUIDOrInvalid(tc.parent), tc.asked, false)
			if err != nil {
				t.Fatal(err)
			}
			if found != tc.want || (found && uuidToString(got.ID) != stored) {
				t.Fatalf("found = %v (%s), want %v (%s)", found, uuidToString(got.ID), tc.want, stored)
			}
		})
	}
}
