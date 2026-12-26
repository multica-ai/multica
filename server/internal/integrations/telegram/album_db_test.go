package telegram

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// The production ledger shares the inbound dedup table with the engine: the
// row the engine claimed for an album's message counts as handed on, and
// recording leaves that row as it is.
func TestDBAlbumLedgerSharesTheEnginesDedupRows(t *testing.T) {
	if testPool == nil {
		t.Skip("no database")
	}
	ctx := t.Context()
	q := db.New(testPool)
	var inst pgtype.UUID
	if err := testPool.QueryRow(ctx, `SELECT gen_random_uuid()`).Scan(&inst); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(t.Context(), `DELETE FROM channel_inbound_message_dedup WHERE installation_id = $1`, inst)
	})
	claim, err := q.ClaimChannelInboundDedup(ctx, db.ClaimChannelInboundDedupParams{InstallationID: inst, MessageID: "-42:1"})
	if err != nil {
		t.Fatal(err)
	}
	ledger := NewAlbumLedger(q)
	if err := ledger.Record(ctx, inst, []string{"-42:1", "-42:2", "-42:album:a:turn"}); err != nil {
		t.Fatal(err)
	}
	handed, err := ledger.Handed(ctx, inst, []string{"-42:1", "-42:2", "-42:3", "-42:album:a:turn", "-42:album:a:issue"})
	if err != nil {
		t.Fatal(err)
	}
	if len(handed) != 3 || !handed["-42:1"] || !handed["-42:2"] || !handed["-42:album:a:turn"] {
		t.Fatalf("handed = %v", handed)
	}
	// A claim a crash left uncommitted past the engine's 60-second reclaim is
	// not counted: the engine will take that item again, and so does the
	// album.
	if _, err := testPool.Exec(ctx, `INSERT INTO channel_inbound_message_dedup (installation_id, message_id, received_at) VALUES ($1, '-42:9', now() - INTERVAL '2 minutes')`, inst); err != nil {
		t.Fatal(err)
	}
	if stale, err := ledger.Handed(ctx, inst, []string{"-42:9"}); err != nil || len(stale) != 0 {
		t.Fatalf("stale claim handed = %v, %v", stale, err)
	}
	// The engine's claim is untouched: its own Mark still lands.
	if n, err := q.MarkChannelInboundDedupProcessed(ctx, db.MarkChannelInboundDedupProcessedParams{InstallationID: inst, MessageID: "-42:1", ClaimToken: claim.ClaimToken}); err != nil || n != 1 {
		t.Fatalf("mark = %d, %v", n, err)
	}
}
