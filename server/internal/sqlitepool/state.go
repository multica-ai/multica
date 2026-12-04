//go:build personal

package pgxpool

import (
	"context"
	"database/sql/driver"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5/pgconn"
	"modernc.org/sqlite"
)

type runtimeState struct {
	writer chan struct{}
	mu     sync.Mutex
	locks  map[string]*sessionLock
}

type sessionLock struct {
	owner    *Conn
	count    int
	released chan struct{}
}

type lockPlan struct {
	Action string `json:"action"`
	SQL    string `json:"sql"`
}

var states sync.Map

func init() {
	if err := sqlite.RegisterFunction("native_snapshot_bound", &sqlite.FunctionImpl{NArgs: 2, Deterministic: true, Scalar: func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		if args[0] == nil || args[1] == nil {
			return nil, nil
		}
		parts := strings.Split(fmt.Sprint(args[0]), ":")
		index, err := strconv.Atoi(fmt.Sprint(args[1]))
		if err != nil || len(parts) != 3 || index < 0 || index > 1 {
			return nil, fmt.Errorf("invalid native snapshot")
		}
		return strconv.ParseInt(parts[index], 10, 64)
	}}); err != nil {
		panic(err)
	}
	if err := sqlite.RegisterFunction("native_snapshot_visible", &sqlite.FunctionImpl{NArgs: 2, Deterministic: true, Scalar: func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		if args[0] == nil || args[1] == nil {
			return nil, nil
		}
		xid, err := strconv.ParseInt(fmt.Sprint(args[0]), 10, 64)
		if err != nil {
			return nil, err
		}
		parts := strings.Split(fmt.Sprint(args[1]), ":")
		if len(parts) != 3 {
			return nil, fmt.Errorf("invalid native snapshot")
		}
		upper, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			return nil, err
		}
		for _, raw := range strings.Split(parts[2], ",") {
			if raw == "" {
				continue
			}
			active, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				return nil, err
			}
			if xid == active {
				return int64(0), nil
			}
		}
		return integerBool(xid < upper), nil
	}}); err != nil {
		panic(err)
	}
}

func stateFor(filename string) *runtimeState {
	candidate := &runtimeState{writer: make(chan struct{}, 1), locks: map[string]*sessionLock{}}
	state, _ := states.LoadOrStore(filename, candidate)
	return state.(*runtimeState)
}

func (s *runtimeState) acquireWriter(ctx context.Context) error {
	select {
	case s.writer <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *runtimeState) releaseWriter() { <-s.writer }

func (c *Conn) releaseLocks() {
	state := c.pool.state
	state.mu.Lock()
	defer state.mu.Unlock()
	for key, lock := range state.locks {
		if lock.owner == c {
			delete(state.locks, key)
			close(lock.released)
		}
	}
}

func (c *Conn) runLock(ctx context.Context, p plan, args []any) (*Rows, error) {
	values := make([]any, len(args))
	for i, arg := range args {
		value, err := parameter(arg, "")
		if err != nil {
			return nil, err
		}
		values[i] = value
	}
	evaluated, err := statement(ctx, c.sql, p.Lock.SQL, values)
	if err != nil {
		return nil, err
	}
	if len(evaluated.values) != 1 {
		return nil, fmt.Errorf("invalid native session lock key")
	}
	var parts []string
	for _, value := range evaluated.values[0] {
		parts = append(parts, fmt.Sprint(value))
	}
	key := fmt.Sprintf("%d:%s", len(parts), strings.Join(parts, ":"))
	state := c.pool.state
	success := false
	for {
		state.mu.Lock()
		current := state.locks[key]
		if p.Lock.Action == "unlock" {
			if current != nil && current.owner == c {
				current.count--
				success = true
				if current.count == 0 {
					delete(state.locks, key)
					close(current.released)
				}
			}
			state.mu.Unlock()
			break
		}
		if current == nil {
			state.locks[key] = &sessionLock{owner: c, count: 1, released: make(chan struct{})}
			success = true
			state.mu.Unlock()
			break
		}
		if current.owner == c {
			current.count++
			success = true
			state.mu.Unlock()
			break
		}
		wait := current.released
		state.mu.Unlock()
		if p.Lock.Action == "try" {
			break
		}
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return &Rows{columns: []string{"locked"}, values: [][]any{{success}}, index: -1, tag: pgconn.NewCommandTag("SELECT 1")}, nil
}
