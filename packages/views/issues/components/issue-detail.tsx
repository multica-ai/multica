"use client";

import { subIssueCreateDefaults } from "@multica/core/issues";
import {
  issueBehavesAs,
  issueBehavesAsAny,
  issueStatusCategory,
} from "@multica/core/issues";
import { IssueFlowCard } from "../../workflows/issue-flow-card";
import { IssueAppRequests } from "../../common/app-requests";
import { useStatusLabel } from "../utils/status-label";
import { latestSquadHandoffRound, type ActivityT } from "./activity-text";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { useState, useEffect, useLayoutEffect, useCallback, useMemo, useRef, useId, memo, Fragment, type ComponentProps, type ReactNode } from "react";
import { AnimatePresence, motion } from "motion/react";
import { Badge } from "@multica/ui/components/ui/badge";
import { UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { Virtuoso, type ListRange, type VirtuosoHandle } from "react-virtuoso";
import { useDefaultLayout, usePanelRef } from "react-resizable-panels";
import { AppLink, useBackOrReplace } from "../../navigation";
import { IssueRelationsSection } from "./issue-blockers";
import { IssueDuplicateBanner, isDuplicateIssue } from "./issue-duplicates";
import { IssueStandbyBanner } from "./issue-standby-banner";
import {
  AlertTriangle,
  CalendarClock,
  FolderKanban,
  CalendarDays,
  ChevronDown,
  ChevronLeft,
  FileQuestion,
  ListTree,
  Loader2,
  Lock,
  Milestone,
  MoreHorizontal,
  Plus,
  SlidersHorizontal,
  Tag,
  Unlink,
  Users,
  ArrowUpRight,
} from "@multica/ui/icons";
import { BreadcrumbHeader, type BreadcrumbSegment } from "../../layout/breadcrumb-header";
import { Card } from "@multica/ui/components/ui/card";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { Button, buttonVariants } from "@multica/ui/components/ui/button";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { VisibilityToggleIcon } from "@multica/ui/components/common/toggle-icons";
import { SidebarToggleIcon } from "@multica/ui/components/ui/sidebar";
import { ResizablePanelGroup, ResizablePanel, ResizableHandle } from "@multica/ui/components/ui/resizable";
import { Sheet, SheetContent } from "@multica/ui/components/ui/sheet";
import { useIsMobile } from "@multica/ui/hooks/use-mobile";
import { StorageLimitNotice } from "../../billing/storage-limit-notice";
import { useDocCollab, type DocCollaborator } from "../../docs/components/use-doc-collab";
import { composerFocusFor } from "./composer-focus";
import { ImageReplyContext, ReplyComposer, useImageReply } from "../../editor/image-reply";
import { PreviewBack, usePreviewDock } from "../../editor/preview-dock";
import { ContentEditor, ReadonlyContent, type ContentEditorRef, TitleEditor, type TitleEditorRef, useFileDropZone, FileDropOverlay, useLazyEditor, useEditorUpload, PreviewSequenceProvider, collectPreviewSequence, ImageThumbnailsProvider } from "../../editor";
import type { ImageSequenceBlock } from "@multica/core/attachments/image-sequence";
import { FileUploadButton } from "@multica/ui/components/common/file-upload-button";
import {
  Tooltip,
  TooltipTrigger,
  TooltipContent,
} from "@multica/ui/components/ui/tooltip";
import {
  DropdownMenu,
  DropdownMenuTrigger,
  DropdownMenuContent,
  DropdownMenuItem,
} from "@multica/ui/components/ui/dropdown-menu";
import { Popover, PopoverTrigger, PopoverContent } from "@multica/ui/components/ui/popover";
import { KeyUpdatesSubscriptionBadge } from "./key-updates-subscription-badge";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { Command, CommandInput, CommandList, CommandEmpty, CommandGroup, CommandItem } from "@multica/ui/components/ui/command";
import { AvatarGroup, AvatarGroupCount } from "@multica/ui/components/ui/avatar";
import { ActorAvatar } from "../../common/actor-avatar";
import { ActionShortcutKeycaps } from "../../common/shortcut-keycaps";
import { ComposerDock, JumpToLatestButton, OpenQuestionDockPill } from "./composer-dock";
import { InboxIssueActions, IssueBarActions } from "./inbox-issue-actions";
import { useInboxSelectionStore, type InboxTransitionDirection } from "@multica/core/inbox/selection-store";
import { useReducedMotion } from "@multica/core/appearance";
import { PropRow } from "../../common/prop-row";
import { useIsGuest } from "@multica/core/permissions";
import { PropertyIcon } from "../../common/property-icon";
import type { Attachment, InboxItem, Issue, IssueProperty, IssueSubscriber, TimelineEntry, UpdateIssueRequest } from "@multica/core/types";
import { contentReferencesAttachment } from "@multica/core/types";
import { commentLandingTarget, isDeletedComment } from "@multica/core/issues/comment-deletion";
import { selectPinnedComments } from "@multica/core/issues/pinned-comments";
import { issueTimelineIndex, type IssueTimelineIndex } from "./issue-timeline-index";
import { formatDateOnly, isPastDateOnly } from "@multica/core/issues/date";
import { useUpdateIssue } from "@multica/core/issues/mutations";
import { toast } from "sonner";
import { errorCode } from "@multica/core/api";
import { StatusIcon } from "./status-icon";
import { PriorityIcon } from "./priority-icon";
import { StatusPicker } from "./pickers/status-picker";
import { PriorityPicker } from "./pickers/priority-picker";
import { StagePicker, maxSiblingStage } from "./pickers/stage-picker";
import { StartDatePicker } from "./pickers/start-date-picker";
import { DueDatePicker } from "./pickers/due-date-picker";
import { AssigneePicker } from "./pickers/assignee-picker";
import { LabelPicker } from "./pickers/label-picker";
import { CustomPropertyValueEditor, CustomPropertyValueDisplay } from "./pickers/custom-property-picker";
import { Switch } from "@multica/ui/components/ui/switch";
import { IssueActionsDropdown, IssueSnoozeBar, useIssuePageMenu, useIssueActions, useArchivedInboxItemId, IssueActionsContextMenu, IssueContextMenuProvider } from "../actions";
import { runConfirmIntent } from "../actions/run-confirm-gate";
import {
  captureSingleIssueUndoSnapshot,
  pushSingleIssueUndo,
  useOptionalQueryClient,
  type IssueUndoKind,
} from "../actions/issue-undo";
import { LabelChip } from "../../labels/label-chip";
import { IssueAgentActivityIndicator } from "./issue-agent-activity-indicator";
import { SubIssuesAgentWorkingChip } from "./sub-issues-agent-working-chip";
import { IssueProjectPicker } from "../../projects/components/issue-project-picker";
import { IssuePropertyPills } from "./issue-property-pills";
import { LocalDirectoryHint } from "../../projects/components/local-directory-hint";
import { revealElement, useNewRunIds } from "./use-run-comment-motion";
import { AgentRunComment, CommentCard } from "./comment-card";
import { COMMENT_HIGHLIGHT_DURATION_MS } from "./comment-highlight";
import { isOpenQuestion } from "./agent-question-card";
import {
  OpenQuestionVisibilityProvider,
  useOffscreenOpenQuestion,
} from "../hooks/use-offscreen-open-question";
import { useCommentBodyFoldStore, useCommentDraftStore } from "@multica/core/issues/stores";
import {
  resolvedServerCommentId,
  stableCommentKey,
  usePendingCommentsStore,
} from "@multica/core/issues/stores/pending-comments-store";
import { compareTimelineTimestamps } from "@multica/core/issues/timeline-sort";
import { EMPTY_COMMENT_RUNS, orderVisibleThreadRows, type CommentRun } from "./comment-runs";
import { TopLevelHandoffCollapseBar, TopLevelHandoffFoldBar } from "./handoff-fold-bar";
import { ActivityStreamItem, ProcessActivityBlock } from "./process-activity-block";
import {
  buildActivityOnlyStream,
  resolveProcessGroupDisplay,
  trailingProcessGroupId,
  type ActivityStreamRow,
  type ProcessEvent,
  type UnifiedTimelineGroup,
} from "../utils/process-timeline";
import {
  issueTasksOptions,
  useIssueRealtimeFallbackPolling,
} from "@multica/core/issues/queries";
import { SourceContextBadge } from "./source-context-viewer";
import { AutopilotDescriptionBlock } from "./autopilot-description-block";
import { RevisionConflictCompare } from "./revision-conflict-compare";
import { CommentInput } from "./comment-input";
import { useCommentAnnotations } from "./use-comment-annotations";
import { CurrentIssueRenderContextProvider } from "../current-issue-render-context";
import { ResolvedThreadBar } from "./resolved-thread-bar";
import { PinnedComments } from "./pinned-comments";
import { ThreadMinimap, ThreadOutlineButton, type ThreadMinimapThread } from "./thread-minimap";
import { collectThreadParticipants, deriveThreadResolution } from "./thread-utils";
import { IssueAgentHeaderChip } from "./issue-agent-header-chip";
import { IssuePresenceHeaderChip } from "./issue-presence-header-chip";
import { ExecutionLogSection } from "./execution-log-section";
import { WakeupsSection } from "./wakeups-section";
import { useWakeupText } from "./wakeup-presentation";
import { QuickActionsSection } from "./quick-actions-section";
import { PluginPanelSection } from "../../plugins";
import { PullRequestsSection } from "./pull-requests-section";
import { IssueEnvironmentsSection } from "./issue-environments-section";
import { useGitHubSettings } from "@multica/core/github";
import { useFeatureEnabled } from "@multica/core/config";
import { PLUGINS_V1_FLAG } from "@multica/core/feature-flags";
import { DeliverablesSection } from "./deliverables/deliverables-section";
import { IssueAppsSection } from "./issue-apps-section";
import { DeliverablesOverview } from "./deliverables/deliverables-overview";
import { IssueTreeDialog } from "./issue-tree-dialog";
import {
  DESCRIPTION_BLOCK_ID,
  useDeliverableDetails,
  type DeliverableOrigin,
} from "./deliverables/deliverable-details";
import { collectDeliverableFiles, deliverableInventoryFromAttachments, mergeDeliverableSources } from "@multica/core/attachments/deliverables";
import { AttachmentVersionsProvider } from "./deliverables/attachment-versions";
import {
  OpenDeliverableOnLoad,
  useCopyDeliverableLink,
  useDeliverableLinkSession,
  useFreshTimelineRead,
} from "./deliverables/deliverable-link";
import { useQueries, useQuery } from "@tanstack/react-query";
import { useIssueRouteRef } from "@multica/core/issues/canonical-id";
import { useIssueReadState } from "@multica/core/issues/read-state";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspacePaths, issueRouteRef } from "@multica/core/paths";
import { useActorName } from "@multica/core/workspace/hooks";
import { useWorkspaceId } from "@multica/core/hooks";
import {
  useProjectWorkflow,
} from "@multica/core/issue-workflows";
import { useRecentContextStore } from "@multica/core/chat";
import { useRegisterCommandBarContext } from "../../search/register-context";
import { useModalStore } from "@multica/core/modals";
import { issueListOptions, issueDetailOptions, issueIdentifierOptions, childIssuesOptions, childIssueProgressOptions, issueAttachmentsOptions } from "@multica/core/issues/queries";
import { projectDetailOptions } from "@multica/core/projects/queries";
import { ProjectIcon } from "../../projects/components/project-icon";
import { issueLabelsOptions } from "@multica/core/labels";
import { propertyListOptions } from "@multica/core/properties";
import { memberListOptions, agentListOptions } from "@multica/core/workspace/queries";
import {
  indexSquadHandoffs,
  isProtectedRunStatus,
  partitionThreadHandoffRows,
  partitionTopLevelHandoffs,
  resolveHandoffDisplayUnits,
  type HandoffFoldSummary,
  type HandoffTaskRef,
  type SquadHandoffMeta,
} from "@multica/core/issues/agent-handoff-fold";
import {
  selectExpandedHandoffs,
  selectExpandedResolved,
  useCommentCollapseStore,
  useCommentComposerStore,
  useHandoffExpandStore,
  useRecentIssuesStore,
  useResolvedExpandStore,
  useSubIssuesCollapseStore,
  useSubIssueDisplayStore,
  SUB_ISSUE_ROW_PROPERTY_KEYS,
  type SubIssueRowProperties,
  type SubIssueRowPropertyKey,
  ISSUE_SIDEBAR_SECTIONS,
  type IssueSidebarSection,
} from "@multica/core/issues/stores";
import { BatchActionToolbar } from "./batch-action-toolbar";
import {
  IssueSurfaceSelectionProvider,
  useCreateIssueSurfaceSelection,
  useIssueSurfaceSelection,
} from "../surface/selection-context";
import {
  IssuePeekAnchorScope,
  useIssuePeekActions,
  useIssuePeekHostRef,
  useIssuePeekId,
  useIssuePeekReturnPreview,
} from "../surface/peek-context";
import { extractMentionedIssueRefs, resolveMentionedIssueIds } from "../surface/mentioned-issues";
import { useIssueTimeline } from "../hooks/use-issue-timeline";
import { useIssueReactions } from "../hooks/use-issue-reactions";
import { useIssueSubscribers } from "../hooks/use-issue-subscribers";
import { useMarkIssueReadWhileViewing } from "../hooks/use-mark-issue-read-while-viewing";
import { useMarkIssueInboxReadWhileViewing } from "../hooks/use-mark-issue-inbox-read-while-viewing";
import { ReactionBar } from "@multica/ui/components/common/reaction-bar";
import { useLocale, useTimeAgo } from "../../i18n";
import {
  useRestoredScrollOffset,
  isDesktopShell,
  useRestoredScrollRef,
  useRestoredViewState,
  useViewStateWriter,
} from "../../platform";
import { cn } from "@multica/ui/lib/utils";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { CollectionPageState } from "../../layout/collection-page";
import { PAGE_GUTTER, usePageHeaderTitleBar } from "../../layout/page-header";
import { ISSUE_READING_GUTTER, READING_COLUMN } from "../../layout/reading-column";
import { useShowInSidebar } from "../../layout/panels/show-in-sidebar";

import { ProgressRing } from "./progress-ring";
import { IssueSidebarAddRow, useIssueSidebarAddables, type IssueSidebarAddable } from "./issue-sidebar-add-row";
import { IssueSidebarFooter } from "./issue-sidebar-footer";
import { SystemWakeupChips } from "./system-wakeup-chip";
import { matchesPinyin } from "../../editor/extensions/pinyin-match";
import { MetadataSection } from "./metadata-section";
import { IssueSidebarCollapsible, IssueSidebarSectionHeader, IssueSidebarPropertyGrid } from "./issue-sidebar-section";
import { IssueSidebarSections, letSidebarSettingsDragKeysThrough } from "./issue-sidebar-settings";
import { useT } from "../../i18n";
import { useIssueDetailScrollRestore } from "../hooks/use-issue-detail-scroll-restore";
import { useIssueTimelineAnchor } from "../hooks/use-issue-timeline-anchor";
import { captureCommentViewportAnchor, restoreCommentViewportAnchor, type CommentViewportAnchor } from "../utils/comment-viewport-anchor";
import { revealPostedComment } from "../utils/reveal-posted-comment";
import { holdTimelinePosition } from "../utils/hold-timeline-position";
import { revealTimelineList, scrollToTimelineComment } from "../utils/scroll-to-timeline-comment";
import { buildTimelineFindUnits, type TimelineFindUnit } from "../utils/timeline-find-units";
import { estimateTimelineItemHeights, timelineCharsPerLine } from "../utils/timeline-height-estimates";
import { useJumpToLatest } from "../hooks/use-jump-to-latest";
import { useNewCommentsWhileAway } from "../hooks/use-new-comments-while-away";
import { useInPageFind } from "../hooks/use-in-page-find";
import { useStickyComposer } from "../hooks/use-sticky-composer";
import { FindBar } from "./find-bar";
import {
  AnimatedRightSidebar,
  getAnimatedRightSidebarInitialOpen,
  rightSidebarPanelMotionProps,
  useAnimatedRightSidebarState,
  useRightSidebarShortcut,
} from "../../layout/animated-right-sidebar";

/**
 * Memento entry recording that the comment-highlight deep link for this
 * issue already landed on the current route (value: the consumed comment
 * id). Lets a remount that merely restores the view (tab switch back) skip
 * the jump-and-highlight, while a fresh selection — which clears the entry
 * (see InboxPage.handleSelect) — or a pending landing request (a Work panel
 * notification click) runs it again.
 */
export function issueHighlightMementoKey(issueId: string): string {
  return `highlight:${issueId}`;
}

// Shared by the subscribe button and the unsubscribe menu trigger so the two
// stay one control visually — they occupy the same slot and only differ in
// what a click does.
const SUBSCRIPTION_ACTION_CLASS =
  "text-label text-muted-foreground hover:text-foreground transition-colors disabled:pointer-events-none disabled:opacity-50";

function SubscriberAvatars({ subscribers }: { subscribers: IssueSubscriber[] }) {
  return (
    <AvatarGroup>
      {subscribers.slice(0, 4).map((sub) => (
        <ActorAvatar
          key={`${sub.user_type}-${sub.user_id}`}
          actorType={sub.user_type}
          actorId={sub.user_id}
          size="md"
          enableHoverCard
        />
      ))}
      {subscribers.length > 4 && (
        <AvatarGroupCount>+{subscribers.length - 4}</AvatarGroupCount>
      )}
    </AvatarGroup>
  );
}

function SubscriberPopoverContent({
  members,
  agents,
  subscribers,
  toggleSubscriber,
  togglesDisabled,
  t,
}: {
  members: { user_id: string; name: string }[];
  agents: { id: string; name: string; archived_at?: string | null }[];
  subscribers: { user_type: string; user_id: string }[];
  toggleSubscriber: (id: string, type: "member" | "agent", subscribed: boolean) => void;
  /**
   * Every checkbox here is drawn from `subscribers`, which defaults to an empty
   * list until the query resolves — so an unresolved query renders everyone as
   * unsubscribed. Acting on that is not a harmless no-op: an explicit subscribe
   * rewrites the target's reason to 'manual' and clears any opt-out scope
   * (server/pkg/db/queries/subscriber.sql), which would quietly discard a
   * delegated subscription or someone's deliberate opt-out. So these rows wait
   * for a real answer, not just for the in-flight mutation (MUL-5714).
   */
  togglesDisabled: boolean;
  t: ActivityT;
}) {
  const [search, setSearch] = useState("");
  const q = search.trim().toLowerCase();

  const uniqueMembers = members.filter((m, i, arr) => arr.findIndex((x) => x.user_id === m.user_id) === i);
  const activeAgents = agents.filter((a) => !a.archived_at);

  const filteredMembers = q
    ? uniqueMembers.filter((m) => m.name.toLowerCase().includes(q) || matchesPinyin(m.name, q))
    : uniqueMembers;
  const filteredAgents = q
    ? activeAgents.filter((a) => a.name.toLowerCase().includes(q) || matchesPinyin(a.name, q))
    : activeAgents;

  return (
    <PopoverContent align="end" className="w-64 overflow-hidden rounded-menu p-0">
      <Command shouldFilter={false}>
        <CommandInput
          placeholder={t(($) => $.detail.change_subscribers_placeholder)}
          value={search}
          onValueChange={setSearch}
        />
        <CommandList className="max-h-64">
          {filteredMembers.length === 0 && filteredAgents.length === 0 && (
            <CommandEmpty>{t(($) => $.detail.no_subscribers_results)}</CommandEmpty>
          )}
          {filteredMembers.length > 0 && (
            <CommandGroup heading={t(($) => $.detail.members_group)}>
              {filteredMembers.map((m) => {
                const sub = subscribers.find((s) => s.user_type === "member" && s.user_id === m.user_id);
                const isSubbed = !!sub;
                return (
                  <CommandItem
                    key={`member-${m.user_id}`}
                    onSelect={() => toggleSubscriber(m.user_id, "member", isSubbed)}
                    disabled={togglesDisabled}
                    className="flex items-center gap-2.5"
                  >
                    <Checkbox checked={isSubbed} className="pointer-events-none" />
                    <ActorAvatar actorType="member" actorId={m.user_id} size="md" />
                    <span className="truncate flex-1">{m.name}</span>
                  </CommandItem>
                );
              })}
            </CommandGroup>
          )}
          {filteredAgents.length > 0 && (
            <CommandGroup heading={t(($) => $.detail.agents_group)}>
              {filteredAgents.map((a) => {
                const sub = subscribers.find((s) => s.user_type === "agent" && s.user_id === a.id);
                const isSubbed = !!sub;
                return (
                  <CommandItem
                    key={`agent-${a.id}`}
                    onSelect={() => toggleSubscriber(a.id, "agent", isSubbed)}
                    disabled={togglesDisabled}
                    className="flex items-center gap-2.5"
                  >
                    <Checkbox checked={isSubbed} className="pointer-events-none" />
                    <ActorAvatar actorType="agent" actorId={a.id} size="md" showStatusDot />
                    <span className="truncate flex-1">{a.name}</span>
                  </CommandItem>
                );
              })}
            </CommandGroup>
          )}
        </CommandList>
      </Command>
    </PopoverContent>
  );
}

function shortDate(date: string | null, locale: string): string {
  if (!date) return "—";
  return formatDateOnly(date, { month: "short", day: "numeric" }, locale);
}

// Helpers

// Stable reference for threads with no replies. Inline `[]` would create a
// new array on every render and bust React.memo on CommentCard / ResolvedThreadBar.
const EMPTY_REPLIES: TimelineEntry[] = [];
const EMPTY_EXEMPT_IDS: ReadonlySet<string> = new Set();

// Sidebar progressive disclosure
//
// Properties shown in the sidebar split into two groups:
//   - core: always rendered (status / assignee / project)
//   - optional: rendered only when the issue has a value for that field OR
//     the user explicitly added it via "+ Add property" in this session
//     (priority / due_date / labels)
//
// Parent is not in either group — it has its own standalone section below
// the Properties block, rendered only when the issue actually has a parent.
//
// `OPTIONAL_PROP_KEYS` is the open set — adding a new optional field
// means appending here, wiring its row in the JSX switch below, and
// adding a locale key. The picker, visibility rules, and add-property
// menu all flow from this one list.
// `stage` is only meaningful for a sub-issue (relative to its siblings), so
// its row and add-property entry are gated on `issue.parent_issue_id` at the
// render site below — it stays in this list so seeding/visibility flow through
// the same machinery as the other optional props.
/** The sidebar sections a guest gets: read-only facts about the issue itself. */
const GUEST_SIDEBAR_SECTIONS = new Set<IssueSidebarSection>(["properties", "parent", "deliverables"]);

const OPTIONAL_PROP_KEYS = ["project", "priority", "stage", "start_date", "due_date", "labels"] as const;
type OptionalPropKey = (typeof OPTIONAL_PROP_KEYS)[number];

function isOptionalPropSet(
  issue: Issue,
  key: OptionalPropKey,
  attachedLabelsCount: number,
): boolean {
  switch (key) {
    case "project":
      return !!issue.project_id;
    case "priority":
      return issue.priority !== "none";
    case "stage":
      return issue.stage !== null && issue.stage !== undefined;
    case "start_date":
      return !!issue.start_date;
    case "due_date":
      return !!issue.due_date;
    case "labels":
      return attachedLabelsCount > 0;
  }
}

// groupSubIssuesByStage orders a parent's children for display: staged groups
// ascending by stage, then the unstaged group (stage === null) last. Callers
// render a per-group stage header only when the set is actually staged.
export function groupSubIssuesByStage(
  children: Issue[],
): { stage: number | null; items: Issue[] }[] {
  const byStage = new Map<number, Issue[]>();
  const unstaged: Issue[] = [];
  for (const c of children) {
    if (c.stage != null) {
      const arr = byStage.get(c.stage);
      if (arr) arr.push(c);
      else byStage.set(c.stage, [c]);
    } else {
      unstaged.push(c);
    }
  }
  const groups: { stage: number | null; items: Issue[] }[] = [...byStage.keys()]
    .sort((a, b) => a - b)
    .map((s) => ({ stage: s, items: byStage.get(s) as Issue[] }));
  if (unstaged.length > 0) groups.push({ stage: null, items: unstaged });
  return groups;
}

const EMPTY_COLLAPSED_IDS: string[] = [];

// Flat per-item shape consumed by <Virtuoso>. Virtuoso needs a flat array
// where each entry is one rendered row; we keep the grouping logic from
// `timelineView.groups` (consecutive same-actor activities still collapse
// into one activity-group row) but project it into a discriminated union
// the itemContent dispatcher can switch on.
type TimelineFilter = "all" | "comments" | "activity";

type TimelineItem =
  | { kind: "run"; id: string; run: CommentRun; entry?: TimelineEntry }
  | { kind: "comment"; id: string; entry: TimelineEntry }
  | { kind: "resolved-bar"; id: string; entry: TimelineEntry }
  | { kind: "handoff-fold-bar"; id: string; commentIds: string[]; entries: TimelineEntry[]; summary: HandoffFoldSummary }
  | { kind: "handoff-collapse-bar"; id: string; commentIds: string[]; summary: HandoffFoldSummary }
  | { kind: "activity-group"; id: string; events: ProcessEvent[] }
  | { kind: "activity-stream"; id: string; row: ActivityStreamRow };

function describeTopLevelTimelineItem(
  item: TimelineItem,
  threadReplies: ReadonlyMap<string, readonly TimelineEntry[]>,
  commentRuns: ReadonlyMap<string, readonly CommentRun[]>,
) {
  if (
    item.kind === "activity-group" ||
    item.kind === "activity-stream" ||
    item.kind === "handoff-fold-bar" ||
    item.kind === "handoff-collapse-bar"
  ) {
    return { isDiscussion: false };
  }
  if (item.kind === "resolved-bar") {
    return { isDiscussion: true, entry: item.entry, liveReplyCount: 1 };
  }
  const entry = item.entry;
  const liveReplyCount = entry
    ? (threadReplies.get(entry.id) ?? EMPTY_REPLIES).filter((r) => !isDeletedComment(r)).length
    : 0;
  const attachedRuns = entry ? (commentRuns.get(entry.id) ?? EMPTY_COMMENT_RUNS) : EMPTY_COMMENT_RUNS;
  const hasProtectedRuns =
    (item.kind === "run" && isProtectedRunStatus(item.run.task.status)) ||
    attachedRuns.some((r) => isProtectedRunStatus(r.task.status));
  return {
    isDiscussion: true,
    entry,
    liveReplyCount,
    hasProtectedRuns,
    task: item.kind === "run" ? item.run.task : undefined,
  };
}

function flattenGroups(
  groups: ReadonlyArray<UnifiedTimelineGroup>,
  expandedResolved: ReadonlySet<string>,
  options?: {
    autoFoldAgentHandoffs: boolean;
    expandedHandoffs: ReadonlySet<string>;
    handoffsByComment: ReadonlyMap<string, SquadHandoffMeta>;
    threadReplies: ReadonlyMap<string, readonly TimelineEntry[]>;
    commentRuns: ReadonlyMap<string, readonly CommentRun[]>;
    tasks?: readonly HandoffTaskRef[];
    exemptIds?: ReadonlySet<string>;
  },
): TimelineItem[] {
  const base: TimelineItem[] = [];
  for (const group of groups) {
    if (group.type === "run") {
      base.push({ kind: "run", id: group.entry?.id ?? group.run.task.id, run: group.run, entry: group.entry });
    } else if (group.type === "comment") {
      const entry = group.entries[0]!;
      const isResolved = !!entry.resolved_at;
      const isExpanded = expandedResolved.has(entry.id);
      base.push(
        isResolved && !isExpanded
          ? { kind: "resolved-bar", id: entry.id, entry }
          : { kind: "comment", id: entry.id, entry },
      );
    } else {
      base.push({
        kind: "activity-group",
        id: group.id,
        events: group.events,
      });
    }
  }

  if (!options?.autoFoldAgentHandoffs) return base;

  const partitioned = partitionTopLevelHandoffs(
    base,
    (item) => describeTopLevelTimelineItem(item, options.threadReplies, options.commentRuns),
    {
      enabled: true,
      handoffsByComment: options.handoffsByComment,
      tasks: options.tasks,
      exemptIds: options.exemptIds,
    },
  );
  const resolved = resolveHandoffDisplayUnits(
    partitioned,
    options.expandedHandoffs,
    options.handoffsByComment,
  );

  const out: TimelineItem[] = [];
  for (const unit of resolved) {
    if (unit.kind === "row") {
      out.push(unit.row);
      continue;
    }
    if (unit.kind === "handoff-expanded") {
      out.push({
        kind: "handoff-collapse-bar",
        id: unit.id,
        commentIds: unit.commentIds,
        summary: unit.summary,
      });
      out.push(...unit.rows);
    } else {
      out.push({
        kind: "handoff-fold-bar",
        id: unit.id,
        commentIds: unit.commentIds,
        entries: unit.entries,
        summary: unit.summary,
      });
    }
  }
  return out;
}

function ResolvedToggleReveal({
  id,
  domId,
  toggledRef,
  className,
  children,
}: {
  id: string;
  domId?: string;
  toggledRef: React.RefObject<Set<string>>;
  className?: string;
  children: ReactNode;
}) {
  const ref = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (!toggledRef.current.delete(id)) return;
    const anim = revealElement(ref.current, UI_MOTION_DURATION.fast * 1000, -3);
    return () => { anim?.cancel(); };
  }, [id, toggledRef]);
  return <div ref={ref} id={domId} className={className}>{children}</div>;
}

function TimelineSkeleton({ count = 2 }: { count?: number } = {}) {
  return (
    <div data-slot="timeline-skeleton" className="mt-4 flex flex-col gap-3">
      {Array.from({ length: count }).map((_, i) => (
        <Card key={i} className="!py-0 !gap-0 overflow-clip">
          <div className="flex items-center gap-2.5 px-4 pt-3 pb-2 max-md:px-3">
            <Skeleton className="size-6 shrink-0 rounded-full" />
            <Skeleton className="h-4 w-24" />
            <Skeleton className="h-3.5 w-14" />
          </div>
          <div className="space-y-2 px-4 pb-4 max-md:px-3">
            <Skeleton className="h-4 w-full" />
            <Skeleton className="h-4 w-4/5" />
          </div>
        </Card>
      ))}
    </div>
  );
}

/** Rows Virtuoso keeps mounted beyond the viewport, in px each way. */
const TIMELINE_OVERSCAN = { top: 800, bottom: 800 };
/** Upper bound on a deep link holding the overscan back (see landingOverscanStep). */
const LANDING_OVERSCAN_HOLD_MAX_MS = 3000;
/** Upper bound for masking a scroll correction and deferring secondary controls. */
const LANDING_CHROME_HOLD_MAX_MS = 500;
/** Overscan while a deep link lands, then on each idle step after it, before TIMELINE_OVERSCAN. */
const LANDING_OVERSCAN_STEPS = [0, 200, 400];
/** How long a resolve click waits for its optimistic update before giving up its scroll anchor. */
const RESOLVE_ANCHOR_TTL_MS = 5000;

// SubIssueRow — sub-issue list item with inline status & assignee editing

export const SubIssueRow = memo(function SubIssueRow({
  child,
  childProgress,
  rowProps,
  customProperties,
  guest = false,
}: {
  child: Issue;
  /** The sub-issue's OWN children progress (it can itself be a parent). */
  childProgress?: { done: number; total: number };
  /** User-level display preference: which built-in fields the row shows. */
  rowProps: SubIssueRowProperties;
  /** Workspace custom properties the user opted into showing on rows. */
  customProperties: IssueProperty[];
  /** Guests see read-only status, due date, and assignee with no checkbox or pickers. */
  guest?: boolean;
}) {
  const { t } = useT("issues");
  const locale = useLocale();
  const paths = useWorkspacePaths();
  const qc = useOptionalQueryClient();
  const wsId = useWorkspaceId();
  const updateIssue = useUpdateIssue();
  const openModal = useModalStore((s) => s.open);
  const { selectedIds, toggle: toggleSelected } = useIssueSurfaceSelection();
  const selected = !guest && selectedIds.has(child.id);
  const childStatusCatalog = useIssueStatuses(wsId);
  // Category, not key: a custom status in the done/cancelled categories is
  // finished work and has to strike through like any other. (MUL-6243)
  const isDone = issueBehavesAsAny(child, ["done", "closed"]);
  const labels = rowProps.labels ? (child.labels ?? []) : [];
  const customPropsWithValue = customProperties.filter(
    (p) => child.properties?.[p.id] !== undefined,
  );

  const handleUpdate = useCallback(
    (
      updates: Partial<UpdateIssueRequest>,
      options?: { skipRunConfirm?: boolean },
    ) => {
      if (guest) return;
      if (!options?.skipRunConfirm) {
        const intent = runConfirmIntent(child, updates, { entryOf: childStatusCatalog.entryOf });
        if (intent) {
          openModal("issue-run-confirm", intent);
          return;
        }
      }
      const undoSnapshot = captureSingleIssueUndoSnapshot(
        qc,
        wsId,
        child.id,
        updates,
        { fallbackIssue: child },
      );
      const undoMessageForKind = (kind: IssueUndoKind) => {
        switch (kind) {
          case "status":
            return t(($) => $.undo.status_updated);
          case "assignee":
            return t(($) => $.undo.assignee_updated);
          case "priority":
            return t(($) => $.undo.priority_updated);
          case "project":
            return t(($) => $.undo.project_updated);
          case "move":
            return t(($) => $.undo.issue_moved);
          default:
            return t(($) => $.undo.issue_updated);
        }
      };
      const undoMessage = undoSnapshot ? undoMessageForKind(undoSnapshot.kind) : null;
      const undoLabel = t(($) => $.undo.action);
      const undoFailed = t(($) => $.undo.failed);

      void updateIssue
        .mutateAsync({
          id: child.id,
          ...updates,
        })
        .then(
          () => {
            if (qc && undoSnapshot && undoMessage) {
              pushSingleIssueUndo({
                qc,
                wsId,
                snapshot: undoSnapshot,
                message: undoMessage,
                undoLabel,
                undoFailedMessage: undoFailed,
              });
            }
          },
          (err: unknown) =>
            toast.error(
              err instanceof Error && err.message
                ? err.message
                : t(($) => $.detail.update_failed),
            ),
        );
    },
    [guest, child, childStatusCatalog.entryOf, openModal, qc, wsId, updateIssue, t],
  );

  const statusIcon = (
    <StatusIcon
      status={child.status}
      category={childStatusCatalog.categoryOf(child.status)}
      color={childStatusCatalog.colorOf(child.status)}
      icon={childStatusCatalog.iconOf(child.status)}
      className="h-[15px] w-[15px] shrink-0"
    />
  );

  const dueDateDisplay =
    rowProps.dueDate && child.due_date ? (
      <span
        className={cn(
          "flex shrink-0 items-center gap-1 text-caption tabular-nums",
          !isDone && isPastDateOnly(child.due_date)
            ? "text-destructive"
            : "text-muted-foreground",
        )}
      >
        <CalendarDays className="size-3" />
        {shortDate(child.due_date, locale)}
      </span>
    ) : null;

  const assigneeDisplay =
    child.assignee_type && child.assignee_id ? (
      <ActorAvatar
        actorType={child.assignee_type}
        actorId={child.assignee_id}
        size="sm"
        profileLink={false}
        className="shrink-0"
      />
    ) : (
      <span
        aria-hidden
        className="h-5 w-5 rounded-full border border-dashed border-muted-foreground/30 shrink-0"
      />
    );

  // AppLink wraps only the title/identifier area. Pickers and checkbox are
  // siblings, so their clicks never navigate — no stopPropagation acrobatics
  // and no risk of the native checkbox / picker triggers being blocked.
  // Right-click anywhere on the row opens the shared issue actions menu
  // (priority, labels, dates, delete, …) — the same menu as list rows.
  return (
    <IssueActionsContextMenu issue={child}>
      <div
        className={cn(
          "flex items-center gap-2.5 px-3 py-2 hover:bg-accent/50 transition-colors group/row",
          selected && "bg-accent/30",
        )}
      >
        {/* Priority yields on row hover or checkbox keyboard focus.
            Opacity (not display) keeps the checkbox keyboard-tabbable. */}
        {(!guest || rowProps.priority) && (
          <div className="group/selection relative flex h-4 w-4 shrink-0 items-center justify-center">
            {rowProps.priority && (
              <PriorityIcon
                priority={child.priority}
                className={cn(
                  "transition-opacity",
                  !guest &&
                    (selected
                      ? "opacity-0"
                      : "group-hover/row:opacity-0 group-has-[:focus-visible]/selection:opacity-0"),
                )}
              />
            )}
            {!guest && (
              <Checkbox
                checked={selected}
                onCheckedChange={() => toggleSelected(child.id)}
                aria-label={t(($) => $.detail.select_sub_issue_aria, {
                  identifier: child.identifier,
                })}
                className={cn(
                  "absolute inset-0 cursor-pointer border-foreground/20 bg-background transition-[opacity,color,background-color,border-color] duration-100 motion-reduce:transition-none after:-inset-x-1.5 after:-inset-y-2 dark:border-input dark:bg-input/30",
                  selected
                    ? "opacity-100"
                    : "opacity-0 group-hover/row:opacity-100 focus-visible:opacity-100",
                )}
              />
            )}
          </div>
        )}
        {guest ? (
          statusIcon
        ) : (
          <StatusPicker
            status={child.status}
            onUpdate={handleUpdate}
            projectId={child.project_id}
            issue={child}
            align="start"
            trigger={statusIcon}
          />
        )}
        <AppLink
          href={paths.issueDetail(issueRouteRef(child))}
          className="flex min-w-0 flex-1 items-center gap-2.5"
        >
          <span className="text-caption text-muted-foreground tabular-nums shrink-0">
            {child.identifier}
          </span>
          <IssueAgentActivityIndicator issueId={child.id} />
          <span className="flex min-w-0 flex-1 items-center gap-1.5">
            <span
              className={cn(
                "text-body truncate",
                isDone
                  ? "text-muted-foreground"
                  : "group-hover/row:text-foreground",
              )}
            >
              {child.title}
            </span>
            {labels.length > 0 && (
              <span className="hidden max-w-[200px] shrink-0 items-center gap-1 overflow-hidden md:inline-flex">
                {labels.slice(0, 2).map((label) => (
                  <LabelChip key={label.id} label={label} />
                ))}
                {labels.length > 2 && (
                  <span className="text-micro text-muted-foreground">
                    +{labels.length - 2}
                  </span>
                )}
              </span>
            )}
            {customPropsWithValue.length > 0 && (
              <span className="hidden max-w-[260px] shrink-0 items-center gap-1 overflow-hidden md:inline-flex">
                {customPropsWithValue.slice(0, 3).map((property) => (
                  <span
                    key={property.id}
                    className="inline-flex max-w-[120px] items-center gap-1 rounded-full bg-muted/60 px-1.5 py-0.5 text-micro text-muted-foreground"
                  >
                    <PropertyIcon property={property} className="size-3 text-micro" />
                    <CustomPropertyValueDisplay
                      property={property}
                      value={child.properties?.[property.id]}
                    />
                  </span>
                ))}
              </span>
            )}
            {rowProps.childProgress && childProgress && childProgress.total > 0 && (
              <span className="inline-flex shrink-0 items-center gap-1 rounded-full bg-muted/60 px-1.5 py-0.5">
                <ProgressRing
                  done={childProgress.done}
                  total={childProgress.total}
                  size={11}
                />
                <span className="text-micro text-muted-foreground tabular-nums font-medium">
                  {childProgress.done}/{childProgress.total}
                </span>
              </span>
            )}
          </span>
        </AppLink>
        {rowProps.dueDate && child.due_date && (
          guest ? (
            dueDateDisplay
          ) : (
            <DueDatePicker
              dueDate={child.due_date}
              onUpdate={handleUpdate}
              align="end"
              trigger={dueDateDisplay}
            />
          )
        )}
        {rowProps.assignee && (
          guest ? (
            assigneeDisplay
          ) : (
            <AssigneePicker
              assigneeType={child.assignee_type}
              assigneeId={child.assignee_id}
              onUpdate={handleUpdate}
              align="end"
              trigger={assigneeDisplay}
            />
          )
        )}
      </div>
    </IssueActionsContextMenu>
  );
});

// SubIssueDisplayPopover — per-user "which properties do rows show" control

// Reuses the main Display panel's `card_*` labels — the property names are
// identical, so the sub-issues control needs no locale keys of its own.
const SUB_ISSUE_ROW_PROPERTY_LABEL_KEY: Record<
  SubIssueRowPropertyKey,
  "card_priority" | "card_labels" | "card_child_progress" | "card_due_date" | "card_assignee"
> = {
  priority: "card_priority",
  labels: "card_labels",
  childProgress: "card_child_progress",
  dueDate: "card_due_date",
  assignee: "card_assignee",
};

function SubIssueDisplayPopover({
  workspaceProperties,
}: {
  workspaceProperties: IssueProperty[];
}) {
  const { t } = useT("issues");
  const rowProperties = useSubIssueDisplayStore((s) => s.rowProperties);
  const rowPropertyIds = useSubIssueDisplayStore((s) => s.rowPropertyIds);
  const toggleRowProperty = useSubIssueDisplayStore((s) => s.toggleRowProperty);
  const toggleRowPropertyId = useSubIssueDisplayStore((s) => s.toggleRowPropertyId);

  return (
    <Popover>
      <Tooltip>
        <PopoverTrigger
          render={
            <TooltipTrigger
              render={
                <button
                  type="button"
                  className="inline-flex h-7 w-7 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground transition-colors"
                  aria-label={t(($) => $.display.tooltip)}
                >
                  <SlidersHorizontal className="h-3.5 w-3.5" />
                </button>
              }
            />
          }
        />
        <TooltipContent side="bottom">{t(($) => $.display.tooltip)}</TooltipContent>
      </Tooltip>
      <PopoverContent align="end" className="w-56 p-0">
        <div className="px-3 py-2.5">
          <div className="space-y-2">
            {SUB_ISSUE_ROW_PROPERTY_KEYS.map((key) => (
              <label
                key={key}
                className="flex cursor-pointer items-center justify-between"
              >
                <span className="text-body">
                  {t(($) => $.display[SUB_ISSUE_ROW_PROPERTY_LABEL_KEY[key]])}
                </span>
                <Switch
                  size="sm"
                  checked={rowProperties[key]}
                  onCheckedChange={() => toggleRowProperty(key)}
                />
              </label>
            ))}
            {workspaceProperties.map((property) => (
              <label
                key={property.id}
                className="flex cursor-pointer items-center justify-between gap-3"
              >
                <span className="flex min-w-0 items-center gap-1.5 truncate text-body">
                  <PropertyIcon property={property} className="size-3.5 text-caption" />
                  <span className="truncate">{property.name}</span>
                </span>
                <Switch
                  size="sm"
                  checked={rowPropertyIds.includes(property.id)}
                  onCheckedChange={() => toggleRowPropertyId(property.id)}
                />
              </label>
            ))}
          </div>
        </div>
      </PopoverContent>
    </Popover>
  );
}

// Props

/** The Inbox page, hosting this detail for the notification it has open. */
export interface IssueDetailInboxHost {
  /**
   * The notification's header actions (Snooze, Archive / Undo, Next /
   * Restore), rendered inline in `BreadcrumbHeader`. Receives `openMoreMenu`
   * so shortcuts needing a scope choice (`⇧E`) can open the header's unified
   * `⋯` menu, and `guest` so guests' standalone menu owns `⇧E`.
   */
  bar: (controls?: { openMoreMenu?: () => void; guest?: boolean }) => ReactNode;
  /** Notification items prepended to the header's unified `⋯` menu. */
  menuItems?: () => ReactNode;
  /** Standalone notification `⋯` menu for guests (who have no issue menu). */
  guestMoreMenu?: () => ReactNode;
  /** The open notification, so a cold load shows its identifier at once. */
  item?: InboxItem;
}

interface IssueDetailProps {
  issueId: string;
  onDelete?: () => void;
  /**
   * Set on the Inbox page: the breadcrumb is the issue alone (the Inbox's
   * list is beside it, or a phone's back control names it), the notification's
   * actions live inline in the header, and the header offers the issue's own
   * page.
   */
  inbox?: IssueDetailInboxHost;
  defaultSidebarOpen?: boolean;
  layoutId?: string;
  /** When set, the issue detail will auto-scroll to this comment and briefly highlight it. */
  highlightCommentId?: string;
  /**
   * Bump to replay the `highlightCommentId` landing on an already-mounted
   * detail. A remount replays it by itself (fresh mount, cleared memento
   * entry); this token is for a host that asks again with neither remount
   * nor guaranteed re-render. The bump both re-arms the landing guard and
   * forces the render that re-reads the cleared memento entry.
   */
  highlightRequestToken?: number;
  /**
   * The host asked for this landing and has not seen it land (a notification
   * clicked on another page). It runs even where this route records the
   * comment as already landed; `onHighlightLanded` reports when it did.
   */
  highlightRequestPending?: boolean;
  onHighlightLanded?: () => void;
  /** The app confirmation an Inbox notification points at; its card scrolls
   * into view and flashes, replayed by `highlightRequestToken`. */
  highlightAppRequestId?: string;
  /**
   * Far-left header slot, replacing the mobile sidebar trigger. Only the
   * loaded header falls back to that trigger; the loading and not-found states
   * draw just this slot, so a host that hands its whole screen to this detail
   * (the inbox, on a phone) passes the trigger here to keep the nav reachable
   * in every state.
   */
  leadingAction?: ReactNode;
  /**
   * `"peek"` renders the detail inside the board's side peek (`IssuePeekHost`):
   * a single column with the core properties as pills under the title, no
   * properties sidebar, and `trailingActions` where the sidebar toggle sits.
   */
  variant?: "page" | "peek";
  /** Peek only: host controls at the end of the header (e.g. close). */
  trailingActions?: ReactNode;
  /**
   * Read the viewer's inbox notifications on this issue while it is on screen
   * (MUL-8588). The inbox turns this off for the issue it has open: it reads
   * the notification it selected itself, and keeps one marked unread there.
   */
  readsInbox?: boolean;
  /** The route already completed the authoritative detail read this mount. */
  skipInitialRefetch?: boolean;
  /**
   * Route only: the file name of a `/deliverables/<name>` link. Opens the
   * newest upload of that deliverable once the timeline has loaded.
   */
  openDeliverable?: string;
  /**
   * Route only: the deliverable link has been dealt with (the viewer it
   * opened closed, or the file is missing); the route puts the plain issue
   * address back.
   */
  onDeliverableLinkDone?: () => void;
}

/**
 * The header row a loading or failed detail shows where the breadcrumb goes,
 * at the same height, so the page does not jump when the issue lands.
 */
function DetailStateBar({ children, trailing }: { children?: ReactNode; trailing?: ReactNode }) {
  const titleBar = usePageHeaderTitleBar();
  return (
    <div
      className={cn("flex h-12 shrink-0 items-center gap-2 border-b", PAGE_GUTTER, titleBar.className)}
      style={titleBar.style}
    >
      {children}
      {trailing && <div className="ml-auto flex shrink-0 items-center gap-1">{trailing}</div>}
    </div>
  );
}

// Not found

/**
 * Exported so `IssueDetailRoute` can render it for an identifier that names no
 * issue. The route must NOT fall through to `IssueDetail` in that case: doing
 * so mounts a second observer on the already-failed query, which refetches it
 * and restarts the resolve/remount cycle indefinitely.
 */
export function IssueNotFound({
  showBackLink = true,
  leading,
  trailing,
}: {
  showBackLink?: boolean;
  /**
   * Host-supplied leading control, mirrored from `IssueDetailProps.leadingAction`.
   * A host that hands its whole screen to this component (the inbox, on a
   * phone) has no bar of its own left, so this state has to carry the nav
   * trigger or there is none.
   */
  leading?: ReactNode;
  /** Host controls at the end of the bar — the side peek's close button. */
  trailing?: ReactNode;
}) {
  const { t } = useT("issues");
  const backOrReplace = useBackOrReplace();
  const paths = useWorkspacePaths();
  const titleBar = usePageHeaderTitleBar();

  return (
    <div className="flex flex-1 min-h-0 flex-col">
      {(leading || trailing || titleBar.active) && (
        <DetailStateBar trailing={trailing}>{leading}</DetailStateBar>
      )}
      <CollectionPageState
        icon={FileQuestion}
        title={t(($) => $.detail.not_found_title)}
        description={t(($) => $.detail.not_found)}
        actions={
          showBackLink ? (
            <Button variant="outline" size="sm" onClick={() => backOrReplace(paths.issues())}>
              <ChevronLeft aria-hidden="true" />
              {t(($) => $.detail.back)}
            </Button>
          ) : undefined
        }
      />
    </div>
  );
}

/** Safe primary-read failure; host navigation remains available during retry. */
export function IssueLoadError({
  showBackLink = true,
  leading,
  trailing,
  onRetry,
  isRetrying,
}: {
  showBackLink?: boolean;
  leading?: ReactNode;
  trailing?: ReactNode;
  onRetry: () => Promise<void>;
  isRetrying: boolean;
}) {
  const { t } = useT("issues");
  const backOrReplace = useBackOrReplace();
  const paths = useWorkspacePaths();
  const titleBar = usePageHeaderTitleBar();

  return (
    <div className="flex flex-1 min-h-0 flex-col">
      {(leading || trailing || titleBar.active) && (
        <DetailStateBar trailing={trailing}>{leading}</DetailStateBar>
      )}
      <CollectionPageState
        icon={AlertTriangle}
        title={t(($) => $.detail.load_failed)}
        actions={
          <>
            <Button size="sm" disabled={isRetrying} aria-busy={isRetrying} onClick={() => { void onRetry(); }}>
              {isRetrying && <Loader2 aria-hidden="true" className="animate-spin motion-reduce:animate-none" />}
              {t(($) => $.detail.load_retry)}
            </Button>
            {showBackLink && (
              <Button variant="outline" size="sm" onClick={() => backOrReplace(paths.issues())}>
                <ChevronLeft aria-hidden="true" />
                {t(($) => $.detail.back)}
              </Button>
            )}
          </>
        }
      />
    </div>
  );
}

// Loading skeleton

const ISSUE_DETAIL_LAYOUT_ID = "multica_issue_detail_layout";
const ISSUE_PAGE_TITLE_CLASS = "text-display-sm font-semibold";
/**
 * Exported so `IssueDetailRoute` can show the identical frame while it resolves
 * an identifier URL to its issue — the two waits are indistinguishable to the
 * user, and rendering the same skeleton keeps them that way.
 */
function IssueSidebarSkeletonRows({ className }: { className?: string }) {
  return (
    <div className={cn("space-y-5", className)}>
      {Array.from({ length: 4 }).map((_, i) => (
        <div key={i} className="flex items-center gap-2">
          <Skeleton className="h-3 w-16 shrink-0" />
          <Skeleton className="h-5 w-24" />
        </div>
      ))}
      <Skeleton className="h-px w-full" />
      {Array.from({ length: 3 }).map((_, i) => (
        <div key={i} className="flex items-center gap-2">
          <Skeleton className="h-3 w-16 shrink-0" />
          <Skeleton className="h-4 w-28" />
        </div>
      ))}
    </div>
  );
}

export function IssueDetailSkeleton({
  leading,
  trailing,
  sidebar = true,
  layoutId = ISSUE_DETAIL_LAYOUT_ID,
  inboxItem,
}: {
  leading?: ReactNode;
  trailing?: ReactNode;
  sidebar?: boolean;
  layoutId?: string;
  inboxItem?: InboxItem | null;
} = {}) {
  const { defaultLayout } = useDefaultLayout({ id: layoutId });
  const sidebarOpen = sidebar && getAnimatedRightSidebarInitialOpen(true, defaultLayout);
  const savedSidebarPct =
    typeof defaultLayout?.sidebar === "number" && defaultLayout.sidebar > 0
      ? defaultLayout.sidebar
      : null;

  return (
    <div className="flex flex-1 min-h-0 flex-col">
      {/* The host's leading control is real from the first frame, not once
          the issue lands: a host that gave up its own bar for `leadingAction`
          has nothing else to offer while this skeleton owns the screen. */}
      <DetailStateBar trailing={trailing}>
        {leading ?? (
          inboxItem?.issue_identifier ? (
            <span className="text-caption font-medium text-muted-foreground">
              {inboxItem.issue_identifier}
            </span>
          ) : (
            <>
              <Skeleton className="h-4 w-16" />
              <Skeleton className="h-4 w-4" />
              <Skeleton className="h-4 w-24" />
            </>
          )
        )}
      </DetailStateBar>
      <div className="flex flex-1 min-h-0">
        {/* Same scrollbar-gutter as the loaded scroller below, so the skeleton
            column doesn't shift sideways when real content mounts. */}
        <div className="@container flex-1 overflow-y-auto [scrollbar-gutter:stable_both-edges]">
          {/* Width and gutters match the loaded column exactly (see its
              comment), so the skeleton doesn't reflow sideways when real
              content mounts. */}
          <div className={cn(READING_COLUMN, ISSUE_READING_GUTTER, "py-[var(--space-lg,1.5rem)] space-y-6 md:py-[var(--detail-page-padding-y,var(--space-xl,2rem))]")}>
            {inboxItem?.title ? (
              <div className={cn("w-full leading-snug text-foreground", ISSUE_PAGE_TITLE_CLASS)}>
                {inboxItem.title}
              </div>
            ) : (
              <Skeleton className="h-8 w-3/4" />
            )}
            <div className="space-y-2">
              <Skeleton className="h-4 w-full" />
              <Skeleton className="h-4 w-5/6" />
              <Skeleton className="h-4 w-2/3" />
            </div>
            <Skeleton className="h-px w-full" />
            <div className="space-y-3">
              <Skeleton className="h-4 w-20" />
              <TimelineSkeleton count={1} />
            </div>
          </div>
        </div>
        {sidebarOpen && (
          <div
            data-slot="issue-detail-skeleton-sidebar"
            style={
              savedSidebarPct !== null
                ? { width: `${savedSidebarPct}%`, minWidth: "260px", maxWidth: "420px" }
                : undefined
            }
            className="hidden shrink-0 md:block w-80 border-l p-4"
          >
            <IssueSidebarSkeletonRows />
          </div>
        )}
      </div>
    </div>
  );
}

// IssueDetail

export function IssueDetail({ issueId, onDelete, inbox, defaultSidebarOpen = true, layoutId = ISSUE_DETAIL_LAYOUT_ID, highlightCommentId: linkedCommentId, highlightRequestToken: linkedRequestToken, highlightRequestPending = false, onHighlightLanded, highlightAppRequestId, leadingAction, variant = "page", trailingActions, readsInbox = true, skipInitialRefetch = false, openDeliverable, onDeliverableLinkDone }: IssueDetailProps) {
  const isPeek = variant === "peek";
  const { t } = useT("issues");
  const { t: tCommon } = useT("common");
  const locale = useLocale();
  const timeAgo = useTimeAgo();
  const wakeupText = useWakeupText();
  const id = issueId;
  const [deliverableJump, setDeliverableJump] = useState<{
    issueId: string;
    linkedCommentId: string | undefined;
    linkedRequestToken: number | undefined;
    commentId: string;
    token: number;
  } | null>(null);
  const activeDeliverableJump = deliverableJump?.issueId === id &&
    deliverableJump.linkedCommentId === linkedCommentId &&
    deliverableJump.linkedRequestToken === linkedRequestToken ? deliverableJump : null;
  const highlightCommentId = activeDeliverableJump?.commentId ?? linkedCommentId;
  const highlightRequestToken = activeDeliverableJump?.token ?? linkedRequestToken;
  useEffect(() => {
    setDeliverableJump(null);
  }, [id, linkedCommentId, linkedRequestToken]);
  const user = useAuthStore((s) => s.user);
  const paths = useWorkspacePaths();
  const openModal = useModalStore((state) => state.open);

  // Issue navigation — read from TQ list cache
  const wsId = useWorkspaceId();
  const { data: members = [] } = useQuery(memberListOptions(wsId));
  const { data: agents = [] } = useQuery(agentListOptions(wsId));
  // A guest (MUL-9420) reads and comments; it edits nothing and sees no runs.
  const guest = useIsGuest(wsId);
  // Workspace owners and admins moderate any comment authored by anyone
  // (mirrors backend `comment.go:507-512`). Computed here so per-comment
  // rendering doesn't have to re-derive it for every row.
  const currentUserRole =
    members.find((m) => m.user_id === user?.id)?.role ?? null;
  const canModerateComments =
    currentUserRole === "owner" || currentUserRole === "admin";
  const { data: allIssues = [] } = useQuery(issueListOptions(wsId));
  const { getActorName } = useActorName();
  const resolveStatusLabel = useStatusLabel(wsId);
  // Activity and issue visuals share the catalog's custom geometry and color;
  // built-ins keep their fixed glyph and semantic token.
  const { categoryOf: resolveStatusCategory, colorOf: resolveStatusColor, iconOf: resolveStatusIcon } =
    useIssueStatuses(wsId);
  // Description autosave is deliberately NOT gated (no explicit submit; the
  // editor already strips `blob:` before serializing and binds ids on the
  // later save). It still needs the failure toast, or a failed upload just
  // erases its own placeholder and the file disappears unexplained.
  const {
    uploadWithToast,
    storageRefusal: descStorageRefusal,
    dismissStorageRefusal: dismissDescStorageRefusal,
  } = useEditorUpload({ inlineStorageNotice: true });
  const { defaultLayout, onLayoutChanged } = useDefaultLayout({
    id: layoutId,
  });
  const sidebarRef = usePanelRef();
  const isMobile = useIsMobile();
  const desktopSidebarInitialOpen = getAnimatedRightSidebarInitialOpen(
    defaultSidebarOpen,
    defaultLayout,
  );
  const {
    open: desktopSidebarOpen,
    visualOpen: desktopSidebarVisualOpen,
    motionEnabled: desktopSidebarMotionEnabled,
    beginToggle: beginDesktopSidebarToggle,
    handleResize: handleDesktopSidebarResize,
  } = useAnimatedRightSidebarState(desktopSidebarInitialOpen);
  const [mobileSidebarOpen, setMobileSidebarOpen] = useState(false);

  useEffect(() => {
    if (isMobile) {
      setMobileSidebarOpen(false);
    }
  }, [isMobile]);
  const imageReply = useImageReply();
  const outerPeek = useIssuePeekActions();
  const outerPeekId = useIssuePeekId();
  const outerPeekHostRef = useIssuePeekHostRef();
  const reportReturnPreview = useIssuePeekReturnPreview();
  const outerPeekOpen = !isPeek && !!outerPeekId;
  const [returnPeekId, setReturnPeekId] = useState<string | null>(null);
  const returnPeekRef = useIssueRouteRef(wsId, returnPeekId ?? "");
  const peekFallbackRef = useIssueRouteRef(wsId, isPeek ? id : "");
  const dock = usePreviewDock(desktopSidebarOpen || !!returnPeekId, {
    compact: isMobile,
    covered: outerPeekOpen,
    measureHostRef: !isPeek && outerPeekHostRef ? outerPeekHostRef : undefined,
    onBeforeStart:
      !isPeek && outerPeek
        ? () => {
            if (outerPeekId) {
              setReturnPeekId(outerPeekId);
              outerPeek.close();
            }
          }
        : undefined,
    renderBack: returnPeekId
      ? (close) => (
          <PreviewBack
            label={returnPeekRef === returnPeekId ? t(($) => $.peek.panel_label) : returnPeekRef}
            onBack={() => {
              const target = returnPeekId;
              setReturnPeekId(null);
              close();
              outerPeek?.open(target);
            }}
          />
        )
      : undefined,
  });
  useEffect(() => {
    if (!dock.active) setReturnPeekId(null);
  }, [dock.active]);
  useEffect(() => {
    if (isPeek || !reportReturnPreview) return;
    reportReturnPreview(outerPeekOpen && dock.active ? dock.filename : null);
    return () => reportReturnPreview(null);
  }, [isPeek, reportReturnPreview, outerPeekOpen, dock.active, dock.filename]);
  const reduceMotion = useReducedMotion();
  const previewing = !isPeek && !isMobile && dock.active && !outerPeekOpen;
  const sidebarYielded = !isPeek && !isMobile && outerPeekOpen && desktopSidebarOpen;
  // While the outer peek's marginRight eases back to 0 (200ms), keep the
  // panel group's minSize/persistence unlocked so the transiently narrow
  // container never clamps the user's saved sidebar width.
  const [prevSidebarYielded, setPrevSidebarYielded] = useState(sidebarYielded);
  const [restoringFromPeek, setRestoringFromPeek] = useState(false);
  if (sidebarYielded !== prevSidebarYielded) {
    setPrevSidebarYielded(sidebarYielded);
    if (prevSidebarYielded && !sidebarYielded && !reduceMotion) {
      setRestoringFromPeek(true);
    } else if (sidebarYielded) {
      setRestoringFromPeek(false);
    }
  }
  useEffect(() => {
    if (!restoringFromPeek) return;
    const timer = window.setTimeout(() => setRestoringFromPeek(false), 240);
    return () => window.clearTimeout(timer);
  }, [restoringFromPeek]);
  const sidebarOpen = isMobile
    ? mobileSidebarOpen
    : sidebarYielded
      ? false
      : previewing
        ? !dock.collapsed
        : desktopSidebarOpen;
  const [propertiesOpen, setPropertiesOpen] = useState(true);
  const [parentIssueOpen, setParentIssueOpen] = useState(true);
  const [treeOpen, setTreeOpen] = useState(false);
  useEffect(() => setTreeOpen(false), [id]);
  // An empty section the reader picked from the add row, shown until its form closes.
  const [sidebarReveal, setSidebarReveal] = useState<IssueSidebarAddable | null>(null);
  useEffect(() => setSidebarReveal(null), [id]);
  const [pullRequestsOpen, setPullRequestsOpen] = useState(true);
  const githubSettings = useGitHubSettings();
  const pluginsEnabled = useFeatureEnabled(PLUGINS_V1_FLAG, false);

  // Per-issue, per-session set of optional properties currently visible in
  // the sidebar Properties section. Seeded on issue switch with whichever
  // fields are already set; "+ Add property" adds an entry, clearing a
  // value does *not* remove one (avoids row-flicker on edit → clear).
  // Resets when the user navigates to a different issue.
  const [sessionOptionalProps, setSessionOptionalProps] = useState<Set<OptionalPropKey>>(
    () => new Set(),
  );
  // Same progressive-disclosure machinery for custom properties, keyed by
  // property definition id instead of a static key union.
  const [visibleCustomProps, setVisibleCustomProps] = useState<Set<string>>(() => new Set());
  const [autoOpenCustomProp, setAutoOpenCustomProp] = useState<string | null>(null);
  // Optional property to auto-open as soon as it's mounted (the user just
  // picked it from "+ Add property" and we want them dropped straight into
  // edit state). Consumed by the row that matches this key, cleared after.
  const [autoOpenProp, setAutoOpenProp] = useState<OptionalPropKey | null>(null);
  // Controlled state for the "+ Add property" popover. Base UI's Popover
  // doesn't auto-dismiss on item click (it's not a Menu primitive), so the
  // popover would stay open behind the newly auto-opened picker — two
  // popovers stacked. We close it explicitly in `addOptionalProp`.
  const [addPropPopoverOpen, setAddPropPopoverOpen] = useState(false);
  // Virtuoso's `customScrollParent` wants the HTMLElement, not a ref. A plain
  // `useRef.current` does not trigger a re-render when it populates, so the
  // Virtuoso prop would never receive the element. Callback ref + state fixes
  // that: setState triggers the re-render that hands Virtuoso the element.
  const [scrollContainerEl, setScrollContainerEl] = useState<HTMLDivElement | null>(null);
  // Read once when the container attaches, for the timeline's row height
  // estimates; 0 while it is not laid out (a hidden desktop tab).
  const [scrollContainerWidth, setScrollContainerWidth] = useState(0);
  // Matches `@xl` (36rem) on the scroll container (`@container`) using the exact
  // fractional content-box inline size — never rounded integer `clientWidth` —
  // so sub-pixel widths like 575.64px stay consistent with CSS container queries
  // and never mount the right-edge rail while the column is still in its narrow
  // gutter tier. Unmeasured (`0`, e.g. SSR/jsdom) stays false until measured.
  const [isNarrowDesktopPane, setIsNarrowDesktopPane] = useState(false);
  useLayoutEffect(() => {
    if (isMobile || isPeek || !scrollContainerEl) {
      setIsNarrowDesktopPane(false);
      return;
    }
    const readContentInlineWidth = (entry?: ResizeObserverEntry): number => {
      const boxInline = entry?.contentBoxSize?.[0]?.inlineSize;
      if (typeof boxInline === "number" && boxInline > 0) return boxInline;
      const rectWidth = entry?.contentRect?.width;
      if (typeof rectWidth === "number" && rectWidth > 0) return rectWidth;
      const rect = scrollContainerEl.getBoundingClientRect();
      if (rect.width > 0) {
        const cs = getComputedStyle(scrollContainerEl);
        const borderX = (parseFloat(cs.borderLeftWidth) || 0) + (parseFloat(cs.borderRightWidth) || 0);
        const scrollbarX = Math.max(
          0,
          scrollContainerEl.offsetWidth - scrollContainerEl.clientWidth - Math.round(borderX),
        );
        return Math.max(0, rect.width - borderX - scrollbarX);
      }
      return scrollContainerEl.clientWidth;
    };
    const measure = (entries?: ResizeObserverEntry[]) => {
      const width = readContentInlineWidth(entries?.[0]);
      if (width === 0) {
        setIsNarrowDesktopPane(false);
        return;
      }
      const rootFontSize = parseFloat(getComputedStyle(document.documentElement).fontSize) || 16;
      setIsNarrowDesktopPane(width < 36 * rootFontSize);
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver((entries) => measure(entries));
    ro.observe(scrollContainerEl);
    return () => ro.disconnect();
  }, [isMobile, isPeek, scrollContainerEl]);
  // Bottom comment composer. Measured when scrolling a freshly posted comment
  // into view so its bottom lands above the composer rather than behind it.
  const composerRef = useRef<HTMLDivElement | null>(null);
  const [composerEl, setComposerEl] = useState<HTMLDivElement | null>(null);
  const attachComposer = useCallback((el: HTMLDivElement | null) => {
    composerRef.current = el;
    setComposerEl(el);
  }, []);
  // Pull-based scroll restoration (MUL-4741): the platform serves the offset
  // captured when this route was last left. The ref-attach assignment covers
  // content that is already there; useIssueDetailScrollRestore applies it
  // again once the timeline has loaded. The timeline's Virtuoso must not get
  // it as `initialScrollTop`: with `customScrollParent` Virtuoso counts that
  // from the list's top, which sits below the description, so the page came
  // back a description's height further down.
  //
  // The container key carries the issue id: on the issue route that is
  // redundant with the route scoping, but in the inbox the selection lives
  // in the query string while memento entries key by pathname — a bare
  // "main" would restore notification A's offset into notification B's
  // detail.
  // The peek gets its own key: it is an overlay on the board's route, and
  // must neither restore the full page's offset nor leave one behind for it.
  const scrollContainerKey = `${isPeek ? "peek" : "main"}:${id}`;
  const restoredScrollTop = useRestoredScrollOffset(scrollContainerKey);
  // Whether this issue's comment-highlight deep link already landed here
  // (survives the tab's unmount, unlike didHighlightRef below): a remount
  // that restores the view must not re-run the jump.
  //
  // The landing effect reads it through a ref, NOT through its dependency
  // array: recording the landing writes this very value, and as an effect
  // dependency that write would re-fire the effect one commit after the
  // jump — whose cleanup cancels the centering rAF loop and the highlight
  // fade before a single frame ran. Every path that must re-evaluate the
  // landing already re-runs the effect through another dependency (mount,
  // items arriving, token bump), and the render that precedes it refreshes
  // this ref.
  //
  // A pending request ignores the entry: the host has not seen it land.
  const consumedHighlightId = useRestoredViewState(issueHighlightMementoKey(id));
  const highlightConsumed =
    !!highlightCommentId && !highlightRequestPending && consumedHighlightId === highlightCommentId;
  const highlightConsumedRef = useRef(highlightConsumed);
  highlightConsumedRef.current = highlightConsumed;
  // While a deep link lands, the timeline mounts only the rows the viewport
  // shows; its overscan (800px each way, several comment bodies) waits until
  // the target is on screen, so the landing frame renders the target thread
  // and little else. Afterwards the overscan grows back one step per idle
  // period, so the neighbours mount a few at a time instead of in one long
  // task. The hold is bounded in case the landing never runs (a target that
  // is gone). `null`: the full overscan.
  //
  // An Inbox click marks its landing pending before the page mounts.
  const landingAtMount = highlightRequestPending || (!!highlightCommentId && !highlightConsumed);
  // A desktop tab also mounts from scratch when returning to a cached
  // page. Give its visible rows the same head start as a notification.
  // Only the initial mount may defer controls, never a live editor.
  const desktopPage = !isPeek && isDesktopShell();
  const stageFirstPaint = landingAtMount || desktopPage;
  const [landingOverscanStep, setLandingOverscanStep] = useState<number | null>(
    () => (stageFirstPaint ? 0 : null),
  );
  const [landingSettled, setLandingSettled] = useState(false);
  const [landingAligned, setLandingAligned] = useState(false);
  const releaseLandingOverscan = useCallback(() => setLandingSettled(true), []);
  // The desktop composer and open sidebar stay in the layout from the
  // first frame. Only defer hidden controls and the thread minimap.
  const [landingChromeHeld, setLandingChromeHeld] = useState(() => stageFirstPaint);
  const releaseLandingChrome = useCallback(() => setLandingChromeHeld(false), []);
  const pendingInboxTransition = useInboxSelectionStore((s) =>
    wsId ? s.transitionByWorkspace[wsId] : undefined,
  );
  const [inboxTransition, setInboxTransition] = useState<{
    issueId: string;
    direction: InboxTransitionDirection;
  } | null>(null);
  const activeInboxTransition: InboxTransitionDirection | null = isPeek
    ? null
    : inboxTransition?.issueId === id
      ? inboxTransition.direction
      : pendingInboxTransition?.targetKey === id
        ? pendingInboxTransition.direction
        : null;
  useEffect(() => {
    if (!landingChromeHeld) return;
    if (landingSettled) return releaseLandingChrome();
    const timer = window.setTimeout(releaseLandingChrome, LANDING_CHROME_HOLD_MAX_MS);
    return () => window.clearTimeout(timer);
  }, [landingChromeHeld, landingSettled, releaseLandingChrome]);
  useEffect(() => {
    if (landingOverscanStep === null) return;
    if (!landingSettled) {
      const timer = window.setTimeout(releaseLandingOverscan, LANDING_OVERSCAN_HOLD_MAX_MS);
      return () => window.clearTimeout(timer);
    }
    const grow = () => setLandingOverscanStep((step) =>
      step === null || step + 1 >= LANDING_OVERSCAN_STEPS.length ? null : step + 1);
    if (typeof window.requestIdleCallback === "function") {
      const idle = window.requestIdleCallback(grow, { timeout: 250 });
      return () => window.cancelIdleCallback(idle);
    }
    const timer = window.setTimeout(grow, 16);
    return () => window.clearTimeout(timer);
  }, [landingOverscanStep, landingSettled, releaseLandingOverscan]);
  const timelineOverscan = landingOverscanStep === null
    ? TIMELINE_OVERSCAN
    : LANDING_OVERSCAN_STEPS[landingOverscanStep]!;
  const onHighlightLandedRef = useRef(onHighlightLanded);
  onHighlightLandedRef.current = onHighlightLanded;
  const writeViewState = useViewStateWriter();
  const rightSidebarShortcutTargetRef = useRef<HTMLDivElement | null>(null);
  const [pendingReveal, setPendingReveal] = useState<{
    issueId: string;
    targetId: string;
    rootId: string;
    kind: "comment" | "reply";
  } | null>(null);
  const scrollToTimelineBottom = useCallback((commentId: string, rootId?: string) => {
    // Posting a comment while filtered to Activity-only reveals it in All.
    setTimelineFilter((prev) => (prev === "activity" ? "all" : prev));
    // Keep the user's freshly posted comment expanded for the current session.
    useCommentBodyFoldStore.getState().expand(commentId, { instant: true });
    setPendingReveal({
      issueId: id,
      targetId: commentId,
      rootId: rootId ?? commentId,
      kind: rootId ? "reply" : "comment",
    });
  }, [id]);
  const handleOptimisticCommentAccepted = useCallback((commentId: string) => {
    // Transfer expanded-body state from the optimistic bubble to the server id.
    useCommentBodyFoldStore.getState().expand(commentId, { instant: true });
  }, []);
  // Context already shown expanded in this session (a trailing process-activity
  // block, or the previous latest long comment under auto-fold) must not
  // collapse in front of the reader just because they posted below it
  // (MUL-11749). Keyed by `id` so switching issues in Inbox resets synchronously.
  const [preservedContext, setPreservedContext] = useState<{
    issueId: string;
    trailingActivityIds: ReadonlySet<string>;
    latestCommentIds: ReadonlySet<string>;
  }>(() => ({
    issueId: id,
    trailingActivityIds: EMPTY_EXEMPT_IDS,
    latestCommentIds: EMPTY_EXEMPT_IDS,
  }));
  const preservedTrailingActivityIds =
    preservedContext.issueId === id ? preservedContext.trailingActivityIds : EMPTY_EXEMPT_IDS;
  const preservedLatestCommentIds =
    preservedContext.issueId === id ? preservedContext.latestCommentIds : EMPTY_EXEMPT_IDS;
  const lastActivityGroupIdRef = useRef<string | null>(null);
  const latestCommentIdRef = useRef<string | null>(null);
  const preserveVisibleContextBeforeSend = useCallback(
    (kind: "comment" | "reply") => {
      const trailingId = kind === "comment" ? lastActivityGroupIdRef.current : null;
      const prevLatestId = useCommentComposerStore.getState().autoFoldLongComments
        ? latestCommentIdRef.current
        : null;
      if (!trailingId && !prevLatestId) return;
      setPreservedContext((prev) => {
        const sameIssue = prev.issueId === id;
        const prevTrailing = sameIssue ? prev.trailingActivityIds : EMPTY_EXEMPT_IDS;
        const prevLatest = sameIssue ? prev.latestCommentIds : EMPTY_EXEMPT_IDS;
        const addTrailing = !!trailingId && !prevTrailing.has(trailingId);
        const addLatest = !!prevLatestId && !prevLatest.has(prevLatestId);
        if (sameIssue && !addTrailing && !addLatest) return prev;
        const nextTrailing = addTrailing ? new Set(prevTrailing).add(trailingId) : prevTrailing;
        const nextLatest = addLatest ? new Set(prevLatest).add(prevLatestId) : prevLatest;
        return { issueId: id, trailingActivityIds: nextTrailing, latestCommentIds: nextLatest };
      });
    },
    [id],
  );
  const [highlightedId, setHighlightedId] = useState<string | null>(null);
  // User preference: pin the bottom comment bar to the scroll viewport. Off
  // below `md` regardless of the preference — see the hook.
  const stickyComposer = useStickyComposer();
  // Read by the image rules in editor/styles/attachment.css; under
  // "thumbnails" the timeline's images also load the server's thumbnails.
  const commentImageLayout = useCommentComposerStore((s) => s.imageLayout);
  const autoFoldAgentHandoffs = useCommentComposerStore((s) => s.autoFoldAgentHandoffs);
  const expandedHandoffs = useHandoffExpandStore(selectExpandedHandoffs(id));
  const setHandoffsExpanded = useHandoffExpandStore((s) => s.setExpanded);
  const expandAllHandoffs = useHandoffExpandStore((s) => s.expandAll);
  const collapseAllHandoffs = useHandoffExpandStore((s) => s.collapseAll);
  const handleHandoffExpandChange = useCallback(
    (commentIds: readonly string[], expand: boolean, topLevelGroupId?: string) => {
      if (topLevelGroupId) {
        recentResolvedToggleRef.current.add(topLevelGroupId);
        if (expand) {
          for (const cid of commentIds) recentResolvedToggleRef.current.add(cid);
        }
      }
      setHandoffsExpanded(id, commentIds, expand);
    },
    [id, setHandoffsExpanded],
  );
  const handleExpandHandoffGroup = useCallback(
    (commentIds: readonly string[]) => {
      setHandoffsExpanded(id, commentIds, true);
    },
    [id, setHandoffsExpanded],
  );

  // Per-session: which resolved threads the user has temporarily expanded.
  // Not persisted (matches Linear) — reload collapses everything back to bars.
  // Store-backed (not component state) so the command palette's fold/unfold
  // all-comments commands can drive it from outside this page.
  const expandedResolved = useResolvedExpandStore(selectExpandedResolved(id));
  const setResolvedExpanded = useResolvedExpandStore((s) => s.setExpanded);
  // One-shot WAAPI reveal for user-clicked resolved thread expand/collapse only
  // (Virtuoso scroll remounts never read a populated id).
  const recentResolvedToggleRef = useRef<Set<string>>(new Set());
  const toggleResolvedExpand = useCallback((commentId: string, expand: boolean) => {
    recentResolvedToggleRef.current.add(commentId);
    setResolvedExpanded(id, commentId, expand);
    // On collapse the thread shrinks and the viewport would jump to whatever was
    // below; pull the just-folded thread back into view with the smallest
    // movement. rAF waits for the collapse to land before measuring.
    if (!expand) {
      requestAnimationFrame(() =>
        document.getElementById(`comment-${commentId}`)?.scrollIntoView({ block: "nearest" }),
      );
    }
  }, [id, setResolvedExpanded]);
  const clearResolvedExpand = useCallback((commentId: string) => {
    setResolvedExpanded(id, commentId, false);
  }, [id, setResolvedExpanded]);

  // Per-session process-block expansion overrides. Default rules live in
  // `resolveProcessGroupDisplay`; these sets capture user clicks that diverge
  // from the default. Not persisted, matching resolved threads.
  const [expandedActivityIds, setExpandedActivityIds] = useState<Set<string>>(() => new Set());
  const [collapsedActivityIds, setCollapsedActivityIds] = useState<Set<string>>(() => new Set());
  const [showOlderActivityIds, setShowOlderActivityIds] = useState<Set<string>>(() => new Set());
  const [timelineFilter, setTimelineFilter] = useState<TimelineFilter>("all");
  const cancelActiveLandingRef = useRef<(() => void) | null>(null);
  const handleTimelineFilterChange = useCallback((next: TimelineFilter) => {
    cancelActiveLandingRef.current?.();
    setTimelineFilter(next);
  }, []);
  useEffect(() => {
    setTimelineFilter("all");
  }, [id]);
  const expandActivityBlock = useCallback((groupId: string) => {
    setExpandedActivityIds((prev) => {
      if (prev.has(groupId)) return prev;
      const next = new Set(prev);
      next.add(groupId);
      return next;
    });
    setCollapsedActivityIds((prev) => {
      if (!prev.has(groupId)) return prev;
      const next = new Set(prev);
      next.delete(groupId);
      return next;
    });
    setShowOlderActivityIds((prev) => {
      if (prev.has(groupId)) return prev;
      const next = new Set(prev);
      next.add(groupId);
      return next;
    });
  }, []);
  const toggleActivityBlock = useCallback((id: string, currentlyExpanded: boolean) => {
    if (currentlyExpanded) {
      setCollapsedActivityIds((prev) => {
        const next = new Set(prev);
        next.add(id);
        return next;
      });
      setExpandedActivityIds((prev) => {
        if (!prev.has(id)) return prev;
        const next = new Set(prev);
        next.delete(id);
        return next;
      });
    } else {
      setExpandedActivityIds((prev) => {
        const next = new Set(prev);
        next.add(id);
        return next;
      });
      setCollapsedActivityIds((prev) => {
        if (!prev.has(id)) return prev;
        const next = new Set(prev);
        next.delete(id);
        return next;
      });
    }
  }, []);
  const showOlderActivities = useCallback((id: string) => {
    setShowOlderActivityIds((prev) => {
      if (prev.has(id)) return prev;
      const next = new Set(prev);
      next.add(id);
      return next;
    });
  }, []);
  const didHighlightRef = useRef<string | null>(null);
  // Highlight whose landing was cancelled after its anchor mounted but before
  // it finished aligning; the landing effect resumes it.
  const interruptedLandingRef = useRef<string | null>(null);
  // Last seen highlightRequestToken; a bump re-arms didHighlightRef so the
  // landing effect below replays on an already-mounted detail.
  const lastHighlightRequestTokenRef = useRef(highlightRequestToken);

  // Issue data from TQ — uses detail query, seeded from list cache if available.
  // Only seed when description is present; the list API omits it, so a partial
  // list row must not masquerade as a hydrated issue detail.
  const issueQuery = useQuery({
    ...issueDetailOptions(wsId, id),
    // List rows and issue-created realtime payloads intentionally omit the
    // detail-only source-context snapshot. They can still seed this query via
    // initialData, so reconcile with the authoritative detail endpoint when
    // mounting unless the route already completed that read. Without this, the global Infinity staleTime
    // hides source context until a full page refresh.
    refetchOnMount: skipInitialRefetch ? false : "always",
    initialData: () => {
      const cached = allIssues.find((i) => i.id === id);
      return cached?.description != null ? cached : undefined;
    },
  });
  const { data: issue = null, isLoading: issueLoading, refetch: refetchIssue } = issueQuery;
  const titleContainerRef = useRef<HTMLDivElement | null>(null);
  const hasInbox = !!inbox;
  const [inboxScrolledPastTitle, setInboxScrolledPastTitle] = useState(false);
  useEffect(() => {
    if (!hasInbox || !scrollContainerEl) {
      setInboxScrolledPastTitle(false);
      return;
    }
    const update = () => {
      const titleEl = titleContainerRef.current;
      if (titleEl) {
        const titleRect = titleEl.getBoundingClientRect();
        const containerRect = scrollContainerEl.getBoundingClientRect();
        if (titleRect.height > 0 || containerRect.height > 0) {
          const past = titleRect.bottom <= containerRect.top;
          setInboxScrolledPastTitle((prev) => (prev === past ? prev : past));
          return;
        }
      }
      const past = scrollContainerEl.scrollTop > 48;
      setInboxScrolledPastTitle((prev) => (prev === past ? prev : past));
    };
    update();
    scrollContainerEl.addEventListener("scroll", update, { passive: true });
    let ro: ResizeObserver | null = null;
    if (typeof ResizeObserver !== "undefined") {
      ro = new ResizeObserver(update);
      ro.observe(scrollContainerEl);
      if (titleContainerRef.current) ro.observe(titleContainerRef.current);
    }
    return () => {
      scrollContainerEl.removeEventListener("scroll", update);
      ro?.disconnect();
    };
  }, [hasInbox, scrollContainerEl, id, sidebarOpen, issue?.title]);
  const issueReadState = useIssueReadState(wsId, id, issueQuery);
  useMarkIssueReadWhileViewing(wsId, issue?.id ?? "");
  useMarkIssueInboxReadWhileViewing(wsId, issue?.id ?? "", readsInbox);
  const descriptionSourceId = `description:${id}`;
  // Autopilot-generated issues default to a collapsed instruction block so the
  // agent's timeline reply stays above the fold. Purely local UI state (never
  // mutates Yjs/DB); resets when navigating between issues and auto-expands
  // when a description annotation draft exists or Cmd+F / annotation click
  // targets the description.
  const [autopilotDescExpanded, setAutopilotDescExpanded] = useState(false);
  const [autopilotDescInstantReveal, setAutopilotDescInstantReveal] = useState(false);
  useEffect(() => {
    setAutopilotDescExpanded(false);
    setAutopilotDescInstantReveal(false);
  }, [id]);
  const revealAutopilotDescription = useCallback(() => {
    setAutopilotDescInstantReveal(true);
    setAutopilotDescExpanded(true);
  }, []);
  const handleAutopilotDescExpandedChange = useCallback((next: boolean) => {
    setAutopilotDescInstantReveal(false);
    setAutopilotDescExpanded(next);
  }, []);
  const hasDescriptionAnnotationDraft = useCommentDraftStore((s) => {
    const draft = s.drafts[`new:${id}`];
    if (!draft) return false;
    if (draft.pendingAnnotation?.annotation.sourceCommentId === descriptionSourceId) {
      return true;
    }
    return (draft.annotations ?? []).some(
      (annotation) => annotation.sourceCommentId === descriptionSourceId,
    );
  });
  useEffect(() => {
    if (hasDescriptionAnnotationDraft && issue?.autopilot_origin) {
      setAutopilotDescExpanded(true);
    }
  }, [hasDescriptionAnnotationDraft, issue?.autopilot_origin]);

  const descriptionAnnotations = useCommentAnnotations({
    issueId: id,
    draftKey: `new:${id}`,
    sources: [{ id: descriptionSourceId, name: "Description", revision: issue?.revision }],
    enabled: !!user && !!issue,
    editable: !guest,
    onRevealCollapsed: (sourceId) => {
      if (sourceId === descriptionSourceId) {
        revealAutopilotDescription();
      }
    },
  });
  const canAnnotateDescription = !!user;
  const descriptionSelectionAction = useMemo(() => canAnnotateDescription ? {
    label: t(($) => $.reply.annotations.add_comment),
    onSelect: descriptionAnnotations.addSelection,
  } : undefined, [canAnnotateDescription, t, descriptionAnnotations.addSelection]);
  const openCommentSubIssue = useCallback((commentId: string, prompt?: string) => {
    if (!issue) return;
    openModal("create-issue", {
      ...subIssueCreateDefaults(issue),
      anchor_comment_id: commentId,
      ...(prompt ? { initial_description: prompt } : {}),
    });
  }, [issue, openModal]);

  // Record recent visit
  const recordVisit = useRecentIssuesStore((s) => s.recordVisit);
  const recordRecentContext = useRecentContextStore((s) => s.recordVisit);
  useEffect(() => {
    if (issue) {
      recordVisit(wsId, issue.id);
      recordRecentContext(wsId, {
        type: "issue",
        id: issue.id,
        label: issue.identifier,
        subtitle: issue.title,
        status: issue.status,
      });
    }
  }, [issue?.id, wsId]); // eslint-disable-line react-hooks/exhaustive-deps

  const deletedFallbackPath = onDelete ? undefined : paths.issues();
  useRegisterCommandBarContext(
    useMemo(
      () =>
        issue ? { kind: "issue", issue, onDeletedFallbackPath: deletedFallbackPath } : null,
      [issue, deletedFallbackPath],
    ),
  );

  // Fire `onDelete` once when the issue transitions from loaded to missing.
  // Delete goes through a shell-level modal, so the caller (e.g. inbox) can't
  // be notified directly — instead, the detail page observes its own cache
  // clearing and runs the callback. We navigate via `onDeletedFallbackPath` on
  // the actions menu when no callback is supplied (standalone routes).
  const hadIssueRef = useRef(false);
  const firedDeleteCallbackRef = useRef(false);
  useEffect(() => {
    if (issue) {
      hadIssueRef.current = true;
      firedDeleteCallbackRef.current = false;
      return;
    }
    if (
      hadIssueRef.current &&
      !issueLoading &&
      !firedDeleteCallbackRef.current &&
      onDelete
    ) {
      firedDeleteCallbackRef.current = true;
      onDelete();
    }
  }, [issue, issueLoading, onDelete]);

  // Custom hooks — encapsulate timeline, reactions, subscribers
  const {
    timeline, loading: timelineLoading, dataUpdatedAt: timelineUpdatedAt,
    error: timelineError, refetch: refetchTimeline, fetching: timelineFetching,
    submitComment, submitReply,
    retryPendingComment, editPendingComment, discardPendingComment,
    editComment, deleteComment, toggleResolveComment, togglePinComment, toggleReaction: handleToggleReaction,
  } = useIssueTimeline(id, user?.id, activeDeliverableJump?.commentId);
  const handleSubmitComment = useCallback<typeof submitComment>(
    (...args) => {
      preserveVisibleContextBeforeSend("comment");
      return submitComment(...args);
    },
    [preserveVisibleContextBeforeSend, submitComment],
  );
  const handleSubmitReply = useCallback<typeof submitReply>(
    (...args) => {
      preserveVisibleContextBeforeSend("reply");
      return submitReply(...args);
    },
    [preserveVisibleContextBeforeSend, submitReply],
  );

  const { data: fetchedTasks, isLoading: commentTasksLoading } = useQuery({ ...issueTasksOptions(id), enabled: !guest });
  // Keep open issue views (full page, inbox detail, docked side preview)
  // advancing when the realtime socket is unavailable; zero cost while connected.
  useIssueRealtimeFallbackPolling(wsId, id, !guest && !!issue);
  // A disabled observer can still return earlier member data from Query.
  const commentTasks = guest ? undefined : fetchedTasks;
  const handoffRound = useMemo(() => latestSquadHandoffRound(timeline), [timeline]);
  // Web needs the controls while the timeline loads. Desktop already has
  // them, so a pending request shouldn't expose the top before a deep jump.
  useEffect(() => {
    if (!desktopPage && (timelineLoading || commentTasksLoading)) releaseLandingChrome();
  }, [desktopPage, timelineLoading, commentTasksLoading, releaseLandingChrome]);
  const enteringRunIds = useNewRunIds(id, commentTasks);
  const previousIndex = useRef<IssueTimelineIndex | null>(null);
  const { normalizedTimeline, commentRuns, earlierLogs, displayTimeline, timelineView } = useMemo(() => {
    const index = issueTimelineIndex(timeline, commentTasks, previousIndex.current);
    previousIndex.current = index;
    return index;
  }, [timeline, commentTasks]);
  // Scope entering run IDs per thread and reuse unchanged Sets so a new run in
  // one thread never busts React.memo on sibling CommentCards.
  const prevThreadEnteringRef = useRef(new Map<string, ReadonlySet<string>>());
  const enteringRunIdsByThread = useMemo(() => {
    const next = new Map<string, ReadonlySet<string>>();
    if (enteringRunIds.size > 0) {
      const prev = prevThreadEnteringRef.current;
      for (const [rootId, runs] of commentRuns) {
        const matched = runs.filter((run) => enteringRunIds.has(run.task.id)).map((run) => run.task.id);
        if (matched.length === 0) continue;
        const prior = prev.get(rootId);
        if (prior && prior.size === matched.length && matched.every((taskId) => prior.has(taskId))) {
          next.set(rootId, prior);
        } else {
          next.set(rootId, new Set(matched));
        }
      }
    }
    prevThreadEnteringRef.current = next;
    return next;
  }, [commentRuns, enteringRunIds]);

  // Resolve / unresolve must always clear the per-session expand entry so
  // re-resolving an already-expanded thread folds it back to the bar (the
  // expand Set is keyed only on commentId, not on resolution state). Without
  // this wrapper, an expand → unresolve → resolve sequence keeps the thread
  // visually expanded after the second resolve. Read displayTimeline via ref
  // so every timeline mutation does not mint a new callback and bust React.memo
  // on every mounted CommentCard.
  const displayTimelineRef = useRef(displayTimeline);
  displayTimelineRef.current = displayTimeline;
  // Resolving folds content around the clicked comment (earlier replies, or
  // the whole thread into a bar) and unresolving unfolds it; neither moves
  // scrollTop, so the comment would jump out of view. Record where it sat and
  // restore that once the new resolve state renders. The optimistic update
  // lands after an await, so this waits for the timeline rather than a frame.
  const pendingResolveAnchorRef = useRef<(CommentViewportAnchor & { resolved: boolean; at: number }) | null>(null);
  const handleResolveToggle = useCallback(
    (commentId: string, resolved: boolean) => {
      // Fold the thread back on any resolve change: clear the thread ROOT's
      // expand entry (expand state is keyed on root id, but a resolve target
      // can be a reply). Walk parent_id up to the root.
      const byId = new Map(displayTimelineRef.current.map((e) => [e.id, e]));
      let cur = byId.get(commentId);
      while (cur?.parent_id && byId.get(cur.parent_id)) cur = byId.get(cur.parent_id)!;
      const anchor = scrollContainerEl ? captureCommentViewportAnchor(scrollContainerEl, commentId) : null;
      pendingResolveAnchorRef.current = anchor ? { ...anchor, resolved, at: Date.now() } : null;
      clearResolvedExpand(cur?.id ?? commentId);
      toggleResolveComment(commentId, resolved);
    },
    [clearResolvedExpand, toggleResolveComment, scrollContainerEl],
  );
  // The page stays mounted when the Inbox switches issues; an anchor from
  // the previous issue must not carry over.
  useLayoutEffect(() => { pendingResolveAnchorRef.current = null; }, [id]);
  useLayoutEffect(() => {
    const pending = pendingResolveAnchorRef.current;
    if (!pending || !scrollContainerEl) return;
    // The optimistic update normally renders the new state within a frame or
    // two. If it never lands (the comment was deleted meanwhile, say), drop
    // the anchor rather than jump on some later, unrelated resolve change.
    if (Date.now() - pending.at > RESOLVE_ANCHOR_TTL_MS) { pendingResolveAnchorRef.current = null; return; }
    const entry = displayTimeline.find((e) => e.id === pending.commentId);
    if (!entry || !!entry.resolved_at !== pending.resolved) return;
    pendingResolveAnchorRef.current = null;
    restoreCommentViewportAnchor(scrollContainerEl, pending);
  }, [displayTimeline, scrollContainerEl]);
  const pinnedComments = useMemo(() => selectPinnedComments(normalizedTimeline), [normalizedTimeline]);
  const handlePinToggle = guest ? undefined : togglePinComment;

  const handoffsByComment = useMemo(
    () => indexSquadHandoffs(normalizedTimeline),
    [normalizedTimeline],
  );
  // Share draft-annotation exemptions across top-level folding, in-thread
  // folding, header count, minimap, and CommentCard so every surface uses one
  // canonical grouping. Subscribe to the sorted key string so typing in the
  // composer never busts `CommentCard` memoization.
  const handoffExemptKey = useCommentDraftStore((s) => {
    const ids: string[] = [];
    const replyPrefix = `reply:${id}:`;
    const rootKey = `comment:${id}`;
    for (const [key, draft] of Object.entries(s.drafts)) {
      if (key !== rootKey && !key.startsWith(replyPrefix)) continue;
      if (!draft?.annotations?.length) continue;
      for (const a of draft.annotations) ids.push(a.sourceCommentId);
    }
    return ids.length === 0 ? "" : ids.sort().join("\0");
  });
  const handoffExemptIds = useMemo(
    () => (handoffExemptKey ? new Set(handoffExemptKey.split("\0")) : EMPTY_EXEMPT_IDS),
    [handoffExemptKey],
  );

  // Canonical unfolded top-level rows (before top-level handoff grouping), used
  // for stable counts, target resolution on jumps/deep-links, and single-source
  // handoff indexing.
  const ungroupedItems = useMemo<TimelineItem[]>(
    () => flattenGroups(timelineView.groups, expandedResolved),
    [timelineView.groups, expandedResolved],
  );

  // Flat array of all timeline items before applying the header filter.
  const allItems = useMemo<TimelineItem[]>(
    () =>
      flattenGroups(timelineView.groups, expandedResolved, {
        autoFoldAgentHandoffs,
        expandedHandoffs,
        handoffsByComment,
        threadReplies: timelineView.threadReplies,
        commentRuns,
        tasks: commentTasks,
        exemptIds: handoffExemptIds,
      }),
    [
      timelineView.groups,
      timelineView.threadReplies,
      expandedResolved,
      autoFoldAgentHandoffs,
      expandedHandoffs,
      handoffsByComment,
      commentRuns,
      commentTasks,
      handoffExemptIds,
    ],
  );

  // Index every foldable intermediate agent-handoff comment across both
  // top-level standalone handoffs and in-thread replies. Uses the exact same
  // `resolveHandoffDisplayUnits` sub-runs as rendered UI so `foldedNowCount`
  // ALWAYS equals the exact number of hidden comments, while
  // `groupIdsByCommentId` covers resolved threads too so jumping from Activity
  // into a resolved thread expands both the resolution bar and the handoff bar.
  const handoffFoldIndex = useMemo(() => {
    const allFoldableIds: string[] = [];
    const groupIdsByCommentId = new Map<string, string[]>();
    const foldedByThread = new Map<string, Set<string>>();
    let foldedNowCount = 0;
    if (!autoFoldAgentHandoffs) {
      return { allFoldableIds, groupIdsByCommentId, foldedByThread, foldedNowCount };
    }

    // 1. Top-level standalone handoff threads.
    const topPartitioned = partitionTopLevelHandoffs(
      ungroupedItems,
      (item) => describeTopLevelTimelineItem(item, timelineView.threadReplies, commentRuns),
      {
        enabled: true,
        handoffsByComment,
        tasks: commentTasks,
        exemptIds: handoffExemptIds,
      },
    );
    for (const unit of topPartitioned) {
      if (unit.kind !== "handoff-fold") continue;
      for (const cid of unit.commentIds) {
        allFoldableIds.push(cid);
        groupIdsByCommentId.set(cid, unit.commentIds);
      }
    }
    const topResolved = resolveHandoffDisplayUnits(topPartitioned, expandedHandoffs, handoffsByComment);
    for (const unit of topResolved) {
      if (unit.kind === "handoff-folded") {
        foldedNowCount += unit.commentIds.length;
      }
    }

    // 2. In-thread handoff replies.
    for (const item of ungroupedItems) {
      if (item.kind !== "comment" && item.kind !== "run" && item.kind !== "resolved-bar") continue;
      const root = item.entry;
      if (!root) continue;
      const replies = timelineView.threadReplies.get(root.id) ?? EMPTY_REPLIES;
      if (replies.length === 0) continue;
      const resolution = deriveThreadResolution(root, replies);
      const isResolvedHidden =
        (resolution.kind === "reply" && !expandedResolved.has(root.id)) ||
        (resolution.kind === "root" && !expandedResolved.has(root.id));

      const runs = commentRuns.get(root.id) ?? EMPTY_COMMENT_RUNS;
      const rows = orderVisibleThreadRows(root, replies, runs, null);
      const units = partitionThreadHandoffRows(
        rows,
        (row) => ("run" in row ? { entry: row.reply, task: row.run.task } : { entry: row }),
        {
          enabled: true,
          handoffsByComment,
          tasks: commentTasks,
          exemptIds: handoffExemptIds,
        },
      );
      for (const unit of units) {
        if (unit.kind !== "handoff-fold") continue;
        for (const cid of unit.commentIds) {
          groupIdsByCommentId.set(cid, unit.commentIds);
          if (!isResolvedHidden) {
            allFoldableIds.push(cid);
          }
        }
      }
      if (isResolvedHidden) continue;
      const resolvedUnits = resolveHandoffDisplayUnits(units, expandedHandoffs, handoffsByComment);
      for (const unit of resolvedUnits) {
        if (unit.kind !== "handoff-folded") continue;
        foldedNowCount += unit.commentIds.length;
        let set = foldedByThread.get(root.id);
        if (!set) {
          set = new Set();
          foldedByThread.set(root.id, set);
        }
        for (const cid of unit.commentIds) set.add(cid);
      }
    }

    return { allFoldableIds, groupIdsByCommentId, foldedByThread, foldedNowCount };
  }, [
    autoFoldAgentHandoffs,
    ungroupedItems,
    timelineView.threadReplies,
    expandedResolved,
    commentRuns,
    commentTasks,
    handoffsByComment,
    handoffExemptIds,
    expandedHandoffs,
  ]);

  const expandHandoffGroupFor = useCallback(
    (commentId: string | undefined): boolean => {
      if (!commentId) return false;
      const groupIds = handoffFoldIndex.groupIdsByCommentId.get(commentId);
      if (!groupIds || groupIds.every((cid) => expandedHandoffs.has(cid))) return false;
      setHandoffsExpanded(id, groupIds, true);
      return true;
    },
    [id, handoffFoldIndex.groupIdsByCommentId, expandedHandoffs, setHandoffsExpanded],
  );
  const activityCommentEntries = useMemo(
    () =>
      displayTimeline.filter(
        (entry) => entry.type === "comment" && !isDeletedComment(entry) && entry.comment_type !== "system",
      ),
    [displayTimeline],
  );
  const { discussionCount, processEventCount } = useMemo(() => {
    let discussion = 0;
    let processEvents = 0;
    for (const item of ungroupedItems) {
      if (item.kind === "activity-group") processEvents += item.events.length;
      else discussion += 1;
    }
    return { discussionCount: discussion, processEventCount: processEvents };
  }, [ungroupedItems]);
  const showTimelineFilter = discussionCount > 0 && processEventCount > 0;
  const effectiveTimelineFilter: TimelineFilter =
    !showTimelineFilter ? "all" : timelineFilter;
  const activityTabCount = processEventCount + activityCommentEntries.length;
  const items = useMemo<TimelineItem[]>(() => {
    if (effectiveTimelineFilter === "all") return allItems;
    if (effectiveTimelineFilter === "comments") {
      return allItems.filter((item) => item.kind !== "activity-group");
    }
    // Give Virtuoso one item per compact row, so opening the full history
    // mounts only the viewport and its overscan, even on long-lived issues.
    const events: ProcessEvent[] = [];
    for (const item of allItems) {
      if (item.kind === "activity-group") events.push(...item.events);
    }
    return buildActivityOnlyStream(events, activityCommentEntries).map((row) => ({
      kind: "activity-stream" as const, id: row.id, row,
    }));
  }, [allItems, effectiveTimelineFilter, activityCommentEntries]);

  // A quiet run can live in an All group, a single Activity row or a shared
  // quiet stretch. From Comments, jumps switch to All before scrolling.
  const processRowByTask = useMemo(() => {
    const map = new Map<string, string>();
    for (const item of effectiveTimelineFilter === "activity" ? items : allItems) {
      if (item.kind === "activity-group") {
        for (const event of item.events) {
          if (event.kind === "quiet-run") map.set(event.run.task.id, item.id);
        }
      } else if (item.kind === "activity-stream") {
        const { row } = item;
        if (row.kind === "quiet-stretch") {
          for (const run of row.runs) map.set(run.task.id, item.id);
        } else if (row.kind === "event" && row.event.kind === "quiet-run") {
          map.set(row.event.run.task.id, item.id);
        }
      }
    }
    return map;
  }, [allItems, effectiveTimelineFilter, items]);

  // In-page find (Cmd/Ctrl+F). The timeline stays virtualized while the bar is
  // open: comments are counted from their Markdown, and stepping to one that
  // is not mounted lands on it the way a deep link does (MUL-9538). Rendering
  // the whole history to search its DOM blocked the page for seconds.
  const virtuosoRef = useRef<VirtuosoHandle>(null);
  const virtualTimelineRef = useRef<HTMLDivElement>(null);
  const collapsedThreadIds = useCommentCollapseStore((s) => s.collapsedByIssue[id] ?? EMPTY_COLLAPSED_IDS);
  const findUnits = useMemo(() => {
    let built: TimelineFindUnit[] | null = null;
    const folds = {
      expandedResolved,
      collapsed: new Set(collapsedThreadIds),
      expandedHandoffs,
      autoFoldAgentHandoffs,
      handoffsByComment,
      handoffTasks: commentTasks,
      handoffExemptIds,
      includeFoldedHandoffs: true,
    };
    return () => (built ??= buildTimelineFindUnits(items, timelineView.threadReplies, commentRuns, folds));
  }, [items, timelineView.threadReplies, commentRuns, expandedResolved, collapsedThreadIds, expandedHandoffs, autoFoldAgentHandoffs, handoffsByComment, commentTasks, handoffExemptIds]);
  const [findReveal, setFindReveal] = useState<{ unit: TimelineFindUnit; done: () => void } | null>(null);
  const revealFindUnit = useCallback((unit: TimelineFindUnit, done: () => void) => {
    expandHandoffGroupFor(unit.anchorId);
    const request = { unit, done };
    setFindReveal(request);
    return () => setFindReveal((current) => (current === request ? null : current));
  }, [expandHandoffGroupFor]);
  const revealCollapsedCommentBody = useCallback((commentId: string) => {
    if (commentId === descriptionSourceId) {
      revealAutopilotDescription();
      return;
    }
    useCommentBodyFoldStore.getState().expand(commentId, { instant: true });
  }, [descriptionSourceId, revealAutopilotDescription]);
  const find = useInPageFind({
    container: scrollContainerEl,
    contentKey: items.length,
    enabled: !!issue,
    onRevealCollapsed: revealCollapsedCommentBody,
    virtual: {
      root: () => virtualTimelineRef.current,
      units: findUnits,
      reveal: revealFindUnit,
    },
  });
  // Close the bar (and drop highlights) when navigating to another issue —
  // the web route reuses this component instead of remounting.
  const closeFind = find.closeFind;
  useEffect(() => {
    closeFind();
  }, [id, closeFind]);

  // ID of the trailing process block — ONLY when nothing (comment or active/
  // failed run) follows it.
  const lastActivityGroupId = useMemo(
    () => trailingProcessGroupId(timelineView.groups),
    [timelineView.groups],
  );
  lastActivityGroupIdRef.current = lastActivityGroupId;

  // Latest visible comment across the issue — exempt from auto-folding so
  // opening an issue always shows the newest reply without an extra click.
  const latestCommentId = useMemo(() => {
    let latest: TimelineEntry | null = null;
    for (const e of displayTimeline) {
      if (e.type !== "comment" || isDeletedComment(e)) continue;
      if (!latest || compareTimelineTimestamps(e.created_at, latest.created_at) >= 0) {
        latest = e;
      }
    }
    return latest?.id ?? null;
  }, [displayTimeline]);
  latestCommentIdRef.current = latestCommentId;

  // Map of reply-comment id → root-comment id, so a deep-link to a reply
  // (which lives inside a CommentCard, not in the flat items array) can fall
  // back to scrolling the root thread into view. Without this, an inbox
  // notification on a reply would land at items[-1] and short-circuit.
  const replyToRoot = useMemo(() => {
    const map = new Map<string, string>();
    for (const [rootId, replies] of timelineView.threadReplies) {
      for (const reply of replies) {
        map.set(reply.id, rootId);
      }
    }
    return map;
  }, [timelineView.threadReplies]);

  // Timeline row holding a deep-linked quiet run, if any. Expansion and filter
  // reset happen inside the one-shot deep-link landing effect below so manual
  // filter toggles are never overwritten after the deep link has landed.
  const highlightProcessRowId = highlightCommentId ? processRowByTask.get(highlightCommentId) : undefined;

  // The anchor a deep-link target renders under. A failed run's notification
  // names its task, but a run that left a reply (its failure notice included)
  // renders under the reply's id, in a thread slot and at the top level alike.
  const highlightTargetId = useMemo(() => {
    if (!highlightCommentId) return undefined;
    const topLevel = ungroupedItems.find((it) => it.kind === "run" && it.run.task.id === highlightCommentId);
    if (topLevel) return topLevel.id;
    for (const runs of commentRuns.values()) {
      const run = runs.find((candidate) => candidate.task.id === highlightCommentId);
      if (!run) continue;
      const reply = run.hasReply && run.commentId
        ? displayTimeline.find((entry) => entry.id === run.commentId)
        : undefined;
      return reply && !isDeletedComment(reply) ? reply.id : run.task.id;
    }
    return highlightCommentId;
  }, [highlightCommentId, ungroupedItems, commentRuns, displayTimeline]);

  // Thread root of a deep-link target. A run sits in a slot inside the thread
  // it answers, so it unfolds and scrolls with that thread exactly like a
  // reply does.
  const highlightRootId = useMemo(() => {
    if (!highlightTargetId) return undefined;
    const replyRoot = replyToRoot.get(highlightTargetId);
    if (replyRoot) return replyRoot;
    for (const [rootId, runs] of commentRuns) {
      if (runs.some((run) => run.task.id === highlightCommentId)) return rootId;
    }
    return undefined;
  }, [highlightTargetId, highlightCommentId, replyToRoot, commentRuns]);

  // Deep-link target index in the flat items array. For root comments this is
  // a direct findIndex hit; for replies and threaded runs we look up the
  // enclosing root; for quiet runs we look up the enclosing process group.
  const targetIdx = useMemo(() => {
    if (!highlightTargetId) return -1;
    const direct = items.findIndex((it) => it.id === highlightTargetId);
    if (direct >= 0) return direct;
    const foldedTop = items.findIndex(
      (it) => it.kind === "handoff-fold-bar" && it.commentIds.includes(highlightTargetId),
    );
    if (foldedTop >= 0) return foldedTop;
    if (highlightProcessRowId) return items.findIndex((it) => it.id === highlightProcessRowId);
    if (!highlightRootId) return -1;
    return items.findIndex((it) => it.id === highlightRootId);
  }, [items, highlightTargetId, highlightProcessRowId, highlightRootId]);

  // One entry per comment thread (folded resolved bars included), activity
  // groups skipped. Derived from the same flat `items` array Virtuoso renders
  // so the right-edge outline always matches the page order.
  //
  // The resolved flag comes from `deriveThreadResolution`, not from the
  // `resolved-bar` kind: that kind only covers root resolutions that are
  // currently folded, so it would miss reply resolutions and would flip off
  // as soon as the user expanded a resolved thread.
  const minimapThreads = useMemo<ThreadMinimapThread[]>(
    () => landingChromeHeld || isMobile || isPeek ? [] :
      items.flatMap<ThreadMinimapThread>((it) => {
        if (it.kind === "activity-group" || it.kind === "activity-stream" || it.kind === "handoff-collapse-bar") return [];
        if (it.kind === "handoff-fold-bar") {
          const firstEntry = it.entries[0];
          if (!firstEntry) return [];
          return [
            {
              id: it.id,
              entry: firstEntry,
              resolved: false,
              participants: collectThreadParticipants(firstEntry, it.entries.slice(1)),
              replies: [],
              resolutionReplyId: null,
              topLevelHandoffFold: {
                commentIds: it.commentIds,
                count: it.summary.count,
              },
            },
          ];
        }
        if (!it.entry) return [];
        const replies = timelineView.threadReplies.get(it.id) ?? EMPTY_REPLIES;
        const resolution = deriveThreadResolution(it.entry, replies);
        return [
          {
            id: it.id,
            entry: it.entry,
            resolved: resolution.kind !== "none",
            participants: collectThreadParticipants(it.entry, replies),
            // Tombstones render no row, so they get no tick either.
            replies: replies.filter((reply) => !isDeletedComment(reply)),
            resolutionReplyId: resolution.kind === "reply" ? resolution.resolutionId : null,
            foldedHandoffIds: handoffFoldIndex.foldedByThread.get(it.id),
          },
        ];
      }),
    [items, timelineView.threadReplies, handoffFoldIndex.foldedByThread, landingChromeHeld, isMobile, isPeek],
  );

  // Compact rows and discussion cards have different heights at the same
  // index. Do not reuse measurements when entering or leaving Activity.
  const timelineKey = `${wsId}:${id}:${effectiveTimelineFilter === "activity" ? "activity" : "discussion"}`;
  const [measuredTimelineId, setMeasuredTimelineId] = useState<string | null>(null);
  const handleTimelineHeightChange = useCallback((height: number) => {
    if (height > 0) setMeasuredTimelineId(timelineKey);
  }, [timelineKey]);
  // Row heights estimated from content, so Virtuoso's first layout of a long
  // history is roughly right: a deep link then lands on its target by mounting
  // only the rows around it (see estimateTimelineItemHeights). Virtuoso reads
  // estimates only until it has measured a row, so they stop being computed
  // once the list has a height.
  const timelineMeasured = measuredTimelineId === timelineKey;
  const timelineHeightEstimates = useMemo(() => {
    if (timelineMeasured || scrollContainerWidth <= 0) return undefined;
    const processGroups = new Map<string, readonly ProcessEvent[]>();
    for (const item of items) if (item.kind === "activity-group") processGroups.set(item.id, item.events);
    return estimateTimelineItemHeights(
      items,
      timelineView.threadReplies,
      commentRuns,
      {
        expandedResolved,
        collapsed: new Set(collapsedThreadIds),
        expandedHandoffs,
        autoFoldAgentHandoffs,
        handoffsByComment,
        handoffTasks: commentTasks,
        handoffExemptIds,
      },
      {
        charsPerLine: timelineCharsPerLine(scrollContainerWidth),
        activityLines: (itemId) => {
          const events = processGroups.get(itemId);
          if (!events) return 0;
          const display = resolveProcessGroupDisplay({
            events,
            isTrailing: itemId === lastActivityGroupId,
            preserveExpanded: preservedTrailingActivityIds.has(itemId),
            manuallyExpanded: expandedActivityIds.has(itemId),
            manuallyCollapsed: collapsedActivityIds.has(itemId),
            showOlder: showOlderActivityIds.has(itemId),
          });
          return display.visibleEvents.length;
        },
      },
    );
  }, [timelineMeasured, scrollContainerWidth, items, timelineView.threadReplies, commentRuns, expandedResolved,
    collapsedThreadIds, expandedHandoffs, autoFoldAgentHandoffs, handoffsByComment, commentTasks, handoffExemptIds,
    expandedActivityIds, collapsedActivityIds, showOlderActivityIds, lastActivityGroupId, preservedTrailingActivityIds]);
  // Whether Virtuoso can place a row by index. Without estimates it needs one
  // measured row first: the timeline is scrolled into view to get it. With
  // estimates it already can, and that detour would mount the top of the
  // history before a deep link jumps away from it.
  const timelineSized = timelineMeasured || timelineHeightEstimates !== undefined;
  // Whether Virtuoso's rendered rows (overscan included) stop short of the
  // last one; rows past them are only estimated. Settled from Virtuoso's own
  // range report, not `items.length`: a comment appended at the bottom is
  // unrendered for a frame, and that frame must not read as "away".
  const timelineItemCountRef = useRef(items.length);
  timelineItemCountRef.current = items.length;
  const [timelineTail, setTimelineTail] = useState({ issueId: id, pending: false });
  const [timelineRangeState, setTimelineRangeState] = useState<{
    issueId: string;
    startIndex: number;
    endIndex: number;
  } | null>(null);
  const handleTimelineRangeChanged = useCallback((range: ListRange) => {
    const pending = range.endIndex < timelineItemCountRef.current - 1;
    setTimelineTail((prev) => (prev.issueId === id && prev.pending === pending ? prev : { issueId: id, pending }));
    setTimelineRangeState((prev) =>
      prev && prev.issueId === id && prev.startIndex === range.startIndex && prev.endIndex === range.endIndex
        ? prev
        : { issueId: id, startIndex: range.startIndex, endIndex: range.endIndex },
    );
  }, [id]);
  const timelineTailPending = timelineTail.issueId === id && timelineTail.pending;
  const timelineVisibleRange = timelineRangeState && timelineRangeState.issueId === id
    ? { startIndex: timelineRangeState.startIndex, endIndex: timelineRangeState.endIndex }
    : null;
  const openQuestions = useMemo(() => normalizedTimeline.filter(isOpenQuestion), [normalizedTimeline]);
  const openQuestionTargetRowIndex = useMemo(() => {
    const first = openQuestions[0];
    if (!first) return -1;
    const rootId = replyToRoot.get(first.id) ?? first.id;
    return items.findIndex((item) => item.id === rootId);
  }, [openQuestions, replyToRoot, items]);
  const offscreenOpenQuestion = useOffscreenOpenQuestion({
    issueId: id,
    openQuestions,
    scrollContainerEl,
    occludingBottomEl: stickyComposer ? composerEl : null,
    targetRowIndex: openQuestionTargetRowIndex,
    visibleRange: timelineVisibleRange,
    timelineItemCount: items.length,
    enabled: !guest && !timelineLoading,
  });
  // Mobile shows it only near the top of the page, where it covers the text
  // column the least; desktop shows it whenever the latest entry is more than
  // a screen away.
  const jumpToLatest = useJumpToLatest(scrollContainerEl, {
    nearTopOnly: isMobile,
    tailPending: timelineTailPending,
  });
  // Keyed to `away`, not `visible`: mobile hides the button past the top of
  // the page, but the reader has not reached the new comments there.
  const newComments = useNewCommentsWhileAway(normalizedTimeline, {
    ready: !timelineLoading,
    away: jumpToLatest.away,
    userId: user?.id,
    resetKey: id,
  });
  const timelineReady = !issueLoading && !timelineLoading && !commentTasksLoading;
  // A target the loaded timeline lacks (its comment was deleted) has nothing
  // to land on, so the issue opens where the reader left off instead of at
  // the top. If it arrives later, the landing still runs.
  const highlightMissing = timelineReady && targetIdx < 0;
  const pendingHighlight = !!highlightCommentId && !highlightConsumed && !highlightMissing;
  const { pending: readingAnchor, complete: completeAnchorRestore } = useIssueTimelineAnchor({
    containerKey: scrollContainerKey,
    container: scrollContainerEl,
    ready: timelineReady,
    skipRestore: isPeek || pendingHighlight,
  });
  // On a plain tab open release after the first paint. Saved anchors
  // instead wait for the virtual row, just like a fresh notification.
  const holdingWithoutTarget = (landingChromeHeld || landingOverscanStep !== null)
    && !landingSettled && !pendingHighlight && !readingAnchor;
  useEffect(() => {
    if (!holdingWithoutTarget) return;
    let timer: number | undefined;
    const frame = requestAnimationFrame(() => {
      timer = window.setTimeout(() => {
        setLandingAligned(true);
        releaseLandingChrome();
        releaseLandingOverscan();
      }, 0);
    });
    return () => {
      cancelAnimationFrame(frame);
      window.clearTimeout(timer);
    };
  }, [holdingWithoutTarget, releaseLandingChrome, releaseLandingOverscan]);
  // Capture the initial target. Consuming a highlight updates the memento
  // synchronously, while its virtual row may still be settling.
  const [landsOnComment] = useState(() => landingAtMount || !!readingAnchor);
  // Keep the resolved target after the highlight or reading anchor is consumed.
  const landedCommentIdRef = useRef<string | undefined>(undefined);
  const opensOnComment = desktopPage && landsOnComment;
  const hideUnalignedLanding = (landingAtMount || opensOnComment) && !landingAligned && landingChromeHeld;
  // Virtuoso can spend a frame with no rows. If the timeline fits above
  // the composer, show the column immediately. The normal landing still
  // runs and corrects any late measurements (images, expanded replies).
  useLayoutEffect(() => {
    if (!desktopPage || !hideUnalignedLanding || !timelineReady || !scrollContainerEl) return;
    const list = virtualTimelineRef.current;
    const composer = composerRef.current;
    if (!list || !composer || !scrollContainerEl.clientHeight) return;
    if (scrollContainerEl.scrollHeight > scrollContainerEl.clientHeight) return;
    if (!timelineMeasured) {
      if (!timelineHeightEstimates) return;
      const space = composer.getBoundingClientRect().top - list.getBoundingClientRect().top;
      if (timelineHeightEstimates.reduce((sum, height) => sum + height, 0) > space) return;
    }
    setLandingAligned(true);
  }, [desktopPage, hideUnalignedLanding, timelineReady, scrollContainerEl, timelineMeasured, timelineHeightEstimates]);
  const deferredChildrenRef = useRef<HTMLDivElement>(null);
  // An Inbox target can be the only comment on a short page. The anchor
  // alone says nothing about which controls the reader will see. If any
  // deferred rows intersect the aligned viewport, commit them before paint.
  useLayoutEffect(() => {
    const rows = deferredChildrenRef.current;
    if (!landingAligned || !rows || !scrollContainerEl) return;
    const viewport = scrollContainerEl.getBoundingClientRect();
    const box = rows.getBoundingClientRect();
    if (box.bottom > viewport.top && box.top < viewport.bottom) releaseLandingChrome();
  }, [landingAligned, scrollContainerEl, releaseLandingChrome]);
  // When a deep-link landing or semantic reading anchor owns scroll, disable
  // pixel scroll restoration so its settle-window hold cannot yank the scroll
  // container back to a stale pixel offset while virtualized rows measure.
  const ownsTimelineScroll = isPeek || landingAtMount || pendingHighlight || !!readingAnchor;
  const restoreScrollRef = useRestoredScrollRef(scrollContainerKey, {
    disabled: ownsTimelineScroll,
  });
  const attachScrollContainer = useCallback(
    (el: HTMLDivElement | null) => {
      // The peek has no sidebar, so it must not claim the toggle shortcut.
      rightSidebarShortcutTargetRef.current = isPeek ? null : el;
      setScrollContainerEl(el);
      setScrollContainerWidth(el?.clientWidth ?? 0);
      restoreScrollRef(el);
    },
    [isPeek, restoreScrollRef],
  );
  useEffect(() => {
    const container = scrollContainerEl;
    if (!readingAnchor || !container || issueLoading || timelineLoading || commentTasksLoading) return;
    let rootId = replyToRoot.get(readingAnchor.commentId) ?? readingAnchor.commentId;
    for (const [threadId, runs] of commentRuns) {
      if (runs.some((run) => run.task.id === readingAnchor.commentId)) { rootId = threadId; break; }
    }
    const index = items.findIndex((item) => item.id === rootId);
    if (index < 0) { completeAnchorRestore(); return; }
    if (!timelineSized) {
      const list = virtualTimelineRef.current;
      return list ? revealTimelineList(container, list, completeAnchorRestore) : undefined;
    }
    const landingId = commentLandingTarget(readingAnchor.commentId, rootId, timelineView.threadReplies.get(rootId) ?? EMPTY_REPLIES);
    return scrollToTimelineComment({
      container, virtualizer: virtuosoRef.current, index,
      commentId: landingId,
      offset: readingAnchor.offset,
      onMounted: () => {
        landedCommentIdRef.current = landingId;
        setLandingAligned(true);
        requestAnimationFrame(() => window.setTimeout(releaseLandingChrome, 0));
      },
      onUserCancel: () => { landedCommentIdRef.current = undefined; },
      onComplete: completeAnchorRestore,
    });
  }, [readingAnchor, scrollContainerEl, issueLoading, timelineLoading, commentTasksLoading, replyToRoot, commentRuns, items, timelineSized, timelineView.threadReplies, completeAnchorRestore, releaseLandingChrome]);
  // Once landed, the overscan grows back; the rows it mounts above the target
  // must not push it away. A layout effect, so the hold is in place before the
  // first step, which waits for an idle period.
  useLayoutEffect(() => {
    const timeline = virtualTimelineRef.current;
    if (!landsOnComment || !landingSettled || !scrollContainerEl || !timeline) return;
    return holdTimelinePosition(scrollContainerEl, timeline, landedCommentIdRef.current);
  }, [landsOnComment, landingSettled, scrollContainerEl]);
  // Reveal a freshly posted comment or reply only if it sits outside the
  // unobstructed viewport, using a single measured scroll instead of forcing
  // visible threads down to the composer or running a blind 100ms second jump.
  const scrollContainerElRef = useRef<HTMLDivElement | null>(null);
  scrollContainerElRef.current = scrollContainerEl;
  const activeRevealRef = useRef<{ request: typeof pendingReveal; stop: () => void } | null>(null);
  const itemsRef = useRef(items);
  itemsRef.current = items;
  const replyToRootRef = useRef(replyToRoot);
  replyToRootRef.current = replyToRoot;

  useEffect(() => () => {
    activeRevealRef.current?.stop();
    activeRevealRef.current = null;
  }, [id]);

  useLayoutEffect(() => {
    if (!pendingReveal || pendingReveal.issueId !== id) return;
    if (activeRevealRef.current?.request === pendingReveal) return;
    const container = scrollContainerElRef.current;
    if (!container) return;

    const resolvedRootId =
      resolvedServerCommentId(pendingReveal.rootId) ??
      replyToRootRef.current.get(pendingReveal.targetId) ??
      pendingReveal.rootId;
    const index = itemsRef.current.findIndex(
      (item) => item.id === pendingReveal.rootId || item.id === resolvedRootId,
    );
    if (index < 0) return;

    activeRevealRef.current?.stop();
    const request = pendingReveal;
    const findByCommentId = (commentId: string): HTMLElement | null => {
      const serverId = resolvedServerCommentId(commentId);
      const el =
        (serverId ? container.querySelector<HTMLElement>(`[id="comment-${serverId}"]`) : null) ??
        container.querySelector<HTMLElement>(`[id="comment-${commentId}"]`);
      return el && container.contains(el) ? el : null;
    };
    let completed = false;
    const stop = revealPostedComment({
      container,
      virtualizer: virtuosoRef.current,
      index,
      kind: request.kind,
      findTarget: () => findByCommentId(request.targetId),
      findRootCard: () => findByCommentId(request.rootId),
      getStickyComposer: () => composerRef.current,
      onComplete: () => {
        completed = true;
        if (activeRevealRef.current?.request === request) {
          activeRevealRef.current = null;
        }
        setPendingReveal((prev) => (prev === request ? null : prev));
      },
    });
    if (!completed) {
      activeRevealRef.current = { request, stop };
    }
  }, [pendingReveal, id, items]);
  const jumpFlashTimerRef = useRef<number | null>(null);
  useEffect(
    () => () => {
      if (jumpFlashTimerRef.current !== null) window.clearTimeout(jumpFlashTimerRef.current);
    },
    [],
  );
  // Flash the landed comment the same way inbox deep-links do, so the eye has
  // an anchor after the instant jump. (Folded resolved bars don't take the
  // highlight prop — the scroll itself is the feedback there.)
  const flashJumpTarget = useCallback((commentId: string, duration = COMMENT_HIGHLIGHT_DURATION_MS) => {
    setHighlightedId(commentId);
    if (jumpFlashTimerRef.current !== null) window.clearTimeout(jumpFlashTimerRef.current);
    jumpFlashTimerRef.current = window.setTimeout(() => setHighlightedId(null), duration);
  }, []);
  // Deferred comment jump when switching off the Activity-only filter or
  // expanding a folded top-level handoff group so the jump runs once `items`
  // commits the ungrouped row.
  const [pendingCommentJumpId, setPendingCommentJumpId] = useState<string | null>(null);
  const jumpToThread = useCallback(
    (threadId: string) => {
      if (expandHandoffGroupFor(threadId)) {
        setPendingCommentJumpId(threadId);
        return;
      }
      // The target row may not be mounted, so scroll by index and let
      // Virtuoso mount it. Offset leaves a small top gap.
      const index = items.findIndex((it) => it.id === threadId);
      if (index < 0) return;
      virtuosoRef.current?.scrollToIndex({ index, align: "start", offset: -16 });
      flashJumpTarget(threadId);
    },
    [items, flashJumpTarget, expandHandoffGroupFor],
  );
  // Minimap / quote / activity jump to a reply. A reply's anchor exists only
  // while its thread is open and its handoff group is expanded, so first undo
  // whatever hides it — the reader's own collapse, a root/reply resolution, or
  // an agent handoff fold bar — then mount the thread and let the effect below
  // align the reply once its row lands.
  const [pendingReplyJump, setPendingReplyJump] = useState<{ replyId: string; rootId: string } | null>(null);
  const jumpToReply = useCallback(
    (replyId: string) => {
      const rootId = replyToRoot.get(replyId);
      if (!rootId) return;
      const rootItem = ungroupedItems.find((it) => it.id === rootId);
      const root = rootItem && "entry" in rootItem ? rootItem.entry : undefined;
      if (!root) return;
      const collapse = useCommentCollapseStore.getState();
      if (collapse.isCollapsed(id, rootId)) collapse.toggle(id, rootId);
      const expandedRootHandoff = expandHandoffGroupFor(rootId);
      expandHandoffGroupFor(replyId);
      if (!expandedResolved.has(rootId)) {
        const resolution = deriveThreadResolution(root, timelineView.threadReplies.get(rootId) ?? EMPTY_REPLIES);
        if (resolution.kind === "root" || (resolution.kind === "reply" && resolution.resolutionId !== replyId)) {
          toggleResolvedExpand(rootId, true);
        }
      }
      const index = items.findIndex((it) => it.id === rootId);
      if (expandedRootHandoff || index < 0) {
        setPendingCommentJumpId(replyId);
        return;
      }
      virtuosoRef.current?.scrollToIndex({ index, align: "start", offset: -16 });
      setPendingReplyJump({ replyId, rootId });
    },
    [id, items, ungroupedItems, replyToRoot, expandedResolved, timelineView.threadReplies, toggleResolvedExpand, expandHandoffGroupFor],
  );
  // Land the pending reply once its row is in the DOM. The expansion commits
  // on the next render and Virtuoso mounts the thread a frame or two later, so
  // wait by frame (~1s cap), then re-align until async layout (markdown, code
  // highlight, images) settles. Drive scrollTop directly — never native
  // scrollIntoView (#3929) — and clear any sticky thread bar pinned at the top
  // of the viewport so it cannot cover the reply's header.
  useEffect(() => {
    const container = scrollContainerEl;
    if (!pendingReplyJump || !container) return;
    const { replyId, rootId } = pendingReplyJump;
    let rafId = 0;
    let frames = 0;
    let last = -1;
    const align = () => {
      const el = document.getElementById(`comment-${replyId}`);
      if (!el) {
        if (++frames < 60) rafId = requestAnimationFrame(align);
        else setPendingReplyJump(null);
        return;
      }
      const stickyBar = document
        .getElementById(`comment-${rootId}`)
        ?.querySelector<HTMLElement>("[data-thread-sticky-bar]");
      const c = container.getBoundingClientRect();
      const e = el.getBoundingClientRect();
      const target = Math.max(
        0,
        container.scrollTop + (e.top - c.top) - 16 - (stickyBar?.offsetHeight ?? 0),
      );
      container.scrollTop = target;
      if (Math.abs(target - last) > 1 && ++frames < 90) {
        last = target;
        rafId = requestAnimationFrame(align);
        return;
      }
      flashJumpTarget(replyId);
      setPendingReplyJump(null);
    };
    rafId = requestAnimationFrame(align);
    return () => cancelAnimationFrame(rafId);
  }, [pendingReplyJump, scrollContainerEl, flashJumpTarget]);
  const jumpToMinimapTarget = useCallback(
    (commentId: string) =>
      replyToRoot.has(commentId) ? jumpToReply(commentId) : jumpToThread(commentId),
    [replyToRoot, jumpToReply, jumpToThread],
  );
  // Jump to a comment from a quote badge ("Replying to …"). If the target is
  // currently folded behind a handoff bar or unmounted in Virtuoso, expand all
  // obscuring layers and land via `jumpToMinimapTarget` instead of dropping the click.
  const jumpToComment = useCallback(
    (commentId: string) => {
      const expanded = expandHandoffGroupFor(commentId);
      const el = !expanded ? document.getElementById(`comment-${commentId}`) : null;
      const container = scrollContainerEl;
      if (!el || !container) {
        jumpToMinimapTarget(commentId);
        return;
      }
      const c = container.getBoundingClientRect();
      const e = el.getBoundingClientRect();
      container.scrollTop = Math.max(0, container.scrollTop + (e.top - c.top) - 16);
      flashJumpTarget(commentId);
    },
    [scrollContainerEl, flashJumpTarget, expandHandoffGroupFor, jumpToMinimapTarget],
  );
  useEffect(() => {
    if (!pendingCommentJumpId || effectiveTimelineFilter === "activity") return;
    const target = pendingCommentJumpId;
    setPendingCommentJumpId(null);
    jumpToMinimapTarget(target);
  }, [pendingCommentJumpId, effectiveTimelineFilter, jumpToMinimapTarget]);

  // Jump directly to an open AgentQuestionCard (MUL-11773). Unlike a plain
  // comment jump, a long proposal above the card can place the card itself
  // hundreds of pixels below `#comment-${id}`; expand any obscuring thread or
  // filter layers, then delegate to scrollToTimelineComment so Virtuoso's
  // post-mount row-height corrections stay pinned to the card rather than
  // snapping back to the top of the comment.
  const questionJumpTokenRef = useRef(0);
  const [pendingQuestionJump, setPendingQuestionJump] = useState<{
    commentId: string;
    rootId: string;
    token: number;
  } | null>(null);
  const jumpToOpenQuestion = useCallback(
    (commentId: string) => {
      const rootId = replyToRoot.get(commentId) ?? commentId;
      const isReply = rootId !== commentId;
      const collapse = useCommentCollapseStore.getState();
      if (collapse.isCollapsed(id, rootId)) collapse.toggle(id, rootId);
      useCommentBodyFoldStore.getState().expand(commentId, { instant: true });
      expandHandoffGroupFor(rootId);
      if (isReply) expandHandoffGroupFor(commentId);
      const rootItem = ungroupedItems.find((it) => it.id === rootId);
      if (!expandedResolved.has(rootId)) {
        if (!isReply) {
          if (rootItem?.kind === "resolved-bar" || (rootItem?.kind === "run" && rootItem.entry?.resolved_at)) {
            toggleResolvedExpand(rootId, true);
          }
        } else {
          const root = rootItem && "entry" in rootItem ? rootItem.entry : undefined;
          if (root) {
            const resolution = deriveThreadResolution(root, timelineView.threadReplies.get(rootId) ?? EMPTY_REPLIES);
            if (resolution.kind === "root" || (resolution.kind === "reply" && resolution.resolutionId !== commentId)) {
              toggleResolvedExpand(rootId, true);
            }
          }
        }
      }

      if (effectiveTimelineFilter === "activity") {
        setTimelineFilter("all");
      }
      setPendingQuestionJump({ commentId, rootId, token: ++questionJumpTokenRef.current });
    },
    [
      id,
      ungroupedItems,
      replyToRoot,
      effectiveTimelineFilter,
      expandedResolved,
      timelineView.threadReplies,
      toggleResolvedExpand,
      expandHandoffGroupFor,
    ],
  );
  useEffect(() => {
    const container = scrollContainerEl;
    if (!pendingQuestionJump || !container) return;
    if (effectiveTimelineFilter === "activity") return;
    const { commentId, rootId } = pendingQuestionJump;
    const index = items.findIndex((it) => it.id === rootId);
    if (index < 0) return;
    if (!timelineSized) {
      const list = virtualTimelineRef.current;
      return list ? revealTimelineList(container, list, () => setPendingQuestionJump(null)) : undefined;
    }
    return scrollToTimelineComment({
      container,
      virtualizer: virtuosoRef.current,
      index,
      commentId,
      selector: `[data-open-question-id="${commentId}"]`,
      align: "start",
      onMounted: () => flashJumpTarget(commentId),
      onComplete: () => setPendingQuestionJump((current) => (current === pendingQuestionJump ? null : current)),
    });
  }, [pendingQuestionJump, items, effectiveTimelineFilter, scrollContainerEl, timelineSized, flashJumpTarget]);

  // A pinned root that is resolved shows as a folded bar, and one the reader
  // collapsed shows only its header; open it so the jump lands on the comment
  // itself. A reply's folds are opened by jumpToReply.
  const jumpToPinnedComment = useCallback(
    (commentId: string) => {
      const expandedTopHandoff = expandHandoffGroupFor(commentId);
      if (!replyToRoot.has(commentId)) {
        const item = ungroupedItems.find((it) => it.id === commentId);
        if (item?.kind === "resolved-bar" || (item?.kind === "run" && item.entry?.resolved_at && !expandedResolved.has(commentId))) {
          toggleResolvedExpand(commentId, true);
        }
        const collapse = useCommentCollapseStore.getState();
        if (collapse.isCollapsed(id, commentId)) collapse.toggle(id, commentId);
      }
      if (effectiveTimelineFilter === "activity" || expandedTopHandoff) {
        if (effectiveTimelineFilter === "activity") setTimelineFilter("all");
        setPendingCommentJumpId(commentId);
        return;
      }
      jumpToMinimapTarget(commentId);
    },
    [id, ungroupedItems, effectiveTimelineFilter, replyToRoot, expandedResolved, toggleResolvedExpand, expandHandoffGroupFor, jumpToMinimapTarget],
  );
  // With comments that arrived while the reader was away, land on the first
  // of them so they read in order; otherwise go to the very end.
  const firstNewCommentId = newComments.ids[0];
  const clearNewComments = newComments.clear;
  const jumpLatest = jumpToLatest.jump;
  const onJumpToLatest = useCallback(() => {
    if (firstNewCommentId) {
      clearNewComments();
      if (effectiveTimelineFilter === "activity") {
        setTimelineFilter("all");
        setPendingCommentJumpId(firstNewCommentId);
        return;
      }
      jumpToMinimapTarget(firstNewCommentId);
    } else {
      jumpLatest();
    }
  }, [firstNewCommentId, clearNewComments, effectiveTimelineFilter, jumpToMinimapTarget, jumpLatest]);
  const jumpToLatestLabel = newComments.ids.length > 0
    ? t(($) => $.timeline.new_comments, { count: newComments.ids.length })
    : t(($) => $.timeline.jump_to_latest);
  // Header chip jump to a run's block. A run is either its own top-level row,
  // a quiet run inside a process group, or a slot inside the thread it answers,
  // so find that row in `allItems`, undo whatever hides or folds it, scroll the
  // row into place (deferring when a filter switch must commit first), then let
  // the effect below align the block itself once it mounts.
  const [pendingRunJump, setPendingRunJump] = useState<{
    taskId: string;
    rootId: string;
    flashId: string;
    scrollItemId?: string;
  } | null>(null);
  const jumpToRun = useCallback(
    (taskId: string) => {
      const groupId = processRowByTask.get(taskId);
      if (groupId) {
        expandActivityBlock(groupId);
        if (effectiveTimelineFilter === "comments") {
          setTimelineFilter("all");
          setPendingRunJump({ taskId, rootId: taskId, flashId: taskId, scrollItemId: groupId });
          return;
        }
        const groupIndex = items.findIndex((it) => it.id === groupId);
        if (groupIndex >= 0) {
          virtuosoRef.current?.scrollToIndex({ index: groupIndex, align: "start", offset: -16 });
        }
        setPendingRunJump({ taskId, rootId: taskId, flashId: taskId });
        return;
      }

      let rootItem = ungroupedItems.find((it) => it.kind === "run" && it.run.task.id === taskId);
      let run = rootItem?.kind === "run" ? rootItem.run : undefined;
      if (!run) {
        for (const [rootId, runs] of commentRuns) {
          run = runs.find((candidate) => candidate.task.id === taskId);
          if (run) {
            rootItem = ungroupedItems.find((it) => it.id === rootId);
            break;
          }
        }
      }
      if (!run || !rootItem) return;

      const root = "entry" in rootItem ? rootItem.entry : undefined;
      const headsThread = run.hasReply && run.commentId === rootItem.id;
      if (root && !headsThread) {
        const collapse = useCommentCollapseStore.getState();
        if (collapse.isCollapsed(id, root.id)) collapse.toggle(id, root.id);
      }
      if (
        root && !expandedResolved.has(root.id) &&
        deriveThreadResolution(root, timelineView.threadReplies.get(root.id) ?? EMPTY_REPLIES).kind !== "none"
      ) {
        toggleResolvedExpand(root.id, true);
      }
      const flashId = run.hasReply && run.commentId ? run.commentId : taskId;
      const expandedTop = expandHandoffGroupFor(rootItem.id);
      if (run.hasReply && run.commentId) expandHandoffGroupFor(run.commentId);
      if (effectiveTimelineFilter === "activity") {
        setTimelineFilter("all");
        setPendingRunJump({ taskId, rootId: rootItem.id, flashId, scrollItemId: rootItem.id });
        return;
      }
      const index = items.findIndex((it) => it.id === rootItem.id);
      if (expandedTop || index < 0) {
        setPendingRunJump({ taskId, rootId: rootItem.id, flashId, scrollItemId: rootItem.id });
        return;
      }
      virtuosoRef.current?.scrollToIndex({ index, align: "start", offset: -16 });
      setPendingRunJump({ taskId, rootId: rootItem.id, flashId });
    },
    [id, items, ungroupedItems, commentRuns, processRowByTask, effectiveTimelineFilter, expandActivityBlock, expandedResolved, timelineView.threadReplies, toggleResolvedExpand, expandHandoffGroupFor],
  );
  // Same frame-by-frame landing as a reply jump. A run that has replied may
  // only show as a log button in its comment's header, so align that comment.
  useEffect(() => {
    const container = scrollContainerEl;
    if (!pendingRunJump || !container) return;
    const { taskId, rootId, flashId, scrollItemId } = pendingRunJump;
    if (scrollItemId) {
      const idx = items.findIndex((it) => it.id === scrollItemId);
      if (idx < 0) return;
      virtuosoRef.current?.scrollToIndex({ index: idx, align: "start", offset: -16 });
    }
    let rafId = 0;
    let frames = 0;
    let last = -1;
    const align = () => {
      const el = container.querySelector<HTMLElement>(`[data-run-slot-id="${taskId}"]`)
        ?? container.querySelector<HTMLElement>(`[data-run-id="${taskId}"]`)?.closest<HTMLElement>("[id^='comment-']");
      if (!el) {
        if (++frames < 60) rafId = requestAnimationFrame(align);
        else setPendingRunJump(null);
        return;
      }
      const stickyBar = document
        .getElementById(`comment-${rootId}`)
        ?.querySelector<HTMLElement>("[data-thread-sticky-bar]");
      const c = container.getBoundingClientRect();
      const e = el.getBoundingClientRect();
      const target = Math.max(
        0,
        container.scrollTop + (e.top - c.top) - 16 - (stickyBar && !el.contains(stickyBar) ? stickyBar.offsetHeight : 0),
      );
      container.scrollTop = target;
      if (Math.abs(target - last) > 1 && ++frames < 90) {
        last = target;
        rafId = requestAnimationFrame(align);
        return;
      }
      flashJumpTarget(flashId);
      setPendingRunJump(null);
    };
    rafId = requestAnimationFrame(align);
    return () => cancelAnimationFrame(rafId);
  }, [pendingRunJump, items, scrollContainerEl, flashJumpTarget]);

  const {
    reactions: issueReactions,
    toggleReaction: handleToggleIssueReaction,
  } = useIssueReactions(id, user?.id);

  const {
    subscribers, isSubscribed, subscriptionReason, subscriptionDelivery, subscriptionKnown,
    togglePending, subtreePending,
    toggleSubscribe: handleToggleSubscribe, toggleSubscriber, followAllActivity,
    unsubscribeFromSubtree: handleUnsubscribeSubtree,
  } = useIssueSubscribers(id, user?.id);

  // Attachments uploaded against this issue. Drives the description
  // editor's click-time fresh-sign download: NodeViews match
  // `src`/`href` against this list to resolve an attachment id before
  // calling `/api/attachments/{id}`.
  // The same list is the issue's complete file inventory: it labels each
  // comment file with its comment, independent of the bounded timeline.
  const { data: issueAttachments, isLoading: issueAttachmentsLoading } = useQuery(issueAttachmentsOptions(id));
  const deliverableInventory = useMemo(
    () => deliverableInventoryFromAttachments(issueAttachments ?? []),
    [issueAttachments],
  );

  // Sub-issue queries
  const parentIssueId = issue?.parent_issue_id;
  // A list row names the parent without a request, but it is shown as is and
  // never written to the detail cache: it has no description, and the parent's
  // page and hover card read that entry as a hydrated issue.
  const parentListRow = parentIssueId ? allIssues.find((i) => i.id === parentIssueId) : undefined;
  const { data: parentDetail } = useQuery({
    ...issueDetailOptions(wsId, parentIssueId ?? ""),
    // A detail entry that already exists is preferred below, so it has to stay
    // observed: an invalidation only refetches a query that has an enabled
    // observer, and a disabled one would keep showing the entry's old title.
    enabled: (query) => !!parentIssueId && (!parentListRow || query.state.data !== undefined),
  });
  const parentIssue = parentDetail ?? parentListRow ?? null;

  // Project segment in the breadcrumb. The issue's project_id is the source of
  // truth — same URL renders the same breadcrumb regardless of entry path.
  const issueProjectId = issue?.project_id;
  const { data: breadcrumbProject = null } = useQuery({
    ...projectDetailOptions(wsId, issueProjectId ?? ""),
    enabled: !!issueProjectId,
  });
  const {
    data: childIssues = [],
    isSuccess: childIssuesLoaded,
    isFetching: childIssuesFetching,
    isStale: childIssuesOutdated,
  } = useQuery({
    ...childIssuesOptions(wsId, id),
    enabled: !!issue,
  });
  // Whether this issue has sub-issues, as opposed to "we have not looked yet".
  // childIssuesOptions refetches on its first active mount, so a cached
  // snapshot is re-fetched when the issue is opened again and isSuccess alone
  // still describes the previous visit. The unsubscribe control below picks a
  // different server write from this answer, so a defaulted or stale empty
  // array must not count as "no sub-issues" (MUL-5714). Nor may a list that a
  // sub-issue created elsewhere marked stale while it waits for the coalesced
  // refresh.
  const childCountKnown = childIssuesLoaded && !childIssuesFetching && !childIssuesOutdated;
  // Parent's children — used to render the "x/y" progress next to the
  // "Sub-issue of …" breadcrumb under the title.
  const {
    data: parentChildIssues = [],
    isSuccess: parentChildIssuesLoaded,
    isFetching: parentChildIssuesFetching,
  } = useQuery({
    ...childIssuesOptions(wsId, parentIssueId ?? ""),
    enabled: !!parentIssueId,
  });
  const parentChildCountKnown = parentChildIssuesLoaded && !parentChildIssuesFetching;
  // Workspace-wide parent→(done/total) map; lets each sub-issue row show its
  // OWN nested progress ring without opening it. Same query the list
  // surfaces use, so it's usually already cached.
  const { data: subIssueProgress } = useQuery({
    ...childIssueProgressOptions(wsId),
    enabled: childIssues.length > 0,
  });
  // User-level display preference for sub-issue rows (built-in field toggles
  // + opted-in workspace custom properties). `subIssueCustomProps` resolves
  // the persisted ids against this workspace's live, non-archived property
  // definitions — ids from other workspaces or archived properties drop out.
  const subIssueRowProps = useSubIssueDisplayStore((s) => s.rowProperties);
  const subIssueRowPropertyIds = useSubIssueDisplayStore((s) => s.rowPropertyIds);
  // Store-backed (not useState) so the collapsed state survives leaving the
  // issue and navigating back within the session.
  const subIssuesCollapsed = useSubIssuesCollapseStore((s) =>
    s.collapsedIssueIds.has(issueId),
  );
  const setSubIssuesCollapsedFor = useSubIssuesCollapseStore(
    (s) => s.setCollapsed,
  );
  const setSubIssuesCollapsed = useCallback(
    (update: boolean | ((prev: boolean) => boolean)) => {
      const prev = useSubIssuesCollapseStore
        .getState()
        .collapsedIssueIds.has(issueId);
      setSubIssuesCollapsedFor(
        issueId,
        typeof update === "function" ? update(prev) : update,
      );
    },
    [issueId, setSubIssuesCollapsedFor],
  );

  const descriptionSectionId = useId();
  const subIssuesSectionId = useId();
  const subIssuesSectionRef = useRef<HTMLDivElement>(null);
  const subIssuesJumpFrame = useRef(0);
  useEffect(() => () => cancelAnimationFrame(subIssuesJumpFrame.current), [issueId]);
  const jumpToSubIssues = useCallback(() => {
    setSubIssuesCollapsed(false);
    cancelAnimationFrame(subIssuesJumpFrame.current);
    // Wait for expansion so the section can be reached even when a collapsed
    // list left too little scrollable content below it.
    subIssuesJumpFrame.current = requestAnimationFrame(() => {
      const section = subIssuesSectionRef.current;
      const container = scrollContainerEl;
      if (!section || !container) return;
      container.scrollTop = Math.max(0, container.scrollTop +
        section.getBoundingClientRect().top - container.getBoundingClientRect().top - 16);
    });
  }, [setSubIssuesCollapsed, scrollContainerEl]);
  const doneChildCount = childIssues.filter((child) => issueBehavesAs(child, "done")).length;

  // The sub-issue list owns its selection, reset per issue. Rows, select-all
  // and the inline batch toolbar must read the same one: a peek renders this
  // inside a surface whose own selection provider would otherwise win for the
  // toolbar while the rows wrote elsewhere.
  const subIssueSelection = useCreateIssueSurfaceSelection(`sub-issues:${id}`);
  const {
    selectedIds,
    select: selectIds,
    deselect: deselectIds,
  } = subIssueSelection;

  const childIssueIds = useMemo(() => childIssues.map((c) => c.id), [childIssues]);
  const childSelectedCount = childIssueIds.filter((cid) =>
    selectedIds.has(cid),
  ).length;
  const allChildrenSelected =
    childIssueIds.length > 0 && childSelectedCount === childIssueIds.length;
  const someChildrenSelected = childSelectedCount > 0;
  const handleToggleSelectAllChildren = useCallback(() => {
    if (allChildrenSelected) deselectIds(childIssueIds);
    else selectIds(childIssueIds);
  }, [allChildrenSelected, childIssueIds, deselectIds, selectIds]);

  const loading = issueLoading;
  useEffect(() => {
    if (loading || isPeek || !wsId) return;
    const direction = useInboxSelectionStore.getState().consumeTransition(wsId, id);
    if (direction) setInboxTransition({ issueId: id, direction });
  }, [loading, isPeek, wsId, id]);

  // Deep links keep the timeline virtualized. Mount the enclosing row by
  // index, then center and highlight the exact comment once its anchor exists.
  //
  // For a reply or threaded run inside a folded resolved thread, the target
  // is not in items (only the resolved-bar root is). Auto-expand the thread
  // first; the effect re-runs once items re-flatten.
  //
  // `scrollContainerEl` is in deps because the component early-returns a
  // loading skeleton while the issue query is pending. The scroll-container
  // ref populates only on the post-loading render, so it's the signal that
  // the timeline (and the deep-link target id) has actually rendered.
  useEffect(() => {
    if (!highlightCommentId || allItems.length === 0 || timelineLoading || commentTasksLoading) return;
    // An explicit replay request (re-click on the already-open notification
    // row): the host cleared the memento entry and bumped the token, so
    // re-arm the landing guard and fall through to the jump.
    if (lastHighlightRequestTokenRef.current !== highlightRequestToken) {
      lastHighlightRequestTokenRef.current = highlightRequestToken;
      didHighlightRef.current = null;
    }
    // A landing this effect's cleanup cut short resumes (see the cleanup).
    const resuming = interruptedLandingRef.current === highlightCommentId;
    if (!resuming && didHighlightRef.current === highlightCommentId) return;
    // The deep link already landed before this mount (memento entry — a tab
    // switch back or an in-tab return). The restored scroll offset is the
    // state the user left, and the jump must not fight it. A fresh selection
    // clears the entry, so this only ever suppresses a *repeat* landing.
    if (!resuming && !activeDeliverableJump && highlightConsumedRef.current) {
      didHighlightRef.current = highlightCommentId;
      return;
    }

    // One-shot filter reset / process-group expansion for an unconsumed deep
    // link. Kept inside the landing guard so manual filter changes after
    // landing are never bounced back.
    if (highlightProcessRowId) {
      if (effectiveTimelineFilter === "comments") {
        setTimelineFilter("all");
        return;
      }
      const groupItem = items[targetIdx];
      if (groupItem?.kind === "activity-stream" && groupItem.row.kind === "quiet-stretch" && !expandedActivityIds.has(groupItem.id)) {
        expandActivityBlock(groupItem.id);
        return;
      }
      if (groupItem?.kind === "activity-group") {
        const display = resolveProcessGroupDisplay({
          events: groupItem.events,
          isTrailing: groupItem.id === lastActivityGroupId,
          preserveExpanded: preservedTrailingActivityIds.has(groupItem.id),
          manuallyExpanded: expandedActivityIds.has(groupItem.id),
          manuallyCollapsed: collapsedActivityIds.has(groupItem.id),
          showOlder: showOlderActivityIds.has(groupItem.id),
        });
        const visible = display.visibleEvents.some(
          (ev) => ev.kind === "quiet-run" && ev.run.task.id === highlightCommentId,
        );
        if (!visible) {
          expandActivityBlock(groupItem.id);
          return;
        }
      }
    } else if (effectiveTimelineFilter === "activity") {
      setTimelineFilter("all");
      return;
    }

    const targetId = highlightTargetId ?? highlightCommentId;
    const rootId = highlightRootId ?? targetId;
    if (expandHandoffGroupFor(rootId) || expandHandoffGroupFor(targetId)) {
      return;
    }
    const collapse = useCommentCollapseStore.getState();
    if (collapse.isCollapsed(id, rootId)) collapse.toggle(id, rootId);
    if (rootId) {
      // Root resolved → the whole thread is a folded bar.
      const rootItem = items[targetIdx];
      if (rootItem?.kind === "resolved-bar" || (rootItem?.kind === "run" && rootItem.entry?.resolved_at && !expandedResolved.has(rootId))) {
        toggleResolvedExpand(rootId, true);
        return;
      }
      // A reply is the resolution → the other replies fold behind the
      // "N comments" bar; expand if the target is one of those folded replies.
      if ((rootItem?.kind === "comment" || rootItem?.kind === "run") && rootItem.entry && !expandedResolved.has(rootId)) {
        const resolution = deriveThreadResolution(
          rootItem.entry,
          timelineView.threadReplies.get(rootId) ?? EMPTY_REPLIES,
        );
        if (resolution.kind === "reply" && resolution.resolutionId !== targetId) {
          toggleResolvedExpand(rootId, true);
          return;
        }
      }
    }

    // A deleted reply renders nothing, so the id a notification or share link
    // carries has no anchor to scroll to and no row to flash. Land on the
    // comment above where it was; the id itself stays this landing's identity
    // for the guards and the memento below.
    const threadRootId = rootId ?? targetId;
    const landingId = commentLandingTarget(
      targetId,
      threadRootId,
      timelineView.threadReplies.get(threadRootId) ?? EMPTY_REPLIES,
    );
    const container = scrollContainerEl;
    if (!container) return;
    if (targetIdx < 0) return;
    const markUserCancelled = () => {
      completed = true;
      landedCommentIdRef.current = undefined;
      cancelActiveLandingRef.current = null;
      interruptedLandingRef.current = null;
      didHighlightRef.current = highlightCommentId;
      writeViewState(issueHighlightMementoKey(id), highlightCommentId);
      onHighlightLandedRef.current?.();
      setLandingAligned(true);
      releaseLandingChrome();
      releaseLandingOverscan();
    };
    let completed = false;
    cancelActiveLandingRef.current = markUserCancelled;
    if (!timelineSized) {
      // Virtuoso measures nothing while the list is below the viewport, and
      // without height estimates it cannot place the target until it does.
      const list = virtualTimelineRef.current;
      if (!list) {
        cancelActiveLandingRef.current = null;
        return undefined;
      }
      const stopReveal = revealTimelineList(container, list, markUserCancelled);
      return () => {
        stopReveal();
        cancelActiveLandingRef.current = null;
      };
    }

    interruptedLandingRef.current = null;
    const cancel = scrollToTimelineComment({
      container, virtualizer: virtuosoRef.current,
      index: targetIdx, commentId: landingId,
      onMounted: () => {
        landedCommentIdRef.current = landingId;
        setLandingAligned(true);
        // After the frame that paints the target, not inside it.
        requestAnimationFrame(() => window.setTimeout(releaseLandingChrome, 0));
        didHighlightRef.current = highlightCommentId;
        writeViewState(issueHighlightMementoKey(id), highlightCommentId);
        onHighlightLandedRef.current?.();
        // Timer owned outside this effect, so a re-run cannot leave the
        // highlight on.
        flashJumpTarget(landingId);
      },
      onComplete: () => {
        completed = true;
        cancelActiveLandingRef.current = null;
        // After the aligned frame paints, not inside it.
        window.setTimeout(releaseLandingOverscan, 0);
      },
      onUserCancel: markUserCancelled,
    });
    return () => {
      cancel();
      cancelActiveLandingRef.current = null;
      // A commit while the landing is still aligning (a realtime comment, a
      // run refresh, the refetch of a cached timeline) re-runs this effect and
      // cancels the loop here. Once the anchor has mounted, the guards above
      // count the landing as done, so mark it for the re-run to resume;
      // otherwise the viewport stays wherever the loop stopped, often the top
      // of the issue (MUL-9068).
      if (!completed && didHighlightRef.current === highlightCommentId) {
        interruptedLandingRef.current = highlightCommentId;
      }
    };
  }, [highlightCommentId, highlightTargetId, highlightProcessRowId, highlightRequestToken, activeDeliverableJump, id, writeViewState, allItems, items, targetIdx, scrollContainerEl, highlightRootId, effectiveTimelineFilter, lastActivityGroupId, preservedTrailingActivityIds, expandedActivityIds, collapsedActivityIds, showOlderActivityIds, expandActivityBlock, expandedResolved, timelineView, toggleResolvedExpand, expandHandoffGroupFor, timelineSized, timelineLoading, commentTasksLoading, flashJumpTarget, releaseLandingOverscan, releaseLandingChrome]);

  // Land on the comment in-page find stepped to, the way a deep link lands.
  useEffect(() => {
    const container = scrollContainerEl;
    if (!findReveal || !container) return;
    const index = items.findIndex(
      (it) =>
        it.id === findReveal.unit.itemId ||
        it.id === findReveal.unit.anchorId ||
        (it.kind === "handoff-fold-bar" && it.commentIds.includes(findReveal.unit.anchorId)),
    );
    const finish = () => {
      setFindReveal((current) => (current === findReveal ? null : current));
      findReveal.done();
    };
    if (index < 0) {
      finish();
      return;
    }
    if (items[index]?.kind === "handoff-fold-bar") {
      expandHandoffGroupFor(findReveal.unit.anchorId);
      return;
    }
    return scrollToTimelineComment({
      container, virtualizer: virtuosoRef.current, index, commentId: findReveal.unit.anchorId,
      onComplete: finish,
    });
  }, [findReveal, items, scrollContainerEl, expandHandoffGroupFor]);

  const descEditorRef = useRef<ContentEditorRef>(null);
  const descriptionEditingRef = useRef(false);
  const descriptionSaveInFlightRef = useRef(false);
  const descriptionSaveIssueIdRef = useRef(id);
  const pendingDescriptionSaveRef = useRef<{
    markdown: string;
    baseMarkdown: string;
    attachmentIds: string[];
  } | null>(null);
  // Keep a visible description editor mounted from the start. Unlike the empty
  // composer shells, a long rendered description cannot swap between
  // react-markdown and ProseMirror without small per-block height differences
  // accumulating into a visible scroll/layout jump. The chunked Markdown path
  // keeps this single eager editor affordable. Even an empty description
  // needs the editor's placeholder and spacing on the first Inbox frame.
  const titleEditorRef = useRef<TitleEditorRef>(null);
  const titleBaseRef = useRef<string | undefined>(issue?.title);
  // Text can return to an earlier value. Track ownership separately so a
  // late save cannot replace a newer adoption, conflict, or issue session.
  const titleSaveGenerationRef = useRef(0);
  const pendingTitleSaveRef = useRef<{
    issueId: string;
    generation: number;
    title: string;
  } | null>(null);
  const [titleConflictDraft, setTitleConflictDraft] = useState<string | null>(null);
  // Bumped when a conflicting title draft is discarded. TitleEditor reads its
  // text from `defaultValue` at mount and exposes no imperative setter, so
  // remounting is the only way to put the server's title back in the editor.
  const [titleResetToken, setTitleResetToken] = useState(0);
  useEffect(() => {
    titleSaveGenerationRef.current += 1;
    pendingTitleSaveRef.current = null;
    setTitleConflictDraft(null);
    titleBaseRef.current = undefined;
    descriptionSaveInFlightRef.current = false;
    descriptionSaveIssueIdRef.current = id;
    pendingDescriptionSaveRef.current = null;
    return () => {
      titleSaveGenerationRef.current += 1;
      pendingTitleSaveRef.current = null;
    };
  }, [id]);
  const titleLazy = useLazyEditor({ editorRef: titleEditorRef, resetKey: id });
  const { isDragOver: descDragOver, dropZoneProps: descDropZoneProps } = useFileDropZone({
    onDrop: (files) => files.forEach((file) => descEditorRef.current?.uploadFile(file)),
  });
  // Pending uploads in the description editor. We don't pass `issueId` on
  // upload (to avoid orphaning attachments when the user deletes the file
  // from the markdown), so they start unattached and we re-bind them via
  // `attachment_ids` on the next description save. Drives editor previews
  // so text/code attachments show an Eye before the bind round-trips.
  const [descPendingAttachments, setDescPendingAttachments] = useState<Attachment[]>([]);
  const descPendingAttachmentsRef = useRef<Attachment[]>([]);
  // Memoized because the image sequence below keys off this array: without it
  // the concat branch hands a fresh reference to every render and rebuilds the
  // whole issue's sequence on each one.
  const descEditorAttachments = useMemo(
    () =>
      descPendingAttachments.length > 0
        ? [...(issueAttachments ?? []), ...descPendingAttachments]
        : issueAttachments,
    [issueAttachments, descPendingAttachments],
  );

  // Every previewable file in this issue, in the order the page renders them:
  // the description first, then each timeline comment with its thread replies
  // nested under it (MUL-5752). Built from `items` rather than the flat
  // timeline so a reply sits next to the root it renders under, and from data
  // rather than the DOM because Virtuoso only mounts the visible window.
  //
  // A resolved thread that is currently collapsed still contributes its
  // files: they belong to the issue and are one click from being on screen,
  // so leaving them out would make the counter change depending on which
  // threads happen to be folded.
  //
  // The description renders no standalone cards, and its attachment list is
  // the whole issue's (comment uploads keep `issue_id`) — it only resolves the
  // description's own references, or every comment file would be counted at
  // the description's position.
  const deliverableSources = useMemo(
    () => mergeDeliverableSources(deliverableInventory, timeline),
    [deliverableInventory, timeline],
  );
  // Publish every other issue mentioned in the description or comments (in
  // reading order) so an enclosing IssuePeekHost can step through them with
  // J / K and show "In this issue N / M". Bare workspace identifiers resolve
  // reactively from the cache that RichContent already populates (zero extra
  // network requests).
  const mentionRefs = useMemo(
    () =>
      isPeek || !outerPeek
        ? { tokens: [], bareIdentifiers: [] }
        : extractMentionedIssueRefs([
            issue?.description,
            ...deliverableSources.map((entry) => entry.content),
          ]),
    [isPeek, outerPeek, issue?.description, deliverableSources],
  );
  const resolvedBareQueries = useQueries({
    queries: mentionRefs.bareIdentifiers.map((identifier) => ({
      ...issueIdentifierOptions(wsId, identifier),
      enabled: false,
    })),
  });
  const resolvedBareMap = useMemo(() => {
    const map = new Map<string, string>();
    mentionRefs.bareIdentifiers.forEach((identifier, index) => {
      const resolvedId = resolvedBareQueries[index]?.data?.id;
      if (resolvedId) map.set(identifier, resolvedId);
    });
    return map;
  }, [mentionRefs.bareIdentifiers, resolvedBareQueries]);
  const mentionedIssueIds = useMemo(
    () =>
      resolveMentionedIssueIds(mentionRefs.tokens, {
        excludeId: id,
        resolveIdentifier: (identifier) => resolvedBareMap.get(identifier),
      }),
    [mentionRefs.tokens, id, resolvedBareMap],
  );
  const mentionedIssueIdsKey = mentionedIssueIds.join(",");
  useEffect(() => {
    if (isPeek || !outerPeek) return;
    outerPeek.publishColumns(mentionedIssueIds.length > 0 ? [mentionedIssueIds] : null);
    return () => outerPeek.publishColumns(null);
    // Keyed by resolved content so unrelated timeline churn never republishes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isPeek, outerPeek, mentionedIssueIdsKey]);
  const previewSequence = useMemo(() => {
    const blocks: ImageSequenceBlock[] = [
      {
        id: DESCRIPTION_BLOCK_ID,
        content: issue?.description,
        attachments: descEditorAttachments,
        standalone: false,
      },
    ];
    for (const entry of deliverableSources) {
      blocks.push({ id: entry.id, content: entry.content, attachments: entry.attachments });
    }
    return collectPreviewSequence(blocks);
  }, [issue?.description, descEditorAttachments, deliverableSources]);

  // The files this issue has delivered as a whole: the sidebar section, the
  // overview grid, the viewer's info panel and the comments' version badges
  // all read this (MUL-7649).
  const deliverableFiles = useMemo(() => collectDeliverableFiles(deliverableSources), [deliverableSources]);
  const commentById = useMemo(
    () =>
      new Map(
        deliverableSources
          .filter((entry) => entry.type === "comment")
          .map((entry) => [entry.id, entry] as const),
      ),
    [deliverableSources],
  );

  // File origins use the deep-link landing path: load missing thread context,
  // unfold it and wait for virtual rows and their measured heights to settle.
  const locateOrigin = useCallback(
    (origin: DeliverableOrigin) => {
      if (origin.kind === "description") {
        scrollContainerEl?.scrollTo({ top: 0, behavior: "smooth" });
        return;
      }
      setDeliverableJump((previous) => ({
        issueId: id,
        linkedCommentId,
        linkedRequestToken,
        commentId: origin.commentId,
        token: Math.max(previous?.token ?? 0, linkedRequestToken ?? 0) + 1,
      }));
    },
    [scrollContainerEl, id, linkedCommentId, linkedRequestToken],
  );

  // Identifier form, like the issue's own copy link: a pasted link should say
  // which issue it points at.
  const copyDeliverableLink = useCopyDeliverableLink(issueRouteRef({ id, identifier: issue?.identifier }));
  const describeDeliverable = useDeliverableDetails({
    files: deliverableFiles,
    commentById,
    onLocate: locateOrigin,
    onCopyLink: copyDeliverableLink,
  });
  const deliverableLinkRead = useFreshTimelineRead(id, openDeliverable, timelineUpdatedAt);
  // A `/deliverables/<name>` link that opened the viewer gives the address
  // back once the reader is done with the file, through the viewer and the
  // overview alike. Viewer sessions the reader opens themselves leave the
  // address alone.
  const deliverableLink = useDeliverableLinkSession(onDeliverableLinkDone);
  const onDeliverableLinkDoneStable = useCallback(() => {
    onDeliverableLinkDone?.();
  }, [onDeliverableLinkDone]);
  // The overview remembers the file the viewer was showing, so `G` can go
  // back to it.
  const [overview, setOverview] = useState<{ open: boolean; returnKey: string | null }>({
    open: false,
    returnKey: null,
  });
  useEffect(() => {
    setOverview({ open: false, returnKey: null });
  }, [id]);
  const openOverview = useCallback(() => setOverview({ open: true, returnKey: null }), []);
  const { onOverviewOpenedFromViewer, onOverviewClosed } = deliverableLink;
  const openOverviewFromViewer = useCallback(
    (key: string) => {
      onOverviewOpenedFromViewer();
      setOverview({ open: true, returnKey: key });
    },
    [onOverviewOpenedFromViewer],
  );
  const closeOverview = useCallback(() => {
    setOverview((current) => ({ ...current, open: false }));
    onOverviewClosed();
  }, [onOverviewClosed]);

  const handleDescriptionUpload = useCallback(
    async (file: File) => {
      const result = await uploadWithToast(file);
      if (result) {
        descPendingAttachmentsRef.current = [
          ...descPendingAttachmentsRef.current,
          result,
        ];
        setDescPendingAttachments(descPendingAttachmentsRef.current);
      }
      return result;
    },
    [uploadWithToast],
  );

  useEffect(() => {
    descPendingAttachmentsRef.current = [];
    setDescPendingAttachments([]);
  }, [id]);

  // With live editing on, the description is a shared document that the
  // collaboration service saves. The solo editor still shows first, so the
  // page never waits on that answer and works as before when live editing is
  // off; the live editor takes over once it is ready, though not while
  // someone is in the solo one. Unmounting the solo editor flushes its
  // pending save, which the server merges into the live document.
  const descCollab = useDocCollab(id, issue?.description ?? "", "issue", !guest);
  const descLive = descCollab.mode === "live" ? descCollab : null;
  const [descLiveReadyFor, setDescLiveReadyFor] = useState<number | null>(null);
  const [descSoloHeld, setDescSoloHeld] = useState(false);
  useEffect(() => setDescSoloHeld(false), [id]);
  const showLiveDesc = !!descLive?.ready && descLiveReadyFor === descLive.generation && !descSoloHeld;
  const descContentRef = useRef<HTMLDivElement>(null);
  const descPresence = useMemo(
    () => descLive?.collaborators.filter((c) => !(c.kind === "member" && c.id === user?.id)) ?? [],
    [descLive?.collaborators, user?.id],
  );
  const jumpToCollaborator = useCallback((c: DocCollaborator) => {
    const caret = descContentRef.current?.querySelector<HTMLElement>(
      `.collaboration-carets__caret[data-collaborator="${CSS.escape(`${c.kind}:${c.id}`)}"]`,
    );
    caret?.scrollIntoView({ block: "center", behavior: "smooth" });
  }, []);
  const descCarried = descCollab.mode === "solo" ? (descCollab.carried ?? null) : null;
  const queueDescriptionSaveRef = useRef<
    ((draft: { markdown: string; baseMarkdown: string; attachmentIds: string[] }) => void) | null
  >(null);
  useEffect(() => {
    // Typed into a live session that never connected: save it as a solo edit.
    if (descCarried === null) return;
    queueDescriptionSaveRef.current?.({
      markdown: descCarried,
      baseMarkdown: issue?.description ?? "",
      attachmentIds: descPendingAttachmentsRef.current
        .filter((a) => contentReferencesAttachment(descCarried, a))
        .map((a) => a.id),
    });
    // Once per carried draft; the issue is read as it is then.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [descCarried]);

  // Shared issue actions (mutations, pin, copy-link, modal dispatch, etc.).
  // Called before the `if (!issue)` early return so hook order stays stable.
  const actions = useIssueActions(issue);
  const handleUpdateField = actions.updateField;
  const handleUpdateFieldRef = useRef(handleUpdateField);
  handleUpdateFieldRef.current = handleUpdateField;
  const handleCommentUpdateIssue = useCallback(
    (
      updates: Partial<UpdateIssueRequest>,
      options?: { skipRunConfirm?: boolean },
    ) => handleUpdateFieldRef.current(updates, options),
    [],
  );
  // The Inbox page owns archive and restore for the notification it has open.
  const archivedInboxItemId = useArchivedInboxItemId(id, !inbox);
  const pageMenu = useIssuePageMenu();

  // Labels live in their own query (not on the issue body) — fetch the count
  // here so seeding can decide whether the "Labels" optional row should be
  // shown for an issue that already has labels attached.
  const { data: attachedLabels = [] } = useQuery(issueLabelsOptions(wsId, id));
  const attachedLabelsCount = attachedLabels.length;

  // Custom property catalog. Includes archived definitions: an issue can
  // still carry a value written before the archive, and that row must stay
  // renderable (read-only) until someone clears it.
  const { data: workspaceProperties = [] } = useQuery(propertyListOptions(wsId, true));

  // Sub-issue rows only surface live definitions: the display picker offers
  // non-archived properties, and chips render only ids that resolve here.
  const activeWorkspaceProperties = useMemo(
    () => workspaceProperties.filter((p) => p.archived !== true),
    [workspaceProperties],
  );
  const subIssueCustomProps = useMemo(
    () =>
      subIssueRowPropertyIds
        .map((pid) => activeWorkspaceProperties.find((p) => p.id === pid))
        .filter((p): p is IssueProperty => !!p),
    [subIssueRowPropertyIds, activeWorkspaceProperties],
  );

  // The collapsible measures its content on mount. Include populated
  // fields in the first render, before it can measure a shorter grid.
  const populatedOptionalProps = useMemo(
    () => issue ? OPTIONAL_PROP_KEYS.filter((key) => isOptionalPropSet(issue, key, attachedLabelsCount)) : [],
    [issue, attachedLabelsCount],
  );
  const visibleOptionalProps = new Set([...sessionOptionalProps, ...populatedOptionalProps]);

  // Remember fields even after the reader clears their values. Only
  // switching issues resets the rows added during the session.
  const seededIssueIdRef = useRef<string | null>(null);
  useEffect(() => {
    if (!issue) return;
    if (seededIssueIdRef.current !== issue.id) {
      seededIssueIdRef.current = issue.id;
      setAutoOpenProp(null);
      setAutoOpenCustomProp(null);
      setSessionOptionalProps(new Set(populatedOptionalProps));
      setVisibleCustomProps(new Set(Object.keys(issue.properties ?? {})));
      return;
    }
    setSessionOptionalProps((prev) =>
      populatedOptionalProps.every((key) => prev.has(key)) ? prev : new Set([...prev, ...populatedOptionalProps]),
    );
    setVisibleCustomProps((prev) => {
      let next = prev;
      for (const propertyId of Object.keys(issue.properties ?? {})) {
        if (!next.has(propertyId)) {
          if (next === prev) next = new Set(prev);
          next.add(propertyId);
        }
      }
      return next;
    });
  }, [issue, populatedOptionalProps]);

  const addOptionalProp = useCallback(
    (key: OptionalPropKey) => {
      setSessionOptionalProps((prev) => {
        if (prev.has(key)) return prev;
        const next = new Set(prev);
        next.add(key);
        return next;
      });
      setAutoOpenProp(key);
      // Dismiss the "+ Add property" popover so it doesn't sit stacked
      // behind the picker we're about to auto-open.
      setAddPropPopoverOpen(false);
    },
    [],
  );

  const addCustomProp = useCallback((propertyId: string) => {
    setVisibleCustomProps((prev) => {
      if (prev.has(propertyId)) return prev;
      const next = new Set(prev);
      next.add(propertyId);
      return next;
    });
    setAutoOpenCustomProp(propertyId);
    setAddPropPopoverOpen(false);
  }, []);

  // Clear the auto-open flag after the next render so pickers (which read
  // `defaultOpen` once via a useState initializer) keep the open state they
  // captured on mount, but later interactions don't re-trigger it.
  useEffect(() => {
    if (autoOpenProp === null) return;
    setAutoOpenProp(null);
  }, [autoOpenProp]);

  useEffect(() => {
    if (autoOpenCustomProp === null) return;
    setAutoOpenCustomProp(null);
  }, [autoOpenCustomProp]);

  const toggleDock = dock.toggle;
  const handleToggleSidebar = useCallback(() => {
    if (outerPeekOpen) {
      outerPeek?.close();
      if (!isMobile && !desktopSidebarOpen) {
        const panel = sidebarRef.current;
        if (panel) {
          beginDesktopSidebarToggle(true);
          window.requestAnimationFrame(() => {
            panel.expand();
          });
        }
      }
      return;
    }
    if (previewing) {
      toggleDock();
      return;
    }
    if (isMobile) {
      setMobileSidebarOpen((open) => !open);
      return;
    }

    const panel = sidebarRef.current;
    if (!panel) return;
    const nextOpen = panel.isCollapsed();
    beginDesktopSidebarToggle(nextOpen);
    window.requestAnimationFrame(() => {
      if (nextOpen) panel.expand();
      else panel.collapse();
    });
  }, [beginDesktopSidebarToggle, desktopSidebarOpen, isMobile, outerPeek, outerPeekOpen, sidebarRef, previewing, toggleDock]);

  useRightSidebarShortcut(rightSidebarShortcutTargetRef, handleToggleSidebar);

  useIssueDetailScrollRestore({
    restoreKey: `${wsId}:${id}`,
    scrollContainerEl,
    ready: !!issue && !loading && !timelineLoading,
    // Comment landings and semantic reading anchors own their scroll. Pixel
    // restoration still covers positions outside the discussion (description,
    // sub-issues) and adapters without a saved timeline anchor.
    // A peek always opens at the top: it is a glance, not a place to return to.
    disabled: isPeek || pendingHighlight || !!readingAnchor,
    // The tab memento's offset, when the platform serves one. It must win
    // over this hook's module-level map — see the parameter doc.
    overrideTop: restoredScrollTop,
  });

  const issueClosed = !!issue && ["done", "closed"].includes(resolveStatusCategory(issue.status));
  const sidebarAddables = useIssueSidebarAddables({
    issueId: id,
    closed: issueClosed,
    enabled: !!issue && !guest,
    pullRequestsAvailable: githubSettings.prSidebar,
  });
  const endSidebarReveal = useCallback(() => setSidebarReveal(null), []);

  // Keep the identity value stable across unrelated issue-detail updates so
  // context consumers only re-render when the owning issue changes identity.
  const resolvedIssueId = issue?.id;
  const resolvedIssueIdentifier = issue?.identifier;
  const currentIssueRenderContext = useMemo(
    () =>
      resolvedIssueId && resolvedIssueIdentifier
        ? { id: resolvedIssueId, identifier: resolvedIssueIdentifier }
        : null,
    [resolvedIssueId, resolvedIssueIdentifier],
  );

  const peekOpenFullPageLabel = t(($) => $.peek.open_full_page);
  // While peek has not rendered its loaded header identifier link (loading,
  // load error, or missing issue), keep a trailing fallback link so users can
  // still navigate to the full issue page.
  const peekFallbackTrailing = isPeek ? (
    <>
      <TooltipHint label={peekOpenFullPageLabel} side="bottom">
        <AppLink
          href={paths.issueDetail(peekFallbackRef)}
          aria-label={
            peekFallbackRef !== id
              ? `${peekFallbackRef}: ${peekOpenFullPageLabel}`
              : peekOpenFullPageLabel
          }
          className={cn(buttonVariants({ variant: "ghost", size: "icon-sm" }), "text-muted-foreground")}
        >
          <ArrowUpRight aria-hidden="true" />
        </AppLink>
      </TooltipHint>
      {trailingActions}
    </>
  ) : (
    trailingActions
  );

  if (issueReadState.loadFailed) {
    return (
      <IssueLoadError
        showBackLink={!onDelete}
        leading={leadingAction}
        trailing={peekFallbackTrailing}
        onRetry={issueReadState.retry}
        isRetrying={issueReadState.isRetrying}
      />
    );
  }

  if (loading) {
    // The host's trailing controls hold the peek's only close button, so the
    // waiting and missing states carry them too.
    return (
      <IssueDetailSkeleton
        leading={leadingAction}
        trailing={peekFallbackTrailing}
        sidebar={!isPeek && desktopSidebarOpen}
        layoutId={layoutId}
        inboxItem={inbox?.item}
      />
    );
  }

  if (!issue) {
    return <IssueNotFound showBackLink={!onDelete} leading={leadingAction} trailing={peekFallbackTrailing} />;
  }

  const requesterName =
    issue.creator_type === "agent" && issue.requester_id
      ? getActorName("member", issue.requester_id)
      : undefined;

  const persistDescriptionSave = (
    draft: { markdown: string; baseMarkdown: string; attachmentIds: string[] },
  ) => {
    descriptionSaveInFlightRef.current = true;
    handleUpdateField(
      {
        description: draft.markdown,
        description_base: draft.baseMarkdown,
        attachment_ids:
          draft.attachmentIds.length > 0 ? draft.attachmentIds : undefined,
      },
      {
        onSuccess: (serverIssue) => {
          if (descriptionSaveIssueIdRef.current !== id) return;
          descriptionSaveInFlightRef.current = false;
          const pending = pendingDescriptionSaveRef.current;
          pendingDescriptionSaveRef.current = null;
          if (pending) {
            // Usually the accepted document is exactly what we submitted. If
            // the server appended late channel media, keep the submitted body
            // as the next editor baseline: the server can recognize that the
            // only delta is media the editor never saw and preserve it again.
            const nextBase = serverIssue.description === draft.markdown
              ? serverIssue.description
              : draft.markdown;
            persistDescriptionSave({ ...pending, baseMarkdown: nextBase });
          }
        },
        onError: () => {
          if (descriptionSaveIssueIdRef.current !== id) return;
          descriptionSaveInFlightRef.current = false;
          pendingDescriptionSaveRef.current = null;
        },
      },
    );
  };

  const queueDescriptionSave = (
    draft: { markdown: string; baseMarkdown: string; attachmentIds: string[] },
  ) => {
    if (descriptionSaveInFlightRef.current) {
      pendingDescriptionSaveRef.current = draft;
      return;
    }
    persistDescriptionSave(draft);
  };
  queueDescriptionSaveRef.current = queueDescriptionSave;

  const canAddProperty = OPTIONAL_PROP_KEYS.some(
    (key) => !visibleOptionalProps.has(key) && (key !== "stage" || issue.parent_issue_id != null),
  ) || workspaceProperties.some(
    (property) => !property.archived && !visibleCustomProps.has(property.id) && issue.properties?.[property.id] === undefined,
  );
  // "+ Add property" — an inline row at the bottom of the Properties grid
  // that opens a Popover listing optional fields not yet displayed. Hidden
  // once every optional field is on screen.
  const addPropertyRow = canAddProperty && (
    <div className="col-span-2 mt-1">
      <Popover open={addPropPopoverOpen} onOpenChange={setAddPropPopoverOpen}>
        <PopoverTrigger
          className="-mx-2 flex items-center gap-2.5 rounded-md px-2 py-1 text-label text-muted-foreground transition-colors hover:bg-accent/50 hover:text-foreground"
        >
          <Plus className="size-3.5 shrink-0" />
          <span>{t(($) => $.detail.add_property_action)}</span>
        </PopoverTrigger>
        {/* Each option leads with the icon the resulting picker uses, so the
            list reads as a preview of what will show up above. 388px is the
            sidebar's 420px resize limit minus its 16px padding on each side.
            Popover (unlike DropdownMenu) has no height bound of its own, so a
            long property catalog must be capped to the space the positioner
            reports and scroll inside, or its tail renders off-screen. */}
        <PopoverContent
          align="start"
          data-testid="add-property-popover"
          className="max-h-(--available-height) w-max min-w-44 max-w-[min(388px,var(--available-width))] overflow-y-auto overscroll-contain p-1"
        >
          {OPTIONAL_PROP_KEYS.filter((k) => !visibleOptionalProps.has(k) && (k !== "stage" || issue.parent_issue_id != null)).map((k) => (
            <button
              key={k}
              type="button"
              onClick={() => addOptionalProp(k)}
              className="flex w-full items-center gap-2 rounded-md px-2 py-1 text-left text-caption text-foreground transition-colors hover:bg-accent focus-visible:bg-accent focus-visible:outline-none"
            >
              {k === "project" && (
                <FolderKanban className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
              )}
              {k === "priority" && (
                <PriorityIcon priority="medium" inheritColor className="text-muted-foreground" />
              )}
              {k === "stage" && (
                <Milestone className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
              )}
              {k === "start_date" && (
                <CalendarClock className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
              )}
              {k === "due_date" && (
                <CalendarDays className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
              )}
              {k === "labels" && (
                <Tag className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
              )}
              <span className="truncate">
                {k === "project" && t(($) => $.detail.prop_project)}
                {k === "priority" && t(($) => $.detail.prop_priority)}
                {k === "stage" && t(($) => $.detail.prop_stage)}
                {k === "start_date" && t(($) => $.detail.prop_start_date)}
                {k === "due_date" && t(($) => $.detail.prop_due_date)}
                {k === "labels" && t(($) => $.detail.prop_labels)}
              </span>
            </button>
          ))}
          {(() => {
            const addable = workspaceProperties.filter(
              (p) =>
                !p.archived &&
                !visibleCustomProps.has(p.id) &&
                issue.properties?.[p.id] === undefined,
            );
            if (addable.length === 0) return null;
            return (
              <>
                <div className="my-1 h-px bg-border" />
                {addable.map((p) => (
                  <TruncatedTooltip key={p.id} content={p.name}>
                    <button
                      type="button"
                      onClick={() => addCustomProp(p.id)}
                      className="flex w-full items-center gap-2 rounded-md px-2 py-1 text-left text-caption text-foreground transition-colors hover:bg-accent focus-visible:bg-accent focus-visible:outline-none"
                    >
                      {p.icon ? (
                        <PropertyIcon property={p} className="size-3.5 text-caption" />
                      ) : (
                        <SlidersHorizontal className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                      )}
                      <span className="line-clamp-2 min-w-0 break-words [overflow-wrap:anywhere]">{p.name}</span>
                    </button>
                  </TruncatedTooltip>
                ))}
              </>
            );
          })()}
        </PopoverContent>
      </Popover>
    </div>
  );

  const builtInPropLabels = [
    t(($) => $.detail.prop_status),
    t(($) => $.detail.prop_assignee),
    t(($) => $.detail.prop_project),
    t(($) => $.workflows.project.label),
    t(($) => $.detail.prop_priority),
    t(($) => $.detail.prop_stage),
    t(($) => $.detail.prop_start_date),
    t(($) => $.detail.prop_due_date),
    t(($) => $.detail.prop_labels),
  ];
  const locked = (value: ReactNode) => (
    <>
      <div inert className="flex min-w-0 flex-1 items-center">{value}</div>
      <Lock className="size-3 shrink-0 text-faint-foreground" aria-hidden="true" />
    </>
  );
  const guestProperties = (
    <div>
      <IssueSidebarSectionHeader title={t(($) => $.detail.section_properties)} open={propertiesOpen} onOpenChange={setPropertiesOpen} />
      <IssueSidebarCollapsible open={propertiesOpen}>
        <IssueSidebarPropertyGrid sizerLabels={builtInPropLabels}>
          <PropRow interactive={false} label={t(($) => $.detail.prop_status)}>
            {locked(<StatusPicker status={issue.status} onUpdate={handleUpdateField} align="start" projectId={issue.project_id} issue={issue} />)}
          </PropRow>
          <PropRow interactive={false} label={t(($) => $.detail.prop_assignee)}>
            {locked(<AssigneePicker assigneeType={issue.assignee_type} assigneeId={issue.assignee_id} onUpdate={handleUpdateField} align="start" />)}
          </PropRow>
          <PropRow interactive={false} label={t(($) => $.detail.prop_priority)}>
            {locked(<PriorityPicker priority={issue.priority} onUpdate={handleUpdateField} align="start" />)}
          </PropRow>
          {issue.project_id && (
            <PropRow interactive={false} label={t(($) => $.detail.prop_project)}>
              {locked(<IssueProjectPicker projectId={issue.project_id} onUpdate={handleUpdateField} issue={issue} />)}
            </PropRow>
          )}
          {attachedLabels.length > 0 && (
            <PropRow interactive={false} label={t(($) => $.detail.prop_labels)}>
              {locked(<LabelPicker issueId={issue.id} align="start" />)}
            </PropRow>
          )}
        </IssueSidebarPropertyGrid>
        <p className="px-4 pt-2 text-caption text-muted-foreground">{t(($) => $.detail.guest_readonly_note)}</p>
      </IssueSidebarCollapsible>
    </div>
  );

  const sidebarSections: Record<IssueSidebarSection, ReactNode> = {
    properties: guest ? guestProperties : (
      <div>
        <IssueSidebarSectionHeader title={t(($) => $.detail.section_properties)} open={propertiesOpen} onOpenChange={setPropertiesOpen}  />
        <IssueSidebarCollapsible open={propertiesOpen}><IssueSidebarPropertyGrid sizerLabels={builtInPropLabels}>
          {/* Status and assignee — always rendered. */}
          <PropRow label={t(($) => $.detail.prop_status)}>
            <StatusPicker
              status={issue.status}
              onUpdate={handleUpdateField}
              align="start"
              projectId={issue.project_id}
              issue={issue}
              onMarkDuplicate={actions.openMarkDuplicate}
              isDuplicate={isDuplicateIssue(issue)}
            />
          </PropRow>
          <PropRow label={t(($) => $.detail.prop_assignee)}>
            <AssigneePicker assigneeType={issue.assignee_type} assigneeId={issue.assignee_id} onUpdate={handleUpdateField} align="start" />
          </PropRow>
          {visibleOptionalProps.has("project") && (
            <PropRow label={t(($) => $.detail.prop_project)}>
              <IssueProjectPicker
                projectId={issue.project_id}
                onUpdate={handleUpdateField}
                issue={issue}
                defaultOpen={autoOpenProp === "project"}
              />
            </PropRow>
          )}
          <IssueWorkflowPropRow projectId={issue.project_id} status={issue.status} label={t(($) => $.workflows.project.label)} />

          {/* Optional props — rendered only when set on the issue OR added
              via "+ Add property" in this session. Row order follows the
              order of `OPTIONAL_PROP_KEYS`. */}
          {visibleOptionalProps.has("priority") && (
            <PropRow label={t(($) => $.detail.prop_priority)}>
              <PriorityPicker
                priority={issue.priority}
                onUpdate={handleUpdateField}
                align="start"
                defaultOpen={autoOpenProp === "priority"}
              />
            </PropRow>
          )}
          {issue.parent_issue_id != null && visibleOptionalProps.has("stage") && (
            <PropRow label={t(($) => $.detail.prop_stage)}>
              <StagePicker
                stage={issue.stage}
                onUpdate={handleUpdateField}
                maxStage={maxSiblingStage(parentChildIssues)}
                align="start"
                defaultOpen={autoOpenProp === "stage"}
              />
            </PropRow>
          )}
          {visibleOptionalProps.has("start_date") && (
            <PropRow label={t(($) => $.detail.prop_start_date)}>
              <StartDatePicker
                startDate={issue.start_date}
                onUpdate={handleUpdateField}
                defaultOpen={autoOpenProp === "start_date"}
              />
            </PropRow>
          )}
          {visibleOptionalProps.has("due_date") && (
            <PropRow label={t(($) => $.detail.prop_due_date)}>
              <DueDatePicker
                dueDate={issue.due_date}
                onUpdate={handleUpdateField}
                defaultOpen={autoOpenProp === "due_date"}
              />
            </PropRow>
          )}
          {visibleOptionalProps.has("labels") && (
            <PropRow label={t(($) => $.detail.prop_labels)}>
              <LabelPicker
                issueId={issue.id}
                align="start"
                defaultOpen={autoOpenProp === "labels"}
              />
            </PropRow>
          )}

          {/* Custom properties — same progressive disclosure as the
              built-in optional props: a row renders when the issue has a
              value OR the user added the property this session. Archived
              definitions render read-only until their value is cleared. */}
          {workspaceProperties
            .filter(
              (p) =>
                issue.properties?.[p.id] !== undefined ||
                (!p.archived && visibleCustomProps.has(p.id)),
            )
            .map((p) => (
              <PropRow
                key={p.id}
                label={
                  <>
                    <PropertyIcon property={p} className="size-3.5 text-caption" />
                    <TruncatedTooltip content={p.name} focusable>
                      <span className="line-clamp-2 min-w-0 break-words [overflow-wrap:anywhere]">{p.name}</span>
                    </TruncatedTooltip>
                  </>
                }
              >
                <CustomPropertyValueEditor
                  issue={issue}
                  property={p}
                  defaultOpen={autoOpenCustomProp === p.id}
                />
              </PropRow>
            ))}

          {addPropertyRow}
        </IssueSidebarPropertyGrid></IssueSidebarCollapsible>
      </div>
    ),
    quick_actions: <QuickActionsSection issueId={issue.id} />,
    wakeups: (
      <WakeupsSection
        issueId={issue.id}
        closed={issueClosed}
        defaultAgentId={issue.assignee_type === "agent" ? (issue.assignee_id ?? undefined) : undefined}
        reveal={sidebarReveal === "wakeups"}
        onRevealEnd={endSidebarReveal}
      />
    ),
    plugins: <PluginPanelSection issueId={issue.id} />,
    // Parent issue — standalone section, only when the issue has a
    // parent. Setting a parent is reachable via the issue actions menu;
    // this card surfaces an existing parent without occupying sidebar
    // space for issues that don't have one.
    parent: parentIssue && (
        <div>
          <IssueSidebarSectionHeader title={t(($) => $.detail.section_parent_issue)} open={parentIssueOpen} onOpenChange={setParentIssueOpen}
            actions={
              <>
                <IconButton size="icon-xs" label={t(($) => $.detail.task_tree_view)} onClick={() => setTreeOpen(true)}>
                  <ListTree className="size-3.5" />
                </IconButton>
                <IconButton size="icon-xs" label={t(($) => $.actions.remove_parent_issue)} onClick={() => actions.removeParent()}>
                  <Unlink />
                </IconButton>
              </>
            } />
          <IssueSidebarCollapsible open={parentIssueOpen}><div className="px-2">
            <div className="flex items-center gap-0.5 rounded-md px-2 hover:bg-accent/50 transition-colors group">
              <AppLink
                href={paths.issueDetail(issueRouteRef(parentIssue))}
                className="flex flex-1 min-w-0 items-center gap-1.5 py-2 text-label"
              >
                <StatusIcon
                  status={parentIssue.status}
                  color={resolveStatusColor(parentIssue.status)}
                  icon={resolveStatusIcon(parentIssue.status)}
                  category={issueStatusCategory(parentIssue) ?? undefined}
                  className="h-3.5 w-3.5 shrink-0"
                />
                <span className="text-muted-foreground shrink-0">{parentIssue.identifier}</span>
                <span className="truncate group-hover:text-foreground">{parentIssue.title}</span>
              </AppLink>

            </div>
          </div></IssueSidebarCollapsible>
        </div>
    ),
    // Blockers, the issues this one blocks, and duplicates (MUL-10050).
    relations: <IssueRelationsSection issue={issue} siblings={parentChildIssues} onUpdate={handleUpdateField} />,
    // Pull requests — unavailable when the workspace disables the PR sidebar
    // (or the GitHub master switch is off). Backend data is kept either
    // way so re-enabling restores the section instantly.
    pull_requests: (
      <PullRequestsSection
        issueId={id}
        identifier={issue.identifier}
        open={pullRequestsOpen}
        onOpenChange={setPullRequestsOpen}
        reveal={sidebarReveal === "pull_requests"}
        onRevealEnd={endSidebarReveal}
      />
    ),
    // Environments the issue's runs left running, and the "+" that starts one.
    environments: (
      <IssueEnvironmentsSection
        issueId={id}
        assigneeType={issue.assignee_type}
        assigneeId={issue.assignee_id}
        reveal={sidebarReveal === "environments"}
        onRevealEnd={endSidebarReveal}
      />
    ),
    // Deliverables — the files this issue's comments delivered. Hidden
    // while there are none.
    deliverables: (
      <DeliverablesSection
        files={deliverableFiles}
        onOpenOverview={openOverview}
        onCopyLink={copyDeliverableLink}
      />
    ),
    // Apps the issue's runs used. Hidden until one makes a call.
    apps: <IssueAppsSection issueId={id} />,
    // Execution summary owns its query, realtime updates and disclosure.
    execution_log: <ExecutionLogSection key={id} issueId={id} identifier={issue.identifier} issueTitle={issue.title} hasChildren={childIssues.length > 0} />,
    metadata: <MetadataSection metadata={issue.metadata ?? {}} />,
  };

  const sidebarContent = landingChromeHeld && (!desktopPage || !sidebarOpen) ? (
    <IssueSidebarSkeletonRows className="p-2" />
  ) : (
    <IssueSidebarSections
      sections={sidebarSections}
      available={ISSUE_SIDEBAR_SECTIONS.filter(
        (section) =>
          guest
            ? GUEST_SIDEBAR_SECTIONS.has(section)
            : (section !== "pull_requests" || githubSettings.prSidebar) && (section !== "plugins" || pluginsEnabled),
      )}
      addRow={<IssueSidebarAddRow items={sidebarAddables.filter((item) => item !== sidebarReveal)} onPick={setSidebarReveal} issue={issue} />}
      footer={guest ? undefined : <IssueSidebarFooter issue={issue} />}
    />
  );

  // Row renderer for the virtualized timeline.
  // The wrapper `id="comment-..."` is the deep-link target — equivalent to
  // a native `<a href="#comment-...">` anchor. A run that left no comment is
  // addressed by its task id, which the sidebar's unread link lands on.
  const threadContainsComment = (rootId: string, replies: readonly TimelineEntry[], targetId: string | null | undefined) =>
    !!targetId && (targetId === rootId || replies.some((r) => r.id === targetId));
  const threadPreservedExemptIds = (rootId: string, replies: readonly TimelineEntry[]) => {
    if (preservedLatestCommentIds.size === 0) return undefined;
    if (preservedLatestCommentIds.has(rootId) || replies.some((r) => preservedLatestCommentIds.has(r.id))) {
      return preservedLatestCommentIds;
    }
    return undefined;
  };

  const renderItem = (index: number, item: TimelineItem): React.ReactElement => {
    if (item.kind === "run") {
      const reply = item.entry;
      const runReplies = reply ? (timelineView.threadReplies.get(reply.id) ?? EMPTY_REPLIES) : EMPTY_REPLIES;
      return <div className="pb-3" id={`comment-${item.id}`}>
        {reply?.resolved_at && !expandedResolved.has(reply.id) ? <ResolvedThreadBar
          entry={reply} replies={runReplies}
          onExpand={() => toggleResolvedExpand(reply.id, true)} /> : <AgentRunComment run={item.run} entering={enteringRunIds.has(item.run.task.id)} standalone
          highlightedId={highlightedId}
          commentProps={reply ? {
            issueId: id, replyScrollParent: scrollContainerEl, entry: reply, replies: runReplies,
            currentUserId: user?.id, canModerate: canModerateComments, onReply: handleSubmitReply,
            onReplyAccepted: scrollToTimelineBottom, onEdit: editComment, onDelete: deleteComment,
            onToggleReaction: handleToggleReaction, onCreateSubIssue: guest ? undefined : openCommentSubIssue,
            onResolveToggle: handleResolveToggle,
            onUpdateIssue: guest ? undefined : handleCommentUpdateIssue,
            onPinToggle: handlePinToggle,
            onCopyLink: actions.copyCommentLink, onJumpToComment: jumpToComment,
            onCollapseResolved: reply.resolved_at ? () => toggleResolvedExpand(reply.id, false) : undefined,
            expandedResolvedIds: expandedResolved, onResolvedExpandChange: toggleResolvedExpand,
            handoffsByComment, handoffTasks: commentTasks, handoffExemptIds,
            expandedHandoffIds: expandedHandoffs, onHandoffExpandChange: handleHandoffExpandChange,
            highlightedCommentId: highlightedId,
            latestCommentId: threadContainsComment(reply.id, runReplies, latestCommentId) ? latestCommentId ?? undefined : undefined,
            preservedExemptIds: threadPreservedExemptIds(reply.id, runReplies),
            deepLinkTargetId: threadContainsComment(reply.id, runReplies, highlightTargetId) ? highlightTargetId : undefined,
            runs: commentRuns.get(reply.id) ?? EMPTY_COMMENT_RUNS,
            earlierLogs: earlierLogs.get(reply.id),
            enteringRunIds: enteringRunIdsByThread.get(reply.id),
          } : undefined} />}
      </div>;
    }
    if (item.kind === "handoff-fold-bar") {
      const groupId = item.commentIds[0] ?? item.id;
      return (
        <ResolvedToggleReveal id={`handoff-top:${groupId}`} toggledRef={recentResolvedToggleRef} className="pb-3" domId={item.id}>
          <TopLevelHandoffFoldBar
            summary={item.summary}
            onExpand={() => handleHandoffExpandChange(item.commentIds, true, `handoff-top:${groupId}`)}
          />
        </ResolvedToggleReveal>
      );
    }
    if (item.kind === "handoff-collapse-bar") {
      const groupId = item.commentIds[0] ?? item.id;
      return (
        <ResolvedToggleReveal id={`handoff-top:${groupId}`} toggledRef={recentResolvedToggleRef} className="pb-2" domId={item.id}>
          <TopLevelHandoffCollapseBar
            summary={item.summary}
            onCollapse={() => handleHandoffExpandChange(item.commentIds, false, `handoff-top:${groupId}`)}
          />
        </ResolvedToggleReveal>
      );
    }
    if (item.kind === "resolved-bar") {
      return (
        <ResolvedToggleReveal id={item.id} toggledRef={recentResolvedToggleRef} className="pb-3" domId={`comment-${item.id}`}>
          <ResolvedThreadBar
            entry={item.entry}
            replies={timelineView.threadReplies.get(item.id) ?? EMPTY_REPLIES}
            onExpand={() => toggleResolvedExpand(item.id, true)}
          />
        </ResolvedToggleReveal>
      );
    }
    if (item.kind === "comment") {
      const isResolved = !!item.entry.resolved_at;
      const cardReplies = timelineView.threadReplies.get(item.id) ?? EMPTY_REPLIES;
      return (
        <ResolvedToggleReveal id={item.id} toggledRef={recentResolvedToggleRef} className="pb-3" domId={`comment-${item.id}`}>
          <IssuePeekAnchorScope scope={item.id}>
            <CommentCard
            issueId={id}
            replyScrollParent={scrollContainerEl}
            runs={commentRuns.get(item.id) ?? EMPTY_COMMENT_RUNS}
            earlierLogs={earlierLogs.get(item.id)}
            enteringRunIds={enteringRunIdsByThread.get(item.id)}
            entry={item.entry}
            replies={cardReplies}
            currentUserId={user?.id}
            canModerate={canModerateComments}
            onReply={handleSubmitReply}
            onReplyAccepted={scrollToTimelineBottom}
            onRetryPendingComment={retryPendingComment}
            onEditPendingComment={editPendingComment}
            onDiscardPendingComment={discardPendingComment}
            onEdit={editComment}
            onDelete={deleteComment}
            onToggleReaction={handleToggleReaction}
            onCreateSubIssue={guest ? undefined : openCommentSubIssue}
            onResolveToggle={handleResolveToggle}
            onUpdateIssue={guest ? undefined : handleCommentUpdateIssue}
            onPinToggle={handlePinToggle}
            onCopyLink={actions.copyCommentLink}
            onJumpToComment={jumpToComment}
            onCollapseResolved={isResolved ? () => toggleResolvedExpand(item.id, false) : undefined}
            expandedResolvedIds={expandedResolved}
            onResolvedExpandChange={toggleResolvedExpand}
            handoffsByComment={handoffsByComment}
            handoffTasks={commentTasks}
            handoffExemptIds={handoffExemptIds}
            expandedHandoffIds={expandedHandoffs}
            onHandoffExpandChange={handleHandoffExpandChange}
            highlightedCommentId={highlightedId}
            latestCommentId={threadContainsComment(item.id, cardReplies, latestCommentId) ? latestCommentId ?? undefined : undefined}
            preservedExemptIds={threadPreservedExemptIds(item.id, cardReplies)}
            deepLinkTargetId={threadContainsComment(item.id, cardReplies, highlightTargetId) ? highlightTargetId : undefined}
          />
          </IssuePeekAnchorScope>
        </ResolvedToggleReveal>
      );
    }
    if (item.kind === "activity-stream") {
      return (
        <ActivityStreamItem
          wakeupText={wakeupText}
          row={item.row}
          first={index === 0}
          last={index === items.length - 1}
          expanded={expandedActivityIds.has(item.id)}
          onToggleQuietStretch={toggleActivityBlock}
          onJumpToComment={jumpToPinnedComment}
          highlightedId={highlightedId}
          getActorName={getActorName}
          resolveStatusLabel={resolveStatusLabel}
          resolveStatusCategory={resolveStatusCategory}
          resolveStatusColor={resolveStatusColor}
          resolveStatusIcon={resolveStatusIcon}
          t={t}
          timeAgo={timeAgo}
          locale={locale}
          requesterName={requesterName}
        />
      );
    }
    // activity-group (unified activities + quiet runs)
    return (
      <ProcessActivityBlock
        wakeupText={wakeupText}
        events={item.events}
        isTrailing={item.id === lastActivityGroupId}
        preserveExpanded={preservedTrailingActivityIds.has(item.id)}
        manuallyExpanded={expandedActivityIds.has(item.id)}
        manuallyCollapsed={collapsedActivityIds.has(item.id)}
        showOlder={showOlderActivityIds.has(item.id)}
        onToggle={(currentlyExpanded) => toggleActivityBlock(item.id, currentlyExpanded)}
        onToggleShowOlder={() => showOlderActivities(item.id)}
        highlightedId={highlightedId}
        getActorName={getActorName}
        resolveStatusLabel={resolveStatusLabel}
        resolveStatusCategory={resolveStatusCategory}
        resolveStatusColor={resolveStatusColor}
        resolveStatusIcon={resolveStatusIcon}
        t={t}
        timeAgo={timeAgo}
        locale={locale}
        requesterName={requesterName}
      />
    );
  };

  // Breadcrumb shows the single most-direct container, never a fabricated chain.
  // project_id and parent_issue_id are orthogonal (a sub-issue can live in a
  // different project than its parent), so we never render both: parent wins,
  // else project, else nothing. The project is still shown in the properties
  // panel. The workspace name is intentionally absent — "all issues" is a view,
  // not a container. On the Inbox page the issue is read as a notification:
  // the list it came from is beside it (or named by a phone's back control),
  // so the header holds the issue alone.
  const breadcrumbSegments: BreadcrumbSegment[] = inbox
    ? []
    : parentIssue
      ? [{ href: paths.issueDetail(issueRouteRef(parentIssue)), label: parentIssue.identifier }]
      : breadcrumbProject
        ? [
            {
              href: paths.projectDetail(breadcrumbProject.id),
              className: "flex items-center gap-1 min-w-0 max-w-72",
              label: (
                <>
                  <ProjectIcon project={breadcrumbProject} size="sm" />
                  <span className="min-w-0 truncate">{breadcrumbProject.title}</span>
                </>
              ),
            },
          ]
        : [];

  const titleSizeClass = isPeek ? "text-title-lg font-semibold" : ISSUE_PAGE_TITLE_CLASS;

  const headerLeafLabel = `${issue.identifier} ${issue.title}`;
  const openHeaderMoreMenu = () => pageMenu.rowMenu.setMenu({ open: true, point: null });
  const inboxBar = inbox?.bar({ openMoreMenu: openHeaderMoreMenu, guest });
  const jumpToLatestButton = jumpToLatest.visible ? (
    <JumpToLatestButton
      key="jump-to-latest"
      onClick={onJumpToLatest}
      label={jumpToLatestLabel}
      count={newComments.ids.length}
      animateEnter={jumpToLatest.animateEnter}
    />
  ) : null;
  const openQuestionDockPill = offscreenOpenQuestion.visible && offscreenOpenQuestion.target ? (() => {
    const target = offscreenOpenQuestion.target;
    const askerName = target.actor_name || getActorName(target.actor_type, target.actor_id);
    const label = offscreenOpenQuestion.count === 1 && askerName
      ? t(($) => $.comment.question.dock_single, { name: askerName })
      : t(($) => $.comment.question.dock_count, { count: offscreenOpenQuestion.count });
    return (
      <OpenQuestionDockPill
        key="open-question"
        direction={offscreenOpenQuestion.direction}
        label={label}
        actionLabel={t(($) => $.comment.question.dock_action)}
        animateEnter={offscreenOpenQuestion.animateEnter}
        onClick={() => {
          jumpToLatest.cancel();
          jumpToOpenQuestion(target.id);
        }}
      />
    );
  })() : null;

  const showHeaderIssueActions = !inbox && !guest && !isPeek && !isMobile && (previewing || !sidebarOpen);
  const showInboxInlineMeta = !!inbox && !guest && !isPeek && !isMobile && !sidebarOpen;
  const showDesktopOutline = !isMobile && !isPeek && !landingChromeHeld;
  const minimapDescription = {
    targetId: descriptionSectionId,
    title: issue.title,
    onJump: () => {
      jumpToLatest.cancel();
      if (scrollContainerEl) scrollContainerEl.scrollTop = 0;
    },
  };
  const minimapSubIssues = childIssues.length > 0 ? {
    targetId: subIssuesSectionId,
    done: doneChildCount,
    total: childIssues.length,
    onJump: () => {
      jumpToLatest.cancel();
      jumpToSubIssues();
    },
  } : undefined;
  const handleMinimapJump = (commentId: string) => {
    jumpToLatest.cancel();
    jumpToMinimapTarget(commentId);
  };

  const detailContent = (
    <CurrentIssueRenderContextProvider value={currentIssueRenderContext}>
    <div
      data-mc="issue-detail"
      data-status={issue.status}
      data-priority={issue.priority}
      data-view={isPeek ? "peek" : "page"}
      className="relative flex h-full min-w-0 flex-1 flex-col"
    >
        {/* In-page find bar — floats over the top-right of the content column
            (below the breadcrumb header), outside the scroll container so it
            stays put while the timeline scrolls and its own text isn't walked.
            z-30: must beat every sticky affordance pinned at the timeline's
            top-0 (comment headers z-10, resolve collapse bars z-20) — at equal
            z the later-in-DOM sticky bar paints over the find bar and orphans
            its close button (MUL-4414). When the right-edge thread rail is
            visible, step inside its strip so an open find bar never covers the
            topmost ticks. */}
        <AnimatePresence initial={false}>
          {find.open && (
            <FindBar
              key="find-bar"
              find={find}
              className={cn("absolute top-14 z-30", isMobile || isNarrowDesktopPane ? "right-4" : "right-10")}
            />
          )}
        </AnimatePresence>
        <BreadcrumbHeader
          className="@container/issue-header"
          leading={leadingAction}
          segments={breadcrumbSegments}
          leaf={
            inbox || isPeek ? (
              // On Inbox and peek surfaces the H1 title sits directly below the
              // header, so keep the leaf to a compact identifier link that opens
              // the full issue page (hover background, trailing arrow, tooltip).
              // Inbox also fades the title in once the H1 has scrolled completely
              // out of the scroll container.
              <TooltipHint
                label={isPeek ? peekOpenFullPageLabel : t(($) => $.detail.open_issue_page)}
                side="bottom"
              >
                <AppLink
                  href={paths.issueDetail(issueRouteRef(issue))}
                  aria-label={
                    isPeek
                      ? `${issue.identifier}: ${peekOpenFullPageLabel}`
                      : t(($) => $.detail.open_issue_page)
                  }
                  className={cn(
                    "group inline-flex min-w-0 max-w-full overflow-hidden items-center gap-1.5 rounded-md px-1.5 py-1 transition-colors hover:bg-accent",
                    inbox ? "@[28rem]/issue-header:-ml-1.5" : breadcrumbSegments.length > 0 && "-ml-1.5",
                  )}
                >
                  <span
                    className={cn(
                      "min-w-0 truncate font-medium tabular-nums text-foreground",
                      inboxScrolledPastTitle && "@[28rem]/issue-header:shrink-0",
                    )}
                  >
                    {issue.identifier}
                  </span>
                  <AnimatePresence initial={false}>
                    {inboxScrolledPastTitle && (
                      <motion.span
                        key="inbox-scrolled-title"
                        initial={reduceMotion ? false : { opacity: 0 }}
                        animate={{ opacity: 1 }}
                        exit={reduceMotion ? undefined : { opacity: 0 }}
                        transition={{
                          duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast,
                          ease: UI_EASE_OUT,
                        }}
                        className="min-w-0 truncate font-normal text-muted-foreground @max-[28rem]/issue-header:hidden"
                      >
                        {issue.title}
                      </motion.span>
                    )}
                  </AnimatePresence>
                  <ArrowUpRight
                    aria-hidden="true"
                    className={cn(
                      "size-3.5 shrink-0 text-muted-foreground opacity-0 transition-opacity group-hover:opacity-100 group-focus-visible:opacity-100",
                      !isPeek && "@max-[28rem]/issue-header:hidden",
                    )}
                  />
                </AppLink>
              </TooltipHint>
            ) : (
              // The header shares its line with the actions, so a long title is
              // cut off; hover (or focus) reveals it for the whole header width.
              // Below the trigger, since the header sits at the top of the page.
              <TruncatedTooltip content={headerLeafLabel} side="bottom">
                <AppLink
                  href={paths.issueDetail(issueRouteRef(issue))}
                  className="flex min-w-0 transition-opacity hover:opacity-80"
                >
                  <span className="truncate font-medium text-foreground">
                    {headerLeafLabel}
                  </span>
                </AppLink>
              </TruncatedTooltip>
            )
          }
          actions={
            <>
            {/* What is happening on the issue right now, left of the actions:
                who else has it open, then which agent is working. Each chip
                hides itself when there is nothing to say; the hairline before
                the actions shows only while one of them does. */}
            {!guest && (
              <div className="flex items-center gap-1 empty:hidden after:mx-1 after:h-4 after:w-px after:bg-border">
                {descLive && (
                  <IssuePresenceHeaderChip
                    collaborators={descPresence}
                    locate={descLive.locate}
                    watchCarets={descLive.watchCarets}
                    onJump={jumpToCollaborator}
                  />
                )}
                <IssueAgentHeaderChip issueId={id} onJumpToRun={jumpToRun} handoffRound={handoffRound} />
              </div>
            )}
            {/* On the standalone issue page, closing the properties sidebar
                moves status, assignee and quick actions into the header. On
                Inbox they live inline below the H1 title instead so the header
                stays dedicated to triage actions. */}
            {showHeaderIssueActions && (
              <div
                data-testid="issue-header-actions"
                className="flex min-w-0 items-center gap-0.5 after:ml-1.5 after:mr-1 after:h-4 after:w-px after:bg-border"
              >
                <IssueBarActions
                  issue={issue}
                  onUpdate={handleUpdateField}
                  onMarkDuplicate={actions.openMarkDuplicate}
                  isDuplicate={isDuplicateIssue(issue)}
                  container="issue-header"
                  side="bottom"
                />
              </div>
            )}
            {inboxBar ? (
              <div className="flex min-w-0 items-center gap-1 empty:hidden after:mx-1 after:h-4 after:w-px after:bg-border">
                {inboxBar}
              </div>
            ) : (
              <div className="flex min-w-0 items-center gap-1 empty:hidden after:mx-1 after:h-4 after:w-px after:bg-border">
                <IssueSnoozeBar issue={issue} />
              </div>
            )}
            {showDesktopOutline && isNarrowDesktopPane && (
              <ThreadOutlineButton
                threads={minimapThreads}
                description={minimapDescription}
                subIssues={minimapSubIssues}
                scrollContainerEl={scrollContainerEl}
                onJump={handleMinimapJump}
                onExpandHandoffs={handleExpandHandoffGroup}
                onJumpToBottom={jumpToLatest.jump}
                tailPending={timelineTailPending}
              />
            )}
            {!guest ? (
              <IssueDetailActionsDropdown
                issue={issue}
                locateInSidebar={!isPeek}
                align="end"
                // When a parent passes `onDelete`, we detect deletion via effect
                // above and skip navigation. Otherwise the modal takes us back
                // to the list we came from, falling back to all issues.
                onDeletedFallbackPath={onDelete ? undefined : paths.issues()}
                archivedInboxItemId={archivedInboxItemId}
                rowMenu={pageMenu.rowMenu}
                leadingItems={inbox?.menuItems?.()}
                trigger={
                  <IconButton
                    label={tCommon(($) => $.more_actions)}
                    tooltipSide="bottom"
                    className="text-muted-foreground"
                  >
                    <MoreHorizontal />
                  </IconButton>
                }
              />
            ) : (
              inbox?.guestMoreMenu?.()
            )}
            {isPeek ? (
              trailingActions
            ) : (
              <IconButton
                label={t(($) => $.detail.sidebar_tooltip)}
                shortcut={<ActionShortcutKeycaps action="toggleRightSidebar" />}
                tooltipSide="bottom"
                aria-expanded={sidebarOpen}
                data-sidebar-open={sidebarOpen ? "true" : "false"}
                variant="ghost"
                className={sidebarOpen ? "text-foreground" : "text-muted-foreground"}
                onClick={handleToggleSidebar}
              >
                <SidebarToggleIcon side="right" open={sidebarOpen} />
              </IconButton>
            )}
            </>
          }
        />

        {/* scrollbar-gutter both-edges: with classic (space-taking) scrollbars —
            macOS with a mouse or "always show", Windows, Linux — the global
            `scrollbar-width: thin` carves ~11px off the right side only, so the
            centered column reads 32px left vs 43px right (MUL-4404). Mirroring
            the gutter restores symmetry; overlay-scrollbar platforms reserve
            nothing and render unchanged. */}
        <div
          ref={attachScrollContainer}
          data-tab-scroll-root={isPeek ? undefined : scrollContainerKey}
          className="@container relative flex-1 overflow-y-auto [scrollbar-gutter:stable_both-edges]"
          onContextMenu={pageMenu.onContextMenu}
        >
        {/* Gutters: 32px is a comfortable reading margin on a desktop column
            but eats 16% of a 393px phone, so below `md` they drop to 12px.
            `max-md:pb-chat-launcher` reserves the launcher's corner at the end
            of the scroll: below `md` the composer is not pinned (see
            `useStickyComposer`), so it lands here — right where the launcher
            floats — once the reader scrolls to the bottom. */}
        <div
          className={cn(
            // The peek is already a narrow column, so it takes a tighter gutter
            // and never reaches the chat launcher's corner (see IssuePeekHost).
            isPeek
              ? "mx-auto w-full px-6 py-5"
              : cn(READING_COLUMN, ISSUE_READING_GUTTER, "py-[var(--space-lg,1.5rem)] max-md:pb-chat-launcher md:py-[var(--detail-page-padding-y,var(--space-xl,2rem))]"),
            // A sticky box only pins once the content overflows; on a short
            // issue the column fills the viewport so the composer still sits
            // at its bottom (see the spacer above the composer).
            stickyComposer && "flex min-h-full flex-col",
            // Deep links may still be scrolling. Keep the pinned composer
            // visible while masking only the content that can move.
            hideUnalignedLanding && (desktopPage && stickyComposer
              ? "[&>:not([data-sticky-composer])]:opacity-0"
              : "opacity-0"),
            !hideUnalignedLanding &&
              !reduceMotion &&
              activeInboxTransition &&
              (activeInboxTransition === "next"
                ? "animate-inbox-enter-next"
                : "animate-inbox-enter-prev"),
          )}
        >
          <IssueDuplicateBanner
            issue={issue}
            onUnmark={() =>
              handleUpdateField(
                { status: "todo" },
                { onSuccess: () => toast.success(t(($) => $.duplicates.unmark_toast)) },
              )
            }
          />
          <IssueStandbyBanner issue={issue} guest={guest} />
          <div id={descriptionSectionId}>
          <div ref={titleContainerRef} data-mc="issue-title">
          {guest && <div className={cn("w-full leading-snug", titleSizeClass)}>{issue.title}</div>}
          {!guest && titleLazy.active && (
            <div className={titleLazy.ready ? undefined : "hidden"}>
              <TitleEditor
                key={`title-${id}-${titleResetToken}`}
                ref={titleEditorRef}
                defaultValue={titleConflictDraft ?? issue.title}
                placeholder={t(($) => $.detail.title_placeholder)}
                className={cn("w-full leading-snug", titleSizeClass)}
                onReady={titleLazy.onReady}
                onExternalValueAdopted={(value) => {
                  if (titleConflictDraft === null) {
                    const pending = pendingTitleSaveRef.current;
                    // Trimming on blur can make our optimistic cache echo
                    // replace the editor text while this save still owns it.
                    if (pending?.issueId === id &&
                        pending.generation === titleSaveGenerationRef.current &&
                        pending.title === value) return;
                    pendingTitleSaveRef.current = null;
                    titleSaveGenerationRef.current += 1;
                    titleBaseRef.current = value;
                  }
                }}
                onBlur={(value) => {
                  const trimmed = value.trim();
                  if (trimmed && trimmed !== issue.title) {
                    const titleBase = titleBaseRef.current;
                    const generation = ++titleSaveGenerationRef.current;
                    pendingTitleSaveRef.current = { issueId: id, generation, title: trimmed };
                    handleUpdateField({
                      title: trimmed,
                      title_base: titleBase,
                    }, {
                      onSuccess: (serverIssue) => {
                        if (titleSaveGenerationRef.current !== generation) return;
                        pendingTitleSaveRef.current = null;
                        setTitleConflictDraft(null);
                        titleBaseRef.current = serverIssue.title;
                      },
                      onError: (error) => {
                        if (titleSaveGenerationRef.current !== generation) return;
                        pendingTitleSaveRef.current = null;
                        if (errorCode(error) === "revision_conflict") {
                          titleSaveGenerationRef.current += 1;
                          setTitleConflictDraft(trimmed);
                        }
                      },
                    });
                  }
                }}
              />
            </div>
          )}
          {!guest && !titleLazy.ready && (
            <div
              role="button"
              tabIndex={0}
              className={cn("w-full cursor-text leading-snug", titleSizeClass)}
              onClick={(e) => {
                // A drag-selection (copying the title) must not summon the editor.
                const sel = window.getSelection();
                if (sel && !sel.isCollapsed) return;
                titleBaseRef.current = issue.title;
                titleSaveGenerationRef.current += 1;
                pendingTitleSaveRef.current = null;
                titleLazy.activate({ x: e.clientX, y: e.clientY });
              }}
              onKeyDown={(e) => {
                if (e.key === "Enter" || e.key === " ") {
                  e.preventDefault();
                  titleBaseRef.current = issue.title;
                  titleSaveGenerationRef.current += 1;
                  pendingTitleSaveRef.current = null;
                  titleLazy.activate();
                }
              }}
            >
              {issue.title}
            </div>
          )}
          </div>
          {titleConflictDraft !== null ? (
            <RevisionConflictCompare
              className="mt-2"
              title={t(($) => $.revision.compare_title)}
              serverLabel={t(($) => $.revision.server_version)}
              localLabel={t(($) => $.revision.local_version)}
              serverValue={issue.title}
              localValue={titleConflictDraft}
              serverAction={(
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  onClick={() => {
                    // Local-only: the server already holds this title, so
                    // discarding writes nothing. The remount is what puts it
                    // back into the editor (see titleResetToken).
                    setTitleConflictDraft(null);
                    titleSaveGenerationRef.current += 1;
                    pendingTitleSaveRef.current = null;
                    titleBaseRef.current = issue.title;
                    setTitleResetToken((token) => token + 1);
                  }}
                >
                  {t(($) => $.revision.use_server)}
                </Button>
              )}
              localAction={(
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  onClick={() => {
                    const draft = titleConflictDraft.trim();
                    if (!draft) return;
                    const generation = ++titleSaveGenerationRef.current;
                    pendingTitleSaveRef.current = null;
                    handleUpdateField(
                      { title: draft, title_base: issue.title },
                      {
                        onSuccess: (serverIssue) => {
                          if (titleSaveGenerationRef.current !== generation) return;
                          setTitleConflictDraft(null);
                          titleBaseRef.current = serverIssue.title;
                        },
                      },
                    );
                  }}
                >
                  {t(($) => $.revision.keep_local)}
                </Button>
              )}
            />
          ) : null}

          {showInboxInlineMeta && (
            <div
              data-testid="inbox-inline-meta"
              className="-ml-2 mt-2 flex flex-wrap items-center gap-0.5"
            >
              <InboxIssueActions
                issue={issue}
                onUpdate={handleUpdateField}
                onMarkDuplicate={actions.openMarkDuplicate}
                isDuplicate={isDuplicateIssue(issue)}
                container="inbox-inline"
              />
              {breadcrumbProject && (
                <AppLink
                  href={paths.projectDetail(breadcrumbProject.id)}
                  className="inline-flex h-7 max-w-48 items-center gap-1.5 rounded-md px-2 text-caption text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
                >
                  <ProjectIcon project={breadcrumbProject} size="sm" />
                  <span className="truncate">{breadcrumbProject.title}</span>
                </AppLink>
              )}
            </div>
          )}

          {parentIssue && !issue.source_context && (
            <AppLink
              href={paths.issueDetail(issueRouteRef(parentIssue))}
              className="mt-2 inline-flex max-w-full items-center gap-1.5 text-label text-muted-foreground hover:text-foreground transition-colors group/parent"
            >
              <span className="shrink-0">{t(($) => $.detail.sub_issue_of)}</span>
              <StatusIcon
                  status={parentIssue.status}
                  color={resolveStatusColor(parentIssue.status)}
                  icon={resolveStatusIcon(parentIssue.status)}
                  category={issueStatusCategory(parentIssue) ?? undefined}
                  className="h-3.5 w-3.5 shrink-0"
                />
              <span className="tabular-nums shrink-0">{parentIssue.identifier}</span>
              <span className="truncate group-hover/parent:text-foreground">
                {parentIssue.title}
              </span>
              {parentChildIssues.length > 0 && (() => {
                const done = parentChildIssues.filter((c) => issueBehavesAs(c, "done")).length;
                return (
                  <Badge variant="neutral" size="sm" className="ml-1 gap-1 bg-muted/60">
                    <ProgressRing done={done} total={parentChildIssues.length} size={11} animated={parentChildCountKnown} />
                    <span>
                      {done}/{parentChildIssues.length}
                    </span>
                  </Badge>
                );
              })()}
            </AppLink>
          )}

          {isPeek && (
            <div className="mt-3">
              <IssuePropertyPills
                issue={issue}
                onUpdate={handleUpdateField}
                onMarkDuplicate={actions.openMarkDuplicate}
                isDuplicate={isDuplicateIssue(issue)}
              />
            </div>
          )}

          {issue.source_context && (
            <SourceContextBadge
              context={issue.source_context}
              parentIssue={parentIssue}
              parentProgress={parentChildIssues.length > 0
                ? {
                    done: parentChildIssues.filter((child) => issueBehavesAs(child, "done")).length,
                    total: parentChildIssues.length,
                  }
                : undefined}
              refetchIssue={async () => {
                const result = await refetchIssue();
                return result.isError ? null : result.data;
              }}
            />
          )}

          {(() => {
            const descriptionBody = (
              <div
                {...(guest ? {} : descDropZoneProps)}
                {...descriptionAnnotations.captureProps}
                ref={descriptionAnnotations.cardRef}
                className={cn("relative rounded-lg", !issue.autopilot_origin && "mt-5")}
                onFocusCapture={() => {
                  if (!descriptionEditingRef.current) {
                    descriptionEditingRef.current = true;
                  }
                  if (!showLiveDesc) setDescSoloHeld(true);
                }}
                onBlurCapture={(event) => {
                  if (!event.currentTarget.contains(event.relatedTarget)) {
                    descriptionEditingRef.current = false;
                    setDescSoloHeld(false);
                  }
                }}
              >
                {descriptionAnnotations.popup}
                <IssuePeekAnchorScope scope="description">
                <div ref={descContentRef} data-comment-content={descriptionSourceId}>
                  {guest ? (
                    <ReadonlyContent
                      content={issue.description ?? ""}
                      attachments={descEditorAttachments}
                      attachmentsLoading={issueAttachmentsLoading}
                    />
                  ) : (
                  <>
                  {descLive?.ready && (
                    <div hidden={!showLiveDesc}>
                      <ContentEditor
                        ref={showLiveDesc ? descEditorRef : undefined}
                        key={`${id}:${descLive.generation}`}
                        collaboration={descLive.collaboration}
                        onReady={() => setDescLiveReadyFor(descLive.generation)}
                        placeholder={t(($) => $.detail.desc_placeholder)}
                        enableSlashCommands
                        slashCommandMode="blocks"
                        showBlockHandles={!isPeek}
                        onUploadFile={handleDescriptionUpload}
                        currentIssueId={id}
                        selectionAction={descriptionSelectionAction}
                        attachments={descEditorAttachments}
                        attachmentsLoading={issueAttachmentsLoading}
                      />
                    </div>
                  )}
                  {!showLiveDesc && (
                  <ContentEditor
                    ref={descEditorRef}
                    key={id}
                    value={issue.description ?? ""}
                    placeholder={t(($) => $.detail.desc_placeholder)}
                    enableSlashCommands
                    slashCommandMode="blocks"
                    showBlockHandles={!isPeek}
                    onUpdate={(md, baseMarkdown) => {
                      // Bind any pending uploads still referenced in the markdown
                      // so they appear in `issueAttachments` after refresh and the
                      // editor's text/code preview keeps working past reload.
                      //
                      // Match with `contentReferencesAttachment`, NOT `md.includes(a.url)`:
                      // the editor persists the durable `markdownLink`
                      // (`/api/attachments/<id>/download` / `markdown_url`) into the
                      // body, never the raw storage `a.url`. A bare `md.includes(a.url)`
                      // therefore never matches, so the upload is never linked via
                      // `attachment_ids`. After reload it's absent from
                      // `issueAttachments`, the renderer can't resolve it to a
                      // freshly-signed `download_url`, and the persisted auth-gated
                      // download endpoint fails to load as a native <img> on clients
                      // whose origin isn't the API host (Desktop/Electron, mobile
                      // webview) — while still working on web via the cookie/proxy.
                      // This mirrors the comment/reply/chat composers, which already
                      // bind via `contentReferencesAttachment` (MUL-3130 / MUL-3192).
                      const ids = descPendingAttachmentsRef.current
                        .filter((a) => contentReferencesAttachment(md, a))
                        .map((a) => a.id);
                      queueDescriptionSave({
                        markdown: md,
                        baseMarkdown,
                        attachmentIds: ids,
                      });
                    }}
                    onUploadFile={handleDescriptionUpload}
                    debounceMs={1500}
                    // Closing the issue modal must save what the user last saw —
                    // without the flush, a paste followed by a quick close loses
                    // the image markdown and its attachment_ids bind (MUL-3254).
                    flushPendingOnUnmount
                    currentIssueId={id}
                    selectionAction={descriptionSelectionAction}
                    attachments={descEditorAttachments}
                    attachmentsLoading={issueAttachmentsLoading}
                  />
                  )}
                  </>
                  )}
                </div>
                </IssuePeekAnchorScope>
                {descStorageRefusal && (
                  <StorageLimitNotice
                    refusal={descStorageRefusal}
                    onDismiss={dismissDescStorageRefusal}
                    onRetry={(file) => descEditorRef.current?.uploadFile(file)}
                    className="mt-2"
                  />
                )}

                <div className="flex items-center gap-1 mt-3">
                  <ReactionBar
                    reactions={issueReactions}
                    currentUserId={user?.id}
                    onToggle={handleToggleIssueReaction}
                    getActorName={getActorName}
                  />
                  {!guest && (
                    <FileUploadButton
                      size="sm"
                      multiple
                      onSelect={(file) => descEditorRef.current?.uploadFile(file)}
                    />
                  )}
                </div>
                {descDragOver && <FileDropOverlay />}
              </div>
            );

            return issue.autopilot_origin ? (
              <AutopilotDescriptionBlock
                origin={issue.autopilot_origin}
                description={issue.description}
                expanded={autopilotDescExpanded}
                instantReveal={autopilotDescInstantReveal}
                onExpandedChange={handleAutopilotDescExpandedChange}
                collapseRevealId={descriptionSourceId}
                showAutopilotLink={!guest}
              >
                {descriptionBody}
              </AutopilotDescriptionBlock>
            ) : (
              descriptionBody
            );
          })()}

          </div>

          {/* Sub-issues — Linear-style */}
          {childIssues.length === 0 && !guest && (
            <div className="mt-6">
              <button
                type="button"
                className="inline-flex items-center gap-1.5 text-label text-muted-foreground hover:text-foreground transition-colors"
                onClick={() => actions.openCreateSubIssue()}
              >
                <Plus className="h-3.5 w-3.5" />
                <span>{t(($) => $.detail.add_sub_issues)}</span>
              </button>
            </div>
          )}
          {childIssues.length > 0 && (() => {
            return (
              // Provider hosts the shared right-click actions menu the rows
              // delegate to (one singleton menu, not one per row).
              <IssueContextMenuProvider>
              <IssueSurfaceSelectionProvider selection={subIssueSelection}>
              <div ref={subIssuesSectionRef} id={subIssuesSectionId} className="mt-10 group/sub-issues">
                {/* Header */}
                <div className="flex items-center gap-2 mb-2">
                  <button
                    type="button"
                    onClick={() => setSubIssuesCollapsed((v) => !v)}
                    className="flex shrink-0 items-center gap-1.5 whitespace-nowrap text-body font-medium text-foreground hover:text-foreground/80 transition-colors motion-reduce:transition-none"
                  >
                    <ChevronDown
                      className={cn(
                        "h-3.5 w-3.5 shrink-0 text-muted-foreground transition-transform duration-150 ease-ui-out motion-reduce:transition-none",
                        subIssuesCollapsed && "-rotate-90",
                      )}
                    />
                    <span>{t(($) => $.detail.sub_issues_label)}</span>
                  </button>
                  <div className="inline-flex shrink-0 items-center gap-1.5 rounded-full bg-muted/60 px-2 py-0.5">
                    <ProgressRing done={doneChildCount} total={childIssues.length} size={11} animated={childCountKnown} />
                    <span className="text-micro text-muted-foreground tabular-nums font-medium">
                      {doneChildCount}/{childIssues.length}
                    </span>
                  </div>
                  {/* issue.id, not the route param — the endpoint takes a
                      UUID and the route may carry a human-readable id. */}
                  {!guest && <SubIssuesAgentWorkingChip parentIssueId={issue.id} />}
                  {!guest && <Checkbox
                    checked={allChildrenSelected}
                    indeterminate={someChildrenSelected && !allChildrenSelected}
                    onCheckedChange={handleToggleSelectAllChildren}
                    aria-label={t(($) => $.detail.select_all_sub_issues_aria)}
                    className={cn(
                      "ml-1 cursor-pointer transition-[opacity,color,background-color,border-color] duration-100 motion-reduce:transition-none",
                      someChildrenSelected
                        ? "opacity-100"
                        : "opacity-0 group-hover/sub-issues:opacity-100 focus-visible:opacity-100",
                    )}
                  />}
                  {!guest && !issueClosed && (
                    <span className="ml-1 flex min-w-0 items-center gap-0.5 empty:hidden">
                      <SystemWakeupChips workspaceId={wsId} issueId={issue.id} issueStatus={issue.status} />
                    </span>
                  )}
                  <div className="ml-auto flex shrink-0 items-center gap-0.5">
                    <Tooltip>
                      <TooltipTrigger
                        render={
                          <button
                            type="button"
                            className="inline-flex h-7 w-7 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground transition-colors motion-reduce:transition-none"
                            onClick={() => setTreeOpen(true)}
                            aria-label={t(($) => $.detail.task_tree_view)}
                          >
                            <ListTree className="h-3.5 w-3.5" />
                          </button>
                        }
                      />
                      <TooltipContent side="bottom">{t(($) => $.detail.task_tree_view)}</TooltipContent>
                    </Tooltip>
                    <SubIssueDisplayPopover workspaceProperties={activeWorkspaceProperties} />
                    {!guest && <Tooltip>
                      <TooltipTrigger
                        render={
                          <button
                            type="button"
                            className="inline-flex h-7 w-7 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground transition-colors"
                            onClick={() => actions.openCreateSubIssue()}
                            aria-label={t(($) => $.detail.add_sub_issue_aria)}
                          >
                            <Plus className="h-4 w-4" />
                          </button>
                        }
                      />
                      <TooltipContent side="bottom">{t(($) => $.detail.add_sub_issue_tooltip)}</TooltipContent>
                    </Tooltip>}
                  </div>
                </div>

                {/* Inline batch toolbar — appears next to the rows when
                    selections exist, instead of as a far-away fixed bar. */}
                {!guest && (
                  <BatchActionToolbar
                    issues={childIssues}
                    placement="inline"
                    clearSelectionOnApply
                  />
                )}

                {/* List */}
                <IssueSidebarCollapsible open={!subIssuesCollapsed}>
                  {(() => {
                    const groups = groupSubIssuesByStage(childIssues);
                    const staged = childIssues.some((c) => c.stage != null);
                    // Keep real interactive rows through at least one viewport.
                    // On a pixel restore the first visible row can be anywhere.
                    const deferRows = opensOnComment && landingChromeHeld;
                    const firstScreen = deferRows
                      ? 0
                      : desktopPage && landingChromeHeld && !restoredScrollTop
                        ? Math.ceil(window.innerHeight / 36)
                        : Infinity;
                    return (
                      <div
                        ref={deferRows ? deferredChildrenRef : undefined}
                        className="overflow-hidden rounded-lg border bg-card/30 divide-y divide-border/60"
                      >
                        {groups.map(({ stage: groupStage, items }, groupIndex) => (
                          <Fragment key={groupStage ?? "unstaged"}>
                            {staged && (
                              <div className="bg-muted/40 px-3 py-1 text-micro font-medium uppercase tracking-wider text-muted-foreground">
                                {groupStage == null
                                  ? t(($) => $.stage.none)
                                  : t(($) => $.stage.value, { n: groupStage })}
                              </div>
                            )}
                            {items.slice(0, firstScreen).map((child) => (
                              <SubIssueRow
                                key={child.id}
                                child={child}
                                childProgress={subIssueProgress?.get(child.id)}
                                rowProps={subIssueRowProps}
                                customProperties={subIssueCustomProps}
                                guest={guest}
                              />
                            ))}
                            {items.length > firstScreen && (
                              // Each 36px row has a divider except the last in the list.
                              <div
                                aria-hidden
                                style={{ height: 37 * (items.length - firstScreen) - (groupIndex === groups.length - 1 ? 1 : 0) }}
                              />
                            )}
                          </Fragment>
                        ))}
                      </div>
                    );
                  })()}
                </IssueSidebarCollapsible>
              </div>
              </IssueSurfaceSelectionProvider>
              </IssueContextMenuProvider>
            );
          })()}

          <div className="my-[var(--detail-section-gap,2rem)] border-t" />

          {/* Activity / Comments */}
          <div data-mc="issue-activity" data-comment-images={commentImageLayout}>
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap items-center gap-2.5">
                <h2 className="text-title-sm font-semibold">{t(($) => $.detail.activity_section)}</h2>
                {showTimelineFilter && (
                  <div
                    role="tablist"
                    aria-label={t(($) => $.timeline.filter_label)}
                    data-timeline-filter
                    className="inline-flex items-center gap-0.5 rounded-md bg-muted p-0.5"
                  >
                    {(
                      [
                        { value: "all" as const, label: t(($) => $.timeline.filter_all), count: null },
                        { value: "comments" as const, label: t(($) => $.timeline.filter_comments), count: discussionCount },
                        { value: "activity" as const, label: t(($) => $.timeline.filter_activity), count: activityTabCount },
                      ] as const
                    ).map((tab) => {
                      const active = effectiveTimelineFilter === tab.value;
                      return (
                        <button
                          key={tab.value}
                          type="button"
                          role="tab"
                          aria-selected={active}
                          onClick={() => handleTimelineFilterChange(tab.value)}
                          className={cn(
                            "inline-flex items-center gap-1 whitespace-nowrap rounded-sm px-2 py-0.5 text-caption font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
                            active
                              ? "bg-surface text-foreground shadow-surface"
                              : "text-muted-foreground hover:text-foreground",
                          )}
                        >
                          <span>{tab.label}</span>
                          {tab.count !== null && (
                            <span className="text-micro tabular-nums text-muted-foreground">
                              {tab.count}
                            </span>
                          )}
                        </button>
                      );
                    })}
                  </div>
                )}
              </div>
              <div className="flex items-center gap-2">
                {effectiveTimelineFilter !== "activity" &&
                  autoFoldAgentHandoffs &&
                  handoffFoldIndex.allFoldableIds.length > 0 && (
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      data-handoff-toggle-all=""
                      onClick={() => {
                        if (handoffFoldIndex.foldedNowCount === 0) {
                          collapseAllHandoffs(id);
                        } else {
                          expandAllHandoffs(id, handoffFoldIndex.allFoldableIds);
                        }
                      }}
                      className="h-7 gap-1.5 px-2 text-caption text-muted-foreground hover:text-foreground"
                    >
                      <VisibilityToggleIcon visible={handoffFoldIndex.foldedNowCount === 0} className="size-3.5" />
                      <span>
                        {handoffFoldIndex.foldedNowCount === 0
                          ? t(($) => $.comment.handoff_fold.hide_all)
                          : handoffFoldIndex.foldedNowCount < handoffFoldIndex.allFoldableIds.length
                            ? t(($) => $.comment.handoff_fold.show_remaining, {
                                count: handoffFoldIndex.foldedNowCount,
                              })
                            : t(($) => $.comment.handoff_fold.show_all, {
                                count: handoffFoldIndex.foldedNowCount,
                              })}
                      </span>
                    </Button>
                  )}
                {/* A delegated subscription is one the user never opted into
                    by hand — their agent created this issue for them. Saying
                    so is what keeps it from reading as the product quietly
                    adding them to things (MUL-5483). The server's delivery
                    tier decides it: a project watcher's delegated row still
                    gets every event (MUL-9360). */}
                {isSubscribed && subscriptionDelivery === "delegated" && (
                  <Tooltip>
                    {/* Quiet surface, not plain body text: this is metadata
                        explaining a state, and must not read as a second
                        action sitting next to Unsubscribe. Uses the shared
                        caption role rather than an ad-hoc size (MUL-5451). */}
                    <TooltipTrigger className="cursor-default rounded-full bg-muted px-2 py-0.5 text-caption text-muted-foreground">
                      {t(($) => $.detail.delegated_subscription_badge)}
                    </TooltipTrigger>
                    <TooltipContent side="top" className="max-w-64">
                      {t(($) => $.detail.delegated_subscription_hint)}
                    </TooltipContent>
                  </Tooltip>
                )}
                {isSubscribed && (
                  <KeyUpdatesSubscriptionBadge
                    delivery={subscriptionDelivery}
                    pending={togglePending}
                    onFollowAll={followAllActivity}
                  />
                )}
                {/* Inherited from the project: say so, and that leaving
                    here only covers this issue, so Unsubscribe is not read as
                    leaving the whole project. */}
                {isSubscribed && subscriptionReason === "project" && (
                  <Tooltip>
                    <TooltipTrigger className="cursor-default rounded-full bg-muted px-2 py-0.5 text-caption text-muted-foreground">
                      {t(($) => $.detail.project_subscription_badge)}
                    </TooltipTrigger>
                    <TooltipContent side="top" className="max-w-64">
                      {t(($) => $.detail.project_subscription_hint)}
                    </TooltipContent>
                  </Tooltip>
                )}
                {/* Nothing until the subscribers query resolves: the default
                    empty list reads as "not subscribed" for everyone, so
                    rendering it flashes Subscribe at someone who is already
                    subscribed, and a click landing in that window sends a
                    subscribe instead of the unsubscribe they meant. An
                    unresolved state is better shown as no control than as the
                    wrong one (MUL-5714). */}
                {subscriptionKnown &&
                  (!isSubscribed || (childCountKnown && childIssues.length === 0) ? (
                    /* One button, no menu, when there is nothing for the
                       subtree option to cover. This is the root-only path
                       (opt_out_scope='issue'), NOT the subtree one: even at
                       zero children the two are different server writes,
                       because a subtree tombstone also keeps FUTURE children
                       from re-subscribing the user
                       (server/pkg/db/queries/subscriber.sql). Declining one
                       issue must not silently opt someone out of a tree that
                       does not exist yet. While the child count is unknown we
                       keep the menu below — it never picks a scope for the
                       user. */
                    <button
                      type="button"
                      onClick={handleToggleSubscribe}
                      disabled={togglePending || !user?.id}
                      className={SUBSCRIPTION_ACTION_CLASS}
                    >
                      {isSubscribed
                        ? t(($) => $.detail.unsubscribe)
                        : t(($) => $.detail.subscribe)}
                    </button>
                  ) : (
                    <DropdownMenu>
                      <DropdownMenuTrigger
                        disabled={togglePending || subtreePending || !user?.id}
                        className={SUBSCRIPTION_ACTION_CLASS}
                      >
                        {t(($) => $.detail.unsubscribe)}
                      </DropdownMenuTrigger>
                      {/* onClick, not onSelect: Base UI's Menu.Item exposes no
                          onSelect (that is the Radix spelling), and because its
                          props extend the full div attribute set, an onSelect
                          typechecks and silently lands on the DOM node as the
                          native text-selection event — the handler never runs
                          (MUL-5710). */}
                      <DropdownMenuContent align="end">
                        <DropdownMenuItem
                          onClick={handleToggleSubscribe}
                          disabled={togglePending}
                        >
                          {t(($) => $.detail.unsubscribe_this)}
                        </DropdownMenuItem>
                        <DropdownMenuItem
                          onClick={handleUnsubscribeSubtree}
                          disabled={subtreePending}
                        >
                          {t(($) => $.detail.unsubscribe_subtree)}
                        </DropdownMenuItem>
                      </DropdownMenuContent>
                    </DropdownMenu>
                  ))}
                {/* A guest sees who follows the issue but changes only its own
                    subscription; the server refuses the rest. */}
                {guest ? (
                  subscribers.length > 0 && <SubscriberAvatars subscribers={subscribers} />
                ) : (
                  <Popover>
                    <PopoverTrigger className="cursor-pointer hover:opacity-80 transition-opacity">
                      {subscribers.length > 0 ? (
                        <SubscriberAvatars subscribers={subscribers} />
                      ) : (
                        <span className="flex items-center justify-center h-6 w-6 rounded-full border border-dashed border-muted-foreground/30 text-muted-foreground">
                          <Users className="h-3 w-3" />
                        </span>
                      )}
                    </PopoverTrigger>
                    <SubscriberPopoverContent
                      members={members}
                      agents={agents}
                      subscribers={subscribers}
                      toggleSubscriber={toggleSubscriber}
                      togglesDisabled={
                        !subscriptionKnown || togglePending || !user?.id
                      }
                      t={t}
                    />
                  </Popover>
                )}
              </div>
            </div>

            <PinnedComments comments={pinnedComments} onJump={jumpToPinnedComment} />

            <LocalDirectoryHint
              projectId={issue.project_id}
              assignedAgent={issue.assignee_type === "agent"
                ? agents.find((agent) => agent.id === issue.assignee_id) ?? null
                : undefined}
            />

            {/* The "agent is working" live signal now lives in the header
                (IssueAgentHeaderChip) so it stays in one fixed place and
                doesn't compete with sticky banners in this content column.
                The per-task timeline + past runs live in the right panel
                via ExecutionLogSection. */}

            {/* Timeline entries — virtualized via react-virtuoso to keep
                first-paint cost O(viewport) instead of O(N). On a 500-comment
                issue the unvirtualized .map froze the page for several
                seconds (markdown parse + lowlight code highlight runs per
                CommentCard on mount).

                customScrollParent guard: callback ref populates after the
                first commit. Without this null guard Virtuoso falls back to
                its own scroller, grabs 0 height inside overflow-y-auto, and
                miscomputes total-height on first paint. */}
            {timelineError && (
              <div role="alert" className="mt-4 flex items-center gap-2 text-body">
                <span className="text-destructive">{t(($) => $.timeline.load_failed)}</span>
                <Button
                  variant="outline"
                  size="sm"
                  disabled={timelineFetching}
                  aria-busy={timelineFetching}
                  onClick={() => void refetchTimeline()}
                >
                  {t(($) => $.detail.load_retry)}
                </Button>
              </div>
            )}
            {timelineLoading && timelineView.groups.length === 0 ? (
              <TimelineSkeleton />
            ) : (
              !scrollContainerEl ? (
                // Skeleton while the callback ref populates so the gap
                // between IssueDetail mount and Virtuoso mount doesn't
                // flash empty.
                <TimelineSkeleton />
              ) : (
                <ImageThumbnailsProvider enabled={commentImageLayout === "thumbnails"}>
                  <OpenQuestionVisibilityProvider value={offscreenOpenQuestion.registerCard}>
                  <div ref={virtualTimelineRef} className="mt-4" data-activity-stream={effectiveTimelineFilter === "activity" || undefined}>
                    <Virtuoso
                      key={timelineKey}
                      ref={virtuosoRef}
                      customScrollParent={scrollContainerEl}
                      data={items}
                      heightEstimates={timelineHeightEstimates}
                      increaseViewportBy={timelineOverscan}
                      totalListHeightChanged={handleTimelineHeightChange}
                      rangeChanged={handleTimelineRangeChanged}
                      computeItemKey={(_i, item) =>
                        `${item.kind}:${item.kind === "run" ? item.run.task.id : item.kind === "comment" ? stableCommentKey(item.id) : item.id}`
                      }
                      // Also load-bearing for long threads: keepThreadRowAnchored
                      // corrects after Virtuoso's resize handling in the same frame.
                      skipAnimationFrameInResizeObserver
                      // followOutput intentionally NOT set. Virtuoso treats
                      // it as a sticky "is at bottom" flag and resets
                      // scrollTop to maxScrollTop on every height-change
                      // tick — issue-detail is document-shaped, not chat.
                      itemContent={renderItem}
                    />
                  </div>
                  </OpenQuestionVisibilityProvider>
                </ImageThumbnailsProvider>
              )
            )}

          </div>

          {/* Bottom comment input — no avatar, full width. Direct child of
              the content column (not the Activity section): a sticky box
              can't leave its containing block, and the Activity div only
              spans the timeline — at column level `sticky bottom-0` can pin
              the composer across the whole scroll range.

              Sticky treatment, bottom edge: opaque bg-background
              under/around the card (its rounded
              corners would otherwise leak scrolled text), a 16px gradient
              fade above (exactly the mt-4 gap, so at rest it sits over the
              page background and is invisible), and pb-4 so the card floats
              off the viewport edge. The negative bottom margin swallows the
              column's whole bottom padding, so pb-4 is the only gap below the
              card at the end of the scroll too — any padding left under a
              sticky box lifts it off its pinned spot over the last stretch
              of scroll. */}
          {/* The composer dock: "Jump to latest" (MUL-8324, MUL-8951) floats
              at the right edge just above the composer's top edge. With the
              sticky composer it rides the composer itself; without it, it rides
              a zero-height sticky anchor just above the composer, clear of a
              phone's chat launcher. */}
          <IssueAppRequests issueId={id} highlightId={highlightAppRequestId} highlightToken={highlightRequestToken} />
          {stickyComposer ? (
            <div aria-hidden className="grow" />
          ) : (
            <div className="sticky bottom-6 z-10 h-0 max-md:above-chat-launcher">
              <ComposerDock className="bottom-0" question={openQuestionDockPill} jump={jumpToLatestButton} />
            </div>
          )}
          <div
            ref={attachComposer}
            data-issue-composer=""
            data-sticky-composer={stickyComposer || undefined}
            data-comment-images={commentImageLayout}
            className={cn(
              "mt-4",
              stickyComposer &&
                "sticky bottom-0 z-10 bg-background pb-4 before:pointer-events-none before:absolute before:inset-x-0 before:bottom-full before:h-4 before:bg-gradient-to-t before:from-background before:to-transparent",
              // Mirrors the column's bottom padding; the composer is never sticky below `md`.
              stickyComposer && (isPeek ? "-mb-5" : "-mb-[var(--detail-page-padding-y,var(--space-xl,2rem))]"),
            )}
          >
            {/* key={id}: web's /issues/[id] route doesn't remount on
                issueId change, so without an explicit key the editor
                keeps the previous issue's in-memory content and the
                next keystroke would flush it into the new issue's
                draft key. */}
            {stickyComposer && (
              <ComposerDock className="bottom-full mb-3" question={openQuestionDockPill} jump={jumpToLatestButton} />
            )}
            {(desktopPage || !landingChromeHeld) && (
              <ReplyComposer reply={isPeek ? null : imageReply}>
                <CommentInput
                  key={id}
                  issueId={id}
                  onSubmit={handleSubmitComment}
                  optimistic
                  onOptimisticSend={() => {
                    imageReply.dismiss.current?.();
                    const latest = usePendingCommentsStore.getState().byIssue[id]?.at(-1);
                    if (latest) scrollToTimelineBottom(latest.clientId);
                  }}
                  annotationComposer={descriptionAnnotations.composer}
                  onAccepted={handleOptimisticCommentAccepted}
                  onEditAnnotation={(annotationId) => descriptionAnnotations.editAnnotation(annotationId, true)}
                />
              </ReplyComposer>
            )}
          </div>
        </div>
        </div>

        {/* Thread quick-jump rail — rides the scroll container's right edge,
            next to the scrollbar, where the pointer already is while
            scrolling (MUL-4522). right-3 (12px) clears a classic scrollbar's
            10px track on one side, and the 18px hit strip / peak wave stays
            within 12–30px of the panel edge — leaving 10px resting and 4px
            active clearance against the reading column's 34px symmetric visual
            margin in both classic and overlay scrollbar modes. Below `@xl`
            (576px) the rail hides and yields to `ThreadOutlineButton` in the
            header so narrow split panes stay symmetrically compact. */}
        {showDesktopOutline && !isNarrowDesktopPane && (
          <ThreadMinimap
            threads={minimapThreads}
            description={minimapDescription}
            subIssues={minimapSubIssues}
            scrollContainerEl={scrollContainerEl}
            onJump={handleMinimapJump}
            onExpandHandoffs={handleExpandHandoffGroup}
            onJumpToBottom={jumpToLatest.jump}
            tailPending={timelineTailPending}
            className="absolute bottom-0 right-3 top-12"
          />
        )}
      </div>
    </CurrentIssueRenderContextProvider>
  );

  // Hosts the one viewer this issue's files page through — see
  // PreviewSequenceProvider. Wraps the column and the sidebar, so the
  // description's files, the timeline's and the sidebar's deliverables all
  // open into one sequence. The versions provider lets each comment's file
  // cards mark a re-uploaded file `v2`.
  const withPreview = (layout: ReactNode) => (
    <ImageReplyContext value={isPeek ? null : {
      ...imageReply,
      issue: issue.identifier,
      focus: () => composerFocusFor(id)?.(),
    }}>
      <PreviewSequenceProvider
        items={previewSequence}
        scope={issueId}
        editableBlockId={DESCRIPTION_BLOCK_ID}
        fullscreen={overview.open || !!openDeliverable}
        dock={isPeek ? undefined : dock}
        describeItem={describeDeliverable}
        onOpenOverview={openOverviewFromViewer}
        onOpened={deliverableLink.onViewerOpened}
        onClosed={deliverableLink.onViewerClosed}
      >
        <AttachmentVersionsProvider files={deliverableFiles}>{layout}</AttachmentVersionsProvider>
        {openDeliverable && (
          <OpenDeliverableOnLoad
            name={openDeliverable}
            files={deliverableFiles}
            read={deliverableLinkRead}
            onOpenedInViewer={deliverableLink.onOpenedInViewer}
            onDone={onDeliverableLinkDoneStable}
          />
        )}
        <DeliverablesOverview
          open={overview.open}
          onClose={closeOverview}
          returnKey={overview.returnKey}
          identifier={issue.identifier}
          files={deliverableFiles}
          commentById={commentById}
          onLocate={locateOrigin}
          onCopyLink={copyDeliverableLink}
        />
        <IssueTreeDialog
          wsId={wsId}
          issueId={id}
          rootIdentifierHint={parentIssue?.identifier ?? issue.identifier}
          open={treeOpen}
          onOpenChange={setTreeOpen}
        />
      </PreviewSequenceProvider>
    </ImageReplyContext>
  );

  // The peek has no room for the properties sidebar: its core properties are
  // the pills under the title, and the rest is one click away on the page.
  if (isPeek) {
    return withPreview(<div className="flex flex-1 min-h-0">{detailContent}</div>);
  }

  if (isMobile) {
    return withPreview(
      <div ref={dock.hostRef} className="flex flex-1 min-h-0">
        {detailContent}
        <Sheet open={mobileSidebarOpen} onOpenChange={setMobileSidebarOpen}>
          <SheetContent
            side="right"
            showCloseButton={false}
            className="w-[320px] overflow-y-auto [scrollbar-gutter:stable] px-2 py-4"
            onKeyDown={letSidebarSettingsDragKeysThrough}
          >
            {sidebarContent}
          </SheetContent>
        </Sheet>
      </div>,
    );
  }

  const sidebarOverridden = previewing || sidebarYielded;
  const sidebarGuard = sidebarOverridden || restoringFromPeek;
  return withPreview(
    <div ref={dock.hostRef} className="group/preview relative flex min-h-0 min-w-0 flex-1">
      {/* A preview or outer issue peek borrows the right slot. Keep the
          properties scroller mounted and its saved layout untouched, even
          when originally collapsed. */}
      <ResizablePanelGroup
        orientation="horizontal"
        className={cn(
          "flex-1 min-h-0",
          sidebarOverridden && [
            "[&>[data-right-sidebar-panel]]:flex-[0_0_var(--preview-width)]!",
            "[&>[data-right-sidebar-panel]]:transition-[flex-basis,flex-grow] [&>[data-right-sidebar-panel]]:duration-200 [&>[data-right-sidebar-panel]]:ease-ui-out",
            "motion-reduce:[&>[data-right-sidebar-panel]]:transition-none group-data-[preview-resizing]/preview:[&>[data-right-sidebar-panel]]:transition-none",
          ],
        )}
        style={
          sidebarOverridden
            ? ({ "--preview-width": sidebarYielded || dock.collapsed ? "0px" : dock.width } as React.CSSProperties)
            : undefined
        }
        disabled={sidebarGuard}
        defaultLayout={defaultLayout}
        onLayoutChanged={sidebarGuard ? undefined : onLayoutChanged}
      >
        {/* While docked, yielded, or easing back from a peek, keep minSize
            unlocked so a transiently narrow host never clamps the saved
            sidebar width. */}
        <ResizablePanel id="content" minSize={sidebarGuard ? 0 : "50%"}>
          {detailContent}
        </ResizablePanel>
        <ResizableHandle className={sidebarOverridden ? "invisible" : undefined} />
        <ResizablePanel
          id="sidebar"
          {...rightSidebarPanelMotionProps}
          data-right-sidebar-motion={desktopSidebarMotionEnabled ? "enabled" : undefined}
          defaultSize={desktopSidebarOpen ? 320 : 0}
          minSize={260}
          maxSize={420}
          collapsible
          groupResizeBehavior="preserve-pixel-size"
          panelRef={sidebarRef}
          onResize={sidebarGuard ? undefined : handleDesktopSidebarResize}
        >
          {/* Sections inset their own bodies and rows, so the panel itself only
              needs a narrow gutter. pt-2.5 centres the first 28px section
              header on the 48px page header beside it. */}
          <AnimatedRightSidebar
            open={desktopSidebarVisualOpen}
            motionEnabled={desktopSidebarMotionEnabled}
            className={sidebarOverridden ? "invisible" : undefined}
            contentClassName="px-2 pt-2.5 pb-4"
          >
            {sidebarContent}
          </AnimatedRightSidebar>
        </ResizablePanel>
      </ResizablePanelGroup>
    </div>,
  );
}

/**
 * The ⋯ menu with "Show in sidebar". `useShowInSidebar` reads the shell and
 * sidebar contexts, which change on every nav toggle; reading them here
 * instead of in `IssueDetail` keeps a toggle from re-rendering the whole
 * page (MUL-9426).
 */
function IssueDetailActionsDropdown({
  locateInSidebar,
  ...props
}: Omit<ComponentProps<typeof IssueActionsDropdown>, "onShowInSidebar"> & { locateInSidebar: boolean }) {
  const showInSidebar = useShowInSidebar(props.issue);
  return <IssueActionsDropdown {...props} onShowInSidebar={locateInSidebar ? (showInSidebar ?? undefined) : undefined} />;
}

/** The workflow the issue follows through its project (MUL-7420). */
function IssueWorkflowPropRow({
  projectId,
  status,
  label,
}: {
  projectId: string | null;
  status: string;
  label: string;
}) {
  const wsId = useWorkspaceId();
  const workflow = useProjectWorkflow(wsId, projectId);
  if (!workflow) return null;
  return (
    <PropRow label={label}>
      <IssueFlowCard projectId={projectId} currentStatus={status} />
    </PropRow>
  );
}
