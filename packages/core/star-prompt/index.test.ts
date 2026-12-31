import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api/errors";
import type { User } from "../types";
import {
  claimStarPromptShowing,
  dismissStarPromptPermanently,
  getCleanTaskCount,
  markStarPromptStarred,
  STAR_PROMPT_COOLDOWN_MS,
  STAR_PROMPT_MAX_SHOWINGS,
  starPromptDue,
  useStarPromptStore,
} from "./index";

const api = vi.hoisted(() => ({
  claimStarPromptShowing: vi.fn(),
  markStarPromptStarred: vi.fn(),
  dismissStarPrompt: vi.fn(),
}));
const storageMap = vi.hoisted(() => new Map<string, string>());
const authStore = vi.hoisted(() => {
  // eslint-disable-next-line @typescript-eslint/no-require-imports
  const { create } = require("zustand") as typeof import("zustand");
  return create<{ user: User | null; setUser: (user: User) => void }>((set) => ({
    user: null,
    setUser: (user) => set({ user }),
  }));
});

vi.mock("../api", () => ({ api }));
vi.mock("../auth", () => ({ useAuthStore: authStore }));
vi.mock("../platform/storage", () => ({
  defaultStorage: {
    getItem: (k: string) => storageMap.get(k) ?? null,
    setItem: (k: string, v: string) => {
      storageMap.set(k, v);
    },
    removeItem: (k: string) => {
      storageMap.delete(k);
    },
    keys: () => Array.from(storageMap.keys()),
  },
}));

const NOW = Date.parse("2026-11-09T12:00:00Z");
const iso = (ms: number) => new Date(ms).toISOString();

function user(patch: Partial<User> = {}): User {
  return {
    id: "u1",
    name: "Ada",
    email: "ada@example.com",
    avatar_url: null,
    onboarded_at: null,
    onboarding_questionnaire: {},
    created_at: iso(NOW),
    updated_at: iso(NOW),
    star_prompt_shown_count: 0,
    star_prompt_last_shown_at: null,
    star_prompt_starred_at: null,
    ...patch,
  } as User;
}

afterEach(() => {
  authStore.setState({ user: null });
  useStarPromptStore.setState({ moment: null });
  storageMap.clear();
  vi.clearAllMocks();
});

describe("starPromptDue", () => {
  it("is due immediately for a brand-new account that has never seen it", () => {
    expect(starPromptDue(user({ created_at: iso(NOW) }), NOW)).toBe(true);
  });

  it("is never due when the server cannot count showings", () => {
    expect(starPromptDue(user({ star_prompt_shown_count: undefined }), NOW)).toBe(false);
    expect(starPromptDue(null, NOW)).toBe(false);
  });

  it("waits out the 7-day cooldown after a showing", () => {
    const shown = (ago: number) =>
      user({ star_prompt_shown_count: 1, star_prompt_last_shown_at: iso(NOW - ago) });
    expect(starPromptDue(shown(STAR_PROMPT_COOLDOWN_MS - 1), NOW)).toBe(false);
    expect(starPromptDue(shown(STAR_PROMPT_COOLDOWN_MS), NOW)).toBe(true);
  });

  it("stops after three showings or a confirmed star", () => {
    expect(starPromptDue(user({ star_prompt_shown_count: STAR_PROMPT_MAX_SHOWINGS - 1 }), NOW)).toBe(true);
    expect(starPromptDue(user({ star_prompt_shown_count: STAR_PROMPT_MAX_SHOWINGS }), NOW)).toBe(false);
    expect(starPromptDue(user({ star_prompt_starred_at: iso(NOW) }), NOW)).toBe(false);
  });
});

describe("claimStarPromptShowing", () => {
  it("records the granted showing on the signed-in user", async () => {
    authStore.setState({ user: user() });
    api.claimStarPromptShowing.mockResolvedValue(
      user({ star_prompt_shown_count: 1, star_prompt_last_shown_at: iso(NOW) }),
    );

    await expect(claimStarPromptShowing()).resolves.toBe(true);
    expect(authStore.getState().user?.star_prompt_shown_count).toBe(1);
  });

  it("reports a refused claim as not showable", async () => {
    authStore.setState({ user: user() });
    api.claimStarPromptShowing.mockRejectedValue(new Error("409"));

    await expect(claimStarPromptShowing()).resolves.toBe(false);
    expect(authStore.getState().user?.star_prompt_shown_count).toBe(0);
  });

  it("ignores a response that lands after an account switch", async () => {
    authStore.setState({ user: user() });
    api.claimStarPromptShowing.mockImplementation(async () => {
      authStore.setState({ user: user({ id: "u2" }) });
      return user({ star_prompt_shown_count: 1 });
    });

    await claimStarPromptShowing();
    expect(authStore.getState().user).toMatchObject({ id: "u2", star_prompt_shown_count: 0 });
  });
});

describe("markStarPromptStarred", () => {
  it("retires the prompt before the server answers", async () => {
    authStore.setState({ user: user() });
    let resolve!: (u: User) => void;
    api.markStarPromptStarred.mockReturnValue(new Promise<User>((r) => (resolve = r)));

    const pending = markStarPromptStarred();
    expect(starPromptDue(authStore.getState().user, NOW)).toBe(false);

    resolve(user({ star_prompt_starred_at: "2026-11-09T12:00:01Z" }));
    await pending;
    expect(authStore.getState().user?.star_prompt_starred_at).toBe("2026-11-09T12:00:01Z");
  });
});

describe("dismissStarPromptPermanently", () => {
  it("retires the prompt without marking star_prompt_starred_at", async () => {
    authStore.setState({ user: user({ star_prompt_shown_count: 2 }) });
    api.dismissStarPrompt.mockResolvedValue(
      user({ star_prompt_shown_count: 3, star_prompt_last_shown_at: iso(NOW), star_prompt_starred_at: null }),
    );

    await dismissStarPromptPermanently();
    const updated = authStore.getState().user;
    expect(updated?.star_prompt_shown_count).toBe(3);
    expect(updated?.star_prompt_starred_at).toBeNull();
    expect(starPromptDue(updated, NOW + STAR_PROMPT_COOLDOWN_MS * 10)).toBe(false);
  });

  it("degrades safely when an older server returns 404 for /dismiss", async () => {
    authStore.setState({ user: user({ star_prompt_shown_count: 2 }) });
    api.dismissStarPrompt.mockRejectedValue(new ApiError("not found", 404, "Not Found"));

    await expect(dismissStarPromptPermanently()).resolves.toBeUndefined();
    expect(starPromptDue(authStore.getState().user, NOW)).toBe(false);
  });

  it("propagates transient server errors (e.g. 503) without mutating local user state", async () => {
    authStore.setState({ user: user({ star_prompt_shown_count: 2 }) });
    api.dismissStarPrompt.mockRejectedValue(
      new ApiError("service unavailable", 503, "Service Unavailable"),
    );

    await expect(dismissStarPromptPermanently()).rejects.toThrow("service unavailable");
    expect(authStore.getState().user?.star_prompt_shown_count).toBe(2);
    expect(starPromptDue(authStore.getState().user, NOW)).toBe(true);
  });
});

describe("useStarPromptStore clean task tracking", () => {
  it("counts deduplicated completions across issue Done and chat completions without double-counting the same issue", () => {
    authStore.setState({ user: user() });

    useStarPromptStore.getState().reportTaskCompleted({
      wsId: "ws-1",
      taskId: "t1",
      agentId: "a1",
      chatSessionId: "c1",
    });
    // Duplicate chat task_id must not double-count
    useStarPromptStore.getState().reportTaskCompleted({
      wsId: "ws-1",
      taskId: "t1",
      agentId: "a1",
      chatSessionId: "c1",
    });
    // Issue task completion + later marking the same issue Done must count once
    useStarPromptStore.getState().reportTaskCompleted({
      wsId: "ws-1",
      taskId: "t2",
      agentId: "a2",
      issueId: "i1",
    });
    useStarPromptStore.getState().reportAgentIssueDone({
      wsId: "ws-1",
      agentId: "a2",
      issueId: "i1",
    });
    expect(getCleanTaskCount("u1")).toBe(2);

    useStarPromptStore.getState().reportAgentIssueDone({
      wsId: "ws-1",
      agentId: "a3",
      issueId: "i2",
    });

    expect(getCleanTaskCount("u1")).toBe(3);
    expect(useStarPromptStore.getState().moment).toMatchObject({
      wsId: "ws-1",
      source: "issue_done",
      agentId: "a3",
      issueId: "i2",
      completedCount: 3,
    });
  });
});
