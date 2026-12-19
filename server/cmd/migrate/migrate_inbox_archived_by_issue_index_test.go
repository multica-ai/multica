package main

import (
	"context"
	"math/rand/v2"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// MUL-11578: DeleteInboxGroup matched the selected row's siblings with
// `archived = target.archived AND (id = target.id OR issue_id = target.issue_id)`.
// Neither partial by-issue index can serve a match on a joined archived flag,
// and the OR rules out one index lookup, so the planner read every row the
// recipient has in the view through idx_inbox_recipient_archived_created, or
// every recipient's rows on the issue; for an archive of many thousands of
// rows that is a long scan to delete a few.
// The query now deletes the selected row by primary key and its siblings per
// view through idx_inbox_active_by_issue and, from migration 873,
// idx_inbox_archived_by_issue. The test checks that it deletes exactly what
// the old statement deleted, then explains it, with the values bound and as
// the generic plan a cached prepared statement reuses, for a recipient with a
// large archive, an issue with many rows, and rows without an issue.
func TestInboxArchivedByIssueIndexMigrationAndPlans(t *testing.T) {
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	schema := createScratchSchema(t, ctx, adminPool, "migrate_inbox_archived_by_issue_")
	pool := openTestPoolWithSearchPath(t, schema)

	// inbox_item with the indexes it has before 873. 400 recipients across 100
	// workspaces hold 15 rows each, 70% archived and 1 in 10 without an issue.
	// One recipient has an archive of 2,500 rows. One issue has 3 rows for
	// every recipient and 220 for the large one. About 10,000 rows in all, so
	// ANALYZE reads every row and the plans do not depend on its sample. At
	// this size the primary key and idx_inbox_recipient_archived_created have
	// the same height, and with more workspace-recipient pairs than rows the
	// planner estimates a recipient's rows at one: the tie in which it took the
	// recipient's index over the primary key to find the selected row.
	for _, statement := range []string{
		`CREATE TABLE inbox_item (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id UUID NOT NULL,
			recipient_type TEXT NOT NULL,
			recipient_id UUID NOT NULL,
			type TEXT NOT NULL DEFAULT 'comment_created',
			issue_id UUID,
			read BOOLEAN NOT NULL DEFAULT false,
			archived BOOLEAN NOT NULL DEFAULT false,
			created_at TIMESTAMPTZ NOT NULL,
			returned_at TIMESTAMPTZ
		)`,
		`CREATE INDEX idx_inbox_recipient ON inbox_item (recipient_type, recipient_id, read)`,
		`CREATE INDEX idx_inbox_recipient_archived_created ON inbox_item (workspace_id, recipient_type, recipient_id, archived, created_at DESC)`,
		`CREATE INDEX idx_inbox_active_by_issue ON inbox_item (workspace_id, recipient_type, recipient_id, issue_id) WHERE archived = false`,
		`CREATE INDEX idx_inbox_item_issue_id ON inbox_item (issue_id)`,
		`CREATE INDEX idx_inbox_active_shown ON inbox_item (workspace_id, recipient_type, recipient_id, (GREATEST(created_at, returned_at)) DESC, id DESC) WHERE archived = false`,
		`INSERT INTO inbox_item (workspace_id, recipient_type, recipient_id, issue_id, read, archived, created_at)
		 SELECT md5('ws-' || r % 100)::uuid, 'member', md5('user-' || r)::uuid,
		        CASE WHEN n % 10 NOT IN (0, 9) THEN md5('issue-' || (hashint4(r * 100 + n) & 4095))::uuid END,
		        n % 2 = 0, n % 10 < 7, timestamptz '2026-01-01' + (r * 100 + n) * interval '1 minute'
		 FROM generate_series(1, 400) r, generate_series(1, 15) n`,
		`INSERT INTO inbox_item (workspace_id, recipient_type, recipient_id, issue_id, read, archived, created_at)
		 SELECT md5('ws-0')::uuid, 'member', md5('user-heavy')::uuid,
		        CASE WHEN n % 20 <> 0 THEN md5('issue-' || (hashint4(n) & 4095))::uuid END,
		        true, n > 100, timestamptz '2026-01-01' + n * interval '1 minute'
		 FROM generate_series(1, 2600) n`,
		`INSERT INTO inbox_item (workspace_id, recipient_type, recipient_id, issue_id, read, archived, created_at)
		 SELECT md5('ws-' || r % 100)::uuid, 'member', md5('user-' || r)::uuid, md5('issue-hot')::uuid,
		        true, n > 1, timestamptz '2026-01-01' + n * interval '1 hour'
		 FROM generate_series(1, 400) r, generate_series(1, 3) n`,
		`INSERT INTO inbox_item (workspace_id, recipient_type, recipient_id, issue_id, read, archived, created_at)
		 SELECT md5('ws-0')::uuid, 'member', md5('user-heavy')::uuid, md5('issue-hot')::uuid,
		        true, n > 20, timestamptz '2026-01-01' + n * interval '1 hour'
		 FROM generate_series(1, 220) n`,
		`VACUUM ANALYZE inbox_item`,
	} {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v\n%s", err, statement)
		}
	}

	// The fixture reproduces the tie: matched with =, the owner check on the
	// selected row reads the recipient's index instead of the primary key.
	if plan := explainGeneric(t, ctx, pool, `DELETE FROM inbox_item
		WHERE id = $1 AND workspace_id = $2 AND recipient_type = 'member' AND recipient_id = $3`,
	); !strings.Contains(plan, "idx_inbox_recipient_archived_created") {
		t.Fatalf("fixture no longer reproduces the primary key tie:\n%s", plan)
	}

	type target struct{ name, id, workspace, recipient string }
	pick := func(name, recipient, where string) target {
		t.Helper()
		row := target{name: name}
		if err := pool.QueryRow(ctx, `SELECT id::text, workspace_id::text, recipient_id::text FROM inbox_item
			WHERE recipient_id = md5('`+recipient+`')::uuid AND `+where+` ORDER BY created_at DESC, id LIMIT 1`,
		).Scan(&row.id, &row.workspace, &row.recipient); err != nil {
			t.Fatalf("pick %s: %v", name, err)
		}
		return row
	}
	const hot = `issue_id = md5('issue-hot')::uuid`
	const typical = `issue_id IS NOT NULL AND NOT ` + hot
	targets := []target{
		pick("large archive, archived row", "user-heavy", "archived AND "+typical),
		pick("large archive, archived row on the busy issue", "user-heavy", "archived AND "+hot),
		pick("large archive, archived row without an issue", "user-heavy", "archived AND issue_id IS NULL"),
		pick("large archive, active row on the busy issue", "user-heavy", "NOT archived AND "+hot),
		pick("small inbox, active row", "user-7", "NOT archived AND "+typical),
		pick("small inbox, archived row on the busy issue", "user-7", "archived AND "+hot),
		pick("small inbox, active row without an issue", "user-7", "NOT archived AND issue_id IS NULL"),
	}

	// The old statement's group, as a read.
	const legacyGroup = `SELECT item.id::text FROM inbox_item item
		JOIN inbox_item selected ON selected.id = $1 AND selected.workspace_id = $2
		 AND selected.recipient_type = 'member' AND selected.recipient_id = $3
		WHERE item.workspace_id = selected.workspace_id
		  AND item.recipient_type = selected.recipient_type
		  AND item.recipient_id = selected.recipient_id
		  AND item.archived = selected.archived
		  AND (item.id = selected.id OR item.issue_id = selected.issue_id)`
	query := readNamedQuery(t, "inbox.sql", "DeleteInboxGroup :one")
	// deleteGroup runs the query in a rolled-back transaction and checks that
	// it removed exactly the old statement's group.
	deleteGroup := func(name, id, workspace, recipient string) int {
		t.Helper()
		rows, err := pool.Query(ctx, legacyGroup, id, workspace, recipient)
		if err != nil {
			t.Fatal(err)
		}
		var want []string
		for rows.Next() {
			var row string
			if err := rows.Scan(&row); err != nil {
				t.Fatal(err)
			}
			want = append(want, row)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}

		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		var before, deleted, left, after int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM inbox_item`).Scan(&before); err != nil {
			t.Fatal(err)
		}
		if err := tx.QueryRow(ctx, query, id, workspace, recipient).Scan(&deleted); err != nil {
			t.Fatalf("%s: delete group: %v", name, err)
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE id::text = ANY($1)), count(*) FROM inbox_item`,
			want).Scan(&left, &after); err != nil {
			t.Fatal(err)
		}
		if deleted != len(want) || left != 0 || before-after != len(want) {
			t.Errorf("%s: deleted %d rows (%d gone, %d of the group left), the old statement deletes %d",
				name, deleted, before-after, left, len(want))
		}
		return deleted
	}
	groupSizes := map[string]int{}
	for _, target := range targets {
		groupSizes[target.name] = deleteGroup(target.name, target.id, target.workspace, target.recipient)
	}
	// The fixture covers a large group, a lone row, and both views.
	if groupSizes[targets[1].name] < 100 || groupSizes[targets[2].name] != 1 || groupSizes[targets[6].name] != 1 {
		t.Fatalf("fixture group sizes changed: %v", groupSizes)
	}
	// Another recipient's row is not theirs to delete.
	if n := deleteGroup("another recipient's row", targets[0].id, targets[0].workspace, targets[4].recipient); n != 0 {
		t.Fatalf("deleted %d rows of another recipient", n)
	}
	if t.Failed() {
		t.FailNow()
	}

	versions := []string{"873_inbox_archived_by_issue_idx"}
	const newIndex = "idx_inbox_archived_by_issue"
	options := runOptions{
		Direction:             "up",
		Files:                 realMigrationFiles(t, versions, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
		Hooks:                 hooksForDirection("up"),
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("apply inbox archived-by-issue index migration: %v", err)
	}
	assertIndexValidity(t, pool, schema, newIndex, true)
	if _, err := pool.Exec(ctx, `ANALYZE inbox_item`); err != nil {
		t.Fatal(err)
	}

	// The selected row comes through the primary key and archived siblings
	// through idx_inbox_archived_by_issue; nothing reads the recipient's
	// archive, every recipient's rows on the issue, or the table. Active
	// siblings may come through idx_inbox_active_shown, which the planner
	// prices the same as idx_inbox_active_by_issue: that reads the recipient's
	// active rows, which inbox.ActiveLimit bounds.
	indexUse := regexp.MustCompile(`(?:Index Scan using|Index Only Scan using|Bitmap Index Scan on) (\S+)`)
	banned := []string{"idx_inbox_recipient_archived_created", "idx_inbox_recipient", "idx_inbox_item_issue_id"}
	assertPlan := func(name, plan string) {
		t.Helper()
		var used []string
		for _, match := range indexUse.FindAllStringSubmatch(plan, -1) {
			used = append(used, match[1])
		}
		for _, want := range []string{"inbox_item_pkey", newIndex} {
			if !slices.Contains(used, want) {
				t.Errorf("%s must use %s:\n%s", name, want, plan)
			}
		}
		for _, index := range used {
			if slices.Contains(banned, index) {
				t.Errorf("%s must not use %s:\n%s", name, index, plan)
			}
		}
		if strings.Contains(plan, "Seq Scan on inbox_item") {
			t.Errorf("%s scans inbox_item:\n%s", name, plan)
		}
	}
	assertPlan("generic", explainGeneric(t, ctx, pool, query))
	for _, target := range targets {
		bind := strings.NewReplacer("$1", "'"+target.id+"'::uuid", "$2", "'"+target.workspace+"'::uuid", "$3", "'"+target.recipient+"'::uuid")
		assertPlan(target.name, explainPlan(t, ctx, pool, bind.Replace(query)))
	}
	if t.Failed() {
		t.FailNow()
	}
	for _, target := range targets {
		if n := deleteGroup(target.name, target.id, target.workspace, target.recipient); n != groupSizes[target.name] {
			t.Errorf("%s: deleted %d rows with the index, %d without", target.name, n, groupSizes[target.name])
		}
	}

	options.Direction = "down"
	options.Files = realMigrationFiles(t, reversed(versions), "down")
	options.Hooks = hooksForDirection("down")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("roll back inbox archived-by-issue index migration: %v", err)
	}
	assertIndexExists(t, pool, schema, newIndex, false)
	assertMigrationVersionRecorded(t, ctx, pool, schema, versions[0], false)

	options.Direction = "up"
	options.Files = realMigrationFiles(t, versions, "up")
	options.Hooks = hooksForDirection("up")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("reapply inbox archived-by-issue index migration: %v", err)
	}
	assertIndexValidity(t, pool, schema, newIndex, true)
}
