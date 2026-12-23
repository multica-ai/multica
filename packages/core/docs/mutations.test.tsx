/**
 * @vitest-environment jsdom
 */
import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { setApiInstance } from "../api";
import type { ApiClient } from "../api/client";
import type { Doc, DocFolder, DocSummary, DocTree } from "../types";
import {
  useDeleteDoc,
  useDeleteDocFolder,
  useMoveDoc,
  useMoveDocFolder,
  useRenameDocFolder,
  useReorderDocTree,
  useUpdateDoc,
} from "./mutations";
import { docKeys } from "./queries";

vi.mock("../hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

const WS = "ws-1";

function makeFolder(overrides: Partial<DocFolder> = {}): DocFolder {
  return {
    id: "folder-1",
    workspaceId: WS,
    parentId: null,
    title: "Engineering",
    position: 0,
    visibility: "workspace",
    ownerId: null,
    createdByType: "member",
    createdById: "user-1",
    createdAt: "2026-01-01T00:00:00Z",
    updatedAt: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

function makeDocSummary(overrides: Partial<DocSummary> = {}): DocSummary {
  return {
    id: "doc-1",
    workspaceId: WS,
    folderId: null,
    title: "Architecture",
    position: 0,
    revision: 1,
    versionCount: 1,
    visibility: "workspace",
    ownerId: null,
    createdByType: "member",
    createdById: "user-1",
    updatedByType: "member",
    updatedById: "user-1",
    createdAt: "2026-01-01T00:00:00Z",
    updatedAt: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

function makeDoc(overrides: Partial<Doc> = {}): Doc {
  return {
    ...makeDocSummary(),
    content: "Initial body",
    ...overrides,
  };
}

function createWrapper(qc: QueryClient) {
  return function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
  };
}

describe("docs mutations — optimistic updates and rollback", () => {
  let qc: QueryClient;

  beforeEach(() => {
    qc = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
    qc.setQueryData<DocTree>(docKeys.tree(WS), {
      folders: [
        makeFolder({ id: "folder-a", title: "Alpha", parentId: null, position: 0 }),
        makeFolder({ id: "folder-b", title: "Beta", parentId: "folder-a", position: 1 }),
      ],
      docs: [
        makeDocSummary({ id: "doc-1", title: "Original", folderId: null, position: 0 }),
        makeDocSummary({ id: "doc-2", title: "Second", folderId: "folder-a", position: 1 }),
      ],
    });
    qc.setQueryData<Doc>(
      docKeys.detail(WS, "doc-1"),
      makeDoc({ id: "doc-1", title: "Original", folderId: null }),
    );
  });

  it("useUpdateDoc optimistically renames doc in tree and detail, and rolls back on failure", async () => {
    let rejectReq!: (err: Error) => void;
    const updateDoc = vi.fn(
      () =>
        new Promise<Doc>((_res, rej) => {
          rejectReq = rej;
        }),
    );
    setApiInstance({ updateDoc } as unknown as ApiClient);

    const { result } = renderHook(() => useUpdateDoc(), { wrapper: createWrapper(qc) });

    act(() => {
      result.current.mutate({ id: "doc-1", title: "Renamed", baseRevision: 1 });
    });

    // Synchronous 0ms patch before network resolves
    expect(qc.getQueryData<DocTree>(docKeys.tree(WS))?.docs[0]?.title).toBe("Renamed");
    expect(qc.getQueryData<Doc>(docKeys.detail(WS, "doc-1"))?.title).toBe("Renamed");

    await waitFor(() => expect(updateDoc).toHaveBeenCalledTimes(1));
    await act(async () => {
      rejectReq(new Error("conflict"));
    });

    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(qc.getQueryData<DocTree>(docKeys.tree(WS))?.docs[0]?.title).toBe("Original");
    expect(qc.getQueryData<Doc>(docKeys.detail(WS, "doc-1"))?.title).toBe("Original");
  });

  it("useMoveDoc optimistically moves doc to destination folder and rolls back on error", async () => {
    let rejectReq!: (err: Error) => void;
    const moveDoc = vi.fn(
      () =>
        new Promise<Doc>((_res, rej) => {
          rejectReq = rej;
        }),
    );
    setApiInstance({ moveDoc } as unknown as ApiClient);

    const { result } = renderHook(() => useMoveDoc(), { wrapper: createWrapper(qc) });

    act(() => {
      result.current.mutate({ id: "doc-1", folderId: "folder-a" });
    });

    expect(qc.getQueryData<DocTree>(docKeys.tree(WS))?.docs[0]?.folderId).toBe("folder-a");
    expect(qc.getQueryData<Doc>(docKeys.detail(WS, "doc-1"))?.folderId).toBe("folder-a");

    await waitFor(() => expect(moveDoc).toHaveBeenCalledTimes(1));
    await act(async () => {
      rejectReq(new Error("forbidden"));
    });

    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(qc.getQueryData<DocTree>(docKeys.tree(WS))?.docs[0]?.folderId).toBeNull();
    expect(qc.getQueryData<Doc>(docKeys.detail(WS, "doc-1"))?.folderId).toBeNull();
  });

  it("useRenameDocFolder optimistically updates folder title and rolls back on failure", async () => {
    let rejectReq!: (err: Error) => void;
    const renameDocFolder = vi.fn(
      () =>
        new Promise<DocFolder>((_res, rej) => {
          rejectReq = rej;
        }),
    );
    setApiInstance({ renameDocFolder } as unknown as ApiClient);

    const { result } = renderHook(() => useRenameDocFolder(), { wrapper: createWrapper(qc) });

    act(() => {
      result.current.mutate({ id: "folder-a", title: "Platform" });
    });

    expect(qc.getQueryData<DocTree>(docKeys.tree(WS))?.folders[0]?.title).toBe("Platform");

    await waitFor(() => expect(renameDocFolder).toHaveBeenCalledTimes(1));
    await act(async () => {
      rejectReq(new Error("offline"));
    });

    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(qc.getQueryData<DocTree>(docKeys.tree(WS))?.folders[0]?.title).toBe("Alpha");
  });

  it("useMoveDocFolder optimistically reparents folder, guards against cycles, and rolls back on failure", async () => {
    let rejectReq!: (err: Error) => void;
    const moveDocFolder = vi.fn(
      () =>
        new Promise<DocFolder>((_res, rej) => {
          rejectReq = rej;
        }),
    );
    setApiInstance({ moveDocFolder } as unknown as ApiClient);

    const { result } = renderHook(() => useMoveDocFolder(), { wrapper: createWrapper(qc) });

    // Cycle attempt (moving folder-a into its descendant folder-b) must not corrupt the optimistic tree
    act(() => {
      result.current.mutate({ id: "folder-a", parentId: "folder-b" });
    });
    expect(qc.getQueryData<DocTree>(docKeys.tree(WS))?.folders[0]?.parentId).toBeNull();
    await waitFor(() => expect(moveDocFolder).toHaveBeenCalledTimes(1));
    await act(async () => {
      rejectReq(new Error("cycle"));
    });
    await waitFor(() => expect(result.current.isError).toBe(true));

    // Valid reparenting (moving folder-b to root) patches synchronously and rolls back on error
    act(() => {
      result.current.mutate({ id: "folder-b", parentId: null });
    });
    expect(qc.getQueryData<DocTree>(docKeys.tree(WS))?.folders[1]?.parentId).toBeNull();

    await waitFor(() => expect(moveDocFolder).toHaveBeenCalledTimes(2));
    await act(async () => {
      rejectReq(new Error("server error"));
    });
    await waitFor(() =>
      expect(qc.getQueryData<DocTree>(docKeys.tree(WS))?.folders[1]?.parentId).toBe("folder-a"),
    );
  });

  it("useReorderDocTree applies synchronously on drop and rolls back on failure", async () => {
    let rejectReq!: (err: Error) => void;
    const reorderDocTree = vi.fn(
      () =>
        new Promise<void>((_res, rej) => {
          rejectReq = rej;
        }),
    );
    setApiInstance({ reorderDocTree } as unknown as ApiClient);

    const { result } = renderHook(() => useReorderDocTree(), { wrapper: createWrapper(qc) });

    act(() => {
      result.current.mutate({
        kind: "doc",
        parentId: "folder-a",
        orderedIds: ["doc-1", "doc-2"],
      });
    });

    const optimisticDocs = qc.getQueryData<DocTree>(docKeys.tree(WS))?.docs ?? [];
    expect(optimisticDocs.find((d) => d.id === "doc-1")?.folderId).toBe("folder-a");
    expect(optimisticDocs.find((d) => d.id === "doc-1")?.position).toBe(0);
    expect(optimisticDocs.find((d) => d.id === "doc-2")?.position).toBe(1);

    await waitFor(() => expect(reorderDocTree).toHaveBeenCalledTimes(1));
    await act(async () => {
      rejectReq(new Error("reorder failed"));
    });

    await waitFor(() =>
      expect(qc.getQueryData<DocTree>(docKeys.tree(WS))?.docs[0]?.folderId).toBeNull(),
    );
  });

  it("useDeleteDoc and useDeleteDocFolder await server confirmation before removing nodes (AGENTS.md State Rules)", async () => {
    let confirmDoc!: () => void;
    let confirmFolder!: () => void;
    const deleteDoc = vi.fn(() => new Promise<void>((res) => { confirmDoc = res; }));
    const deleteDocFolder = vi.fn(() => new Promise<void>((res) => { confirmFolder = res; }));
    setApiInstance({ deleteDoc, deleteDocFolder } as unknown as ApiClient);

    const docHook = renderHook(() => useDeleteDoc(), { wrapper: createWrapper(qc) });
    const folderHook = renderHook(() => useDeleteDocFolder(), { wrapper: createWrapper(qc) });

    act(() => {
      docHook.result.current.mutate("doc-1");
      folderHook.result.current.mutate("folder-b");
    });

    // Neither entity disappears before server confirmation
    expect(qc.getQueryData<DocTree>(docKeys.tree(WS))?.docs.map((d) => d.id)).toContain("doc-1");
    expect(qc.getQueryData<DocTree>(docKeys.tree(WS))?.folders.map((f) => f.id)).toContain("folder-b");

    await waitFor(() => expect(deleteDoc).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(deleteDocFolder).toHaveBeenCalledTimes(1));
    await act(async () => {
      confirmDoc();
      confirmFolder();
    });

    await waitFor(() => expect(docHook.result.current.isSuccess).toBe(true));
    await waitFor(() => expect(folderHook.result.current.isSuccess).toBe(true));
    expect(qc.getQueryData<DocTree>(docKeys.tree(WS))?.docs.map((d) => d.id)).not.toContain("doc-1");
    expect(qc.getQueryData<DocTree>(docKeys.tree(WS))?.folders.map((f) => f.id)).not.toContain("folder-b");
  });
});
