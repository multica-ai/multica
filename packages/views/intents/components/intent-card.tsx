"use client";

import { memo, useMemo } from "react";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import { UNASSIGNED_INTENT_ID, sortWaiting, stuckSignalTotal } from "@multica/core/intents";
import type { IntentActiveRun, IntentCard as IntentCardData, IntentWaitingItem } from "@multica/core/types";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { cn } from "@multica/ui/lib/utils";
import { useActorName } from "@multica/core/workspace/hooks";
import { ActorAvatar } from "../../common/actor-avatar";
import { AppLink } from "../../navigation";
import { useLocale, useT, useTimeAgo } from "../../i18n";
import { IssueStateBar } from "./issue-state-bar";
import { IntentStatusChip } from "./intent-status";
import { compactNumber } from "./format";

const WAITING_SHOWN = 3;
const AGENTS_SHOWN = 4;

export function useMovementLabel() {
  const { t } = useT("intents");
  return (kind: string) => {
    switch (kind) {
      case "handback":
      case "landed":
      case "pr_opened":
      case "pr_merged":
      case "done":
      case "in_review":
      case "intent_created":
      case "intent_status":
      case "intent_updated":
        return t(($) => $.movement[kind]);
      default:
        return t(($) => $.movement.other);
    }
  };
}

export function useWaitingKindLabel() {
  const { t } = useT("intents");
  return (kind: string) => {
    switch (kind) {
      case "review":
      case "decision":
      case "action":
      case "blocked":
        return t(($) => $.waiting_kind[kind]);
      default:
        return t(($) => $.waiting_kind.review);
    }
  };
}

function SectionLabel({ children }: { children: React.ReactNode }) {
  return <h4 className="text-micro font-medium uppercase tracking-wide text-muted-foreground">{children}</h4>;
}

/** One issue link inside a card. `relative` lifts it above the card's own link overlay. */
function IssueLink({ issueId, identifier, title }: { issueId: string; identifier: string; title: string }) {
  const p = useWorkspacePaths();
  return (
    <TruncatedTooltip content={title}>
      <AppLink
        href={p.issueDetail(issueRouteRef({ id: issueId, identifier }))}
        className="relative inline-flex min-h-10 min-w-0 items-center gap-1.5 rounded-sm text-caption hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring sm:min-h-0"
      >
        <span className="shrink-0 font-medium tabular-nums text-foreground">{identifier}</span>
        <span className="min-w-0 truncate text-muted-foreground">{title}</span>
      </AppLink>
    </TruncatedTooltip>
  );
}

/** The agents on the intent right now, one entry per agent. */
function WorkingNow({ runs }: { runs: IntentActiveRun[] }) {
  const { t } = useT("intents");
  const { getActorName } = useActorName();
  const agents = useMemo(() => {
    const byAgent = new Map<string, { agentId: string; runs: number; stalled: boolean }>();
    for (const run of runs) {
      const entry = byAgent.get(run.agent_id) ?? { agentId: run.agent_id, runs: 0, stalled: false };
      entry.runs += 1;
      entry.stalled ||= run.stalled;
      byAgent.set(run.agent_id, entry);
    }
    return [...byAgent.values()];
  }, [runs]);
  if (agents.length === 0) return null;
  const shown = agents.slice(0, AGENTS_SHOWN);
  const extra = agents.length - shown.length;
  return (
    <div className="flex flex-col gap-1">
      <SectionLabel>{t(($) => $.card.working_now)}</SectionLabel>
      <ul className="flex flex-wrap items-center gap-x-3 gap-y-1">
        {shown.map((agent) => (
          <li key={agent.agentId} className="flex min-w-0 items-center gap-1.5 text-caption">
            <ActorAvatar actorType="agent" actorId={agent.agentId} size="sm" profileLink={false} />
            <span className="max-w-32 truncate text-foreground">{getActorName("agent", agent.agentId)}</span>
            {agent.runs > 1 && <span className="tabular-nums text-muted-foreground">×{agent.runs}</span>}
            {agent.stalled && <span className="text-destructive">{t(($) => $.card.stalled)}</span>}
          </li>
        ))}
        {extra > 0 && <li className="text-caption text-muted-foreground">{t(($) => $.card.more, { n: extra })}</li>}
      </ul>
    </div>
  );
}

function WaitingList({ items }: { items: IntentWaitingItem[] }) {
  const { t } = useT("intents");
  const kindLabel = useWaitingKindLabel();
  const sorted = useMemo(() => sortWaiting(items), [items]);
  if (sorted.length === 0) return null;
  const shown = sorted.slice(0, WAITING_SHOWN);
  const extra = sorted.length - shown.length;
  return (
    <div className="flex flex-col gap-1">
      <SectionLabel>{t(($) => $.card.waiting)}</SectionLabel>
      <ul className="flex flex-col">
        {shown.map((item) => (
          <li key={item.issue_id} className="flex min-w-0 items-center gap-2">
            {item.for_viewer && (
              <span className="shrink-0 rounded-sm bg-brand/12 px-1 text-micro font-medium text-foreground">
                {t(($) => $.card.you)}
              </span>
            )}
            <span className="shrink-0 text-caption text-muted-foreground">{kindLabel(item.kind)}</span>
            <IssueLink issueId={item.issue_id} identifier={item.issue_identifier} title={item.issue_title} />
          </li>
        ))}
      </ul>
      {extra > 0 && <span className="text-caption text-muted-foreground">{t(($) => $.card.more, { n: extra })}</span>}
    </div>
  );
}

function StuckSignals({ card }: { card: IntentCardData }) {
  const { t } = useT("intents");
  if (stuckSignalTotal(card) === 0) return null;
  const { blocked, stalled_runs, stale_reviews } = card.stuck;
  return (
    <div className="flex flex-col gap-1">
      <SectionLabel>{t(($) => $.card.stuck)}</SectionLabel>
      <ul className="flex flex-wrap gap-x-3 gap-y-0.5 text-caption text-foreground">
        {blocked > 0 && <li>{t(($) => $.card.blocked, { n: blocked })}</li>}
        {stalled_runs > 0 && <li>{t(($) => $.card.stalled_runs, { n: stalled_runs })}</li>}
        {stale_reviews > 0 && <li>{t(($) => $.card.stale_reviews, { n: stale_reviews })}</li>}
      </ul>
    </div>
  );
}

function LastMovement({ card }: { card: IntentCardData }) {
  const { t } = useT("intents");
  const timeAgo = useTimeAgo();
  const label = useMovementLabel();
  const movement = card.last_movement;
  if (!movement) return null;
  return (
    <div className="flex flex-col gap-1">
      <SectionLabel>{t(($) => $.card.last_movement)}</SectionLabel>
      <div className="flex min-w-0 flex-wrap items-center gap-x-2 text-caption">
        <span className="shrink-0 text-foreground">{label(movement.kind)}</span>
        <span className="shrink-0 text-muted-foreground">{timeAgo(movement.at)}</span>
        {movement.issue_id && (
          <IssueLink issueId={movement.issue_id} identifier={movement.issue_identifier} title={movement.issue_title} />
        )}
      </div>
    </div>
  );
}

/**
 * Everything one intent's card says, top to bottom: outcome and measure,
 * status and time in it, the state bar, who is on it now, the last real
 * movement, who it waits on, what looks stuck, and token spend. Every
 * section with nothing to say is left out.
 */
export const IntentCard = memo(function IntentCard({ card, className }: { card: IntentCardData; className?: string }) {
  const { t } = useT("intents");
  const locale = useLocale();
  const p = useWorkspacePaths();
  const intent = card.intent;
  const title = intent ? intent.title : t(($) => $.unassigned.title);
  const measure = intent ? intent.measure : t(($) => $.unassigned.measure);
  const href = p.intentDetail(intent ? intent.id : UNASSIGNED_INTENT_ID);
  return (
    <article
      className={cn(
        "relative flex min-w-0 flex-col gap-3 rounded-lg border bg-card p-4 transition-colors hover:bg-surface-hover has-[>header_a:focus-visible]:ring-2 has-[>header_a:focus-visible]:ring-ring",
        className,
      )}
    >
      <header className="flex min-w-0 flex-col gap-1">
        <h3 className="text-body font-medium text-foreground">
          <AppLink
            href={href}
            aria-label={t(($) => $.card.open_detail, { title })}
            className="line-clamp-2 outline-none after:absolute after:inset-0 after:rounded-lg after:content-['']"
          >
            {title}
          </AppLink>
        </h3>
        {measure && <p className="line-clamp-2 text-caption text-muted-foreground">{measure}</p>}
        <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1">
          {intent && <IntentStatusChip status={intent.status} since={intent.status_changed_at} />}
          {card.counts.open > 0 && (
            <span className="text-caption tabular-nums text-muted-foreground">
              {t(($) => $.card.open_issues, { n: card.counts.open })}
            </span>
          )}
          {intent?.owner_id && (
            <ActorAvatar actorType="member" actorId={intent.owner_id} size="sm" profileLink={false} />
          )}
        </div>
      </header>
      <IssueStateBar counts={card.counts} />
      <WorkingNow runs={card.active_runs} />
      <LastMovement card={card} />
      <WaitingList items={card.waiting} />
      <StuckSignals card={card} />
      {card.tokens_7d !== null && card.tokens_7d > 0 && (
        <p className="text-caption tabular-nums text-muted-foreground">
          {t(($) => $.card.tokens_7d, { n: compactNumber(card.tokens_7d, locale) })}
        </p>
      )}
    </article>
  );
});
