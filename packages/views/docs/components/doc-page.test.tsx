import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { forwardRef, useImperativeHandle } from "react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { useDocDraftStore } from "@multica/core/docs";
import { getShortcutPlatform } from "@multica/core/shortcuts";
import type { Doc } from "@multica/core/types";
import { MAX_MARKDOWN_CHARS } from "../../rich-content/markdown-limit";
import {
  ScrollRestorationProvider,
  type ScrollRestorationAdapter,
} from "../../platform/scroll-restoration";
import { DocPage } from "./doc-page";
import enDocs from "../../locales/en/docs.json";
import enEditor from "../../locales/en/editor.json";
import enIssues from "../../locales/en/issues.json";

// Until an editor shows the doc, the page stands in a readonly copy of it.
const { apiMock, live, collabState, editorProps, toastError, composerFocusCalls } = vi.hoisted(() => ({
  editorProps: { selectionAction: undefined as undefined | { onSelect: () => boolean | void } },
  toastError: vi.fn(),
  composerFocusCalls: [] as string[],
  apiMock: {
    getDoc: vi.fn(), listDocTree: vi.fn(),
    listDocComments: vi.fn(), listDocTaskRuns: vi.fn(), listMembers: vi.fn(), listAgents: vi.fn(),
  },
  live: { answer: undefined as unknown },
  collabState: { value: { mode: "checking" } as Record<string, unknown> },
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
vi.mock("sonner", () => ({ toast: { error: toastError, success: vi.fn() } }));
vi.mock("../../editor", () => ({
  ContentEditor: forwardRef<unknown, {
    value?: string;
    placeholder?: string;
    onUpdate?: (value: string) => void;
    selectionAction?: { onSelect: () => boolean | void };
  }>(function ContentEditor({ value = "", placeholder, onUpdate, selectionAction }, ref) {
    useImperativeHandle(ref, () => ({
      getMarkdown: () => value,
      clearContent: () => {},
      focus: () => composerFocusCalls.push(placeholder ?? ""),
    }));
    if (selectionAction) {
      editorProps.selectionAction = selectionAction;
      return (
        <>
          <textarea aria-label="Body" value={value} onChange={(event) => onUpdate?.(event.target.value)} />
          <div className="ProseMirror" contentEditable suppressContentEditableWarning data-testid="prose">
            <p>{value}</p>
          </div>
        </>
      );
    }
    return <textarea aria-label={placeholder ?? "Editor"} defaultValue={value} onChange={(e) => onUpdate?.(e.target.value)} />;
  }),
  ReadonlyContent: ({ content }: { content: string }) => <div data-testid="readonly">{content}</div>,
  useEditorUpload: () => ({ uploadWithToast: vi.fn() }),
}));
// The live session is still connecting by default: no editor yet.
vi.mock("./use-doc-collab", () => ({ useDocCollab: () => collabState.value }));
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
  visibility: "workspace",
  ownerId: null,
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
  composerFocusCalls.length = 0;
  useDocDraftStore.getState().clearDraft();
  qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  live.answer = { enabled: true, token: "t", document: "doc:runbook", expiresAt: "" };
  collabState.value = { mode: "checking" };
  apiMock.listDocTree.mockResolvedValue({ folders: [], docs: [doc] });
  apiMock.listDocComments.mockResolvedValue([]);
  apiMock.listDocTaskRuns.mockResolvedValue([]);
  apiMock.listMembers.mockResolvedValue([]);
  apiMock.listAgents.mockResolvedValue([]);
});
afterEach(() => { cleanup(); qc.clear(); });

function mount(content: string, children = <DocPage docId={doc.id} />) {
  apiMock.getDoc.mockResolvedValue({ ...doc, content });
  return render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { docs: enDocs, editor: enEditor, issues: enIssues } }}>
        {children}
      </I18nProvider>
    </QueryClientProvider>,
  );
}

it("refuses to start a discussion on a selection longer than the server accepts", async () => {
  collabState.value = { mode: "solo" };
  mount(`Steps ${"x".repeat(4100)}`);
  const paragraph = (await screen.findByTestId("prose")).querySelector("p")!;
  const select = (length: number) => {
    const range = document.createRange();
    range.setStart(paragraph.firstChild!, 0);
    range.setEnd(paragraph.firstChild!, length);
    window.getSelection()!.removeAllRanges();
    window.getSelection()!.addRange(range);
    return editorProps.selectionAction!.onSelect();
  };

  expect(select(4001)).toBe(false);
  expect(toastError).toHaveBeenCalledWith("Select up to 4000 characters at a time.");

  toastError.mockClear();
  expect(select(4000)).toBe(true);
  expect(toastError).not.toHaveBeenCalled();
});

it("shows the doc readonly until its editor does", async () => {
  mount("Steps");
  expect(await screen.findByTestId("readonly")).toHaveTextContent("Steps");
});

it("shows a doc too long to format as loading lines, not its raw text", async () => {
  const { container } = mount(`Steps ${"x".repeat(MAX_MARKDOWN_CHARS)}`);
  await screen.findByDisplayValue("Release runbook");
  expect(screen.queryByTestId("readonly")).toBeNull();
  expect(container.querySelector("[data-slot=skeleton]")).not.toBeNull();
});

it("restores the document body scroll position when an opted-in tab remounts", async () => {
  let savedTop = 0;
  const adapter: ScrollRestorationAdapter = {
    get: (key) => key === "doc-body" ? { top: savedTop, height: 2000 } : undefined,
    registerScrollRoot: (key, element) => {
      expect(key).toBe("doc-body");
      return () => {
        savedTop = element.scrollTop;
      };
    },
  };
  const page = (
    <ScrollRestorationProvider adapter={adapter}>
      <DocPage docId={doc.id} restoreScroll />
    </ScrollRestorationProvider>
  );
  const scrollRoot = '[data-tab-scroll-root="doc-body"]';
  const first = mount(doc.content, page);
  await screen.findByTestId("readonly");
  const body = first.container.querySelector<HTMLElement>(scrollRoot);
  if (!body) throw new Error("Expected the document body scroll root");
  body.scrollTop = 420;
  first.unmount();

  const reopened = mount(doc.content, page);
  await screen.findByTestId("readonly");
  expect(reopened.container.querySelector<HTMLElement>(scrollRoot)?.scrollTop).toBe(420);
});

it("leaves document scrolling alone without an opt-in", async () => {
  const get = vi.fn();
  const { container } = mount(
    doc.content,
    <ScrollRestorationProvider adapter={{ get }}>
      <DocPage docId={doc.id} />
    </ScrollRestorationProvider>,
  );

  await screen.findByTestId("readonly");
  expect(container.querySelector('[data-tab-scroll-root="doc-body"]')).toBeNull();
  expect(get).not.toHaveBeenCalled();
});

it("renders collaborator avatar rings as circular inline-flex wrappers without stretching", async () => {
  collabState.value = {
    mode: "live",
    ready: false,
    synced: true,
    connected: true,
    slow: false,
    generation: 1,
    collaboration: {},
    locate: () => null,
    watchCarets: () => () => {},
    collaborators: Array.from({ length: 6 }, (_, i) => ({
      key: i + 1,
      id: `user-${i + 1}`,
      kind: "member",
      name: `Member ${i + 1}`,
      color: "#059669",
      editing: true,
    })),
  };

  const { container } = mount(doc.content);
  const stack = await screen.findByLabelText("Editing now");
  expect(stack.className).toContain("items-center");

  const rings = container.querySelectorAll<HTMLElement>("[data-collaborator]");
  expect(rings).toHaveLength(5);
  for (const ring of rings) {
    expect(ring.className).toContain("inline-flex");
    expect(ring.className).toContain("rounded-full");
    expect(ring.className).toContain("ring-2");
  }

  const overflow = container.querySelector<HTMLElement>("[data-collaborators-more]");
  expect(overflow).not.toBeNull();
  expect(overflow?.className).toContain("inline-flex");
  expect(overflow?.className).toContain("h-4");
  expect(overflow?.className).toContain("min-w-4");
  expect(overflow?.textContent).toBe("+1");
  expect(screen.queryByText("Live")).toBeNull();
});

it("stays quiet in the header when live editing is connected and alone", async () => {
  collabState.value = {
    mode: "live",
    ready: true,
    synced: true,
    connected: true,
    slow: false,
    generation: 1,
    collaboration: {},
    locate: () => null,
    watchCarets: () => () => {},
    collaborators: [],
  };

  const { container } = mount(doc.content);
  await screen.findByDisplayValue("Release runbook");
  expect(container.querySelector('[data-doc-mode="live"]')).not.toBeNull();
  expect(screen.queryByText("Live")).toBeNull();
  expect(screen.queryByRole("status")).toBeNull();
});

it("still announces reconnecting and slow initial connection states in live mode", async () => {
  collabState.value = {
    mode: "live",
    ready: true,
    synced: true,
    connected: false,
    slow: false,
    generation: 1,
    collaboration: {},
    locate: () => null,
    watchCarets: () => () => {},
    collaborators: [],
  };

  const first = mount(doc.content);
  expect(await screen.findByText("Reconnecting...")).toBeTruthy();
  expect(first.container.querySelector("[data-doc-mode]")).toBeNull();
  first.unmount();

  collabState.value = {
    mode: "live",
    ready: false,
    synced: false,
    connected: false,
    slow: true,
    generation: 1,
    collaboration: {},
    locate: () => null,
    watchCarets: () => () => {},
    collaborators: [],
  };

  mount(doc.content);
  expect(await screen.findByText("Connecting...")).toBeTruthy();
});

it("shows Saved and data-doc-mode=solo when editing solo", async () => {
  live.answer = { enabled: false };
  collabState.value = { mode: "solo" };

  const { container } = mount(doc.content);
  expect(await screen.findByText("Saved")).toBeTruthy();
  expect(container.querySelector('[data-doc-mode="solo"]')).not.toBeNull();
});

it("auto-focuses the docked composer when opening an empty comments panel and leaves focus alone when open comments exist", async () => {
  live.answer = { enabled: false };
  collabState.value = { mode: "solo" };

  mount(doc.content);
  await screen.findByTestId("prose");

  fireEvent.click(screen.getByRole("button", { name: "Comments" }));
  await screen.findByRole("complementary", { name: "Comments" });
  expect(composerFocusCalls).toContain("Comment on this doc, or @ someone...");

  cleanup();
  composerFocusCalls.length = 0;
  apiMock.listDocComments.mockResolvedValue([
    {
      id: "c-doc",
      docId: doc.id,
      parentId: null,
      authorType: "member",
      authorId: "reviewer",
      content: "Whole doc feedback",
      anchorQuote: "",
      anchorPrefix: "",
      anchorSuffix: "",
      resolvedAt: null,
      resolvedByType: null,
      resolvedById: null,
      createdAt: "2026-11-18T00:00:00Z",
      updatedAt: "2026-11-18T00:00:00Z",
    },
  ]);

  mount(doc.content);
  await screen.findByRole("button", { name: /Comments/ });
  await waitFor(() => expect(screen.getByRole("button", { name: /Comments/ }).textContent).toContain("1"));

  fireEvent.click(screen.getByRole("button", { name: /Comments/ }));
  const card = await screen.findByRole("group", { name: "Document comment" });
  expect(card.textContent).toContain("Whole doc feedback");
  expect(screen.queryByText("Text changed")).toBeNull();
  expect(composerFocusCalls).toHaveLength(0);
});

it("handles Mod+Alt+M to open the doc-level composer without a selection and attach a quote with a selection", async () => {
  live.answer = { enabled: false };
  collabState.value = { mode: "solo" };

  mount("Release steps for Q2");
  const paragraph = (await screen.findByTestId("prose")).querySelector("p")!;
  window.getSelection()!.removeAllRanges();

  const primaryMod = getShortcutPlatform() === "macos" ? { metaKey: true } : { ctrlKey: true };

  // Without selection: opens panel and focuses document-level composer.
  fireEvent.keyDown(window, { key: "m", code: "KeyM", ...primaryMod, altKey: true });
  await screen.findByRole("complementary", { name: "Comments" });
  expect(screen.getByRole("textbox", { name: "Comment on this doc, or @ someone..." })).toBeTruthy();
  expect(composerFocusCalls.at(-1)).toBe("Comment on this doc, or @ someone...");

  // With selection inside the doc body: attaches the selected text to the same bottom composer.
  const range = document.createRange();
  range.setStart(paragraph.firstChild!, 0);
  range.setEnd(paragraph.firstChild!, "Release steps".length);
  window.getSelection()!.removeAllRanges();
  window.getSelection()!.addRange(range);

  fireEvent.keyDown(window, { key: "m", code: "KeyM", ...primaryMod, altKey: true });
  await waitFor(() => expect(screen.getByText("Release steps")).toBeTruthy());
  expect(screen.getByRole("textbox", { name: "Add a comment, or @ someone..." })).toBeTruthy();
});
