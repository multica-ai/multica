package publicmcp

import (
	"context"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	// AuditRetentionDays is the rolling window retained and surfaced for MCP
	// audit log entries.
	AuditRetentionDays = 30

	AuditStatusOK          = "ok"
	AuditStatusError       = "error"
	AuditStatusScopeDenied = "scope_denied"

	auditChannelSize     = 1024
	auditBatchSize       = 50
	auditFlushInterval   = 500 * time.Millisecond
	auditShutdownTimeout = 3 * time.Second
	auditWriteTimeout    = 5 * time.Second

	auditPruneInterval   = 6 * time.Hour
	auditPruneInitialLag = 2 * time.Minute
	auditPruneBatchLimit = 5000

	maxAuditClientNameRunes   = 100
	maxAuditMethodRunes       = 64
	maxAuditTargetRunes       = 256
	maxAuditErrorCodeRunes    = 64
	maxAuditErrorMessageRunes = 300
)

var sensitiveTokenPattern = regexp.MustCompile(`(?i)\b(?:bearer\s+[^\s"']+|(?:moa|mor|mul|mat|mocd|mocs)_[A-Za-z0-9._-]+)`)

// AuditEvent is a sanitized external MCP call record. It intentionally omits
// raw request/response payloads and credentials.
type AuditEvent struct {
	WorkspaceID  string
	UserID       string
	AuthType     string // "oauth" | "pat"
	CredentialID string // grant_id or pat_id (optional UUID)
	ClientName   string
	Method       string // "tools/call" | "resources/read" | "resources/list"
	Target       string // tool name or resource URI
	Status       string // "ok" | "error" | "scope_denied"
	ErrorCode    string
	ErrorMessage string
	DurationMS   int32
	CreatedAt    time.Time
}

// AuditRecorder persists sanitized MCP audit events.
type AuditRecorder interface {
	Record(ev AuditEvent)
}

// AuditWriter batches MCP audit log inserts asynchronously so the public MCP
// request path is never blocked by Postgres latency.
type AuditWriter struct {
	pool    *pgxpool.Pool
	queries *db.Queries

	ch      chan AuditEvent
	done    chan struct{}
	started atomic.Bool
	dropped atomic.Int64

	startOnce sync.Once
}

// NewAuditWriter constructs an asynchronous batched AuditWriter.
// Returns nil when pool is nil.
func NewAuditWriter(pool *pgxpool.Pool, queries *db.Queries) *AuditWriter {
	if pool == nil {
		return nil
	}
	return &AuditWriter{
		pool:    pool,
		queries: queries,
		ch:      make(chan AuditEvent, auditChannelSize),
		done:    make(chan struct{}),
	}
}

// Record enqueues ev without blocking. If the buffer is full the event is
// dropped and logged so external MCP calls never stall.
func (w *AuditWriter) Record(ev AuditEvent) {
	if w == nil {
		return
	}
	sanitized, ok := sanitizeAuditEvent(ev)
	if !ok {
		return
	}
	select {
	case w.ch <- sanitized:
	default:
		n := w.dropped.Add(1)
		if n == 1 || n%100 == 0 {
			slog.Warn("publicmcp: audit buffer full, dropping event", "dropped_total", n)
		}
	}
}

// Start launches the background batch writer goroutine. Safe to call at most
// once; cancels cleanly when ctx is cancelled and flushes remaining buffered
// entries before exiting.
func (w *AuditWriter) Start(ctx context.Context) {
	if w == nil {
		return
	}
	w.startOnce.Do(func() {
		w.started.Store(true)
		go w.run(ctx)
	})
}

// WaitWithTimeout waits up to timeout for the background writer to finish
// draining after ctx cancellation.
func (w *AuditWriter) WaitWithTimeout(timeout time.Duration) bool {
	if w == nil || !w.started.Load() {
		return true
	}
	select {
	case <-w.done:
		return true
	case <-time.After(timeout):
		return false
	}
}

func (w *AuditWriter) run(ctx context.Context) {
	defer close(w.done)
	ticker := time.NewTicker(auditFlushInterval)
	defer ticker.Stop()

	batch := make([]AuditEvent, 0, auditBatchSize)
	flush := func(flushCtx context.Context) {
		if len(batch) == 0 {
			return
		}
		if err := w.insertBatch(flushCtx, batch); err != nil {
			slog.Warn("publicmcp: failed to flush audit batch", "count", len(batch), "error", err)
		}
		batch = batch[:0]
	}

	for {
		select {
		case ev := <-w.ch:
			batch = append(batch, ev)
			if len(batch) >= auditBatchSize {
				fctx, cancel := context.WithTimeout(ctx, auditWriteTimeout)
				flush(fctx)
				cancel()
			}
		case <-ticker.C:
			if len(batch) > 0 {
				fctx, cancel := context.WithTimeout(ctx, auditWriteTimeout)
				flush(fctx)
				cancel()
			}
		case <-ctx.Done():
			for {
				select {
				case ev := <-w.ch:
					batch = append(batch, ev)
					if len(batch) >= auditBatchSize {
						fctx, cancel := context.WithTimeout(context.Background(), auditShutdownTimeout)
						flush(fctx)
						cancel()
					}
				default:
					if len(batch) > 0 {
						fctx, cancel := context.WithTimeout(context.Background(), auditShutdownTimeout)
						flush(fctx)
						cancel()
					}
					return
				}
			}
		}
	}
}

func (w *AuditWriter) insertBatch(ctx context.Context, events []AuditEvent) error {
	const insertSQL = `INSERT INTO mcp_audit_log (
		workspace_id, user_id, auth_type, credential_id, client_name,
		method, target, status, error_code, error_message, duration_ms, created_at
	) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`

	pgBatch := &pgx.Batch{}
	queued := 0
	for _, ev := range events {
		wsUUID, err := util.ParseUUID(ev.WorkspaceID)
		if err != nil {
			continue
		}
		userUUID, err := util.ParseUUID(ev.UserID)
		if err != nil {
			continue
		}
		var credUUID pgtype.UUID
		if ev.CredentialID != "" {
			if parsed, err := util.ParseUUID(ev.CredentialID); err == nil {
				credUUID = parsed
			}
		}
		pgBatch.Queue(insertSQL,
			wsUUID,
			userUUID,
			ev.AuthType,
			credUUID,
			ev.ClientName,
			ev.Method,
			ev.Target,
			ev.Status,
			ev.ErrorCode,
			ev.ErrorMessage,
			ev.DurationMS,
			ev.CreatedAt,
		)
		queued++
	}
	if queued == 0 {
		return nil
	}

	br := w.pool.SendBatch(ctx, pgBatch)
	var firstErr error
	for i := 0; i < queued; i++ {
		if _, err := br.Exec(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if closeErr := br.Close(); closeErr != nil && firstErr == nil {
		firstErr = closeErr
	}
	return firstErr
}

// RunRetentionSweeper periodically prunes mcp_audit_log rows older than
// AuditRetentionDays in bounded batches to avoid long table locks.
func (w *AuditWriter) RunRetentionSweeper(ctx context.Context) {
	if w == nil || w.queries == nil {
		return
	}
	timer := time.NewTimer(auditPruneInitialLag)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			w.pruneOnce(ctx)
			timer.Reset(auditPruneInterval)
		}
	}
}

func (w *AuditWriter) pruneOnce(ctx context.Context) {
	cutoff := pgtype.Timestamptz{
		Time:  time.Now().UTC().Add(-AuditRetentionDays * 24 * time.Hour),
		Valid: true,
	}
	var totalDeleted int64
	for {
		pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		deleted, err := w.queries.PruneOldMCPAuditLogs(pctx, db.PruneOldMCPAuditLogsParams{
			Cutoff:     cutoff,
			BatchLimit: auditPruneBatchLimit,
		})
		cancel()
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("publicmcp: audit log retention prune failed", "error", err)
			}
			return
		}
		totalDeleted += deleted
		if deleted < auditPruneBatchLimit {
			break
		}
	}
	if totalDeleted > 0 {
		slog.Info("publicmcp: pruned expired audit logs", "deleted", totalDeleted, "retention_days", AuditRetentionDays)
	}
}

// SyncAuditRecorder writes MCP audit logs synchronously through *db.Queries.
// Used when NewRouter is constructed in tests without a main() worker loop.
type SyncAuditRecorder struct {
	queries *db.Queries
}

// NewSyncAuditRecorder creates a synchronous AuditRecorder backed by queries.
func NewSyncAuditRecorder(queries *db.Queries) *SyncAuditRecorder {
	if queries == nil {
		return nil
	}
	return &SyncAuditRecorder{queries: queries}
}

func (r *SyncAuditRecorder) Record(ev AuditEvent) {
	if r == nil || r.queries == nil {
		return
	}
	sanitized, ok := sanitizeAuditEvent(ev)
	if !ok {
		return
	}
	wsUUID, err := util.ParseUUID(sanitized.WorkspaceID)
	if err != nil {
		return
	}
	userUUID, err := util.ParseUUID(sanitized.UserID)
	if err != nil {
		return
	}
	var credUUID pgtype.UUID
	if sanitized.CredentialID != "" {
		if parsed, err := util.ParseUUID(sanitized.CredentialID); err == nil {
			credUUID = parsed
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), auditWriteTimeout)
	defer cancel()
	if err := r.queries.InsertMCPAuditLog(ctx, db.InsertMCPAuditLogParams{
		WorkspaceID:  wsUUID,
		UserID:       userUUID,
		AuthType:     sanitized.AuthType,
		CredentialID: credUUID,
		ClientName:   sanitized.ClientName,
		Method:       sanitized.Method,
		Target:       sanitized.Target,
		Status:       sanitized.Status,
		ErrorCode:    sanitized.ErrorCode,
		ErrorMessage: sanitized.ErrorMessage,
		DurationMs:   sanitized.DurationMS,
		CreatedAt:    pgtype.Timestamptz{Time: sanitized.CreatedAt, Valid: true},
	}); err != nil {
		slog.Warn("publicmcp: sync audit insert failed", "error", err)
	}
}

func sanitizeAuditEvent(ev AuditEvent) (AuditEvent, bool) {
	ev.WorkspaceID = strings.TrimSpace(ev.WorkspaceID)
	ev.UserID = strings.TrimSpace(ev.UserID)
	if ev.WorkspaceID == "" || ev.UserID == "" {
		return AuditEvent{}, false
	}
	if ev.AuthType != "oauth" && ev.AuthType != "pat" {
		ev.AuthType = "pat"
	}
	switch ev.Status {
	case AuditStatusOK, AuditStatusError, AuditStatusScopeDenied:
	default:
		ev.Status = AuditStatusError
	}
	ev.ClientName = truncateRunes(cleanSingleLine(ev.ClientName), maxAuditClientNameRunes)
	ev.Method = truncateRunes(cleanSingleLine(ev.Method), maxAuditMethodRunes)
	if ev.Method == "" {
		return AuditEvent{}, false
	}
	ev.Target = truncateRunes(cleanSingleLine(ev.Target), maxAuditTargetRunes)
	ev.ErrorCode = truncateRunes(cleanSingleLine(ev.ErrorCode), maxAuditErrorCodeRunes)
	ev.ErrorMessage = truncateRunes(redactSensitive(cleanSingleLine(ev.ErrorMessage)), maxAuditErrorMessageRunes)
	if ev.DurationMS < 0 {
		ev.DurationMS = 0
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	} else {
		ev.CreatedAt = ev.CreatedAt.UTC()
	}
	return ev, true
}

func redactSensitive(s string) string {
	if s == "" {
		return ""
	}
	return sensitiveTokenPattern.ReplaceAllString(s, "[redacted]")
}

func cleanSingleLine(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := false
	for _, r := range s {
		if r == '\r' || r == '\n' || r == '\t' || r < 0x20 || r == 0x7f {
			if !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		b.WriteRune(r)
		lastSpace = r == ' '
	}
	return strings.TrimSpace(b.String())
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}

func classifyAuditError(errMsg string) string {
	lower := strings.ToLower(errMsg)
	switch {
	case strings.Contains(lower, "requires mcp:write"):
		return "scope_denied"
	case strings.Contains(lower, "unknown tool"):
		return "unknown_tool"
	case strings.Contains(lower, "api error (403)"):
		return "forbidden"
	case strings.Contains(lower, "api error (404)") || strings.Contains(lower, "not found"):
		return "not_found"
	case strings.Contains(lower, "api error (429)"):
		return "rate_limited"
	case strings.Contains(lower, "api error (400)") || strings.Contains(lower, "api error (422)") ||
		strings.Contains(lower, "invalid") || strings.Contains(lower, "required"):
		return "invalid_params"
	case strings.Contains(lower, "locked to workspace") || strings.Contains(lower, "accessible workspaces"):
		return "workspace_mismatch"
	default:
		return "tool_error"
	}
}
