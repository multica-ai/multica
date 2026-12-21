"use client";

import { useEffect, useState } from "react";
import { useQueries } from "@tanstack/react-query";
import { motion } from "motion/react";
import { toast } from "sonner";
import { AlertCircle, Loader2, Trash2 } from "@multica/ui/icons";
import { useReducedMotion } from "@multica/core/appearance";
import {
  formatStorageBytes,
  STORAGE_CLEANUP_AGE_OPTIONS,
  storageCleanupPreviewOptions,
  useRunStorageCleanup,
  type StorageCleanupAge,
} from "@multica/core/billing";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import { AnimatedHeight } from "@multica/ui/components/ui/animated-height";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { UI_SPRING_SNAPPY } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { useLocale, useT } from "../i18n";

const DEFAULT_AGE: StorageCleanupAge = 90;

/**
 * Free attachment storage (MUL-11338): pick how old an attachment must be,
 * see how much space that frees, and delete. Only attachments on issues that
 * are done or closed are deleted; the server decides what qualifies and the
 * cleanup runs against the cutoff the chosen preview returned.
 *
 * Only rendered for workspace owners and admins; the server checks again.
 */
export function StorageCleanupDialog({
  wsId,
  open,
  onOpenChange,
}: {
  wsId: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useT("billing");
  const locale = useLocale();
  const reduceMotion = useReducedMotion();
  const previews = useQueries({
    queries: STORAGE_CLEANUP_AGE_OPTIONS.map((days) => ({
      ...storageCleanupPreviewOptions(wsId, days),
      enabled: open && wsId.length > 0,
    })),
  });
  const cleanup = useRunStorageCleanup(wsId);
  const [age, setAge] = useState<StorageCleanupAge>(DEFAULT_AGE);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!open) return;
    setAge(DEFAULT_AGE);
    setError(null);
  }, [open, wsId]);

  const selected = previews[STORAGE_CLEANUP_AGE_OPTIONS.indexOf(age)]?.data;
  const canRun =
    !!selected && selected.createdBefore !== "" && selected.attachmentCount > 0;
  const busy = cleanup.isPending;

  const submit = () => {
    if (!canRun) return;
    setError(null);
    cleanup.mutateAsync(selected.createdBefore).then(
      (result) => {
        const size = formatStorageBytes(result.freedBytes, locale);
        if (result.hasMore) {
          toast.success(t(($) => $.storage_cleanup.partial, { size }));
        } else {
          toast.success(t(($) => $.storage_cleanup.success, { size }));
        }
        onOpenChange(false);
      },
      () => setError(t(($) => $.storage_cleanup.error)),
    );
  };

  return (
    <Dialog open={open} onOpenChange={(next) => !busy && onOpenChange(next)}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{t(($) => $.storage_cleanup.title)}</DialogTitle>
          <DialogDescription>{t(($) => $.storage_cleanup.description)}</DialogDescription>
        </DialogHeader>

        <AnimatedHeight contentClassName="space-y-4">
          <div
            role="radiogroup"
            aria-label={t(($) => $.storage_cleanup.options_label)}
            className="space-y-2"
          >
            {STORAGE_CLEANUP_AGE_OPTIONS.map((days, index) => {
              const isSelected = days === age;
              const preview = previews[index];
              return (
                <button
                  key={days}
                  type="button"
                  role="radio"
                  aria-checked={isSelected}
                  disabled={busy}
                  onClick={() => setAge(days)}
                  className={cn(
                    "flex w-full cursor-pointer items-center gap-3 rounded-lg border px-4 py-3 text-left text-body transition-[border-color,background-color] duration-150 ease-ui-out motion-reduce:transition-none",
                    isSelected
                      ? "border-foreground bg-accent/30"
                      : "border-surface-border hover:bg-accent/50",
                  )}
                >
                  <span
                    aria-hidden="true"
                    className={cn(
                      "flex size-4 shrink-0 items-center justify-center rounded-full border transition-colors duration-150 ease-ui-out motion-reduce:transition-none",
                      isSelected ? "border-foreground" : "border-muted-foreground/50",
                    )}
                  >
                    {isSelected ? (
                      <motion.span
                        initial={reduceMotion ? false : { scale: 0.4, opacity: 0 }}
                        animate={{ scale: 1, opacity: 1 }}
                        transition={reduceMotion ? { duration: 0 } : UI_SPRING_SNAPPY}
                        className="size-2 rounded-full bg-foreground"
                      />
                    ) : null}
                  </span>
                  <span className="flex-1">
                    {days === 365
                      ? t(($) => $.storage_cleanup.option_year)
                      : t(($) => $.storage_cleanup.option_days, { days })}
                  </span>
                  <span className="tabular-nums text-muted-foreground">
                    {preview?.isPending ? (
                      <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />
                    ) : preview?.isError || !preview?.data ? (
                      t(($) => $.storage_cleanup.option_unavailable)
                    ) : preview.data.attachmentCount === 0 ? (
                      t(($) => $.storage_cleanup.option_empty)
                    ) : (
                      formatStorageBytes(preview.data.totalBytes, locale)
                    )}
                  </span>
                </button>
              );
            })}
          </div>

          <p className="text-caption leading-5 text-muted-foreground">
            {t(($) => $.storage_cleanup.warning)}
          </p>

          {error ? (
            <Alert variant="destructive">
              <AlertCircle />
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          ) : null}
        </AnimatedHeight>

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
