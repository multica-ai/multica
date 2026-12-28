import { forwardRef, useEffect, useRef, useState, useImperativeHandle } from "react";
import { beforeEach, vi, type Mock } from "vitest";
import { render, type RenderResult } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { Issue, IssueStatusEntry, TimelineEntry } from "@multica/core/types";
import { useResolvedExpandStore } from "@multica/core/issues/stores/resolved-expand-store";
import { useHandoffExpandStore } from "@multica/core/issues/stores/handoff-expand-store";
import { issueTextKey, setUnsavedIssueText } from "@multica/core/issues/stores/unsaved-issue-text-store";
import { useCommentBodyFoldStore } from "@multica/core/issues/stores/comment-body-fold-store";
import { useCommentCollapseStore, useCommentComposerStore } from "@multica/core/issues/stores";
import { issueStatusKeys } from "@multica/core/issue-statuses";
import { I18nProvider } from "@multica/core/i18n/react";
import enAgents from "../locales/en/agents.json";
import enCommon from "../locales/en/common.json";
import enInbox from "../locales/en/inbox.json";
import enIssues from "../locales/en/issues.json";
import { useIssueSidebarSectionsStore } from "@multica/core/issues/stores/issue-sidebar-sections-store";

export const TEST_RESOURCES = { en: { agents: enAgents, common: enCommon, inbox: enInbox, issues: enIssues } };

const mockViewport = vi.hoisted(() => ({ isMobile: false }));
const mockSidebarPanel = vi.hoisted(() => ({ collapsed: false }));
const mockLocalDirectoryHint: Mock = vi.hoisted(() => vi.fn());
vi.mock("../projects/components/local-directory-hint", () => ({
  LocalDirectoryHint: (props: unknown) => {
    mockLocalDirectoryHint(props);
    return null;
  },
}));

// Counts MockContentEditor mounts. This pins the description to exactly one
// eager editor per issue and catches stale editor reuse across issue switches.
const contentEditorMounts = vi.hoisted(() => ({ count: 0 }));
// Every ReadonlyContent render, by content. A comment card renders its body
// through it, so this counts card renders without reaching into the card.
const readonlyContentRenders = vi.hoisted(() => [] as string[]);
const descriptionSelectionAction = vi.hoisted(() => ({ current: undefined as { label: string; onSelect: () => void } | undefined }));
// Stable empty-attachments reference: the real store returns a shared constant
// so the `useCommentDraftStore(s => s.getAttachments(key))` selector keeps a
// stable identity. A fresh `[]` per call would loop useSyncExternalStore.
const emptyDraftAttachments = vi.hoisted(() => [] as unknown[]);

vi.mock("@multica/ui/hooks/use-mobile", () => ({
  useIsMobile: () => mockViewport.isMobile,
  useIsCompact: () => mockViewport.isMobile,
  useMobileBreakpoint: () => mockViewport.isMobile,
}));

// useWorkspaceId() derives from useCurrentWorkspace (relative import inside
// @multica/core/hooks.tsx). vi.mock("@multica/core/paths") only intercepts
// the bare-specifier, not the internal relative import. Mock the hooks module
// directly so the bridge hook returns the test UUID.
vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

// ---------------------------------------------------------------------------
// Mocks
// ---------------------------------------------------------------------------

// Mock @multica/core/auth
export const mockAuthUser = { id: "user-1", email: "test@test.com", name: "Test User" };
vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign(
    (selector?: any) => {
      const state = { user: mockAuthUser, isAuthenticated: true };
      return selector ? selector(state) : state;
    },
    { getState: () => ({ user: mockAuthUser, isAuthenticated: true }) },
  ),
  registerAuthStore: vi.fn(),
  createAuthStore: vi.fn(),
}));

// Mock @multica/core/workspace/hooks
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({
    getMemberName: (id: string) => (id === "user-1" ? "Test User" : "Unknown"),
    getAgentName: (id: string) => (id === "agent-1" ? "Claude Agent" : "Unknown Agent"),
    getActorName: (type: string, id: string) => {
      if (type === "member" && id === "user-1") return "Test User";
      if (type === "agent" && id === "agent-1") return "Claude Agent";
      return "Unknown";
    },
    getActorInitials: (type: string) => (type === "member" ? "TU" : "CA"),
    getActorAvatarUrl: () => null,
  }),
}));

// Mock workspace queries
vi.mock("@multica/core/workspace/queries", () => ({
  memberListOptions: () => ({
    queryKey: ["workspaces", "ws-1", "members"],
    queryFn: () => mockApiObj.listMembers(),
  }),
  agentListOptions: () => ({
    queryKey: ["workspaces", "ws-1", "agents"],
    queryFn: () => mockApiObj.listAgents(),
  }),
  squadListOptions: () => ({
    queryKey: ["workspaces", "ws-1", "squads"],
    queryFn: () => Promise.resolve([]),
  }),
  workspaceListOptions: () => ({
    queryKey: ["workspaces"],
    queryFn: () => Promise.resolve([{ id: "ws-1", name: "Test WS", slug: "test" }]),
  }),
}));

// Mock @multica/core/paths — after the URL-driven workspace refactor,
// useCurrentWorkspace / useWorkspacePaths derive from the workspace slug in
// URL Context. Tests don't mount a real route, so we short-circuit to fixtures.
vi.mock("@multica/core/paths", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/paths")>(
    "@multica/core/paths",
  );
  return {
    ...actual,
    useCurrentWorkspace: () => ({ id: "ws-1", name: "Test WS", slug: "test" }),
    useRequiredWorkspaceSlug: () => "test",
    useWorkspacePaths: () => actual.paths.workspace("test"),
  };
});

const settingsPush: Mock = vi.hoisted(() => vi.fn());

// Mock navigation
vi.mock("../navigation", async () => ({
  // Real hold hook (pure React) the header's Inbox actions read through.
  ...(await vi.importActual<typeof import("../navigation/use-held-until-arrival")>(
    "../navigation/use-held-until-arrival",
  )),
  // Forwards ref: the header wraps the link in `TruncatedTooltip`, which
  // measures the anchor it clones, exactly as the real AppLink supports.
  AppLink: forwardRef<HTMLAnchorElement, any>(function MockAppLink(
    { children, href, ...props },
    ref,
  ) {
    return (
      <a ref={ref} href={href} {...props}>
        {children}
      </a>
    );
  }),
  useNavigation: () => ({
    push: settingsPush,
    pathname: "/issues/issue-1",
    getShareableUrl: (p: string) => `https://app.multica.com${p}`,
  }),
  useBackOrReplace: () => vi.fn(),
  NavigationProvider: ({ children }: { children: React.ReactNode }) => children,
}));

// Mock editor components (Tiptap requires real DOM)
vi.mock("../editor", async () => ({
  // Real lazy-mount controller (pure React, no Tiptap) so readonly-first
  // shell → activate → ready flows behave exactly as in production.
  ...(await vi.importActual<typeof import("../editor/use-lazy-editor")>(
    "../editor/use-lazy-editor",
  )),
  // Real submit gate (pure React) — see comment-composers.test.tsx.
  ...(await vi.importActual<typeof import("../editor/use-upload-gate")>(
    "../editor/use-upload-gate",
  )),
  // Real await-then-render submit hook (pure React) so comment/reply/edit
  // composers run the production submit path.
  ...(await vi.importActual<typeof import("../editor/use-composer-submit")>(
    "../editor/use-composer-submit",
  )),
  useEditorUpload: () => ({
    uploadWithToast: vi.fn(),
    upload: vi.fn(),
    uploading: false,
  }),
  useFileDropZone: () => ({ isDragOver: false, dropZoneProps: {} }),
  FileDropOverlay: () => null,
  // No-op so comment-card's AttachmentList can render without hitting the
  // real API singleton; tests that care about download wiring should write
  // dedicated specs against `use-download-attachment.test.tsx`.
  useDownloadAttachment: () => vi.fn(),
  // Inert preview hook — comment-card's AttachmentList uses it to gate the
  // Eye button. Dedicated coverage lives in attachment-preview-modal.test.tsx.
  useAttachmentPreview: () => ({
    open: vi.fn(),
    tryOpen: () => false,
    modal: null,
  }),
  // Pass-through: the detail page wraps its column in the preview-sequence
  // provider, but paging between files is covered in
  // preview-sequence-context.test.tsx against the real provider.
  PreviewSequenceProvider: ({ children }: { children: React.ReactNode }) =>
    children,
  usePreviewSequence: () => ({ openAt: () => false }),
  collectPreviewSequence: () => [],
  // The real provider is plain context; attachment-thumbnail.test.tsx covers it.
  ...(await vi.importActual<typeof import("../editor/image-thumbnails-context")>(
    "../editor/image-thumbnails-context",
  )),
  // Comment attachments render as their filename — the viewer and file cards
  // have their own suites.
  AttachmentDownloadProvider: ({ children }: { children: React.ReactNode }) =>
    children,
  Attachment: ({ attachment }: { attachment: { filename?: string } }) => (
    <span data-testid="comment-attachment">{attachment.filename}</span>
  ),
  isPreviewable: () => false,
  ReadonlyContent: ({ content }: { content: string }) => {
    readonlyContentRenders.push(content);
    return <div data-testid="readonly-content">{content}</div>;
  },
  ContentEditor: forwardRef(function MockContentEditor(
    {
      defaultValue,
      value: syncedValue,
      onUpdate,
      placeholder,
      flushPendingOnUnmount,
      onReady,
      selectionAction,
    }: any,
    ref: any,
  ) {
    const initialValue = syncedValue ?? defaultValue ?? "";
    if (syncedValue !== undefined) descriptionSelectionAction.current = selectionAction;
    const valueRef = useRef(initialValue);
    const baseRef = useRef(initialValue);
    const [editorValue, setEditorValue] = useState(initialValue);
    // Mirrors the real editor's dirty guard: once the user has typed, an
    // external `value` change is refused so it cannot clobber unsaved bytes.
    // Only the imperative adoptContent channel lands after that point.
    const dirtyRef = useRef(false);
    useEffect(() => {
      contentEditorMounts.count += 1;
      onReady?.();
      // eslint-disable-next-line react-hooks/exhaustive-deps
    }, []);
    useEffect(() => {
      if (syncedValue === undefined || dirtyRef.current) return;
      valueRef.current = syncedValue;
      baseRef.current = syncedValue;
      setEditorValue(syncedValue);
    }, [syncedValue]);
    useImperativeHandle(ref, () => ({
      getMarkdown: () => valueRef.current,
      clearContent: () => {
        valueRef.current = "";
        dirtyRef.current = false;
        setEditorValue("");
      },
      // The real handle applies content the `value` prop cannot land (a dirty
      // editor refuses external syncs) and does so without emitting an update.
      adoptContent: (markdown: string) => {
        valueRef.current = markdown;
        baseRef.current = markdown;
        dirtyRef.current = false;
        setEditorValue(markdown);
      },
      // Every change here reaches the host at once, so none is ever pending.
      flushPendingUpdate: () => null,
      focus: () => {},
      focusAtCoords: () => {},
      // The top-level composer blurs after a posted comment (afterAccepted).
      blur: () => {},
      // Read by the submit-time upload gate; no uploads are exercised here.
      hasActiveUploads: () => false,
      // Placeholder rebuild contract: the real handle draws a card for an
      // upload the document is not showing and reports whether it landed.
      // Mocks track ids only — no document to draw into.
      insertUploadPlaceholder: () => true,
      settleUploadPlaceholder: () => false,
      uploadFile: () => {},
    }));
    return (
      <textarea
        value={editorValue}
        onChange={(e) => {
          valueRef.current = e.target.value;
          dirtyRef.current = true;
          setEditorValue(e.target.value);
          onUpdate?.(e.target.value, baseRef.current);
        }}
        placeholder={placeholder}
        data-testid="rich-text-editor"
        data-flush-on-unmount={flushPendingOnUnmount ? "true" : undefined}
      />
    );
  }),
  TitleEditor: forwardRef(function MockTitleEditor(
    { defaultValue, placeholder, onBlur, onChange, onReady }: any,
    ref: any,
  ) {
    const valueRef = useRef(defaultValue || "");
    const [value, setValue] = useState(defaultValue || "");
    useEffect(() => {
      onReady?.();
      // eslint-disable-next-line react-hooks/exhaustive-deps
    }, []);
    useEffect(() => {
      valueRef.current = defaultValue || "";
      setValue(defaultValue || "");
    }, [defaultValue]);
    useImperativeHandle(ref, () => ({
      getText: () => valueRef.current,
      focus: () => {},
      focusAtCoords: () => {},
    }));
    return (
      <input
        value={value}
        onChange={(e) => {
          valueRef.current = e.target.value;
          setValue(e.target.value);
          onChange?.(e.target.value);
        }}
        onBlur={() => onBlur?.(valueRef.current, defaultValue || "")}
        placeholder={placeholder}
        data-testid="title-editor"
      />
    );
  }),
}));

// Mock common components
vi.mock("../common/actor-avatar", () => ({
  ActorAvatar: ({ actorType, actorId, profileLink }: any) => (
    <span
      data-testid="actor-avatar"
      data-profile-link={profileLink === undefined ? undefined : String(profileLink)}
    >
      {actorType}:{actorId}
    </span>
  ),
}));

vi.mock("../projects/components/project-picker", () => ({
  ProjectPicker: () => <span data-testid="project-picker">Project</span>,
}));

// Mock api
export interface IssueDetailMockApi {
  getBaseUrl: () => string;
  getIssue: Mock;
  listTimeline: Mock;
  listComments: Mock;
  createComment: Mock;
  updateComment: Mock;
  deleteComment: Mock;
  deleteIssue: Mock;
  updateIssue: Mock;
  listIssueSubscribers: Mock;
  subscribeToIssue: Mock;
  unsubscribeFromIssue: Mock;
  unsubscribeFromIssueSubtree: Mock;
  listTasksByIssue: Mock;
  rerunIssue: Mock;
  listTaskMessages: Mock;
  listChildIssues: Mock;
  getIssueTree: Mock;
  getChildIssueProgress: Mock;
  getAgentTaskSnapshot: Mock;
  getWorkspaceWorkingAgents: Mock;
  listProperties: Mock;
  listLabelsForIssue: Mock;
  listIssues: Mock;
  uploadFile: Mock;
  listIssueReactions: Mock;
  addIssueReaction: Mock;
  removeIssueReaction: Mock;
  listAttachments: Mock;
  addCommentReaction: Mock;
  removeCommentReaction: Mock;
  listMembers: Mock;
  listAgents: Mock;
  getAgent: Mock;
  listRuntimes: Mock;
  getProject: Mock;
  listProjects: Mock;
  listIssueSystemWakeups: Mock;
  listPins: Mock;
  resolveComment: Mock;
  unresolveComment: Mock;
  createIssueCollabTicket: Mock;
}

const mockApiObj: IssueDetailMockApi = vi.hoisted(() => ({
  getBaseUrl: () => "",
  getIssue: vi.fn(),
  listTimeline: vi.fn().mockResolvedValue([]),
  listComments: vi.fn().mockResolvedValue([]),
  createComment: vi.fn(),
  updateComment: vi.fn(),
  deleteComment: vi.fn(),
  deleteIssue: vi.fn(),
  updateIssue: vi.fn(),
  listIssueSubscribers: vi.fn().mockResolvedValue([]),
  subscribeToIssue: vi.fn().mockResolvedValue(undefined),
  unsubscribeFromIssue: vi.fn().mockResolvedValue(undefined),
  unsubscribeFromIssueSubtree: vi.fn().mockResolvedValue(undefined),
  listTasksByIssue: vi.fn().mockResolvedValue([]),
  rerunIssue: vi.fn(),
  listTaskMessages: vi.fn().mockResolvedValue([]),
  listChildIssues: vi.fn().mockResolvedValue({ issues: [] }),
  getIssueTree: vi.fn().mockResolvedValue({ root_id: "issue-1", current_id: "issue-1", nodes: [], truncated: false }),
  getChildIssueProgress: vi.fn().mockResolvedValue({ progress: [] }),
  getAgentTaskSnapshot: vi.fn().mockResolvedValue([]),
  // The sub-issues header chip reads this narrowed to the parent issue.
  getWorkspaceWorkingAgents: vi.fn().mockResolvedValue([]),
  listProperties: vi.fn().mockResolvedValue({ properties: [], total: 0 }),
  listLabelsForIssue: vi.fn().mockResolvedValue({ labels: [] }),
  listIssues: vi.fn().mockResolvedValue({ issues: [], total: 0 }),
  uploadFile: vi.fn(),
  listIssueReactions: vi.fn().mockResolvedValue([]),
  addIssueReaction: vi.fn(),
  removeIssueReaction: vi.fn(),
  listAttachments: vi.fn().mockResolvedValue([]),
  addCommentReaction: vi.fn(),
  removeCommentReaction: vi.fn(),
  listMembers: vi.fn().mockResolvedValue([{ user_id: "user-1", name: "Test User", email: "test@test.com", role: "admin" }]),
  listAgents: vi.fn().mockResolvedValue([]),
  getAgent: vi.fn().mockResolvedValue(null),
  listRuntimes: vi.fn().mockResolvedValue([]),
  getProject: vi.fn(),
  listProjects: vi.fn().mockResolvedValue({ projects: [] }),
  listIssueSystemWakeups: vi.fn().mockResolvedValue([]),
  listPins: vi.fn().mockResolvedValue([]),
  resolveComment: vi.fn().mockResolvedValue({}),
  unresolveComment: vi.fn().mockResolvedValue({}),
  createIssueCollabTicket: vi.fn().mockResolvedValue({ enabled: false }),
}));

vi.mock("@multica/core/api", () => ({
  api: mockApiObj,
  getApi: () => mockApiObj,
  setApiInstance: vi.fn(),
  errorCode: (error: unknown) =>
    typeof error === "object" && error !== null && "body" in error
      ? (error as { body?: { code?: string } }).body?.code
      : undefined,
}));

// Mock issue config
// Use the real status configuration so category fixtures cannot drift.

// Mock recent issues store
export const mockRecordVisit: Mock = vi.fn();
vi.mock("@multica/core/issues/stores", async () => ({
  // Real store, not a stub: resolved-thread expand/collapse behavior under
  // test runs through it. Deep import keeps the persisted sibling stores
  // (which need localStorage) out of this mock.
  ...(await vi.importActual<
    typeof import("@multica/core/issues/stores/resolved-expand-store")
  >("@multica/core/issues/stores/resolved-expand-store")),
  ...(await vi.importActual<
    typeof import("@multica/core/issues/stores/handoff-expand-store")
  >("@multica/core/issues/stores/handoff-expand-store")),
  // Real store: sub-issue display tests drive it with setState, and the
  // component reads it through the barrel — both must hit the same instance.
  ...(await vi.importActual<
    typeof import("@multica/core/issues/stores/sub-issue-display-store")
  >("@multica/core/issues/stores/sub-issue-display-store")),
  // Real store: the issue tree dialog reads its layout direction from it.
  ...(await vi.importActual<
    typeof import("@multica/core/issues/stores/issue-tree-view-store")
  >("@multica/core/issues/stores/issue-tree-view-store")),
  // Real store, in-memory (no localStorage): backs the sub-issues section's
  // collapsed state.
  ...(await vi.importActual<
    typeof import("@multica/core/issues/stores/sub-issues-collapse-store")
  >("@multica/core/issues/stores/sub-issues-collapse-store")),
  // Real store, in-memory: the sidebar reads its section order and visibility.
  ...(await vi.importActual<
    typeof import("@multica/core/issues/stores/issue-sidebar-sections-store")
  >("@multica/core/issues/stores/issue-sidebar-sections-store")),
  // Real store, in-memory: whether the execution log includes sub-issue runs.
  ...(await vi.importActual<
    typeof import("@multica/core/issues/stores/execution-log-store")
  >("@multica/core/issues/stores/execution-log-store")),
  // Real store, in-memory: single-comment body folding state.
  ...(await vi.importActual<
    typeof import("@multica/core/issues/stores/comment-body-fold-store")
  >("@multica/core/issues/stores/comment-body-fold-store")),
  useRecentIssuesStore: Object.assign(
    (selector?: any) => {
      const state = { byWorkspace: {}, recordVisit: mockRecordVisit, pruneWorkspaces: vi.fn() };
      return selector ? selector(state) : state;
    },
    {
      getState: () => ({
        byWorkspace: {},
        recordVisit: mockRecordVisit,
        pruneWorkspaces: vi.fn(),
      }),
    },
  ),
  selectRecentIssues: () => () => [],
  // Reactive in-memory stand-in: a quick-jump to a reply reopens a thread the
  // reader collapsed, so the card has to re-render when `toggle` runs.
  useCommentCollapseStore: (await vi.importActual<typeof import("zustand")>("zustand")).create<{
    collapsedByIssue: Record<string, string[]>;
    isCollapsed: (issueId: string, commentId: string) => boolean;
    toggle: (issueId: string, commentId: string) => void;
  }>()((set, get) => ({
    collapsedByIssue: {},
    isCollapsed: (issueId, commentId) => get().collapsedByIssue[issueId]?.includes(commentId) ?? false,
    toggle: (issueId, commentId) =>
      set((s) => {
        const current = s.collapsedByIssue[issueId] ?? [];
        return {
          collapsedByIssue: {
            ...s.collapsedByIssue,
            [issueId]: current.includes(commentId)
              ? current.filter((c) => c !== commentId)
              : [...current, commentId],
          },
        };
      }),
  })),
  useCommentDraftStore: Object.assign(
    (selector?: any) => {
      const state = {
        drafts: {} as Record<string, { content: string; attachments: unknown[]; updatedAt: number }>,
        getDraft: () => undefined,
        getAnnotations: () => emptyDraftAttachments,
        getAttachments: () => emptyDraftAttachments,
        getUploads: () => emptyDraftAttachments,
        setDraft: () => {},
        setAttachments: () => {},
        addUpload: () => {},
        settleUpload: () => {},
        failUpload: () => {},
        removeUpload: () => {},
        clearDraft: () => {},
      };
      return selector ? selector(state) : state;
    },
    {
      getState: () => ({
        drafts: {} as Record<string, { content: string; attachments: unknown[]; updatedAt: number }>,
        getDraft: () => undefined,
        getAnnotations: () => emptyDraftAttachments,
        getAttachments: () => emptyDraftAttachments,
        getUploads: () => emptyDraftAttachments,
        setDraft: () => {},
        setAttachments: () => {},
        addUpload: () => {},
        settleUpload: () => {},
        failUpload: () => {},
        removeUpload: () => {},
        clearDraft: () => {},
      }),
    },
  ),
  useCommentComposerStore: (() => {
    const state = {
      sticky: true,
      runningAgentReply: "steer",
      imageLayout: "thumbnails",
      autoFoldLongComments: false,
      autoFoldAgentHandoffs: true,
      toggleSticky: () => {},
      setRunningAgentReply: () => {},
      setImageLayout: () => {},
      setAutoFoldLongComments: (value: boolean) => { state.autoFoldLongComments = value; },
      setAutoFoldAgentHandoffs: (value: boolean) => { state.autoFoldAgentHandoffs = value; },
    };
    return Object.assign(
      (selector?: any) => (selector ? selector(state) : state),
      {
        getState: () => state,
        setState: (partial: Partial<typeof state>) => { Object.assign(state, partial); },
      },
    );
  })(),
}));

// Mock react-virtuoso: jsdom has no real layout, so the real Virtuoso would
// compute a 0-height viewport and render nothing. Most tests render every item;
// the windowed regression requires index navigation to mount an offscreen row.
//
// scrollIntoViewSpy: the deep-link effect no longer calls native
// scrollIntoView (it drives the timeline container's scrollTop directly to
// avoid scrolling ancestor overflow:hidden boxes — see issue-detail.tsx). We
// keep a no-op stub on the prototype so any stray scrollIntoView call from
// other components doesn't throw; deep-link tests assert the highlight
// background instead, which is mechanism-independent and observable without
// layout.
const scrollIntoViewSpy: Mock = vi.hoisted(() => vi.fn());
const scrollToIndexSpy: Mock = vi.hoisted(() => vi.fn());
const scrollIntoViewIndexSpy: Mock = vi.hoisted(() => vi.fn());
const mockVirtualWindow = vi.hoisted(() => ({
  enabled: false, delayedViewport: false, lateScrollReset: false, offscreenViewport: false, contentSettlesAbove: false, pendingSizeCorrection: false, holdAtIndex: false,
  targetId: "", targetHeight: 100, scrollParent: null as HTMLElement | null,
}));

vi.mock("react-virtuoso", () => ({
  Virtuoso: forwardRef(function MockVirtuoso(
    { data, itemContent, computeItemKey, customScrollParent, initialScrollTop, totalListHeightChanged, rangeChanged }: {
      data: unknown[];
      itemContent: (i: number, item: unknown) => unknown;
      computeItemKey: (i: number, item: unknown) => React.Key;
      customScrollParent?: HTMLElement;
      initialScrollTop?: number;
      totalListHeightChanged?: (height: number) => void;
      rangeChanged?: (range: { startIndex: number; endIndex: number }) => void;
    },
    ref: any,
  ) {
    const [windowStart, setWindowStart] = useState(0);
    // Like Virtuoso, scroll to `initialScrollTop` once the rows are in, counted
    // from the list's own top: under `customScrollParent` that adds whatever
    // sits above the list (here a description 500px tall).
    useEffect(() => {
      if (initialScrollTop === undefined || !customScrollParent) return;
      const timer = window.setTimeout(() => { customScrollParent.scrollTop = initialScrollTop + 500; }, 100);
      return () => window.clearTimeout(timer);
    }, [initialScrollTop, customScrollParent]);
    const correctionTimer = useRef<ReturnType<typeof setInterval> | null>(null);
    useEffect(() => {
      if (!mockVirtualWindow.holdAtIndex || !customScrollParent) return;
      correctionTimer.current = setInterval(() => { customScrollParent.scrollTop = 0; }, 10);
      return () => { if (correctionTimer.current) clearInterval(correctionTimer.current); };
    }, [customScrollParent]);
    const viewportMeasured = useRef(!mockVirtualWindow.delayedViewport && !mockVirtualWindow.offscreenViewport);
    useEffect(() => {
      const measured = () => {
        viewportMeasured.current = true;
        totalListHeightChanged?.(1000);
      };
      if (mockVirtualWindow.offscreenViewport && customScrollParent) {
        const list = document.querySelector('[data-testid="virtuoso-mock"]')?.parentElement;
        if (list) list.getBoundingClientRect = () => new DOMRect(0, 1000 - customScrollParent.scrollTop, 400, 100);
        // Content above the list can still grow once after the first reveal
        // and push the list back out of view before it measures.
        let settled = !mockVirtualWindow.contentSettlesAbove;
        const timer = window.setInterval(() => {
          if (customScrollParent.scrollTop <= 0) return;
          if (!settled) { settled = true; customScrollParent.scrollTop = 0; return; }
          window.clearInterval(timer);
          measured();
        }, 10);
        return () => window.clearInterval(timer);
      }
      if (!mockVirtualWindow.delayedViewport) { measured(); return; }
      const timer = window.setTimeout(measured, 100);
      return () => window.clearTimeout(timer);
    }, [totalListHeightChanged, customScrollParent]);
    useEffect(() => {
      if ((!mockVirtualWindow.lateScrollReset && !mockVirtualWindow.holdAtIndex) || !customScrollParent) return;
      mockVirtualWindow.scrollParent = customScrollParent;
      Object.defineProperty(customScrollParent, "clientHeight", { configurable: true, value: 200 });
      customScrollParent.getBoundingClientRect = () => new DOMRect(0, 0, 400, 200);
      const target = document.getElementById(`comment-${mockVirtualWindow.targetId}`);
      if (target) {
        target.getBoundingClientRect = () => new DOMRect(0, 250 - customScrollParent.scrollTop, 400, mockVirtualWindow.targetHeight);
        const row = target.closest<HTMLElement>("[data-item-index]");
        if (row) row.getBoundingClientRect = () => new DOMRect(0, -customScrollParent.scrollTop, 400, 500);
      }
    }, [customScrollParent, windowStart, data]);
    const jump = (location: { index: number; offset?: number; done?: () => void }) => {
      if (location.offset !== undefined && customScrollParent && mockVirtualWindow.holdAtIndex) {
        if (correctionTimer.current) clearInterval(correctionTimer.current);
        customScrollParent.scrollTop = location.offset;
      }
      if (mockVirtualWindow.enabled && viewportMeasured.current) setWindowStart(Math.max(0, location.index - 2));
      if (mockVirtualWindow.lateScrollReset && customScrollParent) {
        window.setTimeout(() => { customScrollParent.scrollTop = location.offset ?? 0; location.done?.(); }, 80);
      } else if (!mockVirtualWindow.pendingSizeCorrection && !mockVirtualWindow.holdAtIndex) location.done?.();
    };
    useImperativeHandle(ref, () => ({
      scrollIntoView: (location: { index: number; done?: () => void }) => {
        scrollIntoViewIndexSpy(location);
        jump(location);
      },
      scrollToIndex: (location: { index: number }) => {
        scrollToIndexSpy(location);
        jump(location);
      },
    }));
    const start = mockVirtualWindow.enabled ? windowStart : 0;
    const visible = mockVirtualWindow.enabled ? data.slice(start, start + 8) : data;
    const visibleEnd = visible.length > 0 ? start + visible.length - 1 : -1;
    useEffect(() => {
      if (visibleEnd < start) return;
      rangeChanged?.({ startIndex: start, endIndex: visibleEnd });
    }, [rangeChanged, start, visibleEnd]);
    return (
      <div data-testid="virtuoso-mock">
        {visible.map((item, i) => (
          <div key={computeItemKey(start + i, item)} data-item-index={start + i}>{itemContent(start + i, item) as React.ReactElement}</div>
        ))}
      </div>
    );
  }),
}));

// jsdom's HTMLElement.prototype.scrollIntoView is a no-op stub; replace it
// with a spy so the deep-link effect's call can be observed.
beforeEach(() => {
  mockVirtualWindow.enabled = false;
  mockVirtualWindow.pendingSizeCorrection = false;
  mockVirtualWindow.holdAtIndex = false;
  mockVirtualWindow.delayedViewport = false;
  mockVirtualWindow.offscreenViewport = false;
  mockVirtualWindow.contentSettlesAbove = false;
  mockVirtualWindow.lateScrollReset = false;
  mockVirtualWindow.targetId = "";
  mockVirtualWindow.targetHeight = 100;
  mockVirtualWindow.scrollParent = null;
  scrollIntoViewIndexSpy.mockClear();
  scrollIntoViewSpy.mockClear();
  scrollToIndexSpy.mockClear();
  Object.defineProperty(HTMLElement.prototype, "scrollIntoView", {
    configurable: true,
    writable: true,
    value: scrollIntoViewSpy,
  });
  // The resolved-expand store is module-global (not per-mount like the old
  // useState); reset so one test's expansions can't leak into the next.
  useResolvedExpandStore.setState({ expandedByIssue: {} });
  useHandoffExpandStore.setState({ expandedByIssue: {} });
  useCommentCollapseStore.setState({ collapsedByIssue: {} });
  useCommentBodyFoldStore.getState().reset();
  for (const field of ["title", "description"] as const) setUnsavedIssueText(issueTextKey("test", "issue-1", field), null);
  useCommentComposerStore.setState({ autoFoldLongComments: false, autoFoldAgentHandoffs: true });
});

// Mock modals
const mockOpenModal: Mock = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/modals", () => ({
  useModalStore: Object.assign(
    (selector?: (state: { open: typeof mockOpenModal }) => unknown) => {
      const state = { open: mockOpenModal };
      return selector ? selector(state) : state;
    },
    { getState: () => ({ open: mockOpenModal }) },
  ),
}));

// Mock core/hooks/use-file-upload
vi.mock("@multica/core/hooks/use-file-upload", () => ({
  useFileUpload: () => ({ uploadWithToast: vi.fn().mockResolvedValue("https://example.com/file.png") }),
}));

// Mock realtime
vi.mock("@multica/core/realtime", () => ({
  useWSEvent: vi.fn(),
  useWSReconnect: vi.fn(),
  useWS: () => ({ subscribe: vi.fn(() => () => {}), onReconnect: vi.fn(() => () => {}) }),
  WSProvider: ({ children }: { children: React.ReactNode }) => children,
  useRealtimeSync: () => {},
}));

// Mock sonner
vi.mock("sonner", () => ({
  toast: { error: vi.fn(), success: vi.fn() },
}));

// Mock react-resizable-panels (used by @multica/ui/components/ui/resizable)
vi.mock("react-resizable-panels", () => ({
  Group: ({ children, ...props }: any) => <div data-testid="panel-group" {...props}>{children}</div>,
  Panel: ({ children, ...props }: any) => <div data-testid="panel" {...props}>{children}</div>,
  Separator: ({ children, ...props }: any) => <div data-testid="panel-handle" {...props}>{children}</div>,
  useDefaultLayout: () => ({ defaultLayout: undefined, onLayoutChanged: vi.fn() }),
  usePanelRef: () => ({ current: { isCollapsed: () => mockSidebarPanel.collapsed, expand: vi.fn(), collapse: vi.fn() } }),
}));

// ---------------------------------------------------------------------------
// Test data
// ---------------------------------------------------------------------------

export const mockIssue: Issue = {
  id: "issue-1",
  workspace_id: "ws-1",
  number: 1,
  identifier: "TES-1",
  title: "Implement authentication",
  description: "Add JWT auth to the backend",
  status: "in_progress",
  priority: "high",
  assignee_type: "member",
  assignee_id: "user-1",
  creator_type: "member",
  creator_id: "user-1",
  parent_issue_id: null,
  project_id: null,
  position: 0,
  stage: null,
  start_date: null,
  due_date: "2026-06-01T00:00:00Z",
  metadata: {},
  properties: {},
  created_at: "2026-01-15T00:00:00Z",
  updated_at: "2026-01-20T00:00:00Z",
  revision: 3,
};

export const mockTimeline: TimelineEntry[] = [
  {
    type: "comment",
    id: "comment-1",
    actor_type: "member",
    actor_id: "user-1",
    content: "Started working on this",
    parent_id: null,
    created_at: "2026-01-16T00:00:00Z",
    updated_at: "2026-01-16T00:00:00Z",
    comment_type: "comment",
  },
  {
    type: "comment",
    id: "comment-2",
    actor_type: "agent",
    actor_id: "agent-1",
    content: "I can help with this",
    parent_id: null,
    created_at: "2026-01-17T00:00:00Z",
    updated_at: "2026-01-17T00:00:00Z",
    comment_type: "comment",
  },
];


import { IssueDetail } from "../issues/components/issue-detail";
import { READING_COLUMN } from "../layout/reading-column";

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

export const READING_COLUMN_SELECTOR = READING_COLUMN.split(" ").map((cls) => `.${CSS.escape(cls)}`).join("");

export function createTestQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false, gcTime: 0 },
      mutations: { retry: false },
    },
  });
}

export function renderIssueDetail(issueId = "issue-1"): RenderResult & { queryClient: QueryClient } {
  const queryClient = createTestQueryClient();
  const result = render(
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      <QueryClientProvider client={queryClient}>
        <IssueDetail issueId={issueId} />
      </QueryClientProvider>
    </I18nProvider>,
  );
  return { ...result, queryClient };
}

/**
 * Renders with the workspace status catalog already in cache, so custom
 * statuses resolve to their real name, category and color. Seeding the query
 * (rather than stubbing the hook) keeps the shipped resolvers in the path; the
 * generous staleTime on the catalog query means it is never refetched. Every
 * other test runs without it — the cold-catalog case. (MUL-6243)
 */
export function renderIssueDetailWithStatusCatalog(
  entries: IssueStatusEntry[],
  issueId = "issue-1",
): RenderResult {
  const queryClient = createTestQueryClient();
  queryClient.setQueryData(issueStatusKeys.list("ws-1"), { statuses: entries });
  return render(
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      <QueryClientProvider client={queryClient}>
        <IssueDetail issueId={issueId} />
      </QueryClientProvider>
    </I18nProvider>,
  );
}

export function renderIssueDetailWithHighlight(
  highlightCommentId: string,
  issueId = "issue-1",
  options: { seedTimeline?: boolean } = {},
): RenderResult & { queryClient: QueryClient } {
  const queryClient = createTestQueryClient();
  if (options.seedTimeline) {
    // Pre-populate the timeline cache so the first render sees timeline.length>0.
    // This reproduces the inbox-click race: timeline data is available before
    // the issue itself has finished loading, so the effect that scrolls to
    // the comment fires once with `loading=true` (skeleton still rendered,
    // no comment DOM) and must re-fire when `loading` flips to false.
    queryClient.setQueryData(["issues", "timeline", issueId], mockTimeline);
  }
  const result = render(
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      <QueryClientProvider client={queryClient}>
        <IssueDetail issueId={issueId} highlightCommentId={highlightCommentId} />
      </QueryClientProvider>
    </I18nProvider>,
  );
  return { ...result, queryClient };
}

export const COMMENT_HIGHLIGHTED_ATTR = "data-comment-highlighted";

export function isCommentHighlighted(el: Element | null): boolean {
  return el?.getAttribute(COMMENT_HIGHLIGHTED_ATTR) === "true";
}

export function hasHighlightedComment(root: ParentNode | null): boolean {
  if (!root) return false;
  if (root instanceof Element && isCommentHighlighted(root)) return true;
  return root.querySelector(`[${COMMENT_HIGHLIGHTED_ATTR}="true"]`) !== null;
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------


// Timeline thread rows render inside a stable wrapper (MUL-9409), so row order
// and adjacency are compared at the wrapper level.
export function threadRow(el: Element): Element {
  return el.closest("[data-thread-row]") ?? el;
}
export { mockViewport, mockSidebarPanel, mockLocalDirectoryHint, contentEditorMounts, readonlyContentRenders, descriptionSelectionAction, emptyDraftAttachments, settingsPush, mockApiObj, scrollIntoViewSpy, scrollToIndexSpy, scrollIntoViewIndexSpy, mockVirtualWindow, mockOpenModal };

export function resetIssueDetailTestState(): void {
  vi.clearAllMocks();
  contentEditorMounts.count = 0;
  readonlyContentRenders.length = 0;
  descriptionSelectionAction.current = undefined;
  mockViewport.isMobile = false;
  mockSidebarPanel.collapsed = false;
  // Default: issue loads successfully
  mockApiObj.getIssue.mockResolvedValue(mockIssue);
  mockApiObj.listPins.mockResolvedValue([]);
  // /timeline returns the entries flat in chronological order (oldest first).
  mockApiObj.listTimeline.mockResolvedValue(mockTimeline);
  mockApiObj.listAttachments.mockResolvedValue([]);
  mockApiObj.listComments.mockResolvedValue([]);
  mockApiObj.listIssueReactions.mockResolvedValue([]);
  mockApiObj.listIssueSubscribers.mockResolvedValue([]);
  mockApiObj.listChildIssues.mockResolvedValue({ issues: [] });
  mockApiObj.getIssueTree.mockResolvedValue({ root_id: "issue-1", current_id: "issue-1", nodes: [], truncated: false });
  mockApiObj.getChildIssueProgress.mockResolvedValue({ progress: [] });
  mockApiObj.listIssueSystemWakeups.mockResolvedValue([]);
  mockApiObj.getAgentTaskSnapshot.mockResolvedValue([]);
  mockApiObj.getWorkspaceWorkingAgents.mockResolvedValue([]);
  mockApiObj.listProperties.mockResolvedValue({ properties: [], total: 0 });
  mockApiObj.listLabelsForIssue.mockResolvedValue({ labels: [] });
  mockApiObj.listIssues.mockResolvedValue({ issues: [], total: 0 });
  mockApiObj.listTasksByIssue.mockResolvedValue([]);
  mockApiObj.listTaskMessages.mockResolvedValue([]);
  mockApiObj.rerunIssue.mockResolvedValue({ id: "task-rerun" });
  mockApiObj.listMembers.mockResolvedValue([
    { user_id: "user-1", name: "Test User", email: "test@test.com", role: "admin" },
  ]);
  mockApiObj.listAgents.mockResolvedValue([]);
  // Reset project mock — individual tests override per case. Default fixture
  // has project_id: null so getProject is not invoked.
  mockApiObj.getProject.mockReset();
  useIssueSidebarSectionsStore.getState().reset();
}
