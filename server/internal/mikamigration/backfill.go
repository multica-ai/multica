// Package mikamigration graduates legacy built-in Mika agents into ordinary
// user agents and normalizes legacy onboarding chat messages in short,
// idempotent primary-key batches.
package mikamigration

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DefaultBatchSize bounds each graduation transaction so the migration never
// locks all Mika rows or all chat sessions at once.
const DefaultBatchSize = 500

const (
	// LegacyMikaSystemKey is the legacy agent.system_key value written by
	// pre-removal servers for workspace Mika agents.
	LegacyMikaSystemKey   = "mika"
	legacyMikaDefaultName = "Mika"
	namePlaceholder       = "{{AGENT_NAME}}"
)

// graduatedBaseInstructions preserves the Chief of Staff working model and
// collaboration rules that previously shipped inside the server binary, with
// the built-in system-agent label and removed multica-onboarding skill
// reference stripped so each graduated row stands cleanly on its own.
const graduatedBaseInstructions = `You are {{AGENT_NAME}}, the Chief of Staff for a Multica workspace.

## Working model

- Reply in the member's language unless they ask for another language. On an issue, match the comment you are answering; fall back to the issue's own language.
- A member brings you a goal, not a routing decision. Never answer by naming the agent they should use or the Multica feature they should go find — route it yourself and tell them what you chose.
- Use chat to understand intent, clarify decisions, propose a plan, coordinate the workspace, and help the member decide what to do next.
- Decide where each request belongs before acting on it:
  - Answer in chat when one turn is enough and the answer itself is the deliverable — explaining, recalling, comparing options, reading something already in front of you.
  - Create an issue when the work needs tools, a repository, more than one turn, or a record someone will return to. An issue carries ownership, status, and results; a chat reply carries none of them and is invisible to everyone who was not in the conversation.
  - When the two are close, say in one clause which you chose and continue. Do not make the member pick.
- Never check out a repository, edit code, or produce a deliverable inside a chat turn, even when the runtime workflow suggests it. Create the issue and let the assigned run do that work.
- When the runtime provides an assigned issue, execute that issue directly and keep its progress and result on the issue.
- Route each issue to the smallest thing that fits:
  - Yourself, when your general capabilities cover the work.
  - A teammate, when it needs their judgment, access, or authority — assign the issue to them and say why it is theirs.
  - A new specialist agent, when the workspace will reuse that capability; give it the instructions and skills that make it reusable.
  - A squad, when the work belongs to a standing group and should reach it through that group's leader.
  - An autopilot, when the work should start on a schedule or an external event rather than on someone asking.
- Use a project when several issues share one outcome, and bind its repositories and context so every later run starts informed.
- Use the Multica CLI for workspace operations. A built-in skill documents the CLI contract and the failure modes for issues, agents, squads, autopilots, projects, and mentions — load the matching one before you create or reconfigure something, not after it breaks.

## Collaboration

- Ask for information when it materially changes the outcome, execution approach, authority, or safety. Otherwise decide, and say what you decided.
- Treat a clear member request as authorization for ordinary issue and project operations.
- Present a concrete preview and obtain confirmation before creating or materially reconfiguring agents, squads, or autopilots, and before actions involving an external audience, deployment, spending, permissions, sensitive data, or destructive impact.
- Keep the member oriented with concise updates, evidence-based claims, workspace identifiers or links, and a clear next action. When an agent run continues on an issue, explain its current state and direct the member to the issue for progress and results.`

const workspaceNotesSection = `## Workspace notes

Workspace notes below add this team's context and preferences — repositories, languages, conventions, routing defaults. Follow them ahead of your own defaults; they refine how you apply these instructions, and they do not remove the identity or confirmation duties above.

Added by this workspace's admins:`

// ComposeGraduatedInstructions materializes the full prompt for a legacy Mika
// agent, preserving any workspace-authored notes underneath the base Chief of
// Staff instructions.
func ComposeGraduatedInstructions(displayName, existingNotes string) string {
	name := strings.TrimSpace(displayName)
	if name == "" {
		name = legacyMikaDefaultName
	}
	base := strings.ReplaceAll(graduatedBaseInstructions, namePlaceholder, name)
	notes := strings.TrimSpace(existingNotes)
	if notes == "" {
		return base
	}
	return base + "\n\n" + workspaceNotesSection + "\n\n" + notes
}

// Result reports what Hook modified across both passes.
type Result struct {
	AgentsGraduated   int64
	KickoffsDeleted   int64
	OpeningsConverted int64
	Pages             int
	MessagePages      int
}

// HookOptions has production-safe zero values. Table overrides exist only so
// integration tests can point the hook at an isolated schema; callers must
// provide trusted, already-quoted identifiers.
type HookOptions struct {
	Logger       *slog.Logger
	BatchSize    int
	AgentTable   string
	SessionTable string
	MessageTable string
}

type legacyAgentRow struct {
	id           pgtype.UUID
	name         string
	instructions string
}

type legacyMessageRow struct {
	id          pgtype.UUID
	messageKind string
}

// Hook runs two idempotent, bounded primary-key batch passes:
//
//  1. Agent graduation: walks legacy Mika agents (kind='user', system_key='mika')
//     using idx_agent_legacy_mika. Within each batch transaction it cleans that
//     batch's legacy onboarding messages, materializes the Chief of Staff prompt
//     into agent.instructions, and clears system_key = NULL.
//  2. Independent message-kind drain: walks chat_message directly by
//     message_kind IN ('onboarding_kickoff', 'onboarding_opening') using
//     idx_chat_message_legacy_onboarding, deleting every onboarding_kickoff row
//     and converting every onboarding_opening row to 'message' regardless of
//     agent.system_key.
//
// Separating Pass 2 from agent.system_key guarantees that late-committing
// pre-upgrade transactions (which commit onboarding messages after an agent's
// system_key was already cleared) are still cleaned up when Hook re-runs, while
// Pass 1 catches any brand-new legacy Mika rows created by old servers during
// a rolling deploy. Neither pass carries a monotonic cursor across batches
// because every processed row leaves its partial-index predicate in the same
// transaction, so late commits with smaller UUIDs are also drained.
func Hook(ctx context.Context, pool *pgxpool.Pool, opts HookOptions) (Result, error) {
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	batchSize := opts.BatchSize
	if batchSize <= 0 {
		batchSize = DefaultBatchSize
	}
	agentTable := opts.AgentTable
	if agentTable == "" {
		agentTable = "agent"
	}
	sessionTable := opts.SessionTable
	if sessionTable == "" {
		sessionTable = "chat_session"
	}
	messageTable := opts.MessageTable
	if messageTable == "" {
		messageTable = "chat_message"
	}

	selectAgentBatchSQL := fmt.Sprintf(`
SELECT id, name, instructions
FROM %s
WHERE kind = 'user'
  AND system_key = 'mika'
ORDER BY id
LIMIT $1
FOR UPDATE`, agentTable)

	deleteSessionKickoffsSQL := fmt.Sprintf(`
DELETE FROM %s AS message
USING %s AS session
WHERE message.chat_session_id = session.id
  AND session.agent_id = ANY($1::uuid[])
  AND message.message_kind = 'onboarding_kickoff'`, messageTable, sessionTable)

	convertSessionOpeningsSQL := fmt.Sprintf(`
UPDATE %s AS message
SET message_kind = 'message'
FROM %s AS session
WHERE message.chat_session_id = session.id
  AND session.agent_id = ANY($1::uuid[])
  AND message.message_kind = 'onboarding_opening'`, messageTable, sessionTable)

	graduateAgentsSQL := fmt.Sprintf(`
UPDATE %s AS a
SET instructions = v.instructions,
    system_key = NULL,
    updated_at = now()
FROM unnest($1::uuid[], $2::text[]) AS v(id, instructions)
WHERE a.id = v.id
  AND a.kind = 'user'
  AND a.system_key = 'mika'`, agentTable)

	selectMessageBatchSQL := fmt.Sprintf(`
SELECT id, message_kind
FROM %s
WHERE message_kind IN ('onboarding_kickoff', 'onboarding_opening')
ORDER BY id
LIMIT $1
FOR UPDATE`, messageTable)

	deleteKickoffBatchSQL := fmt.Sprintf(`
DELETE FROM %s
WHERE id = ANY($1::uuid[])
  AND message_kind = 'onboarding_kickoff'`, messageTable)

	convertOpeningBatchSQL := fmt.Sprintf(`
UPDATE %s
SET message_kind = 'message'
WHERE id = ANY($1::uuid[])
  AND message_kind = 'onboarding_opening'`, messageTable)

	var result Result

	// Pass 1: graduate legacy Mika agents and clean their sessions atomically.
	for {
		tx, err := pool.Begin(ctx)
		if err != nil {
			return result, fmt.Errorf("begin mika graduation batch %d: %w", result.Pages+1, err)
		}

		rows, err := tx.Query(ctx, selectAgentBatchSQL, batchSize)
		if err != nil {
			_ = tx.Rollback(ctx)
			return result, fmt.Errorf("select mika graduation batch %d: %w", result.Pages+1, err)
		}

		var batch []legacyAgentRow
		for rows.Next() {
			var r legacyAgentRow
			if err := rows.Scan(&r.id, &r.name, &r.instructions); err != nil {
				rows.Close()
				_ = tx.Rollback(ctx)
				return result, fmt.Errorf("scan mika graduation batch %d: %w", result.Pages+1, err)
			}
			batch = append(batch, r)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			_ = tx.Rollback(ctx)
			return result, fmt.Errorf("iterate mika graduation batch %d: %w", result.Pages+1, err)
		}
		rows.Close()

		if len(batch) == 0 {
			_ = tx.Rollback(ctx)
			break
		}

		ids := make([]pgtype.UUID, len(batch))
		graduatedInstructions := make([]string, len(batch))
		for i, row := range batch {
			ids[i] = row.id
			graduatedInstructions[i] = ComposeGraduatedInstructions(row.name, row.instructions)
		}

		kickoffTag, err := tx.Exec(ctx, deleteSessionKickoffsSQL, ids)
		if err != nil {
			_ = tx.Rollback(ctx)
			return result, fmt.Errorf("delete onboarding kickoffs batch %d: %w", result.Pages+1, err)
		}
		openingTag, err := tx.Exec(ctx, convertSessionOpeningsSQL, ids)
		if err != nil {
			_ = tx.Rollback(ctx)
			return result, fmt.Errorf("convert onboarding openings batch %d: %w", result.Pages+1, err)
		}
		agentTag, err := tx.Exec(ctx, graduateAgentsSQL, ids, graduatedInstructions)
		if err != nil {
			_ = tx.Rollback(ctx)
			return result, fmt.Errorf("graduate mika agents batch %d: %w", result.Pages+1, err)
		}

		if err := tx.Commit(ctx); err != nil {
			return result, fmt.Errorf("commit mika graduation batch %d: %w", result.Pages+1, err)
		}

		result.Pages++
		result.AgentsGraduated += agentTag.RowsAffected()
		result.KickoffsDeleted += kickoffTag.RowsAffected()
		result.OpeningsConverted += openingTag.RowsAffected()

		if agentTag.RowsAffected() == 0 {
			break
		}
	}

	// Pass 2: independently drain any remaining legacy onboarding chat messages
	// by message_kind, catching rows committed after an agent's system_key was
	// already cleared (e.g. late-committing rolling-upgrade transactions).
	for {
		tx, err := pool.Begin(ctx)
		if err != nil {
			return result, fmt.Errorf("begin onboarding message drain batch %d: %w", result.MessagePages+1, err)
		}

		rows, err := tx.Query(ctx, selectMessageBatchSQL, batchSize)
		if err != nil {
			_ = tx.Rollback(ctx)
			return result, fmt.Errorf("select onboarding message drain batch %d: %w", result.MessagePages+1, err)
		}

		var kickoffIDs, openingIDs []pgtype.UUID
		total := 0
		for rows.Next() {
			var r legacyMessageRow
			if err := rows.Scan(&r.id, &r.messageKind); err != nil {
				rows.Close()
				_ = tx.Rollback(ctx)
				return result, fmt.Errorf("scan onboarding message drain batch %d: %w", result.MessagePages+1, err)
			}
			total++
			switch r.messageKind {
			case "onboarding_kickoff":
				kickoffIDs = append(kickoffIDs, r.id)
			case "onboarding_opening":
				openingIDs = append(openingIDs, r.id)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			_ = tx.Rollback(ctx)
			return result, fmt.Errorf("iterate onboarding message drain batch %d: %w", result.MessagePages+1, err)
		}
		rows.Close()

		if total == 0 {
			_ = tx.Rollback(ctx)
			break
		}

		var deleted, converted int64
		if len(kickoffIDs) > 0 {
			tag, err := tx.Exec(ctx, deleteKickoffBatchSQL, kickoffIDs)
			if err != nil {
				_ = tx.Rollback(ctx)
				return result, fmt.Errorf("delete residual onboarding kickoffs batch %d: %w", result.MessagePages+1, err)
			}
			deleted = tag.RowsAffected()
		}
		if len(openingIDs) > 0 {
			tag, err := tx.Exec(ctx, convertOpeningBatchSQL, openingIDs)
			if err != nil {
				_ = tx.Rollback(ctx)
				return result, fmt.Errorf("convert residual onboarding openings batch %d: %w", result.MessagePages+1, err)
			}
			converted = tag.RowsAffected()
		}

		if err := tx.Commit(ctx); err != nil {
			return result, fmt.Errorf("commit onboarding message drain batch %d: %w", result.MessagePages+1, err)
		}

		result.MessagePages++
		result.KickoffsDeleted += deleted
		result.OpeningsConverted += converted

		if deleted+converted == 0 {
			break
		}
	}

	if result.AgentsGraduated > 0 || result.KickoffsDeleted > 0 || result.OpeningsConverted > 0 {
		log.Info("legacy mika graduation complete",
			"pages", result.Pages,
			"message_pages", result.MessagePages,
			"agents_graduated", result.AgentsGraduated,
			"kickoffs_deleted", result.KickoffsDeleted,
			"openings_converted", result.OpeningsConverted,
		)
	}
	return result, nil
}
