/**
 * Presence realtime — Layer 3 of the realtime stack. Listing-level (always
 * on while the user is inside a workspace).
 *
 * Invalidates the queries that back the presence dot:
 *   - runtimeListOptions      ← daemon:register, runtime sweeper transitions
 *   - agentListOptions        ← agent:status / created / archived / restored
 *   - agentTaskSnapshotOptions← task:queued / dispatch / completed / failed /
 *                               cancelled
 * and agentNameListOptions, the names of agents outside that list, on agent
 * edits (not on status_only updates, which rename nothing).
 *
 * Deliberately NOT subscribed (avoids cellular churn):
 *   - daemon:heartbeat — every 15s × in-online runtime; web also skips it
 *     (packages/core/realtime/use-realtime-sync.ts:147). An invalidate per
 *     heartbeat would refetch agents+runtimes+snapshot 4× a minute per
 *     online runtime — guaranteed to wedge the user on cellular.
 *   - task:progress / task:message — fire many times per active task. The
 *     presence cache only needs lifecycle transitions, not per-step updates.
 *
 * Reconnect: re-invalidate runtimes + agents + names + snapshot after missed events.
 */
import { useQueryClient } from "@tanstack/react-query";
import { useWSSubscriptions } from "@/lib/use-ws-subscriptions";

export function usePresenceRealtime() {
  const queryClient = useQueryClient();

  useWSSubscriptions(
    (ws, wsId) => {
      const runtimesKey = ["runtimes", wsId];
      const agentsKey = ["agents", wsId];
      const snapshotKey = ["agent-task-snapshot", wsId];

      const invalidateRuntimes = () =>
        queryClient.invalidateQueries({ queryKey: runtimesKey });
      const invalidateAgents = () =>
        queryClient.invalidateQueries({ queryKey: agentsKey });
      const invalidateAgentNames = () =>
        queryClient.invalidateQueries({ queryKey: ["agent-names", wsId] });
      const onAgentEvent = (payload: unknown) => {
        invalidateAgents();
        const { status_only } = (payload ?? {}) as { status_only?: boolean };
        if (status_only !== true) invalidateAgentNames();
      };
      const invalidateSnapshot = () =>
        queryClient.invalidateQueries({ queryKey: snapshotKey });

      return [
        // Daemon lifecycle; heartbeats deliberately omitted.
        ws.on("daemon:register", () => {
          invalidateRuntimes();
          invalidateAgents();
        }),

        // Agent identity churn — visible in pickers / chat header straight
        // away, so invalidate the cached list.
        ws.on("agent:status", onAgentEvent),
        ws.on("agent:created", onAgentEvent),
        ws.on("agent:archived", onAgentEvent),
        ws.on("agent:restored", onAgentEvent),

        // Task lifecycle — drives the workload dimension of presence and the
        // reserved-for-P1 peek sheet. progress / message intentionally absent.
        ws.on("task:queued", invalidateSnapshot),
        ws.on("task:dispatch", invalidateSnapshot),
        ws.on("task:completed", invalidateSnapshot),
        ws.on("task:failed", invalidateSnapshot),
        ws.on("task:cancelled", invalidateSnapshot),

        // Recover all presence inputs after missed sweeper transitions.
        ws.onReconnect(() => {
          invalidateRuntimes();
          invalidateAgents();
          invalidateAgentNames();
          invalidateSnapshot();
        }),
      ];
    },
    [queryClient],
  );
}
