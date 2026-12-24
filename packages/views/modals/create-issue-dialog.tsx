"use client";

import { useLayoutEffect, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { cn } from "@multica/ui/lib/utils";
import { Dialog, DialogContent } from "@multica/ui/components/ui/dialog";
import { useCreateModeStore } from "@multica/core/issues/stores/create-mode-store";
import { useVisualViewportKeyboard } from "../chat/components/use-visual-viewport-keyboard";
import { useDialogReturnFocus } from "../common/use-dialog-return-focus";
import { CreateIssuePanel, createIssueDialogContentClass } from "./create-issue";
import { sourceContextPreviewOptions } from "@multica/core/issues/queries";
import { useIssueDraftStore } from "@multica/core/issues/stores/draft-store";
import type { DraftUpload } from "@multica/core/drafts";
import { useWorkspaceId } from "@multica/core/hooks";

/**
 * Normalize legacy opener payloads (`agent_id`, `squad_id`, `prompt`) into the
 * unified Create Issue shape (`assignee_type`, `assignee_id`,
 * `initial_description`) so every entry point — sidebar, command palette,
 * agent/squad detail pages, comment sub-issues, and failed quick-create
 * recovery — lands cleanly in the same dialog.
 */
function normalizeCreateIssueData(
  raw?: Record<string, unknown> | null,
): Record<string, unknown> | null {
  if (!raw) return null;
  const out: Record<string, unknown> = { ...raw };
  if (out.assignee_id === undefined) {
    if (typeof raw.squad_id === "string" && raw.squad_id) {
      out.assignee_type = "squad";
      out.assignee_id = raw.squad_id;
    } else if (typeof raw.agent_id === "string" && raw.agent_id) {
      out.assignee_type = "agent";
      out.assignee_id = raw.agent_id;
    }
  }
  if (out.initial_description === undefined && typeof raw.prompt === "string" && raw.prompt) {
    out.initial_description = raw.prompt;
  }
  return out;
}

function hasSeededDraftContent(data?: Record<string, unknown> | null): boolean {
  if (!data) return false;
  return (
    (typeof data.initial_title === "string" && data.initial_title.trim().length > 0) ||
    (typeof data.initial_description === "string" && data.initial_description.trim().length > 0)
  );
}

/**
 * Unified Create Issue dialog shell (MUL-11737). Owns the `<Dialog>` and
 * `<DialogContent>`, draft isolation for comment sub-issues, ⌘K quick-create
 * seeds, and inbox recovery, and the persisted expand/compact dialog size
 * preference.
 */
export function CreateIssueDialog({
  open = true,
  onClose,
  onOpenChangeComplete,
  data: rawData,
}: {
  open?: boolean;
  onClose: () => void;
  onOpenChangeComplete?: (open: boolean) => void;
  data?: Record<string, unknown> | null;
}) {
  const data = normalizeCreateIssueData(rawData);
  const anchorCommentId =
    typeof data?.anchor_comment_id === "string" ? data.anchor_comment_id : null;
  if (anchorCommentId) {
    return (
      <SourceContextCreateIssueDialog
        open={open}
        onClose={onClose}
        onOpenChangeComplete={onOpenChangeComplete}
        data={data}
        anchorCommentId={anchorCommentId}
      />
    );
  }
  if (data?.isolated_draft === true || hasSeededDraftContent(data)) {
    return (
      <IsolatedDraftCreateIssueDialog
        open={open}
        onClose={onClose}
        onOpenChangeComplete={onOpenChangeComplete}
        data={{ ...(data ?? {}), isolated_draft: true }}
      />
    );
  }
  return (
    <CreateIssueDialogBody
      open={open}
      onClose={onClose}
      onOpenChangeComplete={onOpenChangeComplete}
      data={data}
    />
  );
}

function IsolatedDraftCreateIssueDialog({
  open,
  onClose,
  onOpenChangeComplete,
  data,
}: {
  open: boolean;
  onClose: () => void;
  onOpenChangeComplete?: (open: boolean) => void;
  data?: Record<string, unknown> | null;
}) {
  const [draftReady, setDraftReady] = useState(false);

  useLayoutEffect(() => {
    const store = useIssueDraftStore.getState();
    store.beginIsolatedDraft();
    const initialTitle =
      typeof data?.initial_title === "string" ? data.initial_title : undefined;
    const initialDescription =
      typeof data?.initial_description === "string" ? data.initial_description : undefined;
    const patch: Parameters<typeof store.setDraft>[0] = {};
    if (initialTitle !== undefined) patch.title = initialTitle;
    if (initialDescription !== undefined) patch.description = initialDescription;
    // Uploads the opener wants back in this session's draft, e.g. the
    // attachments of a failed Quick Create being recovered from the inbox.
    if (Array.isArray(data?.initial_attachments) && data.initial_attachments.length > 0) {
      patch.attachments = data.initial_attachments as DraftUpload[];
    }
    if (Object.keys(patch).length > 0) {
      store.setDraft(patch);
    }
    setDraftReady(true);
    return () => useIssueDraftStore.getState().endIsolatedDraft();
    // Intentionally run once per dialog mount to isolate this session's draft.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  if (!draftReady) return null;

  return (
    <CreateIssueDialogBody
      open={open}
      onClose={onClose}
      onOpenChangeComplete={onOpenChangeComplete}
      data={data}
    />
  );
}

function SourceContextCreateIssueDialog({
  open,
  onClose,
  onOpenChangeComplete,
  data,
  anchorCommentId,
}: {
  open: boolean;
  onClose: () => void;
  onOpenChangeComplete?: (open: boolean) => void;
  data?: Record<string, unknown> | null;
  anchorCommentId: string;
}) {
  const wsId = useWorkspaceId();
  const [draftReady, setDraftReady] = useState(false);
  const [sourceContextExpanded, setSourceContextExpanded] = useState(false);
  const sourceQuery = useQuery(sourceContextPreviewOptions(wsId, anchorCommentId));

  useLayoutEffect(() => {
    const store = useIssueDraftStore.getState();
    store.beginIsolatedDraft();
    if (typeof data?.initial_description === "string" && data.initial_description) {
      store.setDraft({ description: data.initial_description });
    }
    setDraftReady(true);
    return () => useIssueDraftStore.getState().endIsolatedDraft();
    // Intentionally run once per dialog mount to isolate this session's draft.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  if (!draftReady) return null;

  return (
    <CreateIssueDialogBody
      open={open}
      onClose={onClose}
      onOpenChangeComplete={onOpenChangeComplete}
      data={data}
      sourceContextExpanded={sourceContextExpanded}
      sourceContextData={{
        anchor_comment_id: anchorCommentId,
        source_context_preview:
          sourceQuery.isError || sourceQuery.isFetching ? undefined : sourceQuery.data,
        source_context_loading: sourceQuery.isLoading || sourceQuery.isFetching,
        source_context_failed: sourceQuery.isError,
        source_context_error: sourceQuery.error,
        source_context_refetch: sourceQuery.refetch,
        source_context_expanded: sourceContextExpanded,
        source_context_on_expanded_change: setSourceContextExpanded,
      }}
    />
  );
}

function CreateIssueDialogBody({
  open,
  onClose,
  onOpenChangeComplete,
  data,
  sourceContextData,
  sourceContextExpanded = false,
}: {
  open: boolean;
  onClose: () => void;
  onOpenChangeComplete?: (open: boolean) => void;
  data?: Record<string, unknown> | null;
  sourceContextData?: Record<string, unknown>;
  sourceContextExpanded?: boolean;
}) {
  const isExpanded = useCreateModeStore((s) => s.expanded);
  const setIsExpanded = useCreateModeStore((s) => s.setExpanded);
  const effectiveData = {
    ...(data ?? {}),
    ...sourceContextData,
  };

  const className = cn(
    createIssueDialogContentClass(isExpanded),
    sourceContextExpanded && "sm:!h-5/6",
  );

  const finalFocus = useDialogReturnFocus(open);
  // The popup is positioned inside the safe area. Follow both the keyboard
  // and the browser panning the visual viewport to the active editor.
  const popup = useRef<HTMLDivElement>(null);
  const keyboard = useVisualViewportKeyboard(popup);

  return (
    <Dialog
      open={open}
      onOpenChange={(v) => {
        if (!v) onClose();
      }}
      onOpenChangeComplete={onOpenChangeComplete}
    >
      <DialogContent
        ref={popup}
        style={keyboard ? {
          top: `calc(100% - ${keyboard.occludedBottom + keyboard.viewportHeight / 2}px)`,
          maxHeight: keyboard.viewportHeight - 16,
        } : undefined}
        animateSize
        finalFocus={finalFocus}
        showCloseButton={false}
        className={className}
      >
        <div className="flex min-h-0 flex-1 flex-col overflow-y-auto">
          <CreateIssuePanel
            onClose={onClose}
            data={effectiveData}
            isExpanded={isExpanded}
            setIsExpanded={setIsExpanded}
          />
        </div>
      </DialogContent>
    </Dialog>
  );
}
