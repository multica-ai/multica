import { act, cloneElement, type ReactElement, type ReactNode } from "react";
import { fireEvent, render as rtlRender, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setApiInstance, type ApiClient } from "@multica/core/api";
import { configStore, DEFAULT_PUBLIC_LINKS } from "@multica/core/config";
import { githubStarsOptions } from "@multica/core/github/stars";
import {
  markStarPromptStarred,
  useGithubStarLocalStore,
} from "@multica/core/star-prompt";
import enLayout from "../locales/en/layout.json";
import { isDesktopShell } from "../platform/local-directory";
import { checkDirectGithubStar } from "../platform/github-star";
import { HelpLauncher } from "./help-launcher";

const openExternalMock = vi.hoisted(() => vi.fn());
const authStore = vi.hoisted(() => {
  // eslint-disable-next-line @typescript-eslint/no-require-imports
  const { create } = require("zustand") as typeof import("zustand");
  return create<{ user: { id: string; star_prompt_starred_at: string | null } | null }>(() => ({
    user: { id: "u1", star_prompt_starred_at: null },
  }));
});

vi.mock("@multica/core/auth", () => ({
  useAuthStore: authStore,
}));

// The download entry is gated on the desktop-shell probe, which reads a
// preload-injected bridge that jsdom never has. Mock it so both platforms are
// reachable from the same suite.
vi.mock("../platform/local-directory", () => ({
  isDesktopShell: vi.fn(() => false),
}));

vi.mock("../platform/open-external", () => ({
  openExternal: openExternalMock,
}));

vi.mock("@multica/core/star-prompt", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/star-prompt")>(
    "@multica/core/star-prompt",
  );
  return {
    ...actual,
    markStarPromptStarred: vi.fn(() => Promise.resolve()),
  };
});

// The What's new entry is covered with the real menu in whats-new-menu-panel.test.tsx.
vi.mock("../whats-new/whats-new-menu-panel", () => ({
  useWhatsNewMenuPanel: () => ({ available: false }),
  WhatsNewMenuPanel: () => null,
}));

// The UI language the mocked i18n instance reports; drives locale-aware links.
const i18nState = vi.hoisted(() => ({ language: "en" }));

// react-i18next isn't initialised in the views test env, so resolve the
// selector against the real en/layout.json to assert on actual copy.
vi.mock("../i18n", () => ({
  useT: () => ({
    i18n: i18nState,
    t: (
      sel: (r: typeof enLayout) => string,
      vars?: Record<string, string>,
    ) => {
      const template = sel(enLayout);
      return vars
        ? template.replace(/\{\{(\w+)\}\}/g, (_, key) => String(vars[key] ?? ""))
        : template;
    },
  }),
}));

// Follows the app-sidebar.test.tsx convention of flattening the Base UI
// dropdown primitives to plain children so the menu content is always in
// the DOM, instead of exercising the real portal/open-state interaction.
//
// The mock deliberately preserves ONE real invariant: DropdownMenuLabel wraps
// Base UI's Menu.GroupLabel, whose useMenuGroupRootContext() throws when it has
// no Menu.Group ancestor. A plain-<div> mock silently swallowed that contract,
// which is exactly how MUL-4819 shipped — a version row rendered outside a
// DropdownMenuGroup crashed the whole app (no error boundary above the sidebar)
// the moment the Help menu opened. Mirroring the throw here keeps the guard.
// The group context lives inside the factory so it survives vi.mock hoisting.
vi.mock("@multica/ui/components/ui/dropdown-menu", async () => {
  const { createContext, useContext } = await import("react");
  const GroupContext = createContext(false);
  return {
    DropdownMenu: ({
      children,
      onOpenChange,
    }: {
      children: ReactNode;
      onOpenChange?: (open: boolean) => void;
    }) => (
      <div
        data-testid="mock-help-menu"
        onMouseEnter={() => onOpenChange?.(true)}
        onMouseLeave={() => onOpenChange?.(false)}
      >
        {children}
      </div>
    ),
    DropdownMenuContent: ({ children }: { children: ReactNode }) => <>{children}</>,
    // Base UI's `render` prop swaps in a caller-supplied element (here the
    // <a>) and adopts the item's children. Flattening it to a bare fragment —
    // as this mock originally did — would drop the anchor entirely and make an
    // href assertion silently unfalsifiable.
    DropdownMenuItem: ({
      children,
      render,
      onClick,
      disabled,
    }: {
      children: ReactNode;
      render?: ReactElement;
      onClick?: (event: React.MouseEvent) => void;
      disabled?: boolean;
    }) =>
      render ? (
        cloneElement(render, { onClick } as object, children)
      ) : (
        <button type="button" role="menuitem" disabled={disabled} onClick={onClick}>
          {children}
        </button>
      ),
    DropdownMenuGroup: ({ children }: { children: ReactNode }) => (
      <GroupContext.Provider value={true}>{children}</GroupContext.Provider>
    ),
    DropdownMenuLabel: ({ children }: { children: ReactNode }) => {
      if (!useContext(GroupContext)) {
        throw new Error(
          "Base UI: MenuGroupRootContext is missing. Menu group parts must be used within <Menu.Group>.",
        );
      }
      return <div>{children}</div>;
    },
    DropdownMenuSeparator: () => null,
    DropdownMenuTrigger: ({ children }: { children: ReactNode }) => <>{children}</>,
  };
});

let qc: QueryClient;

function setDesktopGithubBridge(bridge?: {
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

function render(ui: ReactElement) {
  return rtlRender(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>);
}

beforeEach(() => {
  qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  vi.mocked(isDesktopShell).mockReturnValue(false);
  i18nState.language = "en";
  authStore.setState({ user: { id: "u1", star_prompt_starred_at: null } });
  setApiInstance({
    checkGithubStarViaDaemon: vi.fn().mockResolvedValue({ status: "unavailable" }),
    starGithubRepoViaDaemon: vi.fn().mockResolvedValue({ ok: false }),
  } as unknown as ApiClient);
  useGithubStarLocalStore.getState().reset();
  setDesktopGithubBridge(undefined);
});

afterEach(() => {
  configStore.getState().setServerVersion("");
  configStore.getState().setPublicLinks(DEFAULT_PUBLIC_LINKS);
  configStore.getState().setConfigStatus("idle");
  setDesktopGithubBridge(undefined);
  useGithubStarLocalStore.getState().reset();
  vi.clearAllMocks();
  qc.clear();
});

describe("HelpLauncher self-hosted public links", () => {
  it("links Docs to a same-origin docs root on web", () => {
    configStore.getState().setPublicLinks({ ...DEFAULT_PUBLIC_LINKS, docsUrl: "/docs" });
    i18nState.language = "zh-Hans";
    render(<HelpLauncher />);
    expect(screen.getByRole("link", { name: /Documentation/ })).toHaveAttribute(
      "href",
      "/docs/zh",
    );
  });

  it("hides download, changelog and Discord when official links are hidden", () => {
    configStore.getState().setPublicLinks({ ...DEFAULT_PUBLIC_LINKS, officialLinksHidden: true });
    render(<HelpLauncher />);
    expect(screen.queryByText("Desktop app")).not.toBeInTheDocument();
    expect(screen.queryByText("Changelog")).not.toBeInTheDocument();
    expect(screen.queryByText(enLayout.help.discord)).not.toBeInTheDocument();
    expect(screen.getByText("Documentation")).toBeInTheDocument();
  });

  it("hides the feedback entry when feedback is disabled", () => {
    configStore.getState().setPublicLinks({ ...DEFAULT_PUBLIC_LINKS, feedbackDisabled: true });
    render(<HelpLauncher />);
    expect(screen.queryByText(enLayout.help.feedback)).not.toBeInTheDocument();
  });

  it("hides the star entry and never asks GitHub when stars are disabled", () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    configStore.getState().setConfigStatus("ready");
    configStore.getState().setPublicLinks({ ...DEFAULT_PUBLIC_LINKS, githubStarsDisabled: true });
    render(<HelpLauncher />);
    fireEvent.mouseEnter(screen.getByTestId("mock-help-menu"));
    expect(screen.queryByText(/Star on GitHub/)).not.toBeInTheDocument();
    expect(fetchSpy).not.toHaveBeenCalled();
    fetchSpy.mockRestore();
  });

  it("waits for the config before asking GitHub for the star count", async () => {
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValue(new Response(JSON.stringify({ stargazers_count: 5 })));
    render(<HelpLauncher />);
    fireEvent.mouseEnter(screen.getByTestId("mock-help-menu"));
    expect(fetchSpy).not.toHaveBeenCalled();
    act(() => configStore.getState().setConfigStatus("ready"));
    await waitFor(() => expect(fetchSpy).toHaveBeenCalledTimes(1));
    fetchSpy.mockRestore();
  });
});

describe("HelpLauncher", () => {
  it("does not show a version row when the server omits it", () => {
    render(<HelpLauncher />);
    expect(screen.queryByText(/Server version/)).not.toBeInTheDocument();
  });

  it("shows the server version once /api/config resolves it", () => {
    configStore.getState().setServerVersion("1.2.3");
    render(<HelpLauncher />);
    expect(screen.getByText("Server version 1.2.3")).toBeInTheDocument();
  });

  // MUL-6462: after web onboarding the desktop download CTA was unreachable —
  // no entry anywhere in the app, so users had to remember the URL or detour
  // through the marketing site. The Help menu is the persistent home for it.
  it("links to the download page on web", () => {
    render(<HelpLauncher />);
    const link = screen.getByRole("link", { name: /Desktop app/ });
    expect(link).toHaveAttribute("href", "https://multica.ai/download");
  });

  it.each([
    ["en", "https://multica.ai/docs"],
    ["zh-Hans", "https://multica.ai/docs/zh"],
    ["zh-Hant", "https://multica.ai/docs/zh-Hant"],
    ["fr", "https://multica.ai/docs/fr"],
  ])("links Docs to the %s docs", (language, href) => {
    i18nState.language = language;
    render(<HelpLauncher />);
    expect(screen.getByRole("link", { name: /Documentation/ })).toHaveAttribute(
      "href",
      href,
    );
  });

  // AppSidebar is shared: apps/desktop renders the same component tree. Without
  // this gate the desktop app would offer to download the desktop app.
  it("hides the download entry inside the desktop shell", () => {
    vi.mocked(isDesktopShell).mockReturnValue(true);
    render(<HelpLauncher />);
    expect(screen.queryByText("Desktop app")).not.toBeInTheDocument();
    // The rest of the menu is unaffected by the gate.
    expect(screen.getByText("Documentation")).toBeInTheDocument();
  });

  it("links to the GitHub repo on web without falsely marking confirmed starred", () => {
    render(<HelpLauncher />);
    const link = screen.getByRole("link", { name: /Star on GitHub/ });
    expect(link).toHaveAttribute("href", "https://github.com/multica-ai/multica");
    fireEvent.click(link);
    expect(markStarPromptStarred).not.toHaveBeenCalled();
  });

  it("shows the star count once it is known", () => {
    qc.setQueryData(githubStarsOptions().queryKey, 37_612);
    render(<HelpLauncher />);
    expect(screen.getByRole("link", { name: /Star on GitHub/ })).toHaveTextContent("37.6k");
  });

  it("stars in place via local gh on desktop and retires the star prompt", async () => {
    vi.mocked(isDesktopShell).mockReturnValue(true);
    const checkGithubStar = vi.fn().mockResolvedValue({ status: "not_starred" as const });
    const starGithubRepo = vi.fn().mockResolvedValue({ ok: true });
    setDesktopGithubBridge({ checkGithubStar, starGithubRepo });

    render(<HelpLauncher />);
    fireEvent.mouseEnter(screen.getByTestId("mock-help-menu"));
    await waitFor(() => expect(checkGithubStar).toHaveBeenCalledTimes(1));

    const item = await screen.findByRole("menuitem", { name: /Star on GitHub/ });
    await act(async () => {
      fireEvent.click(item);
    });

    expect(starGithubRepo).toHaveBeenCalledTimes(1);
    expect(markStarPromptStarred).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("link", { name: /Starred on GitHub/ })).toBeInTheDocument();
  });

  it("falls back to opening GitHub externally when local gh star fails", async () => {
    vi.mocked(isDesktopShell).mockReturnValue(true);
    const checkGithubStar = vi.fn().mockResolvedValue({ status: "not_starred" as const });
    const starGithubRepo = vi.fn().mockResolvedValue({ ok: false });
    setDesktopGithubBridge({ checkGithubStar, starGithubRepo });

    render(<HelpLauncher />);
    fireEvent.mouseEnter(screen.getByTestId("mock-help-menu"));
    await waitFor(() => expect(checkGithubStar).toHaveBeenCalledTimes(1));

    const item = await screen.findByRole("menuitem", { name: /Star on GitHub/ });
    await act(async () => {
      fireEvent.click(item);
    });

    expect(openExternalMock).toHaveBeenCalledWith("https://github.com/multica-ai/multica");
    expect(markStarPromptStarred).not.toHaveBeenCalled();
  });

  it("does not misreport legacy star_prompt_starred_at as verified Starred on GitHub without a local gh probe", async () => {
    vi.mocked(isDesktopShell).mockReturnValue(true);
    authStore.setState({
      user: { id: "u1", star_prompt_starred_at: "2026-11-10T00:00:00Z" },
    });
    const checkGithubStar = vi.fn().mockResolvedValue({ status: "not_starred" as const });
    const starGithubRepo = vi.fn().mockResolvedValue({ ok: true });
    setDesktopGithubBridge({ checkGithubStar, starGithubRepo });

    render(<HelpLauncher />);
    fireEvent.mouseEnter(screen.getByTestId("mock-help-menu"));
    await waitFor(() => expect(checkGithubStar).toHaveBeenCalledTimes(1));

    expect(screen.queryByRole("link", { name: /Starred on GitHub/ })).not.toBeInTheDocument();
    expect(await screen.findByRole("menuitem", { name: /Star on GitHub/ })).toBeInTheDocument();
  });

  it("stars in place on web via the user's personal online local daemon relay and probes only once on open", async () => {
    vi.mocked(isDesktopShell).mockReturnValue(false);
    const checkGithubStarViaDaemon = vi
      .fn()
      .mockResolvedValue({ status: "not_starred" as const, probe_token: "probe-web-1" });
    const starGithubRepoViaDaemon = vi.fn().mockResolvedValue({ ok: true });
    setApiInstance({
      checkGithubStarViaDaemon,
      starGithubRepoViaDaemon,
    } as unknown as ApiClient);

    render(<HelpLauncher />);
    fireEvent.mouseEnter(screen.getByTestId("mock-help-menu"));
    const item = await screen.findByRole("menuitem", { name: /Star on GitHub/ });
    // Updating localStarStatus from null -> "not_starred" must NOT re-trigger a second probe.
    expect(checkGithubStarViaDaemon).toHaveBeenCalledTimes(1);

    await act(async () => {
      fireEvent.click(item);
    });

    expect(starGithubRepoViaDaemon).toHaveBeenCalledWith("probe-web-1");
    expect(markStarPromptStarred).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("link", { name: /Starred on GitHub/ })).toBeInTheDocument();
  });

  it("falls back to external GitHub link on web when daemon relay star fails or returns non-boolean ok", async () => {
    vi.mocked(isDesktopShell).mockReturnValue(false);
    const checkGithubStarViaDaemon = vi
      .fn()
      .mockResolvedValue({ status: "not_starred" as const, probe_token: "probe-web-2" });
    const starGithubRepoViaDaemon = vi
      .fn()
      .mockResolvedValue({ ok: "false" as unknown as boolean });
    setApiInstance({
      checkGithubStarViaDaemon,
      starGithubRepoViaDaemon,
    } as unknown as ApiClient);

    render(<HelpLauncher />);
    fireEvent.mouseEnter(screen.getByTestId("mock-help-menu"));
    const item = await screen.findByRole("menuitem", { name: /Star on GitHub/ });
    await act(async () => {
      fireEvent.click(item);
    });

    expect(openExternalMock).toHaveBeenCalledWith("https://github.com/multica-ai/multica");
    expect(markStarPromptStarred).not.toHaveBeenCalled();
    expect(useGithubStarLocalStore.getState().status).toBe("not_starred");
  });

  it("isolates in-flight star and probe requests across account switches and unmounts", async () => {
    vi.mocked(isDesktopShell).mockReturnValue(false);
    let resolveStarA: ((res: { ok: boolean }) => void) | null = null;
    const checkGithubStarViaDaemon = vi
      .fn()
      .mockResolvedValueOnce({ status: "not_starred" as const, probe_token: "probe-a" })
      .mockResolvedValueOnce({ status: "not_starred" as const, probe_token: "probe-b" });
    const starGithubRepoViaDaemon = vi.fn(
      () =>
        new Promise<{ ok: boolean }>((resolve) => {
          resolveStarA = resolve;
        }),
    );
    setApiInstance({
      checkGithubStarViaDaemon,
      starGithubRepoViaDaemon,
    } as unknown as ApiClient);

    // User A opens Help and clicks Star; before it settles, Help unmounts and User B logs in.
    authStore.setState({ user: { id: "user-a", star_prompt_starred_at: null } });
    const first = render(<HelpLauncher />);
    fireEvent.mouseEnter(screen.getByTestId("mock-help-menu"));
    const itemA = await screen.findByRole("menuitem", { name: /Star on GitHub/ });
    fireEvent.click(itemA);
    await waitFor(() => expect(starGithubRepoViaDaemon).toHaveBeenCalledWith("probe-a"));

    first.unmount();
    authStore.setState({ user: { id: "user-b", star_prompt_starred_at: null } });
    useGithubStarLocalStore.getState().reset();

    // User A's late success must NOT credit User B, update store, or open external URL.
    await act(async () => {
      resolveStarA?.({ ok: true });
      await Promise.resolve();
    });
    expect(markStarPromptStarred).not.toHaveBeenCalled();
    expect(openExternalMock).not.toHaveBeenCalled();
    expect(useGithubStarLocalStore.getState().status).toBeNull();

    // User B opening Help starts its own fresh probe (never reuses User A's).
    let resolveCheckA: ((res: { status: "starred" }) => void) | null = null;
    const checkScoped = vi
      .fn()
      .mockImplementationOnce(
        () =>
          new Promise<{ status: "starred" }>((resolve) => {
            resolveCheckA = resolve;
          }),
      )
      .mockResolvedValueOnce({ status: "not_starred" as const, probe_token: "probe-b-2" });
    setApiInstance({
      checkGithubStarViaDaemon: checkScoped,
      starGithubRepoViaDaemon,
    } as unknown as ApiClient);

    authStore.setState({ user: { id: "user-a2", star_prompt_starred_at: null } });
    const runA2 = render(<HelpLauncher />);
    fireEvent.mouseEnter(screen.getByTestId("mock-help-menu"));
    await waitFor(() => expect(checkScoped).toHaveBeenCalledTimes(1));
    runA2.unmount();

    authStore.setState({ user: { id: "user-b2", star_prompt_starred_at: null } });
    useGithubStarLocalStore.getState().reset();
    render(<HelpLauncher />);
    fireEvent.mouseEnter(screen.getByTestId("mock-help-menu"));
    await waitFor(() => expect(checkScoped).toHaveBeenCalledTimes(2));

    // Late resolution of user-a2's check must NOT mark user-b2 starred.
    await act(async () => {
      resolveCheckA?.({ status: "starred" });
      await Promise.resolve();
    });
    expect(markStarPromptStarred).not.toHaveBeenCalled();
    expect(useGithubStarLocalStore.getState().status).toBe("not_starred");
  });

  it("keeps Help's own probe grant isolated from another surface's probe while sharing starred state", async () => {
    vi.mocked(isDesktopShell).mockReturnValue(false);
    const checkGithubStarViaDaemon = vi
      .fn()
      .mockResolvedValueOnce({ status: "not_starred" as const, probe_token: "probe-help-a" })
      .mockResolvedValueOnce({ status: "not_starred" as const, probe_token: "probe-card-b" });
    const starGithubRepoViaDaemon = vi.fn(async (probeToken: string) => ({
      ok: probeToken === "probe-card-b",
    }));
    setApiInstance({
      checkGithubStarViaDaemon,
      starGithubRepoViaDaemon,
    } as unknown as ApiClient);

    // Pre-existing "not_starred" in the shared store must NOT unlock direct star
    // in Help before Help finishes its own probe.
    useGithubStarLocalStore.getState().setStatus("not_starred");
    render(<HelpLauncher />);
    expect(screen.getByRole("link", { name: /Star on GitHub/ })).toBeInTheDocument();

    // Opening Help runs its own probe (machine A).
    fireEvent.mouseEnter(screen.getByTestId("mock-help-menu"));
    const item = await screen.findByRole("menuitem", { name: /Star on GitHub/ });

    // Another surface probes machine B before Help is clicked.
    const cardProbe = await checkDirectGithubStar({ force: true });
    expect(cardProbe.grant?.probeToken).toBe("probe-card-b");

    // Clicking Help uses machine A's grant; since A is offline (ok: false),
    // Help degrades to the external link instead of starring machine B.
    await act(async () => {
      fireEvent.click(item);
    });
    expect(starGithubRepoViaDaemon).toHaveBeenCalledTimes(1);
    expect(starGithubRepoViaDaemon).toHaveBeenCalledWith("probe-help-a");
    expect(openExternalMock).toHaveBeenCalledWith("https://github.com/multica-ai/multica");
    expect(markStarPromptStarred).not.toHaveBeenCalled();

    // Sharing starred state across surfaces still works immediately.
    await act(async () => {
      useGithubStarLocalStore.getState().setStatus("starred");
    });
    expect(screen.getByRole("link", { name: /Starred on GitHub/ })).toBeInTheDocument();
  });
});
