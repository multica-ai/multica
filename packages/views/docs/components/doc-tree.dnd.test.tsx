import { act, cleanup, render, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { docKeys, useDocSidebarStore } from "@multica/core/docs";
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
    DragOverlay: () => null,
  };
});

const apiMock = vi.hoisted(() => ({
  listDocTree: vi.fn(),
  moveDoc: vi.fn(),
  moveDocFolder: vi.fn(),
  reorderDocTree: vi.fn(),
  searchIssues: vi.fn(),
  searchProjects: vi.fn(),
}));
vi.mock("@multica/core/api", () => ({ api: apiMock }));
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
  }),
}));
vi.mock("@multica/core/appearance", async (original) => ({
  ...await original<object>(),
  useReducedMotion: () => true,
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({ pathname: "/review/docs", push: vi.fn() }),
  AppLink: ({ children, href }: { children: React.ReactNode; href: string }) => <a href={href}>{children}</a>,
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
