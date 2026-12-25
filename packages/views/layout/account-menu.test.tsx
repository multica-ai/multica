import type { ReactNode } from "react";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { toast } from "sonner";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DEFAULT_APPEARANCE, useAppearanceStore, useInstalledThemesStore } from "@multica/core/appearance";
import { configStore } from "@multica/core/config";
import { useModalStore } from "@multica/core/modals";
import { useV1LayoutOverrideStore } from "@multica/core/navigation";
import { renderWithI18n } from "../test/i18n";
import { useLayoutTourStore } from "@multica/core/layout-tour";
import { AccountMenu } from "./account-menu";
import { AppShellProvider } from "./app-shell-context";

const language = vi.hoisted(() => ({
  persist: vi.fn(),
  updateMe: vi.fn(),
  setUser: vi.fn(),
}));

const theme = vi.hoisted(() => ({ current: "light", setTheme: vi.fn() }));

vi.mock("@multica/ui/components/common/theme-provider", () => ({
  useTheme: () => ({
    theme: theme.current,
    resolvedTheme: theme.current,
    setTheme: theme.setTheme,
  }),
}));
vi.mock("@multica/core/auth", () => {
  const state = { setUser: language.setUser, user: { id: "user-1", name: "Jiayuan", email: "jiayuan@example.com", avatar_url: null } };
  return {
    useAuthStore: Object.assign((selector: (s: typeof state) => unknown) => selector(state), {
      getState: () => state,
    }),
  };
});
vi.mock("@multica/core/workspace/avatar-url", () => ({ resolvePublicFileUrl: () => undefined }));
vi.mock("@multica/ui/components/common/tooltip-hint", () => ({
  TooltipHint: ({ children }: { children: ReactNode }) => <>{children}</>,
}));
vi.mock("../navigation", () => ({
  AppLink: ({ children, href, ...props }: { children: ReactNode; href: string } & React.ComponentProps<"a">) => (
    <a href={href} {...props}>
      {children}
    </a>
  ),
  useNavigation: () => ({
    pathname: "/acme/issues",
    searchParams: new URLSearchParams(),
  }),
}));
vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return { ...actual, useWorkspacePaths: () => actual.paths.workspace("acme") };
});
vi.mock("../auth", () => ({ useLogout: () => vi.fn() }));
vi.mock("@multica/core/i18n/react", async (importOriginal) => ({
  ...await importOriginal<typeof import("@multica/core/i18n/react")>(),
  useLocaleAdapter: () => language,
}));
vi.mock("@multica/core/api", async (importOriginal) => ({
  ...await importOriginal<typeof import("@multica/core/api")>(),
  api: { updateMe: language.updateMe },
}));

function openThemeMenu() {
  renderWithI18n(<AccountMenu />);
  fireEvent.click(screen.getByRole("button", { name: "Account" }));
  fireEvent.click(screen.getByRole("menuitem", { name: /Theme/ }));
}

beforeEach(() => {
  language.persist.mockClear();
  language.setUser.mockClear();
  language.updateMe.mockReset();
  theme.current = "light";
  useAppearanceStore.setState(DEFAULT_APPEARANCE);
  useInstalledThemesStore.setState({ themes: [], folders: {}, fromStore: {} });
  configStore.getState().setThemeStoreEnabled(true);
  useModalStore.getState().close();
  useV1LayoutOverrideStore.setState({ classicByUserId: {} });
});

afterEach(() => {
  theme.setTheme.mockReset();
  document.documentElement.lang = "en";
  vi.restoreAllMocks();
});

describe("AccountMenu theme submenu", () => {
  it("shows the mode and the active colour theme on the Theme row", () => {
    theme.current = "dark";
    useInstalledThemesStore.setState({
      themes: [{ apiVersion: 1, id: "github", name: "GitHub", css: "" }],
      folders: {},
      fromStore: { github: "1.0.0" },
    });
    useAppearanceStore.setState({ theme: "github" });
    renderWithI18n(<AccountMenu />);
    fireEvent.click(screen.getByRole("button", { name: "Account" }));

    expect(screen.getByRole("menuitem", { name: /Theme/ })).toHaveTextContent("Dark·GitHub");
  });

  it("truncates a long installed theme name instead of the row label", () => {
    const name = "A very long community theme name, forty!";
    useInstalledThemesStore.setState({
      themes: [{ apiVersion: 1, id: "long", name, css: "" }],
      folders: {},
      fromStore: {},
    });
    useAppearanceStore.setState({ theme: "long" });
    renderWithI18n(<AccountMenu />);
    fireEvent.click(screen.getByRole("button", { name: "Account" }));

    const row = screen.getByRole("menuitem", { name: /Theme/ });
    expect(within(row).getByText("Theme")).toHaveClass("shrink-0");
    expect(within(row).getByText(name)).toHaveClass("truncate");
  });

  it("omits the single-item theme list when only Default exists and offers Get more themes", async () => {
    openThemeMenu();

    expect(await screen.findByRole("menuitem", { name: "Get more themes..." })).toBeInTheDocument();
    expect(screen.queryByRole("menuitemradio", { name: "Default" })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("menuitem", { name: "Get more themes..." }));
    expect(useModalStore.getState().modal).toBe("theme-store");
  });

  it("switches the colour theme and keeps the menu open to compare when extra themes are installed", async () => {
    useInstalledThemesStore.setState({
      themes: [{ apiVersion: 1, id: "pop", name: "Pop", css: "" }],
      folders: {},
      fromStore: { pop: "1.0.0" },
    });
    openThemeMenu();

    const pop = await screen.findByRole("menuitemradio", { name: "Pop" });
    expect(screen.getByRole("menuitemradio", { name: "Default" })).toHaveAttribute("aria-checked", "true");
    fireEvent.click(pop);

    expect(useAppearanceStore.getState().theme).toBe("pop");
    expect(screen.getByRole("menuitemradio", { name: "Pop" })).toHaveAttribute("aria-checked", "true");
  });

  it("switches between light, dark and system and closes like before", async () => {
    useInstalledThemesStore.setState({
      themes: [{ apiVersion: 1, id: "pop", name: "Pop", css: "" }],
      folders: {},
      fromStore: { pop: "1.0.0" },
    });
    openThemeMenu();

    const mode = (await screen.findByText("Mode")).closest("[role=group]") as HTMLElement;
    expect(within(mode).getByRole("menuitemradio", { name: "Light" })).toHaveAttribute("aria-checked", "true");
    fireEvent.click(within(mode).getByRole("menuitemradio", { name: "Dark" }));

    expect(theme.setTheme).toHaveBeenCalledWith("dark");
    await waitFor(() => expect(screen.queryByRole("menuitemradio", { name: "Pop" })).not.toBeInTheDocument());
  });

  it("links to the appearance settings", async () => {
    openThemeMenu();

    expect(await screen.findByRole("menuitem", { name: "Appearance settings" })).toHaveAttribute(
      "href",
      "/acme/settings?tab=appearance",
    );
  });
});

describe("AccountMenu language submenu", () => {
  async function select(name: string, trigger = /Language/) {
    fireEvent.click(screen.getByRole("menuitem", { name: trigger }));
    fireEvent.click(await screen.findByRole("menuitemradio", { name }));
  }

  it("switches in place, keeps focus and clears the scenery after one pass", async () => {
    renderWithI18n(<AccountMenu />);
    fireEvent.click(screen.getByRole("button", { name: "Account" }));
    await select("日本語");
    const trigger = await screen.findByRole("menuitem", { name: /言語/ });
    expect(trigger).toHaveFocus();
    expect(trigger).toHaveTextContent("日本語");
    expect(document.documentElement.lang).toBe("ja-JP");
    expect(language.persist).toHaveBeenCalledWith("ja");
    expect(language.setUser).toHaveBeenCalledWith(expect.objectContaining({ language: "ja" }));
    const scene = document.querySelector(".language-scene");
    expect(scene).toHaveAttribute("aria-hidden", "true");
    // React uses the prefixed event when jsdom lacks AnimationEvent.
    fireEvent(scene!.querySelector(".trip-far")!, new Event(
      "AnimationEvent" in window ? "animationend" : "webkitAnimationEnd", { bubbles: true },
    ));
    await waitFor(() => expect(scene).not.toBeInTheDocument());
    expect(trigger).toBeInTheDocument();
  });

  it("keeps rapid changes responsive and saves them in selection order", async () => {
    let finish!: () => void;
    language.updateMe.mockReturnValueOnce(new Promise<void>((resolve) => { finish = resolve; }));
    renderWithI18n(<AccountMenu />);
    fireEvent.click(screen.getByRole("button", { name: "Account" }));
    await select("日本語");
    await screen.findByRole("menuitem", { name: /言語/ });
    await select("English", /言語/);
    expect(await screen.findByRole("menuitem", { name: /Language/ })).toHaveTextContent("English");
    expect(language.updateMe).toHaveBeenCalledExactlyOnceWith({ language: "ja" });
    finish();
    await waitFor(() => expect(language.updateMe).toHaveBeenLastCalledWith({ language: "en" }));
    expect(language.setUser).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ language: "en" }));
  });

  it("skips the scene under Reduce motion and keeps a failed sync local", async () => {
    useAppearanceStore.setState({ reduceMotion: true });
    language.updateMe.mockRejectedValueOnce(new Error("offline"));
    const warning = vi.spyOn(toast, "warning").mockReturnValue("warning");
    renderWithI18n(<AccountMenu />);
    fireEvent.click(screen.getByRole("button", { name: "Account" }));
    await select("简体中文");
    await screen.findByRole("menuitem", { name: /语言/ });
    expect(document.documentElement.lang).toBe("zh-CN");
    expect(document.querySelector(".language-scene")).toBeNull();
    expect(language.persist).toHaveBeenCalledWith("zh-Hans");
    expect(language.setUser).not.toHaveBeenCalled();
    expect(warning).toHaveBeenCalledOnce();
  });
});

describe("AccountMenu v1 layout toggle", () => {
  it("hides the layout toggle when multica_v1 is not enabled on the workspace", () => {
    renderWithI18n(
      <AppShellProvider v1Enabled={false} workspaceV1={false}>
        <AccountMenu />
      </AppShellProvider>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Account" }));

    expect(screen.queryByRole("menuitem", { name: /Switch to classic layout/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: /Switch to new layout/ })).not.toBeInTheDocument();
  });

  it("shows 'Switch to classic layout' in v1 mode and toggles the local override for the current user", () => {
    renderWithI18n(
      <AppShellProvider v1Enabled workspaceV1>
        <AccountMenu />
      </AppShellProvider>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Account" }));

    const item = screen.getByRole("menuitem", { name: "Switch to classic layout" });
    fireEvent.click(item);

    expect(useV1LayoutOverrideStore.getState().classicByUserId).toEqual({ "user-1": true });
  });

  it("shows 'Switch to new layout' when the user opted into classic layout and toggles back", () => {
    useV1LayoutOverrideStore.setState({ classicByUserId: { "user-1": true } });
    renderWithI18n(
      <AppShellProvider v1Enabled={false} workspaceV1>
        <AccountMenu />
      </AppShellProvider>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Account" }));

    const item = screen.getByRole("menuitem", { name: "Switch to new layout" });
    fireEvent.click(item);

    expect(useV1LayoutOverrideStore.getState().classicByUserId).toEqual({});
  });
});

describe("AccountMenu What's new entry", () => {
  const openWhatsNew = async (v1Enabled: boolean) => {
    renderWithI18n(
      <AppShellProvider v1Enabled={v1Enabled} workspaceV1>
        <AccountMenu />
      </AppShellProvider>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Account" }));
    await screen.findByRole("menuitem", { name: "Changelog" });
    return screen.queryByRole("menuitem", { name: "What's new" });
  };

  afterEach(() => useLayoutTourStore.setState({ available: false, replayRequested: false }));

  it("opens the panel in the new layout and replays the tour from it", async () => {
    useLayoutTourStore.setState({ available: true });
    fireEvent.click((await openWhatsNew(true))!);
    fireEvent.click(await screen.findByRole("button", { name: "Show me again" }));
    expect(useLayoutTourStore.getState().replayRequested).toBe(true);
  });

  it("offers no replay where no tour is mounted, as for guests", async () => {
    fireEvent.click((await openWhatsNew(true))!);
    await screen.findByRole("heading", { name: "What's new" });
    expect(screen.queryByRole("button", { name: "Show me again" })).not.toBeInTheDocument();
  });

  it("stays out of the classic menu, whose Help menu already has it", async () => {
    expect(await openWhatsNew(false)).toBeNull();
  });
});
