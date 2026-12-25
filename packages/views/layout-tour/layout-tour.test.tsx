import { act, fireEvent, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useModalStore } from "@multica/core/modals";
import { useSessionPromptStore } from "@multica/core/session-prompt";
import type { Project } from "@multica/core/types";
import { renderWithI18n } from "../test/i18n";
import { LAYOUT_TOUR_ANCHOR_WAIT_MS, LAYOUT_TOUR_DELAY_MS, LAYOUT_TOUR_RETRY_MS, LayoutTour } from "./layout-tour";
import { useLayoutTourStore, type TourAnchor } from "@multica/core/layout-tour";
import { RESOURCES } from "../locales";

const env = vi.hoisted(() => ({
  pathname: "/acme/issues",
  push: vi.fn(),
  v1: true,
  role: "member" as string | null,
  open: true,
  compact: false,
  projects: [] as unknown[],
  agents: [] as unknown[],
  getMe: vi.fn(),
  markLayoutTourSeen: vi.fn(),
}));
const auth = vi.hoisted(() => {
  // eslint-disable-next-line @typescript-eslint/no-require-imports
  const { create } = require("zustand") as typeof import("zustand");
  return create<{ user: Record<string, unknown> | null; setUser: (u: Record<string, unknown>) => void }>((set) => ({
    user: null,
    setUser: (user) => set({ user }),
  }));
});

vi.mock("@multica/core/auth", () => ({ useAuthStore: auth }));
vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: { getMe: env.getMe, markLayoutTourSeen: env.markLayoutTourSeen },
}));
vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  const paths = actual.paths.workspace("acme");
  return { ...actual, useWorkspacePaths: () => paths, useCurrentWorkspace: () => ({ id: "ws-1", slug: "acme" }) };
});
vi.mock("@multica/core/permissions", () => ({ useCurrentMember: () => ({ role: env.role }) }));
vi.mock("@multica/core/navigation", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/navigation")>();
  return { ...actual, useV1SidebarPrefs: () => actual.DEFAULT_V1_SIDEBAR_PREFS };
});
vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-query")>()),
  useQuery: ({ queryKey }: { queryKey: readonly unknown[] }) => ({
    data: queryKey.includes("projects") ? env.projects : env.agents,
    isSuccess: true,
  }),
}));
vi.mock("@multica/ui/components/ui/sidebar", () => ({ useSidebar: () => ({ open: env.open, isCompact: env.compact }) }));
vi.mock("../layout/app-shell-context", () => ({ useAppShell: () => ({ v1Enabled: env.v1 }) }));
vi.mock("../navigation", () => ({ useNavigation: () => ({ pathname: env.pathname, push: env.push }) }));

const project = (id: string, extra: Partial<Project> = {}) =>
  ({ id, title: id, archived_at: null, created_at: "2026-01-01T00:00:00Z", ...extra }) as Project;

function place(...names: TourAnchor[]) {
  document.querySelectorAll("[data-tour-anchor]").forEach((el) => el.remove());
  for (const name of names) {
    const el = document.createElement("button");
    el.dataset.tourAnchor = name;
    el.textContent = name === "board" ? "Issue list" : name;
    el.getBoundingClientRect = () => ({ x: 0, y: 0, left: 0, top: 0, right: 80, bottom: 20, width: 80, height: 20 }) as DOMRect;
    document.body.append(el);
  }
}

const wait = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));
const click = async (name: string) => {
  fireEvent.click(screen.getByRole("button", { name }));
  await wait(150);
};
const heading = (name: string) => screen.queryByRole("heading", { name });
const ring = () => document.documentElement.dataset.layoutTour;

const STEP_1 = "Find chats and the quick-action bar";
const STEP_2 = "Start with Needs me in your inbox";
const LEAD = "Talk to a Lead Agent in your project";
const BOARD = "Your board is here";

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  vi.stubGlobal("DOMRect", { fromRect: (r: object) => r });
  Object.assign(env, { pathname: "/acme/issues", v1: true, role: "member", open: true, compact: false, projects: [project("p1")], agents: [] });
  auth.setState({ user: { id: "u1", layout_tour_seen_at: null } });
  env.getMe.mockResolvedValue({ id: "u1", layout_tour_seen_at: null });
  env.markLayoutTourSeen.mockResolvedValue({ id: "u1" });
  useSessionPromptStore.setState({ deckDealt: false, surveyPending: false, corner: null, cornerStack: [], updatePending: false });
  useModalStore.getState().close();
  place("chat", "inbox", "agents");
});
afterEach(() => {
  place();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

const start = async () => {
  const view = renderWithI18n(<LayoutTour />);
  await wait(LAYOUT_TOUR_DELAY_MS + 50);
  return view;
};

describe("LayoutTour", () => {
  it("walks through the four steps, opening the project itself", async () => {
    const view = await start();
    expect(heading(STEP_1)).toBeInTheDocument();
    expect(ring()).toBe("chat agents");
    expect(screen.getByText(/quick-action bar to the right of your avatar.*two-robot icon.*New agent.*Runtimes, Analytics, and Settings/)).toBeInTheDocument();
    // Seen as soon as it shows, and it keeps release highlights away.
    expect(env.markLayoutTourSeen).toHaveBeenCalledTimes(1);
    expect(useSessionPromptStore.getState()).toMatchObject({ corner: "tour", deckDealt: true });

    await click("Next");
    expect(heading(STEP_2)).toBeInTheDocument();
    expect(screen.getByText(/select the pencil at the top of the sidebar/)).toBeInTheDocument();
    expect(env.push).not.toHaveBeenCalled();

    await click("Show me in a project");
    expect(env.push).toHaveBeenCalledWith("/acme/projects/p1");
    env.pathname = "/acme/projects/p1";
    place("lead-chooser", "board");
    view.rerender(<LayoutTour />);
    await wait(150);
    expect(heading(LEAD)).toBeInTheDocument();

    await click("Next");
    expect(heading(BOARD)).toBeInTheDocument();
    // Named after the layout this person last used.
    expect(screen.getByText(/Select Issue list for project issues.*remembers your last choice/)).toBeInTheDocument();
    expect(screen.getByText(/Prefer the classic layout/)).toBeInTheDocument();

    await click("Got it");
    await wait(300);
    expect(ring()).toBeUndefined();
    expect(useSessionPromptStore.getState().corner).toBeNull();
    await wait(10_000);
    expect(heading(STEP_1)).not.toBeInTheDocument();
  });

  it.each([
    ["the classic layout", () => (env.v1 = false)],
    ["guests", () => (env.role = "guest")],
    ["an unknown role", () => (env.role = null)],
    ["someone who has seen it", () => auth.setState({ user: { id: "u1", layout_tour_seen_at: "2026-01-01T00:00:00Z" } })],
    ["a server that cannot track it", () => auth.setState({ user: { id: "u1" } })],
    ["someone who saw it on another device", () => env.getMe.mockResolvedValue({ id: "u1", layout_tour_seen_at: "2026-01-01T00:00:00Z" })],
  ])("does not start for %s", async (_name, arrange) => {
    arrange();
    await start();
    await wait(10_000);
    expect(heading(STEP_1)).not.toBeInTheDocument();
    expect(env.markLayoutTourSeen).not.toHaveBeenCalled();
  });

  it("waits for a quiet page", async () => {
    const input = document.body.appendChild(document.createElement("input"));
    input.focus();
    await start();
    expect(heading(STEP_1)).not.toBeInTheDocument();
    input.remove();
    await wait(LAYOUT_TOUR_RETRY_MS);
    expect(heading(STEP_1)).toBeInTheDocument();
  });

  it("ends when the user goes somewhere else", async () => {
    const view = await start();
    env.pathname = "/acme/inbox";
    view.rerender(<LayoutTour />);
    await wait(300);
    expect(ring()).toBeUndefined();
    expect(useSessionPromptStore.getState().corner).toBeNull();
  });

  it("stays in the project it started in, and points at Chat while the board covers the chat", async () => {
    env.projects = [project("p1"), project("p2")];
    env.pathname = "/acme/projects/p2";
    place("chat", "inbox", "conversation", "board");
    await start();
    await click("Next");
    await click("Next");
    expect(env.push).not.toHaveBeenCalled();
    expect(ring()).toBe("conversation");
    expect(screen.getByText(/^Select Chat and tell your Lead Agent/)).toBeInTheDocument();
  });

  it("names the Lead Agent already chosen", async () => {
    env.projects = [project("p1", { lead_agent_id: "a1" })];
    env.agents = [{ id: "a1", name: "Nova" }];
    env.pathname = "/acme/projects/p1";
    place("chat", "inbox", "lead");
    await start();
    await click("Next");
    await click("Next");
    expect(screen.getByText(/This is your chat with Nova/)).toBeInTheDocument();
  });

  it("points at creating a project when there is none, and ends once that dialog opens", async () => {
    env.projects = [project("old", { archived_at: "2026-01-01T00:00:00Z" })];
    place("chat", "inbox", "create-project");
    await start();
    expect(screen.getByRole("img", { name: "Step 1 of 3" })).toBeInTheDocument();
    await click("Next");
    await click("Next");
    expect(heading("Start with a project")).toBeInTheDocument();
    act(() => useModalStore.getState().open("create-project"));
    await wait(300);
    expect(ring()).toBeUndefined();
  });

  it("still explains the step when the page has nothing to point at", async () => {
    place("chat");
    await start();
    await click("Next");
    expect(ring()).toBeUndefined();
    await wait(LAYOUT_TOUR_ANCHOR_WAIT_MS + 200);
    expect(heading(STEP_2)).toBeInTheDocument();
  });

  it("adapts step 1 and inbox wording when the sidebar is collapsed", async () => {
    env.open = false;
    const view = await start();
    expect(screen.getByText(/quick-action bar above your avatar/)).toBeInTheDocument();
    await click("Next");
    expect(screen.getByText(/expand the sidebar and select the pencil/)).toBeInTheDocument();
    env.open = true;
    view.rerender(<LayoutTour />);
    expect(screen.getByText(/select the pencil at the top of the sidebar/)).toBeInTheDocument();
  });

  it("shows one card in a narrow window, once the corner is free", async () => {
    env.compact = true;
    useSessionPromptStore.getState().claimCorner("star");
    await start();
    expect(heading("A new look")).not.toBeInTheDocument();
    useSessionPromptStore.getState().releaseCorner("star");
    await wait(LAYOUT_TOUR_RETRY_MS);
    expect(heading("A new look")).toBeInTheDocument();
    expect(screen.getByText(/Expand the sidebar.*quick-action bar beside your avatar.*two-robot icon.*Runtimes, Analytics, and Settings/)).toBeInTheDocument();
    expect(screen.getByText(/Use the pencil at the top to create an issue/)).toBeInTheDocument();
    expect(screen.getByText(/remembers your choice for each project/)).toBeInTheDocument();
    await click("Got it");
    expect(heading("A new look")).not.toBeInTheDocument();
  });

  it("replays on request after it has been seen", async () => {
    auth.setState({ user: { id: "u1", layout_tour_seen_at: "2026-01-01T00:00:00Z" } });
    await start();
    act(() => useLayoutTourStore.getState().replay());
    await wait(150);
    expect(heading(STEP_1)).toBeInTheDocument();
    expect(env.markLayoutTourSeen).not.toHaveBeenCalled();
  });

  it("keeps tour copy complete and properly spaced across every locale", () => {
    const pencilWord = /pencil|lápiz|lápis|crayon|鉛筆|연필|карандаш|铅笔/i;
    const robotWord = /robot|robô|робот|机器人|機器人|ロボット|로봇/i;
    const settingsWord = /settings|ajustes|paramètres|設定|설정|configurações|настройки|设置/i;
    type TourCopy = {
      chat: { body: string; body_collapsed: string };
      inbox: { body: string; body_collapsed: string };
      card: { chat: { body: string }; inbox: { body: string } };
    };
    for (const [locale, bundle] of Object.entries(RESOURCES)) {
      const tour = (bundle.layout as { layout_tour: TourCopy }).layout_tour;
      expect(tour.chat.body, `${locale} chat.body`).not.toBe(tour.chat.body_collapsed);
      expect(tour.chat.body, `${locale} chat.body robot`).toMatch(robotWord);
      expect(tour.chat.body, `${locale} chat.body settings`).toMatch(settingsWord);
      expect(tour.chat.body_collapsed, `${locale} chat.body_collapsed robot`).toMatch(robotWord);
      expect(tour.chat.body_collapsed, `${locale} chat.body_collapsed settings`).toMatch(settingsWord);
      expect(tour.card.chat.body, `${locale} card.chat.body robot`).toMatch(robotWord);
      expect(tour.card.chat.body, `${locale} card.chat.body settings`).toMatch(settingsWord);
      expect(tour.inbox.body, `${locale} inbox.body`).not.toBe(tour.inbox.body_collapsed);
      expect(tour.inbox.body, `${locale} inbox.body spacing`).not.toContain("。 ");
      expect(tour.inbox.body_collapsed, `${locale} inbox.body_collapsed spacing`).not.toContain("。 ");
      expect(tour.card.inbox.body, `${locale} card.inbox.body`).toMatch(pencilWord);
    }
  });
});
