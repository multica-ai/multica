package handler

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type resumeDeliveryDB struct {
	db.DBTX
	sql string
}

func (d *resumeDeliveryDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	d.sql = sql
	return d.DBTX.QueryRow(ctx, sql, args...)
}

type resumePlanNode struct {
	NodeType  string           `json:"Node Type"`
	Alias     string           `json:"Alias"`
	IndexCond string           `json:"Index Cond"`
	Plans     []resumePlanNode `json:"Plans"`
}

func (p resumePlanNode) find(alias string) *resumePlanNode {
	if p.Alias == alias {
		return &p
	}
	for _, child := range p.Plans {
		if node := child.find(alias); node != nil {
			return node
		}
	}
	return nil
}

// MUL-12503: every create_issue webhook looks for an earlier failed delivery
// of the same event. idx_webhook_delivery_dedupe excludes failed rows, so the
// lookup read the whole table until failed rows got their own index.
func TestResumeFailedWebhookIssueDeliveryLooksUpFailedRowsByIndex(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())

	// Temp copies shadow the shared tables, so the plan depends only on these
	// rows and on the migrated indexes.
	for _, statement := range []string{
		`CREATE TEMP TABLE webhook_delivery (LIKE public.webhook_delivery INCLUDING ALL) ON COMMIT DROP`,
		`CREATE TEMP TABLE autopilot_run (LIKE public.autopilot_run INCLUDING ALL) ON COMMIT DROP`,
		`INSERT INTO webhook_delivery (id, workspace_id, autopilot_id, trigger_id, provider, event, dedupe_key, signature_status, status)
		 SELECT md5('delivery-' || n)::uuid, md5('ws')::uuid, md5('autopilot-' || n % 50)::uuid, md5('trigger-' || n % 50)::uuid,
		        'generic', 'event', 'key-' || n, 'not_required', CASE WHEN n % 1000 = 0 THEN 'failed' ELSE 'dispatched' END
		 FROM generate_series(1, 20000) n`,
		`INSERT INTO autopilot_run (id, autopilot_id, source, status, webhook_delivery_id, issue_id)
		 SELECT md5('run-' || n)::uuid, md5('autopilot-' || n % 50)::uuid, 'webhook', 'issue_created', md5('delivery-' || n)::uuid, md5('issue-' || n)::uuid
		 FROM generate_series(1, 20000) n`,
		`ANALYZE webhook_delivery, autopilot_run`,
	} {
		if _, err := tx.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v\n%s", err, statement)
		}
	}

	capture := &resumeDeliveryDB{DBTX: tx}
	if _, err := db.New(capture).ResumeFailedWebhookIssueDelivery(ctx, parseUUID(uuid.NewString())); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("capture query: %v", err)
	}
	// Send the placeholder verbatim; pgx.Query would try to bind it.
	results, err := tx.Conn().PgConn().Exec(ctx, "EXPLAIN (GENERIC_PLAN, COSTS OFF, FORMAT JSON) "+capture.sql).ReadAll()
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	raw := results[0].Rows[0][0]
	var plan []struct{ Plan resumePlanNode }
	if err := json.Unmarshal(raw, &plan); err != nil || len(plan) != 1 {
		t.Fatalf("invalid plan: %s", raw)
	}
	prior := plan[0].Plan.find("prior")
	if prior == nil || prior.NodeType == "Seq Scan" || !strings.Contains(prior.IndexCond, "dedupe_key") {
		t.Fatalf("failed deliveries are not looked up by dedupe key:\n%s", raw)
	}
}
