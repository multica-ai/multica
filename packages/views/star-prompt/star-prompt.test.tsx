import { useRef, useState, type ReactNode } from "react";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setApiInstance, type ApiClient } from "@multica/core/api";
import { I18nProvider } from "@multica/core/i18n/react";
import { useDevPromptStore, useSessionPromptStore } from "@multica/core/session-prompt";
import { useCornerNoticeStackSlot } from "@multica/ui/components/ui/corner-notice";
import {
  claimStarPromptShowing,
  dismissStarPromptPermanently,
  markStarPromptStarred,
  useGithubStarLocalStore,
  useStarPromptStore,
} from "@multica/core/star-prompt";
import type { User } from "@multica/core/types";
import { configStore, DEFAULT_PUBLIC_LINKS } from "@multica/core/config";
import enCommon from "../locales/en/common.json";
import enLayout from "../locales/en/layout.json";
import enOnboarding from "../locales/en/onboarding.json";
import { SourceBackfillModal } from "../onboarding/source-backfill-modal";
import {
  STAR_PROMPT_DELAY_MS,
  STAR_PROMPT_EXIT_MS,
  StarPrompt,
} from "./star-prompt";
import { checkDirectGithubStar } from "../platform/github-star";

const toastErrorMock = vi.hoisted(() => vi.fn());
const reducedMotionMock = vi.hoisted(() => ({ value: false }));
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

vi.mock("sonner", () => ({
  toast: {
    error: toastErrorMock,
  },
}));
vi.mock("@multica/core/appearance", () => ({
  prefersReducedMotion: () => reducedMotionMock.value,
}));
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

/** Completes 3 distinct personal issues for agent-1 and advances past the quiet window. */
async function userCompletesThreeAgentIssues(prefix = "i") {
  act(() => {
    useStarPromptStore.getState().reportAgentIssueDone({ wsId: "ws-1", agentId: "agent-1", issueId: `${prefix}1` });
    useStarPromptStore.getState().reportAgentIssueDone({ wsId: "ws-1", agentId: "agent-1", issueId: `${prefix}2` });
    useStarPromptStore.getState().reportAgentIssueDone({ wsId: "ws-1", agentId: "agent-1", issueId: `${prefix}3` });
  });
  await act(async () => {
    await vi.advanceTimersByTimeAsync(STAR_PROMPT_DELAY_MS);
  });
}

async function advanceExit() {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(STAR_PROMPT_EXIT_MS + 20);
  });
}

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  reducedMotionMock.value = false;
  qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  listIssues.mockResolvedValue({ issues: [], total: 4 });
  setApiInstance({
    listIssues,
    listAgents: vi.fn().mockResolvedValue([{ id: "agent-1", name: "Lambda" }]),
  } as unknown as ApiClient);
  vi.stubGlobal("fetch", vi.fn(() => Promise.reject(new Error("offline"))));
  vi.mocked(claimStarPromptShowing).mockResolvedValue(true);
  vi.mocked(dismissStarPromptPermanently).mockResolvedValue(undefined);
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
  it("never surfaces nor asks GitHub when the deployment disabled star prompts", async () => {
    configStore.getState().setPublicLinks({ ...DEFAULT_PUBLIC_LINKS, githubStarsDisabled: true });
    try {
      renderPrompt();
      await userCompletesThreeAgentIssues();

      expect(screen.queryByText("Lambda has completed 4 issues")).not.toBeInTheDocument();
      expect(claimStarPromptShowing).not.toHaveBeenCalled();
      expect(fetch).not.toHaveBeenCalled();
    } finally {
      configStore.getState().setPublicLinks(DEFAULT_PUBLIC_LINKS);
    }
  });

  it("celebrates the agent after the user completes 3 distinct issues (web fallback mode)", async () => {
    renderPrompt();
    await userCompletesThreeAgentIssues();

    expect(await screen.findByText("Lambda has completed 4 issues")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Star Multica on GitHub" })).toHaveAttribute(
      "href",
      "https://github.com/multica-ai/multica",
    );
  });

  it("does not trigger on a shared agent's team history before the user reaches 3 personal completions", async () => {
    // Shared agent already has 4 done issues from teammates, but this user only finished 1.
    listIssues.mockResolvedValue({ issues: [], total: 4 });
    renderPrompt();
    act(() => {
      useStarPromptStore.getState().reportAgentIssueDone({ wsId: "ws-1", agentId: "agent-1", issueId: "only-1" });
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(STAR_PROMPT_DELAY_MS);
    });

    expect(claimStarPromptShowing).not.toHaveBeenCalled();
    expect(screen.queryByRole("region")).not.toBeInTheDocument();
  });

  it("closes with exit fade without falsely marking starred when clicking browser handoff link", async () => {
    renderPrompt();
    await userCompletesThreeAgentIssues();
    fireEvent.click(await screen.findByRole("link", { name: "Star Multica on GitHub" }));
    await advanceExit();

    expect(markStarPromptStarred).not.toHaveBeenCalled();
    expect(screen.queryByText("Lambda has completed 4 issues")).not.toBeInTheDocument();
  });

  it("closes on Not now without retiring the prompt", async () => {
    renderPrompt();
    await userCompletesThreeAgentIssues();
    fireEvent.click(await screen.findByRole("button", { name: "Not now" }));
    await advanceExit();

    expect(screen.queryByText("Lambda has completed 4 issues")).not.toBeInTheDocument();
    expect(markStarPromptStarred).not.toHaveBeenCalled();
    expect(dismissStarPromptPermanently).not.toHaveBeenCalled();
  });

  it("offers Don't ask again on repeat showings and retires permanently", async () => {
    stores.auth.setState({ user: eligibleUser({ star_prompt_shown_count: 2 }) });
    renderPrompt();
    await userCompletesThreeAgentIssues();

    const btn = await screen.findByRole("button", { name: "Don't ask again" });
    await act(async () => {
      fireEvent.click(btn);
    });
    await advanceExit();

    expect(dismissStarPromptPermanently).toHaveBeenCalledTimes(1);
    expect(markStarPromptStarred).not.toHaveBeenCalled();
    expect(screen.queryByText("Lambda has completed 4 issues")).not.toBeInTheDocument();
  });

  it("keeps the card open and toasts an error when permanent dismiss fails (e.g. 503)", async () => {
    stores.auth.setState({ user: eligibleUser({ star_prompt_shown_count: 2 }) });
    vi.mocked(dismissStarPromptPermanently).mockRejectedValueOnce(new Error("503"));
    renderPrompt();
    await userCompletesThreeAgentIssues();

    const btn = await screen.findByRole("button", { name: "Don't ask again" });
    await act(async () => {
      fireEvent.click(btn);
    });

    expect(toastErrorMock).toHaveBeenCalledWith("Could not save your preference. Please try again.");
    expect(screen.getByText("Lambda has completed 4 issues")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Don't ask again" })).not.toBeDisabled();
  });

  it("closes cleanly on Escape and unmounts immediately under reduced motion", async () => {
    reducedMotionMock.value = true;
    renderPrompt();
    await userCompletesThreeAgentIssues();
    await screen.findByText("Lambda has completed 4 issues");

    fireEvent.keyDown(window, { key: "Escape" });
    expect(screen.queryByText("Lambda has completed 4 issues")).not.toBeInTheDocument();
    expect(useSessionPromptStore.getState().corner).toBeNull();
  });

  it("triggers from cross-agent chat completions after 3 clean tasks", async () => {
    renderPrompt();
    act(() => {
      useStarPromptStore.getState().reportTaskCompleted({ wsId: "ws-1", taskId: "t1", chatSessionId: "c1" });
      useStarPromptStore.getState().reportTaskCompleted({ wsId: "ws-1", taskId: "t2", chatSessionId: "c1" });
      useStarPromptStore.getState().reportTaskCompleted({ wsId: "ws-1", taskId: "t3", chatSessionId: "c2" });
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(STAR_PROMPT_DELAY_MS);
    });

    expect(await screen.findByText("Your agents have completed 3 tasks")).toBeInTheDocument();
  });

  it("does not spend a showing while floating chat is open, then reveals once chat closes", async () => {
    stores.chat.setState({ isOpen: true });
    renderPrompt();
    await userCompletesThreeAgentIssues();

    expect(claimStarPromptShowing).not.toHaveBeenCalled();

    act(() => {
      stores.chat.setState({ isOpen: false });
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(STAR_PROMPT_DELAY_MS);
    });

    expect(claimStarPromptShowing).toHaveBeenCalledTimes(1);
    expect(await screen.findByText("Lambda has completed 4 issues")).toBeInTheDocument();
  });

  it("re-checks quiet window after /claim resolves and reuses the claimed slot without double-claiming", async () => {
    let resolveClaim!: (ok: boolean) => void;
    vi.mocked(claimStarPromptShowing).mockImplementationOnce(
      () =>
        new Promise<boolean>((r) => {
          resolveClaim = r;
        }),
    );

    renderPrompt();
    await userCompletesThreeAgentIssues();
    expect(claimStarPromptShowing).toHaveBeenCalledTimes(1);

    // User resumes typing while `/api/me/star-prompt/claim` is in flight.
    fireEvent.keyDown(window, { key: "x" });
    await act(async () => {
      resolveClaim(true);
      await Promise.resolve();
    });

    // Must not pop up mid-typing.
    expect(screen.queryByText("Lambda has completed 4 issues")).not.toBeInTheDocument();

    // After the user pauses for 1.5s, the card appears reusing the already-claimed slot.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(STAR_PROMPT_DELAY_MS);
    });
    expect(await screen.findByText("Lambda has completed 4 issues")).toBeInTheDocument();
    expect(claimStarPromptShowing).toHaveBeenCalledTimes(1);
  });

  it("stays hidden when the server refuses the showing", async () => {
    vi.mocked(claimStarPromptShowing).mockResolvedValue(false);
    renderPrompt();
    await userCompletesThreeAgentIssues();

    expect(claimStarPromptShowing).toHaveBeenCalledTimes(1);
    expect(screen.queryByText("Lambda has completed 4 issues")).not.toBeInTheDocument();
  });

  it("asks at most once per session", async () => {
    renderPrompt();
    await userCompletesThreeAgentIssues("a");
    fireEvent.click(await screen.findByRole("button", { name: "Not now" }));
    await advanceExit();
    await userCompletesThreeAgentIssues("b");

    expect(claimStarPromptShowing).toHaveBeenCalledTimes(1);
  });

  it("waits while the user is typing and surfaces once typing pauses", async () => {
    renderPrompt();
    const input = document.createElement("input");
    document.body.appendChild(input);
    input.focus();

    await userCompletesThreeAgentIssues();
    expect(claimStarPromptShowing).not.toHaveBeenCalled();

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

    await userCompletesThreeAgentIssues();
    expect(claimStarPromptShowing).not.toHaveBeenCalled();

    toast.remove();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(3000);
    });
    expect(await screen.findByText("Lambda has completed 4 issues")).toBeInTheDocument();
  });

  it("holds the corner while it shows and gives it back on close", async () => {
    renderPrompt();
    await userCompletesThreeAgentIssues();
    await screen.findByText("Lambda has completed 4 issues");
    expect(useSessionPromptStore.getState().corner).toBe("star");

    fireEvent.click(screen.getByRole("button", { name: "Not now" }));
    await advanceExit();
    expect(useSessionPromptStore.getState().corner).toBeNull();
  });

  it("waits while the What's new deck holds the corner and surfaces once freed", async () => {
    useSessionPromptStore.setState({ corner: "whats-new" });
    renderPrompt();
    await userCompletesThreeAgentIssues();

    expect(claimStarPromptShowing).not.toHaveBeenCalled();

    act(() => {
      useSessionPromptStore.getState().releaseCorner("whats-new");
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(STAR_PROMPT_DELAY_MS);
    });
    expect(await screen.findByText("Lambda has completed 4 issues")).toBeInTheDocument();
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
    await userCompletesThreeAgentIssues();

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
    await userCompletesThreeAgentIssues();

    await waitFor(() => expect(markStarPromptStarred).toHaveBeenCalledTimes(1));
    expect(claimStarPromptShowing).not.toHaveBeenCalled();
    expect(screen.queryByText("Lambda has completed 4 issues")).not.toBeInTheDocument();
  });

  it("stars in place via local gh, shows confirmation, fades out, and updates local store", async () => {
    const checkGithubStar = vi.fn().mockResolvedValue({ status: "not_starred" as const });
    const starGithubRepo = vi.fn().mockResolvedValue({ ok: true });
    setDesktopGithubStarBridge({ checkGithubStar, starGithubRepo });

    renderPrompt();
    await userCompletesThreeAgentIssues();

    const starBtn = await screen.findByRole("button", { name: "Star Multica on GitHub" });
    fireEvent.click(starBtn);

    expect(await screen.findByText("Thanks for starring Multica")).toBeInTheDocument();
    expect(starGithubRepo).toHaveBeenCalledTimes(1);
    expect(markStarPromptStarred).toHaveBeenCalledTimes(1);
    expect(useGithubStarLocalStore.getState().status).toBe("starred");

    // Enters fade-out leaving state after 3.5s, then unmounts after exit duration.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(3500);
    });
    expect(screen.getByText("Thanks for starring Multica").closest("section")).toHaveAttribute(
      "data-state",
      "leaving",
    );
    await advanceExit();
    expect(screen.queryByText("Thanks for starring Multica")).not.toBeInTheDocument();
  });

  it("immediately retires an open StarPrompt card when starred from Help menu", async () => {
    const checkGithubStar = vi.fn().mockResolvedValue({ status: "not_starred" as const });
    const starGithubRepo = vi.fn().mockResolvedValue({ ok: true });
    setDesktopGithubStarBridge({ checkGithubStar, starGithubRepo });

    renderPrompt();
    await userCompletesThreeAgentIssues();
    expect(await screen.findByText("Lambda has completed 4 issues")).toBeInTheDocument();

    act(() => {
      useGithubStarLocalStore.getState().setStatus("starred");
    });
    await advanceExit();
    expect(screen.queryByText("Lambda has completed 4 issues")).not.toBeInTheDocument();
  });

  it("degrades gracefully in place to Open GitHub when local gh star fails", async () => {
    const checkGithubStar = vi.fn().mockResolvedValue({ status: "not_starred" as const });
    const starGithubRepo = vi.fn().mockResolvedValue({ ok: false });
    setDesktopGithubStarBridge({ checkGithubStar, starGithubRepo });

    renderPrompt();
    await userCompletesThreeAgentIssues();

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
    await userCompletesThreeAgentIssues();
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

describe("StarPrompt coordination with SourceBackfillModal", () => {
  it("still prompts a new user with 0 Done issues and 3 Chat completions when SourceBackfillModal does not open", async () => {
    listIssues.mockResolvedValue({ issues: [], total: 0 });
    stores.auth.setState({ user: { ...eligibleUser(), onboarding_questionnaire: {} } });

    renderPrompt(
      <>
        <SourceBackfillModal />
        <StarPrompt />
      </>,
    );

    // Let SourceBackfillModal finish its count check (0 done -> surveyPending becomes false).
    await act(async () => {
      await vi.advanceTimersByTimeAsync(100);
    });

    act(() => {
      useStarPromptStore.getState().reportTaskCompleted({ wsId: "ws-1", taskId: "c-t1", chatSessionId: "cs1" });
      useStarPromptStore.getState().reportTaskCompleted({ wsId: "ws-1", taskId: "c-t2", chatSessionId: "cs1" });
      useStarPromptStore.getState().reportTaskCompleted({ wsId: "ws-1", taskId: "c-t3", chatSessionId: "cs1" });
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(STAR_PROMPT_DELAY_MS);
    });

    expect(screen.queryByText("How did you hear about Multica?")).not.toBeInTheDocument();
    expect(await screen.findByText("Your agents have completed 3 tasks")).toBeInTheDocument();
  });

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
    await userCompletesThreeAgentIssues();

    expect(claimStarPromptShowing).not.toHaveBeenCalled();
  });
});

describe("StarPrompt for a workspace that finishes work in custom done statuses", () => {
  function customDoneIssues(total = 3) {
    listIssues.mockImplementation(async (params: { status_categories?: string[] }) => ({
      issues: [],
      total: params.status_categories?.includes("done") ? total : 0,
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
    await userCompletesThreeAgentIssues("s1-");
    expect(claimStarPromptShowing).not.toHaveBeenCalled();
    first.unmount();

    // A new app session: fresh module state and caches, same signed-in user.
    useSessionPromptStore.setState({ prompted: false, deckDealt: false, surveyPending: false, corner: null });
    qc.clear();
    renderSession();
    await userCompletesThreeAgentIssues("s2-");

    expect(await screen.findByText("Lambda has completed 3 issues")).toBeInTheDocument();
    expect(screen.queryByText("How did you hear about Multica?")).not.toBeInTheDocument();
  });

  it("never opens SourceBackfillModal in the same session after StarPrompt was already shown", async () => {
    // New user owes survey, starts with 0 Done issues so survey does not open.
    customDoneIssues(0);
    stores.auth.setState({ user: { ...eligibleUser(), onboarding_questionnaire: { source: [] } } });

    renderSession();
    // Wait for initial survey done-count query (0 < 3) to settle.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(200);
    });
    expect(screen.queryByText("How did you hear about Multica?")).not.toBeInTheDocument();

    // User completes 3 chat tasks and sees + closes StarPrompt.
    await act(async () => {
      useStarPromptStore.getState().reportTaskCompleted({ wsId: "ws-1", taskId: "c-1" });
      useStarPromptStore.getState().reportTaskCompleted({ wsId: "ws-1", taskId: "c-2" });
      useStarPromptStore.getState().reportTaskCompleted({ wsId: "ws-1", taskId: "c-3" });
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(STAR_PROMPT_DELAY_MS + 50);
    });
    expect(screen.getByText("Your agents have completed 3 tasks")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Not now" }));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(STAR_PROMPT_EXIT_MS + 50);
    });
    expect(screen.queryByText("Your agents have completed 3 tasks")).not.toBeInTheDocument();

    // Workspace agent done count later rises from 0 to 3 in the same session:
    // SourceBackfillModal must stay silent because this session already prompted.
    customDoneIssues(3);
    await act(async () => {
      await qc.invalidateQueries();
      await vi.advanceTimersByTimeAsync(1000);
    });
    expect(screen.queryByText("How did you hear about Multica?")).not.toBeInTheDocument();
  });

  it("cancels a claimed-but-deferred prompt when the user stars from the Help menu before it reveals", async () => {
    let resolveClaim: ((claimed: boolean) => void) | null = null;
    vi.mocked(claimStarPromptShowing).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveClaim = resolve;
        }),
    );

    renderSession();
    await act(async () => {
      useStarPromptStore.getState().reportTaskCompleted({ wsId: "ws-1", taskId: "d-1" });
      useStarPromptStore.getState().reportTaskCompleted({ wsId: "ws-1", taskId: "d-2" });
      useStarPromptStore.getState().reportTaskCompleted({ wsId: "ws-1", taskId: "d-3" });
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(STAR_PROMPT_DELAY_MS + 50);
    });
    expect(claimStarPromptShowing).toHaveBeenCalledTimes(1);

    // User resumes typing while /claim is in flight so reveal is deferred.
    const input = document.createElement("input");
    document.body.appendChild(input);
    input.focus();
    fireEvent.keyDown(input, { key: "a" });

    await act(async () => {
      stores.auth.setState({
        user: {
          ...eligibleUser(),
          star_prompt_shown_count: 1,
          star_prompt_last_shown_at: new Date().toISOString(),
        },
      });
      resolveClaim?.(true);
      await Promise.resolve();
    });
    expect(screen.queryByText("Your agents have completed 3 tasks")).not.toBeInTheDocument();

    // Before the typing quiet window elapses, user stars directly from Help menu.
    await act(async () => {
      useGithubStarLocalStore.getState().setStatus("starred");
      stores.auth.setState({
        user: {
          ...stores.auth.getState().user!,
          star_prompt_starred_at: new Date().toISOString(),
        },
      });
    });

    // User stops typing and blurs input — deferred prompt must stay cancelled.
    input.blur();
    fireEvent.focusOut(input);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(STAR_PROMPT_DELAY_MS * 3);
    });
    expect(screen.queryByText("Your agents have completed 3 tasks")).not.toBeInTheDocument();
    input.remove();
  });
});

describe("StarPrompt on Web with personal online local daemon relay", () => {
  it("silently retires without spending a showing when the personal local daemon confirms already starred", async () => {
    const checkGithubStarViaDaemon = vi.fn().mockResolvedValue({ status: "starred" as const });
    const starGithubRepoViaDaemon = vi.fn().mockResolvedValue({ ok: true });
    setApiInstance({
      listIssues,
      listAgents: vi.fn().mockResolvedValue([{ id: "agent-1", name: "Lambda" }]),
      checkGithubStarViaDaemon,
      starGithubRepoViaDaemon,
    } as unknown as ApiClient);

    renderPrompt();
    await userCompletesThreeAgentIssues("web-starred-");

    expect(checkGithubStarViaDaemon).toHaveBeenCalledTimes(1);
    expect(claimStarPromptShowing).not.toHaveBeenCalled();
    expect(markStarPromptStarred).toHaveBeenCalledTimes(1);
    expect(screen.queryByText(/has completed/)).not.toBeInTheDocument();
  });

  it("stars in place on web via the personal local daemon relay and shows confirmation", async () => {
    const checkGithubStarViaDaemon = vi
      .fn()
      .mockResolvedValue({ status: "not_starred" as const, probe_token: "probe-card-1" });
    const starGithubRepoViaDaemon = vi.fn().mockResolvedValue({ ok: true });
    setApiInstance({
      listIssues,
      listAgents: vi.fn().mockResolvedValue([{ id: "agent-1", name: "Lambda" }]),
      checkGithubStarViaDaemon,
      starGithubRepoViaDaemon,
    } as unknown as ApiClient);

    renderPrompt();
    await userCompletesThreeAgentIssues("web-gh-");

    const starButton = screen.getByRole("button", { name: "Star Multica on GitHub" });
    await act(async () => {
      fireEvent.click(starButton);
    });

    expect(starGithubRepoViaDaemon).toHaveBeenCalledWith("probe-card-1");
    expect(markStarPromptStarred).toHaveBeenCalledTimes(1);
    expect(useGithubStarLocalStore.getState().status).toBe("starred");
    expect(screen.getByText("Thanks for starring Multica")).toBeInTheDocument();
  });

  it("degrades in place to Open GitHub link on web when the daemon relay star fails", async () => {
    const checkGithubStarViaDaemon = vi
      .fn()
      .mockResolvedValue({ status: "not_starred" as const, probe_token: "probe-card-2" });
    const starGithubRepoViaDaemon = vi.fn().mockResolvedValue({ ok: false });
    setApiInstance({
      listIssues,
      listAgents: vi.fn().mockResolvedValue([{ id: "agent-1", name: "Lambda" }]),
      checkGithubStarViaDaemon,
      starGithubRepoViaDaemon,
    } as unknown as ApiClient);

    renderPrompt();
    await userCompletesThreeAgentIssues("web-fail-");

    const starButton = screen.getByRole("button", { name: "Star Multica on GitHub" });
    await act(async () => {
      fireEvent.click(starButton);
    });

    expect(starGithubRepoViaDaemon).toHaveBeenCalledWith("probe-card-2");
    expect(markStarPromptStarred).not.toHaveBeenCalled();
    expect(screen.getByRole("link", { name: "Star Multica on GitHub" })).toHaveAttribute(
      "href",
      "https://github.com/multica-ai/multica",
    );
  });

  it("retains the card's original probe grant even after another surface probes machine B while machine A stays online", async () => {
    const checkGithubStarViaDaemon = vi
      .fn()
      .mockResolvedValueOnce({ status: "not_starred" as const, probe_token: "probe-machine-a" })
      .mockResolvedValueOnce({ status: "not_starred" as const, probe_token: "probe-machine-b" });
    const starGithubRepoViaDaemon = vi.fn(async (probeToken: string) => ({
      ok: probeToken === "probe-machine-a",
    }));
    setApiInstance({
      listIssues,
      listAgents: vi.fn().mockResolvedValue([{ id: "agent-1", name: "Lambda" }]),
      checkGithubStarViaDaemon,
      starGithubRepoViaDaemon,
    } as unknown as ApiClient);

    renderPrompt();
    await userCompletesThreeAgentIssues("web-dual-online-");

    // Card probed machine A and opened.
    expect(checkGithubStarViaDaemon).toHaveBeenCalledTimes(1);
    const starButton = screen.getByRole("button", { name: "Star Multica on GitHub" });

    // Another surface (Help menu) opens and probes machine B.
    const helpProbe = await checkDirectGithubStar();
    expect(helpProbe.status).toBe("not_starred");
    expect(helpProbe.grant?.probeToken).toBe("probe-machine-b");
    expect(checkGithubStarViaDaemon).toHaveBeenCalledTimes(2);

    // Clicking the original card MUST still pass machine A's grant (never B's).
    await act(async () => {
      fireEvent.click(starButton);
    });

    expect(starGithubRepoViaDaemon).toHaveBeenCalledTimes(1);
    expect(starGithubRepoViaDaemon).toHaveBeenCalledWith("probe-machine-a");
    expect(markStarPromptStarred).toHaveBeenCalledTimes(1);
    expect(useGithubStarLocalStore.getState().status).toBe("starred");
    expect(screen.getByText("Thanks for starring Multica")).toBeInTheDocument();
  });

  it("degrades the card to an external link when machine A goes offline, even after Help probes online machine B", async () => {
    const checkGithubStarViaDaemon = vi
      .fn()
      .mockResolvedValueOnce({ status: "not_starred" as const, probe_token: "probe-machine-a" })
      .mockResolvedValueOnce({ status: "not_starred" as const, probe_token: "probe-machine-b" });
    // Machine A is now offline so its probe token fails; machine B is online
    // and would return ok: true if mistakenly targeted.
    const starGithubRepoViaDaemon = vi.fn(async (probeToken: string) => ({
      ok: probeToken === "probe-machine-b",
    }));
    setApiInstance({
      listIssues,
      listAgents: vi.fn().mockResolvedValue([{ id: "agent-1", name: "Lambda" }]),
      checkGithubStarViaDaemon,
      starGithubRepoViaDaemon,
    } as unknown as ApiClient);

    renderPrompt();
    await userCompletesThreeAgentIssues("web-dual-offline-");

    // Another surface (Help menu) probes machine B while A is offline.
    const helpProbe = await checkDirectGithubStar();
    expect(helpProbe.status).toBe("not_starred");
    expect(helpProbe.grant?.probeToken).toBe("probe-machine-b");

    // Clicking the original card sends machine A's grant, fails, and degrades
    // in place without ever starring machine B.
    const starButton = screen.getByRole("button", { name: "Star Multica on GitHub" });
    await act(async () => {
      fireEvent.click(starButton);
    });

    expect(starGithubRepoViaDaemon).toHaveBeenCalledTimes(1);
    expect(starGithubRepoViaDaemon).toHaveBeenCalledWith("probe-machine-a");
    expect(markStarPromptStarred).not.toHaveBeenCalled();
    expect(useGithubStarLocalStore.getState().status).not.toBe("starred");
    expect(screen.getByRole("link", { name: "Star Multica on GitHub" })).toHaveAttribute(
      "href",
      "https://github.com/multica-ai/multica",
    );
  });

  it("stacks behind a higher-priority trial notice, ignores Escape while behind, and dismisses via Escape only after promotion", async () => {
    reducedMotionMock.value = true;

    function FrontTrialCard({ onDismiss }: { onDismiss: () => void }) {
      const ref = useRef<HTMLElement>(null);
      const slot = useCornerNoticeStackSlot("trial", 1, ref, true);
      return (
        <section ref={ref} data-slot="trial-welcome" data-depth={slot.depth}>
          <button type="button" onClick={onDismiss}>
            Close trial
          </button>
        </section>
      );
    }

    function DualNoticeHost() {
      const [showTrial, setShowTrial] = useState(true);
      return (
        <>
          {showTrial && (
            <FrontTrialCard
              onDismiss={() => {
                setShowTrial(false);
                useSessionPromptStore.getState().releaseCorner("trial");
              }}
            />
          )}
          <StarPrompt />
        </>
      );
    }

    useSessionPromptStore.getState().claimCorner("trial");
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={client}>
        <I18nProvider
          locale="en"
          resources={{
            en: { common: enCommon, layout: enLayout, onboarding: enOnboarding },
          }}
        >
          <DualNoticeHost />
        </I18nProvider>
      </QueryClientProvider>,
    );

    await userCompletesThreeAgentIssues("stack-");

    // StarPrompt joins the stack behind `trial` (depth="1", inert).
    expect(useSessionPromptStore.getState().corner).toBe("trial");
    expect(useSessionPromptStore.getState().cornerStack).toEqual(["trial", "star"]);
    const starBehind = document.querySelector('[data-slot="star-prompt"]');
    expect(starBehind).toBeInTheDocument();
    expect(starBehind).toHaveAttribute("data-depth", "1");
    expect(starBehind).toHaveAttribute("inert");

    // Pressing Escape while behind must NOT dismiss the unread back card.
    fireEvent.keyDown(window, { key: "Escape" });
    expect(document.querySelector('[data-slot="star-prompt"]')).toBeInTheDocument();
    expect(useSessionPromptStore.getState().cornerStack).toEqual(["trial", "star"]);

    // Closing the front trial card promotes StarPrompt to depth="0".
    fireEvent.click(screen.getByRole("button", { name: "Close trial" }));
    expect(useSessionPromptStore.getState().corner).toBe("star");
    expect(useSessionPromptStore.getState().cornerStack).toEqual(["star"]);
    const starFront = document.querySelector('[data-slot="star-prompt"]');
    expect(starFront).toHaveAttribute("data-depth", "0");
    expect(starFront).not.toHaveAttribute("inert");

    // Once promoted to front, Escape dismisses StarPrompt cleanly.
    fireEvent.keyDown(window, { key: "Escape" });
    expect(document.querySelector('[data-slot="star-prompt"]')).not.toBeInTheDocument();
    expect(useSessionPromptStore.getState().corner).toBeNull();
    expect(useSessionPromptStore.getState().cornerStack).toEqual([]);
  });
});
