// @vitest-environment node
import type { ReactElement } from "react";
import type { Issue, TimelineEntry } from "@multica/core/types";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useMobileHandoffExpandStore } from "@/data/stores/handoff-expand-store";
import { TimelineList } from "./timeline-list";

// Mobile has no React renderer, so a minimal hook runner drives the real
// component: state, refs, memos, external-store subscriptions and effects with
// dependency checks, and re-renders until state settles.
const runner = vi.hoisted(() => {
  type Slot = {
    value?: unknown;
    deps?: readonly unknown[];
    cleanup?: (() => void) | void;
    unsub?: () => void;
    subscribe?: (onStoreChange: () => void) => () => void;
    getSnapshot?: () => unknown;
  };
  const slots: Slot[] = [];
  let cursor = 0;
  let dirty = false;
  let pending: { slot: Slot; effect: () => (() => void) | void }[] = [];

  const changed = (slot: Slot, deps?: readonly unknown[]) =>
    !deps || !slot.deps || deps.length !== slot.deps.length || deps.some((dep, i) => !Object.is(dep, slot.deps![i]));
  const next = (): Slot => (slots[cursor++] ??= {});

  const hooks = {
    useState<T>(initial: T | (() => T)) {
      const slot = next();
      if (!("value" in slot)) slot.value = typeof initial === "function" ? (initial as () => T)() : initial;
      const set = (update: T | ((prev: T) => T)) => {
        const value = typeof update === "function" ? (update as (prev: T) => T)(slot.value as T) : update;
        if (Object.is(value, slot.value)) return;
        slot.value = value;
        dirty = true;
      };
      return [slot.value as T, set] as const;
    },
    useRef<T>(initial: T) {
      const slot = next();
      if (!("value" in slot)) slot.value = { current: initial };
      return slot.value as { current: T };
    },
    useMemo<T>(create: () => T, deps: readonly unknown[]) {
      const slot = next();
      if (changed(slot, deps)) {
        slot.value = create();
        slot.deps = deps;
      }
      return slot.value as T;
    },
    useCallback<T>(callback: T, deps: readonly unknown[]) {
      return hooks.useMemo(() => callback, deps);
    },
    useEffect(effect: () => (() => void) | void, deps?: readonly unknown[]) {
      const slot = next();
      if (!changed(slot, deps)) return;
      slot.deps = deps;
      pending.push({ slot, effect });
    },
    useSyncExternalStore<T>(
      subscribe: (onStoreChange: () => void) => () => void,
      getSnapshot: () => T,
    ) {
      const slot = next();
      const snapshot = getSnapshot();
      slot.value = snapshot;
      slot.getSnapshot = getSnapshot;
      if (slot.subscribe !== subscribe) {
        slot.unsub?.();
        slot.subscribe = subscribe;
        slot.unsub = subscribe(() => {
          const nextSnapshot = slot.getSnapshot?.();
          if (!Object.is(nextSnapshot, slot.value)) {
            dirty = true;
          }
        });
      }
      return snapshot;
    },
    useDebugValue() {},
  };

  function render<P>(component: (props: P) => unknown, props: P) {
    let output: unknown;
    for (let pass = 0; pass < 10; pass++) {
      cursor = 0;
      dirty = false;
      output = component(props);
      const effects = pending;
      pending = [];
      for (const { slot, effect } of effects) {
        slot.cleanup?.();
        slot.cleanup = effect();
      }
      if (!dirty) return output;
    }
    throw new Error("render did not settle");
  }

  function reset() {
    for (const slot of slots) {
      slot.cleanup?.();
      slot.unsub?.();
    }
    slots.length = 0;
    pending = [];
  }

  return { hooks, render, reset };
});

vi.mock("react", async (importOriginal) => {
  const actual = await importOriginal<typeof import("react")>();
  const patched = { ...actual, ...runner.hooks };
  return { ...patched, default: patched };
});
vi.mock("react-native", () => ({
  ActivityIndicator: "ActivityIndicator", Pressable: "Pressable", RefreshControl: "RefreshControl", View: "View",
}));
vi.mock("@shopify/flash-list", () => ({ FlashList: "FlashList" }));
vi.mock("@expo/vector-icons", () => ({ Ionicons: "Ionicons" }));
vi.mock("@tanstack/react-query", () => ({ useQuery: () => ({ data: [] }) }));
vi.mock("@/components/ui/text", () => ({ Text: "Text" }));
vi.mock("./issue-header-card", () => ({ IssueHeaderCard: "IssueHeaderCard" }));
vi.mock("./issue-description", () => ({ IssueDescription: "IssueDescription" }));
vi.mock("./issue-reaction-row", () => ({ IssueReactionRow: "IssueReactionRow" }));
vi.mock("./activity-row", () => ({ ActivityRow: "ActivityRow" }));
vi.mock("./comment-card", () => ({
  CommentCard: "CommentCard",
  MobileTopLevelHandoffFoldBar: "MobileTopLevelHandoffFoldBar",
  MobileTopLevelHandoffCollapseBar: "MobileTopLevelHandoffCollapseBar",
}));
vi.mock("@/data/stores/last-viewed-store", () => ({
  useLastViewedStore: Object.assign(
    (select: (state: unknown) => unknown) => select({ markViewed: vi.fn() }),
    { getState: () => ({ getLastViewed: () => undefined }) },
  ),
}));
vi.mock("expo-secure-store", () => ({
  getItemAsync: vi.fn().mockResolvedValue(null),
  setItemAsync: vi.fn().mockResolvedValue(undefined),
}));
vi.mock("@/data/stores/handoff-expand-store", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/data/stores/handoff-expand-store")>();
  const store = actual.useMobileHandoffExpandStore;
  const bound = Object.assign(
    <T,>(selector: (state: ReturnType<typeof store.getState>) => T): T =>
      runner.hooks.useSyncExternalStore(store.subscribe, () => selector(store.getState())),
    store,
  );
  return {
    ...actual,
    useMobileHandoffExpandStore: bound,
  };
});
vi.mock("@/lib/markdown/image-sequence", () => ({ ImageSequenceProvider: "ImageSequenceProvider" }));
vi.mock("@/data/queries/issues", () => ({
  issueAttachmentsOptions: () => ({}),
  issueTasksOptions: () => ({}),
}));
vi.mock("@/data/workspace-store", () => ({
  useWorkspaceStore: (select: (state: unknown) => unknown) => select({ currentWorkspaceId: "workspace-1" }),
}));
vi.mock("@/lib/use-color-scheme", () => ({ useColorScheme: () => ({ colorScheme: "light" }) }));
vi.mock("@/lib/theme", () => ({ THEME: { light: {} } }));
vi.mock("@/lib/i18n", () => ({ useT: () => ({ t: (key: string) => key }) }));
vi.mock("@/data/comment-select-store", () => ({
  useCommentSelectStore: (select: (state: unknown) => unknown) => select({ selectingId: null }),
}));

type Element = ReactElement<{ children?: unknown; data?: unknown[]; renderItem?: (info: { item: unknown }) => Element; highlightedCommentId?: string | null }>;

const root: TimelineEntry = {
  type: "comment", id: "root", actor_type: "member", actor_id: "user-1", content: "Earlier comment",
  parent_id: null, created_at: "2026-11-15T17:00:00Z", updated_at: "2026-11-15T17:00:00Z",
};
const notice: TimelineEntry = {
  ...root, id: "failure-notice", actor_type: "agent", actor_id: "agent-1", comment_type: "system",
  source_task_id: "task-1", parent_id: "root", created_at: "2026-11-15T17:01:00Z",
};

function findList(node: unknown): Element | undefined {
  if (!node || typeof node !== "object") return undefined;
  if (Array.isArray(node)) {
    for (const child of node) {
      const found = findList(child);
      if (found) return found;
    }
    return undefined;
  }
  const element = node as Element;
  if (element.type === "FlashList") return element;
  return findList(element.props?.children);
}

function open(entries: TimelineEntry[], nonce = "tap-1", highlightCommentId = "task-1") {
  const tree = runner.render(TimelineList, {
    issue: { id: "issue-1", identifier: "MUL-1", description: "" } as Issue,
    entries,
    timelineLoading: false,
    refreshing: false,
    onRefresh: () => {},
    highlightCommentId,
    highlightNonce: nonce,
  });
  const list = findList(tree)!;
  const items = list.props.data as { kind: string; id: string }[];
  const firstRow = items.find((item) => item.kind === "row");
  return {
    rows: items.length,
    items,
    highlight: firstRow
      ? list.props.renderItem!({ item: firstRow }).props.highlightedCommentId
      : null,
  };
}

describe("TimelineList deep-link highlight", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    useMobileHandoffExpandStore.setState({
      autoFoldAgentHandoffs: true,
      prefHydrated: true,
      expandedByIssue: {},
    });
  });
  afterEach(() => {
    runner.reset();
    vi.useRealTimers();
  });

  it("highlights a failure notice that arrives in a thread after a cached timeline opens", () => {
    const first = open([root]);
    expect({ rows: first.rows, highlight: first.highlight }).toEqual({ rows: 1, highlight: null });
    const second = open([root, notice]);
    expect({ rows: second.rows, highlight: second.highlight }).toEqual({ rows: 1, highlight: "failure-notice" });
  });

  it("highlights once per opening", () => {
    expect(open([root, notice]).highlight).toBe("failure-notice");
    vi.advanceTimersByTime(5000);
    expect(open([root, notice]).highlight).toBeNull();
    expect(open([root, { ...notice }]).highlight).toBeNull();
    expect(open([root, notice], "tap-2").highlight).toBe("failure-notice");
  });

  it("expands a folded top-level handoff once per notification tap, allows manual collapse, and re-expands on re-tap", () => {
    const entries: TimelineEntry[] = [
      {
        type: "comment", id: "top-1", actor_type: "agent", actor_id: "agent-lead",
        content: "Dispatching [@Builder](mention://agent/agent-builder)",
        parent_id: null, created_at: "2026-11-15T17:00:00Z", updated_at: "2026-11-15T17:00:00Z",
        handoff_foldable: true,
      },
      {
        type: "comment", id: "top-2", actor_type: "agent", actor_id: "agent-builder",
        content: "Done, handing to [@Reviewer](mention://agent/agent-reviewer)",
        parent_id: null, created_at: "2026-11-15T17:01:00Z", updated_at: "2026-11-15T17:01:00Z",
        handoff_foldable: true,
      },
      {
        type: "comment", id: "top-3", actor_type: "agent", actor_id: "agent-reviewer",
        content: "Final approval summary",
        parent_id: null, created_at: "2026-11-15T17:02:00Z", updated_at: "2026-11-15T17:02:00Z",
        handoff_foldable: false,
      },
    ];

    let storeWrites = 0;
    const unsub = useMobileHandoffExpandStore.subscribe(() => {
      storeWrites += 1;
    });

    // First tap: expands top-2 exactly once and settles without update-depth loop.
    const first = open(entries, "tap-1", "top-2");
    expect(storeWrites).toBe(1);
    expect(first.highlight).toBe("top-2");
    expect(useMobileHandoffExpandStore.getState().expandedByIssue["issue-1"]?.has("top-2")).toBe(true);
    expect(first.items.some((item) => item.kind === "row" && item.id === "top-2")).toBe(true);

    // Manual collapse while still viewing the same notification must stick.
    useMobileHandoffExpandStore.getState().setExpanded("issue-1", ["top-2"], false);
    expect(storeWrites).toBe(2);
    const collapsed = open(entries, "tap-1", "top-2");
    expect(storeWrites).toBe(2);
    expect(useMobileHandoffExpandStore.getState().expandedByIssue["issue-1"]).toBeUndefined();
    expect(collapsed.items.some((item) => item.kind === "handoff-fold-bar")).toBe(true);

    // Re-tapping the same inbox notification (new nonce) expands and highlights again.
    const retap = open(entries, "tap-2", "top-2");
    expect(storeWrites).toBe(3);
    expect(retap.highlight).toBe("top-2");
    expect(useMobileHandoffExpandStore.getState().expandedByIssue["issue-1"]?.has("top-2")).toBe(true);
    expect(retap.items.some((item) => item.kind === "row" && item.id === "top-2")).toBe(true);

    unsub();
  });

  it("expands a folded in-thread reply once per notification tap, allows manual collapse, and re-expands on re-tap", () => {
    const entries: TimelineEntry[] = [
      root,
      {
        type: "comment", id: "reply-1", actor_type: "agent", actor_id: "agent-lead",
        content: "Kicking off [@Builder](mention://agent/agent-builder)",
        parent_id: "root", created_at: "2026-11-15T17:01:00Z", updated_at: "2026-11-15T17:01:00Z",
        handoff_foldable: true,
      },
      {
        type: "comment", id: "reply-2", actor_type: "agent", actor_id: "agent-builder",
        content: "PR ready, handing to [@Reviewer](mention://agent/agent-reviewer)",
        parent_id: "root", created_at: "2026-11-15T17:02:00Z", updated_at: "2026-11-15T17:02:00Z",
        handoff_foldable: true,
      },
      {
        type: "comment", id: "reply-3", actor_type: "agent", actor_id: "agent-reviewer",
        content: "Approved!",
        parent_id: "root", created_at: "2026-11-15T17:03:00Z", updated_at: "2026-11-15T17:03:00Z",
        handoff_foldable: false,
      },
    ];

    let storeWrites = 0;
    const unsub = useMobileHandoffExpandStore.subscribe(() => {
      storeWrites += 1;
    });

    const first = open(entries, "tap-1", "reply-2");
    expect(storeWrites).toBe(1);
    expect(first.highlight).toBe("reply-2");
    expect(useMobileHandoffExpandStore.getState().expandedByIssue["issue-1"]?.has("reply-2")).toBe(true);

    // Manual collapse of the expanded group sticks on re-render with same stamp.
    useMobileHandoffExpandStore.getState().setExpanded("issue-1", ["reply-1", "reply-2"], false);
    expect(storeWrites).toBe(2);
    open(entries, "tap-1", "reply-2");
    expect(storeWrites).toBe(2);
    expect(useMobileHandoffExpandStore.getState().expandedByIssue["issue-1"]).toBeUndefined();

    // Re-tap with new nonce re-expands and re-highlights.
    const retap = open(entries, "tap-2", "reply-2");
    expect(storeWrites).toBe(3);
    expect(retap.highlight).toBe("reply-2");
    expect(useMobileHandoffExpandStore.getState().expandedByIssue["issue-1"]?.has("reply-2")).toBe(true);

    unsub();
  });
});
