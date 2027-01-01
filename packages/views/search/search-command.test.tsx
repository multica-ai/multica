import { act, type ReactNode } from "react";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi, type Mock } from "vitest";
import { DEFAULT_APPEARANCE, useAppearanceStore, useInstalledThemesStore } from "@multica/core/appearance";
import { configStore } from "@multica/core/config";
import {
  BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG,
  PLUGINS_V1_FLAG,
} from "@multica/core/feature-flags";
import { buildIssueStatusCatalog } from "@multica/core/issue-statuses/queries";
import { notificationPreferenceOptions } from "@multica/core/notification-preferences/queries";
import {
  useCommandBarContextStore,
  useCommandFrecencyStore,
  useRecentVisitsStore,
  useSearchStore,
  type CommandBarContext,
} from "@multica/core/command-bar";
import { takeInboxBarAction } from "@multica/core/inbox/auto-archive";
import { inboxUnreadSummaryOptions, snoozedInboxOptions } from "@multica/core/inbox/queries";
import { useActiveIssueViewStore } from "@multica/core/issue-views/active-view-store";
import { issueViewEverywhereOptions } from "@multica/core/issue-views/queries";
import { recentProjectIds, recordProjectUse } from "@multica/core/projects";
import { projectListOptions } from "@multica/core/projects/queries";
import { docDetailOptions, docTreeOptions } from "@multica/core/docs";
import { I18nProvider } from "@multica/core/i18n/react";
import { issueDetailOptions, issueSubscribersOptions, issueTasksOptions, issueTimelineOptions } from "@multica/core/issues/queries";
import { pinListOptions } from "@multica/core/pins";
import { autopilotListOptions } from "@multica/core/autopilots/queries";
import { createChatStore, registerChatStore, useChatStore } from "@multica/core/chat";
import { chatSessionsOptions } from "@multica/core/chat/queries";
import { quickActionListOptions } from "@multica/core/quick-actions";
import { configureShortcutPlatform } from "@multica/core/shortcuts";
import { WORKSPACE_PAGES } from "@multica/core/paths";
import type { Issue } from "@multica/core/types";
import { DEFAULT_VOICE_SETTINGS, useVoiceSettingsStore } from "@multica/core/voice";
import {
  agentListOptions,
  memberListOptions,
  skillListOptions,
  squadListOptions,
  workspaceListOptions,
} from "@multica/core/workspace/queries";
import { getTestResources, renderWithI18n } from "../test/i18n";
import enLayout from "../locales/en/layout.json";
import zhHansProjects from "../locales/zh-Hans/projects.json";
import zhHansSearch from "../locales/zh-Hans/search.json";
import { registerComposerFocus } from "../issues/components/composer-focus";
import { SearchCommand } from "./search-command";
import { SEARCH_DEBOUNCE_MS } from "./use-debounced-search";

vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => buildIssueStatusCatalog([]),
}));

const {
  queryData,
  requestedKeys,
  apiFns,
  mockApi,
  mockPush,
  mockPathname,
  mockGetShareableUrl,
  mockRecentItems,
  mockOpenModal,
  mockToast,
  mockSetTheme,
  mockTheme,
  mockCommentCollapseAll,
  mockCommentExpandAll,
  mockResolvedCollapseAll,
  mockResolvedExpandAll,
  mockPrefetchQuery,
} = vi.hoisted(() => {
  const apiFns = new Map<string, ReturnType<typeof vi.fn>>();
  const toast = Object.assign(vi.fn(), {
    success: vi.fn(),
    error: vi.fn(),
    warning: vi.fn(),
    info: vi.fn(),
    message: vi.fn(),
  });
  return {
    queryData: new Map<string, unknown>(),
    // Every query key a mounted useQuery would fetch (enabled), as JSON.
    requestedKeys: new Set<string>(),
    apiFns,
    // Any API method resolves to an empty object unless a test sets it.
    mockApi: new Proxy(
      {},
      {
        get(_, prop) {
          if (typeof prop !== "string" || prop === "then") return undefined;
          if (!apiFns.has(prop)) apiFns.set(prop, vi.fn(() => Promise.resolve({})));
          return apiFns.get(prop);
        },
      },
    ),
    mockPush: vi.fn(),
    mockPathname: { current: "/ws-test/issues" },
    mockGetShareableUrl: vi.fn((p: string) => `https://app.multica/${p}`),
    mockRecentItems: { current: [] as Array<{ id: string; visitedAt: number }> },
    mockOpenModal: vi.fn(),
    mockToast: toast,
    mockSetTheme: vi.fn(),
    mockTheme: { current: "system" as "light" | "dark" | "system" },
    mockCommentCollapseAll: vi.fn(),
    mockCommentExpandAll: vi.fn(),
    mockResolvedCollapseAll: vi.fn(),
    mockResolvedExpandAll: vi.fn(),
    mockPrefetchQuery: vi.fn(() => Promise.resolve()),
  };
});

vi.mock("@tanstack/react-query", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@tanstack/react-query")>();
  type Opts = {
    queryKey: readonly unknown[];
    enabled?: boolean;
    select?: (data: unknown) => unknown;
  };
  const read = (opts: Opts) => {
    if (opts.enabled === false) return undefined;
    requestedKeys.add(JSON.stringify(opts.queryKey));
    const data = queryData.get(JSON.stringify(opts.queryKey));
    return data !== undefined && opts.select ? opts.select(data) : data;
  };
  const fetchLike = (opts: Opts) => {
    const data = queryData.get(JSON.stringify(opts.queryKey));
    return data !== undefined
      ? Promise.resolve(data)
      : Promise.reject(new Error(`unexpected key ${JSON.stringify(opts.queryKey)}`));
  };
  const client = {
    ensureQueryData: fetchLike,
    fetchQuery: fetchLike,
    prefetchQuery: mockPrefetchQuery,
    getQueryData: (key: readonly unknown[]) => queryData.get(JSON.stringify(key)),
    getQueriesData: () => [],
    setQueryData: vi.fn(),
    setQueriesData: vi.fn(),
    invalidateQueries: vi.fn(() => Promise.resolve()),
    cancelQueries: vi.fn(() => Promise.resolve()),
    removeQueries: vi.fn(),
  };
  return {
    ...actual,
    useQuery: (opts: Opts) => {
      const data = read(opts);
      return {
        data,
        isLoading: false,
        isPending: data === undefined,
        isError: false,
        isSuccess: data !== undefined,
      };
    },
    useQueries: (opts: { queries: Opts[]; combine?: (r: unknown[]) => unknown }) => {
      const results = opts.queries.map((q) => ({ data: read(q) }));
      return opts.combine ? opts.combine(results) : results;
    },
    useQueryClient: () => client,
    // Mutations run their mutationFn (which calls the mocked api) and the
    // per-call callbacks; cache side effects are out of scope here.
    useMutation: (opts: { mutationFn?: (vars: unknown) => Promise<unknown> }) => {
      const run = (vars: unknown) => Promise.resolve().then(() => opts.mutationFn?.(vars));
      return {
        mutateAsync: run,
        mutate: (
          vars: unknown,
          cbs?: { onSuccess?: (d: unknown) => void; onError?: (e: unknown) => void },
        ) => {
          run(vars).then(
            (d) => cbs?.onSuccess?.(d),
            (e) => cbs?.onError?.(e),
          );
        },
        isPending: false,
        reset: () => {},
      };
    },
  };
});

vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: mockApi,
}));

vi.mock("@multica/core/auth", async (importOriginal) => {
  const state = { user: { id: "user-me", name: "Me Myself", email: "me@example.com" } };
  return {
    ...(await importOriginal<typeof import("@multica/core/auth")>()),
    useAuthStore: Object.assign((selector?: (s: typeof state) => unknown) => (selector ? selector(state) : state), {
      getState: () => state,
    }),
  };
});

const workbench = vi.hoisted(() => ({ enabled: false }));
const composio = vi.hoisted(() => ({ available: true }));
vi.mock("../common/use-composio-available", () => ({ useComposioAvailable: () => composio.available }));

vi.mock("@multica/core/hooks", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/hooks")>()),
  useWorkspaceId: () => "ws-test",
}));

vi.mock("@multica/core", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core")>()),
  useWorkspaceId: () => "ws-test",
}));

vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    useWorkspacePaths: () => actual.paths.workspace("ws-test"),
    useWorkspaceFeatureEnabled: (flag: string) => flag === "multica_v1" && workbench.enabled,
    useProjectWorkbenchEnabled: () => workbench.enabled,
    useCurrentWorkspace: () => ({ id: "ws-test", slug: "ws-test", name: "Test Workspace" }),
  };
});

vi.mock("../common/actor-avatar", () => ({
  ActorAvatar: ({ actorType, actorId }: { actorType: string; actorId: string }) => (
    <span data-testid="actor-avatar" title={`${actorType}:${actorId}`} />
  ),
}));

vi.mock("@multica/core/issues/stores", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/issues/stores")>();
  const EMPTY: Array<{ id: string; visitedAt: number }> = [];
  return {
    ...actual,
    useRecentIssuesStore: (
      selector?: (state: { byWorkspace: Record<string, typeof mockRecentItems.current> }) => unknown,
    ) => {
      const state = { byWorkspace: { "ws-test": mockRecentItems.current } };
      return selector ? selector(state) : state;
    },
    selectRecentIssues:
      (wsId: string | null) =>
      (state: { byWorkspace: Record<string, typeof mockRecentItems.current> }) =>
        wsId ? (state.byWorkspace[wsId] ?? EMPTY) : EMPTY,
    openCreateIssueWithPreference: (data?: Record<string, unknown> | null) =>
      mockOpenModal("create-issue", data ?? null),
    useCommentCollapseStore: Object.assign(vi.fn(), {
      getState: () => ({ collapseAll: mockCommentCollapseAll, expandAll: mockCommentExpandAll }),
    }),
    useResolvedExpandStore: Object.assign(vi.fn(), {
      getState: () => ({ collapseAll: mockResolvedCollapseAll, expandAll: mockResolvedExpandAll }),
    }),
  };
});

vi.mock("@multica/core/modals", async (importOriginal) => {
  const state = { open: mockOpenModal };
  return {
    ...(await importOriginal<typeof import("@multica/core/modals")>()),
    useModalStore: Object.assign((selector?: (s: typeof state) => unknown) => (selector ? selector(state) : state), {
      getState: () => state,
    }),
  };
});

// Mock the context module, not the barrel: resolveClickIntent and
// useIntentNavigate stay the REAL implementations and read this adapter
// (no openInNewTab — the web shape, so tab intents go through window.open).
vi.mock("../navigation/context", () => {
  const adapter = () => ({
    push: mockPush,
    pathname: mockPathname.current,
    getShareableUrl: mockGetShareableUrl,
  });
  return { useNavigation: adapter, useOptionalNavigation: adapter };
});

vi.mock("@multica/ui/components/common/theme-provider", () => ({
  useTheme: () => ({ theme: mockTheme.current, setTheme: mockSetTheme }),
}));

vi.mock("sonner", () => ({ toast: mockToast }));

const PLACEHOLDER = "Search, or type what needs doing...";
const ME = "user-me";

function I18nWrapper({ children }: { children: ReactNode }) {
  return (
    <I18nProvider locale="en" resources={getTestResources("en")}>
      {children}
    </I18nProvider>
  );
}

// Deliberately NOT a full zh-Hans bundle: only `projects` is translated, so
// the chrome stays addressable by its English strings while a project row's
// status has to come through the projects namespace.
function ChineseI18nWrapper({ children }: { children: ReactNode }) {
  return (
    <I18nProvider
      locale="zh-Hans"
      resources={{ "zh-Hans": { ...getTestResources("en").en, projects: zhHansProjects } }}
    >
      {children}
    </I18nProvider>
  );
}

const renderSearch = () => render(<SearchCommand />, { wrapper: I18nWrapper });
const renderSearchInChinese = () => render(<SearchCommand />, { wrapper: ChineseI18nWrapper });
const input = () => screen.getByPlaceholderText(PLACEHOLDER) as HTMLInputElement;

function seed(options: { queryKey: readonly unknown[] }, data: unknown) {
  queryData.set(JSON.stringify(options.queryKey), data);
}

function api(name: string): Mock {
  return (mockApi as Record<string, Mock>)[name]!;
}

function makeIssue(over: Partial<Issue> & { id: string }): Issue {
  return {
    workspace_id: "ws-test",
    number: 1,
    identifier: "MUL-1",
    title: "Untitled",
    description: null,
    status: "todo",
    priority: "none",
    assignee_type: null,
    assignee_id: null,
    creator_type: "member",
    creator_id: ME,
    parent_issue_id: null,
    project_id: null,
    position: 0,
    start_date: null,
    due_date: null,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    ...over,
  } as Issue;
}

function makeAgent(id: string, name: string, over: Record<string, unknown> = {}) {
  return {
    id,
    workspace_id: "ws-test",
    name,
    description: "",
    avatar_url: null,
    owner_id: ME,
    permission_mode: "private",
    runtime_id: "rt-1",
    runtime_bound: true,
    archived_at: null,
    ...over,
  };
}

function makeMember(userId: string, name: string, email: string) {
  return {
    id: `member-${userId}`,
    workspace_id: "ws-test",
    user_id: userId,
    role: "member" as const,
    created_at: "2026-01-01T00:00:00Z",
    name,
    email,
    avatar_url: null,
  };
}

const registered: string[] = [];
function registerContext(context: CommandBarContext) {
  const token = `test-${registered.length}`;
  registered.push(token);
  act(() => useCommandBarContextStore.getState().register(token, context));
}

/** Rendered cmdk rows, top to bottom, by their value. */
const renderedValues = () =>
  Array.from(document.querySelectorAll<HTMLElement>('[cmdk-item=""]')).map(
    (el) => el.getAttribute("data-value") ?? "",
  );

/** Group headings, top to bottom. */
const renderedHeadings = () =>
  Array.from(document.querySelectorAll<HTMLElement>("[cmdk-group-heading]")).map(
    (el) => el.textContent ?? "",
  );

const selectedValue = () =>
  document.querySelector('[cmdk-item=""][aria-selected="true"]')?.getAttribute("data-value") ?? null;

const rowText = (text: string) =>
  screen.findByText((_, el) => el?.textContent === text && el?.tagName === "SPAN");

describe("SearchCommand", () => {
  beforeEach(() => {
    composio.available = true;
    queryData.clear();
    requestedKeys.clear();
    apiFns.clear();
    apiFns.set("getBaseUrl", vi.fn(() => "http://127.0.0.1:8080"));
    apiFns.set("searchIssues", vi.fn(() => Promise.resolve({ issues: [], total: 0 })));
    apiFns.set("searchProjects", vi.fn(() => Promise.resolve({ projects: [], total: 0 })));
    apiFns.set("searchDocs", vi.fn(() => Promise.resolve({ docs: [] })));
    apiFns.set("searchChatSessions", vi.fn(() => Promise.resolve({ chats: [] })));
    workbench.enabled = false;
    mockPush.mockReset();
    mockPathname.current = "/ws-test/issues";
    mockGetShareableUrl.mockReset().mockImplementation((p: string) => `https://app.multica/${p}`);
    mockRecentItems.current = [];
    mockOpenModal.mockReset();
    mockToast.mockReset();
    mockToast.success.mockReset();
    mockToast.error.mockReset();
    mockToast.warning.mockReset();
    mockSetTheme.mockReset();
    mockTheme.current = "system";
    useAppearanceStore.setState(DEFAULT_APPEARANCE);
    useInstalledThemesStore.setState({ themes: [], folders: {}, fromStore: {} });
    configStore.getState().setThemeStoreEnabled(false);
    configStore.getState().setFeatureFlags({});
    configStore.getState().setAuthConfig({ allowSignup: true, vcsIntegrationAvailable: false });
    useVoiceSettingsStore.getState().update(DEFAULT_VOICE_SETTINGS);
    delete (window as unknown as { desktopAPI?: unknown }).desktopAPI;
    mockCommentCollapseAll.mockReset();
    mockCommentExpandAll.mockReset();
    mockResolvedCollapseAll.mockReset();
    mockResolvedExpandAll.mockReset();
    mockPrefetchQuery.mockReset().mockResolvedValue(undefined);

    seed(memberListOptions("ws-test"), [makeMember(ME, "Me Myself", "me@example.com")]);
    seed(agentListOptions("ws-test"), []);
    seed(squadListOptions("ws-test"), []);

    act(() => {
      for (const token of registered.splice(0)) useCommandBarContextStore.getState().unregister(token);
      useCommandFrecencyStore.getState().clear();
      useRecentVisitsStore.setState({ byWorkspace: {} });
      useSearchStore.setState({ open: true });
    });

    // cmdk calls scrollIntoView on the first selected item, which jsdom doesn't implement
    Element.prototype.scrollIntoView = vi.fn();
  });

  it("closes on a single Escape press from the search input", async () => {
    const user = userEvent.setup();
    renderSearch();
    await user.click(input());
    await user.keyboard("{Escape}");

    await waitFor(() => expect(useSearchStore.getState().open).toBe(false));
    expect(screen.queryByPlaceholderText(PLACEHOLDER)).not.toBeInTheDocument();
  });

  it("shows only creation shortcuts on an empty query off any object page", () => {
    renderSearch();

    expect(screen.queryByText("Pages")).not.toBeInTheDocument();
    expect(renderedHeadings()).toEqual(["New"]);
    expect(renderedValues()).toEqual(["command:new-issue", "command:chat-with-agent"]);
  });

  it("navigates to /chat and hides the inactive shortcut keycap from Chat with an agent on wide touch web", async () => {
    const chatStore = createChatStore({
      storage: { getItem: () => null, setItem: () => {}, removeItem: () => {} },
    });
    chatStore.setState({ floatingChatEnabled: true, isOpen: false });
    registerChatStore(chatStore);

    const originalWidth = window.innerWidth;
    Object.defineProperty(window, "innerWidth", { configurable: true, writable: true, value: 951 });
    const matchMediaSpy = vi.spyOn(window, "matchMedia").mockImplementation((query: string) => ({
      matches: query === "(pointer: coarse)",
      media: query,
      onchange: null,
      addListener: () => {},
      removeListener: () => {},
      addEventListener: () => {},
      removeEventListener: () => {},
      dispatchEvent: () => false,
    }) as MediaQueryList);

    try {
      renderSearch();
      const chatItem = document.querySelector('[data-value="command:chat-with-agent"]');
      expect(chatItem).not.toBeNull();
      // ⌘J is inactive on wide touch web, so its keycap must not be advertised.
      expect(chatItem!.querySelector("kbd")).toBeNull();
      fireEvent.click(chatItem!);

      expect(useChatStore.getState().isOpen).toBe(false);
      expect(mockPush).toHaveBeenCalledWith("/ws-test/chat");
    } finally {
      matchMediaSpy.mockRestore();
      Object.defineProperty(window, "innerWidth", {
        configurable: true,
        writable: true,
        value: originalWidth,
      });
    }
  });

  describe("guest (MUL-9420)", () => {
    beforeEach(() => {
      seed(memberListOptions("ws-test"), [{ ...makeMember(ME, "Me Myself", "me@example.com"), role: "guest" }]);
    });

    it("offers no New issue on an empty query", () => {
      renderSearch();

      expect(renderedValues()).not.toContain("command:new-issue");
      expect(renderedHeadings()).not.toContain("New");
    });

    it("finds no New issue command and no hand-to-agent row while typing", async () => {
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), "new");

      await waitFor(() => expect(input().value).toBe("new"));
      expect(screen.queryByText((_, el) => el?.textContent === "New issue" && el?.tagName === "SPAN")).toBeNull();
      expect(renderedValues()).not.toContain("hand-to-agent");
    });

    it("keeps only the global commands the server allows it (MUL-9883)", async () => {
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), ">");

      expect(renderedValues().filter((v) => v.startsWith("command:"))).toEqual([
        "command:inbox-mark-all-read",
        "command:inbox-archive-all-read",
        "command:theme",
        "command:cycle-page-width",
        "command:feedback",
      ]);
    });

    it("does not ask for the autopilot, skill or doc lists the server refuses it (MUL-9883)", async () => {
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      try {
        renderSearch();
        fireEvent.change(input(), { target: { value: "a" } });

        // Past the doc search debounce, so a request would have gone out.
        await act(async () => {
          vi.advanceTimersByTime(SEARCH_DEBOUNCE_MS + 100);
        });
        expect(api("searchDocs")).not.toHaveBeenCalled();
        expect(api("searchChatSessions")).not.toHaveBeenCalled();

        expect(requestedKeys).toContain(JSON.stringify(agentListOptions("ws-test").queryKey));
        expect(requestedKeys).not.toContain(JSON.stringify(autopilotListOptions("ws-test").queryKey));
        expect(requestedKeys).not.toContain(JSON.stringify(skillListOptions("ws-test").queryKey));
        expect(requestedKeys).not.toContain(JSON.stringify(docTreeOptions("ws-test").queryKey));
      } finally {
        vi.useRealTimers();
      }
    });

    it("drops Change status and New issue from a project's context commands", () => {
      registerContext({
        kind: "project",
        project: { id: "proj-1", title: "Shared project", archived_at: null },
      } as CommandBarContext);
      renderSearch();

      expect(renderedValues()).toContain("command:context-project:project-copy-link");
      expect(renderedValues()).not.toContain("command:context-project:project-status");
      expect(renderedValues()).not.toContain("command:context-project:project-new-issue");
    });
  });

  describe("pages and global commands", () => {
    it("filters navigation pages by query", async () => {
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), "set");

      expect(await rowText("Settings")).toBeInTheDocument();
      expect(screen.queryByText("Inbox")).not.toBeInTheDocument();
    });

    it("offers every workspace nav page, not a hand-maintained subset", async () => {
      const user = userEvent.setup();
      renderSearch();
      // The Pages group is generated from WORKSPACE_PAGES — the registry the
      // sidebar and the desktop tab bar read (MUL-6272).
      for (const [key, page] of Object.entries(WORKSPACE_PAGES)) {
        await user.clear(input());
        await user.type(input(), enLayout.nav[page.navKey]);
        await waitFor(() => expect(renderedValues()).toContain(`page:${key}`));
      }
    });

    it("leaves Apps out when the server has no connected apps", async () => {
      composio.available = false;
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), enLayout.nav.apps);
      await waitFor(() => expect(renderedValues()).not.toContain("page:apps"));
      await user.clear(input());
      await user.type(input(), enLayout.nav.skills);
      await waitFor(() => expect(renderedValues()).toContain("page:skills"));
    });

    it("does not surface a page on an incidental substring of a hidden keyword", async () => {
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), "s");

      expect(await rowText("Settings")).toBeInTheDocument();
      expect(screen.queryByText("Inbox")).not.toBeInTheDocument();
    });

    it("navigates to a page whose label differs from its route segment", async () => {
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), "analytics");
      await user.click(await screen.findByText("Analytics"));

      expect(mockPush).toHaveBeenCalledWith("/ws-test/usage");
      expect(useSearchStore.getState().open).toBe(false);
    });

    it("cmd-click on a result opens it in a new tab instead of navigating in place", async () => {
      const user = userEvent.setup();
      const open = vi.spyOn(window, "open").mockReturnValue(null);
      renderSearch();
      await user.type(input(), "settings");
      fireEvent.click(await screen.findByText("Settings"), { metaKey: true });

      expect(open).toHaveBeenCalledWith(
        "https://app.multica//ws-test/settings",
        "_blank",
        "noopener",
      );
      expect(mockPush).not.toHaveBeenCalled();
      expect(useSearchStore.getState().open).toBe(false);
      open.mockRestore();
    });

    it("cmd+Enter opens the highlighted result in a new tab", async () => {
      const user = userEvent.setup();
      const open = vi.spyOn(window, "open").mockReturnValue(null);
      renderSearch();
      await user.type(input(), "settings");
      await screen.findByText("Settings");
      fireEvent.keyDown(input(), { key: "Enter", metaKey: true });

      expect(open).toHaveBeenCalledWith(
        "https://app.multica//ws-test/settings",
        "_blank",
        "noopener",
      );
      expect(mockPush).not.toHaveBeenCalled();
      open.mockRestore();
    });

    it("a plain selection after an abandoned cmd-click does not inherit the stale intent", async () => {
      const user = userEvent.setup();
      const open = vi.spyOn(window, "open").mockReturnValue(null);
      renderSearch();
      fireEvent.click(input(), { metaKey: true });
      await user.type(input(), "settings");
      await user.click(await screen.findByText("Settings"));

      expect(mockPush).toHaveBeenCalledWith("/ws-test/settings");
      expect(open).not.toHaveBeenCalled();
      open.mockRestore();
    });

    it("opens New issue and New project through the modal store", async () => {
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), "new");

      expect(await rowText("New project")).toBeInTheDocument();
      await user.click(await rowText("New issue"));

      expect(mockOpenModal).toHaveBeenCalledWith("create-issue", null);
      expect(useSearchStore.getState().open).toBe(false);
    });

    it("changes the mode through a submenu that marks the current mode and theme", async () => {
      const user = userEvent.setup();
      mockTheme.current = "dark";
      configStore.getState().setThemeStoreEnabled(true);
      renderSearch();
      await user.type(input(), "theme");
      await user.click(await rowText("Change theme..."));

      expect(within(screen.getByRole("navigation", { name: "Current menu" })).getByText("Change theme")).toBeInTheDocument();
      expect(renderedHeadings()).toEqual(["Mode", "Theme"]);
      expect(renderedValues()).toEqual([
        "theme:light",
        "theme:dark",
        "theme:system",
        "color-theme:default",
        "theme-store:browse",
      ]);
      expect(screen.getByLabelText("Current mode").closest("[cmdk-item]")).toHaveAttribute("data-value", "theme:dark");
      expect(screen.getByLabelText("Current theme").closest("[cmdk-item]")).toHaveAttribute(
        "data-value",
        "color-theme:default",
      );

      await user.click(screen.getByText("Light"));
      expect(mockSetTheme).toHaveBeenCalledWith("light");
      expect(useSearchStore.getState().open).toBe(false);
    });

    it("opens the theme store from the theme submenu when enabled", async () => {
      const user = userEvent.setup();
      configStore.getState().setThemeStoreEnabled(true);
      renderSearch();
      await user.type(input(), "theme");
      await user.click(await rowText("Change theme..."));
      await user.click(screen.getByText("Browse theme store..."));

      expect(mockOpenModal).toHaveBeenCalledWith("theme-store");
      expect(useSearchStore.getState().open).toBe(false);
    });

    it("switches the colour theme from the theme submenu", async () => {
      const user = userEvent.setup();
      useInstalledThemesStore.setState({
        themes: [
          { apiVersion: 1, id: "pop", name: "Pop", css: "" },
          { apiVersion: 1, id: "github", name: "GitHub", css: "" },
        ],
        folders: {},
        fromStore: { pop: "1.0.0", github: "1.0.0" },
      });
      useAppearanceStore.setState({ theme: "github" });
      renderSearch();
      await user.type(input(), "主题");
      await user.click(await rowText("Change theme..."));

      expect(screen.getByLabelText("Current theme").closest("[cmdk-item]")).toHaveAttribute(
        "data-value",
        "color-theme:github",
      );
      await user.click(screen.getByText("Pop"));

      expect(useAppearanceStore.getState().theme).toBe("pop");
      expect(mockSetTheme).not.toHaveBeenCalled();
      expect(useSearchStore.getState().open).toBe(false);
    });

    it("finds installed themes by id and truncates a long name", async () => {
      const user = userEvent.setup();
      const name = "A very long community theme name, forty!";
      useInstalledThemesStore.setState({
        themes: [{ apiVersion: 1, id: "solarized", name, css: "" }],
        folders: {},
        fromStore: {},
      });
      renderSearch();
      await user.type(input(), "theme");
      await user.click(await rowText("Change theme..."));
      await user.type(screen.getByPlaceholderText("Filter..."), "solar");

      expect(renderedHeadings()).toEqual(["Theme"]);
      expect(renderedValues()).toEqual(["color-theme:solarized"]);
      expect(await rowText(name)).toHaveClass("min-w-0", "flex-1", "truncate");

      await user.keyboard("{Enter}");
      expect(useAppearanceStore.getState().theme).toBe("solarized");
    });

    it("marks Default when the chosen theme is no longer installed", async () => {
      const user = userEvent.setup();
      useAppearanceStore.setState({ theme: "uninstalled" });
      renderSearch();
      await user.type(input(), "theme");
      await user.click(await rowText("Change theme..."));

      expect(screen.getByLabelText("Current theme").closest("[cmdk-item]")).toHaveAttribute(
        "data-value",
        "color-theme:default",
      );
    });

    it("Backspace on an empty submenu input returns to the root", async () => {
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), "theme");
      await user.click(await rowText("Change theme..."));

      const pageInput = screen.getByPlaceholderText("Filter...");
      await user.type(pageInput, "da");
      expect(renderedValues()).toEqual(["theme:dark"]);
      await user.keyboard("{Backspace}{Backspace}");
      // Clearing the filter keeps the submenu; one more Backspace leaves it.
      expect(screen.getByPlaceholderText("Filter...")).toBeInTheDocument();
      await user.keyboard("{Backspace}");

      expect(await screen.findByPlaceholderText(PLACEHOLDER)).toBeInTheDocument();
      expect(screen.queryByRole("navigation", { name: "Current menu" })).not.toBeInTheDocument();
    });

    it("lets Home/End edit the query caret instead of hijacking result navigation", async () => {
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), "new");
      await rowText("New project");

      const first = selectedValue();
      expect(first).not.toBeNull();
      await user.keyboard("{ArrowDown}");
      expect(selectedValue()).not.toBe(first);
      await user.keyboard("{ArrowUp}");
      expect(selectedValue()).toBe(first);

      await user.keyboard("{Home}");
      expect(input().selectionStart).toBe(0);
      expect(selectedValue()).toBe(first);
      await user.keyboard("{End}");
      expect(input().selectionStart).toBe(input().value.length);
      expect(selectedValue()).toBe(first);
    });
  });

  describe("scope prefixes", () => {
    it("'>' limits the list to commands", async () => {
      const user = userEvent.setup();
      seed(agentListOptions("ws-test"), [makeAgent("agent-newton", "Newton")]);
      renderSearch();
      await user.type(input(), ">new");

      await rowText("New project");
      expect(renderedValues().every((v) => v.startsWith("command:"))).toBe(true);
      expect(api("searchIssues")).not.toHaveBeenCalled();
    });

    it("'@' limits the list to people and agents", async () => {
      const user = userEvent.setup();
      seed(agentListOptions("ws-test"), [makeAgent("agent-lambda", "Lambda")]);
      renderSearch();
      await user.type(input(), "@lam");

      await waitFor(() => expect(renderedValues()).toEqual(["agent:agent-lambda"]));
      expect(api("searchIssues")).not.toHaveBeenCalled();
    });

    it("'#' searches issues only", async () => {
      const user = userEvent.setup();
      api("searchIssues").mockResolvedValue({
        issues: [makeIssue({ id: "issue-settings", identifier: "MUL-5", title: "settings crash" })],
        total: 1,
      });
      renderSearch();
      await user.type(input(), "#settings");

      await waitFor(() => expect(renderedValues()).toEqual(["issue-settings"]), { timeout: 2000 });
      expect(api("searchProjects")).not.toHaveBeenCalled();
    });
  });

  describe("opening a chat", () => {
    // The palette asks the Chat page to focus the picked chat's compose box;
    // each test reads a fresh chat store.
    const withChatStore = (run: () => Promise<void> | void) => async () => {
      const memory = new Map<string, string>();
      registerChatStore(
        createChatStore({
          storage: {
            getItem: (k) => memory.get(k) ?? null,
            setItem: (k, v) => void memory.set(k, v),
            removeItem: (k) => void memory.delete(k),
          },
        }),
      );
      await run();
    };
    const chats = [
      { id: "chat-1", workspace_id: "ws-test", title: "Release triage", status: "active" },
    ];

    it(
      "from a search result asks the Chat page to focus its compose box",
      withChatStore(async () => {
        seed(chatSessionsOptions("ws-test"), chats);
        const user = userEvent.setup();
        renderSearch();
        await user.type(input(), "triage");

        const group = await screen.findByRole("group", { name: "Chats" });
        fireEvent.click(within(group).getAllByRole("option")[0]!);

        expect(mockPush).toHaveBeenCalledWith("/ws-test/chat?session=chat-1");
        expect(useChatStore.getState().composerFocusRequest).toMatchObject({
          sessionId: "chat-1",
          surface: "page",
        });
      }),
    );

    it(
      "from Recent asks the Chat page to focus its compose box",
      withChatStore(() => {
        seed(chatSessionsOptions("ws-test"), chats);
        act(() => {
          useRecentVisitsStore.getState().recordVisit("ws-test", { type: "chat", id: "chat-1" });
        });
        renderSearch();

        fireEvent.click(screen.getByText("Release triage"));

        expect(mockPush).toHaveBeenCalledWith("/ws-test/chat?session=chat-1");
        expect(useChatStore.getState().composerFocusRequest).toMatchObject({
          sessionId: "chat-1",
          surface: "page",
        });
      }),
    );
  });

  describe("search results", () => {
    it("ranks an agent typed by name as the best match with its actions", async () => {
      const user = userEvent.setup();
      seed(agentListOptions("ws-test"), [
        makeAgent("agent-alpha", "Alpha Lambda Helper"),
        makeAgent("agent-lambda", "Lambda"),
      ]);
      renderSearch();
      await user.type(input(), "lambda");

      await waitFor(() => expect(renderedValues()[0]).toBe("best:agent:agent-lambda"));
      expect(renderedHeadings().slice(0, 2)).toEqual(["Best match", "Actions"]);
      expect(renderedValues()).toContain("best-action:chat");
    });

    it("finds a doc by title, names its folder, and opens it", async () => {
      seed(docTreeOptions("ws-test"), {
        folders: [{ id: "folder-eng", title: "Engineering" }],
        docs: [
          { id: "doc-runbook", title: "Release runbook", folderId: "folder-eng" },
          { id: "doc-blank", title: "", folderId: null },
        ],
      });
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), "runbook");

      const docs = await screen.findByRole("group", { name: "Docs" });
      const rows = within(docs).getAllByRole("option");
      expect(rows).toHaveLength(1);
      expect(rows[0]).toHaveTextContent("Release runbookEngineering");
      fireEvent.click(rows[0]!);
      expect(mockPush).toHaveBeenCalledWith("/ws-test/docs/doc-runbook");
    });

    it("keeps instant chat titles first, adds excerpts once and opens archived body hits", async () => {
      const active = { id: "live", title: "Rotation plan", status: "active" };
      const archived = { id: "old", title: "Release notes", status: "archived" };
      seed(chatSessionsOptions("ws-test"), [active, archived, { ...archived, id: "title-only", title: "Rotation" }]);
      api("searchChatSessions").mockResolvedValue({
        chats: [
          { ...archived, matched_snippet: "See [rotation](mention://doc/guide) steps" },
          { ...active, matched_snippet: "Key rotation on Friday" },
        ],
      });
      renderSearch();
      fireEvent.change(input(), { target: { value: "rotation" } });
      const chats = within(screen.getByRole("group", { name: "Chats" }));
      expect(chats.getAllByRole("option")).toHaveLength(1);
      expect(api("searchChatSessions")).not.toHaveBeenCalled();
      await waitFor(() => expect(chats.getAllByRole("option")).toHaveLength(2));
      const rows = chats.getAllByRole("option");
      expect(rows[0]).toHaveTextContent("Rotation planKey rotation on Friday");
      expect(rows[1]).toHaveTextContent("Release notesSee rotation steps");
      fireEvent.click(rows[1]!);
      expect(mockPush).toHaveBeenCalledWith("/ws-test/chat?session=old");
    });

    it("disables old chat results and withholds old excerpts from new title hits", async () => {
      const active = { id: "live", title: "Rotation plan", status: "active" };
      seed(chatSessionsOptions("ws-test"), [active]);
      api("searchChatSessions").mockResolvedValueOnce({
        chats: [
          { ...active, matched_snippet: "Old excerpt" },
          { id: "old", title: "Notes", matched_snippet: "Old body" },
        ],
      });
      renderSearch();
      fireEvent.change(input(), { target: { value: "rota" } });
      await screen.findByText("Old excerpt");
      fireEvent.change(input(), { target: { value: "rotation" } });
      expect(screen.queryByText("Old excerpt")).not.toBeInTheDocument();
      const old = screen.getByText("Old body").closest('[role="option"]')!;
      expect(old).toHaveAttribute("aria-disabled", "true");
      fireEvent.click(old);
      expect(mockPush).not.toHaveBeenCalled();
    });

    it("adds server content hits under Docs with an excerpt, without repeating title hits", async () => {
      seed(docTreeOptions("ws-test"), {
        folders: [{ id: "folder-eng", title: "Engineering" }],
        docs: [{ id: "doc-rotation", title: "Key rotation", folderId: "folder-eng" }],
      });
      const summary = (id: string, title: string) => ({
        id, workspaceId: "ws-test", folderId: "folder-eng", title, revision: 1, versionCount: 1,
        createdByType: "member", createdById: ME, updatedByType: "member", updatedById: ME,
        createdAt: "2026-11-19T00:00:00Z", updatedAt: "2026-11-19T00:00:00Z",
      });
      api("searchDocs").mockResolvedValue({
        docs: [
          { ...summary("doc-rotation", "Key rotation"), matchSource: "title", matchedSnippet: null },
          {
            ...summary("doc-runbook", "Release runbook"),
            matchSource: "content",
            matchedSnippet: "...before cutover, follow [Key rotation](mention://doc/doc-rotation) steps...",
          },
        ],
      });
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), "rotation");

      const docs = await screen.findByRole("group", { name: "Docs" });
      await waitFor(() => expect(within(docs).getAllByRole("option")).toHaveLength(2));
      const rows = within(docs).getAllByRole("option");
      expect(rows[0]).toHaveTextContent("Key rotationEngineering");
      expect(rows[1]).toHaveTextContent("Release runbook...before cutover, follow Key rotation steps...");
      expect(api("searchDocs")).toHaveBeenCalledWith(expect.objectContaining({ q: "rotation", limit: 10 }));
    });

    it("lists workspace members and navigates to the member page", async () => {
      const user = userEvent.setup();
      seed(memberListOptions("ws-test"), [
        makeMember(ME, "Me Myself", "me@example.com"),
        makeMember("user-1", "Alice Zhang", "alice@example.com"),
        makeMember("user-2", "Bob Liu", "bob@example.com"),
      ]);
      renderSearch();
      await user.type(input(), "alice");

      await waitFor(() => expect(renderedValues()[0]).toBe("best:member:user-1"));
      expect(screen.queryByText("Bob Liu")).not.toBeInTheDocument();
      fireEvent.keyDown(input(), { key: "Enter" });

      expect(mockPush).toHaveBeenCalledWith("/ws-test/members/user-1");
    });

    it("renders recent issues joined from the query cache with type labels", () => {
      mockRecentItems.current = [
        { id: "issue-1", visitedAt: 1000 },
        { id: "deleted-issue", visitedAt: 950 },
        { id: "issue-2", visitedAt: 900 },
      ];
      seed(issueDetailOptions("ws-test", "issue-1"), makeIssue({ id: "issue-1", identifier: "MUL-1", title: "First issue" }));
      seed(
        issueDetailOptions("ws-test", "issue-2"),
        makeIssue({ id: "issue-2", identifier: "MUL-2", title: "Second issue", status: "done" }),
      );
      renderSearch();

      expect(screen.getByText("Recent")).toBeInTheDocument();
      expect(screen.getByText("First issue")).toBeInTheDocument();
      expect(screen.getByText("Second issue")).toBeInTheDocument();
      expect(screen.getAllByText("Issue")).toHaveLength(2);
      expect(screen.queryByText("deleted-issue")).not.toBeInTheDocument();
    });

    it("renders description and comment snippets regardless of match_source", async () => {
      const user = userEvent.setup();
      api("searchIssues").mockResolvedValue({
        issues: [
          {
            ...makeIssue({ id: "issue-snippet", identifier: "MUL-99", title: "HTML rendering pipeline" }),
            match_source: "title",
            matched_description_snippet: "...uses HTML templates from [Render guide](mention://doc/doc-1) for rendering...",
            matched_comment_snippet: "...we should migrate away from HTML...",
          },
        ],
        total: 1,
      });
      renderSearch();
      await user.type(input(), "html");

      await waitFor(() => expect(renderedValues()).toContain("issue-snippet"), { timeout: 2000 });
      expect(
        screen.getByText((_, el) => !!el?.textContent?.includes("uses HTML templates from Render guide for") && el?.tagName === "SPAN"),
      ).toBeInTheDocument();
      expect(
        screen.getByText((_, el) => !!el?.textContent?.includes("migrate away from HTML") && el?.tagName === "SPAN"),
      ).toBeInTheDocument();
    });
  });

  describe("workspace switching", () => {
    beforeEach(() => {
      seed(workspaceListOptions(), [
        { id: "ws-zeta", name: "Zeta Labs", slug: "zeta", avatar_url: null, created_at: "2025-01-01T00:00:00Z" },
        { id: "ws-test", name: "Test Workspace", slug: "ws-test", avatar_url: null, created_at: "2025-06-01T00:00:00Z" },
        { id: "ws-acme", name: "Acme Corp", slug: "acme-hq", avatar_url: null, created_at: "2026-01-01T00:00:00Z" },
      ]);
      seed(inboxUnreadSummaryOptions(), [
        { workspace_id: "ws-acme", count: 2 },
        { workspace_id: "ws-test", count: 5 },
      ]);
    });

    const workspaceRows = () =>
      within(screen.getByRole("group", { name: "Workspaces" })).getAllByRole("option");

    it("hides the Workspaces group on an empty query", () => {
      renderSearch();
      expect(screen.queryByText("Workspaces")).not.toBeInTheDocument();
    });

    it('lists every other workspace for "workspace", oldest first, with unread dots', async () => {
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), "workspace");

      await waitFor(() =>
        expect(workspaceRows().map((row) => row.textContent)).toEqual([
          expect.stringContaining("Zeta Labs"),
          expect.stringContaining("Acme Corp"),
        ]),
      );
      const [zeta, acme] = workspaceRows();
      expect(within(zeta!).queryByTestId("workspace-unread-dot")).toBeNull();
      expect(within(acme!).getByTestId("workspace-unread-dot")).toBeInTheDocument();
    });

    it("switches to a workspace by slug", async () => {
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), "acme");
      fireEvent.click(await rowText("Acme Corp"));

      expect(mockPush).toHaveBeenCalledWith("/acme-hq/issues");
    });
  });

  describe("views", () => {
    const makeView = (id: string, name: string, over: Record<string, unknown> = {}) => ({
      id,
      workspace_id: "ws-test",
      owner_id: ME,
      name,
      scope_type: "workspace",
      scope_id: null,
      visibility: "private",
      query: {},
      display: {},
      ...over,
    });

    beforeEach(() => {
      act(() => useActiveIssueViewStore.setState({ active: {} }));
      seed(issueViewEverywhereOptions("ws-test"), [
        makeView("view-bugs", "Open bugs"),
        makeView("view-launch", "Launch blockers", { scope_type: "project", scope_id: "proj-1" }),
      ]);
      seed(projectListOptions("ws-test"), { projects: [{ id: "proj-1", title: "Website" }] });
    });

    const viewRows = () => within(screen.getByRole("group", { name: "Views" })).getAllByRole("option");

    it("opens a saved view on its surface and makes it the active view", async () => {
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), "open bugs");
      fireEvent.click(await rowText("Open bugs"));

      expect(mockPush).toHaveBeenCalledWith("/ws-test/issues?view=view-bugs");
      expect(useActiveIssueViewStore.getState().active).toEqual({ "ws-test:workspace": "view-bugs" });
      expect(useSearchStore.getState().open).toBe(false);
    });

    it.each([false, true])("opens a project view with workbench enabled = %s", async (enabled) => {
      workbench.enabled = enabled;
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), "launch");

      await waitFor(() => expect(viewRows()[0]).toHaveTextContent("Launch blockersWebsite"));
      fireEvent.click(viewRows()[0]!);
      expect(mockPush).toHaveBeenCalledWith(
        enabled ? "/ws-test/projects/proj-1?view=view-launch&tab=issues" : "/ws-test/projects/proj-1?view=view-launch",
      );
    });

    it("opens a built-in view", async () => {
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), "working");
      fireEvent.click(await rowText("Working"));

      expect(mockPush).toHaveBeenCalledWith("/ws-test/issues?view=working");
      expect(useActiveIssueViewStore.getState().active).toEqual({ "ws-test:workspace": "working" });
    });

    it('lists every view under the Views page for "views"', async () => {
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), "views");

      await waitFor(() => expect(viewRows()).toHaveLength(6));
      expect(renderedValues().indexOf("page:views")).toBeLessThan(renderedValues().indexOf("view:view-bugs"));
    });

    it("leaves this tab's active view alone when the view opens in a new tab", async () => {
      const user = userEvent.setup();
      const open = vi.spyOn(window, "open").mockReturnValue(null);
      renderSearch();
      await user.type(input(), "open bugs");
      fireEvent.click(await rowText("Open bugs"), { metaKey: true });

      expect(open).toHaveBeenCalledWith(
        "https://app.multica//ws-test/issues?view=view-bugs",
        "_blank",
        "noopener",
      );
      expect(mockPush).not.toHaveBeenCalled();
      expect(useActiveIssueViewStore.getState().active).toEqual({});
      open.mockRestore();
    });
  });

  describe("current agent", () => {
    it("opens the agent's settings when 'settings' is typed", async () => {
      const user = userEvent.setup();
      const agent = makeAgent("agent-lambda", "Lambda");
      seed(agentListOptions("ws-test"), [agent]);
      registerContext({ kind: "agent", agent } as CommandBarContext);
      renderSearch();
      await user.type(input(), "settings");

      await waitFor(() =>
        expect(renderedValues()).toContain("command:context-agent:agent-settings"),
      );
      await user.click(await rowText("Open agent settings"));
      expect(mockPush).toHaveBeenCalledWith("/ws-test/agents/agent-lambda?view=general");
    });
  });

  describe("chat project picker", () => {
    async function openPicker() {
      const user = userEvent.setup();
      const changeProject = vi.fn();
      registerContext({
        kind: "chat",
        session: {
          id: "chat-1",
          workspace_id: "ws-test",
          agent_id: "agent-1",
          creator_id: ME,
          project_id: "orchard",
          title: "Release plan",
          status: "active",
          has_unread: false,
          created_at: "2026-01-01T00:00:00Z",
          updated_at: "2026-01-01T00:00:00Z",
        },
        archive: vi.fn(),
        changeProject,
      });
      seed(projectListOptions("ws-test"), {
        projects: [
          { id: "orchard", title: "Orchard" },
          { id: "north", title: "North Star" },
        ],
      });
      renderSearch();
      await user.click(await rowText("Link to project..."));
      return { user, changeProject };
    }

    it("shares recent choices with other project pickers", async () => {
      recordProjectUse(ME, "ws-test", "north");
      const { user } = await openPicker();
      expect(renderedValues()).toEqual(["chat-project:none", "chat-project:north", "chat-project:orchard"]);
      await user.click(await rowText("Orchard"));
      expect(recentProjectIds(ME, "ws-test")[0]).toBe("orchard");
    });

    it("selects the matching project even when No project appears first", async () => {
      const { user, changeProject } = await openPicker();
      await user.type(screen.getByRole("combobox"), "no");
      expect(renderedValues()).toEqual(["chat-project:none", "chat-project:north"]);
      await user.keyboard("{Enter}");
      expect(changeProject).toHaveBeenCalledExactlyOnceWith("north");
    });

    it("requires an explicit choice to unlink when only No project matches", async () => {
      const { user, changeProject } = await openPicker();
      const field = screen.getByRole("combobox");
      expect(selectedValue()).toBe("chat-project:none");
      await user.type(field, "  ");
      expect(selectedValue()).toBe("chat-project:none");
      await user.type(field, "no project");
      expect(renderedValues()).toEqual(["chat-project:none"]);
      await user.keyboard("{Enter}");
      expect(changeProject).not.toHaveBeenCalled();
      expect(useSearchStore.getState().open).toBe(true);
      expect(selectedValue()).toBeNull();

      await user.keyboard("{ArrowDown}{Enter}");
      expect(changeProject).toHaveBeenCalledExactlyOnceWith(null);
    });
  });

  describe("current issue", () => {
    const issue = makeIssue({ id: "issue-1", identifier: "MUL-42", title: "Safari login loop" });

    beforeEach(() => {
      seed(issueDetailOptions("ws-test", "issue-1"), issue);
      registerContext({ kind: "issue", issue });
    });

    it("leads the empty state with the issue's commands under its own heading", () => {
      renderSearch();

      expect(renderedHeadings()[0]).toContain("Current issue");
      expect(renderedHeadings()[0]).toContain("MUL-42");
      expect(renderedValues().slice(0, 4)).toEqual([
        "command:context-issue:issue-status",
        "command:context-issue:issue-assignee",
        "command:context-issue:issue-priority",
        "command:context-issue:issue-copy-link",
      ]);
      // The input stays a global search: no context chip inside it.
      expect(input().value).toBe("");
    });

    it("keeps the page's issue ahead of a list cursor registered after it", () => {
      registerContext({ kind: "issue", issue: makeIssue({ id: "issue-2", identifier: "MUL-7" }), cursor: true });
      renderSearch();

      expect(renderedHeadings()[0]).toContain("MUL-42");
    });

    it("opens a submenu from its row, with the issue in the breadcrumb", async () => {
      const user = userEvent.setup();
      renderSearch();
      await user.click(await rowText("Change status..."));

      expect(screen.getByRole("navigation", { name: "Current menu" })).toHaveTextContent("MUL-42Change status");
      expect(renderedValues().length).toBeGreaterThan(0);
      expect(renderedValues().every((v) => v.startsWith("status:"))).toBe(true);
    });

    it("selects the first row of a submenu opened with an empty query, and the root's on the way back", async () => {
      const user = userEvent.setup();
      renderSearch();
      await rowText("Change status...");
      await user.keyboard("{Enter}");

      expect(screen.getByRole("navigation", { name: "Current menu" })).toHaveTextContent("MUL-42Change status");
      expect(selectedValue()).toBe(renderedValues()[0]);

      await user.keyboard("{ArrowDown}{Backspace}");
      expect(await screen.findByPlaceholderText(PLACEHOLDER)).toBeInTheDocument();
      expect(selectedValue()).toBe(renderedValues()[0]);
    });

    it("ranks the issue's command first when its name is typed", async () => {
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), "status");

      await waitFor(() => expect(renderedValues()[0]).toBe("command:context-issue:issue-status"));
      fireEvent.keyDown(input(), { key: "Enter" });
      expect(screen.getByRole("navigation", { name: "Current menu" })).toHaveTextContent("MUL-42Change status");
    });

    it.each(["s", "a", "p"])("types '%s' into the search instead of opening a submenu", async (key) => {
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), key);

      expect(input().value).toBe(key);
      expect(screen.queryByRole("navigation", { name: "Current menu" })).not.toBeInTheDocument();
    });

    it("searches a person whose name starts with A instead of assigning", async () => {
      const user = userEvent.setup();
      seed(memberListOptions("ws-test"), [
        makeMember(ME, "Me Myself", "me@example.com"),
        makeMember("user-1", "Alice Zhang", "alice@example.com"),
      ]);
      renderSearch();
      await user.type(input(), "alice");

      await waitFor(() => expect(renderedValues()[0]).toBe("best:member:user-1"));
      fireEvent.keyDown(input(), { key: "Enter" });

      expect(mockPush).toHaveBeenCalledWith("/ws-test/members/user-1");
      expect(api("updateIssue")).not.toHaveBeenCalled();
      expect(mockOpenModal).not.toHaveBeenCalled();
    });

    it("writes a priority picked in the submenu to the issue", async () => {
      const user = userEvent.setup();
      renderSearch();
      await user.click(await rowText("Set priority..."));
      await user.click(screen.getByText("High"));

      await waitFor(() => expect(api("updateIssue")).toHaveBeenCalledWith("issue-1", { priority: "high" }));
      expect(useSearchStore.getState().open).toBe(false);
    });

    it("copies the issue link and identifier", async () => {
      const user = userEvent.setup();
      const writeSpy = vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue(undefined);
      renderSearch();
      await user.type(input(), "copy");
      await user.click(await rowText("Copy issue link"));

      await waitFor(() => expect(writeSpy).toHaveBeenCalledWith("https://app.multica//ws-test/issues/MUL-42"));

      act(() => useSearchStore.setState({ open: true }));
      await user.type(input(), "copy");
      await user.click(await rowText("Copy identifier (MUL-42)"));
      await waitFor(() => expect(writeSpy).toHaveBeenCalledWith("MUL-42"));
      expect(mockToast.success).toHaveBeenCalledWith("Copied MUL-42");
      writeSpy.mockRestore();
    });

    it("folds all comments, including expanded resolved threads", async () => {
      const user = userEvent.setup();
      seed(issueTimelineOptions("issue-1"), [
        { type: "activity", id: "act-1", actor_type: "member", actor_id: "u1", created_at: "2026-01-01T00:00:00Z", action: "status_changed" },
        { type: "comment", id: "root-1", actor_type: "member", actor_id: "u1", created_at: "2026-01-01T01:00:00Z", parent_id: null },
        { type: "comment", id: "reply-1", actor_type: "member", actor_id: "u1", created_at: "2026-01-01T02:00:00Z", parent_id: "root-1" },
        { type: "comment", id: "root-2", actor_type: "member", actor_id: "u1", created_at: "2026-01-01T03:00:00Z", parent_id: null, resolved_at: "2026-01-02T00:00:00Z" },
      ]);
      renderSearch();
      await user.type(input(), "fold");
      await user.click(await rowText("Fold all comments"));

      await waitFor(() => expect(mockCommentCollapseAll).toHaveBeenCalledWith("issue-1", ["root-1", "root-2"]));
      expect(mockResolvedCollapseAll).toHaveBeenCalledWith("issue-1");
      expect(mockCommentExpandAll).not.toHaveBeenCalled();
    });

    it("unfolds all comments and expands resolved threads", async () => {
      const user = userEvent.setup();
      seed(issueTimelineOptions("issue-1"), [
        { type: "comment", id: "root-1", actor_type: "member", actor_id: "u1", created_at: "2026-01-01T01:00:00Z", parent_id: null },
        { type: "comment", id: "root-2", actor_type: "member", actor_id: "u1", created_at: "2026-01-01T03:00:00Z", parent_id: null, resolved_at: "2026-01-02T00:00:00Z" },
        { type: "comment", id: "root-3", actor_type: "member", actor_id: "u1", created_at: "2026-01-01T04:00:00Z", parent_id: null },
        { type: "comment", id: "reply-3", actor_type: "member", actor_id: "u1", created_at: "2026-01-01T05:00:00Z", parent_id: "root-3", resolved_at: "2026-01-02T01:00:00Z" },
      ]);
      renderSearch();
      await user.type(input(), "unfold");
      await user.click(await rowText("Unfold all comments"));

      await waitFor(() => expect(mockCommentExpandAll).toHaveBeenCalledWith("issue-1"));
      expect(mockResolvedExpandAll).toHaveBeenCalledWith("issue-1", ["root-2", "root-3"]);
      expect(mockCommentCollapseAll).not.toHaveBeenCalled();
    });

    it("offers assigning the open issue to a best-matched agent", async () => {
      const user = userEvent.setup();
      seed(agentListOptions("ws-test"), [makeAgent("agent-lambda", "Lambda")]);
      renderSearch();
      await user.type(input(), "lambda");

      await user.click(await rowText("Assign MUL-42 to Lambda"));
      // Handing a live issue to an agent goes through the run-confirm gate.
      expect(mockOpenModal).toHaveBeenCalledWith(
        "issue-run-confirm",
        expect.objectContaining({ issueIds: ["issue-1"], assigneeType: "agent", assigneeId: "agent-lambda" }),
      );
    });

    it("offers Delete issue on an issue the viewer created", async () => {
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), "delete");
      await waitFor(() => expect(renderedValues()).toContain("command:context-issue:issue-delete"));
    });

    it("drops Delete issue on someone else's issue", async () => {
      act(() => {
        for (const token of registered.splice(0)) useCommandBarContextStore.getState().unregister(token);
      });
      registerContext({ kind: "issue", issue: { ...issue, creator_id: "user-other" } });
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), "delete");

      expect(renderedValues()).not.toContain("command:context-issue:issue-delete");
    });

    it("drops Delete issue for a guest, even on an issue it created (MUL-9877)", async () => {
      seed(memberListOptions("ws-test"), [{ ...makeMember(ME, "Me Myself", "me@example.com"), role: "guest" }]);
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), "delete");

      expect(renderedValues()).not.toContain("command:context-issue:issue-delete");
    });

    it("leaves a guest only the commands the server allows, without loading runs or quick actions (MUL-9883)", async () => {
      seed(memberListOptions("ws-test"), [{ ...makeMember(ME, "Me Myself", "me@example.com"), role: "guest" }]);
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), ">");

      expect(renderedValues().filter((v) => v.startsWith("command:context-issue:"))).toEqual([
        "command:context-issue:issue-copy-link",
        "command:context-issue:issue-subscribe",
        "command:context-issue:issue-pin",
        "command:context-issue:issue-snooze",
        "command:context-issue:issue-copy-identifier",
        "command:context-issue:issue-fold-comments",
        "command:context-issue:issue-unfold-comments",
      ]);
      expect(requestedKeys).not.toContain(JSON.stringify(quickActionListOptions("ws-test").queryKey));
      expect(requestedKeys).not.toContain(JSON.stringify(issueTasksOptions("issue-1").queryKey));
    });

    it("renders unified PinToggleIcon and BellToggleIcon for issue and project pin/subscribe commands while keeping action labels", async () => {
      seed(pinListOptions("ws-test", ME), [
        { id: "pin-1", workspace_id: "ws-test", user_id: ME, item_type: "issue", item_id: "issue-1", position: 0, created_at: "2026-01-01T00:00:00Z" },
      ]);
      seed(issueSubscribersOptions("issue-1"), [
        { issue_id: "issue-1", user_type: "member", user_id: ME, created_at: "2026-01-01T00:00:00Z" },
      ]);
      const user = userEvent.setup();
      const { unmount } = renderSearch();
      await user.type(input(), ">");

      const unpinItem = document.querySelector('[data-value="command:context-issue:issue-pin"]');
      const unsubItem = document.querySelector('[data-value="command:context-issue:issue-subscribe"]');
      expect(unpinItem).toHaveTextContent("Unpin from sidebar");
      expect(unpinItem?.querySelector('[data-slot="pin-toggle-icon"]')).toHaveAttribute("data-pinned", "true");
      expect(unpinItem?.querySelector(".icon-pin-off")).toBeNull();
      expect(unsubItem).toHaveTextContent("Unsubscribe");
      expect(unsubItem?.querySelector('[data-slot="bell-toggle-icon"]')).toHaveAttribute("data-active", "true");
      expect(unsubItem?.querySelector(".icon-bell-off")).toBeNull();
      unmount();

      // Switch to an unpinned project context to verify context-commands pin icon too.
      act(() => {
        for (const token of registered.splice(0)) useCommandBarContextStore.getState().unregister(token);
      });
      registerContext({
        kind: "project",
        project: { id: "proj-1", title: "Shared project", archived_at: null },
      } as CommandBarContext);
      renderSearch();
      await user.type(input(), ">");
      const projectPinItem = document.querySelector('[data-value="command:context-project:project-pin"]');
      expect(projectPinItem).toHaveTextContent("Pin to sidebar");
      expect(projectPinItem?.querySelector('[data-slot="pin-toggle-icon"]')).toHaveAttribute("data-pinned", "false");
    });

    it("offers a guest no Assign action on a person's best match (MUL-9883)", async () => {
      seed(memberListOptions("ws-test"), [
        { ...makeMember(ME, "Me Myself", "me@example.com"), role: "guest" },
        makeMember("user-1", "Alice Zhang", "alice@example.com"),
      ]);
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), "alice");

      await waitFor(() => expect(renderedValues()[0]).toBe("best:member:user-1"));
      expect(renderedValues()).not.toContain("best-action:assign");
    });

    it("filters the Snooze subpage by tomorrow/morning keywords including legacy '1 day'", async () => {
      vi.useFakeTimers({ toFake: ["Date"] });
      try {
        vi.setSystemTime(new Date(2026, 10, 16, 19, 15));
        const user = userEvent.setup();
        renderSearch();
        await user.type(input(), "snooze");
        await user.click(await rowText("Snooze"));

        expect(renderedValues()).toEqual([
          "snooze:hours_1",
          "snooze:hours_3",
          "snooze:tomorrow",
          "snooze:next_week",
          "snooze:next_month",
          "snooze:custom",
        ]);
        await user.type(screen.getByRole("combobox"), "1 day");
        expect(renderedValues()).toEqual(["snooze:typed", "snooze:tomorrow", "snooze:custom"]);
        await user.clear(screen.getByRole("combobox"));
        await user.type(screen.getByRole("combobox"), "in 5 weeks");
        expect(renderedValues()).toEqual(["snooze:typed", "snooze:custom"]);
        expect(screen.getByText("Snooze until Mon, Dec 21, 7:15 PM")).toBeInTheDocument();
        await user.clear(screen.getByRole("combobox"));
        await user.type(screen.getByRole("combobox"), "monday");
        expect(renderedValues()).toEqual(["snooze:typed", "snooze:custom"]);
        expect(screen.getByText("Snooze until Mon, Nov 23, 9:00 AM")).toBeInTheDocument();
        await user.clear(screen.getByRole("combobox"));
        await user.type(screen.getByRole("combobox"), "mond");
        expect(renderedValues()).toEqual(["snooze:custom"]);
        expect(screen.queryByRole("status")).not.toBeInTheDocument();
        await user.clear(screen.getByRole("combobox"));
        await user.type(screen.getByRole("combobox"), "60 周后");
        expect(renderedValues()).toEqual(["snooze:custom"]);
        expect(screen.getByRole("status")).toBeInTheDocument();
        // Enter on an invalid query must stay in the input (not auto-open Custom),
        // while ArrowDown + Enter still lets the user actively choose Custom.
        await user.keyboard("{Enter}");
        expect(mockOpenModal).not.toHaveBeenCalled();
        await user.keyboard("{ArrowDown}{Enter}");
        expect(mockOpenModal).toHaveBeenCalledWith("inbox-snooze", { onSnooze: expect.any(Function) });
      } finally {
        vi.useRealTimers();
      }
    });

    it("hides the parse error when a snooze control action like 'cancel' matches", async () => {
      queryData.set(JSON.stringify(snoozedInboxOptions("ws-test").queryKey), [
        {
          issue_id: issue.id,
          item_id: "inbox-1",
          snoozed_until: new Date(Date.now() + 24 * 60 * 60 * 1000).toISOString(),
          standalone: true,
        },
      ]);
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), "snooze");
      await user.click(await rowText("Snooze"));

      await user.type(screen.getByRole("combobox"), "cancel");
      expect(renderedValues()).toEqual(["snooze:cancel", "snooze:custom"]);
      expect(screen.queryByRole("status")).not.toBeInTheDocument();
    });

    it("parses natural language dates on the Due Date subpage and separates 'next week' from '7 days'", async () => {
      vi.useFakeTimers({ toFake: ["Date"] });
      try {
        vi.setSystemTime(new Date(2026, 11, 23, 10, 0)); // Wednesday Dec 23
        const user = userEvent.setup();
        renderSearch();
        await user.type(input(), "due date");
        await user.click(await rowText("Set due date..."));
        await user.type(screen.getByRole("combobox"), "friday");
        expect(renderedValues()).toEqual(["due:typed"]);
        expect(screen.getByText("2026-12-25")).toBeInTheDocument();

        await user.clear(screen.getByRole("combobox"));
        await user.type(screen.getByRole("combobox"), "next week");
        expect(renderedValues()).toEqual(["due:typed"]);
        expect(screen.getByText("2026-12-28")).toBeInTheDocument();

        await user.clear(screen.getByRole("combobox"));
        await user.type(screen.getByRole("combobox"), "7 days");
        expect(renderedValues()).toEqual(["due:typed"]);
        expect(screen.getByText("2026-12-30")).toBeInTheDocument();

        // Bare "12月" is an incomplete Chinese date prefix, NOT "+12 months" (2027-12-23).
        await user.clear(screen.getByRole("combobox"));
        await user.type(screen.getByRole("combobox"), "12月");
        expect(renderedValues()).toEqual([]);
        expect(screen.queryByText("2027-12-23")).not.toBeInTheDocument();
      } finally {
        vi.useRealTimers();
      }
    });

    it("hides issue commands once the page unregisters", () => {
      act(() => {
        for (const token of registered.splice(0)) useCommandBarContextStore.getState().unregister(token);
      });
      renderSearch();

      expect(renderedValues()).not.toContain("command:context-issue:issue-status");
    });
  });

  describe("selected issues", () => {
    const issues = [
      makeIssue({ id: "issue-a", identifier: "MUL-1", status: "todo" }),
      makeIssue({ id: "issue-b", identifier: "MUL-2", status: "in_progress" }),
      makeIssue({ id: "issue-c", identifier: "MUL-3", status: "todo" }),
    ];

    beforeEach(() => {
      registerContext({ kind: "issues", issues, clearSelection: vi.fn() });
    });

    it("applies a priority to every selected issue in one batch write", async () => {
      const user = userEvent.setup();
      api("batchUpdateIssues").mockResolvedValue({ updated: 3 });
      renderSearch();

      expect(renderedHeadings()[0]).toBe("3 selected issues");
      await user.click(await rowText("Set priority..."));
      expect(screen.getByRole("navigation", { name: "Current menu" })).toHaveTextContent(
        "3 selected issuesSet priority",
      );
      await user.click(screen.getByText("Urgent"));

      await waitFor(() =>
        expect(api("batchUpdateIssues")).toHaveBeenCalledWith(["issue-a", "issue-b", "issue-c"], { priority: "urgent" }),
      );
      expect(api("updateIssue")).not.toHaveBeenCalled();
    });

    it("assigns the selection to Wei when pinyin also matches the unassigned option", async () => {
      const user = userEvent.setup();
      seed(memberListOptions("ws-test"), [
        makeMember(ME, "Me Myself", "me@example.com"),
        makeMember("user-wei", "Wei", "wei@example.com"),
      ]);
      api("batchUpdateIssues").mockResolvedValue({ updated: issues.length });
      renderWithI18n(<SearchCommand />, { locale: "zh-Hans" });

      await user.click(await rowText(zhHansSearch.issue.assign_to));
      await user.type(screen.getByRole("combobox"), "wei");
      expect(renderedValues()).toEqual(["assignee:none", "assignee:member:user-wei"]);
      await user.keyboard("{Enter}");

      await waitFor(() =>
        expect(api("batchUpdateIssues")).toHaveBeenCalledWith(["issue-a", "issue-b", "issue-c"], {
          assignee_type: "member",
          assignee_id: "user-wei",
        }),
      );
    });

    it("previews the run fan-out before assigning the selection to an agent", async () => {
      const user = userEvent.setup();
      seed(agentListOptions("ws-test"), [makeAgent("agent-lambda", "Lambda")]);
      renderSearch();
      await user.click(await rowText("Assign to..."));
      await user.click(await screen.findByText((_, el) => el?.textContent === "Lambda" && el?.tagName === "SPAN"));

      expect(mockOpenModal).toHaveBeenCalledWith("issue-run-confirm", {
        issueIds: ["issue-a", "issue-b", "issue-c"],
        mode: "assign",
        assigneeType: "agent",
        assigneeId: "agent-lambda",
      });
      expect(api("batchUpdateIssues")).not.toHaveBeenCalled();
    });

    it("offers a guest no batch commands (MUL-9883)", async () => {
      seed(memberListOptions("ws-test"), [{ ...makeMember(ME, "Me Myself", "me@example.com"), role: "guest" }]);
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), ">");

      expect(renderedValues().some((v) => v.startsWith("command:context-issues:"))).toBe(false);
      expect(renderedHeadings()).not.toContain("3 selected issues");
    });
  });

  describe("issue shortcuts", () => {
    const issue = makeIssue({ id: "issue-1", identifier: "MUL-42", title: "Safari login loop", status: "todo" });
    const press = (key: string, init: KeyboardEventInit = {}, target: EventTarget = document.body) => {
      const event = new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true, ...init });
      act(() => void target.dispatchEvent(event));
      return event;
    };
    beforeEach(() => {
      act(() => useSearchStore.setState({ open: false }));
      seed(issueDetailOptions("ws-test", "issue-1"), issue);
    });

    it.each([
      ["s", false, "Change status"],
      ["a", false, "Assign to"],
      ["p", false, "Set priority"],
      ["l", false, "Add label"],
      ["D", true, "Set due date"],
      ["P", true, "Move to project"],
    ])("'%s' (shift: %s) opens %s on the open issue", async (key, shiftKey, page) => {
      registerContext({ kind: "issue", issue });
      renderSearch();

      expect(press(key, { shiftKey }).defaultPrevented).toBe(true);
      expect(useSearchStore.getState().open).toBe(true);
      expect(await screen.findByRole("navigation", { name: "Current menu" })).toHaveTextContent(`MUL-42${page}`);
    });

    it("moves the issue to the matching project when pinyin also matches the no-project option", async () => {
      const user = userEvent.setup();
      registerContext({ kind: "issue", issue });
      seed(projectListOptions("ws-test"), { projects: [{ id: "proj-1", title: "物流" }] });
      renderWithI18n(<SearchCommand />, { locale: "zh-Hans" });
      press("P", { shiftKey: true });

      await user.type(await screen.findByRole("combobox"), "wu");
      expect(renderedValues()).toEqual(["project:none", "project:proj-1"]);
      await user.keyboard("{Enter}");

      await waitFor(() => expect(api("updateIssue")).toHaveBeenCalledWith("issue-1", { project_id: "proj-1" }));
    });

    it.each([
      ["a", "unassigned", "assignee:none", { assignee_type: null, assignee_id: null }],
      ["P", "no project", "project:none", { project_id: null }],
    ] as const)("requires an explicit choice to clear after searching via %s", async (key, query, value, patch) => {
      const user = userEvent.setup();
      registerContext({ kind: "issue", issue });
      renderSearch();
      press(key, { shiftKey: key === "P" });

      const field = await screen.findByRole("combobox");
      expect(selectedValue()).toBe(value);
      await user.type(field, query);
      expect(renderedValues()).toEqual([value]);
      expect(selectedValue()).toBeNull();
      await user.keyboard("{Enter}");
      expect(useSearchStore.getState().open).toBe(true);
      expect(api("updateIssue")).not.toHaveBeenCalled();

      await user.keyboard("{ArrowDown}{Enter}");
      await waitFor(() => expect(api("updateIssue")).toHaveBeenCalledWith("issue-1", patch));
    });

    it("goes back to the palette root on Backspace", async () => {
      const user = userEvent.setup();
      registerContext({ kind: "issue", issue });
      renderSearch();
      press("s");

      await screen.findByRole("navigation", { name: "Current menu" });
      await user.keyboard("{Backspace}");
      expect(await screen.findByPlaceholderText(PLACEHOLDER)).toBeInTheDocument();
      expect(renderedValues()).toContain("command:context-issue:issue-status");
    });

    it("acts on a list selection over the issue behind it", async () => {
      registerContext({ kind: "issue", issue });
      const selection = [makeIssue({ id: "issue-a", identifier: "MUL-1" }), makeIssue({ id: "issue-b", identifier: "MUL-2" })];
      registerContext({ kind: "issues", issues: selection, clearSelection: vi.fn() });
      renderSearch();
      press("p");

      expect(await screen.findByRole("navigation", { name: "Current menu" })).toHaveTextContent(
        "2 selected issuesSet priority",
      );
    });

    it("leaves the key alone with no issue in front of the user", () => {
      renderSearch();
      expect(press("s").defaultPrevented).toBe(false);
      expect(useSearchStore.getState().open).toBe(false);
    });

    it("leaves a key typed into a field, or one a page already handled", () => {
      registerContext({ kind: "issue", issue });
      renderSearch();
      const field = document.createElement("input");
      document.body.append(field);

      expect(press("s", {}, field).defaultPrevented).toBe(false);
      const handled = new KeyboardEvent("keydown", { key: "s", bubbles: true, cancelable: true });
      handled.preventDefault();
      act(() => void document.body.dispatchEvent(handled));
      expect(useSearchStore.getState().open).toBe(false);
      field.remove();
    });

    it("leaves every field verb to a guest", () => {
      seed(memberListOptions("ws-test"), [{ ...makeMember(ME, "Me Myself", "me@example.com"), role: "guest" }]);
      registerContext({ kind: "issue", issue });
      renderSearch();

      for (const key of ["s", "a", "p", "l", "q"]) expect(press(key).defaultPrevented).toBe(false);
      expect(useSearchStore.getState().open).toBe(false);
    });

    it("waits for the viewer's role before claiming a field verb or reading quick actions", () => {
      queryData.delete(JSON.stringify(memberListOptions("ws-test").queryKey));
      registerContext({ kind: "issue", issue });
      renderSearch();

      for (const key of ["s", "a", "q"]) expect(press(key).defaultPrevented).toBe(false);
      expect(useSearchStore.getState().open).toBe(false);
      expect(requestedKeys).not.toContain(JSON.stringify(quickActionListOptions("ws-test").queryKey));
    });

    it("reads quick actions only with a single issue in front of the user", () => {
      renderSearch();
      expect(requestedKeys).not.toContain(JSON.stringify(quickActionListOptions("ws-test").queryKey));
    });

    it("reads no quick actions for a guest", () => {
      seed(memberListOptions("ws-test"), [{ ...makeMember(ME, "Me Myself", "me@example.com"), role: "guest" }]);
      registerContext({ kind: "issue", issue });
      renderSearch();
      expect(requestedKeys).not.toContain(JSON.stringify(quickActionListOptions("ws-test").queryKey));
    });

    it("leaves 'q' alone when the workspace has no active quick action", () => {
      seed(quickActionListOptions("ws-test"), { quick_actions: [{ id: "qa-1", name: "Triage", status: "paused" }] });
      registerContext({ kind: "issue", issue });
      renderSearch();
      expect(press("q").defaultPrevented).toBe(false);
    });

    it("opens the quick actions on 'q'", async () => {
      seed(quickActionListOptions("ws-test"), {
        quick_actions: [{ id: "qa-1", name: "Triage", status: "active", target_name: "Lambda" }],
      });
      registerContext({ kind: "issue", issue });
      renderSearch();
      expect(press("q").defaultPrevented).toBe(true);
      expect(await screen.findByRole("navigation", { name: "Current menu" })).toHaveTextContent("MUL-42Run quick action");
    });

    it("focuses the open issue's composer on 'r', the newest one first", () => {
      registerContext({ kind: "issue", issue });
      renderSearch();
      expect(press("r").defaultPrevented).toBe(false);

      const page = vi.fn();
      const peek = vi.fn();
      const releasePage = registerComposerFocus("issue-1", page);
      const releasePeek = registerComposerFocus("issue-1", peek);
      expect(press("r").defaultPrevented).toBe(true);
      expect(peek).toHaveBeenCalledTimes(1);
      releasePeek();
      press("r");
      expect(page).toHaveBeenCalledTimes(1);
      releasePage();
      expect(useSearchStore.getState().open).toBe(false);
    });

    it("records a status picked for the Inbox's open issue as the bar does", async () => {
      const user = userEvent.setup();
      registerContext({ kind: "issue", issue });
      registerContext({
        kind: "inbox",
        item: { id: "inbox-1", issue_id: "issue-1" },
        archive: vi.fn(),
        markUnread: vi.fn(),
        markAllRead: vi.fn(),
      } as unknown as CommandBarContext);
      renderSearch();
      press("s");

      await user.click(await screen.findByText("In Progress"));
      await waitFor(() => expect(api("updateIssue")).toHaveBeenCalledWith("issue-1", { status: "in_progress" }));
      expect(takeInboxBarAction("issue-1")).toEqual({ type: "status", status: "in_progress" });
    });

    it("records nothing for an issue the Inbox is not showing", async () => {
      const user = userEvent.setup();
      registerContext({ kind: "issue", issue });
      renderSearch();
      press("s");

      await user.click(await screen.findByText("In Progress"));
      await waitFor(() => expect(api("updateIssue")).toHaveBeenCalled());
      expect(takeInboxBarAction("issue-1")).toBeNull();
    });

    it("shows each verb's keys on its command row", async () => {
      registerContext({ kind: "issue", issue });
      act(() => useSearchStore.setState({ open: true }));
      renderSearch();

      const row = (await rowText("Change status...")).closest('[cmdk-item=""]') as HTMLElement;
      expect(within(row).getByText("S")).toBeInTheDocument();
    });
  });

  describe("previewed issue inside a selection", () => {
    const issues = [
      makeIssue({ id: "issue-a", identifier: "MUL-1" }),
      makeIssue({ id: "issue-b", identifier: "MUL-2" }),
      makeIssue({ id: "issue-c", identifier: "MUL-3" }),
    ];

    beforeEach(() => {
      registerContext({ kind: "issues", issues, clearSelection: vi.fn() });
      // The preview opens after the selection, so its group renders first.
      registerContext({ kind: "issue", issue: issues[0]! });
    });

    it("runs the selection's command when its row is highlighted, not the issue's", async () => {
      api("batchUpdateIssues").mockResolvedValue({ updated: 3 });
      renderSearch();

      const values = renderedValues();
      expect(new Set(values).size).toBe(values.length);
      expect(renderedHeadings().slice(0, 2)).toEqual([
        expect.stringContaining("Current issue"),
        "3 selected issues",
      ]);

      const selectionRow = document.querySelector<HTMLElement>(
        '[cmdk-item=""][data-value="command:context-issues:issue-priority"]',
      )!;
      fireEvent.pointerMove(selectionRow);
      expect(selectedValue()).toBe("command:context-issues:issue-priority");
      fireEvent.keyDown(input(), { key: "Enter" });

      expect(screen.getByRole("navigation", { name: "Current menu" })).toHaveTextContent(
        "3 selected issuesSet priority",
      );
      fireEvent.click(screen.getByText("Urgent"));
      await waitFor(() =>
        expect(api("batchUpdateIssues")).toHaveBeenCalledWith(["issue-a", "issue-b", "issue-c"], { priority: "urgent" }),
      );
      expect(api("updateIssue")).not.toHaveBeenCalled();
    });
  });

  describe("hand to agent", () => {
    const prompt = "fix the Safari login callback 500";
    const handRow = () =>
      document.querySelector<HTMLElement>('[cmdk-item=""][data-value="hand-to-agent"]');

    it("ends the results with a fixed row and leaves Enter on the top result", async () => {
      const user = userEvent.setup();
      api("searchIssues").mockResolvedValue({
        issues: [{ ...makeIssue({ id: "issue-812", identifier: "MUL-812", title: prompt }), match_source: "title" }],
        total: 1,
      });
      renderSearch();
      await user.type(input(), prompt);

      await waitFor(() => expect(selectedValue()).toBe("issue-812"), { timeout: 2000 });
      expect(renderedValues().at(-1)).toBe("hand-to-agent");
      expect(handRow()).toHaveTextContent(`Hand to agent: “${prompt}”`);
      fireEvent.keyDown(input(), { key: "Enter" });

      expect(mockPush).toHaveBeenCalledWith("/ws-test/issues/MUL-812");
      expect(mockOpenModal).not.toHaveBeenCalled();
      expect(api("quickCreateIssue")).not.toHaveBeenCalled();
    });

    it("opens quick create prefilled with the input, project and open issue", async () => {
      const user = userEvent.setup();
      const parent = makeIssue({ id: "issue-9", identifier: "MUL-9", project_id: "proj-1" });
      registerContext({ kind: "issue", issue: parent });
      renderSearch();
      await user.type(input(), "让 Lambda 写一下发布说明");

      await waitFor(() => expect(handRow()).not.toHaveAttribute("data-disabled", "true"), { timeout: 2000 });
      fireEvent.click(handRow()!);

      expect(mockOpenModal).toHaveBeenCalledWith("create-issue", {
        prompt: "让 Lambda 写一下发布说明",
        project_id: "proj-1",
        parent_issue_id: "issue-9",
        parent_issue_identifier: "MUL-9",
        isolated_draft: true,
      });
      expect(useSearchStore.getState().open).toBe(false);
      expect(api("quickCreateIssue")).not.toHaveBeenCalled();
    });

    it("is what Enter opens when nothing matches", async () => {
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), prompt);

      await waitFor(() => expect(selectedValue()).toBe("hand-to-agent"), { timeout: 2000 });
      expect(screen.getByText("No results found.")).toBeInTheDocument();
      fireEvent.keyDown(input(), { key: "Enter" });

      expect(mockOpenModal).toHaveBeenCalledWith("create-issue", { prompt, isolated_draft: true });
      expect(api("quickCreateIssue")).not.toHaveBeenCalled();
    });

    it("is not offered in a scoped search", async () => {
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), ">theme");

      await waitFor(() => expect(renderedValues()).toContain("command:theme"));
      expect(handRow()).toBeNull();
    });
  });

  describe("a search that could not cover everything", () => {
    const issue = () => ({
      ...makeIssue({ id: "issue-812", identifier: "MUL-812", title: "Login callback fails" }),
      match_source: "title",
    });
    const incomplete = "Comments weren't fully searched, so some issues may be missing.";
    const retryRow = () => document.querySelector<HTMLElement>('[cmdk-item=""][data-value="retry-search"]');

    it("says comments were not fully searched above the matches it found", async () => {
      const user = userEvent.setup();
      api("searchIssues").mockResolvedValue({ issues: [issue()], comments_incomplete: true });
      renderSearch();
      await user.type(input(), "login");

      await waitFor(() => expect(screen.getByText(incomplete)).toBeInTheDocument(), { timeout: 2000 });
      expect(renderedValues()).toContain("issue-812");
      await waitFor(() => expect(selectedValue()).toBe("issue-812"));
    });

    it("does not claim there are no results when only comments are left", async () => {
      const user = userEvent.setup();
      api("searchIssues").mockResolvedValue({ issues: [], comments_incomplete: true });
      renderSearch();
      await user.type(input(), "login");

      await waitFor(
        () =>
          expect(
            screen.getByText("No matches in titles or descriptions. Comments weren't fully searched."),
          ).toBeInTheDocument(),
        { timeout: 2000 },
      );
      expect(screen.queryByText("No results found.")).toBeNull();
    });

    it("reports a failure instead of no results, and retries it", async () => {
      const user = userEvent.setup();
      api("searchIssues").mockRejectedValueOnce(new Error("503"));
      renderSearch();
      await user.type(input(), "login");

      await waitFor(() => expect(screen.getByText("The search didn't finish.")).toBeInTheDocument(), {
        timeout: 2000,
      });
      expect(screen.queryByText("No results found.")).toBeNull();
      expect(selectedValue()).not.toBe("retry-search");

      api("searchIssues").mockResolvedValue({ issues: [issue()] });
      fireEvent.click(retryRow()!);
      await waitFor(() => expect(renderedValues()).toContain("issue-812"), { timeout: 2000 });
      expect(screen.queryByText("The search didn't finish.")).toBeNull();
      expect(retryRow()).toBeNull();
    });
  });

  // MUL-5824: the two searches are ranked independently server-side, so the
  // cancelled partition has to be cross-type and applied where results meet.
  describe("mixed issue/project cancelled demotion", () => {
    const fixtureProject = (over: Partial<Record<string, unknown>> & { id: string }) => ({
      workspace_id: "ws-test",
      title: "Untitled",
      description: null,
      icon: null,
      status: "in_progress",
      priority: "none",
      lead_type: null,
      lead_id: null,
      start_date: null,
      due_date: null,
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
      issue_count: 0,
      match_source: "title",
      ...over,
    });
    const fixtureIssue = (over: Partial<Issue> & { id: string }) => ({
      ...makeIssue(over),
      match_source: "title",
    });
    const resultValues = () =>
      renderedValues().filter((v) => v.startsWith("project:") || v.startsWith("issue-"));

    it("renders project status in the selected UI language", async () => {
      const user = userEvent.setup();
      api("searchProjects").mockResolvedValue({
        projects: [fixtureProject({ id: "proj-localized", title: "localized project" })],
        total: 1,
      });
      renderSearchInChinese();
      await user.type(input(), "localized");

      await waitFor(() => expect(screen.getByText("进行中")).toBeInTheDocument(), { timeout: 2000 });
      expect(screen.queryByText("In progress")).toBeNull();
    });

    it("keeps live rows of both types above every cancelled row", async () => {
      const user = userEvent.setup();
      api("searchIssues").mockResolvedValue({
        issues: [
          fixtureIssue({ id: "issue-dead", number: 11, identifier: "MUL-11", title: "search a", status: "cancelled" }),
          fixtureIssue({ id: "issue-live", number: 12, identifier: "MUL-12", title: "search b", status: "todo" }),
          fixtureIssue({ id: "issue-done", number: 13, identifier: "MUL-13", title: "search c", status: "done" }),
        ],
        total: 3,
      });
      api("searchProjects").mockResolvedValue({
        projects: [
          fixtureProject({ id: "proj-dead", title: "search p1", status: "cancelled" }),
          fixtureProject({ id: "proj-live", title: "search p2", status: "planned" }),
        ],
        total: 2,
      });
      renderSearch();
      await user.type(input(), "search");

      await waitFor(
        () =>
          expect(resultValues()).toEqual([
            "project:proj-live",
            "issue-live",
            "issue-done",
            "project:proj-dead",
            "issue-dead",
          ]),
        { timeout: 2000 },
      );
      expect(renderedHeadings().at(-1)).toBe("Cancelled");
    });

    it("exempts a cancelled issue the query targets by identifier", async () => {
      const user = userEvent.setup();
      api("searchIssues").mockResolvedValue({
        issues: [fixtureIssue({ id: "issue-hit", number: 7, identifier: "MUL-7", title: "Direct hit", status: "cancelled" })],
        total: 1,
      });
      renderSearch();
      await user.type(input(), "MUL-7");

      await waitFor(() => expect(resultValues()).toEqual(["issue-hit"]), { timeout: 2000 });
      expect(renderedHeadings()).not.toContain("Cancelled");
    });
  });

  // Rows from the previous query stay painted while the next request is in
  // flight, so they have to stop being reachable: cmdk re-selects the first
  // valid item on every input change.
  describe("stale results while the next query is in flight", () => {
    const alphaRowTitle = () =>
      screen.getByText((_, el) => el?.textContent === "Alpha result" && el?.tagName === "SPAN");

    const typeAlphaThenChange = async (user: ReturnType<typeof userEvent.setup>) => {
      api("searchIssues").mockImplementation(({ q }: { q: string }) =>
        q === "alpha"
          ? Promise.resolve({
              issues: [{ ...makeIssue({ id: "issue-alpha", identifier: "MUL-100", title: "Alpha result" }), match_source: "title" }],
              total: 1,
            })
          : new Promise(() => {}),
      );
      api("searchProjects").mockImplementation(({ q }: { q: string }) =>
        q === "alpha" ? Promise.resolve({ projects: [], total: 0 }) : new Promise(() => {}),
      );
      renderSearch();
      await user.type(input(), "alpha");
      await waitFor(() => expect(alphaRowTitle()).toBeInTheDocument(), { timeout: 2000 });
      await user.type(input(), "zzz");
    };

    it("does not open the previous query's result on Enter", async () => {
      const user = userEvent.setup();
      await typeAlphaThenChange(user);
      fireEvent.keyDown(input(), { key: "Enter" });

      expect(mockPush).not.toHaveBeenCalled();
      expect(mockOpenModal).not.toHaveBeenCalled();
      expect(useSearchStore.getState().open).toBe(true);
    });

    it("does not open the previous query's result on click", async () => {
      const user = userEvent.setup();
      await typeAlphaThenChange(user);
      fireEvent.click(alphaRowTitle());

      expect(mockPush).not.toHaveBeenCalled();
      expect(useSearchStore.getState().open).toBe(true);
    });
  });

  // MUL-10220: cmdk picks the first enabled row when the input changes, which
  // is often a local doc title hit while issue rows are still loading.
  describe("selection while results land", () => {
    const runbookIssue = {
      ...makeIssue({ id: "issue-runbook", identifier: "MUL-300", title: "Runbook checklist" }),
      match_source: "title",
    };
    let resolveIssues: (() => void) | null = null;

    const typeRunbook = async (user: ReturnType<typeof userEvent.setup>) => {
      seed(docTreeOptions("ws-test"), {
        folders: [],
        docs: [
          { id: "doc-release", title: "Release runbook", folderId: null },
          { id: "doc-oncall", title: "Oncall runbook", folderId: null },
        ],
      });
      api("searchIssues").mockImplementation(({ q }: { q: string }) =>
        q === "runbook"
          ? new Promise((resolve) => {
              resolveIssues = () => resolve({ issues: [runbookIssue], total: 1 });
            })
          : Promise.resolve({ issues: [], total: 0 }),
      );
      renderSearch();
      await user.type(input(), "runbook");
      await waitFor(() => expect(selectedValue()).toBe("doc:doc-release"));
    };

    const landIssues = async () => {
      await waitFor(() => expect(resolveIssues).not.toBeNull());
      await act(async () => resolveIssues!());
      await waitFor(() => expect(renderedValues()[0]).toBe("issue-runbook"));
    };

    beforeEach(() => {
      resolveIssues = null;
    });

    it("moves the selection to the top row when higher-ranked results arrive", async () => {
      const user = userEvent.setup();
      await typeRunbook(user);
      await landIssues();

      expect(selectedValue()).toBe("issue-runbook");
      fireEvent.keyDown(input(), { key: "n", ctrlKey: true });
      expect(selectedValue()).toBe("doc:doc-release");
      fireEvent.keyDown(input(), { key: "p", ctrlKey: true });
      expect(selectedValue()).toBe("issue-runbook");
    });

    it("keeps a row the user moved to while results land", async () => {
      const user = userEvent.setup();
      await typeRunbook(user);
      fireEvent.keyDown(input(), { key: "n", ctrlKey: true });
      expect(selectedValue()).toBe("doc:doc-oncall");
      await landIssues();

      expect(selectedValue()).toBe("doc:doc-oncall");
    });

    it("scrolls the list back to the top row it selects", async () => {
      const user = userEvent.setup();
      await typeRunbook(user);
      const list = document.querySelector<HTMLElement>("[cmdk-list]")!;
      list.scrollTop = 120;
      await landIssues();

      expect(selectedValue()).toBe("issue-runbook");
      expect(list.scrollTop).toBe(0);
    });

    it("ignores pointer moves over headings and disabled rows", async () => {
      const user = userEvent.setup();
      await typeRunbook(user);
      fireEvent.pointerMove(screen.getByText("Docs"));
      const handRow = document.querySelector<HTMLElement>('[cmdk-item=""][data-value="hand-to-agent"]')!;
      expect(handRow).toHaveAttribute("aria-disabled", "true");
      fireEvent.pointerMove(handRow);
      await landIssues();

      expect(selectedValue()).toBe("issue-runbook");
    });

    it("keeps a row the pointer moved to while results land", async () => {
      const user = userEvent.setup();
      await typeRunbook(user);
      fireEvent.pointerMove(document.querySelector('[cmdk-item=""][data-value="doc:doc-oncall"]')!);
      expect(selectedValue()).toBe("doc:doc-oncall");
      await landIssues();

      expect(selectedValue()).toBe("doc:doc-oncall");
    });
  });

  describe("fuzzy matching, frecency, layered Esc, focus restore, expanded Recent, prefetch & copy shortcuts", () => {
    it("matches fuzzy abbreviations ('chg st', 'criss') and highlights matched characters", async () => {
      const user = userEvent.setup();
      registerContext({
        kind: "issue",
        issue: makeIssue({ id: "issue-1", identifier: "MUL-42", title: "Login loop" }),
      });
      renderSearch();
      await user.type(input(), "chg st");

      const statusItem = await waitFor(() => {
        const el = document.querySelector<HTMLElement>(
          '[cmdk-item=""][data-value="command:context-issue:issue-status"]',
        );
        expect(el).not.toBeNull();
        return el!;
      });
      const marks = Array.from(statusItem.querySelectorAll("mark")).map((m) => m.textContent);
      expect(marks).toEqual(["Ch", "g", "st"]);

      await user.clear(input());
      await user.type(input(), "criss");
      await waitFor(() => expect(renderedValues()).toContain("command:new-issue"));
    });

    it("promotes frequently used commands via frecency within the same match tier", async () => {
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), "new");
      await rowText("New project");
      const before = renderedValues().filter((v) => v.startsWith("command:"));
      expect(before.indexOf("command:new-issue")).toBeLessThan(before.indexOf("command:new-project"));

      // Use New project twice, then reopen and search "new" again.
      act(() => {
        useCommandFrecencyStore.getState().recordUse("new-project");
        useCommandFrecencyStore.getState().recordUse("new-project");
      });
      const after = renderedValues().filter((v) => v.startsWith("command:"));
      expect(after.indexOf("command:new-project")).toBeLessThan(after.indexOf("command:new-issue"));
    });

    it("steps back layer by layer on Escape in a subpage: clear filter -> root -> close", async () => {
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), "theme");
      await user.click(await rowText("Change theme..."));

      const filterInput = screen.getByPlaceholderText("Filter...") as HTMLInputElement;
      await user.type(filterInput, "da");
      expect(filterInput.value).toBe("da");

      // 1st Escape clears the subpage filter without leaving the subpage.
      await user.keyboard("{Escape}");
      expect(filterInput.value).toBe("");
      expect(screen.getByRole("navigation", { name: "Current menu" })).toBeInTheDocument();
      expect(useSearchStore.getState().open).toBe(true);

      // 2nd Escape returns to the root list.
      await user.keyboard("{Escape}");
      expect(await screen.findByPlaceholderText(PLACEHOLDER)).toBeInTheDocument();
      expect(screen.queryByRole("navigation", { name: "Current menu" })).not.toBeInTheDocument();
      expect(useSearchStore.getState().open).toBe(true);

      // 3rd Escape closes the palette.
      await user.keyboard("{Escape}");
      await waitFor(() => expect(useSearchStore.getState().open).toBe(false));
    });

    it("closes directly on Escape when a sub-picker was launched by an issue shortcut, while still clearing filter first and preserving Backspace to root", async () => {
      const user = userEvent.setup();
      registerContext({
        kind: "issue",
        issue: makeIssue({ id: "issue-esc", identifier: "MUL-77", title: "Shortcut triage" }),
      });
      act(() => useSearchStore.setState({ open: false }));
      renderSearch();

      // Direct shortcut launch ('s' -> Change status) closes on first Escape when filter is empty.
      await user.keyboard("s");
      expect(await screen.findByPlaceholderText("Filter...")).toBeInTheDocument();
      await user.keyboard("{Escape}");
      await waitFor(() => expect(useSearchStore.getState().open).toBe(false));

      // With filter text typed, 1st Escape clears filter and 2nd Escape closes directly (does not fall back to root).
      await user.keyboard("s");
      const filterInput = (await screen.findByPlaceholderText("Filter...")) as HTMLInputElement;
      await user.type(filterInput, "prog");
      expect(filterInput.value).toBe("prog");

      await user.keyboard("{Escape}");
      expect(filterInput.value).toBe("");
      expect(useSearchStore.getState().open).toBe(true);

      await user.keyboard("{Escape}");
      await waitFor(() => expect(useSearchStore.getState().open).toBe(false));

      // Pressing Backspace on empty filter still steps back to root; subsequent subpage drill-down pops back to root on Escape.
      await user.keyboard("s");
      await screen.findByPlaceholderText("Filter...");
      await user.keyboard("{Backspace}");
      expect(await screen.findByPlaceholderText(PLACEHOLDER)).toBeInTheDocument();
      await user.type(input(), "theme");
      await user.click(await rowText("Change theme..."));
      await screen.findByPlaceholderText("Filter...");
      await user.keyboard("{Escape}");
      expect(await screen.findByPlaceholderText(PLACEHOLDER)).toBeInTheDocument();
      expect(useSearchStore.getState().open).toBe(true);
    });

    it("restores focus to the previously focused trigger when dismissed without navigation", async () => {
      act(() => useSearchStore.setState({ open: false }));
      const user = userEvent.setup();
      render(
        <I18nWrapper>
          <button type="button" onClick={() => useSearchStore.getState().setOpen(true)}>
            Trigger palette
          </button>
          <SearchCommand />
        </I18nWrapper>,
      );

      const trigger = screen.getByRole("button", { name: "Trigger palette" });
      trigger.focus();
      await user.click(trigger);
      await waitFor(() => expect(screen.getByPlaceholderText(PLACEHOLDER)).toBeInTheDocument());

      await user.keyboard("{Escape}");
      await waitFor(() => expect(useSearchStore.getState().open).toBe(false));
      await waitFor(() => expect(document.activeElement).toBe(trigger));
    });

    it("includes recent docs, active chats, and saved views in the empty state", () => {
      seed(docTreeOptions("ws-test"), {
        folders: [],
        docs: [{ id: "doc-1", title: "Architecture RFC", folderId: null }],
      });
      seed(chatSessionsOptions("ws-test"), [
        { id: "chat-1", workspace_id: "ws-test", title: "Release triage", status: "active" },
        { id: "chat-archived", workspace_id: "ws-test", title: "Old chat", status: "archived" },
      ]);
      seed(issueViewEverywhereOptions("ws-test"), [
        {
          id: "view-1",
          workspace_id: "ws-test",
          owner_id: ME,
          name: "Urgent bugs",
          scope_type: "workspace",
          scope_id: null,
          visibility: "private",
          query: {},
          display: {},
        },
      ]);
      act(() => {
        const { recordVisit } = useRecentVisitsStore.getState();
        recordVisit("ws-test", { type: "doc", id: "doc-1" });
        recordVisit("ws-test", { type: "chat", id: "chat-1" });
        recordVisit("ws-test", { type: "chat", id: "chat-archived" });
        recordVisit("ws-test", { type: "view", id: "view-1" });
      });

      renderSearch();
      expect(screen.getByText("Architecture RFC")).toBeInTheDocument();
      expect(screen.getByText("Release triage")).toBeInTheDocument();
      expect(screen.getByText("Urgent bugs")).toBeInTheDocument();
      expect(screen.queryByText("Old chat")).not.toBeInTheDocument();

      fireEvent.click(screen.getByText("Urgent bugs"));
      expect(mockPush).toHaveBeenCalledWith("/ws-test/issues?view=view-1");
      expect(useActiveIssueViewStore.getState().active).toEqual({ "ws-test:workspace": "view-1" });
    });

    it("debounces prefetch for the highlighted doc and issue rows in ⌘K", async () => {
      seed(docTreeOptions("ws-test"), {
        folders: [],
        docs: [
          { id: "doc-a", title: "Runbook alpha", folderId: null },
          { id: "doc-b", title: "Runbook beta", folderId: null },
        ],
      });
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), "runbook");
      await waitFor(() => expect(selectedValue()).toBe("doc:doc-a"));

      // Wait past the 80ms debounce for doc-a to prefetch.
      await waitFor(() =>
        expect(mockPrefetchQuery).toHaveBeenCalledWith(
          expect.objectContaining({ queryKey: docDetailOptions("ws-test", "doc-a").queryKey }),
        ),
      );
    });

    it("copies issue link on ⇧L and issue ID on ⌘./Ctrl+., including for guests", async () => {
      seed(memberListOptions("ws-test"), [{ ...makeMember(ME, "Me Myself", "me@example.com"), role: "guest" }]);
      const issue = makeIssue({ id: "issue-9", identifier: "MUL-99", title: "Copyable" });
      registerContext({ kind: "issue", issue });
      act(() => useSearchStore.setState({ open: false }));
      const writeSpy = vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue(undefined);
      renderSearch();

      try {
        const linkEvent = new KeyboardEvent("keydown", {
          key: "L",
          shiftKey: true,
          bubbles: true,
          cancelable: true,
        });
        act(() => void document.body.dispatchEvent(linkEvent));
        expect(linkEvent.defaultPrevented).toBe(true);
        await waitFor(() => expect(writeSpy).toHaveBeenCalledWith("https://app.multica//ws-test/issues/MUL-99"));

        configureShortcutPlatform("macos");
        const macIdEvent = new KeyboardEvent("keydown", {
          key: ".",
          metaKey: true,
          bubbles: true,
          cancelable: true,
        });
        act(() => void document.body.dispatchEvent(macIdEvent));
        expect(macIdEvent.defaultPrevented).toBe(true);
        await waitFor(() => expect(writeSpy).toHaveBeenCalledWith("MUL-99"));
        expect(mockToast.success).toHaveBeenCalledWith("Copied MUL-99");

        writeSpy.mockClear();
        configureShortcutPlatform("linux");
        const linuxIdEvent = new KeyboardEvent("keydown", {
          key: ".",
          ctrlKey: true,
          bubbles: true,
          cancelable: true,
        });
        act(() => void document.body.dispatchEvent(linuxIdEvent));
        expect(linuxIdEvent.defaultPrevented).toBe(true);
        await waitFor(() => expect(writeSpy).toHaveBeenCalledWith("MUL-99"));
      } finally {
        configureShortcutPlatform(null);
        writeSpy.mockRestore();
      }
    });

    it("ranks Docs ahead of Projects on tied scores and caps liveIssueScore to top 3 rows (MUL-11002)", async () => {
      const user = userEvent.setup();
      seed(docTreeOptions("ws-test"), {
        folders: [],
        docs: [
          {
            id: "doc-1",
            workspaceId: "ws-test",
            folderId: null,
            title: "Team alpha handbook",
            visibility: "workspace",
            ownerId: null,
            revision: 1,
            versionCount: 1,
            createdByType: "member",
            createdById: ME,
            updatedByType: "member",
            updatedById: ME,
            createdAt: "2026-12-01T00:00:00Z",
            updatedAt: "2026-12-10T00:00:00Z",
          },
        ],
      });
      api("searchProjects").mockResolvedValue({
        projects: [
          {
            id: "proj-1",
            workspace_id: "ws-test",
            title: "Team alpha project",
            description: null,
            icon: null,
            status: "planned",
            priority: "none",
            lead_type: null,
            lead_id: null,
            start_date: null,
            due_date: null,
            created_at: "2026-12-01T00:00:00Z",
            updated_at: "2026-12-10T00:00:00Z",
            issue_count: 0,
            done_count: 0,
            resource_count: 0,
            match_source: "title",
          },
        ],
      });
      // Top 3 issues only match in description (score 10), while row #4 has a
      // title prefix match (score 80). Scoring only the top 3 keeps Docs & Projects
      // ahead of Issues instead of letting a stray tail row hoist Issues.
      api("searchIssues").mockResolvedValue({
        issues: [
          { ...makeIssue({ id: "i-1", identifier: "MUL-1", title: "Unrelated one" }), match_source: "description" },
          { ...makeIssue({ id: "i-2", identifier: "MUL-2", title: "Unrelated two" }), match_source: "description" },
          { ...makeIssue({ id: "i-3", identifier: "MUL-3", title: "Unrelated three" }), match_source: "description" },
          { ...makeIssue({ id: "i-4", identifier: "MUL-4", title: "Alpha tail hit" }), match_source: "title" },
        ],
      });

      renderSearch();
      await user.type(input(), "alpha");

      await waitFor(() => {
        const values = renderedValues();
        expect(values).toContain("doc:doc-1");
        expect(values).toContain("project:proj-1");
        expect(values).toContain("i-1");
      });

      const values = renderedValues();
      expect(values.indexOf("doc:doc-1")).toBeLessThan(values.indexOf("project:proj-1"));
      expect(values.indexOf("project:proj-1")).toBeLessThan(values.indexOf("i-1"));
    });

    it("keeps recent-visit doc boost intra-group without outranking equal-tier pages or context commands", async () => {
      const user = userEvent.setup();
      seed(docTreeOptions("ws-test"), {
        folders: [],
        docs: [
          {
            id: "doc-unvisited",
            workspaceId: "ws-test",
            folderId: null,
            title: "Issues archive",
            visibility: "workspace",
            ownerId: null,
            revision: 1,
            versionCount: 1,
            createdByType: "member",
            createdById: ME,
            updatedByType: "member",
            updatedById: ME,
            createdAt: "2026-12-01T00:00:00Z",
            updatedAt: "2026-12-10T00:00:00Z",
          },
          {
            id: "doc-visited",
            workspaceId: "ws-test",
            folderId: null,
            title: "Issues triage",
            visibility: "workspace",
            ownerId: null,
            revision: 1,
            versionCount: 1,
            createdByType: "member",
            createdById: ME,
            updatedByType: "member",
            updatedById: ME,
            createdAt: "2026-12-01T00:00:00Z",
            updatedAt: "2026-12-09T00:00:00Z",
          },
        ],
      });
      useRecentVisitsStore.getState().recordVisit("ws-test", { type: "doc", id: "doc-visited" });

      renderSearch();
      // Both page:issues ("Issues") and doc:doc-visited ("Issues triage") are
      // prefix matches (score 80): the +8 recent-visit boost must stay intra-group
      // so the visited doc cannot leapfrog page:issues.
      await user.type(input(), "issue");

      await waitFor(() => {
        const values = renderedValues();
        expect(values).toContain("page:issues");
        expect(values).toContain("doc:doc-visited");
        expect(values).toContain("doc:doc-unvisited");
      });

      const values = renderedValues();
      // Visited doc moves ahead of unvisited doc within the Docs group...
      expect(values.indexOf("doc:doc-visited")).toBeLessThan(values.indexOf("doc:doc-unvisited"));
      // ...but does not leak +8 across groups to outrank the exact/prefix-matched Pages group.
      expect(values.indexOf("page:issues")).toBeLessThan(values.indexOf("doc:doc-visited"));
    });
  });

  describe("settings search", () => {
    it("finds settings anchors and navigates with ?tab=&section= instead of handing to agent", async () => {
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), "Git");

      const group = await screen.findByRole("group", { name: "Settings" });
      expect(within(group).getAllByText("Settings › Code").length).toBeGreaterThanOrEqual(2);
      expect(within(group).getByText("Settings › Profile")).toBeInTheDocument();
      expect(renderedValues()).toContain("setting:profile#git-identity");
      expect(renderedValues()).toContain("setting:code#github");
      expect(renderedValues()).toContain("setting:code#agent-git-identity");
      expect(selectedValue()).toBe("setting:profile#git-identity");

      // Zero extra requests: notification preferences stays enabled:false.
      expect(requestedKeys).not.toContain(
        JSON.stringify(notificationPreferenceOptions("ws-test").queryKey),
      );

      fireEvent.keyDown(input(), { key: "Enter" });
      expect(mockPush).toHaveBeenCalledWith("/ws-test/settings?tab=profile&section=git-identity");
      expect(mockOpenModal).not.toHaveBeenCalled();
    });

    it("finds settings tabs and description-only matches (API tokens, shortcuts, MCP, side preview)", async () => {
      const user = userEvent.setup();
      renderSearch();

      await user.type(input(), "API token");
      expect(renderedValues()).toContain("setting:access#tokens");
      fireEvent.keyDown(input(), { key: "Enter" });
      expect(mockPush).toHaveBeenCalledWith("/ws-test/settings?tab=access&section=tokens");

      act(() => useSearchStore.getState().setOpen(true));
      mockPush.mockClear();
      await user.clear(input());
      await user.type(input(), "side preview");
      const group = await screen.findByRole("group", { name: "Settings" });
      expect(within(group).getByText(/Side preview/i)).toBeInTheDocument();
      fireEvent.keyDown(input(), { key: "Enter" });
      expect(mockPush).toHaveBeenCalledWith("/ws-test/settings?tab=preferences&section=issue-opening");
    });

    it("caps settings hits to 5 rows and hides them on empty or scoped queries", async () => {
      const user = userEvent.setup();
      renderSearch();

      expect(renderedValues().some((v) => v.startsWith("setting:"))).toBe(false);

      await user.type(input(), "e");
      const settingValues = renderedValues().filter((v) => v.startsWith("setting:"));
      expect(settingValues.length).toBeGreaterThan(0);
      expect(settingValues.length).toBeLessThanOrEqual(5);

      await user.clear(input());
      await user.type(input(), ">git");
      expect(renderedValues().some((v) => v.startsWith("setting:"))).toBe(false);

      await user.clear(input());
      await user.type(input(), "#git");
      expect(renderedValues().some((v) => v.startsWith("setting:"))).toBe(false);

      await user.clear(input());
      await user.type(input(), "@git");
      expect(renderedValues().some((v) => v.startsWith("setting:"))).toBe(false);
    });

    it("keeps matching pages, commands, and title-matched issues ahead of Settings", async () => {
      const user = userEvent.setup();
      api("searchIssues").mockResolvedValue({
        issues: [
          {
            ...makeIssue({ id: "issue-git", identifier: "MUL-42", title: "Fix git push hook" }),
            match_source: "title",
          },
        ],
        total: 1,
      });
      renderSearch();

      // Title-matched issue (word-prefix 60) stays ahead of Settings (19).
      await user.type(input(), "git");
      await waitFor(() => expect(renderedValues()).toContain("issue-git"), { timeout: 2000 });
      const gitValues = renderedValues();
      expect(gitValues.indexOf("issue-git")).toBeLessThan(gitValues.indexOf("setting:code#github"));
      expect(selectedValue()).toBe("issue-git");

      // Command "Change theme..." (60) stays ahead of Settings "Theme" (19).
      await user.clear(input());
      await user.type(input(), "theme");
      const themeValues = renderedValues();
      expect(themeValues.indexOf("command:theme")).toBeLessThan(
        themeValues.indexOf("setting:appearance#theme"),
      );
      expect(selectedValue()).toBe("command:theme");
    });

    it("does not mis-navigate on immediate Enter for bare numbers or full identifiers before server results arrive, then lands on the issue once loaded", async () => {
      const user = userEvent.setup();
      let resolveSearch!: (value: { issues: unknown[]; total: number }) => void;
      api("searchIssues").mockImplementation(
        () =>
          new Promise((resolve) => {
            resolveSearch = resolve;
          }),
      );
      renderSearch();

      // Typing "12" or "123" and pressing Enter before the debounced server
      // search settles keeps the palette open instead of jumping to Auto-link PRs.
      await user.type(input(), "12");
      expect(renderedValues().some((v) => v.startsWith("setting:"))).toBe(false);
      fireEvent.keyDown(input(), { key: "Enter" });
      expect(mockPush).not.toHaveBeenCalled();
      expect(mockOpenModal).not.toHaveBeenCalled();
      expect(useSearchStore.getState().open).toBe(true);

      await user.type(input(), "3");
      expect(renderedValues().some((v) => v.startsWith("setting:"))).toBe(false);
      fireEvent.keyDown(input(), { key: "Enter" });
      expect(mockPush).not.toHaveBeenCalled();
      expect(useSearchStore.getState().open).toBe(true);

      await user.clear(input());
      await user.type(input(), "MUL-123");
      expect(renderedValues().some((v) => v.startsWith("setting:"))).toBe(false);
      fireEvent.keyDown(input(), { key: "Enter" });
      expect(mockPush).not.toHaveBeenCalled();
      expect(useSearchStore.getState().open).toBe(true);

      // Once the server returns MUL-123, Enter lands directly on the issue.
      await waitFor(() => expect(resolveSearch).toBeDefined(), { timeout: 2000 });
      act(() => {
        resolveSearch({
          issues: [
            {
              ...makeIssue({
                id: "issue-123",
                number: 123,
                identifier: "MUL-123",
                title: "Fix login redirect",
              }),
              match_source: "title",
            },
          ],
          total: 1,
        });
      });
      await waitFor(() => expect(selectedValue()).toBe("issue-123"));
      fireEvent.keyDown(input(), { key: "Enter" });
      expect(mockPush).toHaveBeenCalledWith("/ws-test/issues/MUL-123");

      // Normal settings queries still respond immediately before server results land.
      act(() => useSearchStore.getState().setOpen(true));
      mockPush.mockClear();
      api("searchIssues").mockImplementation(() => new Promise(() => {}));
      await user.clear(input());
      await user.type(input(), "side preview");
      expect(selectedValue()).toBe("setting:preferences#issue-opening");
      fireEvent.keyDown(input(), { key: "Enter" });
      expect(mockPush).toHaveBeenCalledWith("/ws-test/settings?tab=preferences&section=issue-opening");
    });

    it("preserves Enter targets for page keywords and command keywords", async () => {
      const user = userEvent.setup();
      renderSearch();

      // Page keyword "notifications" still opens Inbox on Enter ahead of Notifications settings.
      await user.type(input(), "notifications");
      expect(renderedValues()).toContain("setting:notifications");
      expect(selectedValue()).toBe("page:inbox");
      fireEvent.keyDown(input(), { key: "Enter" });
      expect(mockPush).toHaveBeenCalledWith("/ws-test/inbox");

      // Command keyword "mode" still opens Change theme submenu on Enter ahead of Appearance › Mode.
      act(() => useSearchStore.getState().setOpen(true));
      mockPush.mockClear();
      await user.clear(input());
      await user.type(input(), "mode");
      expect(renderedValues()).toContain("setting:appearance#mode");
      expect(selectedValue()).toBe("command:theme");
      fireEvent.keyDown(input(), { key: "Enter" });
      expect(screen.getByRole("navigation", { name: "Current menu" })).toHaveTextContent("Change theme");
      expect(mockPush).not.toHaveBeenCalled();
    });

    it("keeps server snippet-only issues ahead of description-only settings", async () => {
      const user = userEvent.setup();
      api("searchIssues").mockResolvedValue({
        issues: [
          {
            ...makeIssue({ id: "issue-desc-peek", number: 77, identifier: "MUL-77", title: "Layout polish" }),
            match_source: "description",
          },
        ],
        total: 1,
      });
      renderSearch();

      await user.type(input(), "side preview");
      await waitFor(() => expect(renderedValues()).toContain("issue-desc-peek"), { timeout: 2000 });
      expect(renderedValues()).toContain("setting:preferences#issue-opening");
      expect(selectedValue()).toBe("issue-desc-peek");
    });

    it("keeps a chat excerpt ahead of a description-only setting at the same score", async () => {
      api("searchChatSessions").mockResolvedValue({
        chats: [{ id: "layout", title: "Layout review", matched_snippet: "Use side preview" }],
      });
      renderSearch();
      fireEvent.change(input(), { target: { value: "side preview" } });
      await waitFor(() => expect(selectedValue()).toBe("chat:layout"));
      expect(renderedValues()).toContain("setting:preferences#issue-opening");
    });

    it("ranks title-matched Settings ahead of description-only server issue hits", async () => {
      const user = userEvent.setup();
      api("searchIssues").mockResolvedValue({
        issues: [
          {
            ...makeIssue({ id: "issue-desc", identifier: "MUL-99", title: "Unrelated ticket" }),
            match_source: "description",
          },
        ],
        total: 1,
      });
      renderSearch();

      await user.type(input(), "MCP");
      await waitFor(() => expect(renderedValues()).toContain("issue-desc"), { timeout: 2000 });
      const values = renderedValues();
      expect(values.indexOf("setting:mcp")).toBeLessThan(values.indexOf("issue-desc"));
      expect(selectedValue()).toBe("setting:mcp");
    });

    it("filters unreachable deployment and role-gated settings while keeping visible read-only items", async () => {
      const user = userEvent.setup();
      // Default test role is "member" and vcsIntegrationAvailable is false.
      const memberView = renderSearch();
      await user.type(input(), "Git");
      expect(renderedValues()).not.toContain("setting:code#vcs");
      expect(renderedValues()).toContain("setting:code#github");

      await user.clear(input());
      await user.type(input(), "Delete workspace");
      expect(renderedValues()).not.toContain("setting:workspace#delete");

      await user.clear(input());
      await user.type(input(), "Private projects");
      expect(renderedValues()).not.toContain("setting:workspace#private-projects");

      await user.clear(input());
      await user.type(input(), "Share links");
      expect(renderedValues()).not.toContain("setting:members#links");

      // Visible read-only workspace items stay searchable for plain members.
      await user.clear(input());
      await user.type(input(), "Pending invitations");
      expect(renderedValues()).toContain("setting:members#invitations");

      await user.clear(input());
      await user.type(input(), "Leave workspace");
      expect(renderedValues()).toContain("setting:workspace#leave");

      // Enabling self-hosted Git surfaces the vcs entry and deep-links to ?section=vcs.
      act(() => {
        configStore.getState().setAuthConfig({ allowSignup: true, vcsIntegrationAvailable: true });
      });
      await user.clear(input());
      await user.type(input(), "Self-hosted Git");
      expect(selectedValue()).toBe("setting:code#vcs");
      fireEvent.keyDown(input(), { key: "Enter" });
      expect(mockPush).toHaveBeenCalledWith("/ws-test/settings?tab=code&section=vcs");
      memberView.unmount();

      // Admins see Share links but not owner-only Delete workspace / Private projects.
      seed(memberListOptions("ws-test"), [
        { ...makeMember(ME, "Me Myself", "me@example.com"), role: "admin" },
      ]);
      act(() => useSearchStore.getState().setOpen(true));
      const adminView = renderSearch();
      await user.type(input(), "Share links");
      expect(renderedValues()).toContain("setting:members#links");
      await user.clear(input());
      await user.type(input(), "Delete workspace");
      expect(renderedValues()).not.toContain("setting:workspace#delete");
      adminView.unmount();

      // Owners see Delete workspace and Private projects too.
      seed(memberListOptions("ws-test"), [
        { ...makeMember(ME, "Me Myself", "me@example.com"), role: "owner" },
      ]);
      act(() => useSearchStore.getState().setOpen(true));
      renderSearch();
      await user.type(input(), "Delete workspace");
      expect(renderedValues()).toContain("setting:workspace#delete");
      await user.clear(input());
      await user.type(input(), "Private projects");
      expect(renderedValues()).toContain("setting:workspace#private-projects");
    });

    it("deep-links channel results via ?tab=channels&section=<channel>", async () => {
      const user = userEvent.setup();
      renderSearch();
      await user.type(input(), "Slack");
      expect(selectedValue()).toBe("setting:channels#slack");
      fireEvent.keyDown(input(), { key: "Enter" });
      expect(mockPush).toHaveBeenCalledWith("/ws-test/settings?tab=channels&section=slack");
    });

    it("gates voice-input sub-items on the voice-input toggle while keeping tab, toggle, and available history", async () => {
      const user = userEvent.setup();
      (window as unknown as { desktopAPI: Record<string, unknown> }).desktopAPI = {
        pickDirectory: vi.fn(),
        voice: {
          listModels: vi.fn(),
          onModelsChanged: vi.fn(),
          transcribe: vi.fn(),
          history: { list: vi.fn() },
        },
      };
      renderSearch();

      // Voice input defaults to off: sub-items stay hidden, while the tab, toggle, and history remain searchable.
      for (const hiddenQuery of ["Speech model", "Test microphone", "Vocabulary"]) {
        await user.clear(input());
        await user.type(input(), hiddenQuery);
        expect(renderedValues().some((v) => v.startsWith("setting:voice-input#"))).toBe(false);
      }

      await user.clear(input());
      await user.type(input(), "Voice input");
      expect(renderedValues()).toContain("setting:voice-input");
      expect(renderedValues()).toContain("setting:voice-input#voice-enabled");

      await user.clear(input());
      await user.type(input(), "History");
      expect(renderedValues()).toContain("setting:voice-input#voice-history");

      // Turning voice input on exposes the 8 sub-items and deep-links to their anchors.
      act(() => useVoiceSettingsStore.getState().update({ enabled: true }));
      await user.clear(input());
      await user.type(input(), "Speech model");
      expect(selectedValue()).toBe("setting:voice-input#voice-model");
      fireEvent.keyDown(input(), { key: "Enter" });
      expect(mockPush).toHaveBeenCalledWith("/ws-test/settings?tab=voice-input&section=voice-model");
    });

    it("respects guest permissions and feature flags", async () => {
      const user = userEvent.setup();
      // Feature-flagged tabs stay hidden until enabled.
      const memberView = renderSearch();
      await user.type(input(), "Plugins");
      expect(renderedValues()).not.toContain("setting:plugins");

      act(() => {
        configStore.getState().setFeatureFlags({
          [PLUGINS_V1_FLAG]: true,
          [BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG]: true,
        });
      });
      await waitFor(() => expect(renderedValues()).toContain("setting:plugins"));

      await user.clear(input());
      await user.type(input(), "Billing");
      expect(renderedValues()).toContain("setting:billing");
      memberView.unmount();

      // Guests see personal settings (including API tokens) but never workspace
      // settings or workspace-scoped MCP/logs entries.
      seed(memberListOptions("ws-test"), [
        { ...makeMember(ME, "Me Myself", "me@example.com"), role: "guest" },
      ]);
      renderSearch();
      await user.type(input(), "Git");
      expect(renderedValues()).toContain("setting:profile#git-identity");
      expect(renderedValues()).not.toContain("setting:code#github");
      await user.clear(input());
      await user.type(input(), "External clients");
      expect(renderedValues()).not.toContain("setting:access#mcp");
      await user.clear(input());
      await user.type(input(), "Logs");
      expect(renderedValues()).not.toContain("setting:access#logs");
      await user.clear(input());
      await user.type(input(), "API token");
      expect(renderedValues()).toContain("setting:access#tokens");
    });

    it("includes desktop device tabs only inside the desktop shell", async () => {
      const user = userEvent.setup();
      const webView = renderSearch();
      await user.type(input(), "Daemon");
      expect(renderedValues()).not.toContain("setting:daemon");
      webView.unmount();

      (window as unknown as { desktopAPI: { pickDirectory: () => void } }).desktopAPI = {
        pickDirectory: vi.fn(),
      };
      renderSearch();
      await user.type(input(), "Daemon");
      expect(renderedValues()).toContain("setting:daemon");
      const group = await screen.findByRole("group", { name: "Settings" });
      expect(within(group).getByText("Settings › This device")).toBeInTheDocument();
      fireEvent.keyDown(input(), { key: "Enter" });
      expect(mockPush).toHaveBeenCalledWith("/ws-test/settings?tab=daemon");
    });

    it("supports Chinese labels, breadcrumbs, and pinyin queries", async () => {
      const user = userEvent.setup();
      const zhWrapper = ({ children }: { children: ReactNode }) => (
        <I18nProvider locale="zh-Hans" resources={getTestResources("zh-Hans")}>
          {children}
        </I18nProvider>
      );
      render(<SearchCommand />, { wrapper: zhWrapper });
      const zhInput = screen.getByPlaceholderText(zhHansSearch.placeholder);

      await user.type(zhInput, "Git");
      const group = await screen.findByRole("group", { name: "设置" });
      expect(within(group).getByText("设置 › 个人资料")).toBeInTheDocument();
      expect(within(group).getAllByText("设置 › 代码托管").length).toBeGreaterThanOrEqual(2);

      // Searching "通知" keeps Inbox page as Enter target ahead of Notifications settings.
      await user.clear(zhInput);
      await user.type(zhInput, "通知");
      expect(renderedValues()).toContain("setting:notifications");
      expect(selectedValue()).toBe("page:inbox");

      await user.clear(zhInput);
      await user.type(zhInput, "kuaijiejian");
      expect(renderedValues()).toContain("setting:shortcuts");

      // English keywords also find localized settings entries and direct sub-views in non-English locales.
      await user.clear(zhInput);
      await user.type(zhInput, "shortcut");
      expect(renderedValues()).toContain("setting:shortcuts");

      for (const [queryText, expectedValue] of [
        ["Issue labels", "setting:taxonomy#issue"],
        ["Skill labels", "setting:taxonomy#skill"],
        ["properties", "setting:taxonomy#properties"],
        ["External clients", "setting:access#mcp"],
        ["Logs", "setting:access#logs"],
      ] as const) {
        await user.clear(zhInput);
        await user.type(zhInput, queryText);
        expect(selectedValue(), `query="${queryText}"`).toBe(expectedValue);
      }
    });
  });
});
