//go:build personal

package pgxpool

import (
	"context"
	"net/url"
	"path/filepath"
	"testing"
)

func TestNativeSchema(t *testing.T) {
	ctx := context.Background()
	connection := url.URL{Scheme: "sqlite", Path: filepath.Join(t.TempDir(), "workspace.sqlite")}
	pool, err := New(ctx, connection.String())
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var tables int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM sqlite_schema WHERE type='table' AND name NOT LIKE 'sqlite_%'").Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables < 172 {
		t.Fatalf("local schema has only %d tables", tables)
	}
	var integrity string
	if err := pool.QueryRow(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil {
		t.Fatal(err)
	}
	if integrity != "ok" {
		t.Fatalf("integrity_check = %q", integrity)
	}
}
