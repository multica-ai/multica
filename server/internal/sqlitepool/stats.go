//go:build personal

package pgxpool

import (
	"database/sql"
	"time"
)

type Stat struct{ value sql.DBStats }

func (p *Pool) Stat() *Stat                         { return &Stat{p.db.Stats()} }
func (s *Stat) AcquireCount() int64                 { return s.value.WaitCount }
func (s *Stat) AcquireDuration() time.Duration      { return s.value.WaitDuration }
func (s *Stat) AcquiredConns() int32                { return int32(s.value.InUse) }
func (s *Stat) CanceledAcquireCount() int64         { return 0 }
func (s *Stat) ConstructingConns() int32            { return 0 }
func (s *Stat) EmptyAcquireCount() int64            { return s.value.WaitCount }
func (s *Stat) EmptyAcquireWaitTime() time.Duration { return s.value.WaitDuration }
func (s *Stat) IdleConns() int32                    { return int32(s.value.Idle) }
func (s *Stat) MaxConns() int32                     { return int32(s.value.MaxOpenConnections) }
func (s *Stat) MaxIdleDestroyCount() int64          { return s.value.MaxIdleClosed }
func (s *Stat) MaxLifetimeDestroyCount() int64      { return s.value.MaxLifetimeClosed }
func (s *Stat) NewConnsCount() int64                { return int64(s.value.OpenConnections) }
func (s *Stat) TotalConns() int32                   { return int32(s.value.OpenConnections) }
