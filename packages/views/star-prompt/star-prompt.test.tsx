import type { ReactNode } from "react";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setApiInstance, type ApiClient } from "@multica/core/api";
import { I18nProvider } from "@multica/core/i18n/react";
import { useDevPromptStore, useSessionPromptStore } from "@multica/core/session-prompt";
import {
  claimStarPromptShowing,
  dismissStarPromptPermanently,
  markStarPromptStarred,
  useStarPromptStore,
} from "@multica/core/star-prompt";
import type { User } from "@multica/core/types";
import enCommon from "../locales/en/common.json";
import enLayout from "../locales/en/layout.json";
import enOnboarding from "../locales/en/onboarding.json";
import { SourceBackfillModal } from "../onboarding/source-backfill-modal";
import { useGithubStarLocalStore } from "../platform/github-star";
import { STAR_PROMPT_DELAY_MS, StarPrompt } from "./star-prompt";

const stores = vi.hoisted(() => {
  // eslint-disable-next-line @typescript-eslint/no-require-imports
  const { create } = require("zustand") as typeof import("zustand");
  return {
    auth: create<{ user: Partial<User> | null }>(() => ({ user: null })),
    chat: create<{ isOpen: boolean; floatingChatEnabled: boolean }>(() => ({
      isOpen: false,
      floatingChatEnabled: true,
    })),
  };
});

vi.mock("@multica/core/auth", () => ({ useAuthStore: stores.auth }));
vi.mock("@multica/core/chat", () => ({ useChatStore: stores.chat }));
vi.mock("@multica/core/paths", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/paths")>("@multica/core/paths");
  return {
    ...actual,
    useWorkspacePaths: () => ({ chat: () => "/acme/chat" }),
    useCurrentWorkspace: () => workspace.current,
  };
});
vi.mock("@multica/core/onboarding", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/onboarding")>("@multica/core/onboarding");
  return {
    ...actual,
    // The real call refreshes /api/me; the answer landing on the user is what matters here.
    saveQuestionnaire: vi.fn(async (questionnaire: Record<string, unknown>) => {
      const user = stores.auth.getState().user;
      stores.auth.setState({ user: { ...user, onboarding_questionnaire: questionnaire } });
    }),
  };
});
vi.mock("../navigation", () => ({ useNavigation: () => ({ pathname: "/acme/issues" }) }));
vi.mock("@multica/core/star-prompt", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/star-prompt")>(
    "@multica/core/star-prompt",
  );
  return {
    ...actual,
    claimStarPromptShowing: vi.fn(),
    markStarPromptStarred: vi.fn(() => Promise.resolve()),
    dismissStarPromptPermanently: vi.fn(() => Promise.resolve()),
  };
});

const workspace = vi.hoisted(() => ({
  current: { id: "ws-1", slug: "acme" } as { id: string; slug: string } | null,
}));
const listIssues = vi.fn();
let qc: QueryClient;

function eligibleUser(patch: Partial<User> = {}): Partial<User> {
  return {
    id: "u1",
    // Brand-new accounts are eligible immediately once they hit real value.
    created_at: new Date().toISOString(),
    // Already answered the source survey, so it does not claim the session.
    onboarded_at: "2026-01-01T00:00:00Z",
    onboarding_questionnaire: { source: ["friend"] },
    star_prompt_shown_count: 0,
    star_prompt_last_shown_at: null,
    star_prompt_starred_at: null,
    ...patch,
  };
}

function setDesktopGithubStarBridge(bridge?: {
  checkGithubStar: () => Promise<{ status: "starred" | "not_starred" | "unavailable" }>;
  starGithubRepo: () => Promise<{ ok: boolean }>;
}) {
  const win = window as unknown as { desktopAPI?: Record<string, unknown> };
  if (!bridge) {
    delete win.desktopAPI;
    return;
  }
  win.desktopAPI = { ...bridge };
}

function renderPrompt(children: ReactNode = <StarPrompt />) {
  return render(
    <QueryClientProvider client={qc}>
      <I18nProvider
        locale="en"
        resources={{ en: { common: enCommon, layout: enLayout, onboarding: enOnboarding } }}
      >
        {children}
      </I18nProvider>
    </QueryClientProvider>,
  );
}

async function agentFinishesIssue(issueId = "i1") {
  act(() => {
    useStarPromptStore.getState().reportAgentIssueDone({ wsId: "ws-1", agentId: "agent-1", issueId });
  });
  await act(async () => {
    await vi.advanceTimersByTimeAsync(STAR_PROMPT_DELAY_MS);
  });
}

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  listIssues.mockResolvedValue({ issues: [], total: 4 });
  setApiInstance({
    listIssues,
    listAgents: vi.fn().mockResolvedValue([{ id: "agent-1", name: "Lambda" }]),
  } as unknown as ApiClient);
  vi.stubGlobal("fetch", vi.fn(() => Promise.reject(new Error("offline"))));
  vi.mocked(claimStarPromptShowing).mockResolvedValue(true);
  stores.auth.setState({ user: eligibleUser() });
  stores.chat.setState({ isOpen: false });
  useStarPromptStore.setState({ moment: null });
  useSessionPromptStore.setState({ prompted: false, deckDealt: false, surveyPending: false, corner: null });
  useDevPromptStore.setState({ request: null });
  useGithubStarLocalStore.getState().reset();
  setDesktopGithubStarBridge(undefined);
  workspace.current = { id: "ws-1", slug: "acme" };
});

afterEach(() => {
  window.localStorage.removeItem("multica.source_backfill.dismiss.u1");
  window.localStorage.removeItem("multica.star_prompt.clean_tasks.u1");
  setDesktopGithubStarBridge(undefined);
  qc.clear();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

describe("StarPrompt", () => {
  it("celebrates the agent a moment after it finishes enough issues (web fallback mode)", async () => {
    renderPrompt();
    await agentFinishesIssue();

    expect(await screen.findByText("Lambda has completed 4 issues")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Star Multica on GitHub" })).toHaveAttribute(
      "href",
      "https://github.com/multica-ai/multica",
    );
    expect(listIssues).toHaveBeenCalledWith(
      expect.objectContaining({
        status_categories: ["done"],
        assignee_filters: [{ type: "agent", id: "agent-1" }],
      }),
    );
  });

  it("closes without falsely marking starred when clicking browser handoff link", async () => {
    renderPrompt();
    await agentFinishesIssue();
    fireEvent.click(await screen.findByRole("link", { name: "Star Multica on GitHub" }));

    expect(markStarPromptStarred).not.toHaveBeenCalled();
    expect(screen.queryByText("Lambda has completed 4 issues")).not.toBeInTheDocument();
  });

  it("closes on Not now without retiring the prompt", async () => {
    renderPrompt();
    await agentFinishesIssue();
    fireEvent.click(await screen.findByRole("button", { name: "Not now" }));

    expect(screen.queryByText("Lambda has completed 4 issues")).not.toBeInTheDocument();
    expect(markStarPromptStarred).not.toHaveBeenCalled();
    expect(dismissStarPromptPermanently).not.toHaveBeenCalled();
  });

  it("offers Don't ask again on repeat showings and retires permanently", async () => {
    stores.auth.setState({ user: eligibleUser({ star_prompt_shown_count: 2 }) });
    renderPrompt();
    await agentFinishesIssue();

    const btn = await screen.findByRole("button", { name: "Don't ask again" });
    fireEvent.click(btn);

    expect(dismissStarPromptPermanently).toHaveBeenCalledTimes(1);
    expect(markStarPromptStarred).not.toHaveBeenCalled();
    expect(screen.queryByText("Lambda has completed 4 issues")).not.toBeInTheDocument();
  });

  it("closes cleanly on Escape", async () => {
    renderPrompt();
    await agentFinishesIssue();
    await screen.findByText("Lambda has completed 4 issues");

    fireEvent.keyDown(window, { key: "Escape" });
    expect(screen.queryByText("Lambda has completed 4 issues")).not.toBeInTheDocument();
    expect(useSessionPromptStore.getState().corner).toBeNull();
  });

  it("stays hidden until enough clean tasks have completed", async () => {
    listIssues.mockResolvedValue({ issues: [], total: 2 });
    renderPrompt();
    await agentFinishesIssue("only-one");

    expect(claimStarPromptShowing).not.toHaveBeenCalled();
    expect(screen.queryByRole("region")).not.toBeInTheDocument();
  });

  it("triggers from cross-agent task:completed events after 3 clean tasks", async () => {
    renderPrompt();
    act(() => {
      useStarPromptStore.getState().reportTaskCompleted({ wsId: "ws-1", taskId: "t1", chatSessionId: "c1" });
      useStarPromptStore.getState().reportTaskCompleted({ wsId: "ws-1", taskId: "t2", chatSessionId: "c1" });
      useStarPromptStore.getState().reportTaskCompleted({ wsId: "ws-1", taskId: "t3", issueId: "i9" });
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(STAR_PROMPT_DELAY_MS);
    });

    expect(await screen.findByText("Your agents have completed 3 tasks")).toBeInTheDocument();
  });

  it("stays hidden when the server refuses the showing", async () => {
    vi.mocked(claimStarPromptShowing).mockResolvedValue(false);
    renderPrompt();
    await agentFinishesIssue();

    expect(claimStarPromptShowing).toHaveBeenCalledTimes(1);
    expect(screen.queryByText("Lambda has completed 4 issues")).not.toBeInTheDocument();
  });

  it("asks at most once per session", async () => {
    renderPrompt();
    await agentFinishesIssue("i1");
    fireEvent.click(await screen.findByRole("button", { name: "Not now" }));
    await agentFinishesIssue("i2");

    expect(claimStarPromptShowing).toHaveBeenCalledTimes(1);
  });

  it("yields to the source survey when it is still owed", async () => {
    stores.auth.setState({ user: { ...eligibleUser(), onboarding_questionnaire: {} } });
    renderPrompt();
    await agentFinishesIssue();

    expect(listIssues).not.toHaveBeenCalled();
  });

  it("waits while the user is typing and surfaces once typing pauses", async () => {
    renderPrompt();
    const input = document.createElement("input");
    document.body.appendChild(input);
    input.focus();

    await agentFinishesIssue();
    expect(claimStarPromptShowing).not.toHaveBeenCalled();

    // User finishes typing and blurs the input; the pending moment recovers.
    input.blur();
    fireEvent.focusOut(input);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(STAR_PROMPT_DELAY_MS);
    });
    input.remove();

    expect(await screen.findByText("Lambda has completed 4 issues")).toBeInTheDocument();
  });

  it("waits for an active bottom-right Sonner toast to clear before surfacing", async () => {
    renderPrompt();
    const toast = document.createElement("li");
    toast.setAttribute("data-sonner-toast", "");
    document.body.appendChild(toast);

    await agentFinishesIssue();
    expect(claimStarPromptShowing).not.toHaveBeenCalled();

    toast.remove();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(3000);
    });
    expect(await screen.findByText("Lambda has completed 4 issues")).toBeInTheDocument();
  });

  it("holds the corner while it shows and gives it back on close", async () => {
    renderPrompt();
    await agentFinishesIssue();
    await screen.findByText("Lambda has completed 4 issues");
    expect(useSessionPromptStore.getState().corner).toBe("star");

    fireEvent.click(screen.getByRole("button", { name: "Not now" }));
    expect(useSessionPromptStore.getState().corner).toBeNull();
  });

  it("skips the moment while the What's new deck holds the corner", async () => {
    useSessionPromptStore.setState({ corner: "whats-new" });
    renderPrompt();
    await agentFinishesIssue();

    expect(listIssues).not.toHaveBeenCalled();
    expect(claimStarPromptShowing).not.toHaveBeenCalled();
  });

  it("shows on demand from the dev toolbar without spending a showing", async () => {
    useSessionPromptStore.setState({ prompted: true });
    renderPrompt();
    act(() => useDevPromptStore.getState().trigger("star"));

    expect(await screen.findByText("Dev agent has completed 3 issues")).toBeInTheDocument();
    expect(claimStarPromptShowing).not.toHaveBeenCalled();
  });

  it("waits quietly while the workspace is still resolving", async () => {
    workspace.current = null;
    renderPrompt();
    await agentFinishesIssue();

    expect(listIssues).not.toHaveBeenCalled();
    expect(claimStarPromptShowing).not.toHaveBeenCalled();
  });
});

describe("StarPrompt with Desktop local gh bridge", () => {
  it("silently retires without claiming a showing when local gh confirms already starred", async () => {
    const checkGithubStar = vi.fn().mockResolvedValue({ status: "starred" as const });
    const starGithubRepo = vi.fn().mockResolvedValue({ ok: true });
    setDesktopGithubStarBridge({ checkGithubStar, starGithubRepo });

    renderPrompt();
    await agentFinishesIssue();

    await waitFor(() => expect(markStarPromptStarred).toHaveBeenCalledTimes(1));
    expect(claimStarPromptShowing).not.toHaveBeenCalled();
    expect(screen.queryByText("Lambda has completed 4 issues")).not.toBeInTheDocument();
  });

  it("stars in place via local gh, shows confirmation, and updates local store", async () => {
    const checkGithubStar = vi.fn().mockResolvedValue({ status: "not_starred" as const });
    const starGithubRepo = vi.fn().mockResolvedValue({ ok: true });
    setDesktopGithubStarBridge({ checkGithubStar, starGithubRepo });

    renderPrompt();
    await agentFinishesIssue();

    const starBtn = await screen.findByRole("button", { name: "Star Multica on GitHub" });
    fireEvent.click(starBtn);

    expect(await screen.findByText("Thanks for starring Multica")).toBeInTheDocument();
    expect(starGithubRepo).toHaveBeenCalledTimes(1);
    expect(markStarPromptStarred).toHaveBeenCalledTimes(1);
    expect(useGithubStarLocalStore.getState().status).toBe("starred");

    // Auto-hides after confirmation display window.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(4000);
    });
    expect(screen.queryByText("Thanks for starring Multica")).not.toBeInTheDocument();
  });

  it("degrades gracefully in place to Open GitHub when local gh star fails", async () => {
    const checkGithubStar = vi.fn().mockResolvedValue({ status: "not_starred" as const });
    const starGithubRepo = vi.fn().mockResolvedValue({ ok: false });
    setDesktopGithubStarBridge({ checkGithubStar, starGithubRepo });

    renderPrompt();
    await agentFinishesIssue();

    const starBtn = await screen.findByRole("button", { name: "Star Multica on GitHub" });
    fireEvent.click(starBtn);

    expect(
      await screen.findByText("Local gh could not complete the star. You can open GitHub directly instead."),
    ).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Star Multica on GitHub" })).toHaveTextContent("Open GitHub");
    expect(markStarPromptStarred).not.toHaveBeenCalled();
  });

  it("re-checks quiet window after async gh probe before showing", async () => {
    let resolveProbe!: (v: { status: "not_starred" }) => void;
    const checkGithubStar = vi.fn(
      () =>
        new Promise<{ status: "not_starred" }>((r) => {
          resolveProbe = r;
        }),
    );
    const starGithubRepo = vi.fn().mockResolvedValue({ ok: true });
    setDesktopGithubStarBridge({ checkGithubStar, starGithubRepo });

    renderPrompt();
    await agentFinishesIssue();
    expect(checkGithubStar).toHaveBeenCalledTimes(1);

    // User starts typing while the slow gh probe is in flight.
    fireEvent.keyDown(window, { key: "a" });
    await act(async () => {
      resolveProbe({ status: "not_starred" });
      await Promise.resolve();
    });

    // Must not interrupt mid-typing.
    expect(claimStarPromptShowing).not.toHaveBeenCalled();

    // Once the user pauses for the quiet window, the prepared prompt appears without re-probing.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(STAR_PROMPT_DELAY_MS);
    });
    expect(await screen.findByText("Lambda has completed 4 issues")).toBeInTheDocument();
    expect(checkGithubStar).toHaveBeenCalledTimes(1);
  });
});

describe("StarPrompt after the source survey", () => {
  it.each([
    [
      "answering",
      async () => {
        fireEvent.click(await screen.findByText("Friends or colleagues"));
        fireEvent.click(screen.getByRole("button", { name: "Submit" }));
      },
    ],
    ["skipping", async () => fireEvent.click(await screen.findByRole("button", { name: "Skip" }))],
    ["closing", async () => fireEvent.click(await screen.findByRole("button", { name: "Close" }))],
  ])("does not ask again in the session after %s the survey", async (_name, finishSurvey) => {
    stores.auth.setState({ user: { ...eligibleUser(), onboarding_questionnaire: { source: [] } } });
    renderPrompt(
      <>
        <SourceBackfillModal />
        <StarPrompt />
      </>,
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1000);
    });
    expect(screen.getByText("How did you hear about Multica?")).toBeInTheDocument();

    await finishSurvey();
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    await agentFinishesIssue();

    expect(claimStarPromptShowing).not.toHaveBeenCalled();
  });
});

describe("StarPrompt for a workspace that finishes work in custom done statuses", () => {
  // Mirrors the server: three issues sit in a custom done-category status, so
  // only a category query finds them and an exact `done` query finds none.
  function customDoneIssues() {
    listIssues.mockImplementation(async (params: { status_categories?: string[] }) => ({
      issues: [],
      total: params.status_categories?.includes("done") ? 3 : 0,
    }));
  }

  function renderSession() {
    return renderPrompt(
      <>
        <SourceBackfillModal />
        <StarPrompt />
      </>,
    );
  }

  it.each([
    ["answering", async () => {
      fireEvent.click(await screen.findByText("Friends or colleagues"));
      fireEvent.click(screen.getByRole("button", { name: "Submit" }));
    }],
    ["skipping", async () => fireEvent.click(await screen.findByRole("button", { name: "Skip" }))],
  ])("asks for the survey first, then for a star only in a later session after %s it", async (_name, finishSurvey) => {
    customDoneIssues();
    stores.auth.setState({ user: { ...eligibleUser(), onboarding_questionnaire: { source: [] } } });

    const first = renderSession();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1000);
    });
    expect(screen.getByText("How did you hear about Multica?")).toBeInTheDocument();
    await finishSurvey();
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    await agentFinishesIssue();
    expect(claimStarPromptShowing).not.toHaveBeenCalled();
    first.unmount();

    // A new app session: fresh module state and caches, same signed-in user.
    useSessionPromptStore.setState({ prompted: false, deckDealt: false, surveyPending: false, corner: null });
    qc.clear();
    renderSession();
    await agentFinishesIssue("i2");

    expect(await screen.findByText("Lambda has completed 3 issues")).toBeInTheDocument();
    expect(screen.queryByText("How did you hear about Multica?")).not.toBeInTheDocument();
  });
});
