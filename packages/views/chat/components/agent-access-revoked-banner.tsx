"use client";

import { Lock } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { CHAT_COLUMN, CHAT_GUTTER } from "./chat-column";
import { useT } from "../../i18n";

// Sibling of ArchivedAgentBanner / OfflineBanner / NoAgentBanner, in the same
// banner slot above the chat input. Shown when the OPEN session's agent can no
// longer be invoked by this user — the agent was flipped to personal, its
// ownership moved, or the allow-list dropped them (MUL-6380).
//
// The transcript stays readable, because reading is gated by the softer view
// predicate; only running is gated by the invoke predicate the server re-checks
// on every send (MUL-4525). Without this banner the input looked live and the
// user learned about the change from a 403 after typing a message.
export function AgentAccessRevokedBanner({ agentName }: { agentName?: string }) {
  const { t } = useT("chat");
  const name = agentName?.trim() || t(($) => $.offline_banner.fallback_name);
  return (
    <div className={cn(CHAT_GUTTER, "mb-2")}>
      <div
        role="status"
        className={cn(
          CHAT_COLUMN,
          "flex items-center gap-2 rounded-lg bg-warning-soft px-3 py-2 text-caption text-foreground ring-1 ring-inset ring-warning/25",
        )}
      >
        <Lock className="size-3.5 shrink-0 text-warning" aria-hidden />
        <span className="min-w-0 flex-1 leading-snug">
          {t(($) => $.agent_access_revoked_banner, { name })}
        </span>
      </div>
    </div>
  );
}
