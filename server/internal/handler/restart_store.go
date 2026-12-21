package handler

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/redis/go-redis/v9"
)

// One lease per boot, one operation per owner/machine/workspace. The server
// derives the scope from the authorized runtime (including on WS), never from
// the heartbeat body. A legacy or managed heartbeat is a competing lease.
const (
	restartLeaseTTL   = 45 * time.Second
	restartQueueTTL   = 30 * time.Minute
	restartReceiptTTL = 5 * time.Minute
	restartRetention  = time.Hour
)

var errRestartConflict = errors.New("restart target or operation changed, refresh the machine")

func restartMachineKey(workspace, owner, daemon string) string {
	if workspace == "" || owner == "" || daemon == "" || managedDaemonProvider(daemon) != "" {
		return ""
	}
	return fmt.Sprintf("mul:restart:{%x}", sha256.Sum256([]byte(workspace+":"+owner+":"+daemon)))
}

func restartKey(rt db.AgentRuntime) string {
	return restartMachineKey(uuidToString(rt.WorkspaceID), uuidToString(rt.OwnerID), rt.DaemonID.String)
}

type restartBeat struct {
	key      string
	instance protocol.RestartInstance
}

func newRestartBeat(key string, instance *protocol.RestartInstance) restartBeat {
	beat := restartBeat{key: key}
	if instance != nil && validRestartInstance(*instance) {
		beat.instance = *instance
	}
	return beat
}

type restartSnapshot struct {
	Instance  *protocol.RestartInstance `json:"instance"`
	Ambiguous bool                      `json:"ambiguous"`
	Operation *restartOperation         `json:"operation"`
}

type restartOperation struct {
	ID           string                        `json:"id"`
	RuntimeID    string                        `json:"runtime_id"`
	WorkspaceID  string                        `json:"workspace_id"`
	Source       protocol.RestartInstance      `json:"source"`
	Status       string                        `json:"status"`
	UpdatedAt    time.Time                     `json:"updated_at"`
	Successor    *protocol.RestartInstance     `json:"successor,omitempty"`
	Registration *protocol.RestartRegistration `json:"registration,omitempty"`
}

// The receipt is private to the daemon handoff. Never serialize this wrapper
// into a user response or a heartbeat.
type restartRecord struct {
	OwnerID string
	Op      restartOperation
	Receipt string
}

func (op restartOperation) current(now time.Time) string {
	age := now.Sub(op.UpdatedAt)
	switch {
	case op.Status == "queued" && age >= restartQueueTTL:
		return "expired"
	case op.Status == "restarting" && age >= restartReceiptTTL:
		return "unconfirmed"
	default:
		return op.Status
	}
}

func (b restartBeat) offer(raw string, runtimeID string) *protocol.PendingRestart {
	if raw == "" || b.instance.ID == "" {
		return nil
	}
	var rec restartRecord
	if json.Unmarshal([]byte(raw), &rec) != nil {
		return nil
	}
	op := rec.Op
	if op.RuntimeID != runtimeID || !sameBoot(b.instance, op.Source) || op.current(time.Now()) != "queued" {
		return nil
	}
	return &protocol.PendingRestart{ID: op.ID, InstanceID: op.Source.ID, WorkspaceID: op.WorkspaceID, OwnerID: rec.OwnerID}
}

// RestartStore follows the update store's Redis / single-server split. The
// in-memory implementation keeps only the last two distinct boots: two
// recent boots are enough to reject an ambiguous target.
type RestartStore struct {
	rdb       redis.UniversalClient
	mu        sync.Mutex
	entries   map[string]*restartEntry
	nextSweep time.Time
}

type restartEntry struct {
	live        map[string]time.Time
	last        protocol.RestartInstance
	raw         string
	opUntil     time.Time
	retainUntil time.Time
}

func NewRestartStore(rdb redis.UniversalClient) *RestartStore {
	return &RestartStore{rdb: rdb, entries: make(map[string]*restartEntry)}
}

func (s *RestartStore) entry(key string, now time.Time) *restartEntry {
	if !now.Before(s.nextSweep) {
		for k, e := range s.entries {
			if !now.Before(e.retainUntil) {
				delete(s.entries, k)
			}
		}
		s.nextSweep = now.Add(time.Minute)
	}
	e := s.entries[key]
	if e == nil || !now.Before(e.retainUntil) {
		e = &restartEntry{live: map[string]time.Time{}, retainUntil: now.Add(restartLeaseTTL)}
		s.entries[key] = e
	}
	if !now.Before(e.opUntil) {
		e.raw = ""
	}
	for id, until := range e.live {
		if !now.Before(until) {
			delete(e.live, id)
		}
	}
	return e
}

// One bounded command in the existing heartbeat pipeline. Keep the two
// latest distinct boots and the latest load sample. Colocate all keys even
// in Cluster mode. No DB lookup or additional round trip on the hot path.
const restartHeartbeatLua = `
redis.call('ZADD', KEYS[1], ARGV[1], ARGV[2])
redis.call('ZREMRANGEBYRANK', KEYS[1], 0, -3)
redis.call('PEXPIRE', KEYS[1], ARGV[3])
redis.call('SET', KEYS[2], ARGV[4], 'PX', ARGV[3])
local op = redis.call('GET', KEYS[3])
if op and string.find(op, '"status":"queued"', 1, true) then return op end
return ''
`

func (b restartBeat) keys() []string {
	return []string{b.key + ":live", b.key + ":last", b.key + ":op"}
}

func (b restartBeat) queue(ctx context.Context, cmd redis.Cmdable) *redis.Cmd {
	raw, _ := json.Marshal(b.instance)
	return cmd.Eval(ctx, restartHeartbeatLua, b.keys(), time.Now().UnixMilli(), b.instance.ID, restartLeaseTTL.Milliseconds(), string(raw))
}

func (s *RestartStore) heartbeat(ctx context.Context, b restartBeat, runtimeID string, round *heartbeatRedisRound) *protocol.PendingRestart {
	if s == nil || b.key == "" {
		return nil
	}
	if s.rdb != nil {
		var cmd *redis.Cmd
		if round != nil {
			cmd = round.restart
		}
		if cmd == nil {
			cmd = b.queue(ctx, s.rdb)
		}
		raw, err := cmd.Text()
		if err != nil {
			return nil
		}
		return b.offer(raw, runtimeID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	e := s.entry(b.key, now)
	if len(e.live) >= 2 && e.last.ID != b.instance.ID {
		e.live = map[string]time.Time{e.last.ID: e.live[e.last.ID]}
	}
	e.last = b.instance
	e.live[b.instance.ID] = now.Add(restartLeaseTTL)
	if e.retainUntil.Before(now.Add(restartLeaseTTL)) {
		e.retainUntil = now.Add(restartLeaseTTL)
	}
	return b.offer(e.raw, runtimeID)
}

type restartChange func(*restartSnapshot, *restartRecord, time.Time) error

// Compare-and-set serializes cancel vs. start across replicas. Recheck
// uniqueness at the write itself, including after a long idle wait.
const restartCommitLua = `
if (redis.call('GET', KEYS[3]) or '') ~= ARGV[1] then return 0 end
if ARGV[4] ~= '' then
 local live = redis.call('ZRANGEBYSCORE', KEYS[1], ARGV[5], '+inf')
 if #live ~= 1 or live[1] ~= ARGV[4] or redis.call('GET',KEYS[2]) ~= ARGV[7] then return 0 end
end
if ARGV[6] ~= '' then redis.call('ZREM',KEYS[1],ARGV[6]) end
redis.call('SET',KEYS[3],ARGV[2],'EX',ARGV[3])
return 1
`

func (s *RestartStore) access(ctx context.Context, key string, change restartChange) (restartSnapshot, string, error) {
	var snap restartSnapshot
	var raw, last string
	var mem *restartEntry
	now := time.Now()
	keys := restartBeat{key: key}.keys()
	var count int
	if s.rdb != nil {
		pipe := s.rdb.Pipeline()
		op := pipe.Get(ctx, keys[2])
		sample := pipe.Get(ctx, keys[1])
		live := pipe.ZRangeByScore(ctx, keys[0], &redis.ZRangeBy{Min: fmt.Sprint(now.Add(-restartLeaseTTL).UnixMilli()), Max: "+inf"})
		_, _ = pipe.Exec(ctx)
		for _, cmd := range []redis.Cmder{op, sample, live} {
			if err := cmd.Err(); err != nil && !errors.Is(err, redis.Nil) {
				return snap, "", err
			}
		}
		raw, last = op.Val(), sample.Val()
		count = len(live.Val())
		var inst protocol.RestartInstance
		if count == 1 && json.Unmarshal([]byte(last), &inst) == nil && inst.ID != "" && live.Val()[0] == inst.ID {
			snap.Instance = &inst
		}
	} else {
		s.mu.Lock()
		defer s.mu.Unlock()
		mem = s.entry(key, now)
		raw = mem.raw
		count = len(mem.live)
		if inst := mem.last; count == 1 && inst.ID != "" && now.Before(mem.live[inst.ID]) {
			snap.Instance = &inst
		}
	}
	snap.Ambiguous = count > 1
	var record restartRecord
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &record); err != nil {
			return snap, "", err
		}
		snap.Operation = &record.Op
		record.Op.Status = record.Op.current(now)
	}
	if change == nil {
		return snap, "", nil
	}
	if err := change(&snap, &record, now); err != nil {
		return snap, "", err
	}
	snap.Operation = &record.Op
	data, err := json.Marshal(record)
	if err != nil {
		return snap, "", err
	}
	var require, retire string
	switch record.Op.Status {
	case "queued", "restarting":
		require = record.Op.Source.ID
	case "completed":
		retire = record.Op.Source.ID
	}
	if mem != nil {
		mem.raw = string(data)
		mem.opUntil = now.Add(restartRetention)
		mem.retainUntil = mem.opUntil
		if retire != "" {
			delete(mem.live, retire)
		}
	} else {
		ok, err := s.rdb.Eval(ctx, restartCommitLua, keys, raw, string(data), int(restartRetention.Seconds()), require, time.Now().Add(-restartLeaseTTL).UnixMilli(), retire, last).Int()
		if err != nil {
			return snap, "", err
		}
		if ok != 1 {
			return snap, "", errRestartConflict
		}
	}
	return snap, record.Receipt, nil
}
