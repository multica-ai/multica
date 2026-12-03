package dbreader

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// auroraStatusConn connects to the test database with a stand-in for Aurora's
// aurora_replica_status() that returns the given rows, shaped like Aurora's:
// the writer has session_id MASTER_SESSION_ID and no lag, and the instance the
// connection is on has a NULL last_update_timestamp.
func auroraStatusConn(t *testing.T, rows string) *pgx.Conn {
	t.Helper()
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Skipf("database not available: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })

	schema := "aurora_status_" + uuid.NewString()[:8]
	if _, err := conn.Exec(ctx, fmt.Sprintf(`CREATE SCHEMA %s`, schema)); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(context.Background(), fmt.Sprintf(`DROP SCHEMA %s CASCADE`, schema))
	})
	if _, err := conn.Exec(ctx, fmt.Sprintf(`
		CREATE FUNCTION %s.aurora_replica_status()
		RETURNS TABLE (server_id text, session_id text, last_update_timestamp timestamp, replica_lag_in_msec real)
		LANGUAGE sql AS $$ %s $$`, schema, rows)); err != nil {
		t.Fatalf("create aurora_replica_status stand-in: %v", err)
	}
	if _, err := conn.Exec(ctx, fmt.Sprintf(`SET search_path = %s, public`, schema)); err != nil {
		t.Fatalf("set search_path: %v", err)
	}
	return conn
}

func sampleAurora(t *testing.T, rows string) (time.Time, bool, time.Time) {
	t.Helper()
	p := NewReplicaProgress(auroraStatusConn(t, rows), nil)
	before := time.Now()
	p.sample(context.Background())
	caughtUpTo, ok := p.CaughtUpTo()
	return caughtUpTo, ok, before
}

func TestAuroraProbe(t *testing.T) {
	const writer = `SELECT 'writer', 'MASTER_SESSION_ID', (now() - interval '1 second')::timestamp, NULL::real`

	t.Run("the single reader this connection is on counts as of now", func(t *testing.T) {
		caughtUpTo, ok, before := sampleAurora(t, writer+` UNION ALL SELECT 'reader-1', 'uuid-1', NULL, 30`)
		if !ok {
			t.Fatal("progress unknown for a healthy single reader")
		}
		// now() - 30ms - margin, with slack for the round trip.
		want := before.Add(-30*time.Millisecond - defaultProgressMargin)
		if d := caughtUpTo.Sub(want); d < -time.Second || d > time.Second {
			t.Fatalf("CaughtUpTo = %v, want about %v", caughtUpTo, want)
		}
	})

	t.Run("another reader's older status bounds the position", func(t *testing.T) {
		caughtUpTo, ok, before := sampleAurora(t, writer+`
			UNION ALL SELECT 'reader-1', 'uuid-1', NULL, 10
			UNION ALL SELECT 'reader-2', 'uuid-2', (now() - interval '2 seconds')::timestamp, 13`)
		if !ok {
			t.Fatal("progress unknown with two reporting readers")
		}
		if latest := before.Add(-2 * time.Second); caughtUpTo.After(latest) {
			t.Fatalf("CaughtUpTo = %v, want no later than the other reader's position %v", caughtUpTo, latest)
		}
	})

	t.Run("a reader without a lag leaves the position unknown", func(t *testing.T) {
		if _, ok, _ := sampleAurora(t, writer+`
			UNION ALL SELECT 'reader-1', 'uuid-1', NULL, 10
			UNION ALL SELECT 'reader-2', 'uuid-2', now()::timestamp, NULL`); ok {
			t.Fatal("progress known although a reader reported no lag")
		}
	})

	t.Run("a cluster without readers leaves the position unknown", func(t *testing.T) {
		if _, ok, _ := sampleAurora(t, writer); ok {
			t.Fatal("progress known without any reader")
		}
	})
}
