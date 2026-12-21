import { useMutation, useQueryClient } from "@tanstack/react-query";
import { z } from "zod";
import { api, ApiError, parseWithFallback } from "../api";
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
  /** Authenticated user starting onboarding; scopes agent reuse to this owner. */
  ownerId?: string;
  name: string;
  description: string;
  instructions: string;
}

export interface BootstrapStarterAgentResult {
  agent: Agent;
  chatSession: ChatSession;
}

const MAX_CREATE_ATTEMPTS = 3;

const NonEmptyIdSchema = z.string().trim().min(1);

const StarterAgentSchema = z
  .object({
    id: NonEmptyIdSchema,
    workspace_id: z.string().optional(),
    name: z.string().default(""),
    description: z.string().optional(),
    instructions: z.string().optional(),
    runtime_id: z.string().nullable().optional(),
    model: z.string().optional(),
    owner_id: z.string().nullable().optional(),
    archived_at: z.string().nullable().optional(),
  })
  .loose();

const StarterAgentListSchema = z
  .array(StarterAgentSchema.catch({ id: "", name: "" }))
  .transform((agents) => agents.filter((agent) => agent.id.length > 0))
  .default([]);

const StarterChatSessionSchema = z
  .object({
    id: NonEmptyIdSchema,
    agent_id: z.string().default(""),
    project_id: z.string().nullable().optional(),
    status: z.enum(["active", "archived"]).catch("active"),
    last_message: z.unknown().nullable().optional(),
    has_unread: z.boolean().optional(),
    channel_source: z.unknown().optional(),
    created_at: z.string().default(""),
  })
  .loose();

const StarterChatSessionListSchema = z
  .array(
    StarterChatSessionSchema.catch({
      id: "",
      agent_id: "",
      status: "active",
      created_at: "",
    }),
  )
  .transform((sessions) => sessions.filter((session) => session.id.length > 0))
  .default([]);

function isStarterAgentName(candidate: string, baseName: string): boolean {
  if (candidate === baseName) return true;
  const prefix = `${baseName} `;
  if (!candidate.startsWith(prefix)) return false;
  const suffix = candidate.slice(prefix.length);
  return /^[2-9]\d*$/.test(suffix) || /^[1-9]\d+$/.test(suffix);
}

function nextAvailableStarterName(
  baseName: string,
  agents: Array<{ name: string; archived_at?: string | null }>,
  triedNames: ReadonlySet<string>,
): string {
  const taken = new Set(
    agents.filter((a) => !a.archived_at).map((a) => a.name),
  );
  if (!taken.has(baseName) && !triedNames.has(baseName)) return baseName;
  for (let i = 2; ; i++) {
    const candidate = `${baseName} ${i}`;
    if (!taken.has(candidate) && !triedNames.has(candidate)) return candidate;
  }
}

type ParsedStarterAgent = z.infer<typeof StarterAgentSchema>;
type ParsedStarterChatSession = z.infer<typeof StarterChatSessionSchema>;

function matchesStarterAgent(
  agent: Pick<
    Agent,
    | "archived_at"
    | "workspace_id"
    | "name"
    | "runtime_id"
    | "model"
    | "owner_id"
    | "instructions"
    | "description"
  >,
  input: BootstrapStarterAgentInput,
): boolean {
  if (agent.archived_at) return false;
  if (agent.workspace_id && agent.workspace_id !== input.workspaceId) {
    return false;
  }
  if (!isStarterAgentName(agent.name, input.name)) return false;
  if (agent.runtime_id !== input.runtimeId) return false;
  if ((agent.model ?? "") !== (input.model ?? "")) return false;
  if (input.ownerId && agent.owner_id !== input.ownerId) return false;
  if (agent.instructions !== input.instructions) return false;
  if (
    agent.description !== undefined &&
    agent.description !== input.description
  ) {
    return false;
  }
  return true;
}

function isBlankDirectSession(
  session: Pick<
    ChatSession,
    | "agent_id"
    | "project_id"
    | "status"
    | "last_message"
    | "channel_source"
    | "has_unread"
  >,
  agentId: string,
): boolean {
  return (
    session.agent_id === agentId &&
    session.status === "active" &&
    !session.project_id &&
    !session.last_message &&
    !session.channel_source &&
    !session.has_unread
  );
}

async function listValidatedAgents(
  input: BootstrapStarterAgentInput,
): Promise<Agent[]> {
  const raw: unknown = await api.listAgents(
    { workspace_id: input.workspaceId },
    input.workspaceSlug,
  );
  return parseWithFallback(raw, StarterAgentListSchema, [], {
    endpoint: "GET /api/agents",
  }) as unknown as Agent[];
}

async function listValidatedActiveSessions(
  input: BootstrapStarterAgentInput,
): Promise<ChatSession[]> {
  const raw: unknown = await api.listChatSessions(
    { status: "active" },
    input.workspaceSlug,
  );
  return parseWithFallback(raw, StarterChatSessionListSchema, [], {
    endpoint: "GET /api/chat/sessions",
  }) as unknown as ChatSession[];
}

/**
 * Provisions an ordinary, non-privileged starter agent via the standard
 * `POST /api/agents` API and opens a blank chat session with it.
 *
 * Only reuses an existing agent when it provably belongs to this onboarding
 * configuration (same owner, selected runtime, selected model, starter name,
 * and starter instructions). On retry or page refresh, reuses an existing
 * blank direct session for that starter agent rather than creating a duplicate
 * or taking over a historical conversation with messages.
 */
export async function bootstrapStarterAgent(
  input: BootstrapStarterAgentInput,
): Promise<BootstrapStarterAgentResult> {
  let knownAgents = await listValidatedAgents(input);
  let agent = knownAgents.find((a) => matchesStarterAgent(a, input));
  let reusedAgent = Boolean(agent);

  if (!agent) {
    let lastError: unknown = null;
    const triedNames = new Set<string>();
    for (let attempt = 0; attempt < MAX_CREATE_ATTEMPTS; attempt++) {
      const candidateName = nextAvailableStarterName(
        input.name,
        knownAgents,
        triedNames,
      );
      triedNames.add(candidateName);
      try {
        const rawCreated: unknown = await api.createAgent(
          {
            name: candidateName,
            description: input.description,
            instructions: input.instructions,
            runtime_id: input.runtimeId,
            model: input.model || undefined,
            visibility: "workspace",
            max_concurrent_tasks: 3,
          },
          input.workspaceSlug,
        );
        const parsedAgent = parseWithFallback<ParsedStarterAgent | null>(
          rawCreated,
          StarterAgentSchema,
          null,
          { endpoint: "POST /api/agents" },
        );
        if (!parsedAgent) {
          throw new Error("Starter agent creation returned an invalid response");
        }
        if (parsedAgent.runtime_id && parsedAgent.runtime_id !== input.runtimeId) {
          throw new Error(
            "Starter agent was bound to a different runtime than selected",
          );
        }
        agent = parsedAgent as unknown as Agent;
        break;
      } catch (err) {
        if (err instanceof ApiError && err.status === 409) {
          lastError = err;
          knownAgents = await listValidatedAgents(input);
          const match = knownAgents.find((a) => matchesStarterAgent(a, input));
          if (match) {
            agent = match;
            reusedAgent = true;
            break;
          }
          continue;
        }
        throw err;
      }
    }
    if (!agent) {
      throw lastError ?? new Error("Failed to create starter agent");
    }
  }

  let chatSession: ChatSession | null = null;

  if (reusedAgent) {
    const activeSessions = await listValidatedActiveSessions(input);
    const blankSessions = activeSessions.filter((s) =>
      isBlankDirectSession(s, agent.id),
    );
    if (blankSessions.length > 0) {
      blankSessions.sort((a, b) => a.created_at.localeCompare(b.created_at));
      chatSession = blankSessions[0]!;
    }
  }

  if (!chatSession) {
    const rawSession: unknown = await api.createChatSession(
      { agent_id: agent.id, reuse_if_empty: true },
      input.workspaceSlug,
    );
    const parsedSession = parseWithFallback<ParsedStarterChatSession | null>(
      rawSession,
      StarterChatSessionSchema,
      null,
      { endpoint: "POST /api/chat/sessions" },
    );
    if (!parsedSession) {
      throw new Error(
        "Starter chat session creation returned an invalid response",
      );
    }
    chatSession = parsedSession as unknown as ChatSession;
  }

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
