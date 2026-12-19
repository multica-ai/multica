"use client";

import { useState } from "react";
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";

export function ChatArchiveAllDialog({
  mode,
  onOpenChange,
  archivableCount,
  protectedCount,
  wakeupSessionCount,
  isPending,
  onConfirm,
}: {
  mode: "all" | "read" | null;
  onOpenChange: (open: boolean) => void;
  archivableCount: number;
  protectedCount: number;
  wakeupSessionCount: number;
  isPending: boolean;
  onConfirm: () => void;
}) {
  const { t } = useT("chat");
  const isOpen = mode !== null && archivableCount > 0;
  const [snapshot, setSnapshot] = useState({
    mode: "all" as "all" | "read",
    archivableCount,
    protectedCount,
    wakeupSessionCount,
  });
  if (
    isOpen &&
    (mode !== snapshot.mode ||
      archivableCount !== snapshot.archivableCount ||
      protectedCount !== snapshot.protectedCount ||
      wakeupSessionCount !== snapshot.wakeupSessionCount)
  ) {
    setSnapshot({
      mode,
      archivableCount,
      protectedCount,
      wakeupSessionCount,
    });
  }
  const displayMode = isOpen ? mode : snapshot.mode;
  const displayArchivableCount = isOpen
    ? archivableCount
    : snapshot.archivableCount;
  const displayProtectedCount = isOpen
    ? protectedCount
    : snapshot.protectedCount;
  const displayWakeupCount = isOpen
    ? wakeupSessionCount
    : snapshot.wakeupSessionCount;
  const hasDetails = displayProtectedCount > 0 || displayWakeupCount > 0;

  return (
    <AlertDialog open={isOpen} onOpenChange={onOpenChange}>
      <AlertDialogContent
        backdropProps={{
          forceRender: true,
          onClick: () => onOpenChange(false),
        }}
      >
        <AlertDialogHeader>
          <AlertDialogTitle>
            {displayMode === "read"
              ? t(($) => $.bulk.confirm_read_title, {
                  count: displayArchivableCount,
                })
              : t(($) => $.bulk.confirm_title, {
                  count: displayArchivableCount,
                })}
          </AlertDialogTitle>
          {hasDetails && (
            <AlertDialogDescription className="flex flex-col gap-1.5">
              {displayProtectedCount > 0 && (
                <span>
                  {t(($) => $.bulk.confirm_protected_note, {
                    count: displayProtectedCount,
                  })}
                </span>
              )}
              {displayWakeupCount > 0 && (
                <span className="text-destructive">
                  {t(($) => $.bulk.confirm_wakeup_warning, {
                    count: displayWakeupCount,
                  })}
                </span>
              )}
            </AlertDialogDescription>
          )}
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>{t(($) => $.bulk.confirm_cancel)}</AlertDialogCancel>
          <Button
            variant="destructive"
            disabled={isPending || archivableCount === 0}
            onClick={onConfirm}
          >
            {displayMode === "read"
              ? t(($) => $.bulk.confirm_read_action)
              : t(($) => $.bulk.confirm_action)}
          </Button>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
