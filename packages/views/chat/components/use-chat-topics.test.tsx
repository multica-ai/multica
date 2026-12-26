import { renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { ChatSession } from "@multica/core/types";

const flag = vi.hoisted(() => ({ on: true }));
vi.mock("@multica/core/config", () => ({ useFeatureEnabled: () => flag.on }));

import { useChatTopicsEnabled } from "./use-chat-topics";

const session = { id: "s1", agent_id: "a1", status: "active" } as ChatSession;
const enabled = (value: ChatSession | null) =>
  renderHook(() => useChatTopicsEnabled(value)).result.current;

describe("useChatTopicsEnabled", () => {
  beforeEach(() => {
    flag.on = true;
  });

  it("offers topics in an ordinary chat once the flag is on", () => {
    expect(enabled(session)).toBe(true);
    flag.on = false;
    expect(enabled(session)).toBe(false);
  });

  it("offers none before a chat exists, in a channel chat or in a project's main chat", () => {
    expect(enabled(null)).toBe(false);
    expect(enabled({ ...session, channel_source: "slack" } as unknown as ChatSession)).toBe(false);
    expect(enabled({ ...session, is_project_main: true })).toBe(false);
  });
});
