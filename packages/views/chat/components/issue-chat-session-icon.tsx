"use client";

import { MessageSquare } from "@multica/ui/icons";
import { useWorkspacePaths } from "@multica/core/paths";
import { AppLink } from "../../navigation";
import { useT } from "../../i18n";

/** Inline link to the conversation bound to an issue, in task list rows. */
export function IssueChatSessionIcon({
  issueId,
  sessionId,
  className,
}: {
  issueId: string;
  /** From useIssueChatSessionBindingsMap; omitted renders nothing. */
  sessionId: string | undefined;
  className?: string;
}) {
  const wsPaths = useWorkspacePaths();
  const { t } = useT("issues");
  if (!sessionId) return null;
  return (
    <AppLink
      href={wsPaths.chatSession(sessionId)}
      aria-label={`${issueId}: ${t(($) => $.detail.open_chat_session)}`}
      title={t(($) => $.detail.open_chat_session)}
      onClick={(e) => e.stopPropagation()}
      className={className ?? "inline-flex size-5 shrink-0 items-center justify-center rounded-sm text-muted-foreground hover:bg-surface-hover hover:text-foreground"}
    >
      <MessageSquare className="size-3.5" aria-hidden="true" />
    </AppLink>
  );
}
