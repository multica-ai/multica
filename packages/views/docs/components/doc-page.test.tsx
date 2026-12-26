import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { forwardRef, useImperativeHandle, useRef, useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { docKeys, useDocDraftStore } from "@multica/core/docs";
import { getShortcutPlatform, isReservedShortcut } from "@multica/core/shortcuts";
import type { Doc } from "@multica/core/types";
import { MAX_MARKDOWN_CHARS } from "../../rich-content/markdown-limit";
import {
  ScrollRestorationProvider,
  type ScrollRestorationAdapter,
} from "../../platform/scroll-restoration";
import { DOC_COMMENT_SHORTCUT, DocPage } from "./doc-page";
import enDocs from "../../locales/en/docs.json";
import enCommon from "../../locales/en/common.json";
import enEditor from "../../locales/en/editor.json";
import enIssues from "../../locales/en/issues.json";

// Until an editor shows the doc, the page stands in a readonly copy of it.
const { apiMock, ApiError, live, collabState, editorProps, editorMode, liveEditingOff, toastError, composerFocusCalls, navMock } = vi.hoisted(() => {
  class ApiError extends Error {
    constructor(
      message: string,
      public status: number,
      public statusText = "",
      public body?: unknown,
    ) {
      super(message);
    }
  }
  return {
    ApiError,
    editorProps: {
      selectionAction: undefined as undefined | { onSelect: () => boolean | void },
      docIssueCreate: undefined as undefined | { docId: string; docTitle: string },
    },
    editorMode: { buffered: false, consumeLiveAnswerOnCollab: false },
    liveEditingOff: new Set<string>(),
    toastError: vi.fn(),
    composerFocusCalls: [] as string[],
    navMock: {
      pathname: "/review/docs/runbook",
      hash: "",
      push: vi.fn(),
      getShareableUrl: (path: string) => `https://app.multica.ai${path}`,
      searchParams: new URLSearchParams(),
      openInNewTab: undefined as
        | undefined
        | ((path: string, title?: string, opts?: { activate?: boolean }) => void),
      openDocInNewWindow: undefined as
        | undefined
        | ((path: string, title: string) => void),
      openInDesktop: undefined as undefined | ((path: string) => void),
    },
    apiMock: {
      getDoc: vi.fn(), createDoc: vi.fn(), updateDoc: vi.fn(), deleteDoc: vi.fn(), listDocTree: vi.fn(),
      listDocVersions: vi.fn(), getDocVersion: vi.fn(),
      listDocComments: vi.fn(), createDocComment: vi.fn(), listDocTaskRuns: vi.fn(), listMembers: vi.fn(), listAgents: vi.fn(),
    },
    live: { answer: undefined as unknown },
    collabState: { value: { mode: "checking" } as Record<string, unknown> },
  };
});
vi.mock("@multica/core/api", () => ({ api: apiMock, ApiError }));
vi.mock("@multica/core/hooks", async (original) => ({
  ...await original<object>(), useWorkspaceId: () => "review-ws",
}));
vi.mock("@multica/core/platform", async (original) => ({
  ...await original<object>(), getCurrentWsId: () => "review-ws",
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign(
    vi.fn((selector?: (state: { user: { id: string } }) => unknown) =>
      typeof selector === "function" ? selector({ user: { id: "reviewer" } }) : undefined,
    ),
    { getState: () => ({ user: { id: "reviewer" } }) },
  ),
}));
vi.mock("@multica/core/paths", async (original) => ({
  ...await original<object>(), useWorkspacePaths: () => ({
    docs: () => "/review/docs", docDetail: (id: string) => `/review/docs/${id}`,
    docFolder: (id: string) => `/review/docs/folders/${id}`,
    docHistory: (id: string) => `/review/docs/${id}/history`,
  }),
}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "Reviewer", isActorLoading: () => false }),
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => navMock,
  AppLink: ({ children, href, className }: { children: React.ReactNode; href: string; className?: string }) => (
    <a href={href} className={className}>{children}</a>
  ),
}));
vi.mock("sonner", () => ({ toast: { error: toastError, success: vi.fn() } }));
vi.mock("../../editor", () => ({
  ContentEditor: forwardRef<unknown, {
    value?: string;
    defaultValue?: string;
    placeholder?: string;
    onUpdate?: (value: string) => void;
    selectionAction?: { onSelect: () => boolean | void };
    docIssueCreate?: { docId: string; docTitle: string };
  }>(function ContentEditor({ value, defaultValue = "", placeholder, onUpdate, selectionAction, docIssueCreate }, ref) {
    if (docIssueCreate) editorProps.docIssueCreate = docIssueCreate;
    const [text, setText] = useState(value ?? defaultValue);
    const pending = useRef<string | null>(null);
    const current = !editorMode.buffered && value !== undefined ? value : text;
    useImperativeHandle(ref, () => ({
      getMarkdown: () => current,
      clearContent: () => setText(""),
      focus: () => composerFocusCalls.push(placeholder ?? ""),
      flushPendingUpdate: () => {
        const md = pending.current;
        pending.current = null;
        return md;
      },
    }));
    if (editorMode.buffered) {
      return (
        <textarea
          aria-label="Body"
          value={text}
          onChange={(event) => {
            pending.current = event.target.value;
            setText(event.target.value);
          }}
          onBlur={() => {
            if (pending.current === null) return;
            onUpdate?.(pending.current);
            pending.current = null;
          }}
        />
      );
    }
    if (selectionAction) {
      editorProps.selectionAction = selectionAction;
      return (
        <>
          <textarea aria-label="Body" value={current} onChange={(event) => onUpdate?.(event.target.value)} />
          <div className="ProseMirror" contentEditable suppressContentEditableWarning data-testid="prose">
            {current.split("\n\n").map((para, idx) => (
              <p key={idx}>{para}</p>
            ))}
          </div>
        </>
      );
    }
    return (
      <textarea
        aria-label={placeholder ?? "Editor"}
        value={current}
        onChange={(e) => {
          setText(e.target.value);
          onUpdate?.(e.target.value);
        }}
      />
    );
  }),
  ReadonlyContent: ({ content }: { content: string }) => <div data-testid="readonly">{content}</div>,
  useEditorUpload: () => ({ uploadWithToast: vi.fn() }),
}));
// The live session is still connecting by default: no editor yet.
vi.mock("./use-doc-collab", () => ({
  useDocCollab: () => {
    if (editorMode.consumeLiveAnswerOnCollab) live.answer = undefined;
    return collabState.value;
  },
}));
vi.mock("@multica/core/realtime", () => ({ useWS: () => ({ collabUrl: "ws://collab.test/collab" }) }));
vi.mock("./doc-live-session", () => ({
  liveEditingOff,
  peekDocLive: () => live.answer,
  findDocSession: () => undefined,
  prefetchDocLive: () =>
    liveEditingOff.size > 0 ? Promise.resolve({ enabled: false }) : new Promise(() => {}),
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
  navMock.pathname = "/review/docs/runbook";
  navMock.hash = "";
  navMock.openInNewTab = undefined;
  navMock.openDocInNewWindow = undefined;
  navMock.openInDesktop = undefined;
  composerFocusCalls.length = 0;
  editorMode.buffered = false;
  editorMode.consumeLiveAnswerOnCollab = false;
  liveEditingOff.clear();
  useDocDraftStore.getState().clearDraft();
  qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  live.answer = { enabled: true, token: "t", document: "doc:runbook", expiresAt: "" };
  collabState.value = { mode: "checking" };
  apiMock.listDocTree.mockResolvedValue({ folders: [], docs: [doc] });
  apiMock.listDocComments.mockResolvedValue([]);
  apiMock.listDocTaskRuns.mockResolvedValue([]);
  apiMock.listMembers.mockResolvedValue([]);
  apiMock.listAgents.mockResolvedValue([]);
});
afterEach(() => { vi.useRealTimers(); cleanup(); qc.clear(); });

function mount(content: string, children = <DocPage docId={doc.id} />) {
  apiMock.getDoc.mockResolvedValue({ ...doc, content });
  return render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { common: enCommon, docs: enDocs, editor: enEditor, issues: enIssues } }}>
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

it("keeps a private doc's title out of issues created from it", async () => {
  collabState.value = { mode: "solo" };
  mount("Steps");
  await screen.findByTestId("prose");
  expect(editorProps.docIssueCreate).toEqual({ docId: "runbook", docTitle: "Release runbook" });

  act(() => {
    qc.setQueryData<Doc>(docKeys.detail("review-ws", doc.id), (old) => ({ ...old!, visibility: "private", ownerId: "reviewer" }));
  });
  await waitFor(() =>
    expect(editorProps.docIssueCreate).toEqual({ docId: "runbook", docTitle: "Private doc" }),
  );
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

it("uses a shortcut chord that is unreserved across all platforms and runtimes", () => {
  for (const platform of ["macos", "windows", "linux"] as const) {
    for (const runtime of ["web", "desktop"] as const) {
      expect(isReservedShortcut(DOC_COMMENT_SHORTCUT, platform, runtime)).toBe(false);
    }
  }
});

it("handles Mod+Shift+M to open the doc-level composer, attach a selection, and clear a stale quote when pressed with no selection", async () => {
  live.answer = { enabled: false };
  collabState.value = { mode: "solo" };

  mount("Alpha details for Q2");
  const paragraph = (await screen.findByTestId("prose")).querySelector("p")!;
  window.getSelection()!.removeAllRanges();
  const primaryMod = getShortcutPlatform() === "macos" ? { metaKey: true } : { ctrlKey: true };

  // Without selection: opens panel and focuses document-level composer.
  fireEvent.keyDown(window, { key: "m", code: "KeyM", ...primaryMod, shiftKey: true });
  await screen.findByRole("complementary", { name: "Comments" });
  expect(screen.getByRole("textbox", { name: "Comment on this doc, or @ someone..." })).toBeTruthy();
  expect(composerFocusCalls.at(-1)).toBe("Comment on this doc, or @ someone...");

  // With selection inside the doc body: attaches Alpha to the same bottom composer.
  const range = document.createRange();
  range.setStart(paragraph.firstChild!, 0);
  range.setEnd(paragraph.firstChild!, "Alpha".length);
  window.getSelection()!.removeAllRanges();
  window.getSelection()!.addRange(range);

  fireEvent.keyDown(window, { key: "m", code: "KeyM", ...primaryMod, shiftKey: true });
  await waitFor(() => expect(screen.getByText("Alpha")).toBeTruthy());
  const quotedBox = screen.getByRole("textbox", { name: "Add a comment, or @ someone..." });
  fireEvent.change(quotedBox, { target: { value: "Keep this draft text" } });

  // Clearing the selection and pressing Mod+Shift+M again clears the stale Alpha quote while keeping draft text.
  window.getSelection()!.removeAllRanges();
  fireEvent.keyDown(window, { key: "m", code: "KeyM", ...primaryMod, shiftKey: true });
  await waitFor(() => expect(screen.queryByRole("button", { name: "Remove quote" })).toBeNull());
  const docBox = screen.getByRole("textbox", { name: "Comment on this doc, or @ someone..." });
  expect((docBox as HTMLTextAreaElement).value).toBe("Keep this draft text");
});

it("keeps a newer Beta selection quote when an earlier comment request finishes in flight", async () => {
  live.answer = { enabled: false };
  collabState.value = { mode: "solo" };
  let finishFirst!: (value: unknown) => void;
  apiMock.createDocComment
    .mockReturnValueOnce(new Promise((resolve) => { finishFirst = resolve; }))
    .mockResolvedValueOnce({
      id: "c-beta", docId: doc.id, parentId: null, authorType: "member", authorId: "reviewer",
      content: "Second on Beta", anchorQuote: "Beta", anchorPrefix: "", anchorSuffix: "",
      resolvedAt: null, resolvedByType: null, resolvedById: null,
      createdAt: "2026-11-18T00:01:00Z", updatedAt: "2026-11-18T00:01:00Z",
    });

  mount("Alpha paragraph\n\nBeta paragraph");
  const paragraphs = (await screen.findByTestId("prose")).querySelectorAll("p");
  const selectWord = (p: Element, word: string) => {
    const range = document.createRange();
    range.setStart(p.firstChild!, 0);
    range.setEnd(p.firstChild!, word.length);
    window.getSelection()!.removeAllRanges();
    window.getSelection()!.addRange(range);
    act(() => {
      editorProps.selectionAction!.onSelect();
    });
  };

  // Start submitting a comment anchored to Alpha.
  selectWord(paragraphs[0]!, "Alpha");
  const box = await screen.findByRole("textbox", { name: "Add a comment, or @ someone..." });
  fireEvent.change(box, { target: { value: "First on Alpha" } });
  fireEvent.click(screen.getByRole("button", { name: "Comment" }));
  await waitFor(() => expect(apiMock.createDocComment).toHaveBeenCalledTimes(1));

  // While the first request is still pending, user edits draft text and selects Beta.
  fireEvent.change(box, { target: { value: "Second on Beta" } });
  selectWord(paragraphs[1]!, "Beta");
  await waitFor(() => expect(screen.getByText("Beta")).toBeTruthy());

  // When the first request resolves, Beta and the second draft must survive intact.
  await act(async () => {
    finishFirst({
      id: "c-alpha", docId: doc.id, parentId: null, authorType: "member", authorId: "reviewer",
      content: "First on Alpha", anchorQuote: "Alpha", anchorPrefix: "", anchorSuffix: "",
      resolvedAt: null, resolvedByType: null, resolvedById: null,
      createdAt: "2026-11-18T00:00:00Z", updatedAt: "2026-11-18T00:00:00Z",
    });
  });

  expect(screen.getByText("Beta")).toBeTruthy();
  expect((box as HTMLTextAreaElement).value).toBe("Second on Beta");

  // Sending the second comment posts it anchored to Beta, not as a doc-level comment.
  fireEvent.click(screen.getByRole("button", { name: "Comment" }));
  await waitFor(() =>
    expect(apiMock.createDocComment).toHaveBeenNthCalledWith(
      2,
      doc.id,
      expect.objectContaining({ content: "Second on Beta", anchorQuote: "Beta" }),
    ),
  );
});

it("repaints the draft highlight when moving selection between identical words in different paragraphs", async () => {
  live.answer = { enabled: false };
  collabState.value = { mode: "solo" };

  // Stub CSS Custom Highlight API in jsdom to inspect the active draft range directly.
  const highlightsMap = new Map<string, { ranges: Range[] }>();
  const origHighlight = globalThis.Highlight;
  const origCss = globalThis.CSS;
  class FakeHighlight {
    ranges: Range[];
    constructor(...ranges: Range[]) { this.ranges = ranges; }
  }
  Object.defineProperty(globalThis, "Highlight", { value: FakeHighlight, configurable: true });
  Object.defineProperty(globalThis, "CSS", { value: { highlights: highlightsMap }, configurable: true });

  try {
    mount("First Apple here\n\nSecond Apple here");
    const paragraphs = (await screen.findByTestId("prose")).querySelectorAll("p");
    const selectAppleIn = (p: Element) => {
      const text = p.firstChild!;
      const idx = (text.textContent ?? "").indexOf("Apple");
      const range = document.createRange();
      range.setStart(text, idx);
      range.setEnd(text, idx + "Apple".length);
      window.getSelection()!.removeAllRanges();
      window.getSelection()!.addRange(range);
      act(() => {
        editorProps.selectionAction!.onSelect();
      });
    };

    selectAppleIn(paragraphs[0]!);
    await waitFor(() => {
      const active = highlightsMap.get("doc-comment-active");
      expect(active?.ranges[0]?.startContainer).toBe(paragraphs[0]!.firstChild);
    });

    // Moving the draft selection to "Apple" in paragraph 2 must repaint immediately.
    selectAppleIn(paragraphs[1]!);
    await waitFor(() => {
      const active = highlightsMap.get("doc-comment-active");
      expect(active?.ranges[0]?.startContainer).toBe(paragraphs[1]!.firstChild);
    });
  } finally {
    // The page clears its highlights as it unmounts.
    cleanup();
    Object.defineProperty(globalThis, "Highlight", { value: origHighlight, configurable: true });
    Object.defineProperty(globalThis, "CSS", { value: origCss, configurable: true });
  }
});

it("renders the doc title as an auto-wrapping textarea that strips pasted newlines and blurs on Enter", async () => {
  collabState.value = { mode: "solo" };
  mount("Steps");

  const title = (await screen.findByRole("textbox", { name: "Title" })) as HTMLTextAreaElement;
  expect(title.tagName).toBe("TEXTAREA");
  expect(title.maxLength).toBe(300);
  expect(title.value).toBe(doc.title);

  // Pasted multi-line text is flattened to a single paragraph.
  fireEvent.change(title, { target: { value: "Line 1\n\nLine 2" } });
  expect(title.value).toBe("Line 1 Line 2");
  expect(title.parentElement?.getAttribute("data-replicated-value")).toBe("Line 1 Line 2");

  // Enter while composing (IME) must not blur; plain Enter blurs without inserting a newline.
  title.focus();
  fireEvent.keyDown(title, { key: "Enter", isComposing: true });
  expect(document.activeElement).toBe(title);

  fireEvent.keyDown(title, { key: "Enter" });
  expect(document.activeElement).not.toBe(title);
});

describe("DocPage live-settle preservation", () => {
  beforeEach(() => {
    editorMode.consumeLiveAnswerOnCollab = true;
    collabState.value = { mode: "solo" };
  });

  it("keeps the editor through a refetch after its session took the prefetched answer", async () => {
    mount(doc.content);
    const body = await screen.findByLabelText("Body");
    apiMock.getDoc.mockResolvedValue({ ...doc, revision: 2, updatedAt: "2026-11-18T01:00:00Z" });
    await act(async () => { await qc.invalidateQueries({ queryKey: docKeys.all("review-ws") }); });
    expect(screen.getByLabelText("Body")).toBe(body);
  });

  it("keeps the editor when a save updates the doc", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    apiMock.updateDoc.mockImplementation(async (_id: string, { content }: { content?: string }) => {
      const saved = { ...doc, content: content ?? doc.content, revision: 2 };
      apiMock.getDoc.mockResolvedValue(saved);
      return saved;
    });
    mount(doc.content);
    const body = await screen.findByLabelText("Body");
    fireEvent.change(body, { target: { value: "Steps, edited" } });
    await act(async () => { await vi.advanceTimersByTimeAsync(2000); });
    await waitFor(() => expect(apiMock.updateDoc).toHaveBeenCalled());
    await waitFor(() => expect(qc.getQueryData<Doc>(docKeys.detail("review-ws", "runbook"))?.revision).toBe(2));
    expect(screen.getByLabelText("Body")).toBe(body);
  });
});

describe("DocPage solo draft persistence (MUL-10424)", () => {
  const storedBody = () => useDocDraftStore.getState().draft.entries["review-ws:runbook"]?.content;

  beforeEach(() => {
    editorMode.buffered = true;
    liveEditingOff.add("ws://collab.test/collab");
    live.answer = undefined;
    collabState.value = { mode: "solo" };
    apiMock.listDocTree.mockResolvedValue({ folders: [], docs: [] });
  });

  it("distinguishes solo editing from a rejected save and counts emoji once", async () => {
    mount("🙂".repeat(65_536));
    const body = await screen.findByLabelText("Body");
    expect(screen.queryByText(/Live co-editing is off/)).toBeNull();
    fireEvent.change(body, { target: { value: "🙂".repeat(65_536) + "a" } });
    fireEvent.blur(body);
    expect(await screen.findByText(/Live co-editing is off/)).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("hands text typed inside the editor's pause to the draft when the page goes away", async () => {
    mount(doc.content);
    fireEvent.change(await screen.findByLabelText("Body"), { target: { value: "Steps and the last words" } });
    expect(storedBody()).toBeUndefined();

    window.dispatchEvent(new Event("pagehide"));

    expect(storedBody()).toBe("Steps and the last words");
  });

  // Safari closes a tab after `beforeunload`, without a `pagehide`.
  it.each([["beforeunload"], ["pagehide"], ["beforeunload", "pagehide"]])("saves text typed inside the editor's pause when the page goes away (%s %s)", async (...events) => {
    mount(doc.content);
    fireEvent.change(await screen.findByLabelText("Body"), { target: { value: "Steps and the last words" } });
    expect(apiMock.updateDoc).not.toHaveBeenCalled();

    for (const type of events) window.dispatchEvent(new Event(type));

    expect(apiMock.updateDoc).toHaveBeenCalledExactlyOnceWith(
      doc.id,
      expect.objectContaining({ content: "Steps and the last words" }),
    );
  });

  it("keeps text typed inside the pause in the backup when the latest copy is loaded after a conflict", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const latest = { ...doc, content: "Steps from another editor", revision: 2 };
    mount(doc.content);
    apiMock.getDoc.mockResolvedValue(latest);
    apiMock.updateDoc.mockRejectedValue(
      new ApiError("Changed", 409, "Conflict", { code: "revision_conflict" }),
    );
    const body = await screen.findByLabelText("Body");
    fireEvent.change(body, { target: { value: "Edit before the conflict" } });
    fireEvent.blur(body);
    await act(async () => { await vi.advanceTimersByTimeAsync(2000); });
    const reload = await screen.findByRole("button", { name: "Reload latest" });

    fireEvent.change(body, { target: { value: "Edit typed after the conflict" } });
    fireEvent.click(reload);

    await waitFor(() => expect(storedBody()).toBe(latest.content));
    expect(useDocDraftStore.getState().draft.entries["review-ws:runbook"]?.backup?.content).toBe(
      "Edit typed after the conflict",
    );
  });

  it("says why a doc refused as too long is not saved, and saves again once it is shorter", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    apiMock.updateDoc.mockRejectedValueOnce(
      new ApiError("too long", 413, "Payload Too Large", {
        code: "field_too_long", field: "content", max_chars: 65536, actual_chars: 65600,
      }),
    );
    mount(doc.content);
    const body = await screen.findByLabelText("Body");
    fireEvent.change(body, { target: { value: "A doc grown past the limit" } });
    fireEvent.blur(body);
    await act(async () => { await vi.advanceTimersByTimeAsync(2000); });

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toBe(
      "Docs can be up to 65,536 characters; this one has 65,600. Changes aren't saved until you shorten it.",
    );
    expect(screen.queryByText("Saved")).toBeNull();

    apiMock.updateDoc.mockResolvedValue({ ...doc, content: "Shorter", revision: 2 });
    fireEvent.change(body, { target: { value: "Shorter" } });
    fireEvent.blur(body);
    await act(async () => { await vi.advanceTimersByTimeAsync(2000); });
    await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
    await waitFor(() => expect(apiMock.updateDoc).toHaveBeenCalledTimes(2));
  });

  it("adapts Open in new tab / Open in new window actions across web, desktop main, and dedicated doc window", async () => {
    const openSpy = vi.spyOn(window, "open").mockImplementation(() => null);
    live.answer = { enabled: false };
    collabState.value = { mode: "solo" };

    // Web: Open in new tab via window.open, no Open in new window.
    const webView = mount(doc.content);
    await screen.findByDisplayValue("Release runbook");
    fireEvent.click(screen.getByRole("button", { name: "More" }));
    expect(screen.queryByRole("menuitem", { name: "Open in new window" })).toBeNull();
    fireEvent.click(await screen.findByRole("menuitem", { name: "Open in new tab" }));
    expect(openSpy).toHaveBeenCalledWith(
      "https://app.multica.ai/review/docs/runbook",
      "_blank",
      "noopener",
    );
    webView.unmount();

    // Web with openInDesktop: exposes Open in Desktop and forwards current path + hash.
    const openInDesktop = vi.fn();
    navMock.openInDesktop = openInDesktop;
    navMock.pathname = "/review/docs/runbook";
    navMock.hash = "#comment-c1";
    const webDesktopView = mount(doc.content);
    await screen.findByDisplayValue("Release runbook");
    fireEvent.click(screen.getByRole("button", { name: "More" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Open in Desktop" }));
    expect(openInDesktop).toHaveBeenCalledWith("/review/docs/runbook#comment-c1");
    navMock.openInDesktop = undefined;
    navMock.hash = "";
    webDesktopView.unmount();

    // Desktop main window: both actions available.
    const openInNewTab = vi.fn();
    const openDocInNewWindow = vi.fn();
    navMock.openInNewTab = openInNewTab;
    navMock.openDocInNewWindow = openDocInNewWindow;

    const desktopView = mount(doc.content);
    await screen.findByDisplayValue("Release runbook");
    fireEvent.click(screen.getByRole("button", { name: "More" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Open in new tab" }));
    expect(openInNewTab).toHaveBeenCalledWith("/review/docs/runbook", "Release runbook", {
      activate: true,
      allowDuplicate: true,
    });

    fireEvent.click(screen.getByRole("button", { name: "More" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Open in new window" }));
    expect(openDocInNewWindow).toHaveBeenCalledWith("/review/docs/runbook", "Release runbook");
    desktopView.unmount();

    // Dedicated doc window: openInNewTab exists for child links, openDocInNewWindow is omitted -> both hidden.
    navMock.openInNewTab = vi.fn();
    navMock.openDocInNewWindow = undefined;

    mount(doc.content);
    await screen.findByDisplayValue("Release runbook");
    fireEvent.click(screen.getByRole("button", { name: "More" }));
    await screen.findByRole("menuitem", { name: "Copy link" });
    expect(screen.queryByRole("menuitem", { name: "Open in new tab" })).toBeNull();
    expect(screen.queryByRole("menuitem", { name: "Open in new window" })).toBeNull();

    openSpy.mockRestore();
  });

  it("calls onDelete instead of navigating to docs home when deleting inside a dedicated window", async () => {
    live.answer = { enabled: false };
    collabState.value = { mode: "solo" };
    apiMock.listMembers.mockResolvedValue([{ user_id: "reviewer", role: "member" }]);
    apiMock.deleteDoc.mockResolvedValue(undefined);
    const onDelete = vi.fn();

    mount(doc.content, <DocPage docId={doc.id} onDelete={onDelete} />);
    await screen.findByDisplayValue("Release runbook");
    fireEvent.click(screen.getByRole("button", { name: "More" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete" }));
    fireEvent.click(await screen.findByRole("button", { name: "Delete" }));

    await waitFor(() => expect(onDelete).toHaveBeenCalledOnce());
    expect(navMock.push).not.toHaveBeenCalled();
  });
});

async function duplicateFromMenu() {
  fireEvent.click(screen.getByRole("button", { name: "More" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: "Duplicate" }));
}

it("duplicates a solo doc with text that is not saved yet", async () => {
  live.answer = { enabled: false };
  collabState.value = { mode: "solo" };
  editorMode.buffered = true;
  apiMock.createDoc.mockResolvedValue({ ...doc, id: "copy" });
  mount("Steps");
  fireEvent.change(await screen.findByLabelText("Body"), { target: { value: "Steps, still typing" } });
  await duplicateFromMenu();

  await waitFor(() => expect(navMock.push).toHaveBeenCalledWith("/review/docs/copy"));
  expect(apiMock.createDoc).toHaveBeenCalledWith({
    title: "Release runbook (copy)",
    content: "Steps, still typing",
    folderId: null,
    visibility: "workspace",
  });
});

it("asks the server for live edits before duplicating a live doc, and reports a failure", async () => {
  mount("Steps");
  await screen.findByTestId("readonly");
  apiMock.getDoc.mockResolvedValue({ ...doc, content: "Steps typed live" });
  apiMock.createDoc.mockRejectedValue(new Error("Offline"));
  await duplicateFromMenu();

  await waitFor(() => expect(toastError).toHaveBeenCalledWith("Offline"));
  expect(apiMock.getDoc).toHaveBeenCalledWith("runbook", { flush: true });
  expect(apiMock.createDoc).toHaveBeenCalledWith(expect.objectContaining({ content: "Steps typed live" }));
  expect(navMock.push).not.toHaveBeenCalled();
});

it("finds text in the doc's body only", async () => {
  // jsdom lays nothing out; the shortcut answers only on a visible page.
  const rects = vi.spyOn(Element.prototype, "getClientRects")
    .mockReturnValue([{}] as unknown as DOMRectList);
  try {
    live.answer = { enabled: false };
    collabState.value = { mode: "solo" };
    mount("Release on Friday\n\nThen release again");
    await screen.findByTestId("prose");
    const primaryMod = getShortcutPlatform() === "macos" ? { metaKey: true } : { ctrlKey: true };
    fireEvent.keyDown(document, { key: "f", code: "KeyF", ...primaryMod });

    const input = await screen.findByRole("textbox", { name: "Find in doc..." });
    fireEvent.change(input, { target: { value: "release" } });
    // The title says "Release runbook" and must not count.
    expect(await screen.findByText("1/2")).toBeTruthy();
    fireEvent.keyDown(input, { key: "Enter" });
    expect(await screen.findByText("2/2")).toBeTruthy();
    fireEvent.keyDown(input, { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("search")).toBeNull());
  } finally {
    rects.mockRestore();
  }
});
