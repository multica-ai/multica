// Package app holds one function per behavior the check has to get right. A
// line that must be reported ends in "// want".
package app

import (
	"errors"

	"github.com/multica-ai/multica/server/cmd/txconncheck/testdata/fixture/db"
	"github.com/multica-ai/multica/server/cmd/txconncheck/testdata/fixture/events"
	"github.com/multica-ai/multica/server/cmd/txconncheck/testdata/fixture/pgx"
	"github.com/multica-ai/multica/server/cmd/txconncheck/testdata/fixture/pgxpool"
)

type txStarter interface{ Begin() (pgx.Tx, error) }

type rowQuerier interface{ QueryRow(sql string) pgx.Row }

// agentReader is an interface cut down from *db.Queries.
type agentReader interface{ GetAgent(id int) (int, error) }

// Service is exported so that the check sees methods nothing here calls.
type Service struct {
	pool    *pgxpool.Pool
	starter txStarter
	queries *db.Queries
	bus     *events.Bus
}

func use(...any) {}

// The plain cases.

func (s *Service) direct() error {
	tx, err := s.starter.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	q := s.queries.WithTx(tx)
	q.GetAgent(1)
	s.queries.GetAgent(1)         // want
	s.pool.QueryRow("")           // want
	other, _ := s.starter.Begin() // want
	other.Rollback()
	s.bus.Publish("") // want
	if err := tx.Commit(); err != nil {
		return err
	}
	s.queries.GetAgent(1)
	s.bus.Publish("")
	return nil
}

func (s *Service) beforeAndAfterRollback() {
	s.queries.GetAgent(1)
	tx, _ := s.starter.Begin()
	tx.Rollback()
	s.queries.GetAgent(1)
}

// The query is hidden behind calls.

func (s *Service) indirect() {
	tx, _ := s.starter.Begin()
	defer tx.Rollback()
	q := s.queries.WithTx(tx)
	s.outer()         // want
	helper(s.queries) // want
	helper(q)         // on the transaction
	read(s.queries)   // want
	read(q)           // on the transaction
	scan(s.pool)      // want
	scan(tx)          // on the transaction
	(&Service{queries: q}).inner()
	scoped := *s
	scoped.queries = q
	scoped.inner()
	tx.Commit()
}

func (s *Service) outer() { s.inner() }

func (s *Service) inner() { s.queries.GetAgent(1) }

func helper(q *db.Queries) { q.GetAgent(1) }

func read(r agentReader) { r.GetAgent(1) }

func scan(q rowQuerier) { q.QueryRow("") }

// A handle parameter that may be nil falls back to the pool.

func (s *Service) optional(q *db.Queries) {
	if q == nil {
		q = s.queries
	}
	q.GetAgent(1)
}

func (s *Service) optionalBranch(q *db.Queries) {
	if q == nil {
		s.inner()
	} else {
		q.GetAgent(1)
	}
}

func (s *Service) callsOptional() {
	tx, _ := s.starter.Begin()
	defer tx.Rollback()
	q := s.queries.WithTx(tx)
	s.optional(q)
	s.optionalBranch(q)
	s.optional(nil)       // want
	s.optionalBranch(nil) // want
	tx.Commit()
}

// The transaction itself is optional.

func (s *Service) maybeTx(atomic bool) error {
	q := s.queries
	var tx pgx.Tx
	if atomic {
		var err error
		if tx, err = s.starter.Begin(); err != nil {
			return err
		}
		defer tx.Rollback()
		q = s.queries.WithTx(tx)
	}
	q.GetAgent(1)
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	s.queries.GetAgent(1)
	return nil
}

// An error skips the commit, so the transaction is still open below.

func (s *Service) errorPath() {
	tx, _ := s.starter.Begin()
	defer tx.Rollback()
	_, err := s.queries.WithTx(tx).GetAgent(1)
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		s.queries.GetAgent(1) // want
		return
	}
	s.queries.GetAgent(1)
}

func (s *Service) errorPathReleased() {
	tx, _ := s.starter.Begin()
	defer tx.Rollback()
	_, err := s.queries.WithTx(tx).GetAgent(1)
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		tx.Rollback()
		s.queries.GetAgent(1)
		return
	}
	s.queries.GetAgent(1)
}

// Functions passed along.

func (s *Service) inTx(body func(q *db.Queries) error) error {
	tx, err := s.starter.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := body(s.queries.WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) callsInTx() {
	s.inTx(func(q *db.Queries) error {
		q.GetAgent(1)
		_, err := s.queries.GetAgent(1) // want
		return err
	})
	s.queries.GetAgent(1)
}

func each(f func(int)) { f(1) }

func (s *Service) callbacks() {
	tx, _ := s.starter.Begin()
	defer tx.Rollback()
	q := s.queries.WithTx(tx)
	each(func(id int) { q.GetAgent(id) })
	each(func(id int) { use(id) })
	each(func(id int) { s.queries.GetAgent(id) }) // want
	tx.Commit()
}

// A helper that commits. What it does before is checked in the helper; the
// transaction is over once it returns.

func (s *Service) commitWith(tx pgx.Tx, q *db.Queries) error {
	q.GetAgent(1)
	s.queries.GetAgent(1) // want
	if err := tx.Commit(); err != nil {
		return err
	}
	s.bus.Publish("")
	return nil
}

func (s *Service) callsCommitWith() {
	tx, _ := s.starter.Begin()
	defer tx.Rollback()
	s.commitWith(tx, s.queries.WithTx(tx))
	s.queries.GetAgent(1)
}

// A handle passed to a function that begins the transaction itself cannot be on
// that transaction.

func beginsItself(starter txStarter, queries *db.Queries) error {
	queries.GetAgent(1)
	tx, err := starter.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	queries.WithTx(tx).GetAgent(1)
	helper(queries.WithTx(tx))
	queries.GetAgent(1) // want
	helper(queries)     // want
	if err := tx.Commit(); err != nil {
		return err
	}
	queries.GetAgent(1)
	return nil
}

func beginsInClosure(starter txStarter, queries *db.Queries) func() {
	return func() {
		tx, _ := starter.Begin()
		defer tx.Rollback()
		queries.WithTx(tx).GetAgent(1)
		queries.GetAgent(1) // want
	}
}

func (s *Service) callsBeginsItself() {
	beginsItself(s.starter, s.queries)
	beginsInClosure(s.starter, s.queries)()
}

// Ending a savepoint leaves the transaction around it open.

func (s *Service) savepointCommitted() error {
	tx, _ := s.starter.Begin()
	defer tx.Rollback()
	savepoint, _ := tx.Begin()
	s.queries.GetAgent(1) // want
	if err := savepoint.Commit(); err != nil {
		return err
	}
	s.queries.GetAgent(1) // want
	if err := tx.Commit(); err != nil {
		return err
	}
	s.queries.GetAgent(1)
	return nil
}

func (s *Service) savepointRolledBack() {
	tx, _ := s.starter.Begin()
	savepoint, _ := tx.Begin()
	savepoint.Rollback()
	s.queries.GetAgent(1) // want
	tx.Rollback()
	s.queries.GetAgent(1)
}

func (s *Service) savepointLeftOpen() {
	tx, _ := s.starter.Begin()
	tx.Begin()
	tx.Rollback()
	s.queries.GetAgent(1)
}

func (s *Service) savepointInHandedTx(tx pgx.Tx) {
	savepoint, _ := tx.Begin()
	savepoint.Rollback()
	s.queries.GetAgent(1) // want
	tx.Commit()
	s.queries.GetAgent(1)
}

func finish(tx pgx.Tx) { tx.Commit() }

func (s *Service) savepointFinishedElsewhere() {
	tx, _ := s.starter.Begin()
	savepoint, _ := tx.Begin()
	end := func() { savepoint.Rollback() }
	end()
	s.queries.GetAgent(1) // want
	savepoint, _ = tx.Begin()
	finish(savepoint)
	s.queries.GetAgent(1) // want
	finish(tx)
	s.queries.GetAgent(1)
}

// The queries of a savepoint and of the transaction around it share its
// connection.

func (s *Service) savepointOnQueries(q *db.Queries) {
	savepoint, _ := q.BeginSavepoint()
	q.WithTx(savepoint).GetAgent(1)
	q.GetAgent(1)
	s.queries.GetAgent(1) // want
	savepoint.Rollback()
	q.GetAgent(1)
}

// Directives.

func (s *Service) silenced() {
	tx, _ := s.starter.Begin()
	defer tx.Rollback()
	s.queries.GetAgent(1) //txconn:ignore a reason
	//txconn:ignore a reason
	s.queries.GetAgent(1)
	s.silencedInside()
	s.silencedFunc()
	tx.Commit()
}

func (s *Service) silencedInside() {
	//txconn:ignore a reason
	s.queries.GetAgent(1)
}

// silencedFunc has a directive in its doc comment.
//
//txconn:ignore a reason
func (s *Service) silencedFunc() { s.queries.GetAgent(1) }

func (s *Service) badDirectives() error {
	tx, _ := s.starter.Begin()
	defer tx.Rollback()
	/* want */ //txconn:ignore
	s.queries.GetAgent(1)
	/* want */ //txconn:ignore nothing here uses the pool
	return errors.Join(tx.Commit())
}
