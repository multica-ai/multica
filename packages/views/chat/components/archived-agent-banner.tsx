"use client";

import { Archive } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { CHAT_COLUMN, CHAT_GUTTER } from "./chat-column";
import { useT } from "../../i18n";

// Sibling of OfflineBanner / NoAgentBanner, occupying the same banner slot
// above the chat input. Shown when the open session's agent has been archived
// (retired): the input above is disabled and this banner explains that the
// conversation is read-only history — the agent can no longer reply.
//
// Layout comes from the shared CHAT_GUTTER / CHAT_COLUMN pair, same as its
// siblings, so the banner's edges line up with the input at every surface width.
export function ArchivedAgentBanner({ agentName }: { agentName?: string }) {
  const { t } = useT("chat");
  const name = agentName?.trim() || t(($) => $.offline_banner.fallback_name);
  return (
    <div className={cn(CHAT_GUTTER, "mb-2")}>
      <div className={cn(CHAT_COLUMN, "flex items-center gap-2 rounded-lg bg-surface px-3 py-2 text-caption text-muted-foreground ring-1 ring-inset ring-surface-border")}>
        <Archive className="size-3.5 shrink-0" />
        <span className="min-w-0 flex-1 leading-snug">
          {t(($) => $.archived_agent_banner, { name })}
        </span>
      </div>
    </div>
  );
}
