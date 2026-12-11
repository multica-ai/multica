"use client";

import { useState } from "react";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Building2 } from "@multica/ui/icons";
import { useCurrentWorkspace } from "@multica/core/paths";
import type { AppAccountScope, AppConnection, AppsOverview } from "@multica/core/types";
import { accountFor } from "../../common/app-status";
import { ConnectAppDialog } from "../../common/connect-app-dialog";
import { ObjectSection, ObjectSectionCard } from "../../layout/object-page";
import { useT } from "../../i18n";
import { AccountRow, type AccountRowHandlers } from "./account-row";
import { AppAccountDialog } from "./app-account-dialog";
import { DisconnectAccountDialog } from "./disconnect-account-dialog";

/** The workspace's team account and the viewer's own account for this app. */
export function AppAccountsSection({
  slug,
  name,
  logo,
  overview,
}: {
  slug: string;
  name: string;
  logo?: string;
  overview: AppsOverview;
}) {
  const { t } = useT("settings");
  const workspace = useCurrentWorkspace()?.name ?? t(($) => $.page.workspace_fallback);
  const [connecting, setConnecting] = useState<{ scope: AppAccountScope; initialStep?: "disclosure" | "auth" } | null>(null);
  const [activity, setActivity] = useState<AppAccountScope | null>(null);
  const [disconnecting, setDisconnecting] = useState<{ scope: AppAccountScope; connection: AppConnection } | null>(null);
  const on: AccountRowHandlers = {
    connect: (scope) => setConnecting({ scope }),
    activity: setActivity,
    disconnect: (scope, connection) => setDisconnecting({ scope, connection }),
  };

  const isLarkCLI = slug.trim().toLowerCase() === "feishu";
  const personalAccount = accountFor(overview, "personal", slug);
  const larkMeta = isLarkCLI ? personalAccount?.metadata : undefined;
  const grantedDomainCount = larkMeta?.granted_domains?.length ?? 0;
  const personalTitle = isLarkCLI && larkMeta?.brand ? (
    <span className="inline-flex items-center gap-1.5">
      <span>{t(($) => $.connected_apps.owner.personal)}</span>
      <Badge variant="outline" className="text-micro font-normal">
        {larkMeta.brand === "lark"
          ? t(($) => $.connected_apps.lark_connect.region_lark)
          : t(($) => $.connected_apps.lark_connect.region_feishu)}
      </Badge>
    </span>
  ) : (
    t(($) => $.connected_apps.owner.personal)
  );
  const personalSubtitleText = isLarkCLI && personalAccount?.status === "active"
    ? [
        larkMeta?.account_name,
        grantedDomainCount > 0
          ? t(($) => $.connected_apps.lark_connect.granted_domains_summary, { count: grantedDomainCount })
          : null,
        t(($) => $.connected_apps.app_page.your_account_hint),
      ]
        .filter(Boolean)
        .join(" · ")
    : t(($) => $.connected_apps.app_page.your_account_hint);

  return (
    <ObjectSection title={t(($) => $.connected_apps.app_page.accounts_title)}>
      <p className="-mt-1 text-caption text-muted-foreground">
        {t(($) => $.connected_apps.app_page.accounts_description, { app: name, workspace })}
      </p>
      <ObjectSectionCard>
        {isLarkCLI ? (
          <div className="flex items-center gap-3 px-4 py-3">
            <div className="min-w-0 flex-1 space-y-0.5">
              <div className="flex items-center gap-1.5 truncate text-body font-medium">
                <Building2 className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
                <span>{t(($) => $.connected_apps.owner.team)}</span>
                <Badge variant="secondary" className="text-micro font-normal">
                  {t(($) => $.connected_apps.lark_connect.team_coming_soon_badge)}
                </Badge>
              </div>
              <p className="text-caption text-muted-foreground">
                {t(($) => $.connected_apps.lark_connect.team_coming_soon_hint)}
              </p>
            </div>
          </div>
        ) : (
          <AccountRow
            scope="team"
            slug={slug}
            name={name}
            overview={overview}
            title={t(($) => $.connected_apps.owner.team)}
            subtitle={
              <p className="truncate text-caption text-muted-foreground">
                {t(($) => $.connected_apps.app_page.team_account_hint, { workspace })}
              </p>
            }
            on={on}
          />
        )}
        <div className="relative">
          <AccountRow
            scope="personal"
            slug={slug}
            name={name}
            overview={overview}
            title={personalTitle}
            subtitle={
              <div className="flex items-center gap-2">
                <p className="truncate text-caption text-muted-foreground">{personalSubtitleText}</p>
                {isLarkCLI && personalAccount?.status === "active" && (
                  <Button
                    size="xs"
                    variant="outline"
                    className="shrink-0"
                    onClick={() => setConnecting({ scope: "personal", initialStep: "auth" })}
                  >
                    {t(($) => $.connected_apps.lark_connect.manage_scopes)}
                  </Button>
                )}
              </div>
            }
            on={on}
          />
        </div>
      </ObjectSectionCard>

      {connecting && (
        <ConnectAppDialog
          open
          onOpenChange={(open) => { if (!open) setConnecting(null); }}
          scope={connecting.scope}
          slug={slug}
          name={name}
          logo={logo}
          initialStep={connecting.initialStep}
        />
      )}
      {activity && <AppAccountDialog scope={activity} slug={slug} name={name} onClose={() => setActivity(null)} />}
      {disconnecting && (
        <DisconnectAccountDialog
          scope={disconnecting.scope}
          connectionId={disconnecting.connection.id}
          slug={slug}
          name={name}
          logo={logo}
          onClose={() => setDisconnecting(null)}
        />
      )}
    </ObjectSection>
  );
}
