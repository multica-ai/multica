package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/storage"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

const (
	// WorkspaceObjectPurgePasses is how many successful passes over a deleted
	// workspace's prefix settle its purge. The first runs right after the
	// delete commits; the second, workspaceObjectPurgeRedeleteDelay later,
	// reclaims an upload that was in flight during the delete and landed
	// after the first pass listed the prefix.
	WorkspaceObjectPurgePasses        = 2
	workspaceObjectPurgeRedeleteDelay = time.Hour
	// workspaceObjectPurgePassTimeout bounds one pass. A workspace with more
	// objects than one pass can delete is finished by later passes: what a
	// pass deleted stays deleted.
	workspaceObjectPurgePassTimeout = 5 * time.Minute
	// workspaceObjectPurgeLease outlives a pass, so a live worker never loses
	// its row to another replica; a crashed worker's row is reclaimed after it.
	workspaceObjectPurgeLease = 10 * time.Minute
	// Backoff for a failed pass: base << (attempts-1), capped.
	workspaceObjectPurgeBackoffBase = time.Minute
	workspaceObjectPurgeBackoffCap  = time.Hour
	workspaceObjectPurgeInterval    = time.Minute
	// workspaceObjectPurgeSweepLimit bounds the passes one worker round runs.
	workspaceObjectPurgeSweepLimit     = 10
	workspaceObjectPurgeReleaseTimeout = 5 * time.Second
)

// WorkspaceObjectPurger deletes every stored object of a deleted workspace.
// All of a workspace's objects live under storage.WorkspacePrefix — uploads,
// their thumbnails, source-context clones and channel media — so a purge
// deletes the prefix rather than tracking individual keys. The
// workspace_object_purge row written by the delete transaction is the durable
// intent: it is removed only after the final pass succeeds, so a crash or a
// storage failure after the delete commits is retried by Run.
//
// The final pass also deletes the workspace's leftover task_usage_hourly rows.
// The delete transaction does not wait on the usage rollup, so it can leave
// rows a running tick held, and a tick that overlapped it can write rows back
// after it commits. The final pass runs at least
// workspaceObjectPurgeRedeleteDelay after the commit, longer than the scheduler
// lets a tick run, so no tick writes the workspace's rows after it.
type WorkspaceObjectPurger struct {
	Queries *db.Queries
	Storage storage.PrefixStorage
	Logger  *slog.Logger

	// passTimeout is overridable for tests.
	passTimeout time.Duration
}

func (p *WorkspaceObjectPurger) logger() *slog.Logger {
	if p.Logger != nil {
		return p.Logger
	}
	return slog.Default()
}

// PurgeNow runs the first pass for a workspace whose delete just committed.
// It returns false when the purge is held by the worker or not due; any
// failure is left on the row for Run to retry.
func (p *WorkspaceObjectPurger) PurgeNow(ctx context.Context, workspaceID pgtype.UUID) bool {
	leaseToken := dbid.NewV7()
	row, err := p.Queries.ClaimWorkspaceObjectPurge(ctx, db.ClaimWorkspaceObjectPurgeParams{
		LeaseToken:  leaseToken,
		Lease:       pgInterval(workspaceObjectPurgeLease),
		WorkspaceID: workspaceID,
	})
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			p.logger().Warn("workspace object purge: claim failed", "workspace_id", util.UUIDToString(workspaceID), "error", err)
		}
		return false
	}
	return p.runPass(ctx, row, leaseToken)
}

// RunOnce runs up to workspaceObjectPurgeSweepLimit due passes and returns how
// many succeeded.
func (p *WorkspaceObjectPurger) RunOnce(ctx context.Context) int {
	succeeded := 0
	for i := 0; i < workspaceObjectPurgeSweepLimit && ctx.Err() == nil; i++ {
		leaseToken := dbid.NewV7()
		row, err := p.Queries.ClaimDueWorkspaceObjectPurge(ctx, db.ClaimDueWorkspaceObjectPurgeParams{
			LeaseToken: leaseToken,
			Lease:      pgInterval(workspaceObjectPurgeLease),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			break
		}
		if err != nil {
			if ctx.Err() == nil {
				p.logger().Warn("workspace object purge: claim failed", "error", err)
			}
			break
		}
		if p.runPass(ctx, row, leaseToken) {
			succeeded++
		}
	}
	return succeeded
}

// Run loops RunOnce until ctx ends. Started as its own goroutine from
// cmd/server so object-storage latency never delays another sweeper.
func (p *WorkspaceObjectPurger) Run(ctx context.Context) {
	ticker := time.NewTicker(workspaceObjectPurgeInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.RunOnce(ctx)
		}
	}
}

func (p *WorkspaceObjectPurger) runPass(ctx context.Context, row db.WorkspaceObjectPurge, leaseToken pgtype.UUID) bool {
	workspaceID := util.UUIDToString(row.WorkspaceID)
	timeout := p.passTimeout
	if timeout <= 0 {
		timeout = workspaceObjectPurgePassTimeout
	}
	final := int(row.PassesDone)+1 >= WorkspaceObjectPurgePasses
	passCtx, cancel := context.WithTimeout(ctx, timeout)
	deleted, err := storage.DeletePrefix(passCtx, p.Storage, storage.WorkspacePrefix(workspaceID))
	if err == nil && final {
		if usageErr := p.Queries.DeleteWorkspaceUsageRollupLeftovers(passCtx, row.WorkspaceID); usageErr != nil {
			err = fmt.Errorf("delete usage rollup leftovers: %w", usageErr)
		}
	}
	cancel()
	if err != nil {
		p.release(ctx, row, leaseToken, err)
		p.logger().Warn("workspace object purge: pass failed; will retry",
			"workspace_id", workspaceID, "deleted", deleted, "attempts", row.Attempts, "error", err)
		return false
	}

	// The settle write is detached from ctx: shutdown must not strand a
	// finished pass on its lease and repeat it after the lease expires.
	settleCtx, cancelSettle := context.WithTimeout(context.WithoutCancel(ctx), workspaceObjectPurgeReleaseTimeout)
	defer cancelSettle()
	var changed int64
	if final {
		changed, err = p.Queries.DeleteWorkspaceObjectPurge(settleCtx, db.DeleteWorkspaceObjectPurgeParams{
			WorkspaceID: row.WorkspaceID, LeaseToken: leaseToken,
		})
	} else {
		changed, err = p.Queries.AdvanceWorkspaceObjectPurge(settleCtx, db.AdvanceWorkspaceObjectPurgeParams{
			RedeleteDelay: pgInterval(workspaceObjectPurgeRedeleteDelay),
			WorkspaceID:   row.WorkspaceID, LeaseToken: leaseToken,
		})
	}
	if err != nil || changed != 1 {
		// The objects are gone either way; the row is retried and the next
		// pass finds an empty prefix.
		p.logger().Warn("workspace object purge: settle failed", "workspace_id", workspaceID, "changed", changed, "error", err)
		return false
	}
	p.logger().Info("workspace object purge: pass completed",
		"workspace_id", workspaceID, "pass", row.PassesDone+1, "deleted", deleted)
	return true
}

// release stamps the retry backoff. Like the settle write it is detached from
// ctx: a pass stopped by shutdown must still record its backoff.
func (p *WorkspaceObjectPurger) release(ctx context.Context, row db.WorkspaceObjectPurge, leaseToken pgtype.UUID, cause error) {
	backoff := workspaceObjectPurgeBackoffBase << min(max(row.Attempts-1, 0), 10)
	if backoff > workspaceObjectPurgeBackoffCap {
		backoff = workspaceObjectPurgeBackoffCap
	}
	releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), workspaceObjectPurgeReleaseTimeout)
	defer cancel()
	if _, err := p.Queries.ReleaseWorkspaceObjectPurge(releaseCtx, db.ReleaseWorkspaceObjectPurgeParams{
		Backoff:     pgInterval(backoff),
		LastError:   pgtype.Text{String: fmt.Sprint(cause), Valid: true},
		WorkspaceID: row.WorkspaceID,
		LeaseToken:  leaseToken,
	}); err != nil {
		p.logger().Warn("workspace object purge: failed to record retry backoff",
			"workspace_id", util.UUIDToString(row.WorkspaceID), "error", err)
	}
}
