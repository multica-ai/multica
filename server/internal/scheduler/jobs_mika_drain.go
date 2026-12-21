package scheduler

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/mikamigration"
)

// JobNameLegacyMikaDrain is the canonical scheduler job name written to
// sys_cron_executions during the M1 Mika removal transition.
const JobNameLegacyMikaDrain = "legacy_mika_drain"

// LegacyMikaDrainJob drains any legacy Mika agents (kind='user',
// system_key='mika') or onboarding messages ('onboarding_kickoff' /
// 'onboarding_opening') written by pre-upgrade server pods or late-committing
// transactions during a rolling deployment. Backed by partial indexes
// idx_agent_legacy_mika and idx_chat_message_legacy_onboarding, steady-state
// ticks execute two empty-index probes with zero writes.
func LegacyMikaDrainJob(pool *pgxpool.Pool) JobSpec {
	return JobSpec{
		Name:              JobNameLegacyMikaDrain,
		Cadence:           time.Minute,
		CatchUpMode:       CatchUpLatestOnly,
		CatchUpWindow:     time.Hour,
		RunTimeout:        4 * time.Minute,
		StaleTimeout:      5 * time.Minute,
		HeartbeatInterval: 30 * time.Second,
		AllowStaleReentry: true,
		MaxAttempts:       1,
		Scopes:            StaticScopes(ScopeGlobal),
		Handler: func(ctx context.Context, _ HandlerInput) (HandlerResult, error) {
			res, err := mikamigration.Hook(ctx, pool, mikamigration.HookOptions{})
			changed := res.AgentsGraduated + res.KickoffsDeleted + res.OpeningsConverted
			return HandlerResult{RowsAffected: changed}, err
		},
	}
}
