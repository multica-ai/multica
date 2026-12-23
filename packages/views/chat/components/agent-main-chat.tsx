"use client";

import { ApiError, errorCode } from "@multica/core/api";
import { useEffect } from "react";
import { useCreateChatSession } from "@multica/core/chat/mutations";
import { useWorkspaceId } from "@multica/core/hooks";
import { useRequiredWorkspaceSlug, useWorkspacePaths } from "@multica/core/paths";
import { getCurrentSlug } from "@multica/core/platform";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";
import { useNavigation } from "../../navigation";

export function AgentMainChat({ agentId, squadId }: { agentId: string; squadId?: string }) {
  const workspaceId = useWorkspaceId();
  const slug = useRequiredWorkspaceSlug();
  const base = useWorkspacePaths().chat();
  const { replace } = useNavigation();
  const { t } = useT("chat");
  const { mutate, data, isError, error } = useCreateChatSession();
  const { t: common } = useT("common");
  const open = () => mutate({ workspaceId, agent_id: agentId, squad_id: squadId, agent_chat: "main" });

  useEffect(() => {
    // Wait for mount effects to settle. A Strict Mode remount unsubscribes
    // the first mutation observer, which would leave the page pending.
    let active = true;
    queueMicrotask(() => {
      if (active && workspaceId && getCurrentSlug() === slug) {
        mutate({ workspaceId, agent_id: agentId, squad_id: squadId, agent_chat: "main" });
      }
    });
    return () => {
      active = false;
    };
  }, [agentId, squadId, workspaceId, slug, mutate]);

  useEffect(() => {
    if (data && data.workspace_id === workspaceId && getCurrentSlug() === slug) {
      replace(`${base}?session=${encodeURIComponent(data.id)}`);
    }
  }, [data, workspaceId, slug, replace, base]);

  return (
    <div className="flex flex-1 items-center justify-center gap-2 text-body text-muted-foreground">
      {isError ? (
        <>
          <span role="alert">
            {errorCode(error) === "squad_unavailable"
              ? t(($) => $.page.squad_unavailable)
              : errorCode(error) === "agent_archived"
                ? t(($) => $.input.placeholder_archived_agent)
                : error instanceof ApiError && error.status === 403
                  ? t(($) => $.page.agent_link_no_access)
                  : t(($) => $.page.open_failed)}
          </span>
          <Button size="sm" variant="outline" onClick={open}>
            {t(($) => $.message_list.retry_action)}
          </Button>
        </>
      ) : (
        common(($) => $.loading)
      )}
    </div>
  );
}
