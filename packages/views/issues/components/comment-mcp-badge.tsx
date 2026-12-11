"use client";

import { ArrowUpRight, Plug } from "@multica/ui/icons";
import { paths, useCurrentWorkspace } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import type { TimelineEntry } from "@multica/core/types";
import { Tooltip, TooltipContent, TooltipTrigger } from "@multica/ui/components/ui/tooltip";
import { cn } from "@multica/ui/lib/utils";
import { AppLink, useOptionalNavigation } from "../../navigation";
import { useT } from "../../i18n";

const BADGE_CLASS =
  "inline-flex min-w-0 max-w-44 shrink-0 items-center gap-1 rounded-sm border border-border bg-muted px-1.5 py-0.5 text-micro font-medium text-muted-foreground";

type CommentMcpBadgeProps = {
  entry: Pick<TimelineEntry, "id" | "actor_type" | "actor_id" | "actor_source" | "actor_source_label">;
  currentUserId?: string;
  className?: string;
};

/**
 * Explicit source marker for comments authored through external Multica MCP
 * (MUL-10961). Renders nothing (without subscribing to workspace hooks) for
 * ordinary web/desktop/CLI/agent comments.
 *
 * Every viewer sees the badge and hover details; the comment's own non-guest
 * author can also click through to the matching entry in Settings -> Multica MCP -> Logs.
 */
export function CommentMcpBadge(props: CommentMcpBadgeProps) {
  if (props.entry.actor_source === "agent_supplied") {
    return <AgentSuppliedBadge className={props.className} />;
  }
  if (props.entry.actor_source !== "mcp") return null;
  return <CommentMcpBadgeInner {...props} />;
}

function AgentSuppliedBadge({ className }: { className?: string }) {
  const { t } = useT("issues");
  return (
    <span className={cn(BADGE_CLASS, className)}>
      <Plug className="size-3 shrink-0" aria-hidden="true" />
      <span className="truncate">{t(($) => $.comment.agent_supplied)}</span>
    </span>
  );
}

function CommentMcpBadgeInner({
  entry,
  currentUserId,
  className,
}: CommentMcpBadgeProps) {
  const { t } = useT("issues");
  const workspace = useCurrentWorkspace();
  const navigation = useOptionalNavigation();
  const member = useCurrentMember(workspace?.id ?? "");

  const clientLabel = entry.actor_source_label?.trim() || "";
  const chipLabel = clientLabel
    ? t(($) => $.comment.mcp_source.badge_with_client, { client: clientLabel })
    : t(($) => $.comment.mcp_source.badge);

  const isOwn = entry.actor_type === "member" && !!currentUserId && entry.actor_id === currentUserId;
  const canOpenLogs = isOwn && member.role !== "guest" && !!workspace?.slug && !!navigation;
  const logsHref = canOpenLogs
    ? `${paths.workspace(workspace.slug).settings()}?tab=multica-mcp&view=logs&comment=${encodeURIComponent(entry.id)}`
    : null;

  const trigger = logsHref ? (
    <AppLink
      href={logsHref}
      data-slot="comment-mcp-badge"
      className={cn(
        BADGE_CLASS,
        "transition-colors hover:border-ring/50 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring",
        className,
      )}
    >
      <Plug className="size-3 shrink-0" aria-hidden="true" />
      <span className="truncate">{chipLabel}</span>
    </AppLink>
  ) : (
    <span
      data-slot="comment-mcp-badge"
      className={cn(BADGE_CLASS, "cursor-default", className)}
    >
      <Plug className="size-3 shrink-0" aria-hidden="true" />
      <span className="truncate">{chipLabel}</span>
    </span>
  );

  return (
    <Tooltip>
      <TooltipTrigger render={trigger} />
      <TooltipContent side="top" className="max-w-72">
        <div className="flex items-center gap-1.5 font-medium">
          <Plug className="size-3 shrink-0" aria-hidden="true" />
          <span>{t(($) => $.comment.mcp_source.tooltip_title)}</span>
        </div>
        {clientLabel ? (
          <div className="mt-0.5 text-micro opacity-80">
            {t(($) => $.comment.mcp_source.tooltip_client, { client: clientLabel })}
          </div>
        ) : null}
        {logsHref ? (
          <div className="mt-1 inline-flex items-center gap-0.5 text-micro opacity-90">
            <span>{t(($) => $.comment.mcp_source.tooltip_view_log)}</span>
            <ArrowUpRight className="size-3 shrink-0" aria-hidden="true" />
          </div>
        ) : null}
      </TooltipContent>
    </Tooltip>
  );
}
