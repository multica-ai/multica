import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../api";
import { useAuthStore } from "../auth";
import { useWorkspaceId } from "../hooks";
import type {
  CreateDocCommentRequest,
  CreateDocFolderRequest,
  CreateDocRequest,
  Doc,
  DocTree,
  DocVisibility,
  ReorderDocTreeRequest,
  UpdateDocRequest,
} from "../types";
import { docKeys } from "./queries";
import { canMoveFolder } from "./tree";

function useDocTreeCache() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  const update = (fn: (tree: DocTree) => DocTree) =>
    qc.setQueryData<DocTree>(docKeys.tree(wsId), (old) =>
      old ? fn(old) : old,
    );
  return { qc, wsId, update };
}

export function useCreateDoc() {
  const { qc, wsId, update } = useDocTreeCache();
  return useMutation({
    mutationFn: (data: CreateDocRequest) => api.createDoc(data, { workspaceId: wsId }),
    onSuccess: (doc) => {
      qc.invalidateQueries({ queryKey: docKeys.all(wsId) });
      qc.setQueryData(docKeys.detail(wsId, doc.id), doc);
      update((tree) => ({
        ...tree,
        docs: [...tree.docs.filter((d) => d.id !== doc.id), doc],
      }));
    },
  });
}

export function useUpdateDoc() {
  const { qc, wsId, update } = useDocTreeCache();
  return useMutation({
    mutationFn: ({ id, ...data }: { id: string } & UpdateDocRequest) =>
      api.updateDoc(id, data),
    onMutate: ({ id, title }) => {
      if (title === undefined) {
        return { prevTree: undefined as DocTree | undefined, prevDetail: undefined as Doc | undefined };
      }
      // Fire-and-forget cancel keeps inline tree rename synchronous (0ms).
      void qc.cancelQueries({ queryKey: docKeys.tree(wsId) });
      void qc.cancelQueries({ queryKey: docKeys.detail(wsId, id) });
      const prevTree = qc.getQueryData<DocTree>(docKeys.tree(wsId));
      const prevDetail = qc.getQueryData<Doc>(docKeys.detail(wsId, id));
      update((tree) => ({
        ...tree,
        docs: tree.docs.map((d) => (d.id === id ? { ...d, title } : d)),
      }));
      if (prevDetail) {
        qc.setQueryData<Doc>(docKeys.detail(wsId, id), {
          ...prevDetail,
          title,
        });
      }
      return { prevTree, prevDetail };
    },
    onError: (_err, { id }, ctx) => {
      if (ctx?.prevTree !== undefined) {
        qc.setQueryData(docKeys.tree(wsId), ctx.prevTree);
      }
      if (ctx?.prevDetail !== undefined) {
        qc.setQueryData(docKeys.detail(wsId, id), ctx.prevDetail);
      }
    },
    onSuccess: (doc) => {
      qc.setQueryData<Doc>(docKeys.detail(wsId, doc.id), doc);
      update((tree) => ({
        ...tree,
        docs: tree.docs.map((d) => (d.id === doc.id ? { ...d, ...doc } : d)),
      }));
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: docKeys.all(wsId) });
    },
  });
}

export function useMoveDoc() {
  const { qc, wsId, update } = useDocTreeCache();
  return useMutation({
    mutationFn: ({
      id,
      folderId,
      visibility,
    }: {
      id: string;
      folderId: string | null;
      visibility?: DocVisibility;
    }) => (visibility ? api.moveDoc(id, folderId, visibility) : api.moveDoc(id, folderId)),
    onMutate: ({ id, folderId, visibility }) => {
      // Synchronous optimistic patch so DnD drops into folders land in 0ms without snap-back.
      void qc.cancelQueries({ queryKey: docKeys.tree(wsId) });
      void qc.cancelQueries({ queryKey: docKeys.detail(wsId, id) });
      const prevTree = qc.getQueryData<DocTree>(docKeys.tree(wsId));
      const prevDetail = qc.getQueryData<Doc>(docKeys.detail(wsId, id));
      const visPatch = visibility
        ? {
            visibility,
            ownerId:
              visibility === "private"
                ? (useAuthStore.getState?.()?.user?.id ?? null)
                : null,
          }
        : {};
      update((tree) => ({
        ...tree,
        docs: tree.docs.map((d) =>
          d.id === id ? { ...d, folderId, ...visPatch } : d,
        ),
      }));
      if (prevDetail) {
        qc.setQueryData<Doc>(docKeys.detail(wsId, id), {
          ...prevDetail,
          folderId,
          ...visPatch,
        });
      }
      return { prevTree, prevDetail };
    },
    onError: (_err, { id }, ctx) => {
      if (ctx?.prevTree !== undefined) {
        qc.setQueryData(docKeys.tree(wsId), ctx.prevTree);
      }
      if (ctx?.prevDetail !== undefined) {
        qc.setQueryData(docKeys.detail(wsId, id), ctx.prevDetail);
      }
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: docKeys.all(wsId) });
    },
  });
}

// Confirmation delete awaits the server before mutating tree cache or navigating
// (never optimistically delete entities).
export function useDeleteDoc() {
  const { qc, wsId, update } = useDocTreeCache();
  return useMutation({
    mutationFn: (id: string) => api.deleteDoc(id),
    onSuccess: (_data, id) => {
      qc.invalidateQueries({ queryKey: docKeys.all(wsId) });
      update((tree) => ({
        ...tree,
        docs: tree.docs.filter((d) => d.id !== id),
      }));
      qc.removeQueries({ queryKey: docKeys.detail(wsId, id) });
    },
  });
}

export function useCreateDocFolder() {
  const { qc, wsId, update } = useDocTreeCache();
  return useMutation({
    mutationFn: (data: CreateDocFolderRequest) => api.createDocFolder(data),
    onSuccess: (folder) => {
      qc.invalidateQueries({ queryKey: docKeys.all(wsId) });
      update((tree) => ({
        ...tree,
        folders: [...tree.folders.filter((f) => f.id !== folder.id), folder],
      }));
    },
  });
}

export function useRenameDocFolder() {
  const { qc, wsId, update } = useDocTreeCache();
  return useMutation({
    mutationFn: ({ id, title }: { id: string; title: string }) =>
      api.renameDocFolder(id, title),
    onMutate: ({ id, title }) => {
      void qc.cancelQueries({ queryKey: docKeys.tree(wsId) });
      const prevTree = qc.getQueryData<DocTree>(docKeys.tree(wsId));
      update((tree) => ({
        ...tree,
        folders: tree.folders.map((f) => (f.id === id ? { ...f, title } : f)),
      }));
      return { prevTree };
    },
    onError: (_err, _vars, ctx) => {
      if (ctx?.prevTree !== undefined) {
        qc.setQueryData(docKeys.tree(wsId), ctx.prevTree);
      }
    },
    onSuccess: (folder) => {
      update((tree) => ({
        ...tree,
        folders: tree.folders.map((f) => (f.id === folder.id ? folder : f)),
      }));
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: docKeys.all(wsId) });
    },
  });
}

export function useMoveDocFolder() {
  const { qc, wsId, update } = useDocTreeCache();
  return useMutation({
    mutationFn: ({
      id,
      parentId,
      visibility,
    }: {
      id: string;
      parentId: string | null;
      visibility?: DocVisibility;
    }) =>
      visibility
        ? api.moveDocFolder(id, parentId, visibility)
        : api.moveDocFolder(id, parentId),
    onMutate: ({ id, parentId, visibility }) => {
      void qc.cancelQueries({ queryKey: docKeys.tree(wsId) });
      const prevTree = qc.getQueryData<DocTree>(docKeys.tree(wsId));
      update((tree) => {
        if (!canMoveFolder(tree.folders, id, parentId)) return tree;
        const subtreeIds = new Set([id]);
        if (visibility) {
          let grew = true;
          while (grew) {
            grew = false;
            for (const f of tree.folders) {
              if (f.parentId && subtreeIds.has(f.parentId) && !subtreeIds.has(f.id)) {
                subtreeIds.add(f.id);
                grew = true;
              }
            }
          }
        }
        const visPatch = visibility
          ? {
              visibility,
              ownerId:
                visibility === "private"
                  ? (useAuthStore.getState?.()?.user?.id ?? null)
                  : null,
            }
          : {};
        return {
          ...tree,
          folders: tree.folders.map((f) => {
            if (f.id === id) {
              return { ...f, parentId, ...visPatch };
            }
            if (visibility && subtreeIds.has(f.id)) {
              return { ...f, ...visPatch };
            }
            return f;
          }),
          docs: visibility
            ? tree.docs.map((d) =>
                d.folderId && subtreeIds.has(d.folderId) ? { ...d, ...visPatch } : d,
              )
            : tree.docs,
        };
      });
      return { prevTree };
    },
    onError: (_err, _vars, ctx) => {
      if (ctx?.prevTree !== undefined) {
        qc.setQueryData(docKeys.tree(wsId), ctx.prevTree);
      }
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: docKeys.all(wsId) });
    },
  });
}

export function useReorderDocTree() {
  const { qc, wsId, update } = useDocTreeCache();
  return useMutation({
    mutationFn: (req: ReorderDocTreeRequest) => api.reorderDocTree(req),
    onMutate: (req) => {
      void qc.cancelQueries({ queryKey: docKeys.tree(wsId) });
      const previous = qc.getQueryData<DocTree>(docKeys.tree(wsId));
      const rank = new Map(req.orderedIds.map((id, i) => [id, i]));
      const offset = req.orderedIds.length + 1;
      const targetVis = req.visibility ?? "workspace";
      update((tree) => {
        if (req.kind === "folder") {
          return {
            ...tree,
            folders: tree.folders.map((folder) => {
              const pos = rank.get(folder.id);
              if (pos !== undefined) {
                return { ...folder, parentId: req.parentId, position: pos };
              }
              if (
                folder.parentId === req.parentId &&
                (req.parentId !== null || folder.visibility === targetVis) &&
                folder.position != null
              ) {
                return { ...folder, position: Math.max(folder.position, 0) + offset };
              }
              return folder;
            }),
          };
        }
        return {
          ...tree,
          docs: tree.docs.map((doc) => {
            const pos = rank.get(doc.id);
            if (pos !== undefined) {
              return { ...doc, folderId: req.parentId, position: pos };
            }
            if (
              doc.folderId === req.parentId &&
              (req.parentId !== null || doc.visibility === targetVis) &&
              doc.position != null
            ) {
              return { ...doc, position: Math.max(doc.position, 0) + offset };
            }
            return doc;
          }),
        };
      });
      return { previous };
    },
    onError: (_err, _req, context) => {
      if (context?.previous) {
        qc.setQueryData(docKeys.tree(wsId), context.previous);
      }
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: docKeys.all(wsId) });
    },
  });
}

// Confirmation delete awaits the server before mutating tree cache or navigating
// (never optimistically delete entities).
export function useDeleteDocFolder() {
  const { qc, wsId, update } = useDocTreeCache();
  return useMutation({
    mutationFn: (id: string) => api.deleteDocFolder(id),
    onSuccess: (_data, id) => {
      qc.invalidateQueries({ queryKey: docKeys.all(wsId) });
      update((tree) => ({
        ...tree,
        folders: tree.folders.filter((f) => f.id !== id),
      }));
    },
  });
}

/** Comment writes refetch the doc's discussions; the server is the source of truth. */
function useDocCommentsInvalidate() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return (docId: string) => qc.invalidateQueries({ queryKey: docKeys.comments(wsId, docId) });
}

export function useCreateDocComment(docId: string) {
  const invalidate = useDocCommentsInvalidate();
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: (data: CreateDocCommentRequest) => api.createDocComment(docId, data),
    onSettled: () => {
      invalidate(docId);
      // A comment can start, or fold into, an agent's run.
      qc.invalidateQueries({ queryKey: docKeys.tasks(wsId, docId) });
    },
  });
}

/** Stops an agent's run on one of the doc's discussions. */
export function useCancelDocTaskRun(docId: string) {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: (taskId: string) => api.cancelTaskById(taskId),
    onSettled: () => qc.invalidateQueries({ queryKey: docKeys.tasks(wsId, docId) }),
  });
}

export function useSetDocCommentResolved(docId: string) {
  const invalidate = useDocCommentsInvalidate();
  return useMutation({
    mutationFn: ({ commentId, resolved }: { commentId: string; resolved: boolean }) =>
      api.setDocCommentResolved(docId, commentId, resolved),
    onSettled: () => invalidate(docId),
  });
}

export function useDeleteDocComment(docId: string) {
  const invalidate = useDocCommentsInvalidate();
  return useMutation({
    mutationFn: (commentId: string) => api.deleteDocComment(docId, commentId),
    onSettled: () => invalidate(docId),
  });
}
