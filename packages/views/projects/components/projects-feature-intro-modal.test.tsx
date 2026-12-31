import { act, cleanup, fireEvent, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MULTICA_V1_FLAG, NEW_PROJECT_FLAG } from "@multica/core/feature-flags";
import { useModalStore } from "@multica/core/modals";
import { paths } from "@multica/core/paths";
import { useProjectsFeatureIntroStore } from "@multica/core/projects/feature-intro-store";
import { useSessionPromptStore } from "@multica/core/session-prompt";
import type { MemberRole, User } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { QUIET_TYPING_WINDOW_MS } from "../../common/quiet-moment";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import {
  PROJECTS_FEATURE_INTRO_DELAY_MS,
  PROJECTS_FEATURE_INTRO_DIALOG_ID,
  PROJECTS_FEATURE_INTRO_HANDOFF_FALLBACK_MS,
  PROJECTS_FEATURE_INTRO_RETRY_MS,
  ProjectsFeatureIntroDialog,
  ProjectsFeatureIntroModal,
  canCreateProjectRole,
  isProjectsListPath,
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
    role: "member" as MemberRole | null,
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
vi.mock("@multica/core/paths", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/paths")>(
    "@multica/core/paths",
  );
  return {
    ...actual,
    useCurrentWorkspace: () => h.workspace,
  };
});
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

function createNavAdapter(
  pathname = "/acme/issues",
  search = "",
): NavigationAdapter & { push: ReturnType<typeof vi.fn<(path: string) => void>> } {
  return {
    push: vi.fn<(path: string) => void>(),
    replace: vi.fn<(path: string) => void>(),
    back: vi.fn<() => void>(),
    pathname,
    searchParams: new URLSearchParams(search),
    hash: "",
    getShareableUrl: (p) => `https://app.example${p}`,
  };
}

function renderIntro({
  locale = "en",
  pathname = "/acme/issues",
  search = "",
  suppressed = false,
  nav = createNavAdapter(pathname, search),
  extra,
}: {
  locale?: "en" | "zh-Hans";
  pathname?: string;
  search?: string;
  suppressed?: boolean;
  nav?: NavigationAdapter & {
    push: ReturnType<typeof vi.fn<(path: string) => void>>;
  };
  extra?: React.ReactNode;
} = {}) {
  const result = renderWithI18n(
    <NavigationProvider value={nav}>
      {extra}
      <ProjectsFeatureIntroModal suppressed={suppressed} />
    </NavigationProvider>,
    { locale },
  );
  return { ...result, nav };
}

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
  Reflect.deleteProperty(HTMLElement.prototype, "getAnimations");
  vi.useRealTimers();
  window.localStorage.clear();
});

async function flushIntroDelay(ms = PROJECTS_FEATURE_INTRO_DELAY_MS) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
}

const overlay = () =>
  document.querySelector<HTMLElement>('[data-slot="dialog-overlay"]');

/**
 * jsdom has no Web Animations, so Base UI finishes exits immediately. Report
 * one running animation until the returned callback ends it.
 */
function holdExitTransition() {
  let finish = () => {};
  const animation = {
    pending: false,
    playState: "running",
    finished: new Promise<void>((resolve) => {
      finish = () => {
        animation.playState = "finished";
        resolve();
      };
    }),
  };
  HTMLElement.prototype.getAnimations = () =>
    (animation.playState === "running"
      ? [animation]
      : []) as unknown as Animation[];
  return () => finish();
}

describe("ProjectsFeatureIntroModal helpers", () => {
  it("matches only the current workspace's Projects list path", () => {
    const projectsPath = paths.workspace("acme").projects();
    expect(isProjectsListPath("/acme/projects", projectsPath)).toBe(true);
    expect(isProjectsListPath("/acme/projects/", projectsPath)).toBe(true);
    expect(
      isProjectsListPath("/acme/projects?status=active&view=board", projectsPath),
    ).toBe(true);
    expect(isProjectsListPath("/acme/projects#top", projectsPath)).toBe(true);
    expect(isProjectsListPath("/acme/projects/proj-123", projectsPath)).toBe(
      false,
    );
    expect(isProjectsListPath("/acme/issues", projectsPath)).toBe(false);
    expect(isProjectsListPath("/other-ws/projects", projectsPath)).toBe(false);
    expect(isProjectsListPath("", projectsPath)).toBe(false);
  });

  it("enforces existing project creation role permissions", () => {
    expect(canCreateProjectRole("owner")).toBe(true);
    expect(canCreateProjectRole("admin")).toBe(true);
    expect(canCreateProjectRole("member")).toBe(true);
    expect(canCreateProjectRole("guest")).toBe(false);
    expect(canCreateProjectRole(null)).toBe(false);
  });
});

describe("ProjectsFeatureIntroModal", () => {
  it("shows Explore Projects + Maybe later on non-Projects pages and navigates to current workspace Projects without opening create-project (zh-Hans)", async () => {
    const { nav } = renderIntro({ locale: "zh-Hans", pathname: "/acme/issues" });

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
    expect(dialog).toHaveTextContent("1 / 3");
    expect(
      screen.getByRole("button", { name: "查看项目" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "稍后再说" }),
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "知道了" })).toBeNull();
    expect(
      useSessionPromptStore
        .getState()
        .activeDialogs.includes(PROJECTS_FEATURE_INTRO_DIALOG_ID),
    ).toBe(true);

    fireEvent.click(screen.getByRole("button", { name: "查看项目" }));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(nav.push).toHaveBeenCalledTimes(1);
    expect(nav.push).toHaveBeenCalledWith("/acme/projects");
    expect(useModalStore.getState().modal).toBeNull();
    expect(useProjectsFeatureIntroStore.getState().seenByUserId).toEqual({
      "user-a": true,
    });
    expect(useSessionPromptStore.getState().activeDialogs).toEqual([]);

    // Advancing timers never auto-opens create-project after Explore Projects.
    await flushIntroDelay(PROJECTS_FEATURE_INTRO_HANDOFF_FALLBACK_MS + 100);
    expect(useModalStore.getState().modal).toBeNull();

    // Re-mounting / refreshing does not re-open for the same user.
    cleanup();
    renderIntro({ locale: "zh-Hans", pathname: "/acme/projects" });
    await flushIntroDelay();
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("shows Explore Projects on a project detail page and navigates back to Projects list", async () => {
    const { nav } = renderIntro({
      locale: "en",
      pathname: "/acme/projects/01a2bc9a-project-id",
    });
    await flushIntroDelay();

    const exploreBtn = screen.getByRole("button", { name: "Explore Projects" });
    expect(exploreBtn).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Maybe later" }),
    ).toBeInTheDocument();

    fireEvent.click(exploreBtn);
    expect(nav.push).toHaveBeenCalledWith("/acme/projects");
    expect(useModalStore.getState().modal).toBeNull();
    expect(useProjectsFeatureIntroStore.getState().seenByUserId["user-a"]).toBe(
      true,
    );
  });

  it("shows Create a project on Projects list page (including query params) and hands off to create-project modal cleanly", async () => {
    const { nav } = renderIntro({
      locale: "en",
      pathname: "/acme/projects",
      search: "status=active&view=board",
    });
    await flushIntroDelay();

    const createBtn = screen.getByRole("button", { name: "Create a project" });
    expect(createBtn).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Maybe later" }),
    ).toBeInTheDocument();

    fireEvent.click(createBtn);
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(nav.push).not.toHaveBeenCalled();
    expect(useProjectsFeatureIntroStore.getState().seenByUserId["user-a"]).toBe(
      true,
    );

    await flushIntroDelay(PROJECTS_FEATURE_INTRO_HANDOFF_FALLBACK_MS);
    expect(useModalStore.getState().modal).toBe("create-project");
    expect(useSessionPromptStore.getState().activeDialogs).toEqual([]);
  });

  it("dismisses via Maybe later, X, or Escape without navigating or opening create-project", async () => {
    const { nav } = renderIntro({
      locale: "en",
      pathname: "/acme/projects",
      search: "status=active",
    });
    await flushIntroDelay();

    fireEvent.click(screen.getByRole("button", { name: "Maybe later" }));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(nav.push).not.toHaveBeenCalled();
    await flushIntroDelay(PROJECTS_FEATURE_INTRO_HANDOFF_FALLBACK_MS);
    expect(useModalStore.getState().modal).toBeNull();
    expect(useProjectsFeatureIntroStore.getState().seenByUserId["user-a"]).toBe(
      true,
    );

    // Reset and verify X button.
    cleanup();
    useProjectsFeatureIntroStore.setState({ seenByUserId: {} });
    const second = renderIntro({ locale: "en", pathname: "/acme/issues" });
    await flushIntroDelay();
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(second.nav.push).not.toHaveBeenCalled();
    expect(useProjectsFeatureIntroStore.getState().seenByUserId["user-a"]).toBe(
      true,
    );

    // Reset and verify Escape key.
    cleanup();
    useProjectsFeatureIntroStore.setState({ seenByUserId: {} });
    const third = renderIntro({ locale: "en", pathname: "/acme/issues" });
    await flushIntroDelay();
    fireEvent.keyDown(document, { key: "Escape" });
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(third.nav.push).not.toHaveBeenCalled();
    expect(useProjectsFeatureIntroStore.getState().seenByUserId["user-a"]).toBe(
      true,
    );
  });

  it("never navigates to a stale workspace slug across workspaces", async () => {
    h.workspace = {
      id: "ws-2",
      name: "Beta",
      slug: "beta",
      feature_flags: { [NEW_PROJECT_FLAG]: true, [MULTICA_V1_FLAG]: false },
    };
    // Pathname belongs to another workspace's Projects list — must still treat
    // as non-matching for Beta and route to /beta/projects.
    const { nav } = renderIntro({
      locale: "en",
      pathname: "/acme/projects",
    });
    await flushIntroDelay();

    fireEvent.click(screen.getByRole("button", { name: "Explore Projects" }));
    expect(nav.push).toHaveBeenCalledWith("/beta/projects");
    expect(useModalStore.getState().modal).toBeNull();
  });

  it("holds the backdrop through the create-project handoff only", async () => {
    // Keep the exit transition running so the closing dialog stays mounted.
    const finishExit = holdExitTransition();
    renderIntro({ locale: "en", pathname: "/acme/projects" });
    await flushIntroDelay();
    fireEvent.click(screen.getByRole("button", { name: "Create a project" }));
    await flushIntroDelay(50);
    expect(overlay()).toHaveClass("data-ending-style:opacity-100");
    expect(useModalStore.getState().modal).toBeNull();

    await act(async () => finishExit());
    expect(overlay()).toBeNull();
    expect(useModalStore.getState().modal).toBe("create-project");

    // Dismissing still fades the backdrop out with the card.
    cleanup();
    useModalStore.setState({ modal: null, data: null });
    useProjectsFeatureIntroStore.setState({ seenByUserId: {} });
    holdExitTransition();
    renderIntro({ locale: "en", pathname: "/acme/projects" });
    await flushIntroDelay();
    fireEvent.click(screen.getByRole("button", { name: "Maybe later" }));
    await flushIntroDelay(50);
    expect(overlay()).toHaveClass("data-ending-style:opacity-0");
  });

  it("cancels a pending create-project handoff if the workspace switches before exit completes", async () => {
    const finishExit = holdExitTransition();
    const { rerender, nav } = renderIntro({
      locale: "en",
      pathname: "/acme/projects",
    });
    await flushIntroDelay();
    fireEvent.click(screen.getByRole("button", { name: "Create a project" }));
    await flushIntroDelay(50);
    expect(
      useSessionPromptStore
        .getState()
        .activeDialogs.includes(PROJECTS_FEATURE_INTRO_DIALOG_ID),
    ).toBe(true);

    h.workspace = {
      id: "ws-2",
      name: "Beta",
      slug: "beta",
      feature_flags: { [NEW_PROJECT_FLAG]: true, [MULTICA_V1_FLAG]: false },
    };
    rerender(
      <NavigationProvider value={nav}>
        <ProjectsFeatureIntroModal />
      </NavigationProvider>,
    );
    await act(async () => finishExit());
    await flushIntroDelay(PROJECTS_FEATURE_INTRO_HANDOFF_FALLBACK_MS);
    expect(useModalStore.getState().modal).toBeNull();
    expect(useSessionPromptStore.getState().activeDialogs).toEqual([]);
  });

  it("hides Create a project and keeps the close path when creation is not permitted", () => {
    const onDismiss = vi.fn();
    renderWithI18n(
      <ProjectsFeatureIntroDialog
        open
        primaryAction={null}
        onDismiss={onDismiss}
      />,
      { locale: "en" },
    );

    expect(screen.queryByRole("button", { name: "Create a project" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Explore Projects" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Maybe later" })).toBeNull();
    const gotIt = screen.getByRole("button", { name: "Got it" });
    expect(gotIt).toBeInTheDocument();
    fireEvent.click(gotIt);
    expect(onDismiss).toHaveBeenCalledTimes(1);
  });

  it.each([
    {
      name: "the server does not have the new Projects",
      flags: { [NEW_PROJECT_FLAG]: false, [MULTICA_V1_FLAG]: false },
    },
    {
      name: "an older server has only multica_v1 on",
      flags: { [NEW_PROJECT_FLAG]: false, [MULTICA_V1_FLAG]: true },
    },
    {
      name: "multica_v1 is on",
      flags: { [NEW_PROJECT_FLAG]: true, [MULTICA_V1_FLAG]: true },
    },
  ])("does not open when $name", async ({ flags }) => {
    h.workspace = { ...h.workspace, feature_flags: flags };
    renderIntro();
    await flushIntroDelay(1000);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("does not open for guests or while membership is loading", async () => {
    h.role = "guest";
    renderIntro({ pathname: "/acme/projects" });
    await flushIntroDelay(1000);
    expect(screen.queryByRole("dialog")).toBeNull();

    cleanup();
    h.role = null;
    h.memberLoading = true;
    renderIntro({ pathname: "/acme/projects" });
    await flushIntroDelay(1000);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("isolates seen state when switching accounts on the same device", async () => {
    const { rerender, nav } = renderIntro({
      locale: "zh-Hans",
      pathname: "/acme/issues",
    });
    await flushIntroDelay();
    expect(screen.getByRole("dialog")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "稍后再说" }));
    expect(screen.queryByRole("dialog")).toBeNull();

    // Switch to User B: modal opens once for User B.
    act(() => {
      h.auth.setState({ user: USER_B });
    });
    rerender(
      <NavigationProvider value={nav}>
        <ProjectsFeatureIntroModal />
      </NavigationProvider>,
    );
    await flushIntroDelay();
    expect(screen.getByRole("dialog")).toBeInTheDocument();

    // Switch back to User A without dismissing for User B: closes immediately.
    act(() => {
      h.auth.setState({ user: USER_A });
    });
    rerender(
      <NavigationProvider value={nav}>
        <ProjectsFeatureIntroModal />
      </NavigationProvider>,
    );
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("waits when another dialog, modal, or survey is active and opens once clear", async () => {
    useSessionPromptStore.setState({ surveyPending: true });
    renderIntro();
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
    const { rerender, nav } = renderIntro({ suppressed: true });
    await flushIntroDelay(1000);
    expect(screen.queryByRole("dialog")).toBeNull();

    rerender(
      <NavigationProvider value={nav}>
        <ProjectsFeatureIntroModal suppressed={false} />
      </NavigationProvider>,
    );
    await flushIntroDelay();
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  });

  it("defers while the user is typing and opens after typing stops", async () => {
    renderIntro({
      extra: <textarea aria-label="Description" />,
    });

    const textarea = screen.getByLabelText("Description");
    textarea.focus();
    fireEvent.keyDown(textarea, { key: "a" });
    fireEvent.input(textarea, { target: { value: "a" } });

    // Stays closed while focused and actively typing so keystrokes are never dropped.
    await flushIntroDelay(
      PROJECTS_FEATURE_INTRO_DELAY_MS + PROJECTS_FEATURE_INTRO_RETRY_MS,
    );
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
