// Package db stands in for the sqlc-generated one.
package db

import "github.com/multica-ai/multica/server/cmd/txconncheck/testdata/fixture/pgx"

type Queries struct{ db any }

func (q *Queries) WithTx(tx pgx.Tx) *Queries { return &Queries{db: tx} }

func (q *Queries) GetAgent(id int) (int, error) { return id, nil }

func (q *Queries) BeginSavepoint() (pgx.Tx, error) { return nil, nil }
