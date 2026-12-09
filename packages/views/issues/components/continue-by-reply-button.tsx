"use client";

import { CornerDownRight } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@multica/ui/components/ui/tooltip";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { revealComposerFor } from "./composer-focus";

/**
 * The way forward for a run that stopped itself (`agent_blocked`). Its notes
 * are already in the thread, so a retry would replay the same ground; only a
 * reply continues the session. The click lands the user on the comment
 * composer instead of leaving the row as a dead end.
 */
export function ContinueByReplyButton({ issueId, size = "xs", variant = "outline", className, labelClassName }: {
  issueId: string;
  size?: "xs" | "sm";
  variant?: "outline" | "ghost";
  className?: string;
  labelClassName?: string;
}) {
  const { t } = useT("issues");
  return <Button size={size} variant={variant} className={className} onClick={() => revealComposerFor(issueId)}>
    <CornerDownRight />
    <span className={labelClassName}>{t(($) => $.execution_log.reply_to_continue)}</span>
  </Button>;
}

/** Compact form for run rows whose only actions are hover icons. */
export function ContinueByReplyIconButton({ issueId, onContinue }: { issueId: string; onContinue?: () => void }) {
  const { t } = useT("issues");
  return <Tooltip>
    <TooltipTrigger
      render={
        <button
          type="button"
          onClick={() => {
            // A surface that covers the composer (the runs dialog) closes first.
            onContinue?.();
            revealComposerFor(issueId);
          }}
          aria-label={t(($) => $.execution_log.reply_to_continue)}
        />
      }
      className={cn(
        "flex items-center justify-center rounded-xs p-1 text-muted-foreground transition-colors",
        "hover:bg-accent/50 hover:text-foreground",
      )}
    >
      <CornerDownRight className="h-3.5 w-3.5" />
    </TooltipTrigger>
    <TooltipContent>{t(($) => $.execution_log.reply_to_continue_aria)}</TooltipContent>
  </Tooltip>;
}
