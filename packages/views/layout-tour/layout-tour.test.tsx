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
  trial: true,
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
vi.mock("../layout/app-shell-context", () => ({ useAppShell: () => ({ v1Enabled: env.v1, workspaceV1: env.trial }) }));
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

const STEP_1 = "Start here every day";
const STEP_2 = "Everything else is down here";
const LEAD = "Pick a Lead Agent first";

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  vi.stubGlobal("DOMRect", { fromRect: (r: object) => r });
  Object.assign(env, { pathname: "/acme/issues", v1: true, trial: true, role: "member", open: true, compact: false, projects: [project("p1")], agents: [] });
  auth.setState({ user: { id: "u1", layout_tour_seen_at: null } });
  env.getMe.mockResolvedValue({ id: "u1", layout_tour_seen_at: null });
  env.markLayoutTourSeen.mockResolvedValue({ id: "u1" });
  useSessionPromptStore.setState({ deckDealt: false, surveyPending: false, corner: null, cornerStack: [], updatePending: false });
  useModalStore.getState().close();
  place("new-issue", "inbox", "chat", "agents");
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
    expect(ring()).toBe("new-issue inbox chat");
    expect(screen.getByText("1 / 4")).toBeInTheDocument();
    expect(screen.getByText("Works from any page")).toBeInTheDocument();
    expect(screen.getByText("Clear Needs me first")).toBeInTheDocument();
    expect(screen.getByText("Your past conversations")).toBeInTheDocument();
    // Seen as soon as it shows, and it keeps release highlights away.
    expect(env.markLayoutTourSeen).toHaveBeenCalledTimes(1);
    expect(useSessionPromptStore.getState()).toMatchObject({ corner: "tour", deckDealt: true });

    await click("Next");
    expect(heading(STEP_2)).toBeInTheDocument();
    expect(ring()).toBe("agents");
    expect(screen.getByText("2 / 4")).toBeInTheDocument();
    expect(screen.getByText("Create agents here")).toBeInTheDocument();
    expect(screen.getByText("See what's online")).toBeInTheDocument();
    expect(screen.getByText("Tokens and cost")).toBeInTheDocument();
    expect(screen.getByText("Members, preferences, skills")).toBeInTheDocument();
    expect(screen.queryByText("See what's left")).not.toBeInTheDocument();
    expect(screen.getByText(/Prefer the classic layout/)).toBeInTheDocument();
    expect(env.push).not.toHaveBeenCalled();

    await click("Show me in a project");
    expect(env.push).toHaveBeenCalledWith("/acme/projects/p1");
    env.pathname = "/acme/projects/p1";
    place("lead-chooser", "board");
    view.rerender(<LayoutTour />);
    await wait(150);
    expect(heading(LEAD)).toBeInTheDocument();
    expect(ring()).toBe("lead-chooser");
    expect(screen.getByText("3 / 4")).toBeInTheDocument();

    await click("Next");
    // Named after the layout this person last used, with classic note moved to step 2.
    expect(heading("Issue list is here")).toBeInTheDocument();
    expect(ring()).toBe("board");
    expect(screen.getByText("4 / 4")).toBeInTheDocument();
    expect(screen.getByText(/Switch between it and Chat any time.*remembers your choice/)).toBeInTheDocument();
    expect(screen.queryByText(/Prefer the classic layout/)).not.toBeInTheDocument();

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
    ["layout alone", () => { env.trial = false; }],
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
    place("new-issue", "inbox", "chat", "agents", "conversation", "board");
    await start();
    await click("Next");
    await click("Next");
    expect(env.push).not.toHaveBeenCalled();
    expect(ring()).toBe("conversation");
    expect(heading("Talk to your Lead Agent")).toBeInTheDocument();
    expect(screen.getByText(/^Select Chat and tell it your goal/)).toBeInTheDocument();
  });

  it("names the Lead Agent already chosen", async () => {
    env.projects = [project("p1", { lead_agent_id: "a1" })];
    env.agents = [{ id: "a1", name: "Nova" }];
    env.pathname = "/acme/projects/p1";
    place("new-issue", "inbox", "chat", "agents", "lead");
    await start();
    await click("Next");
    await click("Next");
    expect(heading("Tell Nova your goal")).toBeInTheDocument();
    expect(screen.getByText(/Select its name to switch/)).toBeInTheDocument();
  });

  it("points at creating a project when there is none, and ends once that dialog opens", async () => {
    env.projects = [project("old", { archived_at: "2026-01-01T00:00:00Z" })];
    place("new-issue", "inbox", "chat", "agents", "create-project");
    await start();
    expect(screen.getByText("1 / 3")).toBeInTheDocument();
    await click("Next");
    expect(screen.getByText("2 / 3")).toBeInTheDocument();
    await click("Next");
    expect(heading("Start with a project")).toBeInTheDocument();
    expect(screen.getByText("3 / 3")).toBeInTheDocument();
    act(() => useModalStore.getState().open("create-project"));
    await wait(300);
    expect(ring()).toBeUndefined();
  });

  it("still explains the step when the page has nothing to point at", async () => {
    place("inbox");
    await start();
    await click("Next");
    expect(ring()).toBeUndefined();
    await wait(LAYOUT_TOUR_ANCHOR_WAIT_MS + 200);
    expect(heading(STEP_2)).toBeInTheDocument();
  });

  it("reorders step 1 when the sidebar is collapsed and updates when expanded", async () => {
    env.open = false;
    const view = await start();
    const collapsedTerms = screen.getAllByRole("term").map((el) => el.textContent);
    expect(collapsedTerms).toEqual(["Inbox", "Chat", "New issue"]);
    expect(screen.getByText("Expand the sidebar, at the top")).toBeInTheDocument();

    env.open = true;
    view.rerender(<LayoutTour />);
    const expandedTerms = screen.getAllByRole("term").map((el) => el.textContent);
    expect(expandedTerms).toEqual(["New issue", "Inbox", "Chat"]);
    expect(screen.getByText("Works from any page")).toBeInTheDocument();
  });

  it("includes the quota row in step 2 only when the quota icon is visible", async () => {
    const dock = document.querySelector<HTMLElement>('[data-tour-anchor="agents"]')!;
    const trigger = document.createElement("button");
    trigger.dataset.slot = "runtime-quota-trigger";
    dock.append(trigger);

    await start();
    await click("Next");
    const terms = screen.getAllByRole("term").map((el) => el.textContent);
    expect(terms).toEqual(["Agents & squads", "Runtimes", "Analytics", "Runtime quota", "Settings"]);
    expect(screen.getByText("See what's left")).toBeInTheDocument();
  });

  it("shows one card in a narrow window, once the corner is free", async () => {
    env.compact = true;
    useSessionPromptStore.getState().claimCorner("star");
    await start();
    expect(heading("A new look")).not.toBeInTheDocument();
    useSessionPromptStore.getState().releaseCorner("star");
    await wait(LAYOUT_TOUR_RETRY_MS);
    expect(heading("A new look")).toBeInTheDocument();
    expect(screen.getByText(/at the top left to open the sidebar/)).toBeInTheDocument();
    expect(screen.getAllByRole("term").map((el) => el.textContent)).toEqual([
      "New issue",
      "Inbox",
      "Agents & squads",
      "Issue board",
    ]);
    expect(screen.getByText(/Prefer the classic layout/)).toBeInTheDocument();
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

  it("ships clean, icon-description-free tour copy across every locale", () => {
    const forbiddenIconProse = /two-robot|two-person|两个机器人|兩個機器人|双人图标|雙人圖示|2つのロボット|2人のアイコン|두 로봇|두 사람|dos robots|dos personas|deux robots|deux personnes|dois robôs|duas pessoas|двух роботов|двух людей/i;
    for (const [locale, bundle] of Object.entries(RESOURCES)) {
      const tour = (bundle.layout as { layout_tour: Record<string, unknown> }).layout_tour;
      const serialized = JSON.stringify(tour);
      expect(serialized, `${locale} must not describe icons in prose`).not.toMatch(forbiddenIconProse);
      expect(serialized, `${locale} must not have extra space after CJK period`).not.toContain("。 ");
    }
  });
});
