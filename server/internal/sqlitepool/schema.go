//go:build personal

package pgxpool

import (
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

//go:embed schema.sql
var schemaSQL string

//go:embed seeds.json
var seedJSON []byte

//go:embed functions.json
var functionJSON []byte

//go:embed types.json
var typeJSON []byte

func initializeFunctions(ctx context.Context, db executor) error {
	var definitions map[string]string
	if err := json.Unmarshal(functionJSON, &definitions); err != nil {
		return err
	}
	for name, definition := range definitions {
		if _, err := db.ExecContext(ctx, `INSERT INTO _native_function(name,definition) VALUES(?,?)
ON CONFLICT(name) DO UPDATE SET definition=excluded.definition WHERE definition IS DISTINCT FROM excluded.definition`, name, definition); err != nil {
			return err
		}
	}
	return nil
}

const applicationID = 0x4d554c53

func initialize(ctx context.Context, db *sql.DB) error {
	var appID, version int
	if err := db.QueryRowContext(ctx, "PRAGMA application_id").Scan(&appID); err != nil {
		return err
	}
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	checksum := fmt.Sprintf("%x", sha256.Sum256([]byte(schemaSQL)))
	if version != 0 {
		if version != 1 || appID != applicationID {
			return fmt.Errorf("unsupported local database identity or schema version")
		}
		var recorded string
		if err := db.QueryRowContext(ctx, "SELECT checksum FROM _native_schema WHERE version=1").Scan(&recorded); err != nil {
			return err
		}
		if recorded != checksum {
			return fmt.Errorf("local database schema differs from this build; an explicit migration is required")
		}
		return initializeFunctions(ctx, db)
	}
	var tables int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE type='table' AND name NOT LIKE 'sqlite_%'").Scan(&tables); err != nil {
		return err
	}
	if tables != 0 {
		return fmt.Errorf("refusing to initialize an unrecognized nonempty SQLite database")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, statement := range strings.Split(schemaSQL, "\n\n") {
		if strings.TrimSpace(statement) == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("create local schema (%s): %w", strings.SplitN(statement, "\n", 2)[0], err)
		}
	}
	var seeds map[string][]map[string]any
	if err := json.Unmarshal(seedJSON, &seeds); err != nil {
		return err
	}
	var types map[string]map[string]string
	if err := json.Unmarshal(typeJSON, &types); err != nil {
		return err
	}
	for table, rows := range seeds {
		for _, row := range rows {
			var columns []string
			for column := range row {
				columns = append(columns, column)
			}
			sort.Strings(columns)
			names := make([]string, len(columns))
			args := make([]any, len(columns))
			for i, column := range columns {
				names[i] = quote(column)
				args[i] = row[column]
				kind := types[table][column]
				if args[i] != nil && (kind == "timestamp with time zone" || kind == "timestamptz") {
					value, err := timestamp(args[i])
					if err != nil {
						return fmt.Errorf("invalid timestamp seed %s.%s: %w", table, column, err)
					}
					args[i] = formatTime(value)
				}
				if table == "task_usage_hourly_rollup_state" && column == "watermark_at" {
					args[i] = formatTime(time.Now().UTC().Add(-5 * time.Minute))
				}
			}
			query := "INSERT INTO " + quote(table) + " (" + strings.Join(names, ",") + ") VALUES (" + strings.TrimSuffix(strings.Repeat("?,", len(columns)), ",") + ")"
			if _, err := tx.ExecContext(ctx, query, args...); err != nil {
				return fmt.Errorf("seed local table %s: %w", table, err)
			}
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO _native_schema(version,checksum) VALUES(1,?)", checksum); err != nil {
		return err
	}
	if err := initializeFunctions(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA application_id=%d; PRAGMA user_version=1", applicationID)); err != nil {
		return err
	}
	return tx.Commit()
}
