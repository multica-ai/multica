import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api, ApiError } from "../api";
import { chatKeys } from "../chat/queries";
import type { Agent, ChatSession } from "../types";
import { workspaceKeys } from "../workspace/queries";

export interface BootstrapStarterAgentInput {
  workspaceId: string;
  /**
   * Slug of the workspace being set up. Sent explicitly on every call rather
   * than relying on the global current-workspace singleton, which desktop tabs
   * can reclaim mid-flow.
   */
  workspaceSlug: string;
  runtimeId: string;
  /** Runtime model for the starter agent. Empty falls back to runtime default. */
  model?: string;
  name: string;
  description: string;
  instructions: string;
}

export interface BootstrapStarterAgentResult {
  agent: Agent;
  chatSession: ChatSession;
}

/**
 * Provisions an ordinary, non-privileged starter agent via the standard
 * `POST /api/agents` API (reusing an existing active workspace agent if one
 * already exists) and opens a blank chat session with it.
 *
 * Unlike the removed Mika flow, this creates a regular user-owned agent with
 * editable instructions and no hidden kickoff or opening messages.
 */
export async function bootstrapStarterAgent(
  input: BootstrapStarterAgentInput,
): Promise<BootstrapStarterAgentResult> {
  const existingAgents = await api.listAgents(
    { workspace_id: input.workspaceId },
    input.workspaceSlug,
  );
  let agent = existingAgents.find((a) => !a.archived_at);

  if (!agent) {
    try {
      agent = await api.createAgent(
        {
          name: input.name,
          description: input.description,
          instructions: input.instructions,
          runtime_id: input.runtimeId,
          model: input.model || undefined,
          visibility: "workspace",
          max_concurrent_tasks: 3,
        },
        input.workspaceSlug,
      );
    } catch (err) {
      // A concurrent tab or retry after an earlier request committed can hit
      // the per-workspace active-name uniqueness check (409). Recover by
      // reloading the workspace's active agents.
      if (err instanceof ApiError && err.status === 409) {
        const refreshed = await api.listAgents(
          { workspace_id: input.workspaceId },
          input.workspaceSlug,
        );
        const match =
          refreshed.find((a) => !a.archived_at && a.name === input.name) ??
          refreshed.find((a) => !a.archived_at);
        if (match) {
          agent = match;
        } else {
          throw err;
        }
      } else {
        throw err;
      }
    }
  }

  const chatSession = await api.createChatSession(
    { agent_id: agent.id },
    input.workspaceSlug,
  );

  return { agent, chatSession };
}

export function useBootstrapStarterAgent(workspaceId: string) {
  const qc = useQueryClient();

  return useMutation({
    mutationFn: (input: BootstrapStarterAgentInput) =>
      bootstrapStarterAgent(input),
    onSuccess: () => {
      if (!workspaceId) return;
      qc.invalidateQueries({ queryKey: workspaceKeys.agents(workspaceId) });
      qc.invalidateQueries({
        queryKey: chatKeys.sessions(workspaceId),
      });
    },
  });
}
