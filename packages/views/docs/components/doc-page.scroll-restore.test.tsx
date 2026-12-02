import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { useDocDraftStore } from "@multica/core/docs";
import type { Doc } from "@multica/core/types";
import { MAX_MARKDOWN_CHARS } from "../../rich-content/markdown-limit";
import { DocPage } from "./doc-page";
import { ScrollRestorationProvider, type ScrollRestorationAdapter } from "../../platform";
import enDocs from "../../locales/en/docs.json";
import enEditor from "../../locales/en/editor.json";
import enIssues from "../../locales/en/issues.json";

// Desktop remounts the page when its tab is switched away and back. The page
// must mark its scroller for capture and put the reader back where they were.
const { apiMock, live, collab } = vi.hoisted(() => ({
  apiMock: {
    getDoc: vi.fn(), updateDoc: vi.fn(), listDocTree: vi.fn(),
    listDocComments: vi.fn(), listMembers: vi.fn(), listAgents: vi.fn(),
  },
  live: { answer: undefined as unknown },
  // The session's mode, switchable mid-test: "checking" while it connects,
  // "live" with a generation once its editor can show the doc.
  collab: {
    mode: "solo" as "solo" | "checking" | number,
    listeners: new Set<() => void>(),
    set(mode: "solo" | "checking" | number) {
      collab.mode = mode;
      collab.listeners.forEach((fn) => fn());
    },
  },
}));
vi.mock("@multica/core/api", () => ({ api: apiMock, ApiError: class extends Error {} }));
vi.mock("@multica/core/hooks", async (original) => ({
  ...await original<object>(), useWorkspaceId: () => "review-ws",
}));
vi.mock("@multica/core/platform", async (original) => ({
  ...await original<object>(), getCurrentWsId: () => "review-ws",
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign(vi.fn(), { getState: () => ({ user: { id: "reviewer" } }) }),
}));
vi.mock("@multica/core/paths", async (original) => ({
  ...await original<object>(), useWorkspacePaths: () => ({
    docs: () => "/review/docs", docDetail: (id: string) => `/review/docs/${id}`,
    docFolder: (id: string) => `/review/docs/folders/${id}`,
    docHistory: (id: string) => `/review/docs/${id}/history`,
  }),
}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "Reviewer" }),
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({ pathname: "/review/docs/runbook", push: vi.fn(), getShareableUrl: (path: string) => path, searchParams: new URLSearchParams() }),
  AppLink: ({ children, href, className }: { children: React.ReactNode; href: string; className?: string }) => (
    <a href={href} className={className}>{children}</a>
  ),
}));
vi.mock("../../editor", async () => {
  const { useEffect } = await import("react");
  return {
  ContentEditor: ({ value, onUpdate, onReady }: { value?: string; onUpdate?: (value: string) => void; onReady?: () => void }) => {
    useEffect(() => onReady?.(), [onReady]);
    return <textarea aria-label="Body" value={value ?? "live body"} onChange={(event) => onUpdate?.(event.target.value)} />;
  },
  ReadonlyContent: ({ content }: { content: string }) => <div>{content}</div>,
  useEditorUpload: () => ({ uploadWithToast: vi.fn() }),
  };
});
// The editor's session takes the prefetched answer; the page then edits solo
// (as after a connect timeout), which renders the plain body.
vi.mock("./use-doc-collab", async () => {
  const { useSyncExternalStore } = await import("react");
  const subscribe = (fn: () => void) => {
    collab.listeners.add(fn);
    return () => collab.listeners.delete(fn);
  };
  return {
    useDocCollab: () => {
      live.answer = undefined;
      const mode = useSyncExternalStore(subscribe, () => collab.mode);
      if (typeof mode !== "number") return { mode };
      return {
        mode: "live", ready: true, synced: true, connected: true, slow: false,
        collaboration: {}, collaborators: [], generation: mode,
        locate: () => null, watchCarets: () => () => {},
      };
    },
  };
});
vi.mock("@multica/core/realtime", () => ({ useWS: () => ({ collabUrl: "ws://collab.test/collab" }) }));
vi.mock("./doc-live-session", () => ({
  liveEditingOff: new Set(),
  peekDocLive: () => live.answer,
  findDocSession: () => undefined,
  prefetchDocLive: () => new Promise(() => {}),
}));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));
vi.mock("../../layout/breadcrumb-header", () => ({
  BreadcrumbHeader: ({ actions }: { actions?: React.ReactNode }) => <header>{actions}</header>,
}));

const doc: Doc = {
  id: "runbook",
  workspaceId: "review-ws",
  folderId: null,
  title: "Release runbook",
  content: "Steps",
  revision: 1,
  versionCount: 1,
  createdByType: "member",
  createdById: "reviewer",
  updatedByType: "member",
  updatedById: "reviewer",
  createdAt: "2026-11-18T00:00:00Z",
  updatedAt: "2026-11-18T00:00:00Z",
};
let qc: QueryClient;
beforeEach(() => {
  vi.clearAllMocks();
  collab.mode = "solo";
  useDocDraftStore.getState().clearDraft();
  qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  live.answer = { enabled: true, token: "t", document: "doc:runbook", expiresAt: "" };
  apiMock.getDoc.mockResolvedValue(doc);
  apiMock.listDocTree.mockResolvedValue({ folders: [], docs: [doc] });
  apiMock.listDocComments.mockResolvedValue([]);
  apiMock.listMembers.mockResolvedValue([]);
  apiMock.listAgents.mockResolvedValue([]);
});
afterEach(() => { cleanup(); qc.clear(); });

function mount(scroll: ScrollRestorationAdapter, content = doc.content) {
  apiMock.getDoc.mockResolvedValue({ ...doc, content });
  return render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { docs: enDocs, editor: enEditor, issues: enIssues } }}>
        <ScrollRestorationProvider adapter={scroll}>
          <DocPage docId="runbook" />
        </ScrollRestorationProvider>
      </I18nProvider>
    </QueryClientProvider>,
  );
}

it("marks the doc's scroller for capture and restores its saved offset", async () => {
  mount({ get: (key) => (key === "doc:runbook" ? { top: 480, height: 1600 } : undefined) });
  const scroller = (await screen.findByLabelText("Body")).closest<HTMLElement>("[data-tab-scroll-root]")!;
  expect(scroller.getAttribute("data-tab-scroll-root")).toBe("doc:runbook");
  expect(scroller.scrollTop).toBe(480);
});

it("starts at the top when nothing was saved", async () => {
  mount({ get: () => undefined });
  const scroller = (await screen.findByLabelText("Body")).closest<HTMLElement>("[data-tab-scroll-root]")!;
  expect(scroller.scrollTop).toBe(0);
});

// A doc too long to format shows short loading lines until its editor is
// ready, which can take longer than a restore holds the offset.
const longDoc = `Steps ${"x".repeat(MAX_MARKDOWN_CHARS)}`;
const saved = { get: (key: string) => (key === "doc:runbook" ? { top: 480, height: 1600 } : undefined) };

async function waitForLoadingLines() {
  const title = await screen.findByDisplayValue("Release runbook");
  return title.closest<HTMLElement>(".overflow-auto")!;
}

it("waits for a slow body before restoring, and keeps the saved offset meanwhile", async () => {
  collab.mode = "checking";
  vi.useFakeTimers({ toFake: ["requestAnimationFrame", "cancelAnimationFrame", "performance"] });
  try {
    mount(saved, longDoc);
    const scroller = await waitForLoadingLines();
    // Unmarked: a tab switch now does not overwrite the saved offset.
    expect(scroller.hasAttribute("data-tab-scroll-root")).toBe(false);
    expect(scroller.scrollTop).toBe(0);
    act(() => vi.advanceTimersByTime(2000));
    act(() => collab.set("solo"));
    expect(scroller.getAttribute("data-tab-scroll-root")).toBe("doc:runbook");
    expect(scroller.scrollTop).toBe(480);
  } finally {
    vi.useRealTimers();
  }
});

it("leaves the reader where they are when they scroll before the body lands", async () => {
  collab.mode = "checking";
  mount(saved, longDoc);
  const scroller = await waitForLoadingLines();
  fireEvent.wheel(scroller);
  act(() => collab.set("solo"));
  expect(scroller.getAttribute("data-tab-scroll-root")).toBe("doc:runbook");
  expect(scroller.scrollTop).toBe(0);
});

it("keeps the reader's place when a rebuilt live session shows loading lines again", async () => {
  const store: Record<string, { top: number; height: number }> = {};
  const unmarked = vi.fn();
  // Desktop's capture on a tab switch reads every marked scroller.
  const switchAway = () => {
    const el = document.querySelector<HTMLElement>("[data-tab-scroll-root]");
    if (!el) return unmarked();
    store[el.getAttribute("data-tab-scroll-root")!] = { top: el.scrollTop, height: el.scrollHeight };
  };
  collab.mode = 1;
  const first = mount({ get: (key) => store[key] }, longDoc);
  const body = await screen.findByLabelText("Body");
  const scroller = body.closest<HTMLElement>("[data-tab-scroll-root]")!;
  scroller.scrollTop = 900;
  fireEvent.scroll(scroller);
  // The live session is rebuilt: loading lines stand in until its new editor.
  act(() => collab.set("checking"));
  expect(screen.queryByLabelText("Body")).toBeNull();
  expect(scroller.scrollTop).toBe(900);
  expect((scroller.firstElementChild as HTMLElement).style.minHeight).toBe("900px");
  switchAway();
  expect(unmarked).not.toHaveBeenCalled();
  expect(store["doc:runbook"]?.top).toBe(900);
  first.unmount();
  // Switching back remounts the page; the session comes back.
  act(() => collab.set(2));
  live.answer = { enabled: true, token: "t", document: "doc:runbook", expiresAt: "" };
  mount({ get: (key) => store[key] }, longDoc);
  const again = (await screen.findByLabelText("Body")).closest<HTMLElement>("[data-tab-scroll-root]")!;
  expect(again.scrollTop).toBe(900);
});

it("keeps the reader's place when a rebuilt session's body comes back in the same page", async () => {
  collab.mode = 1;
  mount({ get: () => undefined }, longDoc);
  const scroller = (await screen.findByLabelText("Body")).closest<HTMLElement>("[data-tab-scroll-root]")!;
  scroller.scrollTop = 700;
  fireEvent.scroll(scroller);
  act(() => collab.set("checking"));
  act(() => collab.set(2));
  await screen.findByLabelText("Body");
  expect(scroller.scrollTop).toBe(700);
  expect((scroller.firstElementChild as HTMLElement).style.minHeight).toBe("");
});
