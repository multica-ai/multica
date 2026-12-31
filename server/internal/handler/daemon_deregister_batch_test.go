package handler

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// The MUL-6788 batch rewrite collapsed the per-runtime GetAgentRuntime loop in
// DaemonDeregister into one GetAgentRuntimes read. These tests pin the two
// behaviours the review called out: the success path still processes existing
// ids and skips missing ones — resolving a differently-cased id to its row via
// the canonical-UUID map key — and a FAILED batch read must fail closed with
// 500 instead of reporting a successful deregister while every runtime silently
// stays online.

var errInjectedRuntimeBatchRead = errors.New("injected runtime batch read failure")

// runtimeBatchFailDBTX passes every statement through to the real pool EXCEPT
// the batched GetAgentRuntimes read, which it fails.
type runtimeBatchFailDBTX struct{ inner db.DBTX }

func (f runtimeBatchFailDBTX) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return f.inner.Exec(ctx, sql, args...)
}

func (f runtimeBatchFailDBTX) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if strings.Contains(sql, "FROM agent_runtime") && strings.Contains(sql, "= ANY(") {
		return nil, errInjectedRuntimeBatchRead
	}
	return f.inner.Query(ctx, sql, args...)
}

func (f runtimeBatchFailDBTX) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return f.inner.QueryRow(ctx, sql, args...)
}

// newRuntimeBatchReadFailureHandler is testHandler with the batched runtime
// read broken. It shares the same pool, hub and bus so everything else behaves
// normally.
func newRuntimeBatchReadFailureHandler(t *testing.T) *Handler {
	t.Helper()
	return New(
		db.New(runtimeBatchFailDBTX{inner: testPool}),
		testPool,
		testHandler.Hub,
		testHandler.Bus,
		testHandler.EmailService,
		nil,
		nil,
		analytics.NoopClient{},
		Config{},
	)
}

func runtimeStatus(t *testing.T, runtimeID string) string {
	t.Helper()
	var status string
	dbfx.QueryRow(t, `SELECT status FROM agent_runtime WHERE id = $1`, runtimeID).Scan(&status)
	return status
}

// TestDaemonDeregisterMixedRuntimeIDs covers the success path after batching:
// two distinct existing runtimes both go offline — one requested by its own
// (lowercase) id and the other requested ONLY by its upper-cased form, which
// proves the canonical-UUID map keying resolves a differently-cased id — while
// a well-formed but never-registered id is skipped. Using two separate
// runtimes (rather than one id in two cases) is deliberate: if the uppercase
// form wrongly fell through to "not found", a single-runtime test would still
// pass because the lowercase form already flipped that row offline.
func TestDaemonDeregisterMixedRuntimeIDs(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}

	lower := dbfx.Runtime(t, "deregister mixed lower", testutil.Cols{"status": "online"})
	upperOnly := dbfx.Runtime(t, "deregister mixed upper", testutil.Cols{"status": "online"})
	// A well-formed UUID that is not in the table.
	missing := "00000000-0000-0000-0000-0000000009ff"

	req := newRequest("POST", "/api/daemon/deregister", map[string]any{
		"runtime_ids": []string{lower, missing, strings.ToUpper(upperOnly)},
	})
	testutil.Call(t, testHandler.DaemonDeregister, req).Want(http.StatusOK)

	if got := runtimeStatus(t, lower); got != "offline" {
		t.Errorf("lowercase-requested runtime status = %q, want offline", got)
	}
	if got := runtimeStatus(t, upperOnly); got != "offline" {
		t.Errorf("uppercase-only-requested runtime status = %q, want offline (canonical UUID map key must resolve it)", got)
	}
}

// TestRuntimeOfflineTransitionsStampLastSeenAt pins MUL-10946: reconnect grace
// and runtime GC age an offline row by last_seen_at, and an online row's
// last_seen_at is not a heartbeat clock. Every explicit offline transition
// (daemon deregister, membership revocation) therefore stamps last_seen_at,
// otherwise a runtime that was online for days would skip its reconnect grace
// and become GC-eligible the moment it went offline.
func TestRuntimeOfflineTransitionsStampLastSeenAt(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	longAgo := testutil.Cols{"status": "online", "last_seen_at": testutil.Raw("now() - interval '10 days'")}
	stampedRecently := func(t *testing.T, runtimeID string) {
		t.Helper()
		var status string
		var recent bool
		dbfx.QueryRow(t, `SELECT status, last_seen_at > now() - interval '1 minute' FROM agent_runtime WHERE id = $1`, runtimeID).Scan(&status, &recent)
		if status != "offline" || !recent {
			t.Fatalf("runtime status = %q, last_seen_at stamped recently = %v; want offline and true", status, recent)
		}
	}

	t.Run("daemon deregister", func(t *testing.T) {
		runtimeID := dbfx.Runtime(t, "deregister stamps last_seen", longAgo)
		req := newRequest("POST", "/api/daemon/deregister", map[string]any{"runtime_ids": []string{runtimeID}})
		testutil.Call(t, testHandler.DaemonDeregister, req).Want(http.StatusOK)
		stampedRecently(t, runtimeID)
	})

	t.Run("daemon deregister with reason", func(t *testing.T) {
		runtimeID := dbfx.Runtime(t, "deregister reason stamps last_seen", longAgo)
		if err := testHandler.setRuntimeOffline(t.Context(), parseUUID(runtimeID), []byte(`{"code":"test"}`)); err != nil {
			t.Fatalf("setRuntimeOffline: %v", err)
		}
		stampedRecently(t, runtimeID)
	})

	t.Run("forced offline", func(t *testing.T) {
		runtimeID := dbfx.Runtime(t, "force offline stamps last_seen", longAgo)
		if _, err := testHandler.Queries.ForceOfflineRuntimesByIDs(t.Context(), []pgtype.UUID{parseUUID(runtimeID)}); err != nil {
			t.Fatalf("ForceOfflineRuntimesByIDs: %v", err)
		}
		stampedRecently(t, runtimeID)
	})
}

// TestDaemonDeregisterBatchReadErrorFailsClosed pins the core review fix: when
// the batch runtime lookup fails, the handler must return 500 and leave the
// runtime online — not swallow the error, skip every id, and report 200 ok
// while the runtime keeps attracting claims until the liveness sweep reaps it.
func TestDaemonDeregisterBatchReadErrorFailsClosed(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	h := newRuntimeBatchReadFailureHandler(t)

	online := dbfx.Runtime(t, "deregister batch-error online", testutil.Cols{"status": "online"})

	req := newRequest("POST", "/api/daemon/deregister", map[string]any{
		"runtime_ids": []string{online},
	})
	testutil.Call(t, h.DaemonDeregister, req).Want(http.StatusInternalServerError)

	if got := runtimeStatus(t, online); got != "online" {
		t.Errorf("runtime status = %q, want online (deregister must not have taken effect)", got)
	}
}
