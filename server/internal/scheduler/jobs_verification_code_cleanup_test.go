package scheduler

import (
	"context"
	"maps"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// cleanupTx is a transaction for the cleanup job to run in. The job's deletes
// reach every address and other packages' tests keep rows in these tables, so
// nothing the job does here is committed.
func cleanupTx(t *testing.T) pgx.Tx {
	t.Helper()
	tx, err := integrationPool(t).Begin(context.Background())
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	return tx
}

// insertSendRecords adds one send record per name and returns the address each
// one is for. windowAge and nextSendIn are intervals relative to now.
func insertSendRecords(t *testing.T, tx pgx.Tx, windowAge, nextSendIn string, names ...string) []string {
	t.Helper()
	emails := make([]string, len(names))
	for i, name := range names {
		emails[i] = name + "-" + uuid.NewString()[:8] + "@cleanup.test"
		if _, err := tx.Exec(context.Background(), `
			INSERT INTO verification_code_send (email, purpose, window_started_at, sent_count, next_send_at)
			VALUES ($1, 'login', now() - $2::interval, 1, now() + $3::interval)
		`, emails[i], windowAge, nextSendIn); err != nil {
			t.Fatalf("insert send record %s: %v", name, err)
		}
	}
	return emails
}

// remainingEmails returns which of emails still have a row in table, sorted.
func remainingEmails(t *testing.T, tx pgx.Tx, table string, emails []string) []string {
	t.Helper()
	rows, err := tx.Query(context.Background(), `SELECT email FROM `+table+` WHERE email = ANY($1)`, emails)
	if err != nil {
		t.Fatalf("list %s: %v", table, err)
	}
	remaining, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatalf("list %s: %v", table, err)
	}
	slices.Sort(remaining)
	return remaining
}

func TestVerificationCodeCleanupJobDeletesOnlyUnusedRows(t *testing.T) {
	tx := cleanupTx(t)
	ctx := context.Background()

	stale := insertSendRecords(t, tx, "25 hours", "-1 hour", "stale")
	counting := insertSendRecords(t, tx, "23 hours", "-1 hour", "counting")
	waiting := insertSendRecords(t, tx, "25 hours", "1 minute", "waiting")

	suffix := "-" + uuid.NewString()[:8] + "@cleanup.test"
	codes := map[string]string{"expired" + suffix: "-2 hours", "just-expired" + suffix: "-30 minutes", "live" + suffix: "5 minutes"}
	for email, expiresIn := range codes {
		if _, err := tx.Exec(ctx, `
			INSERT INTO verification_code (email, code, code_hash, purpose, expires_at)
			VALUES ($1, '', 'unused', 'login', now() + $2::interval)
		`, email, expiresIn); err != nil {
			t.Fatalf("insert code %s: %v", email, err)
		}
	}
	// lockedFor and idleFor are intervals; a row is locked or only counting
	// failures, never both.
	lockouts := map[string]struct{ lockedFor, idleFor *string }{
		"lock-over" + suffix:      {lockedFor: ptr("-2 hours")},
		"lock-just-over" + suffix: {lockedFor: ptr("-30 minutes")},
		"locked" + suffix:         {lockedFor: ptr("5 minutes")},
		"idle" + suffix:           {idleFor: ptr("25 hours")},
		"counting" + suffix:       {idleFor: ptr("1 hour")},
	}
	for email, row := range lockouts {
		if _, err := tx.Exec(ctx, `
			INSERT INTO verification_code_lockout (email, consecutive_failures, locked_until, updated_at)
			VALUES ($1, 1, now() + $2::interval, now() - coalesce($3::interval, interval '0'))
		`, email, row.lockedFor, row.idleFor); err != nil {
			t.Fatalf("insert lockout %s: %v", email, err)
		}
	}

	job := VerificationCodeCleanupJob(db.New(tx))
	// main only logs a registration error, so an invalid spec would silently
	// leave these rows to pile up.
	if err := job.validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	res, err := job.Handler(ctx, HandlerInput{Job: &job, Scope: ScopeGlobal})
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	// Other tests' rows may be deleted along with these, so the total is only
	// a lower bound.
	if res.RowsAffected < 4 {
		t.Errorf("rows affected = %d, want at least this test's 4", res.RowsAffected)
	}

	wantLeft := func(table string, all []string, want ...string) {
		t.Helper()
		slices.Sort(want)
		if got := remainingEmails(t, tx, table, all); !slices.Equal(got, want) {
			t.Errorf("%s rows left = %v, want %v", table, got, want)
		}
	}
	wantLeft("verification_code_send", slices.Concat(stale, counting, waiting), counting[0], waiting[0])
	wantLeft("verification_code", slices.Collect(maps.Keys(codes)), "just-expired"+suffix, "live"+suffix)
	wantLeft("verification_code_lockout", slices.Collect(maps.Keys(lockouts)),
		"lock-just-over"+suffix, "locked"+suffix, "counting"+suffix)
}

// One run works through a backlog in batches and stops at its cap, so the next
// run continues instead of one run deleting without bound.
func TestVerificationCodeCleanupJobDeletesSendRecordsInBoundedBatches(t *testing.T) {
	ctx := context.Background()

	t.Run("continues past one batch", func(t *testing.T) {
		tx := cleanupTx(t)
		stale := insertSendRecords(t, tx, "25 hours", "-1 hour", "a", "b", "c", "d", "e")
		if _, err := makeVerificationCodeCleanupHandler(db.New(tx), 2, 100)(ctx, HandlerInput{}); err != nil {
			t.Fatalf("cleanup: %v", err)
		}
		if left := remainingEmails(t, tx, "verification_code_send", stale); len(left) != 0 {
			t.Errorf("send records left = %v, want none", left)
		}
	})

	t.Run("stops at the cap", func(t *testing.T) {
		tx := cleanupTx(t)
		insertSendRecords(t, tx, "25 hours", "-1 hour", "a", "b", "c")
		res, err := makeVerificationCodeCleanupHandler(db.New(tx), 1, 2)(ctx, HandlerInput{})
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}
		// At least this test's three rows are stale, so both batches are full.
		if got := res.Result["sends"]; got != int64(2) {
			t.Errorf("send records deleted = %v, want 2", got)
		}
	})
}

func ptr[T any](v T) *T { return &v }
