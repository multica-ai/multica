package migrations

import (
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestIssueReferencePropertyRollback(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("requires DATABASE_URL")
	}
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, "CREATE TEMP TABLE issue_property (type text, archived_at timestamptz)"); err != nil {
		t.Fatal(err)
	}
	const up = "1096_issue_property_references.up.sql"
	const down = "1096_issue_property_references.down.sql"
	applyMigrationFile(t, ctx, conn, up)
	if _, err := conn.Exec(ctx, "INSERT INTO issue_property VALUES ('multi_url', NULL), ('issue', NULL), ('multi_issue', now())"); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"issue", "multi_issue"} {
		if _, err := conn.Exec(ctx, readMigrationFile(t, down)); err == nil || !strings.Contains(err.Error(), "cannot roll back 1096") {
			t.Fatalf("unsafe rollback with %s: %v", kind, err)
		}
		if tag, err := conn.Exec(ctx, "DELETE FROM issue_property WHERE type=$1", kind); err != nil || tag.RowsAffected() != 1 {
			t.Fatalf("definition lost: %v", err)
		}
	}
	applyMigrationFile(t, ctx, conn, down)
	if _, err := conn.Exec(ctx, "INSERT INTO issue_property(type) VALUES ('issue')"); !isCheckViolation(err) {
		t.Fatalf("expected old type constraint: %v", err)
	}
	applyMigrationFile(t, ctx, conn, up)
}
