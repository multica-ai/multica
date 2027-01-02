"use client";

import { Archive } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { CHAT_COLUMN, CHAT_GUTTER } from "./chat-column";
import { useT } from "../../i18n";

// Sibling of ArchivedAgentBanner / AgentAccessRevokedBanner / RuntimeRequiredBanner,
// occupying the same banner slot above the chat input. Shown when the conversation
// (or its owning project) is archived and read-only, so the reason stays visible
// above the composer even if the user already has a draft in the editor.
export function ArchivedSessionBanner({
  variant = "session",
}: {
  variant?: "session" | "project";
}) {
  const { t } = useT("chat");
  return (
    <div className={cn(CHAT_GUTTER, "mb-2")}>
      <div
        role="status"
        className={cn(
          CHAT_COLUMN,
          "flex items-center gap-2 rounded-lg bg-muted px-3 py-2 text-caption text-foreground ring-1 ring-inset ring-border",
        )}
      >
        <Archive className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
        <span className="min-w-0 flex-1 leading-snug">
          {variant === "project"
            ? t(($) => $.archived_project_banner)
            : t(($) => $.archived_session_banner)}
        </span>
      </div>
    </div>
  );
}
