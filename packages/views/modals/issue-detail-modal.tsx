"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { useCanonicalIssue } from "@multica/core/issues/canonical-id";
import { useWorkspaceId } from "@multica/core/hooks";
import { useIsMobile } from "@multica/ui/hooks/use-mobile";
import { GripVertical, X } from "@multica/ui/icons";
import { IconButton } from "@multica/ui/components/common/icon-button";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { useT } from "../i18n";
import {
  IssueDetail,
  IssueDetailSkeleton,
  IssueLoadError,
  IssueNotFound,
} from "../issues/components/issue-detail";

const MIN_MODAL_WIDTH = 760;
const DEFAULT_MODAL_WIDTH = 1120;
const MAX_MODAL_WIDTH = 1600;
const ISSUE_MODAL_LAYOUT_ID = "multica_issue_detail_modal_layout";

function viewportModalWidth(): { min: number; max: number } {
  const max = typeof window === "undefined"
    ? MAX_MODAL_WIDTH
    : Math.min(MAX_MODAL_WIDTH, Math.max(MIN_MODAL_WIDTH, window.innerWidth - 32));
  return { min: Math.min(MIN_MODAL_WIDTH, max), max };
}

function clampModalWidth(width: number): number {
  const bounds = viewportModalWidth();
  return Math.min(bounds.max, Math.max(bounds.min, width));
}

function IssueModalResizeHandle({
  onResizeStart,
  onResizeKeyDown,
}: {
  onResizeStart: (event: React.PointerEvent) => void;
  onResizeKeyDown: (event: React.KeyboardEvent) => void;
}) {
  const { t } = useT("modals");

  return (
    <button
      type="button"
      aria-label={t(($) => $.common.resize)}
      className="absolute right-0 top-1/2 z-20 flex h-16 w-4 -translate-y-1/2 cursor-ew-resize items-center justify-center rounded-l-md text-muted-foreground/50 hover:bg-accent hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
      onPointerDown={onResizeStart}
      onKeyDown={onResizeKeyDown}
    >
      <GripVertical className="size-3.5" aria-hidden="true" />
    </button>
  );
}

interface IssueDetailModalProps {
  open?: boolean;
  onClose: () => void;
  onOpenChangeComplete?: (open: boolean) => void;
  data?: Record<string, unknown> | null;
}

export function IssueDetailModal({
  open = true,
  onClose,
  onOpenChangeComplete,
  data,
}: IssueDetailModalProps) {
  const { t } = useT("modals");
  const wsId = useWorkspaceId();
  const isMobile = useIsMobile();
  const issueId = typeof data?.issueId === "string" ? data.issueId : "";
  const resolved = useCanonicalIssue(wsId, issueId, { enabled: open && !!issueId });
  const [width, setWidth] = useState(DEFAULT_MODAL_WIDTH);
  const resizeCleanupRef = useRef<(() => void) | null>(null);

  useEffect(() => {
    const updateWidth = () => setWidth((current) => clampModalWidth(current));
    window.addEventListener("resize", updateWidth);
    updateWidth();
    return () => window.removeEventListener("resize", updateWidth);
  }, []);

  useEffect(() => () => resizeCleanupRef.current?.(), []);

  const startResize = useCallback((event: React.PointerEvent) => {
    if (event.button !== 0 || isMobile) return;
    event.preventDefault();
    const startX = event.clientX;
    const startWidth = width;
    const handleMove = (moveEvent: PointerEvent) => {
      setWidth(clampModalWidth(startWidth + moveEvent.clientX - startX));
    };
    const stopResize = () => {
      window.removeEventListener("pointermove", handleMove);
      window.removeEventListener("pointerup", stopResize);
      window.removeEventListener("pointercancel", stopResize);
      resizeCleanupRef.current = null;
    };
    resizeCleanupRef.current?.();
    resizeCleanupRef.current = stopResize;
    window.addEventListener("pointermove", handleMove);
    window.addEventListener("pointerup", stopResize);
    window.addEventListener("pointercancel", stopResize);
  }, [isMobile, width]);

  const resizeWithKeyboard = useCallback((event: React.KeyboardEvent) => {
    if (event.key !== "ArrowLeft" && event.key !== "ArrowRight") return;
    event.preventDefault();
    setWidth((current) => clampModalWidth(current + (event.key === "ArrowRight" ? 32 : -32)));
  }, []);

  const closeButton = (
    <DialogClose
      render={
        <IconButton
          size="icon-sm"
          label={t(($) => $.common.close)}
          tooltipSide="bottom"
        >
          <X />
        </IconButton>
      }
    />
  );

  const detail = !issueId ? (
    <IssueNotFound showBackLink={false} trailing={closeButton} />
  ) : resolved.loadFailed ? (
    <IssueLoadError
      showBackLink={false}
      trailing={closeButton}
      onRetry={resolved.retry}
      isRetrying={resolved.isRetrying}
    />
  ) : resolved.isResolving ? (
    <IssueDetailSkeleton
      sidebar={!isMobile}
      layoutId={ISSUE_MODAL_LAYOUT_ID}
      trailing={closeButton}
    />
  ) : resolved.notFound || !resolved.canonicalId ? (
    <IssueNotFound showBackLink={false} trailing={closeButton} />
  ) : (
    <IssueDetail
      issueId={resolved.canonicalId}
      onDelete={onClose}
      variant="modal"
      defaultSidebarOpen
      layoutId={ISSUE_MODAL_LAYOUT_ID}
      skipInitialRefetch={resolved.hasLoaded}
      trailingActions={closeButton}
    />
  );

  return (
    <Dialog
      open={open}
      onOpenChange={(nextOpen) => {
        if (!nextOpen) onClose();
      }}
      onOpenChangeComplete={onOpenChangeComplete}
    >
      <DialogContent
        showCloseButton={false}
        finalFocus={false}
        className="flex h-[min(900px,calc(100%-2rem))] max-h-[calc(100%-2rem)] min-h-0 flex-col gap-0 overflow-hidden p-0 sm:max-w-none"
        style={{
          width: isMobile ? "calc(100% - 1rem)" : width,
          maxWidth: isMobile ? "calc(100% - 1rem)" : "calc(100% - 2rem)",
        }}
      >
        <DialogTitle className="sr-only">{t(($) => $.common.issue_detail_title)}</DialogTitle>
        <div className="min-h-0 min-w-0 flex-1">{detail}</div>
        {!isMobile && (
          <IssueModalResizeHandle
            onResizeStart={startResize}
            onResizeKeyDown={resizeWithKeyboard}
          />
        )}
      </DialogContent>
    </Dialog>
  );
}
