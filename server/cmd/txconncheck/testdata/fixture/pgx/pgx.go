// Package pgx stands in for the real one, which the fixture would load slowly.
package pgx

type Row interface{ Scan(dest ...any) error }

type Tx interface {
	QueryRow(sql string) Row
	Begin() (Tx, error)
	Commit() error
	Rollback() error
}
