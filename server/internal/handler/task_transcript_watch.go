package handler

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/redis/go-redis/v9"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// TaskTranscriptWatch remembers which running tasks someone has opened, so
// the server can tell the daemon how often to report each task's transcript
// (MUL-11279). A live transcript only matters while someone is reading it,
// and every client loads GET /api/tasks/{taskId}/messages when it opens a run
// and again when its window regains focus, so that read is the signal.
type TaskTranscriptWatch interface {
	// Watch records that someone is reading the task's transcript.
	Watch(ctx context.Context, taskID string) error
	// Watched reports whether someone read it within the watch window.
	Watched(ctx context.Context, taskID string) (bool, error)
}

const (
	// taskTranscriptWatchTTL is how long one read keeps a task on the fast
	// interval. A reader that keeps the window focused longer without
	// reloading drops to the slow interval until the next load.
	taskTranscriptWatchTTL = 10 * time.Minute
	// taskTranscriptWatchLoadTimeout caps what the lookup adds to a report
	// when Redis is slow; the report then answers with the fast interval.
	taskTranscriptWatchLoadTimeout = 300 * time.Millisecond
	// taskTranscriptWatchWriteTimeout caps Watch on the read path.
	taskTranscriptWatchWriteTimeout = time.Second

	taskTranscriptWatchKeyPrefix = "mul:task_transcript_watch:"

	// taskMessageFastFlushInterval is the daemon's own default, kept for
	// every run someone is reading.
	taskMessageFastFlushInterval = 150 * time.Millisecond
	// DefaultTaskMessageSlowFlushInterval is sent for runs nobody is reading.
	DefaultTaskMessageSlowFlushInterval = 2 * time.Second
)

// RedisTaskTranscriptWatch shares watch marks across API replicas: the read
// and the daemon's next report rarely land on the same one.
type RedisTaskTranscriptWatch struct {
	rdb redis.UniversalClient
	ttl time.Duration
}

func NewRedisTaskTranscriptWatch(rdb redis.UniversalClient) *RedisTaskTranscriptWatch {
	return &RedisTaskTranscriptWatch{rdb: rdb, ttl: taskTranscriptWatchTTL}
}

func taskTranscriptWatchKey(taskID string) string {
	return taskTranscriptWatchKeyPrefix + taskID
}

func (s *RedisTaskTranscriptWatch) Watch(ctx context.Context, taskID string) error {
	if err := s.rdb.Set(ctx, taskTranscriptWatchKey(taskID), "1", s.ttl).Err(); err != nil {
		return fmt.Errorf("watch task transcript: %w", err)
	}
	return nil
}

func (s *RedisTaskTranscriptWatch) Watched(ctx context.Context, taskID string) (bool, error) {
	n, err := s.rdb.Exists(ctx, taskTranscriptWatchKey(taskID)).Result()
	if err != nil {
		return false, fmt.Errorf("load task transcript watch: %w", err)
	}
	return n > 0, nil
}

// taskMessageSlowFlushInterval is the report interval for runs nobody is
// reading.
func (h *Handler) taskMessageSlowFlushInterval() time.Duration {
	if h.TaskMessageSlowFlushInterval > 0 {
		return h.TaskMessageSlowFlushInterval
	}
	return DefaultTaskMessageSlowFlushInterval
}

// watchTaskTranscript marks a running task as read. Nothing reads the mark of
// a finished run (it reports nothing more), of a chat run (always live), or of
// any run while the slow interval is set no longer than the live one.
func (h *Handler) watchTaskTranscript(ctx context.Context, task db.AgentTaskQueue) {
	if h.TaskTranscriptWatch == nil || isTerminalTaskStatus(task.Status) || task.ChatSessionID.Valid ||
		h.taskMessageSlowFlushInterval() <= taskMessageFastFlushInterval {
		return
	}
	watchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), taskTranscriptWatchWriteTimeout)
	defer cancel()
	if err := h.TaskTranscriptWatch.Watch(watchCtx, uuidToString(task.ID)); err != nil {
		// The run keeps its current interval and the next read marks it again.
		slog.Debug("task transcript watch failed", "task_id", uuidToString(task.ID), "error", err)
	}
}

// TaskTranscriptWatchRefreshInterval is how often a replica renews the watch
// mark of the runs its clients are subscribed to: well inside the mark's TTL,
// so a subscribed reader never loses it.
const TaskTranscriptWatchRefreshInterval = taskTranscriptWatchTTL / 2

// WatchSubscribedTaskTranscripts renews the watch mark of each run a client on
// this replica is subscribed to. A subscription is a reader who is there now;
// a transcript read only says someone opened the run in the last ten minutes,
// so a reader who kept one window open longer would drop to the slow interval.
func (h *Handler) WatchSubscribedTaskTranscripts(ctx context.Context, taskIDs []string) {
	if h.TaskTranscriptWatch == nil || h.taskMessageSlowFlushInterval() <= taskMessageFastFlushInterval {
		return
	}
	for _, taskID := range taskIDs {
		watchCtx, cancel := context.WithTimeout(ctx, taskTranscriptWatchWriteTimeout)
		err := h.TaskTranscriptWatch.Watch(watchCtx, taskID)
		cancel()
		if err != nil {
			// The next round tries again, well before the mark expires.
			slog.Debug("task transcript watch refresh failed", "task_id", taskID, "error", err)
		}
	}
}

// taskMessageFlushInterval is how often the daemon should report this run's
// transcript from now on. ok is false when the server has no say: without a
// watch store it cannot tell a run someone is reading from one nobody is, so
// the daemon keeps its own default.
func (h *Handler) taskMessageFlushInterval(ctx context.Context, task db.GetTaskMessageReportTargetRow) (time.Duration, bool) {
	if h.TaskTranscriptWatch == nil {
		return 0, false
	}
	slow := h.taskMessageSlowFlushInterval()
	// A chat reply streams to someone waiting for it. A slow interval no
	// longer than the live one turns the slow tier off; that is the rollback
	// setting, so it must not depend on Redis either.
	if task.ChatSessionID.Valid || slow <= taskMessageFastFlushInterval {
		return taskMessageFastFlushInterval, true
	}
	loadCtx, cancel := context.WithTimeout(ctx, taskTranscriptWatchLoadTimeout)
	defer cancel()
	watched, err := h.TaskTranscriptWatch.Watched(loadCtx, uuidToString(task.ID))
	if err != nil {
		// Debug only: this runs on every report. A run whose watch cannot be
		// read keeps the live interval rather than going quiet on a reader.
		slog.Debug("task transcript watch load failed", "task_id", uuidToString(task.ID), "error", err)
		return taskMessageFastFlushInterval, true
	}
	if watched {
		return taskMessageFastFlushInterval, true
	}
	return slow, true
}

// taskMessageID derives the id of a message its reporter keyed. The key is
// task scoped, so a retried batch the server already committed inserts
// nothing. Daemons key each message with a UUIDv7 minted when they sealed it;
// its time prefix carries over so these ids stay time ordered like the
// server-minted ones, which keeps inserts at the end of the primary key index
// (#7220). Any other key, such as a provider event id, derives as before.
func taskMessageID(taskID pgtype.UUID, key string) uuid.UUID {
	id := uuid.NewSHA1(uuid.UUID(taskID.Bytes), []byte(key))
	if k, err := uuid.Parse(key); err == nil && k.Version() == 7 {
		copy(id[:6], k[:6])
		id[6] = 0x70 | id[6]&0x0f
	}
	return id
}
