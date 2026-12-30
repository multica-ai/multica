// Package pgxpool stands in for the real one.
package pgxpool

import "github.com/multica-ai/multica/server/cmd/txconncheck/testdata/fixture/pgx"

type Pool struct{}

func (*Pool) QueryRow(sql string) pgx.Row { return nil }

func (*Pool) Begin() (pgx.Tx, error) { return nil, nil }
