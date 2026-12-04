//go:build personal

package database

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

// OpenSQLite opens the local edition's persistent database. The caller owns
// schema migrations and must close the database before moving its files.
func OpenSQLite(ctx context.Context, filename string) (*sql.DB, error) {
	if filename == "" || filename == ":memory:" {
		return nil, fmt.Errorf("SQLite requires a persistent database filename")
	}
	absolute, err := filepath.Abs(filename)
	if err != nil {
		return nil, fmt.Errorf("resolve SQLite filename: %w", err)
	}
	file, err := os.OpenFile(absolute, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open SQLite file: %w", err)
	}
	info, statErr := file.Stat()
	closeErr := file.Close()
	if statErr != nil {
		return nil, fmt.Errorf("stat SQLite file: %w", statErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("close SQLite file: %w", closeErr)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("SQLite database must be a regular file")
	}

	location := url.URL{Scheme: "file", Path: filepath.ToSlash(absolute)}
	options := url.Values{
		"mode":    {"rw"},
		"_txlock": {"immediate"},
		"_pragma": {
			"busy_timeout(5000)",
			"journal_mode(WAL)",
			"synchronous(FULL)",
		},
	}
	location.RawQuery = options.Encode()
	db, err := sql.Open("sqlite", location.String())
	if err != nil {
		return nil, fmt.Errorf("open SQLite connection: %w", err)
	}
	// SQLite has one writer. Reserve it at BEGIN, rather than failing halfway
	// through a read-then-write transaction when another writer commits.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("initialize SQLite connection: %w", err)
	}
	return db, nil
}
