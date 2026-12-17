/**
 * Centralized URL path builder. All navigation in shared packages (packages/views)
 * MUST go through this module — no hardcoded string paths.
 *
 * Two kinds of paths:
 *  - workspace-scoped: paths.workspace(slug).xxx() — carry workspace in URL
 *  - global: paths.login(), paths.newWorkspace(), paths.invite(id) — pre-workspace routes
 *
 * Why pure functions + builder pattern:
 *  - Changing a route shape (e.g. adding workspace slug prefix) becomes a single-file edit
 *  - IDs are always URL-encoded here so callers can't forget
 *  - Zero runtime deps means this module is safe in Node (tests) and browsers
 */

const encode = (id: string) => encodeURIComponent(id);

declare const issueRouteRefBrand: unique symbol;

/**
 * The `{segment}` of an `/{ws}/issues/{segment}` link: the issue's identifier
 * (`MUL-123`), or its UUID only when the identifier is unknown. The issue page
 * rewrites a UUID address to the identifier once the issue loads, and on web
 * that rewrite mounts the page and refetches the issue a second time.
 *
 * Branded so a bare `issue.id` cannot reach `issueDetail`: build one with
 * `issueRouteRef`, or with `useIssueRouteRef` (`@multica/core/issues/canonical-id`)
 * when only the UUID is at hand.
 */
export type IssueRouteRef = string & { readonly [issueRouteRefBrand]: true };

/**
 * The route segment for an issue. `identifier` is a required key so a caller
 * that has none says so with `identifier: null`.
 */
export function issueRouteRef(issue: { id: string; identifier: string | null | undefined }): IssueRouteRef {
  return (issue.identifier || issue.id) as IssueRouteRef;
}

/**
 * `?focus=` token that scrolls the agent's General settings to its
 * conversation-starters editor and flashes it. Lives here because it is URL
 * vocabulary: `agentConversationStarters()` writes it and the page reads it,
 * and a shared constant is what stops the two from drifting apart.
 */
export const AGENT_FOCUS_CONVERSATION_STARTERS = "conversation_starters";

/**
 * My agents' work is the My issues route with `?scope=agents`. It is URL
 * vocabulary rather than stored state so every tab and window keeps its own
 * — a Cmd-click opens it beside My issues, and one tab's switch leaves the
 * others alone.
 */
const MY_AGENTS_SCOPE = "agents";

/** Whether a My issues URL's search params open My agents' work. */
export function isMyAgentsSearch(searchParams: URLSearchParams): boolean {
  return searchParams.get("scope") === MY_AGENTS_SCOPE;
}

function workspaceScoped(slug: string) {
  const ws = `/${encode(slug)}`;
  return {
    root: () => `${ws}/issues`,
    usage: () => `${ws}/usage`,
    composeIssue: (draftId: string) => `${ws}/compose/${encode(draftId)}`,
    issues: () => `${ws}/issues`,
    issueDetail: (ref: IssueRouteRef) => `${ws}/issues/${encode(ref)}`,
    // Opens the newest upload of the deliverable named `filename` on this
    // issue. Addresses the file by name, not by attachment id, so the link
    // keeps pointing at the latest version as new ones are uploaded.
    issueDeliverable: (ref: IssueRouteRef, filename: string) =>
      `${ws}/issues/${encode(ref)}/deliverables/${encode(filename)}`,
    projects: () => `${ws}/projects`,
    projectDetail: (id: string) => `${ws}/projects/${encode(id)}`,
    autopilots: () => `${ws}/autopilots`,
    autopilotDetail: (id: string) => `${ws}/autopilots/${encode(id)}`,
    agents: () => `${ws}/agents`,
    // Step 1 of agent creation: choose where the agent runs.
    newAgent: () => `${ws}/agents/new`,
    // Step 2: configure the agent on the chosen runtime. A real route so a
    // half-filled form survives a refresh and can be linked to directly.
    newAgentManual: () => `${ws}/agents/new/manual`,
    // Step 3: the agent exists; offer its first uses.
    newAgentDone: (agentId: string) =>
      `${ws}/agents/new/done/${encode(agentId)}`,
    // One creation conversation. It is a durable object, not a step of the
    // routes above: it survives leaving the studio and is resumed later, so it
    // owns an address instead of being a query param on the screen that started it.
    newAgentAiSession: (sessionId: string) =>
      `${ws}/agents/new/ai/${encode(sessionId)}`,
    agentDetail: (id: string) => `${ws}/agents/${encode(id)}`,
    // The agent's General settings, scrolled to its conversation starters.
    agentConversationStarters: (id: string) =>
      `${ws}/agents/${encode(id)}?view=general&focus=${AGENT_FOCUS_CONVERSATION_STARTERS}`,
    memberDetail: (id: string) => `${ws}/members/${encode(id)}`,
    squads: () => `${ws}/squads`,
    squadDetail: (id: string) => `${ws}/squads/${encode(id)}`,
    inbox: () => `${ws}/inbox`,
    chat: () => `${ws}/chat`,
    chatWithAgent: (agentId: string) =>
      `${ws}/chat?agent=${encode(agentId)}`,
    chatSession: (sessionId: string) =>
      `${ws}/chat?session=${encode(sessionId)}`,
    chatTopic: (sessionId: string, topicId: string) =>
      `${ws}/chat?session=${encode(sessionId)}&topic=${encode(topicId)}`,
    myIssues: () => `${ws}/my-issues`,
    myAgents: () => `${ws}/my-issues?scope=${MY_AGENTS_SCOPE}`,
    views: () => `${ws}/views`,
    runtimes: () => `${ws}/runtimes`,
    runtimeDetail: (id: string) => `${ws}/runtimes/${encode(id)}`,
    runtimeSettings: (machineId: string, runtimeId: string) =>
      `${ws}/runtimes/${encode(machineId)}/runtime/${encode(runtimeId)}`,
    docs: () => `${ws}/docs`,
    docDetail: (id: string) => `${ws}/docs/${encode(id)}`,
    docHistory: (id: string) => `${ws}/docs/${encode(id)}/history`,
    docFolder: (id: string) => `${ws}/docs/folders/${encode(id)}`,
    skills: () => `${ws}/skills`,
    skillDetail: (id: string) => `${ws}/skills/${encode(id)}`,
    apps: () => `${ws}/apps`,
    appDetail: (toolkitSlug: string) => `${ws}/apps/${encode(toolkitSlug)}`,
    settings: () => `${ws}/settings`,
    attachmentPreview: (id: string) => `${ws}/attachments/${encode(id)}/preview`,
  };
}

export const paths = {
  workspace: workspaceScoped,

  // Global (pre-workspace) routes
  login: () => "/login",
  newWorkspace: () => "/workspaces/new",
  invite: (id: string) => `/invite/${encode(id)}`,
  invitations: () => "/invitations",
  onboarding: () => "/onboarding",
  authCallback: () => "/auth/callback",
  root: () => "/",
};

export type WorkspacePaths = ReturnType<typeof workspaceScoped>;

// Prefixes — not slug names — because we match against full URL paths.
// A path is global if it equals or begins with any of these.
// Note: `/workspaces/` (trailing slash) is the prefix — `workspaces` is reserved,
// so any path starting with `/workspaces/...` is system-owned, not user-owned.
const GLOBAL_PREFIXES = ["/login", "/workspaces/", "/invite/", "/invitations", "/onboarding", "/auth/", "/logout", "/signup"];

export function isGlobalPath(path: string): boolean {
  return GLOBAL_PREFIXES.some((p) => path === p || path.startsWith(p));
}
