"use client";

import { useEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { notificationPreferenceOptions } from "@multica/core/notification-preferences/queries";
import { useResolveAutoArchivePrompt } from "@multica/core/notification-preferences/mutations";
import {
  AUTO_ARCHIVE_PRESETS,
  autoArchivePreferences,
  type AutoArchivePreset,
} from "@multica/core/notification-preferences/auto-archive-presets";
import { useSessionPromptStore } from "@multica/core/session-prompt";
import type { NotificationPreferences } from "@multica/core/types";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { cardVariants } from "@multica/ui/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { cn } from "@multica/ui/lib/utils";
import { toast } from "sonner";
import { useT } from "../../i18n";

const PROMPT_ORDER: readonly AutoArchivePreset[] = ["handled", "completed", "never"];
const AUTO_ARCHIVE_DIALOG_ID = "auto-archive-prompt";

/**
 * Asks a member who archived notifications before auto-archive changed which
 * of their actions should archive them now. Shown once, the first time they
 * open a notification from the Inbox; the answer covers every workspace where
 * it is pending. Closing it keeps what they have.
 */
export function AutoArchivePromptDialog({ wsId, active }: { wsId: string; active: boolean }) {
  const { t } = useT("inbox");
  const { t: tSettings } = useT("settings");
  const { data } = useQuery(notificationPreferenceOptions(wsId));
  const resolve = useResolveAutoArchivePrompt();
  const [choice, setChoice] = useState<AutoArchivePreset>("handled");
  const [answered, setAnswered] = useState(false);
  const [submitting, setSubmitting] = useState(false);

  // Dismiss only after the server records the answer. A failed save leaves the
  // prompt open with the same choice so the member can retry. The promise
  // handlers still run if this panel unmounts first.
  const answer = (preferences: NotificationPreferences) => {
    if (submitting) return;
    setSubmitting(true);
    void resolve.mutateAsync(preferences).then(
      () => {
        setAnswered(true);
      },
      (err: unknown) => {
        setSubmitting(false);
        toast.error(
          err instanceof Error && err.message
            ? err.message
            : tSettings(($) => $.notifications.toast_failed),
        );
      },
    );
  };

  const open = active && !answered && data?.auto_archive_prompt === true;

  useEffect(() => {
    useSessionPromptStore.getState().setDialogOpen(AUTO_ARCHIVE_DIALOG_ID, open);
  }, [open]);
  useEffect(
    () => () => useSessionPromptStore.getState().setDialogOpen(AUTO_ARCHIVE_DIALOG_ID, false),
    [],
  );

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) answer({});
      }}
    >
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{t(($) => $.auto_archive_prompt.title)}</DialogTitle>
          <DialogDescription>{t(($) => $.auto_archive_prompt.description)}</DialogDescription>
        </DialogHeader>
        <div
          role="radiogroup"
          aria-label={t(($) => $.auto_archive_prompt.title)}
          className="flex flex-col gap-2"
        >
          {PROMPT_ORDER.map((preset) => {
            const selected = choice === preset;
            return (
              <button
                key={preset}
                type="button"
                role="radio"
                aria-checked={selected}
                disabled={submitting}
                onClick={() => setChoice(preset)}
                className={cn(
                  cardVariants({ size: "sm", interactive: true, selected }),
                  "gap-1 px-3 py-2.5 text-left outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring",
                )}
              >
                <span className="flex items-center gap-2 text-body font-medium">
                  <span
                    aria-hidden
                    className={cn(
                      "grid size-4 shrink-0 place-content-center rounded-full border border-input",
                      selected && "border-primary",
                    )}
                  >
                    {selected && <span className="size-2 rounded-full bg-primary" />}
                  </span>
                  {tSettings(($) => $.notifications.leaving.auto_presets[preset])}
                  {preset === "handled" && (
                    <Badge variant="neutral" size="sm">
                      {tSettings(($) => $.notifications.leaving.auto_recommended)}
                    </Badge>
                  )}
                </span>
                <span className="pl-6 text-caption text-muted-foreground">
                  {t(($) => $.auto_archive_prompt.options[preset])}
                </span>
              </button>
            );
          })}
        </div>
        <DialogFooter className="items-center sm:justify-between">
          <span className="text-caption text-muted-foreground">
            {t(($) => $.auto_archive_prompt.hint)}
          </span>
          <Button
            disabled={submitting}
            onClick={() => answer(autoArchivePreferences(AUTO_ARCHIVE_PRESETS[choice]))}
          >
            {t(($) => $.auto_archive_prompt.confirm)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
