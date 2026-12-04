//go:build personal

// Package pgxpool implements the local edition's database boundary with SQLite.
// The native source overlay selects this package; hosted builds use pgxpool.
package pgxpool

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	pgpool "github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/database"
)

type Config struct {
	*pgpool.Config
	filename string
}

type Pool struct {
	db     *sql.DB
	config *Config
	state  *runtimeState
}

type Conn struct {
	pool *Pool
	sql  *sql.Conn
}

type Tx struct {
	pgx.Tx
	pool             *Pool
	sql              *sql.Tx
	savepoint        string
	statementTimeout time.Duration
	closed           bool
}

type plan struct {
	Steps []step         `json:"steps"`
	SQL   string         `json:"sql"`
	Args  map[int]string `json:"args,omitempty"`
	Lock  *lockPlan      `json:"lock,omitempty"`
}

type step struct {
	Name    string   `json:"name"`
	SQL     string   `json:"sql"`
	Columns []string `json:"columns,omitempty"`
}

type executor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

var compiled sync.Map
var bindingHeader = regexp.MustCompile(`/\*native-bind:(\{.*?\})\*/`)

func ParseConfig(connection string) (*Config, error) {
	location, err := url.Parse(connection)
	if err != nil || location.Scheme != "sqlite" || location.Host != "" || location.Path == "" {
		return nil, errors.New("the native SQLite backend requires sqlite:///absolute/path")
	}
	config, err := pgpool.ParseConfig("postgres://local@127.0.0.1/local?sslmode=disable")
	if err != nil {
		return nil, err
	}
	config.MaxConns, config.MinConns = 25, 0
	return &Config{config, location.Path}, nil
}

func New(ctx context.Context, connection string) (*Pool, error) {
	config, err := ParseConfig(connection)
	if err != nil {
		return nil, err
	}
	return NewWithConfig(ctx, config)
}

func NewWithConfig(ctx context.Context, config *Config) (*Pool, error) {
	db, err := database.OpenSQLite(ctx, config.filename)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(int(config.MaxConns))
	db.SetMaxIdleConns(int(config.MaxConns))
	state := stateFor(config.filename)
	if err := state.acquireWriter(ctx); err != nil {
		db.Close()
		return nil, err
	}
	defer state.releaseWriter()
	if err := initialize(ctx, db); err != nil {
		db.Close()
		return nil, err
	}
	return &Pool{db: db, config: config, state: state}, nil
}

func (p *Pool) Close()                         { p.db.Close() }
func (p *Pool) Ping(ctx context.Context) error { return p.db.PingContext(ctx) }
func (p *Pool) Config() *Config                { return p.config }
func (p *Pool) Reset()                         {}

func (p *Pool) Acquire(ctx context.Context) (*Conn, error) {
	conn, err := p.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	return &Conn{pool: p, sql: conn}, nil
}

func (c *Conn) Release()      { c.releaseLocks(); c.sql.Close() }
func (c *Conn) Conn() *Conn   { return c }
func (c *Conn) Hijack() *Conn { return c }
func (c *Conn) Close(ctx context.Context) error {
	c.releaseLocks()
	err := c.sql.Raw(func(any) error { return driver.ErrBadConn })
	c.sql.Close()
	if errors.Is(err, driver.ErrBadConn) || errors.Is(err, sql.ErrConnDone) {
		return nil
	}
	return err
}
func (c *Conn) Begin(ctx context.Context) (pgx.Tx, error) {
	return c.pool.begin(ctx, c.sql)
}
func (p *Pool) Begin(ctx context.Context) (pgx.Tx, error) {
	return p.begin(ctx, p.db)
}
func (p *Pool) BeginTx(ctx context.Context, options pgx.TxOptions) (pgx.Tx, error) {
	return p.Begin(ctx)
}

type transactionStarter interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
}

func (p *Pool) begin(ctx context.Context, connection transactionStarter) (pgx.Tx, error) {
	if err := p.state.acquireWriter(ctx); err != nil {
		return nil, err
	}
	var xid int64
	if err := connection.QueryRowContext(ctx, "UPDATE _native_transaction SET sequence=sequence+1 WHERE id=1 RETURNING sequence").Scan(&xid); err != nil {
		p.state.releaseWriter()
		return nil, databaseError(err)
	}
	tx, err := connection.BeginTx(ctx, nil)
	if err != nil {
		p.state.releaseWriter()
		return nil, databaseError(err)
	}
	result, err := newTx(ctx, p, tx, xid)
	if err != nil {
		p.state.releaseWriter()
	}
	return result, err
}
func newTx(ctx context.Context, pool *Pool, tx *sql.Tx, xid int64) (*Tx, error) {
	if _, err := tx.ExecContext(ctx, "DELETE FROM _native_setting"); err != nil {
		tx.Rollback()
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO _native_setting(name,value) VALUES('__xid',?)", xid); err != nil {
		tx.Rollback()
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO _native_setting(name,value) VALUES('__transaction_now',native_now())"); err != nil {
		tx.Rollback()
		return nil, err
	}
	return &Tx{pool: pool, sql: tx}, nil
}

func (t *Tx) Begin(ctx context.Context) (pgx.Tx, error) {
	name := fmt.Sprintf("native_%d", time.Now().UnixNano())
	if _, err := t.sql.ExecContext(ctx, "SAVEPOINT "+name); err != nil {
		return nil, err
	}
	return &Tx{pool: t.pool, sql: t.sql, savepoint: name, statementTimeout: t.statementTimeout}, nil
}
func (t *Tx) Commit(ctx context.Context) error {
	if t.closed {
		return pgx.ErrTxClosed
	}
	t.closed = true
	if t.savepoint != "" {
		_, err := t.sql.ExecContext(ctx, "RELEASE SAVEPOINT "+t.savepoint)
		return databaseError(err)
	}
	defer t.pool.state.releaseWriter()
	return databaseError(t.sql.Commit())
}
func (t *Tx) Rollback(ctx context.Context) error {
	if t.closed {
		return pgx.ErrTxClosed
	}
	t.closed = true
	if t.savepoint != "" {
		_, err := t.sql.ExecContext(ctx, "ROLLBACK TO SAVEPOINT "+t.savepoint)
		if err == nil {
			_, err = t.sql.ExecContext(ctx, "RELEASE SAVEPOINT "+t.savepoint)
		}
		return databaseError(err)
	}
	defer t.pool.state.releaseWriter()
	return databaseError(t.sql.Rollback())
}

func (p *Pool) Exec(ctx context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	rows, err := p.Query(ctx, query, args...)
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	rows.Close()
	return rows.CommandTag(), rows.Err()
}
func (p *Pool) Query(ctx context.Context, query string, args ...any) (pgx.Rows, error) {
	tx, err := p.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return rows, nil
}
func (p *Pool) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	rows, err := p.Query(ctx, query, args...)
	return &row{rows, err}
}
func (c *Conn) Exec(ctx context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	rows, err := c.Query(ctx, query, args...)
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	defer rows.Close()
	return rows.CommandTag(), rows.Err()
}
func (c *Conn) Query(ctx context.Context, query string, args ...any) (pgx.Rows, error) {
	p, err := readPlan(query)
	if err != nil {
		return nil, err
	}
	if p.Lock != nil {
		return c.runLock(ctx, p, args)
	}
	tx, err := c.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, query, args...)
	if err == nil {
		err = tx.Commit(ctx)
	}
	return rows, err
}
func (c *Conn) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	rows, err := c.Query(ctx, query, args...)
	return &row{rows, err}
}
func (t *Tx) Exec(ctx context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	rows, err := t.Query(ctx, query, args...)
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	return rows.CommandTag(), nil
}
func (t *Tx) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	rows, err := t.Query(ctx, query, args...)
	return &row{rows, err}
}
func (t *Tx) Query(ctx context.Context, query string, args ...any) (pgx.Rows, error) {
	if t.closed {
		return nil, pgx.ErrTxClosed
	}
	if raw, ok := strings.CutPrefix(query, "native:statement-timeout:"); ok {
		ms, err := strconv.ParseUint(raw, 10, 32)
		if err != nil {
			return nil, err
		}
		t.statementTimeout = time.Duration(ms) * time.Millisecond
		return &Rows{index: -1}, nil
	}
	if t.statementTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, t.statementTimeout)
		defer cancel()
	}
	return execute(ctx, t.sql, query, args)
}

func readPlan(query string) (plan, error) {
	p := plan{SQL: query}
	for _, header := range bindingHeader.FindAllStringSubmatch(query, -1) {
		var arguments map[int]string
		if err := json.Unmarshal([]byte(header[1]), &arguments); err != nil {
			return p, err
		}
		if p.Args == nil {
			p.Args = map[int]string{}
		}
		for index, kind := range arguments {
			p.Args[index] = kind
		}
	}
	p.SQL = bindingHeader.ReplaceAllString(p.SQL, "")
	if strings.HasPrefix(query, "-- native-sqlite:") {
		if cached, ok := compiled.Load(query); ok {
			p = cached.(plan)
		} else {
			data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(query, "-- native-sqlite:"))
			if err != nil {
				return p, err
			}
			if err := json.Unmarshal(data, &p); err != nil {
				return p, err
			}
			compiled.Store(query, p)
		}
	}
	return p, nil
}
func execute(ctx context.Context, db executor, query string, args []any) (*Rows, error) {
	p, err := readPlan(query)
	if err != nil {
		return nil, err
	}
	if p.Lock != nil {
		return nil, fmt.Errorf("session locks require an acquired SQLite connection")
	}
	params := make([]any, len(args))
	for i, value := range args {
		converted, err := parameter(value, p.Args[i+1])
		if err != nil {
			return nil, err
		}
		params[i] = converted
	}
	var temporary []string
	defer func() {
		for i := len(temporary) - 1; i >= 0; i-- {
			db.ExecContext(context.WithoutCancel(ctx), "DROP TABLE IF EXISTS temp."+quote(temporary[i]))
		}
	}()
	for _, before := range p.Steps {
		results, err := statement(ctx, db, before.SQL, params)
		if err != nil {
			return nil, err
		}
		if before.Name == "" {
			continue
		}
		columns := before.Columns
		if len(columns) == 0 {
			columns = results.columns
		}
		if len(columns) != len(results.columns) {
			return nil, fmt.Errorf("SQLite CTE %s has %d columns, got %d", before.Name, len(columns), len(results.columns))
		}
		var definitions []string
		for _, name := range columns {
			definitions = append(definitions, quote(name))
		}
		if _, err := db.ExecContext(ctx, "CREATE TEMP TABLE "+quote(before.Name)+" ("+strings.Join(definitions, ",")+")"); err != nil {
			return nil, databaseError(err)
		}
		temporary = append(temporary, before.Name)
		if len(results.values) > 0 {
			marks := strings.TrimSuffix(strings.Repeat("?,", len(columns)), ",")
			insert := "INSERT INTO temp." + quote(before.Name) + " VALUES (" + marks + ")"
			for _, record := range results.values {
				if _, err := db.ExecContext(ctx, insert, record...); err != nil {
					return nil, databaseError(err)
				}
			}
		}
	}
	return statement(ctx, db, p.SQL, params)
}

func statement(ctx context.Context, db executor, query string, args []any) (*Rows, error) {
	if strings.TrimSpace(query) == "" {
		return &Rows{}, nil
	}
	// Numbered SQLite parameters retain PostgreSQL's argument positions even
	// when the SQL references a higher argument before a lower one.
	max := 0
	for i := 0; i < len(query); i++ {
		if query[i] != '?' {
			continue
		}
		end := i + 1
		for end < len(query) && query[end] >= '0' && query[end] <= '9' {
			end++
		}
		if end > i+1 {
			n, _ := strconv.Atoi(query[i+1 : end])
			if n > max {
				max = n
			}
		}
	}
	if max > len(args) {
		return nil, fmt.Errorf("SQLite query requires %d arguments, got %d", max, len(args))
	}
	args = args[:max]
	records, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("SQLite statement: %w; SQL: %s", databaseError(err), query)
	}
	defer records.Close()
	columns, err := records.Columns()
	if err != nil {
		return nil, err
	}
	out := &Rows{columns: columns, index: -1}
	for records.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := records.Scan(pointers...); err != nil {
			return nil, err
		}
		out.values = append(out.values, values)
	}
	if err := records.Err(); err != nil {
		return nil, databaseError(err)
	}
	var changed int64
	if len(out.values) > 0 {
		changed = int64(len(out.values))
	} else {
		changeRows, err := db.QueryContext(ctx, "SELECT changes()")
		if err == nil {
			if changeRows.Next() {
				changeRows.Scan(&changed)
			}
			changeRows.Close()
		}
	}
	out.tag = pgconn.NewCommandTag(fmt.Sprintf("UPDATE %d", changed))
	return out, nil
}

func parameter(value any, kind string) (any, error) {
	if value == nil {
		return nil, nil
	}
	reflected := reflect.ValueOf(value)
	if (reflected.Kind() == reflect.Slice || reflected.Kind() == reflect.Pointer) && reflected.IsNil() {
		return nil, nil
	}
	if date, ok := value.(pgtype.Date); ok {
		if !date.Valid {
			return nil, nil
		}
		if date.InfinityModifier != pgtype.Finite {
			return date.InfinityModifier.String(), nil
		}
		return date.Time.UTC().Format("2006-01-02"), nil
	}
	if interval, ok := value.(pgtype.Interval); ok {
		if !interval.Valid {
			return nil, nil
		}
		if interval.Months != 0 {
			return nil, fmt.Errorf("calendar-month intervals are not used by the native schema")
		}
		return float64(interval.Microseconds)/1e6 + float64(interval.Days)*86400, nil
	}
	if bytes, ok := value.([]byte); ok {
		if kind == "json" {
			return string(bytes), nil
		}
		return bytes, nil
	}
	if valuer, ok := value.(driver.Valuer); ok {
		converted, err := valuer.Value()
		if err != nil {
			return nil, err
		}
		return parameter(converted, kind)
	}
	if timestamp, ok := value.(time.Time); ok {
		return formatTime(timestamp), nil
	}
	r := reflect.ValueOf(value)
	if r.Kind() == reflect.Slice || r.Kind() == reflect.Array || r.Kind() == reflect.Map || r.Kind() == reflect.Struct {
		data, err := json.Marshal(value)
		return string(data), err
	}
	if r.Kind() == reflect.Pointer {
		if r.IsNil() {
			return nil, nil
		}
		return parameter(r.Elem().Interface(), kind)
	}
	return value, nil
}

func quote(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }

func databaseError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return pgx.ErrNoRows
	}
	if errors.Is(err, sql.ErrTxDone) {
		return pgx.ErrTxClosed
	}
	if start := strings.Index(err.Error(), "native-pg:"); start >= 0 {
		parts := strings.SplitN(err.Error()[start+len("native-pg:"):], ":", 3)
		if len(parts) == 3 {
			message := parts[2]
			if end := strings.LastIndex(message, " ("); end >= 0 {
				message = message[:end]
			}
			return &pgconn.PgError{Code: parts[0], ConstraintName: parts[1], Message: message}
		}
	}
	type coded interface{ Code() int }
	var code coded
	if !errors.As(err, &code) {
		return err
	}
	state := ""
	switch code.Code() {
	case 1555, 2067:
		state = "23505"
	case 1299:
		state = "23502"
	case 275:
		state = "23514"
	case 5, 6:
		state = "55P03"
	}
	if state == "" {
		return err
	}
	return &pgconn.PgError{Code: state, Message: err.Error()}
}
