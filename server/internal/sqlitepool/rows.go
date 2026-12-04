//go:build personal

package pgxpool

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

type Rows struct {
	columns []string
	values  [][]any
	index   int
	err     error
	tag     pgconn.CommandTag
}

func (r *Rows) Close()                        { r.index = len(r.values) }
func (r *Rows) Err() error                    { return r.err }
func (r *Rows) CommandTag() pgconn.CommandTag { return r.tag }
func (r *Rows) Conn() *pgx.Conn               { return nil }
func (r *Rows) TypeMap() *pgtype.Map          { return pgtype.NewMap() }
func (r *Rows) Next() bool                    { r.index++; return r.index < len(r.values) && r.err == nil }
func (r *Rows) Values() ([]any, error) {
	if r.index < 0 || r.index >= len(r.values) {
		return nil, fmt.Errorf("SQLite row is not positioned")
	}
	return r.values[r.index], nil
}
func (r *Rows) RawValues() [][]byte {
	values, err := r.Values()
	if err != nil {
		return nil
	}
	out := make([][]byte, len(values))
	for i, value := range values {
		if value != nil {
			out[i] = []byte(fmt.Sprint(value))
		}
	}
	return out
}
func (r *Rows) FieldDescriptions() []pgconn.FieldDescription {
	fields := make([]pgconn.FieldDescription, len(r.columns))
	for i, name := range r.columns {
		fields[i] = pgconn.FieldDescription{Name: name}
	}
	return fields
}
func (r *Rows) Scan(destinations ...any) error {
	values, err := r.Values()
	if err != nil {
		return err
	}
	if len(values) != len(destinations) {
		return fmt.Errorf("SQLite returned %d columns for %d destinations", len(values), len(destinations))
	}
	for i, destination := range destinations {
		if destination == nil {
			continue
		}
		if err := scan(destination, values[i]); err != nil {
			r.err = fmt.Errorf("scan SQLite column %s into %T: %w", r.columns[i], destination, err)
			return r.err
		}
	}
	return nil
}

type row struct {
	rows pgx.Rows
	err  error
}

func (r *row) Scan(destinations ...any) error {
	if r.err != nil {
		return r.err
	}
	defer r.rows.Close()
	if !r.rows.Next() {
		if err := r.rows.Err(); err != nil {
			return err
		}
		return pgx.ErrNoRows
	}
	return r.rows.Scan(destinations...)
}

func scan(destination, value any) error {
	switch target := destination.(type) {
	case *pgtype.Bool:
		if value == nil {
			*target = pgtype.Bool{}
			return nil
		}
		var decoded bool
		if err := scan(&decoded, value); err != nil {
			return err
		}
		*target = pgtype.Bool{Bool: decoded, Valid: true}
		return nil
	case *pgtype.Timestamptz:
		if value == nil {
			*target = pgtype.Timestamptz{}
			return nil
		}
		if value == "infinity" || value == "-infinity" {
			modifier := pgtype.Infinity
			if value == "-infinity" {
				modifier = pgtype.NegativeInfinity
			}
			*target = pgtype.Timestamptz{Valid: true, InfinityModifier: modifier}
			return nil
		}
		t, err := timestamp(value)
		if err != nil {
			return err
		}
		*target = pgtype.Timestamptz{Time: t, Valid: true}
		return nil
	case *pgtype.Timestamp:
		if value == nil {
			*target = pgtype.Timestamp{}
			return nil
		}
		t, err := timestamp(value)
		if err != nil {
			return err
		}
		*target = pgtype.Timestamp{Time: t, Valid: true}
		return nil
	case *time.Time:
		t, err := timestamp(value)
		if err == nil {
			*target = t
		}
		return err
	case *any:
		*target = value
		return nil
	}
	if scanner, ok := destination.(sql.Scanner); ok {
		return scanner.Scan(value)
	}
	target := reflect.ValueOf(destination)
	if target.Kind() != reflect.Pointer || target.IsNil() {
		return fmt.Errorf("destination must be a non-nil pointer")
	}
	target = target.Elem()
	if value == nil {
		if target.Kind() == reflect.Pointer || target.Kind() == reflect.Slice || target.Kind() == reflect.Map {
			target.SetZero()
			return nil
		}
		return fmt.Errorf("cannot scan NULL into %s", target.Type())
	}
	if target.Kind() == reflect.Pointer {
		target.Set(reflect.New(target.Type().Elem()))
		return scan(target.Interface(), value)
	}
	if target.Kind() == reflect.Slice || target.Kind() == reflect.Map {
		var data []byte
		switch v := value.(type) {
		case string:
			data = []byte(v)
		case []byte:
			data = v
		default:
			return fmt.Errorf("cannot decode %T as JSON", value)
		}
		if target.Type().Elem().Kind() == reflect.Uint8 && target.Kind() == reflect.Slice {
			target.SetBytes(data)
			return nil
		}
		return json.Unmarshal(data, destination)
	}
	source := reflect.ValueOf(value)
	if source.Type().AssignableTo(target.Type()) {
		target.Set(source)
		return nil
	}
	text := fmt.Sprint(value)
	switch target.Kind() {
	case reflect.String:
		if bytes, ok := value.([]byte); ok {
			text = string(bytes)
		}
		target.SetString(text)
		return nil
	case reflect.Bool:
		switch text {
		case "1", "true", "t":
			target.SetBool(true)
			return nil
		case "0", "false", "f":
			target.SetBool(false)
			return nil
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		integer, err := strconv.ParseInt(text, 10, target.Type().Bits())
		if err != nil {
			return err
		}
		target.SetInt(integer)
		return nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		integer, err := strconv.ParseUint(text, 10, target.Type().Bits())
		if err != nil {
			return err
		}
		target.SetUint(integer)
		return nil
	case reflect.Float32, reflect.Float64:
		number, err := strconv.ParseFloat(text, target.Type().Bits())
		if err != nil {
			return err
		}
		target.SetFloat(number)
		return nil
	}
	return fmt.Errorf("cannot scan %T into %s", value, target.Type())
}

func timestamp(value any) (time.Time, error) {
	if t, ok := value.(time.Time); ok {
		return t, nil
	}
	text := fmt.Sprint(value)
	for _, layout := range []string{
		time.RFC3339Nano, "2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999-07", "2006-01-02 15:04:05.999999999",
		"2006-01-02",
	} {
		if t, err := time.Parse(layout, text); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid SQLite timestamp %q", text)
}
