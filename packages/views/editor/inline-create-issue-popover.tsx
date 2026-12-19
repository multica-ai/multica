"use client";

import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import {
  autoUpdate,
  computePosition,
  flip,
  offset,
  shift,
  type Placement,
  type VirtualElement,
} from "@floating-ui/dom";
import { toast } from "sonner";
import {
  AlertCircle,
  Check,
  Loader2,
  Maximize2,
  UserRound,
} from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { cn } from "@multica/ui/lib/utils";
import { useReducedMotion } from "@multica/core/appearance";
import { useWorkspaceId } from "@multica/core/hooks";
import { issueStatusCategory } from "@multica/core/issues";
import { useCreateIssue } from "@multica/core/issues/mutations";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import type { Issue, IssueAssigneeType, IssueStatus } from "@multica/core/types";
import { isImeComposing } from "@multica/core/utils";
import { useActorName } from "@multica/core/workspace/hooks";
import { ActorAvatar } from "../common/actor-avatar";
import { PillButton } from "../common/pill-button";
import { useT } from "../i18n";
import {
  AssigneePicker,
  useRecordAssigneePick,
} from "../issues/components/pickers/assignee-picker";
import { StatusPicker } from "../issues/components/pickers/status-picker";
import { StatusIcon } from "../issues/components/status-icon";
import { useStatusLabel } from "../issues/utils/status-label";
import { CreateRunHint } from "../issues/components/create-run-hint";
import { useOptionalNavigation } from "../navigation";
import {
  buildDocBacklinkMarkdown,
  MAX_INLINE_ISSUE_TITLE_LENGTH,
} from "./inline-create-issue-utils";

export interface InlineCreateIssueDraft {
  title: string;
  status: IssueStatus;
  assigneeType?: IssueAssigneeType;
  assigneeId?: string;
}

export interface InlineCreateIssuePopoverProps {
  /** Floating UI reference (an element or virtual rect from a text selection). */
  anchor: HTMLElement | VirtualElement | null;
  placement?: Placement;
  initialTitle: string;
  /** True when the originating text selection is long or multi-paragraph. */
  isLongSelection?: boolean;
  /** Source doc metadata used to build the backlink description. */
  sourceDoc: { id: string; title: string };
  onCreated: (issue: Issue) => void;
  onOpenFullForm: (draft: InlineCreateIssueDraft) => void;
  onClose: () => void;
}

/**
 * Shared lightweight inline issue creator for editor surfaces (Docs task-list
 * row action & Docs text-selection BubbleMenu). Reuses native StatusPicker,
 * AssigneePicker, PillButton, and CreateRunHint, with a one-click handoff to
 * the full CreateIssueDialog.
 */
export function InlineCreateIssuePopover({
  anchor,
  placement = "bottom-end",
  initialTitle,
  isLongSelection = false,
  sourceDoc,
  onCreated,
  onOpenFullForm,
  onClose,
}: InlineCreateIssuePopoverProps) {
  const { t } = useT("editor");
  const { t: tModals } = useT("modals");
  const { t: tIssues } = useT("issues");
  const wsId = useWorkspaceId();
  const p = useWorkspacePaths();
  const router = useOptionalNavigation();
  const reduceMotion = useReducedMotion();
  const { categoryOf, colorOf, iconOf } = useIssueStatuses(wsId);
  const statusLabelOf = useStatusLabel(wsId);
  const { getActorName } = useActorName();
  const createIssue = useCreateIssue();
  const recordAssigneePick = useRecordAssigneePick();

  const [title, setTitle] = useState(initialTitle);
  const [status, setStatus] = useState<IssueStatus>("todo");
  const [assigneeType, setAssigneeType] = useState<IssueAssigneeType | undefined>(undefined);
  const [assigneeId, setAssigneeId] = useState<string | undefined>(undefined);
  const [statusOpen, setStatusOpen] = useState(false);
  const [assigneeOpen, setAssigneeOpen] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [errorMessage, setErrorMessage] = useState<string | null>(null);
  const [positioned, setPositioned] = useState(false);

  const floatingRef = useRef<HTMLDivElement>(null);
  const inputRef = useRef<HTMLInputElement>(null);
  const submittingRef = useRef(false);
  const mountedRef = useRef(true);
  const childPopupOpenRef = useRef(false);
  childPopupOpenRef.current = statusOpen || assigneeOpen;

  useLayoutEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  // Focus & select the prefilled title on mount so typing immediately replaces
  // or trims it without extra clicks.
  useEffect(() => {
    const frame = requestAnimationFrame(() => {
      const input = inputRef.current;
      if (!input) return;
      input.focus();
      input.select();
    });
    return () => cancelAnimationFrame(frame);
  }, []);

  // Position with Floating UI + autoUpdate across scroll/resize containers.
  useLayoutEffect(() => {
    const el = floatingRef.current;
    if (!anchor || !el) return;

    const update = () => {
      void computePosition(anchor, el, {
        strategy: "fixed",
        placement,
        middleware: [offset(6), flip({ padding: 8 }), shift({ padding: 8 })],
      }).then(({ x, y }) => {
        if (!el.isConnected) return;
        el.style.left = `${x}px`;
        el.style.top = `${y}px`;
        setPositioned(true);
      });
    };

    const cleanup = autoUpdate(anchor, el, update);
    return cleanup;
  }, [anchor, placement]);

  // Dismiss on outside click, yielding to open nested picker popups.
  useEffect(() => {
    const handlePointerDown = (event: MouseEvent) => {
      if (childPopupOpenRef.current || submittingRef.current) return;
      const target = event.target as HTMLElement | null;
      if (!target) return;
      if (floatingRef.current?.contains(target)) return;
      // Ignore clicks inside portaled picker popups/listboxes that may be
      // closing in the same tick.
      if (target.closest("[data-slot='popover-content'], [role='listbox'], [role='dialog']")) {
        return;
      }
      onClose();
    };
    document.addEventListener("mousedown", handlePointerDown);
    return () => document.removeEventListener("mousedown", handlePointerDown);
  }, [onClose]);

  // Dismiss on Escape when no child picker owns the key.
  useEffect(() => {
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "Escape" || isImeComposing(event)) return;
      if (childPopupOpenRef.current || submittingRef.current) return;
      event.preventDefault();
      event.stopPropagation();
      onClose();
    };
    document.addEventListener("keydown", handleKeyDown, true);
    return () => document.removeEventListener("keydown", handleKeyDown, true);
  }, [onClose]);

  const trimmedTitle = title.trim();
  const canSubmit = trimmedTitle.length > 0 && !submitting;

  const handleSubmit = useCallback(async () => {
    const cleanTitle = title.trim();
    if (!cleanTitle || submittingRef.current) return;
    submittingRef.current = true;
    setSubmitting(true);
    setErrorMessage(null);

    const description = buildDocBacklinkMarkdown({
      docId: sourceDoc.id,
      docTitle: sourceDoc.title,
      backlinkTemplate: t(($) => $.inline_create_issue.created_from_doc),
    });

    try {
      const issue = await createIssue.mutateAsync({
        title: cleanTitle,
        description,
        status,
        assignee_type: assigneeType,
        assignee_id: assigneeId,
      });

      if (assigneeType && assigneeId) {
        recordAssigneePick(assigneeType, assigneeId);
      }

      if (mountedRef.current) onCreated(issue);

      toast.custom(
        (toastId) => (
          <div className="flex items-center gap-2.5 rounded-lg border bg-popover px-3.5 py-2.5 text-label text-popover-foreground shadow-menu">
            <span className="flex size-5 shrink-0 items-center justify-center rounded-full bg-success/15 text-success">
              <Check className="size-3" />
            </span>
            <span className="font-medium">
              {tModals(($) => $.create_issue.toast_created)}
            </span>
            {router && (
              <button
                type="button"
                className="ml-1 cursor-pointer text-caption font-medium text-brand hover:underline"
                onClick={() => {
                  router.push(p.issueDetail(issueRouteRef(issue)));
                  toast.dismiss(toastId);
                }}
              >
                {tModals(($) => $.create_issue.view_issue)}
              </button>
            )}
          </div>
        ),
        { duration: 5000 },
      );

      if (mountedRef.current) onClose();
    } catch (err) {
      const detail = err instanceof Error && err.message ? err.message : null;
      const message = detail
        ? t(($) => $.inline_create_issue.create_failed_with_reason, { reason: detail })
        : t(($) => $.inline_create_issue.create_failed);
      if (mountedRef.current) {
        setErrorMessage(message);
      } else {
        toast.error(message);
      }
    } finally {
      submittingRef.current = false;
      if (mountedRef.current) setSubmitting(false);
    }
  }, [
    title,
    sourceDoc.id,
    sourceDoc.title,
    status,
    assigneeType,
    assigneeId,
    createIssue,
    recordAssigneePick,
    onCreated,
    onClose,
    router,
    p,
    t,
    tModals,
  ]);

  const assigneeLabel =
    assigneeType && assigneeId
      ? getActorName(assigneeType, assigneeId)
      : tIssues(($) => $.pickers.assignee.trigger_unassigned);

  const content = (
    <div
      ref={floatingRef}
      role="dialog"
      aria-label={t(($) => $.inline_create_issue.dialog_label)}
      data-slot="inline-create-issue-popover"
      style={{
        position: "fixed",
        zIndex: "var(--z-popover)",
        visibility: positioned || !anchor ? "visible" : "hidden",
      }}
      className={cn(
        "flex w-[344px] max-w-[calc(100vw-1rem)] flex-col gap-2.5 rounded-lg border border-surface-border bg-popover p-3 text-popover-foreground shadow-menu",
        !reduceMotion && "animate-in fade-in duration-[120ms] ease-ui-out motion-reduce:animate-none",
      )}
    >
      <Input
        ref={inputRef}
        value={title}
        maxLength={MAX_INLINE_ISSUE_TITLE_LENGTH}
        disabled={submitting}
        placeholder={t(($) => $.inline_create_issue.title_placeholder)}
        aria-label={t(($) => $.inline_create_issue.title_label)}
        className="h-8 text-body"
        onChange={(e) => {
          setTitle(e.target.value);
          if (errorMessage) setErrorMessage(null);
        }}
        onKeyDown={(e) => {
          if (e.key === "Enter" && !isImeComposing(e.nativeEvent)) {
            e.preventDefault();
            void handleSubmit();
          }
        }}
      />

      <div className="flex flex-wrap items-center gap-1.5">
        <StatusPicker
          status={status}
          open={statusOpen}
          onOpenChange={setStatusOpen}
          projectId={null}
          onUpdate={(updates) => {
            if (updates.status) setStatus(updates.status);
          }}
          triggerRender={
            <PillButton disabled={submitting}>
              <StatusIcon
                status={status}
                category={categoryOf(status) ?? issueStatusCategory({ status }) ?? undefined}
                color={colorOf(status)}
                icon={iconOf(status)}
                className="size-3.5 shrink-0"
              />
              <span className="truncate">{statusLabelOf(status)}</span>
            </PillButton>
          }
        />

        <AssigneePicker
          assigneeType={assigneeType ?? null}
          assigneeId={assigneeId ?? null}
          open={assigneeOpen}
          onOpenChange={setAssigneeOpen}
          recordPicks={false}
          onUpdate={(updates) => {
            setAssigneeType(updates.assignee_type ?? undefined);
            setAssigneeId(updates.assignee_id ?? undefined);
          }}
          triggerRender={
            <PillButton
              disabled={submitting}
              className={cn(!assigneeId && "text-muted-foreground")}
            >
              {assigneeType && assigneeId ? (
                <ActorAvatar
                  actorType={assigneeType}
                  actorId={assigneeId}
                  size="sm"
                  profileLink={false}
                />
              ) : (
                <UserRound className="size-3.5 shrink-0" />
              )}
              <span className="truncate">{assigneeLabel}</span>
            </PillButton>
          }
        />
      </div>

      {(assigneeType === "agent" || assigneeType === "squad") && assigneeId && (
        <CreateRunHint
          assigneeType={assigneeType}
          assigneeId={assigneeId}
          status={status}
          onSwitchToTodo={() => setStatus("todo")}
          className="mx-0 px-1.5 py-1"
        />
      )}

      {isLongSelection && !errorMessage && (
        <p className="px-0.5 text-micro text-muted-foreground">
          {t(($) => $.inline_create_issue.long_selection_hint)}
        </p>
      )}

      {errorMessage && (
        <div
          role="alert"
          className="flex items-center gap-1.5 px-0.5 text-micro text-destructive"
        >
          <AlertCircle className="size-3.5 shrink-0" />
          <span className="min-w-0 flex-1">{errorMessage}</span>
        </div>
      )}

      <div className="flex items-center justify-between pt-0.5">
        <button
          type="button"
          disabled={submitting}
          onClick={() =>
            onOpenFullForm({
              title: title.trim(),
              status,
              assigneeType,
              assigneeId,
            })
          }
          className="inline-flex h-7 -ml-1 items-center gap-1 rounded-md px-1.5 text-caption text-muted-foreground transition-colors hover:bg-accent hover:text-foreground disabled:pointer-events-none disabled:opacity-50 cursor-pointer"
        >
          <Maximize2 className="size-3" />
          <span>{t(($) => $.inline_create_issue.full_form)}</span>
        </button>

        <div className="flex items-center gap-1.5">
          <Button
            type="button"
            size="sm"
            variant="ghost"
            disabled={submitting}
            onClick={onClose}
          >
            {t(($) => $.inline_create_issue.cancel)}
          </Button>
          <Button
            type="button"
            size="sm"
            disabled={!canSubmit}
            aria-busy={submitting || undefined}
            onClick={() => void handleSubmit()}
          >
            {submitting ? (
              <>
                <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />
                <span>{t(($) => $.inline_create_issue.submitting)}</span>
              </>
            ) : (
              <>
                <span>
                  {errorMessage
                    ? t(($) => $.inline_create_issue.retry)
                    : t(($) => $.inline_create_issue.submit)}
                </span>
                <kbd
                  aria-hidden="true"
                  className="inline-flex h-4 min-w-[18px] items-center justify-center rounded-xs border border-current/25 px-1 font-sans text-[10px] leading-none opacity-75"
                >
                  ↵
                </kbd>
              </>
            )}
          </Button>
        </div>
      </div>
    </div>
  );

  if (typeof document === "undefined") return null;
  return createPortal(content, document.body);
}
