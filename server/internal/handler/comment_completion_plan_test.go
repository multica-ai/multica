package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type capturedQueryDB struct {
	db.DBTX
	lastSQL  string
	lastArgs []any
}

func (c *capturedQueryDB) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	c.lastSQL = sql
	c.lastArgs = args
	return c.DBTX.Query(ctx, sql, args...)
}

// TestCommentCompletionGenericPlansUsePrimaryKeyAndDeduplicate pins the generic
// PostgreSQL execution plan shapes for ListCommentAncestorsForIssue and
// ListCommentDescendantsForRoots under cached prepared statements
// (plan_cache_mode = auto -> generic plan).
//
// Specifically:
//   - ListCommentAncestorsForIssue must deduplicate during recursion (Recursive
//     Union with hashed UNION, never Append/UNION ALL) and look up comment rows
//     exclusively through comment_pkey (seed lookup, recursive parent hop, and
//     final full-row fetch) — never scanning idx_comment_issue,
//     idx_comment_workspace, or BitmapAnd across a large issue/workspace.
//   - ListCommentDescendantsForRoots must walk downward through
//     idx_comment_workspace_issue_parent and fetch the bounded full rows once
//     through comment_pkey — never rescanning idx_comment_issue per returned row.
func TestCommentCompletionGenericPlansUsePrimaryKeyAndDeduplicate(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()

	capture := &capturedQueryDB{DBTX: testPool}
	q := db.New(capture)
	zeroUUID := parseUUID("00000000-0000-0000-0000-000000000001")
	nowTS := pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}

	if _, err := q.ListCommentAncestorsForIssue(ctx, db.ListCommentAncestorsForIssueParams{
		IssueID:       zeroUUID,
		WorkspaceID:   zeroUUID,
		SeedParentIds: []pgtype.UUID{zeroUUID},
		MaxDepth:      64,
		KnownIds:      []pgtype.UUID{},
		RowLimit:      200,
	}); err != nil {
		t.Fatalf("capture ListCommentAncestorsForIssue SQL: %v", err)
	}
	ancestorSQL := capture.lastSQL

	if _, err := q.ListCommentDescendantsForRoots(ctx, db.ListCommentDescendantsForRootsParams{
		IssueID:     zeroUUID,
		WorkspaceID: zeroUUID,
		RootIds:     []pgtype.UUID{zeroUUID},
		ThroughAt:   nowTS,
		ThroughID:   zeroUUID,
		MaxDepth:    64,
		RowLimit:    252,
	}); err != nil {
		t.Fatalf("capture ListCommentDescendantsForRoots SQL: %v", err)
	}
	descendantSQL := capture.lastSQL

	// Build an isolated scratch schema mirroring public.comment's exact indexes
	// (INCLUDING INDEXES) with analyzed multi-workspace, multi-issue statistics
	// so plan assertions run under default production planner settings
	// (enable_seqscan = on) without noise from concurrent test table churn.
	schema := fmt.Sprintf("comment_completion_plan_%d", time.Now().UnixNano())
	if _, err := testPool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
	})

	cfg := testPool.Config().ConnConfig.Copy()
	cfg.RuntimeParams["search_path"] = schema + ",public"
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })

	for _, stmt := range []string{
		`CREATE TABLE ` + schema + `.comment (LIKE public.comment INCLUDING DEFAULTS INCLUDING CONSTRAINTS INCLUDING INDEXES)`,
		`INSERT INTO ` + schema + `.comment (id, issue_id, workspace_id, author_type, author_id, content, type, created_at, updated_at, parent_id)
		 SELECT md5('root-' || w || '-' || i || '-' || r)::uuid,
		        md5('issue-' || w || '-' || i)::uuid,
		        md5('ws-' || w)::uuid,
		        'member',
		        md5('user-' || w)::uuid,
		        'root body ' || r,
		        'comment',
		        now() - ((1000 - r) * interval '1 second'),
		        now() - ((1000 - r) * interval '1 second'),
		        NULL
		 FROM generate_series(1, 5) w, generate_series(1, 20) i, generate_series(1, 10) r`,
		`INSERT INTO ` + schema + `.comment (id, issue_id, workspace_id, author_type, author_id, content, type, created_at, updated_at, parent_id)
		 SELECT md5('reply-' || w || '-' || i || '-' || r || '-' || k)::uuid,
		        md5('issue-' || w || '-' || i)::uuid,
		        md5('ws-' || w)::uuid,
		        'member',
		        md5('user-' || w)::uuid,
		        'reply body ' || k,
		        'comment',
		        now() - ((500 - k) * interval '1 second'),
		        now() - ((500 - k) * interval '1 second'),
		        md5('root-' || w || '-' || i || '-' || r)::uuid
		 FROM generate_series(1, 5) w, generate_series(1, 20) i, generate_series(1, 10) r, generate_series(1, 3) k`,
		`ANALYZE ` + schema + `.comment`,
	} {
		if _, err := conn.Exec(ctx, stmt); err != nil {
			t.Fatalf("scratch fixture: %v\n%s", err, stmt)
		}
	}

	explainGeneric := func(sql string) (string, []string) {
		t.Helper()
		textRes, err := conn.PgConn().Exec(ctx, "EXPLAIN (GENERIC_PLAN, COSTS OFF) "+sql).ReadAll()
		if err != nil {
			t.Fatalf("EXPLAIN (GENERIC_PLAN): %v", err)
		}
		var b strings.Builder
		for _, row := range textRes[0].Rows {
			b.Write(row[0])
			b.WriteByte('\n')
		}
		jsonRes, err := conn.PgConn().Exec(ctx, "EXPLAIN (GENERIC_PLAN, COSTS OFF, FORMAT JSON) "+sql).ReadAll()
		if err != nil {
			t.Fatalf("EXPLAIN (GENERIC_PLAN, FORMAT JSON): %v", err)
		}
		var raw strings.Builder
		for _, row := range jsonRes[0].Rows {
			raw.Write(row[0])
		}
		return b.String(), collectPlanIndexNames(t, json.RawMessage(raw.String()))
	}

	t.Run("ListCommentAncestorsForIssue", func(t *testing.T) {
		plan, indexes := explainGeneric(ancestorSQL)
		if !strings.Contains(plan, "Recursive Union") {
			t.Fatalf("expected Recursive Union in plan:\n%s", plan)
		}
		for _, forbidden := range []string{
			"BitmapAnd",
			"Seq Scan on comment",
			"Hash Join",
			"Merge Join",
		} {
			if strings.Contains(plan, forbidden) {
				t.Errorf("generic plan unexpectedly used %q:\n%s", forbidden, plan)
			}
		}
		// Seed lookup + recursive parent hop + final full-row lookup must all hit comment_pkey.
		if len(indexes) != 3 {
			t.Errorf("expected 3 index lookups, got %v:\n%s", indexes, plan)
		}
		for _, idx := range indexes {
			if !strings.HasSuffix(idx, "comment_pkey") {
				t.Errorf("unexpected index %q (want comment_pkey):\n%s", idx, plan)
			}
		}
		for _, cond := range []string{
			"Index Cond: (id = ANY ($",
			"Index Cond: (id = a.parent_id)",
			"Index Cond: (id = d.id)",
			"IS DISTINCT FROM",
		} {
			if !strings.Contains(plan, cond) {
				t.Errorf("expected %q in generic plan:\n%s", cond, plan)
			}
		}
	})

	t.Run("ListCommentDescendantsForRoots", func(t *testing.T) {
		plan, indexes := explainGeneric(descendantSQL)
		if !strings.Contains(plan, "Recursive Union") {
			t.Fatalf("expected Recursive Union in plan:\n%s", plan)
		}
		for _, forbidden := range []string{
			"BitmapAnd",
			"Seq Scan on comment",
			"Hash Join",
			"Merge Join",
		} {
			if strings.Contains(plan, forbidden) {
				t.Errorf("generic plan unexpectedly used %q:\n%s", forbidden, plan)
			}
		}
		parentIdxHits := 0
		pkHits := 0
		for _, idx := range indexes {
			switch {
			case strings.Contains(idx, "workspace_issue_parent") || strings.Contains(idx, "parent_id"):
				parentIdxHits++
			case strings.HasSuffix(idx, "comment_pkey"):
				pkHits++
			default:
				t.Errorf("unexpected index %q in generic plan:\n%s", idx, plan)
			}
		}
		if parentIdxHits != 2 || pkHits != 1 {
			t.Errorf("expected 2 parent_id index lookups and 1 comment_pkey lookup, got indexes=%v:\n%s", indexes, plan)
		}
		for _, cond := range []string{
			"parent_id = r.root_id",
			"parent_id = d.id",
			"Index Cond: (id = l.id)",
			"IS DISTINCT FROM",
		} {
			if !strings.Contains(plan, cond) {
				t.Errorf("expected %q in generic plan:\n%s", cond, plan)
			}
		}
	})
}

// TestCommentCompletionGenericPlanConvergingAncestorsAndWideSiblings verifies
// under `plan_cache_mode = force_generic_plan` that:
//  1. 200 window replies with 200 distinct parents converging onto 63 shared
//     ancestors emit 263 rows from Recursive Union rather than 12,800 (200 * 64)
//     duplicate path rows, while still pruning cross-issue/cross-workspace links;
//  2. a wide flat thread (2,000 replies) probed with row_limit=252 stops the
//     Recursive Union lazily at 252 rows and fetches full comment rows in a
//     single comment_pkey probe (Actual Loops = 1) rather than 252 index scans.
func TestCommentCompletionGenericPlanConvergingAncestorsAndWideSiblings(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()

	t.Run("200 branches converging onto 63 shared ancestors", func(t *testing.T) {
		issueID := createIssueForTimeline(t, "converging ancestors generic plan")
		otherIssueID := createIssueForTimeline(t, "other issue parent boundary")
		otherWorkspaceID := createOtherTestWorkspace(t)
		base := time.Now().UTC().Add(-4 * time.Hour).Truncate(time.Second)

		// Seed shared 63-comment spine c_0 -> c_1 -> ... -> c_62, then 200
		// intermediate parents b_1..b_200 under c_62, then 200 window replies
		// r_1..r_200 under b_1..b_200 (263 distinct ancestors total).
		var spineTipID string
		if err := testPool.QueryRow(ctx, `
			WITH RECURSIVE spine(idx, id, parent_id) AS (
				SELECT 0, gen_random_uuid(), NULL::uuid
				UNION ALL
				SELECT idx + 1, gen_random_uuid(), id
				FROM spine
				WHERE idx < 62
			),
			ins AS (
				INSERT INTO comment (id, issue_id, workspace_id, author_type, author_id, content, type, created_at, updated_at, parent_id)
				SELECT id, $1, $2, 'member', $3, 'spine-' || idx, 'comment',
				       $4::timestamptz + (idx * interval '1 second'),
				       $4::timestamptz + (idx * interval '1 second'),
				       parent_id
				FROM spine
				ORDER BY idx ASC
				RETURNING id
			)
			SELECT id::text FROM spine WHERE idx = 62
		`, issueID, testWorkspaceID, testUserID, base).Scan(&spineTipID); err != nil {
			t.Fatalf("seed 63-node shared spine: %v", err)
		}

		rows, err := testPool.Query(ctx, `
			WITH branches AS (
				SELECT g, gen_random_uuid() AS parent_id, gen_random_uuid() AS reply_id
				FROM generate_series(1, 200) AS g
			),
			ins_parents AS (
				INSERT INTO comment (id, issue_id, workspace_id, author_type, author_id, content, type, created_at, updated_at, parent_id)
				SELECT parent_id, $1, $2, 'member', $3, 'branch-parent-' || g, 'comment',
				       $4::timestamptz + ((100 + g) * interval '1 millisecond'),
				       $4::timestamptz + ((100 + g) * interval '1 millisecond'),
				       $5::uuid
				FROM branches
			),
			ins_replies AS (
				INSERT INTO comment (id, issue_id, workspace_id, author_type, author_id, content, type, created_at, updated_at, parent_id)
				SELECT reply_id, $1, $2, 'member', $3, 'window-reply-' || g, 'comment',
				       $4::timestamptz + ((500 + g) * interval '1 millisecond'),
				       $4::timestamptz + ((500 + g) * interval '1 millisecond'),
				       parent_id
				FROM branches
			)
			SELECT parent_id, reply_id FROM branches ORDER BY g ASC
		`, issueID, testWorkspaceID, testUserID, base.Add(2*time.Minute), spineTipID)
		if err != nil {
			t.Fatalf("seed 200 converging branches: %v", err)
		}
		var seedParents, knownReplies []pgtype.UUID
		for rows.Next() {
			var pID, rID pgtype.UUID
			if err := rows.Scan(&pID, &rID); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			seedParents = append(seedParents, pID)
			knownReplies = append(knownReplies, rID)
		}
		rows.Close()

		// Add cross-issue and cross-workspace parents into seedParents to confirm
		// IS NOT DISTINCT FROM enforces both tenant columns under generic plans.
		foreignIssueParent := seedCommentRow(t, otherIssueID, base, "foreign issue parent", nil, nil)
		var foreignWsParent string
		if err := testPool.QueryRow(ctx, `
			INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, type, created_at, updated_at)
			VALUES ($1, $2, 'member', $3, 'foreign workspace parent', 'comment', $4, $4)
			RETURNING id::text
		`, issueID, otherWorkspaceID, testUserID, base).Scan(&foreignWsParent); err != nil {
			t.Fatalf("seed foreign workspace comment: %v", err)
		}
		seedParents = append(seedParents, parseUUID(foreignIssueParent), parseUUID(foreignWsParent))
		if _, err := testPool.Exec(ctx, `ANALYZE comment`); err != nil {
			t.Fatalf("ANALYZE comment: %v", err)
		}

		tx, err := testPool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(context.Background())
		if _, err := tx.Exec(ctx, `SET LOCAL plan_cache_mode = force_generic_plan; SET LOCAL enable_seqscan = off`); err != nil {
			t.Fatal(err)
		}

		capture := &capturedQueryDB{DBTX: tx}
		ancestors, err := db.New(capture).ListCommentAncestorsForIssue(ctx, db.ListCommentAncestorsForIssueParams{
			IssueID:       parseUUID(issueID),
			WorkspaceID:   parseUUID(testWorkspaceID),
			SeedParentIds: seedParents,
			MaxDepth:      64,
			KnownIds:      knownReplies,
			RowLimit:      400,
		})
		if err != nil {
			t.Fatalf("ListCommentAncestorsForIssue: %v", err)
		}
		if len(ancestors) != 263 {
			t.Fatalf("returned %d ancestors, want 263 (200 parents + 63 shared spine, excluding foreign tenants)", len(ancestors))
		}

		var rawPlan json.RawMessage
		if err := tx.QueryRow(ctx, "EXPLAIN (ANALYZE, COSTS OFF, FORMAT JSON) "+capture.lastSQL, capture.lastArgs...).Scan(&rawPlan); err != nil {
			t.Fatalf("EXPLAIN ANALYZE ListCommentAncestorsForIssue: %v", err)
		}
		recNode := findPlanNode(t, rawPlan, "Recursive Union")
		if recNode == nil {
			t.Fatalf("Recursive Union node not found in plan: %s", string(rawPlan))
		}
		if actual := int(recNode["Actual Rows"].(float64)); actual != 263 {
			t.Fatalf("Recursive Union Actual Rows = %d, want 263 (deduplicated during recursion, not 12800)", actual)
		}
	})

	t.Run("2000 flat replies bounded at 252 rows", func(t *testing.T) {
		issueID := createIssueForTimeline(t, "wide flat replies generic plan")
		base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
		rootID := seedCommentRow(t, issueID, base, "wide root", nil, nil)
		bulkSeedReplies(t, issueID, rootID, base.Add(time.Second), 2000)
		if _, err := testPool.Exec(ctx, `ANALYZE comment`); err != nil {
			t.Fatalf("ANALYZE comment: %v", err)
		}

		throughAt := base.Add(3000 * time.Second)
		tx, err := testPool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(context.Background())
		if _, err := tx.Exec(ctx, `SET LOCAL plan_cache_mode = force_generic_plan; SET LOCAL enable_seqscan = off`); err != nil {
			t.Fatal(err)
		}

		capture := &capturedQueryDB{DBTX: tx}
		descRows, err := db.New(capture).ListCommentDescendantsForRoots(ctx, db.ListCommentDescendantsForRootsParams{
			IssueID:     parseUUID(issueID),
			WorkspaceID: parseUUID(testWorkspaceID),
			RootIds:     []pgtype.UUID{parseUUID(rootID)},
			ThroughAt:   pgtype.Timestamptz{Time: throughAt, Valid: true},
			ThroughID:   parseUUID("ffffffff-ffff-ffff-ffff-ffffffffffff"),
			MaxDepth:    64,
			RowLimit:    252,
		})
		if err != nil {
			t.Fatalf("ListCommentDescendantsForRoots: %v", err)
		}
		if len(descRows) != 252 {
			t.Fatalf("returned %d descendant rows, want 252", len(descRows))
		}

		var rawPlan json.RawMessage
		if err := tx.QueryRow(ctx, "EXPLAIN (ANALYZE, COSTS OFF, FORMAT JSON) "+capture.lastSQL, capture.lastArgs...).Scan(&rawPlan); err != nil {
			t.Fatalf("EXPLAIN ANALYZE ListCommentDescendantsForRoots: %v", err)
		}
		recNode := findPlanNode(t, rawPlan, "Recursive Union")
		if recNode == nil {
			t.Fatalf("Recursive Union node not found in plan: %s", string(rawPlan))
		}
		if actual := int(recNode["Actual Rows"].(float64)); actual != 252 {
			t.Fatalf("Recursive Union Actual Rows = %d, want lazy stop at 252", actual)
		}
		pkNode := findIndexScanNode(t, rawPlan, "comment_pkey")
		if pkNode == nil {
			t.Fatalf("comment_pkey scan not found in plan: %s", string(rawPlan))
		}
		// Parameterized LATERAL LIMIT 1 probe runs once per limited row (252 point
		// lookups returning 1 row each, never scanning 2000 issue rows per loop).
		if loops := int(pkNode["Actual Loops"].(float64)); loops != 252 {
			t.Fatalf("comment_pkey Actual Loops = %d, want 252 single-key probes", loops)
		}
		if rows := int(pkNode["Actual Rows"].(float64)); rows != 1 {
			t.Fatalf("comment_pkey Actual Rows per probe = %d, want 1", rows)
		}
	})
}

func findPlanNode(t *testing.T, raw json.RawMessage, nodeType string) map[string]any {
	t.Helper()
	var top []map[string]any
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatalf("unmarshal explain json: %v", err)
	}
	if len(top) == 0 {
		return nil
	}
	root, _ := top[0]["Plan"].(map[string]any)
	return walkPlanNode(root, func(m map[string]any) bool {
		nt, _ := m["Node Type"].(string)
		return nt == nodeType
	})
}

func findIndexScanNode(t *testing.T, raw json.RawMessage, indexName string) map[string]any {
	t.Helper()
	var top []map[string]any
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatalf("unmarshal explain json: %v", err)
	}
	if len(top) == 0 {
		return nil
	}
	root, _ := top[0]["Plan"].(map[string]any)
	return walkPlanNode(root, func(m map[string]any) bool {
		idx, _ := m["Index Name"].(string)
		return idx == indexName
	})
}

func collectPlanIndexNames(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	var top []map[string]any
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatalf("unmarshal explain json: %v", err)
	}
	if len(top) == 0 {
		return nil
	}
	var names []string
	var visit func(node map[string]any)
	visit = func(node map[string]any) {
		if node == nil {
			return
		}
		if idx, ok := node["Index Name"].(string); ok && idx != "" {
			names = append(names, idx)
		}
		if plans, ok := node["Plans"].([]any); ok {
			for _, child := range plans {
				if cm, ok := child.(map[string]any); ok {
					visit(cm)
				}
			}
		}
	}
	root, _ := top[0]["Plan"].(map[string]any)
	visit(root)
	return names
}

func walkPlanNode(node map[string]any, match func(map[string]any) bool) map[string]any {
	if node == nil {
		return nil
	}
	if match(node) {
		return node
	}
	if plans, ok := node["Plans"].([]any); ok {
		for _, child := range plans {
			if cm, ok := child.(map[string]any); ok {
				if found := walkPlanNode(cm, match); found != nil {
					return found
				}
			}
		}
	}
	return nil
}
