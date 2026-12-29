import { useState, type ReactNode } from "react";
import {
  describe,
  it,
  expect,
  beforeAll,
  beforeEach,
  afterAll,
  afterEach,
  vi,
} from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, cleanup, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../../locales/en/common.json";
import enAuth from "../../locales/en/auth.json";
import enSettings from "../../locales/en/settings.json";
import enProjects from "../../locales/en/projects.json";
import enIssues from "../../locales/en/issues.json";

const navigationState = vi.hoisted(() => ({ search: "", replace: vi.fn() }));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({
    pathname: "/acme/settings",
    searchParams: new URLSearchParams(navigationState.search),
    replace: navigationState.replace,
  }),
}));
const mockPersist = vi.hoisted(() => vi.fn());
const mockUpdateMe = vi.hoisted(() => vi.fn());
const mockListProjects = vi.hoisted(() => vi.fn());
mockListProjects.mockResolvedValue({ projects: [] });
const mockToastWarning = vi.hoisted(() => vi.fn());
const mockToastError = vi.hoisted(() => vi.fn());
const mockToastSuccess = vi.hoisted(() => vi.fn());
const mockSetUser = vi.hoisted(() => vi.fn());
const userRef = vi.hoisted(() => ({
  current: null as { id: string; timezone?: string | null } | null,
}));

vi.mock("@multica/core/i18n/react", async () => {
  const actual = await vi.importActual<
    typeof import("@multica/core/i18n/react")
  >("@multica/core/i18n/react");
  return {
    ...actual,
    useLocaleAdapter: () => ({
      persist: mockPersist,
      getUserChoice: () => null,
      getSystemPreferences: () => [],
    }),
  };
});

// The chat store is registered by the app shell; a callable stand-in with the
// Zustand shape is enough for the one toggle this page owns.
const chatState = vi.hoisted(() => ({
  floatingChatEnabled: true,
  setFloatingChatEnabled: vi.fn(),
}));
vi.mock("@multica/core/chat", () => ({
  useChatStore: Object.assign(
    (selector: (state: typeof chatState) => unknown) => selector(chatState),
    { getState: () => chatState },
  ),
}));

// Reads the workspace's agents; covered by its own test.
vi.mock("./quick-chat-agent-row", () => ({ QuickChatAgentRow: () => null }));

const flags = vi.hoisted(() => ({ multica_v1: false }));
vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({ id: "ws-1", name: "Acme", feature_flags: flags }),
}));

vi.mock("@multica/core/api", () => ({
  api: { updateMe: mockUpdateMe, listProjects: mockListProjects },
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("sonner", () => ({
  toast: {
    warning: mockToastWarning,
    error: mockToastError,
    success: mockToastSuccess,
  },
}));

vi.mock("@multica/core/auth", async () => {
  const actual =
    await vi.importActual<typeof import("@multica/core/auth")>(
      "@multica/core/auth",
    );
  type AuthState = {
    user: typeof userRef.current;
    setUser: typeof mockSetUser;
  };
  const state = (): AuthState => ({
    user: userRef.current,
    setUser: mockSetUser,
  });
  const useAuthStore = Object.assign(
    (sel?: (s: AuthState) => unknown) => (sel ? sel(state()) : state()),
    { getState: state },
  );
  return { ...actual, useAuthStore };
});

import { PreferencesTab } from "./preferences-tab";
import { useCommentComposerStore } from "@multica/core/issues/stores";
import { useIssueOpeningStore } from "@multica/core/issues/stores/issue-opening-store";
import {
  DEFAULT_ISSUE_CREATE_FIELDS,
  useIssueCreateSettingsStore,
} from "@multica/core/issues/stores/issue-create-settings-store";

const TEST_RESOURCES = {
  en: {
    common: enCommon,
    auth: enAuth,
    settings: enSettings,
    projects: enProjects,
    issues: enIssues,
  },
};

function I18nWrapper({ children }: { children: ReactNode }) {
  const [queryClient] = useState(
    () => new QueryClient({ defaultOptions: { queries: { retry: false } } }),
  );
  return (
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    </I18nProvider>
  );
}

type JsdomVirtualConsole = {
  on(event: "jsdomError", listener: (error: Error) => void): void;
  off(event: "jsdomError", listener: (error: Error) => void): void;
};

const jsdomWindow = window as Window & {
  jsdom?: { virtualConsole: JsdomVirtualConsole };
};

describe("PreferencesTab — layout", () => {
  afterEach(() => {
    cleanup();
    flags.multica_v1 = false;
    userRef.current = null;
  });

  it("only offers the personal override during rollout and restores it on remount", async () => {
    const user = userEvent.setup();
    userRef.current = { id: "layout-user" };
    const option = { name: "Use classic layout" };
    const view = render(<PreferencesTab />, { wrapper: I18nWrapper });
    expect(screen.queryByRole("switch", option)).toBeNull();

    flags.multica_v1 = true;
    view.rerender(<PreferencesTab />);
    const toggle = screen.getByRole("switch", option);
    expect(toggle.getAttribute("aria-checked")).toBe("false");
    await user.click(toggle);
    view.unmount();

    render(<PreferencesTab />, { wrapper: I18nWrapper });
    const restored = screen.getByRole("switch", option);
    expect(restored.getAttribute("aria-checked")).toBe("true");
    await user.click(restored);
    expect(restored.getAttribute("aria-checked")).toBe("false");
  });
});

describe("PreferencesTab — Language switcher", () => {
  const originalLang = document.documentElement.lang;
  const navErrors: Error[] = [];
  const onJsdomError = (error: Error) => {
    if (error.message.includes("Not implemented: navigation")) {
      navErrors.push(error);
    }
  };

  beforeEach(() => {
    vi.clearAllMocks();
    userRef.current = null;
    navErrors.length = 0;
    // Vitest's jsdom environment emits navigation attempts (including
    // window.location.reload()) as `jsdomError` on `window.jsdom.virtualConsole`.
    const virtualConsole = jsdomWindow.jsdom?.virtualConsole;
    expect(virtualConsole).toBeDefined();
    virtualConsole?.on("jsdomError", onJsdomError);
  });

  afterEach(() => {
    jsdomWindow.jsdom?.virtualConsole.off("jsdomError", onJsdomError);
    expect(navErrors).toEqual([]);
    document.documentElement.lang = originalLang;
  });

  async function pickLanguage(
    user: ReturnType<typeof userEvent.setup>,
    name: string,
  ) {
    const trigger = screen.getByRole("combobox", { name: "Language" });
    await user.click(trigger);
    await user.click(await screen.findByRole("option", { name }));
    await waitFor(() => expect(trigger.textContent).toContain(name), { timeout: 3000 });
    expect(document.querySelector(".language-scene")).toBeNull();
  }

  it("does nothing when clicking the current locale", async () => {
    const user = userEvent.setup();
    render(<PreferencesTab />, { wrapper: I18nWrapper });

    await pickLanguage(user, "English");

    expect(mockPersist).not.toHaveBeenCalled();
    expect(mockUpdateMe).not.toHaveBeenCalled();
  });

  it.each([
    { name: "한국어", locale: "ko" },
    { name: "日本語", locale: "ja" },
  ])("when not logged in: applies $locale locally without a reload or PATCH", async ({ name, locale }) => {
    const user = userEvent.setup();
    render(<PreferencesTab />, { wrapper: I18nWrapper });

    await pickLanguage(user, name);

    expect(mockPersist).toHaveBeenCalledWith(locale);
    expect(mockUpdateMe).not.toHaveBeenCalled();
    expect(mockToastSuccess).not.toHaveBeenCalled();
    expect(mockToastWarning).not.toHaveBeenCalled();
  });

  it.each([
    { name: "简体中文", locale: "zh-Hans" },
    { name: "繁體中文", locale: "zh-Hant" },
    { name: "Français", locale: "fr" },
    { name: "Español", locale: "es" },
  ])("when logged in: applies and syncs $locale without a reload", async ({ name, locale }) => {
    userRef.current = { id: "user-1" };
    mockUpdateMe.mockResolvedValueOnce({});
    const user = userEvent.setup();
    render(<PreferencesTab />, { wrapper: I18nWrapper });

    await pickLanguage(user, name);

    expect(mockPersist).toHaveBeenCalledWith(locale);
    expect(mockUpdateMe).toHaveBeenCalledWith({ language: locale });
    expect(mockToastWarning).not.toHaveBeenCalled();
    expect(mockSetUser).toHaveBeenCalledWith({ id: "user-1", language: locale });
  });

  it("when logged in + PATCH fails: keeps the local choice and warns without reloading", async () => {
    userRef.current = { id: "user-1" };
    mockUpdateMe.mockRejectedValueOnce(new Error("network"));
    const user = userEvent.setup();
    render(<PreferencesTab />, { wrapper: I18nWrapper });

    await pickLanguage(user, "简体中文");

    expect(mockPersist).toHaveBeenCalledWith("zh-Hans");
    expect(mockUpdateMe).toHaveBeenCalledWith({ language: "zh-Hans" });
    expect(mockToastWarning).toHaveBeenCalledTimes(1);
    expect(mockSetUser).not.toHaveBeenCalled();
    expect(document.documentElement.lang).toBe("zh-CN");
  });
});

describe("PreferencesTab — Time zone", () => {
  // Shrink the picker to the curated COMMON_TIMEZONES fallback so the list
  // stays small enough for fast userEvent traversal (MUL-4427). Everything
  // these tests pick — Asia/Tokyo and the "(browser)" entry — exists in the
  // fallback list too.
  const intlWithValues = Intl as typeof Intl & {
    supportedValuesOf?: (key: "timeZone") => string[];
  };
  const realSupportedValuesOf = intlWithValues.supportedValuesOf;
  // On a machine set to Asia/Tokyo the "(browser)" entry matches too.
  const TOKYO_ZONE = /^Asia\/Tokyo(?! \(browser\))/;
  beforeAll(() => {
    intlWithValues.supportedValuesOf = () => [];
  });
  afterAll(() => {
    intlWithValues.supportedValuesOf = realSupportedValuesOf;
  });

  beforeEach(() => {
    vi.clearAllMocks();
    userRef.current = null;
  });

  afterEach(() => {
    cleanup();
  });

  async function pickTimezone(
    user: ReturnType<typeof userEvent.setup>,
    search: string,
    name: RegExp | string,
  ) {
    await user.click(screen.getByRole("button", { name: "Time zone" }));
    await user.type(
      await screen.findByPlaceholderText("Search time zones..."),
      search,
    );
    await user.click(await screen.findByRole("option", { name }));
  }

  it("renders the stored time zone in the trigger", () => {
    userRef.current = { id: "user-1", timezone: "Asia/Shanghai" };
    render(<PreferencesTab />, { wrapper: I18nWrapper });

    expect(
      screen.getByRole("button", { name: "Time zone" }).textContent,
    ).toContain("Asia/Shanghai");
  });

  it("searches the list and saves the chosen zone to the account", async () => {
    userRef.current = { id: "user-1", timezone: "Asia/Shanghai" };
    const updatedUser = { id: "user-1", timezone: "Asia/Tokyo" };
    mockUpdateMe.mockResolvedValueOnce(updatedUser);
    const user = userEvent.setup();
    render(<PreferencesTab />, { wrapper: I18nWrapper });

    await pickTimezone(user, "tokyo", TOKYO_ZONE);

    await waitFor(() => {
      expect(mockUpdateMe).toHaveBeenCalledWith({ timezone: "Asia/Tokyo" });
      expect(mockSetUser).toHaveBeenCalledWith(updatedUser);
    });
    expect(mockToastSuccess).not.toHaveBeenCalled();
  });

  it("surfaces a toast when the PATCH fails", async () => {
    userRef.current = { id: "user-1", timezone: "Asia/Shanghai" };
    mockUpdateMe.mockRejectedValueOnce(new Error("network down"));
    const user = userEvent.setup();
    render(<PreferencesTab />, { wrapper: I18nWrapper });

    await pickTimezone(user, "tokyo", TOKYO_ZONE);

    await waitFor(() => {
      expect(mockUpdateMe).toHaveBeenCalledWith({ timezone: "Asia/Tokyo" });
      expect(mockToastError).toHaveBeenCalledTimes(1);
    });
    expect(mockSetUser).not.toHaveBeenCalled();
  });

  it("clearing the preference sends an empty-string timezone", async () => {
    userRef.current = { id: "user-1", timezone: "Asia/Shanghai" };
    const clearedUser = { id: "user-1", timezone: null };
    mockUpdateMe.mockResolvedValueOnce(clearedUser);
    const user = userEvent.setup();
    render(<PreferencesTab />, { wrapper: I18nWrapper });

    // The "(browser)" entry resets the preference to NULL; the wire payload
    // is an empty string the backend translates to NULL.
    await pickTimezone(user, "browser", /browser/i);

    await waitFor(() => {
      expect(mockUpdateMe).toHaveBeenCalledWith({ timezone: "" });
      // The PATCH response (timezone: null) is pushed into the auth store
      // so the picker switches back to "(browser)" without a refetch.
      expect(mockSetUser).toHaveBeenCalledWith(clearedUser);
    });
  });
});

describe("PreferencesTab — Comments & chat", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    userRef.current = null;
    useCommentComposerStore.setState({
      runningAgentReply: "steer",
      sticky: true,
      autoFoldLongComments: false,
    });
    chatState.floatingChatEnabled = true;
  });

  afterEach(() => {
    cleanup();
  });

  it("defaults to adding the reply to the current run and saves starting after it", async () => {
    const user = userEvent.setup();
    render(<PreferencesTab />, { wrapper: I18nWrapper });

    const group = screen.getByRole("group", { name: "When replying to a running agent" });
    const steer = within(group).getByRole("button", { name: "Add to current run" });
    const afterRun = within(group).getByRole("button", { name: "Start after this run" });
    expect(steer).toHaveAttribute("aria-pressed", "true");

    await user.click(afterRun);

    expect(useCommentComposerStore.getState().runningAgentReply).toBe("after_run");
    expect(afterRun).toHaveAttribute("aria-pressed", "true");
    expect(mockToastSuccess).not.toHaveBeenCalled();
  });

  it("toggles the sticky comment bar, auto-fold long comments, and floating chat silently", async () => {
    const user = userEvent.setup();
    render(<PreferencesTab />, { wrapper: I18nWrapper });

    const sticky = screen.getByRole("switch", { name: "Pin comment bar to bottom" });
    expect(sticky).toHaveAttribute("aria-checked", "true");
    await user.click(sticky);
    expect(useCommentComposerStore.getState().sticky).toBe(false);

    const autoFold = screen.getByRole("switch", { name: "Auto-fold long comments" });
    expect(autoFold).toHaveAttribute("aria-checked", "false");
    await user.click(autoFold);
    expect(useCommentComposerStore.getState().autoFoldLongComments).toBe(true);

    await user.click(screen.getByRole("switch", { name: enSettings.chat.floating_label }));
    expect(chatState.setFloatingChatEnabled).toHaveBeenCalledWith(false);
    expect(mockToastSuccess).not.toHaveBeenCalled();
  });
});

describe("PreferencesTab — Create-issue fields", () => {
  function resetStore() {
    useIssueCreateSettingsStore.setState({
      issueCreateFields: DEFAULT_ISSUE_CREATE_FIELDS,
      defaultProjectByUser: {},
    });
  }
  beforeEach(resetStore);
  afterEach(() => {
    cleanup();
    resetStore();
  });

  it("shows one toggle row per unified toolbar field", () => {
    render(<PreferencesTab />, { wrapper: I18nWrapper });
    expect(screen.getByRole("switch", { name: "Status" })).toHaveAttribute("aria-checked", "true");
    expect(screen.getByRole("switch", { name: "Project" })).toHaveAttribute("aria-checked", "true");
    expect(screen.getByRole("switch", { name: "Due date" })).toHaveAttribute("aria-checked", "false");
    expect(screen.getByRole("switch", { name: "Start date" })).toHaveAttribute("aria-checked", "false");
    expect(screen.queryByRole("switch", { name: "Assignee" })).not.toBeInTheDocument();
  });

  it("persists toolbar field visibility toggles and resets to defaults", async () => {
    const user = userEvent.setup();
    render(<PreferencesTab />, { wrapper: I18nWrapper });

    const resetBtn = screen.getByRole("button", { name: "Reset defaults" });
    expect(resetBtn).toBeDisabled();

    await user.click(screen.getByRole("switch", { name: "Labels" }));
    await user.click(screen.getByRole("switch", { name: "Due date" }));

    expect(useIssueCreateSettingsStore.getState().issueCreateFields).toEqual([
      "status",
      "priority",
      "project",
      "due_date",
    ]);
    expect(resetBtn).toBeEnabled();

    await user.click(resetBtn);
    expect(useIssueCreateSettingsStore.getState().issueCreateFields).toEqual(
      DEFAULT_ISSUE_CREATE_FIELDS,
    );
    expect(resetBtn).toBeDisabled();
  });
});

describe("PreferencesTab — Default project", () => {
  function resetStore() {
    useIssueCreateSettingsStore.setState({ defaultProjectByUser: {} });
  }
  beforeEach(() => {
    vi.clearAllMocks();
    userRef.current = { id: "user-1" };
    resetStore();
    mockListProjects.mockResolvedValue({
      projects: [
        { id: "proj-web", title: "Web", archived_at: null },
        { id: "proj-mobile", title: "Mobile", archived_at: null },
      ],
    });
  });
  afterEach(() => {
    cleanup();
    resetStore();
    userRef.current = null;
  });

  it("sets and clears the current member's default project", async () => {
    const user = userEvent.setup();
    render(<PreferencesTab />, { wrapper: I18nWrapper });

    const trigger = await screen.findByRole("button", { name: "Default project" });
    await waitFor(() => expect(trigger).toHaveTextContent("No project"));
    await user.click(trigger);
    await user.click(await screen.findByRole("button", { name: /Web/ }));

    expect(
      useIssueCreateSettingsStore.getState().defaultProjectByUser,
    ).toEqual({ "user-1": "proj-web" });
    await waitFor(() => expect(trigger).toHaveTextContent("Web"));

    const clear = screen.getByRole("button", { name: "Clear default project" });
    await user.click(clear);

    expect(
      useIssueCreateSettingsStore.getState().defaultProjectByUser,
    ).toEqual({});
    await waitFor(() => expect(trigger).toHaveTextContent("No project"));
    expect(
      screen.queryByRole("button", { name: "Clear default project" }),
    ).toBeNull();
  });

  it("shows and updates the signed-in member's own selection", async () => {
    useIssueCreateSettingsStore.setState({
      defaultProjectByUser: { "user-1": "proj-mobile", "user-2": "proj-web" },
    });
    const user = userEvent.setup();
    render(<PreferencesTab />, { wrapper: I18nWrapper });

    const trigger = await screen.findByRole("button", { name: "Default project" });
    await waitFor(() => expect(trigger).toHaveTextContent("Mobile"));
    await user.click(screen.getByRole("button", { name: "Clear default project" }));

    expect(
      useIssueCreateSettingsStore.getState().defaultProjectByUser,
    ).toEqual({ "user-2": "proj-web" });
  });
});

describe("PreferencesTab — Sections & issue opening", () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
    useIssueOpeningStore.setState({ newTabTarget: "create" });
  });

  it("omits the new-tab preference on web", () => {
    render(<PreferencesTab />, { wrapper: I18nWrapper });
    expect(screen.queryByRole("group", { name: "New tabs open" })).toBeNull();
  });

  it("lets desktop users change the new-tab destination without changing card clicks", async () => {
    vi.stubGlobal("desktopAPI", { pickDirectory: vi.fn() });
    useIssueOpeningStore.setState({ newTabTarget: "create", openMode: "peek" });
    const user = userEvent.setup();
    render(<PreferencesTab />, { wrapper: I18nWrapper });
    const group = within(screen.getByRole("group", { name: "New tabs open" }));
    const create = group.getByRole("button", { name: "New issue" });
    const issues = group.getByRole("button", { name: "All issues" });
    expect(create).toHaveAttribute("aria-pressed", "true");
    await user.click(issues);
    expect(issues).toHaveAttribute("aria-pressed", "true");
    expect(useIssueOpeningStore.getState()).toMatchObject({ newTabTarget: "issues", openMode: "peek" });
    await user.click(create);
    expect(useIssueOpeningStore.getState().newTabTarget).toBe("create");
  });

  it("organizes preferences into four clean sections without noisy per-section scope badges", () => {
    render(<PreferencesTab />, { wrapper: I18nWrapper });
    expect(screen.getByRole("region", { name: "Language & time" })).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Chat & agents" })).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Comments & discussion" })).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Issues" })).toBeInTheDocument();
    expect(screen.queryByText("Account · synced")).toBeNull();
    expect(screen.queryByText("This device only")).toBeNull();
  });

  it("switches what clicking a card or row opens, and says what Shift does", async () => {
    useIssueOpeningStore.setState({ openMode: "page" });
    const user = userEvent.setup();
    render(<PreferencesTab />, { wrapper: I18nWrapper });
    const group = screen.getByRole("group", { name: "Clicking a card or row opens" });
    const fullPage = within(group).getByRole("button", { name: "Full page" });
    const preview = within(group).getByRole("button", { name: "Side preview" });
    expect(fullPage).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByText("Shift+Click opens the other one.")).toBeInTheDocument();

    await user.click(preview);
    expect(useIssueOpeningStore.getState().openMode).toBe("peek");
    expect(preview).toHaveAttribute("aria-pressed", "true");
  });
});

describe("PreferencesTab — Desktop auto-open (web only)", () => {
  afterEach(() => {
    cleanup();
    window.localStorage.clear();
    delete (window as { desktopAPI?: unknown }).desktopAPI;
  });

  it("renders the auto-open switch on web, defaults to on, and persists changes to localStorage", async () => {
    const user = userEvent.setup();
    render(<PreferencesTab />, { wrapper: I18nWrapper });

    const toggle = screen.getByRole("switch", {
      name: "Automatically open links in Desktop",
    });
    expect(toggle).toHaveAttribute("aria-checked", "true");

    await user.click(toggle);
    expect(toggle).toHaveAttribute("aria-checked", "false");
    expect(window.localStorage.getItem("multica_desktop_auto_open")).toBe("false");

    await user.click(toggle);
    expect(toggle).toHaveAttribute("aria-checked", "true");
    expect(window.localStorage.getItem("multica_desktop_auto_open")).toBe("true");
  });

  it("hides the auto-open switch in Desktop shell", () => {
    (window as { desktopAPI?: unknown }).desktopAPI = {
      pickDirectory: vi.fn(),
    };
    render(<PreferencesTab />, { wrapper: I18nWrapper });
    expect(
      screen.queryByRole("switch", {
        name: "Automatically open links in Desktop",
      }),
    ).toBeNull();
  });

  it("keeps segmented setting rows wrapping cleanly without hidden horizontal scroll", () => {
    render(<PreferencesTab />, { wrapper: I18nWrapper });
    const group = screen.getByRole("group", { name: "When replying to a running agent" });
    expect(group).toHaveClass("w-fit", "max-w-full");
    expect(group.parentElement).not.toHaveClass("overflow-x-auto");
    const buttons = Array.from(group.querySelectorAll("button"));
    expect(buttons).toHaveLength(2);
    for (const btn of buttons) {
      expect(btn).toHaveClass("flex-auto", "min-w-0");
      expect(btn).not.toHaveClass("whitespace-nowrap");
    }
    const row = group.closest('[data-settings-anchor="running-agent-reply"]');
    expect(row).toHaveClass("flex-wrap");
  });
});
