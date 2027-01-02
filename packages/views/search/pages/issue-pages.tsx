"use client";

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { CalendarClock, CalendarX, Clock, FolderMinus, Lock, Network, Undo2, UserMinus, X, Zap } from "@multica/ui/icons";
import { Command as CommandPrimitive } from "cmdk";
import { useWorkspaceId } from "@multica/core/hooks";
import { PRIORITY_DISPLAY_ORDER } from "@multica/core/issues/config";
import { addDaysDateOnly, formatDateOnly, nextWeekDateOnly, todayDateOnly } from "@multica/core/issues/date";
import { parseNaturalDateOnly } from "@multica/core/time/natural";
import {
  sharedWorkflowStatusKeys,
  stepHandsOff,
  useIssueWorkflows,
  workflowStep,
} from "@multica/core/issue-workflows";
import { issueLabelsOptions, labelListOptions } from "@multica/core/labels/queries";
import { useAttachLabelToIssue, useDetachLabel } from "@multica/core/labels/mutations";
import { takeInboxBarAction } from "@multica/core/inbox/auto-archive";
import { findSnoozedInboxIssue, snoozedInboxOptions } from "@multica/core/inbox/queries";
import { useModalStore } from "@multica/core/modals";
import { projectListOptions } from "@multica/core/projects/queries";
import { useProjectChoices } from "../../projects/use-project-choices";
import { quickActionListOptions } from "@multica/core/quick-actions";
import type { Issue, IssuePriority, Label } from "@multica/core/types";
import { StatusIcon } from "../../issues/components/status-icon";
import { PriorityIcon } from "../../issues/components/priority-icon";
import { useQuickActionRunner } from "../../issues/hooks/use-quick-action-runner";
import { useIssueStatusOptions } from "../../issues/utils/status-options";
import { ProjectIcon } from "../../projects/components/project-icon";
import { openSnoozeDialog, useSnoozeChoices } from "../../inbox/components/use-snooze-choices";
import { useIssueSnooze } from "../../inbox/components/use-inbox-snooze";
import { useLocale, useT } from "../../i18n";
import { HighlightText } from "../highlight-text";
import { noteInboxBarActionFromPalette, useIssueTargetWriter, targetIssues } from "../issue-target";
import { scoreRow, scoreText } from "../matching";
import { usePalette } from "../palette-context";
import { PaletteGroup, ROW_CLASS, ROW_ICON_CLASS, RowCheck, RowHint } from "../rows";
import { AgentPresenceText, ActorRow, IssueResultRow } from "../result-rows";
import { useActorDirectory } from "../use-actor-directory";
import { ServerSearchStatus } from "../server-search-status";
import { useServerSearch } from "../use-server-search";
import type { IssueTarget } from "../types";
import { paletteColor } from "@multica/core/appearance";

/** The value every target issue shares, or undefined when they differ. */
function common<T>(issues: Issue[], pick: (issue: Issue) => T): T | undefined {
  const first = issues[0];
  if (!first) return undefined;
  const value = pick(first);
  return issues.every((issue) => pick(issue) === value) ? value : undefined;
}

function sharedProjectIdOf(issues: Issue[]): string | null | undefined {
  const first = issues[0]?.project_id ?? null;
  return first && issues.every((i) => i.project_id === first) ? first : undefined;
}

function filterByLabel<T>(items: T[], query: string, label: (item: T) => string, keywords?: (item: T) => string[]) {
  const q = query.trim().toLowerCase();
  if (!q) return items;
  return items
    .map((item) => ({ item, score: scoreRow(label(item), keywords?.(item) ?? [], q) }))
    .filter((entry) => entry.score > 0)
    .sort((a, b) => b.score - a.score)
    .map((entry) => entry.item);
}

export function IssueStatusPage({ target, query }: { target: IssueTarget; query: string }) {
  const { t } = useT("search");
  const wsId = useWorkspaceId();
  const palette = usePalette();
  const openModal = useModalStore((s) => s.open);
  const writer = useIssueTargetWriter(target);
  const issues = writer.issues;
  const single = target.kind === "single" ? target.issue : null;
  const sharedProjectId = single ? single.project_id : sharedProjectIdOf(issues);
  const { workflows } = useIssueWorkflows(wsId);
  const { data: projects } = useQuery({
    ...projectListOptions(wsId),
    enabled: !single && sharedProjectId === undefined,
  });
  // A selection inside one project offers that project's workflow statuses;
  // one spanning projects offers the statuses every selected issue's
  // workflow allows — the batch toolbar's rule. (MUL-7420)
  const { options, workflow } = useIssueStatusOptions(
    wsId,
    single ? single.project_id : (sharedProjectId ?? undefined),
    single?.status,
  );
  const allowed = useMemo(
    () => (single || sharedProjectId ? null : sharedWorkflowStatusKeys(workflows, projects, issues)),
    [issues, projects, sharedProjectId, single, workflows],
  );
  const current = common(issues, (issue) => issue.status);
  const visible = filterByLabel(
    allowed ? options.filter((o) => allowed.has(o.key)) : options,
    query,
    (o) => o.label,
    (o) => [o.key.replace(/_/g, " ")],
  );

  const select = (status: string) => {
    palette.close();
    if (
      single &&
      workflow &&
      status !== single.status &&
      stepHandsOff(workflowStep(workflow, status))
    ) {
      openModal("issue-workflow-handoff", {
        issueId: single.id,
        identifier: single.identifier,
        status,
      });
      return;
    }
    if (single) noteInboxBarActionFromPalette(single.id, { type: "status", status });
    writer.apply({ status });
  };

  return (
    <PaletteGroup heading={t(($) => $.pages.status)}>
      {visible.map((option) => (
        <CommandPrimitive.Item
          data-mc="palette-item"
          data-type="option"
          key={option.key}
          value={`status:${option.key}`}
          // With no query typed, the row the check sits on — the issues'
          // current status — opens selected: the highlight then matches the
          // check, and ArrowDown/Up measure the real distance to the target
          // (In review → ↓↓ reaches Done). A query falls back to the first
          // match, the palette-wide rule.
          {...(!query.trim() && option.key === current
            ? { "data-initial-select": "true" }
            : {})}
          onSelect={() => select(option.key)}
          className={ROW_CLASS}
        >
          <StatusIcon
            status={option.key}
            category={option.category}
            color={option.color}
            icon={option.icon}
            className="size-4 shrink-0"
          />
          <span className="min-w-0 flex-1 truncate">
            <HighlightText text={option.label} query={query} />
          </span>
          {current === option.key && <RowCheck label={t(($) => $.pages.current)} />}
        </CommandPrimitive.Item>
      ))}
    </PaletteGroup>
  );
}

export function IssuePriorityPage({ target, query }: { target: IssueTarget; query: string }) {
  const { t } = useT("search");
  const { t: tIssues } = useT("issues");
  const palette = usePalette();
  const writer = useIssueTargetWriter(target);
  const current = common(writer.issues, (issue) => issue.priority);
  const options = filterByLabel(
    PRIORITY_DISPLAY_ORDER.map((priority) => ({ priority, label: tIssues(($) => $.priority[priority]) })),
    query,
    (o) => o.label,
    (o) => [o.priority],
  );
  return (
    <PaletteGroup heading={t(($) => $.pages.priority)}>
      {options.map(({ priority, label }) => (
        <CommandPrimitive.Item
          data-mc="palette-item"
          data-type="option"
          key={priority}
          value={`priority:${priority}`}
          onSelect={() => {
            palette.close();
            writer.apply({ priority: priority as IssuePriority });
          }}
          className={ROW_CLASS}
        >
          <PriorityIcon priority={priority} className="size-4 shrink-0" />
          <span className="min-w-0 flex-1 truncate">
            <HighlightText text={label} query={query} />
          </span>
          {current === priority && <RowCheck label={t(($) => $.pages.current)} />}
        </CommandPrimitive.Item>
      ))}
    </PaletteGroup>
  );
}

export function IssueAssigneePage({ target, query }: { target: IssueTarget; query: string }) {
  const { t } = useT("search");
  const { t: tIssues } = useT("issues");
  const palette = usePalette();
  const writer = useIssueTargetWriter(target);
  const { agents, squads, members } = useActorDirectory(true);
  const currentType = common(writer.issues, (issue) => issue.assignee_type);
  const currentId = common(writer.issues, (issue) => issue.assignee_id);
  const isCurrent = (type: string, id: string) => currentType === type && currentId === id;
  const q = query.trim().toLowerCase();

  // Only actors that can take the issue are listed; agents ordered online
  // before offline. Search keeps that order inside each match tier.
  const availabilityRank: Record<string, number> = { online: 0, unstable: 1, offline: 2 };
  const sortedAgents = agents.filter((entry) => entry.assignable).sort((a, b) => {
    const ra = a.availability ? (availabilityRank[a.availability] ?? 3) : 3;
    const rb = b.availability ? (availabilityRank[b.availability] ?? 3) : 3;
    return ra - rb;
  });
  const visibleAgents = filterByLabel(sortedAgents, q, (e) => e.agent.name);
  const visibleSquads = filterByLabel(
    squads.filter((entry) => entry.assignable),
    q,
    (e) => e.squad.name,
  );
  const visibleMembers = filterByLabel(members, q, (m) => m.name, (m) => [m.email.toLowerCase()]);
  const unassignedLabel = tIssues(($) => $.pickers.assignee.trigger_unassigned);
  const showUnassigned = !q || scoreText(unassignedLabel, q) > 0;

  const select = (type: "member" | "agent" | "squad" | null, id: string | null) => {
    palette.close();
    if (target.kind === "single") {
      noteInboxBarActionFromPalette(target.issue.id, {
        type: "assignee",
        assignee: type && id ? { type, id } : null,
      });
    }
    writer.assign(type, id);
  };

  return (
    <>
      {showUnassigned && (
        <PaletteGroup heading={t(($) => $.pages.assignee)}>
          <CommandPrimitive.Item
            data-mc="palette-item"
            data-type="option"
            data-no-auto-select={q ? "true" : undefined}
            value="assignee:none"
            onSelect={() => select(null, null)}
            className={ROW_CLASS}
          >
            <UserMinus className={ROW_ICON_CLASS} />
            <span className="min-w-0 flex-1 truncate text-muted-foreground">{unassignedLabel}</span>
            {currentType === null && currentId === null && <RowCheck label={t(($) => $.pages.current)} />}
          </CommandPrimitive.Item>
        </PaletteGroup>
      )}
      {visibleAgents.length > 0 && (
        <PaletteGroup heading={tIssues(($) => $.pickers.assignee.agents_group)}>
          {visibleAgents.map((entry) => (
            <ActorRow
              key={entry.agent.id}
              value={`assignee:agent:${entry.agent.id}`}
              actorType="agent"
              actorId={entry.agent.id}
              name={entry.agent.name}
              query={query}
              showStatusDot
              onSelect={() => select("agent", entry.agent.id)}
              detail={<AgentPresenceText availability={entry.availability} runtimeLabel={entry.runtimeLabel} />}
              trailing={
                isCurrent("agent", entry.agent.id) ? (
                  <RowCheck label={t(($) => $.pages.current)} />
                ) : entry.agent.visibility === "private" ? (
                  <Lock className="ml-auto size-3 shrink-0 text-muted-foreground" />
                ) : null
              }
            />
          ))}
        </PaletteGroup>
      )}
      {visibleSquads.length > 0 && (
        <PaletteGroup heading={tIssues(($) => $.pickers.assignee.squads_group)}>
          {visibleSquads.map((entry) => (
            <ActorRow
              key={entry.squad.id}
              value={`assignee:squad:${entry.squad.id}`}
              actorType="squad"
              actorId={entry.squad.id}
              name={entry.squad.name}
              query={query}
              onSelect={() => select("squad", entry.squad.id)}
              trailing={isCurrent("squad", entry.squad.id) ? <RowCheck label={t(($) => $.pages.current)} /> : null}
            />
          ))}
        </PaletteGroup>
      )}
      {visibleMembers.length > 0 && (
        <PaletteGroup heading={tIssues(($) => $.pickers.assignee.members_group)}>
          {visibleMembers.map((member) => (
            <ActorRow
              key={member.user_id}
              value={`assignee:member:${member.user_id}`}
              actorType="member"
              actorId={member.user_id}
              name={member.name}
              query={query}
              onSelect={() => select("member", member.user_id)}
              trailing={
                isCurrent("member", member.user_id) ? <RowCheck label={t(($) => $.pages.current)} /> : null
              }
            />
          ))}
        </PaletteGroup>
      )}
    </>
  );
}

const EMPTY_LABELS: Label[] = [];

export function IssueLabelsPage({ target, query }: { target: IssueTarget; query: string }) {
  const { t } = useT("search");
  const wsId = useWorkspaceId();
  const palette = usePalette();
  const issues = targetIssues(target);
  const single = target.kind === "single" ? target.issue : null;
  const { data: labels = EMPTY_LABELS } = useQuery(labelListOptions(wsId));
  const { data: singleLabels } = useQuery({
    ...issueLabelsOptions(wsId, single?.id ?? ""),
    enabled: !!single,
  });
  const attach = useAttachLabelToIssue();
  const detach = useDetachLabel(single?.id ?? "");
  const writer = useIssueTargetWriter(target);
  const labelIdsOf = (issue: Issue) =>
    new Set((single && issue.id === single.id && singleLabels ? singleLabels : issue.labels ?? []).map((l) => l.id));
  const visible = filterByLabel(labels, query, (label) => label.name);
  const countOf = (label: Label) => issues.filter((issue) => labelIdsOf(issue).has(label.id)).length;

  // A row on every target is a checked toggle: selecting it removes the label.
  const toggle = (label: Label) => {
    palette.close();
    const onAll = countOf(label) === issues.length;
    if (!single) {
      writer.applyLabels(
        onAll ? { remove: [label.id] } : { add: [label.id] },
        onAll
          ? t(($) => $.toast.label_removed, { name: label.name })
          : t(($) => $.toast.label_added, { name: label.name }),
      );
      return;
    }
    const write = onAll
      ? detach.mutateAsync(label.id)
      : attach.mutateAsync({ issueId: single.id, labelId: label.id });
    write.then(
      () =>
        toast.success(
          onAll
            ? t(($) => $.toast.label_removed, { name: label.name })
            : t(($) => $.toast.label_added, { name: label.name }),
        ),
      (err: unknown) => toast.error(err instanceof Error ? err.message : String(err)),
    );
  };

  return (
    <PaletteGroup heading={t(($) => $.pages.labels)}>
      {visible.map((label) => {
        const n = countOf(label);
        const onAll = n === issues.length;
        return (
          <CommandPrimitive.Item
            data-mc="palette-item"
            data-type="option"
            key={label.id}
            value={`label:${label.id}`}
            onSelect={() => toggle(label)}
            className={ROW_CLASS}
          >
            <span
              className="mx-1 size-2.5 shrink-0 rounded-full"
              style={{ backgroundColor: paletteColor(label.color) }}
            />
            <span className="min-w-0 flex-1 truncate">
              <HighlightText text={label.name} query={query} />
            </span>
            {onAll ? (
              <RowCheck label={t(($) => $.pages.current)} />
            ) : (
              n > 0 && <RowHint>{`${n}/${issues.length}`}</RowHint>
            )}
          </CommandPrimitive.Item>
        );
      })}
      {visible.length === 0 && (
        <div className="px-2 py-3 text-caption text-muted-foreground">{t(($) => $.empty.no_labels)}</div>
      )}
    </PaletteGroup>
  );
}

export function IssueDueDatePage({ target, query }: { target: IssueTarget; query: string }) {
  const { t } = useT("search");
  const { t: tIssues } = useT("issues");
  const { t: tInbox } = useT("inbox");
  const locale = useLocale();
  const palette = usePalette();
  const writer = useIssueTargetWriter(target);
  const hasDueDate = writer.issues.some((issue) => !!issue.due_date);
  const now = new Date();
  const today = todayDateOnly();
  const parsed = query.trim() ? parseNaturalDateOnly(query, now, { locale }) : { candidates: [] };
  const parsedValues = new Set(parsed.candidates.map((c) => c.dateOnly));

  type DueOption = {
    id: string;
    label: string;
    value: string | null;
    hint?: string;
    keywords: string[];
    parsed?: boolean;
  };

  const presetOptions: DueOption[] = [
    {
      id: "today",
      label: tIssues(($) => $.actions.due_today),
      value: today,
      hint: today,
      keywords: ["today", "今天"],
    },
    {
      id: "tomorrow",
      label: tIssues(($) => $.actions.due_tomorrow),
      value: addDaysDateOnly(1),
      hint: addDaysDateOnly(1),
      keywords: ["tomorrow", "tom", "tmr", "明天"],
    },
    {
      id: "next-week",
      label: tIssues(($) => $.actions.due_next_week),
      value: nextWeekDateOnly(now),
      hint: nextWeekDateOnly(now),
      keywords: ["next week", "下周", "下星期"],
    },
    ...(hasDueDate
      ? [
          {
            id: "clear",
            label: tIssues(($) => $.actions.due_clear),
            value: null,
            keywords: ["clear", "none", "remove", "清除", "无"],
          },
        ]
      : []),
  ].filter((option) => option.value === null || !parsedValues.has(option.value));

  const visible = filterByLabel(
    presetOptions,
    query,
    (o) => o.label,
    (o) => o.keywords,
  );

  for (let i = parsed.candidates.length - 1; i >= 0; i--) {
    const candidate = parsed.candidates[i]!;
    const label = formatDateOnly(
      candidate.dateOnly,
      {
        weekday: "short",
        month: "short",
        day: "numeric",
        ...(candidate.date.getFullYear() === now.getFullYear() ? {} : { year: "numeric" as const }),
      },
      locale,
    );
    const note =
      candidate.disambiguation === "tomorrow_monday"
        ? tInbox(($) => $.snooze.disambiguate_tomorrow_monday)
        : candidate.disambiguation === "following_monday"
          ? tInbox(($) => $.snooze.disambiguate_following_monday)
          : undefined;
    visible.unshift({
      id: i === 0 ? "typed" : `typed-${i}`,
      label,
      value: candidate.dateOnly,
      hint: note ? `${note} · ${candidate.dateOnly}` : candidate.dateOnly,
      keywords: [],
      parsed: true,
    });
  }

  return (
    <PaletteGroup heading={t(($) => $.pages.due_date)}>
      {visible.map((option) => (
        <CommandPrimitive.Item
          data-mc="palette-item"
          data-type="option"
          key={option.id}
          value={`due:${option.id}`}
          onSelect={() => {
            palette.close();
            writer.apply({ due_date: option.value });
          }}
          className={ROW_CLASS}
        >
          {option.value ? (
            <CalendarClock className={option.parsed ? "size-4 shrink-0 text-brand" : ROW_ICON_CLASS} />
          ) : (
            <CalendarX className={ROW_ICON_CLASS} />
          )}
          <span className="min-w-0 flex-1 truncate">
            {option.parsed ? option.label : <HighlightText text={option.label} query={query} />}
          </span>
          {option.hint && <RowHint>{option.hint}</RowHint>}
        </CommandPrimitive.Item>
      ))}
    </PaletteGroup>
  );
}

export function IssueProjectPage({ target, query }: { target: IssueTarget; query: string }) {
  const { t } = useT("search");
  const wsId = useWorkspaceId();
  const palette = usePalette();
  const writer = useIssueTargetWriter(target);
  const { data: projects = [] } = useQuery(projectListOptions(wsId));
  const current = common(writer.issues, (issue) => issue.project_id);
  const { choices, recordProject } = useProjectChoices(projects, current);
  const live = choices.filter(
    (project) => project.status !== "cancelled" || project.id === current,
  );
  const visible = filterByLabel(live, query, (project) => project.title);
  const noProjectLabel = t(($) => $.pages.no_project);
  const q = query.trim().toLowerCase();
  return (
    <PaletteGroup heading={t(($) => $.pages.project)}>
      {(!q || scoreText(noProjectLabel, q) > 0) && (
        <CommandPrimitive.Item
          data-mc="palette-item"
          data-type="option"
          data-no-auto-select={q ? "true" : undefined}
          value="project:none"
          onSelect={() => {
            palette.close();
            writer.apply({ project_id: null });
          }}
          className={ROW_CLASS}
        >
          <FolderMinus className={ROW_ICON_CLASS} />
          <span className="min-w-0 flex-1 truncate text-muted-foreground">{noProjectLabel}</span>
          {current === null && <RowCheck label={t(($) => $.pages.current)} />}
        </CommandPrimitive.Item>
      )}
      {visible.map((project) => (
        <CommandPrimitive.Item
          data-mc="palette-item"
          data-type="option"
          key={project.id}
          value={`project:${project.id}`}
          onSelect={() => {
            palette.close();
            recordProject(project.id);
            writer.apply({ project_id: project.id });
          }}
          className={ROW_CLASS}
        >
          <ProjectIcon project={project} size="md" />
          <span className="min-w-0 flex-1 truncate">
            <HighlightText text={project.title} query={query} />
          </span>
          {current === project.id && <RowCheck label={t(($) => $.pages.current)} />}
        </CommandPrimitive.Item>
      ))}
    </PaletteGroup>
  );
}

/** Batch "Set parent issue": pick the parent by searching issues. */
export function IssueParentPage({ target, query }: { target: IssueTarget; query: string }) {
  const { t } = useT("search");
  const { t: tIssues } = useT("issues");
  const palette = usePalette();
  const writer = useIssueTargetWriter(target);
  const selectedIds = useMemo(() => new Set(writer.issues.map((issue) => issue.id)), [writer.issues]);
  const search = useServerSearch(query, { projects: false });
  const { results, stale } = search;
  const candidates = results.issues.filter((issue) => !selectedIds.has(issue.id));
  const hasParent = writer.issues.some((issue) => !!issue.parent_issue_id);

  return (
    <>
      {hasParent && !query.trim() && (
        <PaletteGroup heading={t(($) => $.pages.parent)}>
          <CommandPrimitive.Item
            data-mc="palette-item"
            data-type="option"
            value="parent:none"
            onSelect={() => {
              palette.close();
              writer.apply({ parent_issue_id: null });
            }}
            className={ROW_CLASS}
          >
            <Network className={ROW_ICON_CLASS} />
            <span className="min-w-0 flex-1 truncate">{tIssues(($) => $.actions.remove_parent_issue)}</span>
          </CommandPrimitive.Item>
        </PaletteGroup>
      )}
      {!query.trim() && (
        <div className="px-4 py-3 text-caption text-muted-foreground">{t(($) => $.empty.type_to_find_issue)}</div>
      )}
      <ServerSearchStatus search={search} empty={!stale && !!query.trim() && candidates.length === 0} />
      {candidates.length > 0 && (
        <PaletteGroup heading={t(($) => $.groups.issues)}>
          {candidates.map((issue) => (
            <IssueResultRow
              key={issue.id}
              issue={issue}
              query={results.query}
              disabled={stale}
              onSelect={() => {
                palette.close();
                writer.apply({ parent_issue_id: issue.id });
              }}
            />
          ))}
        </PaletteGroup>
      )}
    </>
  );
}

export function IssueQuickActionPage({ issue, query }: { issue: Issue; query: string }) {
  const { t } = useT("search");
  const { t: tIssues } = useT("issues");
  const wsId = useWorkspaceId();
  const palette = usePalette();
  const { data = [] } = useQuery(quickActionListOptions(wsId));
  const run = useQuickActionRunner(issue.id);
  const actions = filterByLabel(
    data.filter((action) => action.status === "active"),
    query,
    (action) => action.name,
  );

  return (
    <PaletteGroup heading={t(($) => $.pages.quick_actions)}>
      {actions.map((action) => {
        const targetName = action.target_name || tIssues(($) => $.detail.quick_action_target_fallback);
        return (
          <CommandPrimitive.Item
            data-mc="palette-item"
            data-type="option"
            key={action.id}
            value={`quick-action:${action.id}`}
            onSelect={() => {
              palette.close();
              noteInboxBarActionFromPalette(issue.id, { type: "quick_action", name: action.name });
              void run(action).then((posted) => posted || takeInboxBarAction(issue.id));
            }}
            className={ROW_CLASS}
          >
            <Zap className={ROW_ICON_CLASS} />
            <span className="min-w-0 flex-1 truncate">
              <HighlightText text={action.name} query={query} />
            </span>
            <RowHint>{tIssues(($) => $.detail.quick_action_runs_as, { name: targetName })}</RowHint>
          </CommandPrimitive.Item>
        );
      })}
    </PaletteGroup>
  );
}

export function IssueSnoozePage({ issue, query }: { issue: Issue; query: string }) {
  const { t } = useT("inbox");
  const wsId = useWorkspaceId();
  const palette = usePalette();
  const { candidates, filteredOptions, error, hasQuery } = useSnoozeChoices(query);
  const { snoozeIssue, unsnoozeIssue } = useIssueSnooze();
  const { data: snoozedList } = useQuery(snoozedInboxOptions(wsId));
  const snoozed = findSnoozedInboxIssue(snoozedList, issue.id);
  const snooze = (until: Date) => snoozeIssue(issue, until);

  type SnoozeEntry = {
    id: string;
    label: string;
    hint?: string;
    note?: string;
    keywords: string[];
    icon: "cancel" | "unsnooze" | "preset" | "parsed" | "custom";
    run: () => void;
  };

  const controlEntries: SnoozeEntry[] = [];
  if (snoozed?.standalone) {
    controlEntries.push({
      id: "cancel",
      label: t(($) => $.snooze.cancel),
      keywords: ["cancel", "clear", "remove", "取消"],
      icon: "cancel",
      run: () => unsnoozeIssue(issue.id, { discard: true }),
    });
  }
  if (snoozed) {
    controlEntries.push({
      id: "unsnooze",
      label: t(($) => $.snooze.unsnooze),
      keywords: ["unsnooze", "bring back", "inbox", "移回", "恢复"],
      icon: "unsnooze",
      run: () => unsnoozeIssue(issue.id),
    });
  }

  const matchedControls = filterByLabel(
    controlEntries,
    query,
    (entry) => entry.label,
    (entry) => entry.keywords,
  );
  const customEntry: SnoozeEntry = {
    id: "custom",
    label: t(($) => $.snooze.pick_time),
    keywords: ["custom", "date", "calendar", "自定义", "日期"],
    icon: "custom",
    run: () => openSnoozeDialog(snooze),
  };
  const customMatchedByQuery =
    hasQuery &&
    filterByLabel(
      [customEntry],
      query,
      (entry) => entry.label,
      (entry) => entry.keywords,
    ).length > 0;

  const visible: SnoozeEntry[] = [
    ...candidates.map((candidate) => ({
      id: candidate.id,
      label: candidate.label,
      note: candidate.note,
      keywords: [],
      icon: "parsed" as const,
      run: () => snooze(candidate.until),
    })),
    ...matchedControls,
    ...filteredOptions.map(({ preset, label, hint, until, keywords }) => ({
      id: preset,
      label,
      hint,
      keywords: [preset.replace(/_/g, " "), ...keywords],
      icon: "preset" as const,
      run: () => snooze(until),
    })),
    customEntry,
  ];

  const hasNonCustomMatch =
    candidates.length > 0 || matchedControls.length > 0 || filteredOptions.length > 0;
  const hasAnyMatch = hasNonCustomMatch || customMatchedByQuery;
  const errorMessage =
    !hasAnyMatch && error
      ? error === "past"
        ? t(($) => $.snooze.input_past)
        : error === "too_far"
          ? t(($) => $.snooze.input_too_far)
          : t(($) => $.snooze.input_invalid)
      : null;

  return (
    <PaletteGroup heading={snoozed ? t(($) => $.snooze.change_time) : t(($) => $.snooze.menu_title)}>
      {errorMessage && (
        <div
          role="status"
          className={`px-2 py-1.5 text-caption ${
            error === "past" || error === "too_far" ? "text-destructive" : "text-muted-foreground"
          }`}
        >
          {errorMessage}
        </div>
      )}
      {visible.map((entry) => (
        <CommandPrimitive.Item
          data-mc="palette-item"
          data-type="option"
          data-no-auto-select={
            entry.icon === "custom" && hasQuery && !hasAnyMatch ? "true" : undefined
          }
          key={entry.id}
          value={`snooze:${entry.id}`}
          onSelect={() => {
            palette.close();
            entry.run();
          }}
          className={ROW_CLASS}
        >
          {entry.icon === "cancel" ? (
            <X className={ROW_ICON_CLASS} />
          ) : entry.icon === "unsnooze" ? (
            <Undo2 className={ROW_ICON_CLASS} />
          ) : (
            <Clock className={entry.icon === "parsed" ? "size-4 shrink-0 text-brand" : ROW_ICON_CLASS} />
          )}
          <span className="min-w-0 flex-1 truncate">
            {entry.icon === "parsed" ? entry.label : <HighlightText text={entry.label} query={query} />}
          </span>
          {(entry.note || entry.hint) && <RowHint>{entry.note ?? entry.hint}</RowHint>}
        </CommandPrimitive.Item>
      ))}
    </PaletteGroup>
  );
}
