import { act, cleanup, fireEvent, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MULTICA_V1_FLAG, NEW_PROJECT_FLAG } from "@multica/core/feature-flags";
import { useModalStore } from "@multica/core/modals";
import { useProjectsFeatureIntroStore } from "@multica/core/projects/feature-intro-store";
import { useSessionPromptStore } from "@multica/core/session-prompt";
import type { User } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { QUIET_TYPING_WINDOW_MS } from "../../common/quiet-moment";
import {
  PROJECTS_FEATURE_INTRO_DELAY_MS,
  PROJECTS_FEATURE_INTRO_DIALOG_ID,
  PROJECTS_FEATURE_INTRO_RETRY_MS,
  ProjectsFeatureIntroModal,
} from "./projects-feature-intro-modal";

const h = vi.hoisted(() => {
  // eslint-disable-next-line @typescript-eslint/no-require-imports
  const { create } = require("zustand") as typeof import("zustand");
  return {
    workspace: {
      id: "ws-1",
      name: "Acme",
      slug: "acme",
      feature_flags: { new_project: true, multica_v1: false } as Record<
        string,
        boolean
      >,
    },
    role: "member" as "owner" | "admin" | "member" | "guest" | null,
    memberLoading: false,
    reducedMotion: false,
    auth: create<{ user: User | null }>(() => ({ user: null })),
  };
});

vi.mock("@multica/core/auth", () => ({ useAuthStore: h.auth }));
vi.mock("@multica/core/appearance", async () => {
  const actual = await vi.importActual<
    typeof import("@multica/core/appearance")
  >("@multica/core/appearance");
  return { ...actual, prefersReducedMotion: () => h.reducedMotion };
});
vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => h.workspace,
}));
vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({
    userId: h.auth.getState().user?.id ?? null,
    role: h.role,
    member: null,
    isLoading: h.memberLoading,
  }),
}));

const USER_A = {
  id: "user-a",
  name: "Alice",
  email: "alice@example.com",
} as unknown as User;

const USER_B = {
  id: "user-b",
  name: "Bob",
  email: "bob@example.com",
} as unknown as User;

beforeEach(() => {
  vi.useFakeTimers();
  window.localStorage.clear();
  h.workspace = {
    id: "ws-1",
    name: "Acme",
    slug: "acme",
    feature_flags: {
      [NEW_PROJECT_FLAG]: true,
      [MULTICA_V1_FLAG]: false,
    },
  };
  h.role = "member";
  h.memberLoading = false;
  h.reducedMotion = false;
  h.auth.setState({ user: USER_A });
  useProjectsFeatureIntroStore.setState({ seenByUserId: {} });
  useModalStore.setState({ modal: null, data: null });
  useSessionPromptStore.setState({
    prompted: false,
    deckDealt: false,
    surveyPending: false,
    activeDialogs: [],
    corner: null,
    cornerStack: [],
  });
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  window.localStorage.clear();
});

async function flushIntroDelay(ms = PROJECTS_FEATURE_INTRO_DELAY_MS) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
}

describe("ProjectsFeatureIntroModal", () => {
  it("opens once for a member in a standalone new_project workspace with the 01 Flat copy (zh-Hans)", async () => {
    renderWithI18n(<ProjectsFeatureIntroModal />, { locale: "zh-Hans" });

    expect(screen.queryByRole("dialog")).toBeNull();
    await flushIntroDelay();

    const dialog = screen.getByRole("dialog");
    expect(dialog).toHaveAttribute(
      "data-slot",
      PROJECTS_FEATURE_INTRO_DIALOG_ID,
    );
    expect(dialog).toHaveTextContent("Multica Projects");
    expect(dialog).toHaveTextContent("功能更新");
    expect(dialog).toHaveTextContent("从一句话开始");
    expect(dialog).toHaveTextContent("让主管拆分任务、跟进进度");
    expect(dialog).toHaveTextContent("对话私密，进度共享");
    expect(dialog).toHaveTextContent("把官网做成中英双语。");
    expect(dialog).toHaveTextContent("Nova");
    expect(dialog).toHaveTextContent("翻译首页文案");
    expect(dialog).toHaveTextContent("添加语言切换");
    expect(dialog).toHaveTextContent("检查双语排版");
    expect(dialog).toHaveTextContent("1 / 3");
    expect(
      useSessionPromptStore
        .getState()
        .activeDialogs.includes(PROJECTS_FEATURE_INTRO_DIALOG_ID),
    ).toBe(true);

    fireEvent.click(screen.getByRole("button", { name: "知道了" }));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(useProjectsFeatureIntroStore.getState().seenByUserId).toEqual({
      "user-a": true,
    });
    expect(useSessionPromptStore.getState().activeDialogs).toEqual([]);

    // Re-mounting / refreshing does not re-open for the same user.
    cleanup();
    renderWithI18n(<ProjectsFeatureIntroModal />, { locale: "zh-Hans" });
    await flushIntroDelay();
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("renders English copy cleanly and closes via X button or Escape", async () => {
    renderWithI18n(<ProjectsFeatureIntroModal />, { locale: "en" });
    await flushIntroDelay();

    const dialog = screen.getByRole("dialog");
    expect(dialog).toHaveTextContent("Multica Projects");
    expect(dialog).toHaveTextContent("Feature update");
    expect(dialog).toHaveTextContent("Start with one sentence");
    expect(
      screen.getByRole("button", { name: "Got it" }),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(useProjectsFeatureIntroStore.getState().seenByUserId["user-a"]).toBe(
      true,
    );

    // Reset and test Escape key dismissal.
    cleanup();
    useProjectsFeatureIntroStore.setState({ seenByUserId: {} });
    renderWithI18n(<ProjectsFeatureIntroModal />, { locale: "en" });
    await flushIntroDelay();
    expect(screen.getByRole("dialog")).toBeInTheDocument();

    fireEvent.keyDown(document, { key: "Escape" });
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(useProjectsFeatureIntroStore.getState().seenByUserId["user-a"]).toBe(
      true,
    );
  });

  it.each([
    {
      name: "both flags off",
      flags: { [NEW_PROJECT_FLAG]: false, [MULTICA_V1_FLAG]: false },
    },
    {
      name: "only multica_v1 on",
      flags: { [NEW_PROJECT_FLAG]: false, [MULTICA_V1_FLAG]: true },
    },
    {
      name: "both new_project and multica_v1 on",
      flags: { [NEW_PROJECT_FLAG]: true, [MULTICA_V1_FLAG]: true },
    },
  ])("does not open when $name", async ({ flags }) => {
    h.workspace = { ...h.workspace, feature_flags: flags };
    renderWithI18n(<ProjectsFeatureIntroModal />);
    await flushIntroDelay(1000);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("does not open for guests or while membership is loading", async () => {
    h.role = "guest";
    renderWithI18n(<ProjectsFeatureIntroModal />);
    await flushIntroDelay(1000);
    expect(screen.queryByRole("dialog")).toBeNull();

    cleanup();
    h.role = null;
    h.memberLoading = true;
    renderWithI18n(<ProjectsFeatureIntroModal />);
    await flushIntroDelay(1000);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("isolates seen state when switching accounts on the same device", async () => {
    const { rerender } = renderWithI18n(<ProjectsFeatureIntroModal />, {
      locale: "zh-Hans",
    });
    await flushIntroDelay();
    expect(screen.getByRole("dialog")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "知道了" }));
    expect(screen.queryByRole("dialog")).toBeNull();

    // Switch to User B: modal opens once for User B.
    act(() => {
      h.auth.setState({ user: USER_B });
    });
    rerender(<ProjectsFeatureIntroModal />);
    await flushIntroDelay();
    expect(screen.getByRole("dialog")).toBeInTheDocument();

    // Switch back to User A without dismissing for User B: closes immediately.
    act(() => {
      h.auth.setState({ user: USER_A });
    });
    rerender(<ProjectsFeatureIntroModal />);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("waits when another dialog, modal, or survey is active and opens once clear", async () => {
    useSessionPromptStore.setState({ surveyPending: true });
    renderWithI18n(<ProjectsFeatureIntroModal />);
    await flushIntroDelay(1000);
    expect(screen.queryByRole("dialog")).toBeNull();

    // Another active dialog holds the screen after survey finishes.
    act(() => {
      useSessionPromptStore.setState({
        surveyPending: false,
        activeDialogs: ["auto-archive-prompt"],
      });
    });
    await flushIntroDelay(PROJECTS_FEATURE_INTRO_RETRY_MS);
    expect(screen.queryByRole("dialog")).toBeNull();

    // Once all sibling prompts clear, the intro opens cleanly.
    act(() => {
      useSessionPromptStore.setState({ activeDialogs: [] });
    });
    await flushIntroDelay();
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  });

  it("respects the suppressed prop (e.g. Desktop onboarding WindowOverlay)", async () => {
    const { rerender } = renderWithI18n(
      <ProjectsFeatureIntroModal suppressed />,
    );
    await flushIntroDelay(1000);
    expect(screen.queryByRole("dialog")).toBeNull();

    rerender(<ProjectsFeatureIntroModal suppressed={false} />);
    await flushIntroDelay();
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  });

  it("defers while the user is typing and opens after typing stops", async () => {
    renderWithI18n(
      <>
        <textarea aria-label="Description" />
        <ProjectsFeatureIntroModal />
      </>,
    );

    const textarea = screen.getByLabelText("Description");
    textarea.focus();
    fireEvent.keyDown(textarea, { key: "a" });
    fireEvent.input(textarea, { target: { value: "a" } });

    // Stays closed while focused and actively typing so keystrokes are never dropped.
    await flushIntroDelay(PROJECTS_FEATURE_INTRO_DELAY_MS + PROJECTS_FEATURE_INTRO_RETRY_MS);
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(document.activeElement).toBe(textarea);

    fireEvent.keyDown(textarea, { key: "b" });
    fireEvent.input(textarea, { target: { value: "ab" } });
    await flushIntroDelay(PROJECTS_FEATURE_INTRO_RETRY_MS);
    expect(screen.queryByRole("dialog")).toBeNull();

    // Leaving the editor still waits out the quiet typing window before opening.
    textarea.blur();
    await flushIntroDelay(PROJECTS_FEATURE_INTRO_RETRY_MS);
    expect(screen.queryByRole("dialog")).toBeNull();

    await flushIntroDelay(QUIET_TYPING_WINDOW_MS);
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  });
});
