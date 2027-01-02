"use client";

import { Server } from "@multica/ui/icons";
import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { cn } from "@multica/ui/lib/utils";
import { AppLink } from "../../navigation";
import { useT } from "../../i18n";
import { CHAT_COLUMN, CHAT_GUTTER } from "./chat-column";

export function RuntimeRequiredBanner({
  agentId,
  agentName,
  canEditAgent = true,
}: {
  agentId: string;
  agentName?: string;
  /** `null` while the viewer's workspace role is unknown (loading or failed). */
  canEditAgent?: boolean | null;
}) {
  const { t } = useT("chat");
  const paths = useWorkspacePaths();
  const name = agentName?.trim() || t(($) => $.runtime_required_banner.fallback_name);

  return (
    <div className={cn(CHAT_GUTTER, "mb-2")}>
      <div
        role="status"
        className={cn(
          CHAT_COLUMN,
          "flex items-center gap-2 rounded-lg bg-warning-soft px-3 py-2 text-caption text-foreground ring-1 ring-inset ring-warning/25",
        )}
      >
        <Server className="size-3.5 shrink-0 text-warning" aria-hidden />
        <span className="min-w-0 flex-1 leading-snug">
          {canEditAgent === false
            ? t(($) => $.runtime_required_banner.message_no_permission, { name })
            : t(($) => $.runtime_required_banner.message, { name })}
        </span>
        {canEditAgent === true && (
          <Button
            variant="outline"
            size="xs"
            className="h-6 shrink-0 bg-surface px-2 text-caption"
            render={
              <AppLink href={`${paths.agentDetail(agentId)}?view=general`} />
            }
            nativeButton={false}
          >
            {t(($) => $.runtime_required_banner.action)}
          </Button>
        )}
      </div>
    </div>
  );
}
