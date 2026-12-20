"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { useFeatureEnabled } from "@multica/core/config";
import { INTENTS_V1_FLAG } from "@multica/core/feature-flags";
import { issueRouteRef, useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import {
  UNASSIGNED_INTENT_ID,
  groupIssuesByBucket,
  intentDetailOptions,
  intentListOptions,
  useDeleteIntent,
} from "@multica/core/intents";
import type { Intent, IntentDecision, IntentDetailIssue, IntentTimelineEntry } from "@multica/core/types";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { IconButton } from "@multica/ui/components/common/icon-button";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { Button } from "@multica/ui/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { AlertCircle, MoreHorizontal, Pencil, Target, Trash2 } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { useActorName } from "@multica/core/workspace/hooks";
import { ActorAvatar } from "../../common/actor-avatar";
import { BreadcrumbHeader } from "../../layout/breadcrumb-header";
import { CollectionPageState } from "../../layout/collection-page";
import { PAGE_GUTTER, PAGE_RAIL } from "../../layout/page-header";
import { AppLink, useNavigation } from "../../navigation";
import { useT, useTimeAgo } from "../../i18n";
import { IntentCard, useMovementLabel } from "./intent-card";
import { IntentFormDialog } from "./intent-form-dialog";
import { IntentStatusMenu, useIntentStatusLabel } from "./intent-status";

function Section({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <section className="flex flex-col gap-2">
      <h2 className="text-body font-medium text-foreground">{title}</h2>
      {children}
    </section>
  );
}

function IssueRow({ issue }: { issue: IntentDetailIssue }) {
  const { t } = useT("intents");
  const p = useWorkspacePaths();
  return (
    <li>
      <TruncatedTooltip content={issue.title}>
        <AppLink
          href={p.issueDetail(issueRouteRef(issue))}
          className="flex min-h-10 min-w-0 items-center gap-2 rounded-md px-2 text-body hover:bg-surface-hover focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
        >
          <span className="shrink-0 text-caption font-medium tabular-nums text-muted-foreground">{issue.identifier}</span>
          <span className="min-w-0 flex-1 truncate text-foreground">{issue.title}</span>
          {!issue.explicit && (
            <span className="shrink-0 text-micro text-muted-foreground">{t(($) => $.detail.inherited)}</span>
          )}
          {issue.assignee_type && issue.assignee_id && (
            <ActorAvatar
              actorType={issue.assignee_type as "member" | "agent" | "squad"}
              actorId={issue.assignee_id}
              size="sm"
              profileLink={false}
            />
          )}
        </AppLink>
      </TruncatedTooltip>
    </li>
  );
}

function IssueGroups({ issues }: { issues: IntentDetailIssue[] }) {
  const { t } = useT("intents");
  const groups = groupIssuesByBucket(issues);
  if (groups.length === 0) return null;
  return (
    <Section title={t(($) => $.detail.issues)}>
      <div className="flex flex-col gap-3">
        {groups.map((group) => (
          <div key={group.bucket} className="flex flex-col gap-0.5">
            <h3 className="px-2 text-caption text-muted-foreground">
              {t(($) => $.detail.buckets[group.bucket])} <span className="tabular-nums">{group.issues.length}</span>
            </h3>
            <ul className="flex flex-col">
              {group.issues.map((issue) => (
                <IssueRow key={issue.id} issue={issue} />
              ))}
            </ul>
          </div>
        ))}
      </div>
    </Section>
  );
}

function TimelineSection({ entries }: { entries: IntentTimelineEntry[] }) {
  const { t } = useT("intents");
  const timeAgo = useTimeAgo();
  const movementLabel = useMovementLabel();
  const statusLabel = useIntentStatusLabel();
  const p = useWorkspacePaths();
  if (entries.length === 0) return null;
  return (
    <Section title={t(($) => $.detail.timeline)}>
      <ol className="flex flex-col gap-2 border-l border-border pl-3">
        {entries.map((entry) => (
          <li key={`${entry.kind}:${entry.at}:${entry.issue_id ?? ""}`} className="flex min-w-0 flex-col gap-0.5">
            <div className="flex min-w-0 flex-wrap items-baseline gap-x-2 text-caption">
              <span className="font-medium text-foreground">{movementLabel(entry.kind)}</span>
              <span className="text-muted-foreground">{timeAgo(entry.at)}</span>
              {entry.from_status && entry.to_status && (
                <span className="text-muted-foreground">
                  {t(($) => $.detail.status_change, {
                    from: statusLabel(entry.from_status),
                    to: statusLabel(entry.to_status),
                  })}
                </span>
              )}
              {entry.issue_id && entry.issue_identifier && (
                <AppLink
                  href={p.issueDetail(issueRouteRef({ id: entry.issue_id, identifier: entry.issue_identifier }))}
                  className="font-medium tabular-nums text-foreground hover:underline"
                >
                  {entry.issue_identifier}
                </AppLink>
              )}
            </div>
            {entry.summary && <p className="line-clamp-2 text-caption text-muted-foreground">{entry.summary}</p>}
          </li>
        ))}
      </ol>
    </Section>
  );
}

function DecisionsSection({ decisions }: { decisions: IntentDecision[] }) {
  const { t } = useT("intents");
  const timeAgo = useTimeAgo();
  const p = useWorkspacePaths();
  if (decisions.length === 0) return null;
  return (
    <Section title={t(($) => $.detail.decisions)}>
      <ul className="flex flex-col gap-2">
        {decisions.map((decision) => (
          <li key={decision.comment_id || `${decision.issue_id}:${decision.at}`} className="rounded-lg border bg-card p-3">
            <div className="flex min-w-0 flex-wrap items-center gap-x-2 text-caption">
              <span className={cn("font-medium", decision.open ? "text-foreground" : "text-muted-foreground")}>
                {decision.open ? t(($) => $.detail.decision_open) : t(($) => $.detail.decision_resolved)}
              </span>
              <AppLink
                href={p.issueDetail(issueRouteRef({ id: decision.issue_id, identifier: decision.issue_identifier }))}
                className="font-medium tabular-nums text-foreground hover:underline"
              >
                {decision.issue_identifier}
              </AppLink>
              <span className="text-muted-foreground">{timeAgo(decision.at)}</span>
            </div>
            {decision.excerpt && <p className="mt-1 line-clamp-3 text-caption text-muted-foreground">{decision.excerpt}</p>}
          </li>
        ))}
      </ul>
    </Section>
  );
}

function Properties({ intent, intents }: { intent: Intent; intents: Intent[] }) {
  const { t } = useT("intents");
  const { getActorName } = useActorName();
  const p = useWorkspacePaths();
  const parent = intent.parent_intent_id ? intents.find((candidate) => candidate.id === intent.parent_intent_id) : null;
  const rows: Array<{ key: string; label: string; value: React.ReactNode }> = [];
  if (intent.owner_id) {
    rows.push({
      key: "owner",
      label: t(($) => $.detail.owner),
      value: (
        <span className="flex min-w-0 items-center gap-1.5">
          <ActorAvatar actorType="member" actorId={intent.owner_id} size="sm" profileLink={false} />
          <span className="truncate">{getActorName("member", intent.owner_id)}</span>
        </span>
      ),
    });
  }
  if (intent.target_date) {
    rows.push({ key: "target", label: t(($) => $.detail.target_date), value: intent.target_date });
  }
  if (parent) {
    rows.push({
      key: "parent",
      label: t(($) => $.detail.parent),
      value: (
        <AppLink href={p.intentDetail(parent.id)} className="truncate text-foreground hover:underline">
          {parent.title}
        </AppLink>
      ),
    });
  }
  if (rows.length === 0) return null;
  return (
    <dl className="grid grid-cols-1 gap-x-6 gap-y-1 text-caption sm:grid-cols-[auto_1fr]">
      {rows.map((row) => (
        <div key={row.key} className="contents">
          <dt className="text-muted-foreground">{row.label}</dt>
          <dd className="min-w-0 text-foreground">{row.value}</dd>
        </div>
      ))}
    </dl>
  );
}

function DeleteIntentDialog({ intent, open, onOpenChange }: { intent: Intent; open: boolean; onOpenChange: (open: boolean) => void }) {
  const { t } = useT("intents");
  const p = useWorkspacePaths();
  const { push } = useNavigation();
  const remove = useDeleteIntent();
  return (
    <AlertDialog open={open} onOpenChange={onOpenChange}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{t(($) => $.detail.delete_title)}</AlertDialogTitle>
          <AlertDialogDescription>{t(($) => $.detail.delete_body)}</AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>{t(($) => $.detail.cancel)}</AlertDialogCancel>
          <AlertDialogAction
            variant="destructive"
            disabled={remove.isPending}
            onClick={() => {
              // Never optimistic: leave the page only once the server agrees.
              remove.mutateAsync(intent.id).then(
                () => {
                  onOpenChange(false);
                  push(p.intents());
                },
                () => toast.error(t(($) => $.detail.delete_error)),
              );
            }}
          >
            {t(($) => $.detail.delete_confirm)}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

/** One intent (or the "No intent" bucket): its card, issues by state, timeline and decisions. */
export function IntentDetailPage() {
  const { t } = useT("intents");
  const { t: tLayout } = useT("layout");
  const wsId = useCurrentWorkspace()?.id ?? "";
  const p = useWorkspacePaths();
  const { pathname } = useNavigation();
  const intentId = decodeURIComponent(pathname.split("/").pop() ?? "");
  const enabled = useFeatureEnabled(INTENTS_V1_FLAG, false);
  const { data: detail, isPending, isError, refetch } = useQuery(intentDetailOptions(wsId, intentId, enabled));
  const { data: intents = [] } = useQuery(intentListOptions(wsId, enabled));
  const [editing, setEditing] = useState(false);
  const [deleting, setDeleting] = useState(false);

  const unassigned = intentId === UNASSIGNED_INTENT_ID;
  const intent = detail?.intent ?? null;
  const title = unassigned ? t(($) => $.unassigned.title) : (intent?.title ?? "");

  const actions =
    intent && !unassigned ? (
      <div className="flex items-center gap-1">
        <IntentStatusMenu intentId={intent.id} status={intent.status} since={intent.status_changed_at} />
        <DropdownMenu>
          <DropdownMenuTrigger
            render={<IconButton label={t(($) => $.detail.more)} tooltipSide="bottom" className="text-muted-foreground" />}
          >
            <MoreHorizontal />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="min-w-40">
            <DropdownMenuItem onClick={() => setEditing(true)}>
              <Pencil className="size-3.5" />
              {t(($) => $.detail.edit)}
            </DropdownMenuItem>
            <DropdownMenuItem variant="destructive" onClick={() => setDeleting(true)}>
              <Trash2 className="size-3.5" />
              {t(($) => $.detail.delete)}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
    ) : null;

  let body: React.ReactNode;
  if (!enabled) {
    body = <CollectionPageState icon={Target} title={t(($) => $.page.unavailable)} />;
  } else if (isPending) {
    body = (
      <div className="flex flex-col gap-3" aria-hidden="true">
        <Skeleton className="h-8 w-2/3 rounded-md" />
        <Skeleton className="h-40 rounded-lg" />
      </div>
    );
  } else if (isError || !detail || (!unassigned && !intent)) {
    body = (
      <CollectionPageState
        icon={AlertCircle}
        tone={isError ? "destructive" : "muted"}
        role="alert"
        title={isError ? t(($) => $.page.error) : t(($) => $.detail.not_found)}
        actions={
          isError ? (
            <Button variant="outline" onClick={() => void refetch()}>
              {t(($) => $.page.retry)}
            </Button>
          ) : null
        }
      />
    );
  } else {
    const measure = unassigned ? t(($) => $.unassigned.measure) : (intent?.measure ?? "");
    body = (
      <div className="flex flex-col gap-6">
        <header className="flex flex-col gap-2">
          <h1 className="text-title font-semibold text-foreground [overflow-wrap:anywhere]">{title}</h1>
          {measure && (
            <div className="flex flex-col gap-0.5">
              {!unassigned && <span className="text-caption text-muted-foreground">{t(($) => $.detail.measure)}</span>}
              <p className="whitespace-pre-wrap text-body text-foreground">{measure}</p>
            </div>
          )}
          {intent && <Properties intent={intent} intents={intents} />}
        </header>
        <IntentCard card={detail.card} className="[&>header]:hidden" />
        <div className="grid grid-cols-1 gap-6 lg:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
          <div className="flex min-w-0 flex-col gap-6">
            <IssueGroups issues={detail.issues} />
          </div>
          <div className="flex min-w-0 flex-col gap-6">
            <DecisionsSection decisions={detail.decisions} />
            <TimelineSection entries={detail.timeline} />
          </div>
        </div>
      </div>
    );
  }

  return (
    <div className="flex h-full min-h-0 flex-col">
      <BreadcrumbHeader
        segments={[{ href: p.intents(), label: tLayout(($) => $.nav.intents) }]}
        leaf={
          <TruncatedTooltip content={title}>
            <span className="min-w-0 truncate font-medium text-foreground">{title}</span>
          </TruncatedTooltip>
        }
        actions={actions}
      />
      <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain">
        <div className={cn(PAGE_RAIL, PAGE_GUTTER, "max-w-5xl py-6")}>{body}</div>
      </div>
      {intent && !unassigned && (
        <>
          <IntentFormDialog open={editing} onOpenChange={setEditing} intent={intent} />
          <DeleteIntentDialog intent={intent} open={deleting} onOpenChange={setDeleting} />
        </>
      )}
    </div>
  );
}
