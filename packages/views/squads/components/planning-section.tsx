"use client";

import { useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import { issueRouteRef } from "@multica/core/paths";
import {
  agentListOptions,
  memberListOptions,
  squadPlanningOptions,
  workspaceKeys,
} from "@multica/core/workspace/queries";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import type { Squad, SquadMember, SquadPlanningNode } from "@multica/core/types";
import type { IssueStatusCategory } from "@multica/core/types";
import {
  ChevronDown,
  Link2,
  UserPlus,
} from "@multica/ui/icons";
import { AppLink } from "../../navigation";
import { ActorAvatar } from "../../common/actor-avatar";
import { StatusIcon } from "../../issues/components/status-icon";
import {
  PickerEmpty,
  PickerItem,
  PickerSection,
} from "../../issues/components/pickers/property-picker";
import {
  ObjectSection,
  ObjectSectionCard,
} from "../../layout/object-page";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import { matchesPinyin } from "../../editor/extensions/pinyin-match";
import { toast } from "sonner";
import { useT } from "../../i18n";

// SquadPlanningSection — the F9 planning surface: the pending-dispatch
// queue, the parent/child tree with per-row assignee dispatch, and a
// per-member workload read-out. Read-only except the assignee dispatch,
// which is the one action the human leader performs from here; agent-led
// squads render the same data read-only.
export function SquadPlanningSection({
  squad,
  members,
  getEntityName,
}: {
  squad: Squad;
  members: SquadMember[];
  getEntityName: (type: string, id: string) => string;
}) {
  const { t } = useT("squads");
  const wsId = useWorkspaceId();
  const queryClient = useQueryClient();
  const { data: planning } = useQuery(squadPlanningOptions(wsId, squad.id));
  const { data: agents = [] } = useQuery(agentListOptions(wsId));
  const { data: wsMembers = [] } = useQuery(memberListOptions(wsId));
  const { categoryOf, colorOf, iconOf } = useIssueStatuses(wsId);

  const roster = useMemo(() => {
    const agentNames = new Map(agents.map((a) => [a.id, a.name]));
    const memberNames = new Map(wsMembers.map((m) => [m.user_id, m.name]));
    return members.map((m) => ({
      type: m.member_type,
      id: m.member_id,
      name:
        m.member_type === "agent"
          ? agentNames.get(m.member_id) ?? m.member_id.slice(0, 8)
          : memberNames.get(m.member_id) ?? m.member_id.slice(0, 8),
    }));
  }, [members, agents, wsMembers]);

  const dispatch = useMutation({
    mutationFn: (input: { issueId: string; type: "member" | "agent"; id: string }) =>
      api.updateIssue(input.issueId, { assignee_type: input.type, assignee_id: input.id }),
    onSuccess: () => {
      queryClient.invalidateQueries({
        queryKey: workspaceKeys.squadPlanning(wsId, squad.id),
      });
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t(($) => $.planning.dispatch_failed));
    },
  });

  const issues = planning?.issues ?? [];
  const awaiting = issues.filter((i) => i.awaiting_dispatch);

  const workload = useMemo(() => {
    const counts = new Map<string, { name: string; open: number }>();
    const isDone = (status: string) => status === "done" || status === "cancelled";
    for (const node of allNodes(issues)) {
      if (isDone(node.status) || !node.assignee_type || !node.assignee_id) continue;
      const key = `${node.assignee_type}:${node.assignee_id}`;
      const entry = counts.get(key) ?? {
        name: getEntityName(node.assignee_type, node.assignee_id),
        open: 0,
      };
      entry.open += 1;
      counts.set(key, entry);
    }
    return [...counts.entries()]
      .map(([key, v]) => ({ key, ...v }))
      .sort((a, b) => b.open - a.open);
  }, [issues, getEntityName]);

  return (
    <ObjectSection title={t(($) => $.planning.title)} count={issues.length}>
      <ObjectSectionCard>
        {/* Pending dispatch queue */}
        <div className="mb-4">
          <p className="mb-1.5 text-caption font-medium text-muted-foreground">
            {t(($) => $.planning.queue_title)}
          </p>
          {awaiting.length === 0 ? (
            <p className="text-caption text-muted-foreground">
              {t(($) => $.planning.queue_empty)}
            </p>
          ) : (
            <ul className="space-y-1">
              {awaiting.map((node) => (
                <li key={node.id} className="flex min-w-0 flex-wrap items-center gap-2 text-body">
                  <PlanningIssueLink node={node} />
                  <span className="shrink-0 rounded-sm border border-warning/40 bg-warning/10 px-1 text-caption text-warning">
                    {node.children.length === 0
                      ? t(($) => $.planning.awaiting_no_plan)
                      : t(($) => $.planning.awaiting_unassigned, {
                          count: node.children.filter((c) => !c.assignee_id).length,
                        })}
                  </span>
                </li>
              ))}
            </ul>
          )}
        </div>

        {/* Parent/child tree */}
        <div className="mb-4">
          <p className="mb-1.5 text-caption font-medium text-muted-foreground">
            {t(($) => $.planning.tree_title)}
          </p>
          {issues.length === 0 ? (
            <p className="text-caption text-muted-foreground">
              {t(($) => $.planning.empty)}
            </p>
          ) : (
            <ul className="space-y-2">
              {issues.map((node) => (
                <li key={node.id}>
                  <PlanningRow
                    node={node}
                    depth={0}
                    roster={roster}
                    onDispatch={(type, id) =>
                      dispatch.mutate({ issueId: node.id, type, id })
                    }
                    statusCategoryOf={categoryOf}
                    statusColorOf={colorOf}
                    statusIconOf={iconOf}
                  />
                  {node.children.map((child) => (
                    <PlanningRow
                      key={child.id}
                      node={child}
                      depth={1}
                      roster={roster}
                      onDispatch={(type, id) =>
                        dispatch.mutate({ issueId: child.id, type, id })
                      }
                      statusCategoryOf={categoryOf}
                      statusColorOf={colorOf}
                      statusIconOf={iconOf}
                    />
                  ))}
                </li>
              ))}
            </ul>
          )}
        </div>

        {/* Workload overview */}
        <div>
          <p className="mb-1.5 text-caption font-medium text-muted-foreground">
            {t(($) => $.planning.workload_title)}
          </p>
          {workload.length === 0 ? (
            <p className="text-caption text-muted-foreground">
              {t(($) => $.planning.workload_empty)}
            </p>
          ) : (
            <div className="flex flex-wrap items-center gap-1.5">
              {workload.map((w) => (
                <span
                  key={w.key}
                  className="inline-flex items-center gap-1 rounded-sm border bg-muted/40 px-1.5 py-0.5 text-caption"
                >
                  <span className="max-w-[160px] truncate">{w.name}</span>
                  <span className="tabular-nums text-muted-foreground">× {w.open}</span>
                </span>
              ))}
            </div>
          )}
        </div>
      </ObjectSectionCard>
    </ObjectSection>
  );
}

// Depth-first walk in render order.
function allNodes(issues: SquadPlanningNode[]): SquadPlanningNode[] {
  const out: SquadPlanningNode[] = [];
  for (const node of issues) {
    out.push(node);
    out.push(...allNodes(node.children));
  }
  return out;
}

function PlanningIssueLink({ node }: { node: SquadPlanningNode }) {
  return (
    <AppLink
      href={issueRouteRef({ id: node.id, identifier: node.identifier })}
      className="shrink-0 font-mono text-caption uppercase transition-colors hover:text-foreground"
    >
      {node.identifier}
    </AppLink>
  );
}

function PlanningRow({
  node,
  depth,
  roster,
  onDispatch,
  statusCategoryOf,
  statusColorOf,
  statusIconOf,
}: {
  node: SquadPlanningNode;
  depth: number;
  roster: { type: "member" | "agent"; id: string; name: string }[];
  onDispatch: (type: "member" | "agent", id: string) => void;
  statusCategoryOf: (status: string) => IssueStatusCategory;
  statusColorOf: (status: string) => string | null;
  statusIconOf: (status: string) => string | null;
}) {
  const { t } = useT("squads");
  const [pickerOpen, setPickerOpen] = useState(false);
  const [filter, setFilter] = useState("");
  const assigneeName =
    node.assignee_type && node.assignee_id
      ? roster.find((m) => m.type === node.assignee_type && m.id === node.assignee_id)?.name
      : null;

  const q = filter.trim().toLowerCase();
  const matches = (name: string) =>
    !q || name.toLowerCase().includes(q) || matchesPinyin(name, q);
  const agents = roster.filter((m) => m.type === "agent" && matches(m.name));
  const memberRows = roster.filter((m) => m.type === "member" && matches(m.name));

  return (
    <div
      className={`flex min-w-0 items-center gap-2 py-0.5 ${depth > 0 ? "ml-6 border-l pl-3" : ""}`}
    >
      <StatusIcon
        status={node.status}
        category={statusCategoryOf(node.status)}
        color={statusColorOf(node.status)}
        icon={statusIconOf(node.status)}
        className="h-3.5 w-3.5 shrink-0"
      />
      <AppLink
        href={issueRouteRef({ id: node.id, identifier: node.identifier })}
        className="shrink-0 font-mono text-caption uppercase text-muted-foreground transition-colors hover:text-foreground"
      >
        {node.identifier}
      </AppLink>
      <AppLink
        href={issueRouteRef({ id: node.id, identifier: node.identifier })}
        className="min-w-0 flex-1 truncate text-body transition-colors hover:text-foreground"
        title={node.title}
      >
        {node.title}
      </AppLink>
      {node.stage != null && (
        <span className="shrink-0 rounded-sm bg-muted px-1 text-caption text-muted-foreground">
          {t(($) => $.planning.stage_chip, { stage: node.stage })}
        </span>
      )}
      {node.due_date && (
        <span className="shrink-0 text-caption text-muted-foreground tabular-nums">
          {node.due_date}
        </span>
      )}
      {node.blocked_by
        .filter((b) => !b.closed)
        .map((b) => (
          <span
            key={b.identifier}
            className="inline-flex shrink-0 items-center gap-0.5 rounded-sm border border-destructive/40 px-1 text-caption text-destructive"
            title={t(($) => $.planning.blocked_by, { id: b.identifier })}
          >
            <Link2 className="h-3 w-3" />
            {b.identifier}
          </span>
        ))}
      <Popover open={pickerOpen} onOpenChange={setPickerOpen}>
        <PopoverTrigger className="inline-flex h-7 shrink-0 items-center gap-1.5 rounded-md border bg-background px-2 text-caption transition-colors hover:bg-muted">
          {node.assignee_type && node.assignee_id ? (
            <>
              <ActorAvatar actorType={node.assignee_type} actorId={node.assignee_id} size="xs" />
              <span className="max-w-[120px] truncate">
                {assigneeName ?? node.assignee_id.slice(0, 8)}
              </span>
            </>
          ) : (
            <>
              <UserPlus className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
              <span className="text-muted-foreground">
                {t(($) => $.planning.unassigned)}
              </span>
            </>
          )}
          <ChevronDown className="h-3 w-3 shrink-0 text-muted-foreground" />
        </PopoverTrigger>
        <PopoverContent align="end" className="w-64 p-0">
          <div className="border-b px-2 py-1.5">
            <input
              type="text"
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
              placeholder={t(($) => $.planning.picker_search_placeholder)}
              className="w-full bg-transparent text-body placeholder:text-muted-foreground outline-none"
            />
          </div>
          <div className="max-h-64 overflow-y-auto p-1">
            {agents.length > 0 && (
              <PickerSection label={t(($) => $.dispatch_panel.group_agents)}>
                {agents.map((m) => (
                  <PickerItem
                    key={m.id}
                    selected={node.assignee_type === "agent" && node.assignee_id === m.id}
                    onClick={() => {
                      onDispatch("agent", m.id);
                      setPickerOpen(false);
                    }}
                  >
                    <ActorAvatar actorType="agent" actorId={m.id} size="sm" />
                    <span className="truncate">{m.name}</span>
                  </PickerItem>
                ))}
              </PickerSection>
            )}
            {memberRows.length > 0 && (
              <PickerSection label={t(($) => $.dispatch_panel.group_members)}>
                {memberRows.map((m) => (
                  <PickerItem
                    key={m.id}
                    selected={node.assignee_type === "member" && node.assignee_id === m.id}
                    onClick={() => {
                      onDispatch("member", m.id);
                      setPickerOpen(false);
                    }}
                  >
                    <ActorAvatar actorType="member" actorId={m.id} size="sm" />
                    <span className="truncate">{m.name}</span>
                  </PickerItem>
                ))}
              </PickerSection>
            )}
            {agents.length === 0 && memberRows.length === 0 && <PickerEmpty />}
          </div>
        </PopoverContent>
      </Popover>
    </div>
  );
}
