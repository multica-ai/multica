"use client";

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { useWorkspacePresenceMap } from "@multica/core/agents";
import type { AgentPresenceDetail } from "@multica/core/agents";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspacePaths } from "@multica/core/paths";
import { runtimeListOptions } from "@multica/core/runtimes/queries";
import { agentListOptions } from "@multica/core/workspace/queries";
import type { Agent, AgentRuntime } from "@multica/core/types";
import { useT } from "../../i18n";
import { buildRuntimeMachines } from "../../runtimes/components/runtime-machines";

const EMPTY_AGENTS: Agent[] = [];
const EMPTY_RUNTIMES: AgentRuntime[] = [];

/**
 * Queued work on a runtime that is not online cannot start until the runtime
 * comes back — the same "stuck" reading the agent presence chip renders in
 * amber. On an online runtime a queued task is just waiting to be claimed.
 */
export function isAgentStuck(detail: AgentPresenceDetail | undefined): boolean {
  return !!detail && detail.availability !== "online" && detail.queuedCount > 0;
}

/** Live (non-archived) agents bucketed by what the team panel surfaces. */
export function useTeamAgentStatus(wsId: string | undefined) {
  const { data: agents = EMPTY_AGENTS } = useQuery({
    ...agentListOptions(wsId ?? ""),
    enabled: !!wsId,
  });
  const { byAgent, loading } = useWorkspacePresenceMap(wsId);
  return useMemo(() => {
    const live = agents.filter((agent) => !agent.archived_at);
    const stuck: Agent[] = [];
    const working: Agent[] = [];
    for (const agent of live) {
      const detail = byAgent.get(agent.id);
      if (isAgentStuck(detail)) stuck.push(agent);
      else if (detail?.workload === "working") working.push(agent);
    }
    return { loading: !!wsId && loading, agents: live, stuck, working, byAgent };
  }, [agents, byAgent, loading, wsId]);
}

/**
 * Runs waiting on the viewer's own offline machines. A teammate's machine is
 * left out: only its owner can bring it back.
 */
export function summarizeOwnOfflineRuns({
  stuck,
  byAgent,
  runtimes,
  userId,
  now,
}: {
  stuck: readonly Agent[];
  byAgent: ReadonlyMap<string, AgentPresenceDetail>;
  runtimes: AgentRuntime[];
  userId: string | null | undefined;
  now: number;
}): { count: number; machines: { id: string; title: string }[] } {
  const ownRuntimeIds = new Set(
    userId ? runtimes.filter((r) => r.owner_id === userId).map((r) => r.id) : [],
  );
  const waitingRuntimeIds = new Set<string>();
  let count = 0;
  for (const agent of stuck) {
    if (!ownRuntimeIds.has(agent.runtime_id)) continue;
    waitingRuntimeIds.add(agent.runtime_id);
    count += byAgent.get(agent.id)?.queuedCount ?? 0;
  }
  if (count === 0) return { count: 0, machines: [] };
  // Built from every runtime so titles match the Runtimes page.
  const machines = buildRuntimeMachines(runtimes, { now })
    .filter((machine) => machine.runtimes.some((r) => waitingRuntimeIds.has(r.id)))
    .map(({ id, title }) => ({ id, title }));
  return { count, machines };
}

/**
 * The one rule behind every navigation-level offline alert (sidebar pill, icon
 * dots, Settings count, bottom bar). Null when there is nothing for the viewer
 * to act on.
 */
export function useOwnOfflineRunsAlert(
  wsId: string | undefined,
): { count: number; label: string; href: string } | null {
  const { t } = useT("layout");
  const p = useWorkspacePaths();
  const userId = useAuthStore((s) => s.user?.id);
  const { stuck, byAgent } = useTeamAgentStatus(wsId);
  const { data: runtimes = EMPTY_RUNTIMES } = useQuery({
    ...runtimeListOptions(wsId ?? ""),
    enabled: !!wsId,
  });
  const { count, machines } = useMemo(
    () => summarizeOwnOfflineRuns({ stuck, byAgent, runtimes, userId, now: Date.now() }),
    [stuck, byAgent, runtimes, userId],
  );
  if (count === 0) return null;
  const machine = machines.length === 1 ? machines[0] : undefined;
  return machine
    ? {
        count,
        label: t(($) => $.panels.team.machine_offline, { count, machine: machine.title }),
        href: p.runtimeDetail(machine.id),
      }
    : { count, label: t(($) => $.panels.team.stuck, { count }), href: p.runtimes() };
}
