import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { docKeys, useDocSidebarStore } from "@multica/core/docs";
import { workspaceKeys } from "@multica/core/workspace/queries";
import type { DragEndEvent } from "@dnd-kit/core";
import { DocTree } from "./doc-tree";
import {
  DOC_ROOT_DROP_ID,
  computeReorderedIds,
  docTreeItemId,
  resolveDocDropIntent,
  type DocTreeItem,
} from "./doc-tree-dnd";
import enDocs from "../../locales/en/docs.json";
import enEditor from "../../locales/en/editor.json";
import enIssues from "../../locales/en/issues.json";

const dndCapture = vi.hoisted(() => ({
  onDragEnd: null as ((event: DragEndEvent) => void) | null,
}));

vi.mock("@dnd-kit/core", async (original) => {
  const actual = await original<typeof import("@dnd-kit/core")>();
  return {
    ...actual,
    DndContext: (props: React.ComponentProps<typeof actual.DndContext>) => {
      dndCapture.onDragEnd = props.onDragEnd ?? null;
      return <actual.DndContext {...props} />;
    },
    DragOverlay: () => <div data-testid="drag-overlay" />,
  };
});

const workspaceRef = vi.hoisted(() => ({ id: "review-ws", userId: "reviewer", prefix: "/review/docs" }));
const navMock = vi.hoisted(() => ({
  pathname: "/review/docs",
  push: vi.fn(),
  getShareableUrl: (href: string) => `https://app.multica.ai${href}`,
  openInNewTab: undefined as
    | undefined
    | ((path: string, title?: string, opts?: { activate?: boolean }) => void),
  openDocInNewWindow: undefined as
    | undefined
    | ((path: string, title: string) => void),
}));
const copyMock = vi.hoisted(() => vi.fn().mockResolvedValue(true));
const apiMock = vi.hoisted(() => ({
  listDocTree: vi.fn(),
  listMembers: vi.fn(),
  listAgents: vi.fn(),
  createDoc: vi.fn(),
  createDocFolder: vi.fn(),
  renameDocFolder: vi.fn(),
  updateDoc: vi.fn(),
  moveDoc: vi.fn(),
  moveDocFolder: vi.fn(),
  reorderDocTree: vi.fn(),
  searchIssues: vi.fn(),
  searchProjects: vi.fn(),
}));

vi.mock("@multica/core/api", () => ({ api: apiMock }));
vi.mock("@multica/core/hooks", async (original) => ({
  ...(await original<object>()),
  useWorkspaceId: () => workspaceRef.id,
}));
vi.mock("@multica/core/platform", async (original) => ({
  ...(await original<object>()),
  getCurrentWsId: () => workspaceRef.id,
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign(
    (select?: (s: { user: { id: string } }) => unknown) =>
      select ? select({ user: { id: workspaceRef.userId } }) : { user: { id: workspaceRef.userId } },
    { getState: () => ({ user: { id: workspaceRef.userId } }) },
  ),
}));
vi.mock("@multica/core/paths", async (original) => ({
  ...(await original<object>()),
  useWorkspacePaths: () => ({
    docs: () => workspaceRef.prefix,
    docDetail: (id: string) => `${workspaceRef.prefix}/${id}`,
    docFolder: (id: string) => `${workspaceRef.prefix}/folders/${id}`,
  }),
}));
vi.mock("@multica/core/appearance", async (original) => ({
  ...(await original<object>()),
  useReducedMotion: () => true,
}));
vi.mock("@multica/ui/lib/clipboard", () => ({ copyText: copyMock }));
vi.mock("../../navigation", () => ({
  useNavigation: () => navMock,
  AppLink: ({ children, ...props }: React.ComponentProps<"a">) => <a {...props}>{children}</a>,
}));
vi.mock("./use-prefetch-doc", () => ({ usePrefetchDoc: () => () => ({}), useWarmDocPage: () => undefined }));
vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => ({ iconOf: () => null, colorOf: () => null }),
}));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));

const makeFolder = (id: string, title: string, parentId: string | null, position: number | null = null) => ({
  id,
  title,
  parentId,
  position,
  workspaceId: "review-ws",
  visibility: "workspace" as const,
  ownerId: null,
  createdByType: "member" as const,
  createdById: "reviewer",
  createdAt: "2026-11-18T00:00:00Z",
  updatedAt: "2026-11-18T00:00:00Z",
});

const makeDoc = (id: string, title: string, folderId: string | null, position: number | null = null) => ({
  id,
  title,
  folderId,
  position,
  workspaceId: "review-ws",
  revision: 1,
  versionCount: 1,
  visibility: "workspace" as const,
  ownerId: null,
  createdByType: "member" as const,
  createdById: "reviewer",
  updatedByType: "member" as const,
  updatedById: "reviewer",
  createdAt: "2026-11-18T00:00:00Z",
  updatedAt: "2026-11-18T00:00:00Z",
});

const tree = {
  folders: [
    makeFolder("parent", "Parent", null, 0),
    makeFolder("child", "Child", "parent", 0),
    makeFolder("grandchild", "Grandchild", "child", 0),
    makeFolder("other", "Other", null, 1),
  ],
  docs: [
    makeDoc("runbook", "Release runbook", "child", 0),
    makeDoc("root1", "Root One", null, 0),
    makeDoc("root2", "Root Two", null, 1),
  ],
};

describe("doc-tree-dnd intent resolution & reorder math", () => {
  it("resolves folder-over-folder top/bottom edges to reorder and middle to into", () => {
    const other: DocTreeItem = { kind: "folder", item: tree.folders[3]! };
    const parent: DocTreeItem = { kind: "folder", item: tree.folders[0]! };
    expect(
      resolveDocDropIntent({
        dragged: other,
        overItem: parent,
        overIsRoot: false,
        pointerRatioY: 0.1,
        overFolderExpanded: false,
        folders: tree.folders,
      }),
    ).toEqual({
      kind: "before",
      targetKind: "folder",
      targetId: "parent",
      parentId: null,
      targetVisibility: "workspace",
    });

    expect(
      resolveDocDropIntent({
        dragged: other,
        overItem: parent,
        overIsRoot: false,
        pointerRatioY: 0.5,
        overFolderExpanded: false,
        folders: tree.folders,
      }),
    ).toEqual({ kind: "into", folderId: "parent", targetVisibility: "workspace" });

    expect(
      resolveDocDropIntent({
        dragged: other,
        overItem: parent,
        overIsRoot: false,
        pointerRatioY: 0.9,
        overFolderExpanded: false,
        folders: tree.folders,
      }),
    ).toEqual({
      kind: "after",
      targetKind: "folder",
      targetId: "parent",
      parentId: null,
      targetVisibility: "workspace",
    });
  });

  it("refuses dropping a folder into its own descendant or a doc into its current folder", () => {
    const child: DocTreeItem = { kind: "folder", item: tree.folders[1]! };
    const grandchild: DocTreeItem = { kind: "folder", item: tree.folders[2]! };
    expect(
      resolveDocDropIntent({
        dragged: child,
        overItem: grandchild,
        overIsRoot: false,
        pointerRatioY: 0.5,
        overFolderExpanded: false,
        folders: tree.folders,
      }),
    ).toBeNull();

    const runbook: DocTreeItem = { kind: "doc", item: tree.docs[0]! };
    expect(
      resolveDocDropIntent({
        dragged: runbook,
        overItem: child,
        overIsRoot: false,
        pointerRatioY: 0.5,
        overFolderExpanded: true,
        folders: tree.folders,
      }),
    ).toBeNull();
  });

  it("computeReorderedIds returns null on no-op and new order when moved", () => {
    expect(
      computeReorderedIds({
        currentSiblingIds: ["a", "b", "c"],
        draggedId: "a",
        sameParent: true,
        targetId: "b",
        placement: "before",
      }),
    ).toBeNull();

    expect(
      computeReorderedIds({
        currentSiblingIds: ["a", "b", "c"],
        draggedId: "c",
        sameParent: true,
        targetId: "a",
        placement: "before",
      }),
    ).toEqual(["c", "a", "b"]);
  });
});

describe("DocTree DnD mutations", () => {
  let qc: QueryClient;
  beforeEach(() => {
    vi.clearAllMocks();
    dndCapture.onDragEnd = null;
    localStorage.clear();
    useDocSidebarStore.setState({ expandedFolderIds: ["parent", "child"], sort: "manual", showCount: false, lastRevealedKey: null });
    qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
    apiMock.listDocTree.mockResolvedValue(tree);
    apiMock.moveDoc.mockResolvedValue({});
    apiMock.moveDocFolder.mockResolvedValue({});
    apiMock.reorderDocTree.mockResolvedValue(undefined);
    apiMock.searchIssues.mockResolvedValue({ issues: [] });
    apiMock.searchProjects.mockResolvedValue({ projects: [] });
  });
  afterEach(() => { cleanup(); qc.clear(); });

  function mount() {
    qc.setQueryData(docKeys.tree("review-ws"), tree);
    return render(
      <QueryClientProvider client={qc}>
        <I18nProvider locale="en" resources={{ en: { docs: enDocs, editor: enEditor, issues: enIssues } }}>
          <DocTree />
        </I18nProvider>
      </QueryClientProvider>,
    );
  }

  function simulateDrop(
    activeItem: DocTreeItem,
    over: { item?: DocTreeItem; isRoot?: boolean },
    pointerRatioY: number,
  ) {
    const overRect = { top: 100, bottom: 132, left: 0, right: 200, width: 200, height: 32 };
    const pointerY = overRect.top + overRect.height * pointerRatioY;
    const event = {
      active: {
        id: docTreeItemId(activeItem),
        data: { current: { item: activeItem } },
        rect: {
          current: {
            initial: { top: pointerY - 16, height: 32, left: 0, width: 200, right: 200, bottom: pointerY + 16 },
            translated: { top: pointerY - 16, height: 32, left: 0, width: 200, right: 200, bottom: pointerY + 16 },
          },
        },
      },
      over: over.isRoot
        ? { id: DOC_ROOT_DROP_ID, data: { current: {} }, rect: overRect }
        : over.item
          ? { id: docTreeItemId(over.item), data: { current: { item: over.item } }, rect: overRect }
          : null,
    } as unknown as DragEndEvent;
    act(() => {
      dndCapture.onDragEnd?.(event);
    });
  }

  it("drops a doc into another folder and expands that folder", async () => {
    mount();
    simulateDrop(
      { kind: "doc", item: tree.docs[0]! },
      { item: { kind: "folder", item: tree.folders[3]! } },
      0.5,
    );
    await waitFor(() => expect(apiMock.moveDoc).toHaveBeenCalledWith("runbook", "other"));
    expect(useDocSidebarStore.getState().expandedFolderIds).toContain("other");
  });

  it("reorders sibling folders via reorderDocTree when dropped on top edge", async () => {
    mount();
    simulateDrop(
      { kind: "folder", item: tree.folders[3]! }, // Other
      { item: { kind: "folder", item: tree.folders[0]! } }, // Parent
      0.1,
    );
    await waitFor(() =>
      expect(apiMock.reorderDocTree).toHaveBeenCalledWith({
        kind: "folder",
        parentId: null,
        visibility: "workspace",
        orderedIds: ["other", "parent"],
      }),
    );
  });

  it("moves a nested doc to root at a specific slot when dropped on a root doc edge", async () => {
    mount();
    simulateDrop(
      { kind: "doc", item: tree.docs[0]! }, // runbook (in child)
      { item: { kind: "doc", item: tree.docs[1]! } }, // root1 (at root)
      0.1,
    );
    await waitFor(() =>
      expect(apiMock.reorderDocTree).toHaveBeenCalledWith({
        kind: "doc",
        parentId: null,
        visibility: "workspace",
        orderedIds: ["runbook", "root1", "root2"],
      }),
    );
  });

  it("refuses dropping a doc on its current folder or a folder on its descendant", async () => {
    mount();
    simulateDrop(
      { kind: "doc", item: tree.docs[0]! },
      { item: { kind: "folder", item: tree.folders[1]! } },
      0.5,
    );
    simulateDrop(
      { kind: "folder", item: tree.folders[1]! },
      { item: { kind: "folder", item: tree.folders[2]! } },
      0.5,
    );
    await act(async () => { await new Promise((r) => setTimeout(r, 20)); });
    expect(apiMock.moveDoc).not.toHaveBeenCalled();
    expect(apiMock.moveDocFolder).not.toHaveBeenCalled();
    expect(apiMock.reorderDocTree).not.toHaveBeenCalled();
  });
});

describe("DocTree panel interactions", () => {
const doc = (
  id: string,
  title: string,
  folderId: string | null = null,
  extra: Record<string, unknown> = {},
) => ({
  id,
  title,
  folderId,
  position: null,
  revision: 1,
  versionCount: 1,
  createdByType: "member",
  createdById: "me",
  updatedByType: "member",
  updatedById: "me",
  createdAt: "2026-11-18T00:00:00Z",
  updatedAt: "2026-11-18T00:00:00Z",
  ...extra,
});

const folder = (
  id: string,
  title: string,
  parentId: string | null = null,
  extra: Record<string, unknown> = {},
) => ({
  id,
  title,
  parentId,
  position: null,
  workspaceId: "ws",
  createdByType: "member",
  createdById: "me",
  createdAt: "2026-11-18T00:00:00Z",
  updatedAt: "2026-11-18T00:00:00Z",
  ...extra,
});

let qc: QueryClient;
beforeEach(() => {
  workspaceRef.id = "ws";
  workspaceRef.userId = "me";
  workspaceRef.prefix = "/docs";
  vi.clearAllMocks();
  localStorage.clear();
  navMock.pathname = "/docs/open";
  useDocSidebarStore.setState({
    expandedFolderIds: [],
    sort: "manual",
    showCount: false,
    lastRevealedKey: null,
  });
  qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  qc.setQueryData(docKeys.tree("ws"), {
    folders: [folder("specs", "Specs")],
    docs: [doc("inside", "Inside", "specs"), doc("open", "Open"), doc("other", "Other")],
  });
  qc.setQueryData(workspaceKeys.agents("ws"), []);
  qc.setQueryData(workspaceKeys.members("ws"), [{ user_id: "me", role: "member" }]);
});
afterEach(() => { cleanup(); qc.clear(); });

function renderTree() {
  return render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { docs: enDocs } }}>
        <DocTree />
      </I18nProvider>
    </QueryClientProvider>,
  );
}

it("renders the shared panel title, defaults folders collapsed, and lights the open doc", () => {
  renderTree();

  expect(screen.getByRole("heading", { level: 2, name: "Docs" })).toBeTruthy();
  const specs = screen.getByRole("button", { name: "Specs" });
  expect(specs.getAttribute("aria-expanded")).toBe("false");
  expect(screen.queryByRole("link", { name: "Inside" })).toBeNull();

  const open = screen.getByRole("link", { name: "Open" });
  expect(open.getAttribute("aria-current")).toBe("page");
  expect(open.closest('[data-mc="nav-item"]')?.getAttribute("data-active")).toBe("true");
  const other = screen.getByRole("link", { name: "Other" });
  expect(other.getAttribute("aria-current")).toBeNull();
  expect(other.closest('[data-mc="nav-item"]')?.getAttribute("data-active")).toBe("false");
});

// The panel's scroller sets `contain: layout`, which would position the fixed
// drag preview against the panel instead of the viewport.
it("renders the drag preview outside the panel", () => {
  const { container } = renderTree();
  expect(container.contains(screen.getByTestId("drag-overlay"))).toBe(false);
});

it("persists collapse state across unmount/remount (space switch)", () => {
  const { unmount } = renderTree();
  const specs = screen.getByRole("button", { name: "Specs" });
  fireEvent.click(specs);
  expect(specs.getAttribute("aria-expanded")).toBe("true");
  expect(screen.getByRole("link", { name: "Inside" })).toBeTruthy();

  // Switching spaces unmounts DocTree; remounting preserves expanded folders.
  unmount();
  renderTree();
  expect(screen.getByRole("button", { name: "Specs" }).getAttribute("aria-expanded")).toBe("true");
  expect(screen.getByRole("link", { name: "Inside" })).toBeTruthy();

  // Collapsing it again persists across the next remount.
  fireEvent.click(screen.getByRole("button", { name: "Specs" }));
  cleanup();
  renderTree();
  expect(screen.getByRole("button", { name: "Specs" }).getAttribute("aria-expanded")).toBe("false");
});

it("auto-reveals the open doc's ancestor chain once, and keeps manual collapse across remounts", async () => {
  navMock.pathname = "/docs/inside";
  const { unmount } = renderTree();

  const specs = screen.getByRole("button", { name: "Specs" });
  await waitFor(() => expect(specs.getAttribute("aria-expanded")).toBe("true"));
  expect(screen.getByRole("link", { name: "Inside" })).toBeTruthy();

  // Manually collapsing stays collapsed and marks the folder with data-located.
  fireEvent.click(specs);
  expect(specs.getAttribute("aria-expanded")).toBe("false");
  expect(specs.closest("[data-doc-folder]")?.hasAttribute("data-located")).toBe(true);

  // Remounting on the same doc (e.g. space switch / reload) must not re-expand it.
  unmount();
  renderTree();
  const remounted = screen.getByRole("button", { name: "Specs" });
  expect(remounted.getAttribute("aria-expanded")).toBe("false");
  expect(remounted.closest("[data-doc-folder]")?.hasAttribute("data-located")).toBe(true);
});

it("supports ArrowRight and ArrowLeft keyboard navigation on folders", () => {
  renderTree();
  const specs = screen.getByRole("button", { name: "Specs" });
  expect(specs.getAttribute("aria-expanded")).toBe("false");

  fireEvent.keyDown(specs, { key: "ArrowRight" });
  expect(specs.getAttribute("aria-expanded")).toBe("true");

  fireEvent.keyDown(specs, { key: "ArrowLeft" });
  expect(specs.getAttribute("aria-expanded")).toBe("false");
});

it("folder row actions are siblings of the disclosure and never fold the folder", () => {
  useDocSidebarStore.setState({ expandedFolderIds: ["specs"] });
  renderTree();

  const toggle = screen.getByRole("button", { name: "Specs" });
  const more = screen.getByRole("button", { name: "More actions for Specs" });
  expect(toggle.getAttribute("aria-expanded")).toBe("true");
  expect(toggle.contains(more)).toBe(false);

  fireEvent.click(more);
  expect(toggle.getAttribute("aria-expanded")).toBe("true");
  expect(screen.getByRole("link", { name: "Inside" })).toBeTruthy();

  fireEvent.click(toggle);
  expect(toggle.getAttribute("aria-expanded")).toBe("false");
});

it("marks an expanded folder with nothing in it as empty", () => {
  useDocSidebarStore.setState({ expandedFolderIds: ["specs", "drafts"] });
  qc.setQueryData(docKeys.tree("ws"), {
    folders: [folder("specs", "Specs"), folder("drafts", "Drafts")],
    docs: [doc("inside", "Inside", "specs")],
  });
  renderTree();

  expect(screen.getAllByText("Empty folder")).toHaveLength(1);
  const drafts = screen.getByRole("button", { name: "Drafts" }).closest("li");
  expect(drafts?.textContent).toContain("Empty folder");

  fireEvent.click(screen.getByRole("button", { name: "Drafts" }));
  expect(screen.queryByText("Empty folder")).toBeNull();
});

it.each([
  ["Open", "link", ["Rename", "Copy link", "Move to...", "Delete"]],
  ["Specs", "button", ["New doc", "New folder", "Open folder", "Rename", "Copy link", "Move to..."]],
] as const)("right-clicking %s opens its row menu", async (name, role, items) => {
  renderTree();

  const event = new MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: 40, clientY: 60 });
  fireEvent(screen.getByRole(role, { name }), event);

  expect(event.defaultPrevented).toBe(true);
  for (const item of items) expect(await screen.findByRole("menuitem", { name: item })).toBeTruthy();
  const row = screen.getByRole("button", { name: `More actions for ${name}` }).closest(".group\\/row");
  expect(row?.hasAttribute("data-menu-open")).toBe(true);

  fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape" });
  await waitFor(() => expect(row?.hasAttribute("data-menu-open")).toBe(false));
});

it("supports inline folder rename and copies shareable link from row menu", async () => {
  apiMock.renameDocFolder.mockResolvedValue({ ...folder("specs", "Product Specs") });
  renderTree();

  fireEvent.click(screen.getByRole("button", { name: "More actions for Specs" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: "Copy link" }));
  expect(copyMock).toHaveBeenCalledWith("https://app.multica.ai/docs/folders/specs");

  fireEvent.click(screen.getByRole("button", { name: "More actions for Specs" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: "Rename" }));
  const input = await screen.findByRole("textbox", { name: "Rename" });
  fireEvent.change(input, { target: { value: "Product Specs" } });
  fireEvent.keyDown(input, { key: "Enter" });

  await waitFor(() =>
    expect(apiMock.renameDocFolder).toHaveBeenCalledWith("specs", "Product Specs"),
  );
});

/** A name field takes a blur from the frame after it opened. */
const nextFrame = () => new Promise((resolve) => requestAnimationFrame(resolve));

it("saves a rename when the page goes away", async () => {
  apiMock.renameDocFolder.mockResolvedValue({ ...folder("specs", "Product Specs") });
  renderTree();

  fireEvent.click(screen.getByRole("button", { name: "More actions for Specs" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: "Rename" }));
  const input = await screen.findByRole("textbox", { name: "Rename" });
  await nextFrame();
  fireEvent.change(input, { target: { value: "Product Specs" } });
  fireEvent(window, new Event("pagehide"));
  await waitFor(() =>
    expect(apiMock.renameDocFolder).toHaveBeenCalledExactlyOnceWith("specs", "Product Specs"),
  );
});

it("creates no folder from a half-typed name when the page goes away", async () => {
  renderTree();

  fireEvent.click(screen.getByRole("button", { name: "New in Workspace" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: "New folder" }));
  const input = await screen.findByRole("textbox", { name: "New folder" });
  await nextFrame();
  fireEvent.change(input, { target: { value: "Des" } });
  fireEvent(window, new Event("pagehide"));
  fireEvent(window, new Event("popstate"));
  expect(input).toHaveFocus();
  expect(apiMock.createDocFolder).not.toHaveBeenCalled();
});

it("settings popover switches sort order, doc counts, and expand/collapse all", async () => {
  qc.setQueryData(docKeys.tree("ws"), {
    folders: [
      folder("b", "Beta", null, { position: 1 }),
      folder("a", "Alpha", null, { position: 2 }),
    ],
    docs: [doc("d1", "Doc 1", "b"), doc("d2", "Doc 2", "b")],
  });
  renderTree();

  // Manual order: Beta (pos 1) before Alpha (pos 2).
  const folderOrder = () =>
    Array.from(document.querySelectorAll("[data-doc-folder]")).map((el) =>
      el.getAttribute("data-doc-folder"),
    );
  expect(folderOrder()).toEqual(["b", "a"]);

  // Open settings popover and switch to Name (A–Z).
  const settings = screen.getByRole("button", { name: "Display settings" });
  expect(settings).toHaveAttribute("data-size", "icon-sm");
  expect(settings.querySelector("svg")).toHaveClass("size-4");
  fireEvent.click(settings);
  fireEvent.click(await screen.findByRole("radio", { name: "Name (A–Z)" }));
  expect(folderOrder()).toEqual(["a", "b"]);

  // Expand all / Collapse all.
  fireEvent.click(screen.getByRole("button", { name: "Expand all" }));
  expect(screen.getByRole("button", { name: "Beta" }).getAttribute("aria-expanded")).toBe("true");
  expect(screen.getByRole("button", { name: "Alpha" }).getAttribute("aria-expanded")).toBe("true");

  fireEvent.click(screen.getByRole("button", { name: "Collapse all" }));
  expect(screen.getByRole("button", { name: "Beta" }).getAttribute("aria-expanded")).toBe("false");
  expect(screen.getByRole("button", { name: "Alpha" }).getAttribute("aria-expanded")).toBe("false");
});

it("omits the header New button and exposes New doc / New folder menus on each section", async () => {
  apiMock.listDocTree.mockResolvedValue({
    folders: [folder("specs", "Specs")],
    docs: [doc("inside", "Inside", "specs"), doc("open", "Open"), doc("other", "Other")],
  });
  apiMock.createDoc.mockResolvedValue({ ...doc("created-doc", "", null), content: "", visibility: "workspace" });
  apiMock.createDocFolder.mockImplementation(({ title, parentId, visibility }) =>
    Promise.resolve(folder("created-folder", title, parentId ?? null, { visibility: visibility ?? "workspace" })),
  );
  renderTree();

  // Header only keeps Display settings, not a redundant top-level New button.
  expect(screen.queryByRole("button", { name: "New" })).toBeNull();
  expect(screen.getByRole("button", { name: "Display settings" })).toBeTruthy();

  // Workspace section '+' menu creates a workspace doc or folder.
  fireEvent.click(screen.getByRole("button", { name: "New in Workspace" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: "New doc" }));
  await waitFor(() =>
    expect(apiMock.createDoc).toHaveBeenCalledWith({
      title: "",
      folderId: null,
      visibility: "workspace",
    }),
  );

  fireEvent.click(screen.getByRole("button", { name: "New in Workspace" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: "New folder" }));
  const wsFolderInput = await screen.findByRole("textbox", { name: "New folder" });
  fireEvent.change(wsFolderInput, { target: { value: "Design" } });
  fireEvent.keyDown(wsFolderInput, { key: "Enter" });
  await waitFor(() =>
    expect(apiMock.createDocFolder).toHaveBeenCalledWith({
      title: "Design",
      parentId: null,
      visibility: "workspace",
    }),
  );

  // Only me section '+' menu creates a private doc or folder.
  fireEvent.click(screen.getByRole("button", { name: "New in Only me" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: "New doc" }));
  await waitFor(() =>
    expect(apiMock.createDoc).toHaveBeenCalledWith({
      title: "",
      folderId: null,
      visibility: "private",
    }),
  );

  fireEvent.click(screen.getByRole("button", { name: "New in Only me" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: "New folder" }));
  const privateFolderInput = await screen.findByRole("textbox", { name: "New folder" });
  fireEvent.change(privateFolderInput, { target: { value: "Scratch" } });
  fireEvent.keyDown(privateFolderInput, { key: "Enter" });
  await waitFor(() =>
    expect(apiMock.createDocFolder).toHaveBeenCalledWith({
      title: "Scratch",
      parentId: null,
      visibility: "private",
    }),
  );
});

it.each([
  ["member", "Mine", true],
  ["member", "By my agent", true],
  ["member", "Theirs", false],
  ["admin", "Theirs", true],
  ["owner", "Theirs", true],
])("role=%s on %s offers delete=%s", (role, title, expected) => {
  const deleteQc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  deleteQc.setQueryData(docKeys.tree("ws"), {
    folders: [],
    docs: [
      doc("mine", "Mine", null, { createdByType: "member", createdById: "me" }),
      doc("agent", "By my agent", null, { createdByType: "agent", createdById: "my-agent" }),
      doc("theirs", "Theirs", null, { createdByType: "member", createdById: "someone" }),
    ],
  });
  deleteQc.setQueryData(workspaceKeys.agents("ws"), [{ id: "my-agent", owner_id: "me" }]);
  deleteQc.setQueryData(workspaceKeys.members("ws"), [{ user_id: "me", role }]);

  render(
    <QueryClientProvider client={deleteQc}>
      <I18nProvider locale="en" resources={{ en: { docs: enDocs } }}>
        <DocTree />
      </I18nProvider>
    </QueryClientProvider>,
  );

  fireEvent.pointerDown(screen.getByRole("button", { name: `More actions for ${title}` }), { button: 0 });
  fireEvent.click(screen.getByRole("button", { name: `More actions for ${title}` }));
  const shown = screen.queryByRole("menuitem", { name: "Delete" }) !== null;
  fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape" });
  deleteQc.clear();
  expect(shown).toBe(expected);
});

it("offers Open in new tab on web and both Open in new tab + Open in new window on desktop for docs (not folders)", async () => {
  const openSpy = vi.spyOn(window, "open").mockImplementation(() => null);
  navMock.openInNewTab = undefined;
  navMock.openDocInNewWindow = undefined;

  const menuQc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  menuQc.setQueryData(docKeys.tree(workspaceRef.id), {
    folders: [makeFolder("f1", "Specs", null)],
    docs: [makeDoc("d1", "Runbook", null)],
  });
  menuQc.setQueryData(workspaceKeys.members(workspaceRef.id), [{ user_id: "me", role: "member" }]);
  menuQc.setQueryData(workspaceKeys.agents(workspaceRef.id), []);

  const { unmount } = render(
    <QueryClientProvider client={menuQc}>
      <I18nProvider locale="en" resources={{ en: { docs: enDocs } }}>
        <DocTree />
      </I18nProvider>
    </QueryClientProvider>,
  );

  // Web doc menu: Open in new tab via window.open, no Open in new window.
  fireEvent.pointerDown(screen.getByRole("button", { name: "More actions for Runbook" }), { button: 0 });
  fireEvent.click(screen.getByRole("button", { name: "More actions for Runbook" }));
  expect(screen.queryByRole("menuitem", { name: "Open in new window" })).toBeNull();
  fireEvent.click(await screen.findByRole("menuitem", { name: "Open in new tab" }));
  expect(openSpy).toHaveBeenCalledWith(
    `https://app.multica.ai${workspaceRef.prefix}/d1`,
    "_blank",
    "noopener",
  );

  // Folder menu omits both doc-open items.
  fireEvent.pointerDown(screen.getByRole("button", { name: "More actions for Specs" }), { button: 0 });
  fireEvent.click(screen.getByRole("button", { name: "More actions for Specs" }));
  expect(screen.queryByRole("menuitem", { name: "Open in new tab" })).toBeNull();
  expect(screen.queryByRole("menuitem", { name: "Open in new window" })).toBeNull();
  unmount();

  // Desktop main window: both Open in new tab (foreground) and Open in new window.
  const openInNewTab = vi.fn();
  const openDocInNewWindow = vi.fn();
  navMock.openInNewTab = openInNewTab;
  navMock.openDocInNewWindow = openDocInNewWindow;

  render(
    <QueryClientProvider client={menuQc}>
      <I18nProvider locale="en" resources={{ en: { docs: enDocs } }}>
        <DocTree />
      </I18nProvider>
    </QueryClientProvider>,
  );

  fireEvent.pointerDown(screen.getByRole("button", { name: "More actions for Runbook" }), { button: 0 });
  fireEvent.click(screen.getByRole("button", { name: "More actions for Runbook" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: "Open in new tab" }));
  expect(openInNewTab).toHaveBeenCalledWith(`${workspaceRef.prefix}/d1`, "Runbook", {
    activate: true,
    allowDuplicate: true,
  });

  fireEvent.pointerDown(screen.getByRole("button", { name: "More actions for Runbook" }), { button: 0 });
  fireEvent.click(screen.getByRole("button", { name: "More actions for Runbook" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: "Open in new window" }));
  expect(openDocInNewWindow).toHaveBeenCalledWith(`${workspaceRef.prefix}/d1`, "Runbook");

  navMock.openInNewTab = undefined;
  navMock.openDocInNewWindow = undefined;
  openSpy.mockRestore();
  menuQc.clear();
});
});
