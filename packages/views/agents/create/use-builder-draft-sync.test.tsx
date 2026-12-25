// @vitest-environment jsdom

import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { act, cleanup, renderHook } from "@testing-library/react";
import { EMPTY_AGENT_DRAFT, type AgentDraft } from "@multica/core/agents";
import { api } from "@multica/core/api";
import { useBuilderDraftSync } from "./use-builder-draft-sync";

vi.mock("@multica/core/api", () => ({
  api: { saveAgentBuilderDraft: vi.fn(async () => undefined) },
}));

beforeEach(() => {
  vi.useFakeTimers();
  vi.clearAllMocks();
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

it("saves an edit still waiting on the autosave when the page goes away, once", () => {
  const view = renderHook(
    ({ draft }: { draft: AgentDraft }) =>
      useBuilderDraftSync({
        sessionId: "session-1",
        stored: null,
        storedSettled: true,
        runtimeId: "runtime-1",
        draft,
        setDraft: vi.fn(),
      }),
    { initialProps: { draft: EMPTY_AGENT_DRAFT } },
  );
  act(() => vi.advanceTimersByTime(800));
  vi.mocked(api.saveAgentBuilderDraft).mockClear();
  view.rerender({ draft: { ...EMPTY_AGENT_DRAFT, name: "Release notes writer" } });

  act(() => {
    window.dispatchEvent(new Event("pagehide"));
  });
  expect(api.saveAgentBuilderDraft).toHaveBeenCalledExactlyOnceWith(
    "session-1",
    expect.objectContaining({ name: "Release notes writer" }),
  );

  view.unmount();
  expect(api.saveAgentBuilderDraft).toHaveBeenCalledOnce();
});
