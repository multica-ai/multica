"use client";

import { FileText } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { CollectionPageState } from "../../layout/collection-page";
import { AppLink } from "../../navigation";
import { useT } from "../../i18n";

/**
 * Shown when a member opens a `/docs*` URL in a workspace where Docs is
 * turned off (`settings.docs_enabled === false`). Owners and admins get a
 * direct link to the Docs toggle in Workspace Settings; other members get a
 * link back to Inbox.
 */
export function DocsDisabledState() {
  const { t } = useT("docs");
  const wsId = useWorkspaceId();
  const p = useWorkspacePaths();
  const { role } = useCurrentMember(wsId);
  const canManageWorkspace = role === "owner" || role === "admin";

  return (
    <div className="flex h-full flex-col overflow-auto">
      <CollectionPageState
        icon={FileText}
        title={t(($) => $.disabled.title)}
        description={
          canManageWorkspace
            ? t(($) => $.disabled.description_admin)
            : t(($) => $.disabled.description_member)
        }
        actions={
          canManageWorkspace ? (
            <Button
              variant="outline"
              size="sm"
              render={<AppLink href={`${p.settings()}?tab=workspace&section=docs`} />}
              nativeButton={false}
            >
              {t(($) => $.disabled.open_settings)}
            </Button>
          ) : (
            <Button
              variant="outline"
              size="sm"
              render={<AppLink href={p.inbox()} />}
              nativeButton={false}
            >
              {t(($) => $.disabled.back_to_inbox)}
            </Button>
          )
        }
      />
    </div>
  );
}
