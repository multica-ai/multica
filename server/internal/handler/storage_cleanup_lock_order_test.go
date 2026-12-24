package handler

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/securityaudit"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// previewTeardownStarter runs afterFirst once, right after workspace deletion
// has deleted from the first of the two storage cleanup preview tables, while
// its transaction still holds those rows.
type previewTeardownStarter struct {
	txStarter
	afterFirst func()
}

func (s *previewTeardownStarter) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := s.txStarter.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &previewTeardownTx{Tx: tx, starter: s}, nil
}

type previewTeardownTx struct {
	pgx.Tx
	starter *previewTeardownStarter
}

func (tx *previewTeardownTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	tag, err := tx.Tx.Exec(ctx, sql, args...)
	if err == nil && strings.Contains(sql, "-- name: DeleteWorkspaceStorageCleanupPreview") && tx.starter.afterFirst != nil {
		run := tx.starter.afterFirst
		tx.starter.afterFirst = nil
		run()
	}
	return tag, err
}

// Expiry runs from any workspace's preview while another workspace is being
// deleted. Both take previews before their attachments, and expiry skips a
// preview another transaction holds, so expiry midway through a workspace
// deletion neither waits nor deadlocks: it clears the other expired previews
// and leaves the doomed workspace's to its deletion. Deleting attachments
// first, as teardown once did, made the two wait on each other (40P01).
func TestStorageCleanupExpiryDuringWorkspaceDeletion(t *testing.T) {
	ctx := t.Context()
	doomed := newCleanupFixture(t)
	other := newCleanupFixture(t)
	doomedPreview, _ := previewOne(t, doomed.workspaceID, 30)
	otherPreview, _ := previewOne(t, other.workspaceID, 30)
	dbfx.Exec(t, `UPDATE storage_cleanup_preview SET created_at = created_at - interval '2 days' WHERE id = ANY($1::uuid[])`,
		[]string{doomedPreview, otherPreview})

	conn, err := testPool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	// Expiry must not wait on any row lock: fail fast rather than hang if it does.
	if _, err := conn.Exec(ctx, `SET lock_timeout = '200ms'`); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = conn.Exec(context.Background(), `RESET lock_timeout`) }()

	var expiryErr error
	h := *testHandler
	starter := &previewTeardownStarter{txStarter: h.TxStarter}
	starter.afterFirst = func() {
		expiryErr = db.New(conn).DeleteExpiredStorageCleanupPreviews(ctx,
			pgtype.Timestamptz{Time: time.Now().UTC().Add(-storageCleanupPreviewTTL), Valid: true})
	}
	h.TxStarter = starter
	if err := h.deleteWorkspaceData(ctx, parseUUID(doomed.workspaceID), testUserID, securityaudit.Event{}); err != nil {
		t.Fatalf("workspace deletion: %v", err)
	}
	if starter.afterFirst != nil {
		t.Fatal("workspace deletion never reached the preview tables")
	}
	if expiryErr != nil {
		t.Fatalf("expiry during workspace deletion: %v", expiryErr)
	}

	for _, ws := range []string{doomed.workspaceID, other.workspaceID} {
		if n := dbfx.Count(t, `SELECT count(*) FROM storage_cleanup_preview WHERE workspace_id = $1`, ws); n != 0 {
			t.Errorf("workspace %s still has %d previews", ws, n)
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM storage_cleanup_preview_attachment WHERE workspace_id = $1`, ws); n != 0 {
			t.Errorf("workspace %s still has %d pinned attachments", ws, n)
		}
	}
}
