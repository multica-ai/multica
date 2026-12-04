//go:build personal

// Command nativeimport copies a read-only legacy cluster into a new SQLite file.
// The migration launcher supplies a private socket and an offline cluster copy.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/database"
	pool "github.com/multica-ai/multica/server/internal/sqlitepool"
)

func ident(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func digest(row []any) ([32]byte, error) {
	b, err := json.Marshal(row)
	return sha256.Sum256(b), err
}

func copyTable(ctx context.Context, src pgx.Tx, dst *sql.Tx, table string) (int, error) {
	rows, err := src.Query(ctx, `SELECT attname,format_type(atttypid,atttypmod)
FROM pg_attribute WHERE attrelid=to_regclass(format('public.%I',$1::text))
AND attnum>0 AND NOT attisdropped ORDER BY attnum`, table)
	if err != nil {
		return 0, err
	}
	var names, exprs, params []string
	for rows.Next() {
		var name, kind string
		if err := rows.Scan(&name, &kind); err != nil {
			return 0, err
		}
		n := ident(name)
		e := n
		switch kind {
		case "timestamp with time zone":
			e = `CASE WHEN isfinite(` + n + `) THEN to_char(` + n + ` AT TIME ZONE 'UTC','YYYY-MM-DD HH24:MI:SS.US')||'+00:00' ELSE ` + n + `::text END`
		case "boolean":
			e = n + "::integer::bigint"
		case "integer", "bigint", "smallint":
			e = n + "::bigint"
		case "xid8":
			e = n + "::text::bigint"
		case "text[]", "bigint[]", "uuid[]":
			e = "to_json(" + n + ")::text"
		case "bytea", "double precision":
		default:
			e = n + "::text"
		}
		names, exprs, params = append(names, n), append(exprs, e), append(params, "?")
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	quoted := ident(table)
	local, err := dst.QueryContext(ctx, "SELECT * FROM "+quoted+" LIMIT 0")
	if err != nil {
		return 0, err
	}
	localNames, err := local.Columns()
	local.Close()
	if err != nil {
		return 0, err
	}
	for i := range localNames {
		localNames[i] = ident(localNames[i])
	}
	if strings.Join(localNames, ",") != strings.Join(names, ",") {
		return 0, fmt.Errorf("source and target columns differ")
	}
	// Destination is exclusively created by this process. Remove only its factory seeds.
	if _, err = dst.ExecContext(ctx, "DELETE FROM "+quoted); err != nil {
		return 0, err
	}
	insert, err := dst.PrepareContext(ctx, "INSERT INTO "+quoted+" ("+strings.Join(names, ",")+") VALUES ("+strings.Join(params, ",")+")")
	if err != nil {
		return 0, err
	}
	defer insert.Close()
	rows, err = src.Query(ctx, "SELECT "+strings.Join(exprs, ",")+" FROM public."+quoted)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	expected := map[[32]byte]int{}
	count := 0
	for rows.Next() {
		v, err := rows.Values()
		if err != nil {
			return 0, err
		}
		h, err := digest(v)
		if err != nil {
			return 0, err
		}
		if _, err = insert.ExecContext(ctx, v...); err != nil {
			return 0, err
		}
		expected[h]++
		count++
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	rr, err := dst.QueryContext(ctx, "SELECT "+strings.Join(names, ",")+" FROM "+quoted)
	if err != nil {
		return 0, err
	}
	defer rr.Close()
	v := make([]any, len(names))
	ptr := make([]any, len(names))
	for i := range v {
		ptr[i] = &v[i]
	}
	for rr.Next() {
		if err := rr.Scan(ptr...); err != nil {
			return 0, err
		}
		h, err := digest(v)
		if err != nil {
			return 0, err
		}
		if expected[h] == 0 {
			return 0, fmt.Errorf("read-back content mismatch")
		}
		expected[h]--
		if expected[h] == 0 {
			delete(expected, h)
		}
	}
	if err := rr.Err(); err != nil {
		return 0, err
	}
	if len(expected) > 0 {
		return 0, fmt.Errorf("missing rows on read-back")
	}
	return count, nil
}

func migrate(ctx context.Context, dir, output string) error {
	if !filepath.IsAbs(dir) || !filepath.IsAbs(output) {
		return errors.New("absolute paths required")
	}
	cfg, err := pgx.ParseConfig("")
	if err != nil {
		return err
	}
	cfg.Host = dir
	cfg.Database = "multica_local"
	cfg.User = "multica"
	cfg.TLSConfig = nil
	cfg.Fallbacks = nil
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	src, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer src.Rollback(ctx)
	if _, err = src.Exec(ctx, "SET LOCAL TIME ZONE 'UTC'"); err != nil {
		return err
	}
	file, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	file.Close()
	ok := false
	defer func() {
		if !ok {
			os.Remove(output)
		}
	}()
	u := url.URL{Scheme: "sqlite", Path: output}
	p, err := pool.New(ctx, u.String())
	if err != nil {
		return err
	}
	p.Close()
	db, err := database.OpenSQLite(ctx, output)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT name,sql FROM sqlite_schema WHERE type='trigger' ORDER BY rowid")
	if err != nil {
		return err
	}
	var triggers []string
	var defs []string
	for rows.Next() {
		var name, sql string
		if err := rows.Scan(&name, &sql); err != nil {
			return err
		}
		triggers = append(triggers, name)
		defs = append(defs, sql)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	for _, name := range triggers {
		if _, err = tx.ExecContext(ctx, "DROP TRIGGER "+ident(name)); err != nil {
			return err
		}
	}
	var tables []string
	if err = src.QueryRow(ctx, "SELECT array_agg(tablename::text ORDER BY tablename) FROM pg_tables WHERE schemaname='public'").Scan(&tables); err != nil {
		return err
	}
	var expected int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type='table' AND name NOT GLOB '_native_*' AND name NOT GLOB 'sqlite_*'`).Scan(&expected); err != nil {
		return err
	}
	if expected != len(tables) {
		return fmt.Errorf("incompatible source schema (%d tables, expected %d)", len(tables), expected)
	}
	counts := map[string]int{}
	total := 0
	for _, table := range tables {
		n, err := copyTable(ctx, src, tx, table)
		if err != nil {
			return fmt.Errorf("table %s: %w", table, err)
		}
		counts[table] = n
		total += n
	}
	for _, sql := range defs {
		if _, err = tx.ExecContext(ctx, sql); err != nil {
			return err
		}
	}
	var xid int64
	if err = src.QueryRow(ctx, "SELECT pg_snapshot_xmax(pg_current_snapshot())::text::bigint").Scan(&xid); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE _native_transaction SET sequence=? WHERE id=1", xid); err != nil {
		return err
	}
	var result string
	if err = tx.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return errors.New("integrity check failed")
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if _, err = db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		return err
	}
	if err = db.Close(); err != nil {
		return err
	}
	var report bytes.Buffer
	sort.Strings(tables)
	for _, k := range tables {
		fmt.Fprintf(&report, "%s:%d\n", k, counts[k])
	}
	check := sha256.Sum256(report.Bytes())
	fmt.Printf("Verified %d tables, %d rows; issues=%d comments=%d attachments=%d agents=%d; counts SHA-256=%s\n", len(tables), total, counts["issue"], counts["comment"], counts["attachment"], counts["agent"], hex.EncodeToString(check[:]))
	ok = true
	return nil
}

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: nativeimport PRIVATE_SOCKET_DIRECTORY NEW_SQLITE_FILE")
		os.Exit(2)
	}
	if err := migrate(context.Background(), os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
