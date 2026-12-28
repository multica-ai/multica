"use client";

import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type RefObject,
} from "react";
import { posToDOMRect, type Editor } from "@tiptap/core";
import type { VirtualElement } from "@floating-ui/dom";
import { SquarePlus } from "@multica/ui/icons";
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip";
import { cn } from "@multica/ui/lib/utils";
import { useModalStore } from "@multica/core/modals";
import type { Issue } from "@multica/core/types";
import { useT } from "../i18n";
import {
  InlineCreateIssuePopover,
  type InlineCreateIssueDraft,
} from "./inline-create-issue-popover";
import {
  buildDocBacklinkMarkdown,
  extractSelectionContext,
  extractTaskItemPlainText,
  flashFreshIssueChip,
  insertIssuePrefixInTaskItem,
  isEligibleTaskItem,
  replaceSelectionWithIssueMention,
  resolveTaskItemTarget,
} from "./inline-create-issue-utils";

const OVERLAY_HEIGHT = 22;
const HIDE_DELAY_MS = 200;
const NARROW_CONTAINER_PX = 480;
const CREATE_ISSUE_HIGHLIGHT_NAME = "doc-create-issue";

interface HoveredTaskOverlay {
  taskItemPos: number;
  title: string;
  top: number;
}

type ActiveCreateSession =
  | {
      kind: "task-item";
      taskItemPos: number;
      initialTitle: string;
    }
  | {
      kind: "selection";
      from: number;
      to: number;
      rawText: string;
      initialTitle: string;
      isLong: boolean;
    };

/** Vertical center of a task item's first paragraph line in viewport pixels. */
function taskItemFirstLineCenter(editor: Editor, paragraphPos: number): number | null {
  try {
    const coords = editor.view.coordsAtPos(paragraphPos + 1);
    return (coords.top + coords.bottom) / 2;
  } catch {
    return null;
  }
}

/** Measure which eligible taskItem sits under `(clientX, clientY)` and where its right-edge action belongs. */
export function measureTaskItemOverlay(
  editor: Editor,
  container: HTMLElement,
  clientX: number,
  clientY: number,
): HoveredTaskOverlay | null {
  if (editor.isDestroyed || !editor.isEditable) return null;
  if (!editor.state.selection.empty) return null;

  const { view } = editor;
  const editorRect = view.dom.getBoundingClientRect();
  if (clientY < editorRect.top || clientY > editorRect.bottom) return null;

  const probeLeft = Math.min(Math.max(clientX, editorRect.left + 1), editorRect.right - 1);
  const hit = view.posAtCoords({ left: probeLeft, top: clientY });
  if (!hit) return null;

  const target = resolveTaskItemTarget(view.state.doc, hit.inside >= 0 ? hit.inside : hit.pos);
  if (!target || !isEligibleTaskItem(target.node)) return null;

  const dom = view.nodeDOM(target.pos);
  if (!(dom instanceof HTMLElement)) return null;

  const containerRect = container.getBoundingClientRect();
  const blockRect = dom.getBoundingClientRect();
  const center =
    taskItemFirstLineCenter(editor, target.paragraphPos) ??
    blockRect.top + OVERLAY_HEIGHT / 2;

  return {
    taskItemPos: target.pos,
    title: extractTaskItemPlainText(target.node),
    top: Math.max(0, center - containerRect.top - OVERLAY_HEIGHT / 2),
  };
}

function paintSelectionHighlight(editor: Editor, from: number, to: number): () => void {
  if (
    typeof Highlight === "undefined" ||
    typeof CSS === "undefined" ||
    !CSS.highlights
  ) {
    return () => {};
  }
  try {
    const start = editor.view.domAtPos(from);
    const end = editor.view.domAtPos(to);
    const range = document.createRange();
    range.setStart(start.node, start.offset);
    range.setEnd(end.node, end.offset);
    CSS.highlights.set(CREATE_ISSUE_HIGHLIGHT_NAME, new Highlight(range));
  } catch {
    // Ignore detached DOM or synthetic jsdom positions.
  }
  return () => {
    try {
      CSS.highlights.delete(CREATE_ISSUE_HIGHLIGHT_NAME);
    } catch {
      // Ignore environments without CSS.highlights.
    }
  };
}

export interface DocIssueCreateConfig {
  docId: string;
  docTitle: string;
}

/**
 * Coordinates both Docs issue-creation entry points through one shared
 * `InlineCreateIssuePopover`:
 *   1. Right-edge hover overlay (`+ Create issue`) on eligible `- [ ]` task items
 *   2. Text-selection trigger invoked by `EditorBubbleMenu`
 *
 * Guarantees at most one popover is open at a time, maps positions across
 * concurrent Yjs transactions while the popover or full modal is open, and
 * keeps the text selection visually highlighted while focus lives inside the
 * popover input.
 */
export function DocInlineIssueCreate({
  editor,
  containerRef,
  sourceDoc,
  selectionTriggerRef,
}: {
  editor: Editor;
  containerRef: RefObject<HTMLDivElement | null>;
  sourceDoc: DocIssueCreateConfig;
  /** Populated with the selection trigger callback so EditorBubbleMenu can open the shared popover. */
  selectionTriggerRef: RefObject<(() => void) | null>;
}) {
  const { t } = useT("editor");
  const [hovered, setHovered] = useState<HoveredTaskOverlay | null>(null);
  const [narrow, setNarrow] = useState(false);
  const [session, setSession] = useState<ActiveCreateSession | null>(null);

  const triggerBtnRef = useRef<HTMLButtonElement>(null);
  const flashCleanupRef = useRef<(() => void) | null>(null);
  // Tracks live-mapped positions for either the active inline popover OR an
  // escalated CreateIssueDialog so concurrent Yjs edits don't misplace write-back.
  const trackedRef = useRef<ActiveCreateSession | null>(null);
  const handedOffRef = useRef(false);
  const sessionOpenRef = useRef(false);
  sessionOpenRef.current = session !== null;

  // Clear handed-off tracking once the full CreateIssueDialog closes.
  const createModalOpen = useModalStore(
    (s) => s.modal === "create-issue" || s.modal === "quick-create-issue",
  );
  useEffect(() => {
    if (!createModalOpen && handedOffRef.current) {
      handedOffRef.current = false;
      trackedRef.current = null;
    }
  }, [createModalOpen]);

  // Observe editor container width to degrade task-item button to icon-only < 480px.
  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;
    const sync = () => {
      const w = el.getBoundingClientRect().width;
      if (w > 0) setNarrow(w < NARROW_CONTAINER_PX);
    };
    sync();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(sync);
    observer.observe(el);
    return () => observer.disconnect();
  }, [containerRef]);

  // Hover tracking for eligible task items (mirrors BlockHandle's pointer loop).
  useEffect(() => {
    const container = containerRef.current;
    if (!container) return;
    let frame = 0;
    let hideTimer: ReturnType<typeof setTimeout> | undefined;

    const cancelHide = () => {
      clearTimeout(hideTimer);
      hideTimer = undefined;
    };
    const hide = () => {
      cancelHide();
      if (sessionOpenRef.current) return;
      cancelAnimationFrame(frame);
      setHovered(null);
    };
    const hideSoon = () => {
      cancelHide();
      hideTimer = setTimeout(hide, HIDE_DELAY_MS);
    };
    const onMove = (event: MouseEvent) => {
      cancelHide();
      if (sessionOpenRef.current || event.buttons !== 0) return;
      if ((event.target as Element | null)?.closest?.("[data-task-issue-trigger]")) return;
      const { clientX, clientY } = event;
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(() => {
        setHovered(measureTaskItemOverlay(editor, container, clientX, clientY));
      });
    };
    const onSelectionUpdate = () => {
      if (!editor.state.selection.empty && !sessionOpenRef.current) {
        cancelHide();
        cancelAnimationFrame(frame);
        setHovered(null);
      }
    };

    const editorDom = editor.view.dom;
    container.addEventListener("mousemove", onMove);
    container.addEventListener("mouseleave", hideSoon);
    editorDom.addEventListener("keydown", hide);
    editor.on("update", hide);
    editor.on("selectionUpdate", onSelectionUpdate);

    return () => {
      cancelAnimationFrame(frame);
      cancelHide();
      container.removeEventListener("mousemove", onMove);
      container.removeEventListener("mouseleave", hideSoon);
      editorDom.removeEventListener("keydown", hide);
      editor.off("update", hide);
      editor.off("selectionUpdate", onSelectionUpdate);
    };
  }, [editor, containerRef]);

  // Keep tracked positions mapped across concurrent transactions (Yjs / typing).
  // If a collaborator deletes the tracked task item or selection outright, drop
  // the target rather than letting it drift onto a sibling row.
  useEffect(() => {
    const onTransaction = ({
      transaction,
    }: {
      transaction: {
        docChanged: boolean;
        mapping: {
          mapResult: (pos: number, assoc?: number) => { pos: number; deleted: boolean };
        };
      };
    }) => {
      const current = trackedRef.current;
      if (!current || !transaction.docChanged) return;
      if (current.kind === "task-item") {
        const mapped = transaction.mapping.mapResult(current.taskItemPos, 1);
        if (mapped.deleted) {
          trackedRef.current = null;
          return;
        }
        trackedRef.current = {
          ...current,
          taskItemPos: mapped.pos,
        };
      } else {
        const mappedFrom = transaction.mapping.mapResult(current.from, 1);
        const mappedTo = transaction.mapping.mapResult(current.to, -1);
        if ((mappedFrom.deleted && mappedTo.deleted) || mappedFrom.pos >= mappedTo.pos) {
          trackedRef.current = null;
          return;
        }
        trackedRef.current = {
          ...current,
          from: mappedFrom.pos,
          to: mappedTo.pos,
        };
      }
    };
    editor.on("transaction", onTransaction);
    return () => {
      editor.off("transaction", onTransaction);
    };
  }, [editor]);

  // Paint persistent selection highlight while a selection-triggered popover is open.
  useEffect(() => {
    if (session?.kind !== "selection") return;
    return paintSelectionHighlight(editor, session.from, session.to);
  }, [editor, session]);

  // Clean up any pending fresh-chip flash timer on unmount.
  useEffect(() => {
    return () => {
      flashCleanupRef.current?.();
    };
  }, []);

  // Wire the BubbleMenu selection trigger.
  useEffect(() => {
    selectionTriggerRef.current = () => {
      const ctx = extractSelectionContext(editor);
      if (!ctx) return;
      const next: ActiveCreateSession = {
        kind: "selection",
        from: ctx.from,
        to: ctx.to,
        rawText: ctx.rawText,
        initialTitle: ctx.title,
        isLong: ctx.isLong,
      };
      trackedRef.current = next;
      setHovered(null);
      setSession(next);
    };
    return () => {
      selectionTriggerRef.current = null;
    };
  }, [editor, selectionTriggerRef]);

  const applyCreatedIssue = useCallback(
    (target: ActiveCreateSession, issue: Issue) => {
      const ok =
        target.kind === "task-item"
          ? insertIssuePrefixInTaskItem(editor, target.taskItemPos, issue)
          : replaceSelectionWithIssueMention(editor, target.from, target.to, issue);
      if (ok) {
        flashCleanupRef.current?.();
        flashCleanupRef.current = flashFreshIssueChip(containerRef.current, issue.id);
      }
    },
    [editor, containerRef],
  );

  const handleClose = useCallback(() => {
    trackedRef.current = null;
    setSession(null);
    setHovered(null);
    if (!editor.isDestroyed) {
      editor.commands.focus();
    }
  }, [editor]);

  const handleCreated = useCallback(
    (issue: Issue) => {
      const target = trackedRef.current;
      if (!target) return;
      trackedRef.current = null;
      applyCreatedIssue(target, issue);
    },
    [applyCreatedIssue],
  );

  const handleOpenFullForm = useCallback(
    (draft: InlineCreateIssueDraft) => {
      const current = trackedRef.current ?? session;
      if (!current) return;
      const initialDescription = buildDocBacklinkMarkdown({
        docId: sourceDoc.docId,
        docTitle: sourceDoc.docTitle,
        backlinkTemplate: t(($) => $.inline_create_issue.created_from_doc),
        quoteText:
          current.kind === "selection" && current.isLong ? current.rawText : undefined,
      });

      // Close inline popover while keeping `trackedRef` alive so the full
      // dialog's `on_created` writes back to the live-mapped position.
      handedOffRef.current = true;
      setSession(null);
      setHovered(null);

      useModalStore.getState().open("create-issue", {
        isolated_draft: true,
        initial_title: draft.title || current.initialTitle,
        initial_description: initialDescription,
        status: draft.status,
        assignee_type: draft.assigneeType ?? null,
        assignee_id: draft.assigneeId ?? null,
        on_created: (created: Issue) => {
          // Consume the handoff strictly once: if "Create another" (keepOpen)
          // is enabled in CreateIssueDialog, subsequent creates must not reuse
          // the stale range and overwrite the newly inserted chip or prose.
          if (!handedOffRef.current || !trackedRef.current) return;
          const target = trackedRef.current;
          handedOffRef.current = false;
          trackedRef.current = null;
          applyCreatedIssue(target, created);
        },
      });
    },
    [session, sourceDoc.docId, sourceDoc.docTitle, t, applyCreatedIssue],
  );

  // Build Floating UI anchor for the active popover.
  const popoverAnchor = useMemo<HTMLElement | VirtualElement | null>(() => {
    if (!session) return null;
    if (session.kind === "task-item") {
      if (triggerBtnRef.current) return triggerBtnRef.current;
      return {
        getBoundingClientRect: () => {
          if (editor.isDestroyed) return new DOMRect();
          const current = trackedRef.current;
          const pos = current?.kind === "task-item" ? current.taskItemPos : session.taskItemPos;
          const dom = editor.view.nodeDOM(pos);
          if (dom instanceof HTMLElement) {
            const rect = dom.getBoundingClientRect();
            return new DOMRect(rect.right - 24, rect.top, 24, OVERLAY_HEIGHT);
          }
          return new DOMRect();
        },
        contextElement: editor.view.dom,
      };
    }
    return {
      getBoundingClientRect: () => {
        if (editor.isDestroyed) return new DOMRect();
        const current = trackedRef.current;
        const from = current?.kind === "selection" ? current.from : session.from;
        const to = current?.kind === "selection" ? current.to : session.to;
        const size = editor.state.doc.content.size;
        return posToDOMRect(
          editor.view,
          Math.max(0, Math.min(from, size)),
          Math.max(0, Math.min(to, size)),
        );
      },
      contextElement: editor.view.dom,
    };
  }, [session, editor]);

  const openTaskPopover = () => {
    if (!hovered) return;
    const next: ActiveCreateSession = {
      kind: "task-item",
      taskItemPos: hovered.taskItemPos,
      initialTitle: hovered.title,
    };
    trackedRef.current = next;
    setSession(next);
  };

  const showOverlay = hovered !== null && session?.kind !== "selection";
  const overlayPinnedOpen = session?.kind === "task-item";

  const triggerButton = (
    <button
      ref={triggerBtnRef}
      type="button"
      data-task-issue-trigger=""
      aria-label={t(($) => $.inline_create_issue.trigger)}
      aria-expanded={overlayPinnedOpen}
      onMouseDown={(e) => e.preventDefault()}
      onClick={openTaskPopover}
      className={cn(
        "inline-flex h-[22px] items-center rounded-md text-caption font-medium text-muted-foreground transition-colors hover:bg-accent hover:text-foreground cursor-pointer",
        narrow ? "w-[22px] justify-center p-0" : "gap-1 px-1.5 whitespace-nowrap",
        overlayPinnedOpen && "bg-accent text-foreground",
      )}
    >
      <SquarePlus className="size-3.5 shrink-0" />
      {!narrow && <span>{t(($) => $.inline_create_issue.trigger)}</span>}
    </button>
  );

  return (
    <>
      {showOverlay && hovered && (
        <div
          data-task-issue-trigger=""
          style={{ top: hovered.top }}
          className="task-issue-overlay-fade pointer-events-auto absolute right-0 z-chrome flex h-[22px] items-center"
        >
          {narrow ? (
            <TooltipProvider delay={200}>
              <Tooltip>
                <TooltipTrigger render={triggerButton} />
                <TooltipContent side="top" sideOffset={6}>
                  {t(($) => $.inline_create_issue.trigger)}
                </TooltipContent>
              </Tooltip>
            </TooltipProvider>
          ) : (
            triggerButton
          )}
        </div>
      )}

      {session && (
        <InlineCreateIssuePopover
          anchor={popoverAnchor}
          placement={session.kind === "task-item" ? "bottom-end" : "bottom-start"}
          initialTitle={session.initialTitle}
          isLongSelection={session.kind === "selection" ? session.isLong : false}
          sourceDoc={{ id: sourceDoc.docId, title: sourceDoc.docTitle }}
          onCreated={handleCreated}
          onOpenFullForm={handleOpenFullForm}
          onClose={handleClose}
        />
      )}
    </>
  );
}
