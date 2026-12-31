"use client";

import { useEffect, useId, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { AlertCircle, Loader2, ShieldCheck, Trash2 } from "@multica/ui/icons";
import {
  formatStorageBytes,
  STORAGE_CLEANUP_AGE_OPTIONS,
  storageCleanupPreviewOptions,
  storageUsageOptions,
  useRunStorageCleanup,
  type StorageCleanupAge,
} from "@multica/core/billing";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { cn } from "@multica/ui/lib/utils";
import { useLocale, useT } from "../i18n";

const DEFAULT_AGE: StorageCleanupAge = 90;

/**
 * Free attachment storage (MUL-11338): pick how old an attachment must be,
 * see how much space that frees, and delete. Only attachments of done or
 * closed issues, and ones nothing uses, are deleted; the server decides what
 * qualifies, and the cleanup deletes only what the preview shown pinned.
 *
 * Only rendered for workspace owners and admins; the server checks again.
 */
export function StorageCleanupDialog({
  wsId,
  open,
  onOpenChange,
  onCleaned,
}: {
  wsId: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onCleaned?: (freedBytes: number) => void;
}) {
  const { t } = useT("billing");
  const locale = useLocale();
  // Every age is previewed up front, so switching between them is instant.
  const preview = useQuery({
    ...storageCleanupPreviewOptions(wsId),
    enabled: open && wsId.length > 0,
  });
  const usage = useQuery(storageUsageOptions(wsId)).data;
  const cleanup = useRunStorageCleanup(wsId);
  const [age, setAge] = useState<StorageCleanupAge>(DEFAULT_AGE);
  const [error, setError] = useState<string | null>(null);
  const ageLabelId = useId();

  useEffect(() => {
    if (!open) return;
    setAge(DEFAULT_AGE);
    setError(null);
  }, [open, wsId]);

  const previewId = preview.data?.previewId ?? "";
  // A preview without an ID cannot be run, so it shows as unavailable.
  const selected = previewId
    ? preview.data?.options.find((option) => option.olderThanDays === age)
    : undefined;
  // Unused files the server could not look for are missing from the figures,
  // not known to be none, so an empty range must not read as nothing to delete.
  const unchecked = !!selected && !!preview.data?.unusedCheckFailed;
  const canRun = previewId !== "" && !!selected && selected.attachmentCount > 0;
  const busy = cleanup.isPending;

  const submit = () => {
    if (!canRun) return;
    setError(null);
    cleanup.mutateAsync({ previewId, olderThanDays: selected.olderThanDays }).then(
      (result) => {
        const size = formatStorageBytes(result.freedBytes, locale);
        // Rows someone else was writing are skipped, not waited for: report
        // those as left over rather than claim the cleanup finished.
        if (result.hasMore || result.remainingCount > 0) {
          toast.success(t(($) => $.storage_cleanup.partial, { size }));
        } else {
          toast.success(t(($) => $.storage_cleanup.success, { size }));
        }
        onCleaned?.(result.freedBytes);
        onOpenChange(false);
      },
      () => setError(t(($) => $.storage_cleanup.error)),
    );
  };

  const description =
    usage && usage.usedBytes !== null && usage.limitBytes !== null
      ? t(($) => $.storage_cleanup.description_usage, {
          used: formatStorageBytes(usage.usedBytes, locale),
          limit: formatStorageBytes(usage.limitBytes, locale),
        })
      : t(($) => $.storage_cleanup.description);

  return (
    <Dialog open={open} onOpenChange={(next) => !busy && onOpenChange(next)}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{t(($) => $.storage_cleanup.title)}</DialogTitle>
          <DialogDescription>{description}</DialogDescription>
        </DialogHeader>

        <div className="space-y-4">
          <div className="space-y-2">
            <p id={ageLabelId} className="text-label font-medium">
              {t(($) => $.storage_cleanup.options_label)}
            </p>
            <div
              role="radiogroup"
              aria-labelledby={ageLabelId}
              className="grid grid-cols-2 gap-2 sm:grid-cols-4"
            >
              {STORAGE_CLEANUP_AGE_OPTIONS.map((days) => {
                const isSelected = days === age;
                return (
                  <button
                    key={days}
                    type="button"
                    role="radio"
                    aria-checked={isSelected}
                    disabled={busy}
                    onClick={() => setAge(days)}
                    className={cn(
                      "h-9 cursor-pointer rounded-md border text-body font-medium transition-colors duration-150 ease-ui-out motion-reduce:transition-none",
                      isSelected
                        ? "border-foreground bg-foreground text-background"
                        : "border-surface-border hover:bg-accent/50",
                    )}
                  >
                    {t(($) => $.storage_cleanup.option_days, { days })}
                  </button>
                );
              })}
            </div>
          </div>

          <div className="space-y-2 rounded-lg border border-surface-border bg-muted/30 p-4">
            <div className="flex items-center justify-between gap-3">
              <span className="text-body text-muted-foreground">
                {t(($) => $.storage_cleanup.estimate_label)}
              </span>
              <span className="text-title font-semibold tabular-nums" aria-live="polite">
                {preview.isPending ? (
                  <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />
                ) : selected ? (
                  formatStorageBytes(selected.totalBytes, locale)
                ) : (
                  "—"
                )}
              </span>
            </div>
            <p className="text-body text-muted-foreground tabular-nums">
              {preview.isPending
                ? "\u00a0"
                : !selected
                  ? t(($) => $.storage_cleanup.unavailable)
                  : selected.attachmentCount === 0
                    ? unchecked
                      ? t(($) => $.storage_cleanup.empty_issues)
                      : t(($) => $.storage_cleanup.empty)
                    : [
                        t(($) => $.storage_cleanup.attachments_count, {
                          count: selected.attachmentCount,
                        }),
                        selected.issueCount > 0 &&
                          t(($) => $.storage_cleanup.issues_count, { count: selected.issueCount }),
                        selected.unusedCount > 0 &&
                          t(($) => $.storage_cleanup.unused_count, { count: selected.unusedCount }),
                      ]
                        .filter(Boolean)
                        .join(" · ")}
            </p>
            {unchecked ? (
              <div className="flex items-start gap-1.5 text-caption leading-5 text-warning">
                <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
                <p className="min-w-0 flex-1">{t(($) => $.storage_cleanup.unused_unchecked)}</p>
                <Button
                  variant="link"
                  size="xs"
                  className="h-5 shrink-0 p-0"
                  disabled={busy || preview.isFetching}
                  onClick={() => void preview.refetch()}
                >
                  {t(($) => $.storage_cleanup.recheck)}
                </Button>
              </div>
            ) : null}
            <p className="flex items-start gap-1.5 text-caption leading-5 text-muted-foreground">
              <ShieldCheck className="mt-0.5 size-3.5 shrink-0" />
              {t(($) => $.storage_cleanup.kept)}
            </p>
          </div>

          {error ? (
            <Alert variant="destructive">
              <AlertCircle />
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          ) : null}
        </div>

        <DialogFooter>
          <Button variant="outline" disabled={busy} onClick={() => onOpenChange(false)}>
            {t(($) => $.storage_cleanup.cancel)}
          </Button>
          <Button variant="destructive" disabled={busy || !canRun} onClick={submit}>
            {busy ? <Loader2 className="animate-spin motion-reduce:animate-none" /> : <Trash2 />}
            {canRun
              ? t(($) => $.storage_cleanup.confirm, {
                  size: formatStorageBytes(selected.totalBytes, locale),
                })
              : t(($) => $.storage_cleanup.confirm_fallback)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
