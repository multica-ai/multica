import { create } from "zustand";
import type { Attachment, Comment, TimelineEntry } from "../../types";
import { createSafeId } from "../../utils";
import { sortTimelineEntriesAsc } from "../timeline-sort";

export type PendingCommentStatus = "pending" | "failed";

export interface PendingComment {
  clientId: string;
  issueId: string;
  authorId: string;
  content: string;
  type: string;
  parentId: string | null;
  attachmentIds?: string[];
  attachments: Attachment[];
  suppressAgentIds?: string[];
  steerTaskIds?: string[];
  createdAt: string;
  status: PendingCommentStatus;
  errorMessage?: string;
  /**
   * Bound when a `comment:created` WebSocket event arrives before the HTTP
   * response for `useCreateComment`. Once set, timeline merging hides this
   * pending bubble in favor of the authoritative server entry while `onSuccess`
   * finishes reconciling steer receipts and removes the record cleanly.
   */
  serverId?: string;
  /**
   * Stable Idempotency-Key for this composed message (GH #12953). Generated
   * once on enqueue and reused on retry so a timed-out POST that already
   * committed server-side cannot create a duplicate comment.
   */
  idempotencyKey: string;
}

export interface EnqueuePendingCommentInput {
  issueId: string;
  authorId: string;
  content: string;
  type?: string;
  parentId?: string | null;
  attachmentIds?: string[];
  attachments?: Attachment[];
  suppressAgentIds?: string[];
  steerTaskIds?: string[];
  createdAt?: string;
  /** Optional pre-generated Idempotency-Key; otherwise created here. */
  idempotencyKey?: string;
}

interface PendingCommentsStore {
  byIssue: Record<string, PendingComment[]>;
  enqueue: (input: EnqueuePendingCommentInput) => PendingComment;
  markPending: (issueId: string, clientId: string) => void;
  markFailed: (issueId: string, clientId: string, errorMessage?: string) => void;
  /**
   * Reconciles an incoming `comment:created` WS event against the oldest
   * unmatched `pending` entry with matching author, parent, and content.
   * Returns the matched `clientId` or `null`.
   */
  matchIncomingComment: (
    issueId: string,
    comment: Pick<Comment, "id" | "author_type" | "author_id" | "parent_id" | "content">,
  ) => string | null;
  remove: (issueId: string, clientId: string) => void;
  getById: (issueId: string, clientId: string) => PendingComment | undefined;
  clearIssue: (issueId: string) => void;
  reset: () => void;
}

/** Stable empty list so Zustand selectors never allocate on cache misses. */
export const EMPTY_PENDING_COMMENTS: readonly PendingComment[] = [];

let pendingCommentSeq = 0;

/**
 * Bounded session map keeping React / Virtuoso keys stable when an optimistic
 * pending comment (`pending-comment-N`) reconciles to its authoritative server
 * UUID. Without this, replacing the id tears down and remounts the enclosing
 * CommentCard / VirtualThreadRow on confirmation.
 */
const MAX_STABLE_COMMENT_KEYS = 500;
const serverIdToClientKey = new Map<string, string>();
const clientIdToServerId = new Map<string, string>();

export function recordCommittedCommentId(clientId: string, serverId: string): void {
  const prevServer = clientIdToServerId.get(clientId);
  if (prevServer && prevServer !== serverId) {
    serverIdToClientKey.delete(prevServer);
  }
  serverIdToClientKey.delete(serverId);
  serverIdToClientKey.set(serverId, clientId);
  clientIdToServerId.delete(clientId);
  clientIdToServerId.set(clientId, serverId);
  if (serverIdToClientKey.size > MAX_STABLE_COMMENT_KEYS) {
    const oldestServer = serverIdToClientKey.keys().next().value;
    if (oldestServer !== undefined) {
      const oldestClient = serverIdToClientKey.get(oldestServer);
      serverIdToClientKey.delete(oldestServer);
      if (oldestClient !== undefined && clientIdToServerId.get(oldestClient) === oldestServer) {
        clientIdToServerId.delete(oldestClient);
      }
    }
  }
}

/** Stable React/Virtuoso key for a comment id across its pending -> committed handoff. */
export function stableCommentKey(commentId: string): string {
  return serverIdToClientKey.get(commentId) ?? commentId;
}

/** Server comment id bound to an optimistic `clientId`, once confirmed. */
export function resolvedServerCommentId(clientId: string): string | undefined {
  return clientIdToServerId.get(clientId);
}

/** True when `commentId` was committed from a local optimistic send in this session. */
export function isLocallyCommittedComment(commentId: string): boolean {
  return serverIdToClientKey.has(commentId);
}

export function createPendingCommentId(): string {
  return `pending-comment-${++pendingCommentSeq}`;
}

export function isPendingCommentId(id: string): boolean {
  return id.startsWith("pending-comment-");
}

export function selectPendingComments(
  issueId: string,
): (state: PendingCommentsStore) => readonly PendingComment[] {
  return (state) => state.byIssue[issueId] ?? EMPTY_PENDING_COMMENTS;
}

/**
 * Headless state machine for optimistic comments on an issue timeline.
 *
 * State transitions per `clientId`:
 * - `enqueue` -> `pending`
 * - `comment:created` WS match -> `serverId` bound (hidden from merged timeline)
 * - HTTP `onSuccess` -> removed (server entry + steer receipts live in Query cache)
 * - HTTP `onError` -> `failed` (preserved for Retry / Edit / Discard)
 * - Retry -> `markPending` (`failed` -> `pending`)
 * - Edit / Discard -> `remove`
 *
 * Stored outside the TanStack Query timeline cache so background refetches or
 * WS reconnect invalidations cannot wipe out an in-flight or failed comment.
 */
export const usePendingCommentsStore = create<PendingCommentsStore>((set, get) => ({
  byIssue: {},

  enqueue(input) {
    const entry: PendingComment = {
      clientId: createPendingCommentId(),
      issueId: input.issueId,
      authorId: input.authorId,
      content: input.content,
      type: input.type ?? "comment",
      parentId: input.parentId ?? null,
      attachmentIds: input.attachmentIds,
      attachments: input.attachments ?? [],
      suppressAgentIds: input.suppressAgentIds,
      steerTaskIds: input.steerTaskIds,
      createdAt: input.createdAt ?? new Date().toISOString(),
      status: "pending",
      idempotencyKey: input.idempotencyKey ?? createSafeId(),
    };
    set((state) => {
      const current = state.byIssue[input.issueId] ?? [];
      return {
        byIssue: {
          ...state.byIssue,
          [input.issueId]: [...current, entry],
        },
      };
    });
    return entry;
  },

  markPending(issueId, clientId) {
    set((state) => {
      const list = state.byIssue[issueId];
      if (!list) return state;
      let changed = false;
      const next = list.map((item) => {
        if (item.clientId !== clientId) return item;
        changed = true;
        return {
          ...item,
          status: "pending" as const,
          errorMessage: undefined,
          serverId: undefined,
        };
      });
      if (!changed) return state;
      return { byIssue: { ...state.byIssue, [issueId]: next } };
    });
  },

  markFailed(issueId, clientId, errorMessage) {
    set((state) => {
      const list = state.byIssue[issueId];
      if (!list) return state;
      let changed = false;
      const next = list.map((item) => {
        if (item.clientId !== clientId) return item;
        changed = true;
        return {
          ...item,
          status: "failed" as const,
          errorMessage,
          serverId: undefined,
        };
      });
      if (!changed) return state;
      return { byIssue: { ...state.byIssue, [issueId]: next } };
    });
  },

  matchIncomingComment(issueId, comment) {
    if (comment.author_type !== "member") return null;
    const list = get().byIssue[issueId];
    if (!list || list.length === 0) return null;
    const normalizedParent = comment.parent_id ?? null;
    const normalizedContent = comment.content.trim();
    const match = list.find(
      (item) =>
        item.status === "pending" &&
        !item.serverId &&
        item.authorId === comment.author_id &&
        (item.parentId ?? null) === normalizedParent &&
        item.content.trim() === normalizedContent,
    );
    if (!match) return null;
    recordCommittedCommentId(match.clientId, comment.id);
    set((state) => {
      const current = state.byIssue[issueId];
      if (!current) return state;
      return {
        byIssue: {
          ...state.byIssue,
          [issueId]: current.map((item) =>
            item.clientId === match.clientId
              ? { ...item, serverId: comment.id }
              : item,
          ),
        },
      };
    });
    return match.clientId;
  },

  remove(issueId, clientId) {
    set((state) => {
      const list = state.byIssue[issueId];
      if (!list) return state;
      const next = list.filter((item) => item.clientId !== clientId);
      if (next.length === list.length) return state;
      if (next.length === 0) {
        const rest = { ...state.byIssue };
        delete rest[issueId];
        return { byIssue: rest };
      }
      return { byIssue: { ...state.byIssue, [issueId]: next } };
    });
  },

  getById(issueId, clientId) {
    return get().byIssue[issueId]?.find((item) => item.clientId === clientId);
  },

  clearIssue(issueId) {
    set((state) => {
      if (!(issueId in state.byIssue)) return state;
      const rest = { ...state.byIssue };
      delete rest[issueId];
      return { byIssue: rest };
    });
  },

  reset() {
    serverIdToClientKey.clear();
    clientIdToServerId.clear();
    set({ byIssue: {} });
  },
}));

export function pendingCommentToTimelineEntry(
  item: PendingComment,
): TimelineEntry {
  return {
    type: "comment",
    id: item.clientId,
    actor_type: "member",
    actor_id: item.authorId,
    content: item.content,
    parent_id: item.parentId,
    comment_type: item.type,
    reactions: [],
    attachments: item.attachments,
    created_at: item.createdAt,
    updated_at: item.createdAt,
    optimistic_status: item.status,
    optimistic_error: item.errorMessage,
  };
}

/**
 * Merges server timeline entries with active optimistic/failed comments.
 * Returns the original `timeline` reference unchanged when there are no visible
 * pending entries so downstream `React.memo` trees keep referential stability.
 */
export function mergeTimelineWithPendingComments(
  timeline: TimelineEntry[],
  pending: readonly PendingComment[],
): TimelineEntry[] {
  if (pending.length === 0) return timeline;
  const serverIds = new Set(timeline.map((entry) => entry.id));
  const visible = pending.filter(
    (item) =>
      (!item.serverId || !serverIds.has(item.serverId)) &&
      !serverIds.has(item.clientId),
  );
  if (visible.length === 0) return timeline;
  return sortTimelineEntriesAsc([
    ...timeline,
    ...visible.map(pendingCommentToTimelineEntry),
  ]);
}
