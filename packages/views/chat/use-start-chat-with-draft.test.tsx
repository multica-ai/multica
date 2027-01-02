import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createChatStore, DRAFT_NEW_SESSION, registerChatStore, useChatStore } from "@multica/core/chat";
import type { StorageAdapter } from "@multica/core/types";

// Which agent a prefilled chat goes to: the first preferred agent the user
// may chat with, then the agent they last chatted with, then the first one
// they may use. An agent they may not use is skipped, never addressed.

const { pushMock, AGENTS } = vi.hoisted(() => ({
  pushMock: vi.fn(),
  AGENTS: [
    { id: "agent-a", archived_at: null, permitted: true },
    { id: "agent-b", archived_at: null, permitted: true },
    { id: "agent-private", archived_at: null, permitted: false },
    { id: "agent-archived", archived_at: "2026-01-01T00:00:00Z", permitted: true },
  ],
}));

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (s: { user: { id: string } }) => unknown) => selector({ user: { id: "user-1" } }),
}));
vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return { ...actual, useWorkspacePaths: () => actual.paths.workspace("acme") };
});
vi.mock("@multica/core/workspace/queries", () => ({
  agentListOptions: () => ({ queryKey: ["agents"], queryFn: () => Promise.resolve(AGENTS) }),
  memberListOptions: () => ({ queryKey: ["members"], queryFn: () => Promise.resolve([{ user_id: "user-1", role: "member" }]) }),
}));
vi.mock("../issues/components/pickers/assignee-picker", () => ({
  canAssignAgent: (agent: { permitted: boolean }) => agent.permitted,
}));
vi.mock("../navigation", () => ({ useNavigation: () => ({ push: pushMock }) }));

import { useStartChatWithDraft } from "./use-start-chat-with-draft";

function selectAgent(id: string) {
  const values = new Map<string, string>();
  const storage: StorageAdapter = {
    getItem: (key) => values.get(key) ?? null,
    setItem: (key, value) => { values.set(key, value); },
    removeItem: (key) => { values.delete(key); },
  };
  registerChatStore(createChatStore({ storage }));
  useChatStore.getState().setSelectedAgentId(id);
}

function wrapper({ children }: { children: ReactNode }) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
}

async function renderStart() {
  const hook = renderHook(() => useStartChatWithDraft(), { wrapper });
  await waitFor(() => expect(hook.result.current).not.toBeNull());
  return hook;
}

describe("useStartChatWithDraft", () => {
  beforeEach(() => {
    pushMock.mockClear();
    selectAgent("agent-b");
  });

  it("addresses the first preferred agent the user may chat with", async () => {
    const { result } = await renderStart();

    result.current!("hello", ["agent-private", null, "agent-a"]);

    expect(pushMock).toHaveBeenCalledWith("/acme/chat?agent=agent-a");
    expect(useChatStore.getState().inputDrafts[DRAFT_NEW_SESSION]).toBe("hello");
  });

  it("falls back to the last chat agent when no preferred agent is usable", async () => {
    const { result } = await renderStart();

    result.current!("hello", ["agent-private", "agent-archived"]);

    expect(pushMock).toHaveBeenCalledWith("/acme/chat?agent=agent-b");
  });

  it("falls back to the first usable agent when the last chat agent is not usable", async () => {
    selectAgent("agent-private");
    const { result } = await renderStart();

    result.current!("hello");

    expect(pushMock).toHaveBeenCalledWith("/acme/chat?agent=agent-a");
  });

  it("keeps the same handler across renders", async () => {
    const { result, rerender } = await renderStart();
    const first = result.current;

    rerender();

    expect(result.current).toBe(first);
  });
});
