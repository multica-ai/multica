"use client";

import { useEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { agentListOptions } from "@multica/core/workspace/queries";
import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { ActorAvatar } from "../../common/actor-avatar";
import { AppLink, useNavigation } from "../../navigation";
import { useT } from "../../i18n";
import { ChannelConnectDialog } from "./channel-connect-dialog";
import { ChannelDisconnectDialog } from "./channel-disconnect-dialog";
import { IntegrationChannelIcon } from "./integration-channel-icon";
import {
  SETTINGS_ANCHOR_ATTR,
  SettingsCard,
  SettingsTab,
} from "./settings-layout";
import {
  CHANNEL_INTEGRATIONS,
  type ChannelIntegration,
  settingsHref,
  showWecomInSettings,
} from "./settings-navigation";
import {
  useMessagingChannels,
  type ChannelConnection,
} from "./use-messaging-channels";

// Channels where an agent owner (not only a workspace admin) can connect/manage
// their own agent's bot — mirrors `useMessagingChannels().canManage`.
const OWNER_OR_ADMIN_CHANNELS = new Set<ChannelIntegration>([
  "lark",
  "slack",
  "dingtalk",
  "weixin",
]);

export function ChannelsTab() {
  const { t } = useT("settings");
  const navigation = useNavigation();
  const paths = useWorkspacePaths();
  const { wsId, queries, connections, isAdmin, available } =
    useMessagingChannels();
  const agentsQuery = useQuery(agentListOptions(wsId));
  const agents = agentsQuery.data ?? [];
  const [connecting, setConnecting] = useState<ChannelIntegration | null>(null);
  const [disconnecting, setDisconnecting] = useState<ChannelConnection | null>(
    null,
  );
  const legacyDetail = navigation.searchParams.get("integration");
  useEffect(() => {
    if (legacyDetail)
      navigation.replace(
        settingsHref(navigation.pathname, navigation.searchParams, "channels"),
      );
  }, [legacyDetail, navigation]);

  return (
    <SettingsTab title={t(($) => $.page.tabs.channels)} scope="workspace">
      <SettingsCard>
        {CHANNEL_INTEGRATIONS.filter((id) => {
          const query = queries[id];
          if (query.isError) return true;
          if (id === "wecom") return showWecomInSettings(queries.wecom.data);
          return isAdmin || query.data?.configured || query.isPending;
        }).map((id) => {
          const query = queries[id];
          const orphaned =
            isAdmin && agentsQuery.isSuccess
              ? connections.filter(
                  (entry) =>
                    entry.channel === id &&
                    !agents.some(
                      (agent) => agent.id === entry.installation.agent_id,
                    ),
                )
              : [];
          const connectedAgents = agents.filter((agent) =>
            connections.some(
              (entry) =>
                entry.channel === id &&
                entry.installation.agent_id === agent.id,
            ),
          );
          return (
            <div
              key={id}
              {...{ [SETTINGS_ANCHOR_ATTR]: id }}
              className="flex flex-wrap items-center justify-between gap-x-3 gap-y-2 px-4 py-4 scroll-mt-6 transition-colors duration-700 data-[flash=true]:bg-surface-selected"
            >
              <div className="flex min-w-0 flex-1 basis-48 items-center gap-3 sm:flex-initial">
                <IntegrationChannelIcon channel={id} />
                <div className="min-w-0 flex-1">
                  <span className="block text-body font-medium leading-5">
                    {t(($) => $[id].section_title)}
                  </span>
                  <span className="block text-caption leading-4 text-muted-foreground">
                    {OWNER_OR_ADMIN_CHANNELS.has(id)
                      ? t(($) => $.channels.owner_or_admin)
                      : t(($) => $.channels.admin_only)}
                  </span>
                </div>
              </div>
              <div className="ml-auto flex min-w-0 max-w-full flex-wrap items-center justify-end gap-x-2 gap-y-1 text-right sm:flex-1 sm:basis-40">
                {query.isError || agentsQuery.isError ? (
                  <span
                    role="alert"
                    className="whitespace-nowrap text-caption text-muted-foreground"
                  >
                    {t(($) => $.integrations.status_unknown)}
                  </span>
                ) : query.isPending || agentsQuery.isPending ? (
                  <span className="whitespace-nowrap text-caption text-muted-foreground">
                    {t(($) => $.integrations.status_loading)}
                  </span>
                ) : connectedAgents.length || orphaned.length ? (
                  connectedAgents.map((agent) => (
                    <AppLink
                      key={agent.id}
                      href={`${paths.agentDetail(agent.id)}?view=channels`}
                      className="flex min-w-0 items-center gap-1.5 rounded-md px-1 py-0.5 text-caption hover:bg-surface-hover focus-visible:outline-2 focus-visible:outline-ring"
                    >
                      <ActorAvatar
                        actorType="agent"
                        actorId={agent.id}
                        size="xs"
                        profileLink={false}
                      />
                      <span className="max-w-32 truncate">{agent.name}</span>
                    </AppLink>
                  ))
                ) : !query.data?.configured && isAdmin ? (
                  <span className="whitespace-nowrap text-caption text-muted-foreground">
                    {t(($) => $.channels.unavailable)}
                  </span>
                ) : (
                  <span className="whitespace-nowrap text-caption text-muted-foreground">
                    {t(($) => $.channels.disconnected)}
                  </span>
                )}
                {orphaned.map((entry) => (
                  <span
                    key={entry.installation.id}
                    className="inline-flex shrink-0 items-center gap-2 whitespace-nowrap text-caption text-muted-foreground"
                  >
                    {t(($) => $.channels.agent_unavailable)}
                    <Button
                      size="xs"
                      variant="ghost"
                      onClick={() => setDisconnecting(entry)}
                    >
                      {t(($) => $.channels.disconnect)}
                    </Button>
                  </span>
                ))}
                {(connectedAgents.length > 0 || orphaned.length > 0) &&
                !query.isPending &&
                !query.isError &&
                !query.data?.configured &&
                isAdmin ? (
                  <span className="whitespace-nowrap text-caption text-muted-foreground">
                    · {t(($) => $.channels.unavailable)}
                  </span>
                ) : null}
              </div>
              {query.isError ? (
                <Button
                  size="xs"
                  variant="outline"
                  className="ml-auto shrink-0 sm:ml-0"
                  onClick={() => void query.refetch()}
                >
                  {t(($) => $.lark.install_retry)}
                </Button>
              ) : isAdmin && available(id) ? (
                <Button
                  size="sm"
                  variant="outline"
                  className="ml-auto shrink-0 sm:ml-0"
                  disabled={
                    !agents.some(
                      (agent) =>
                        !agent.archived_at &&
                        !connectedAgents.some(
                          (connected) => connected.id === agent.id,
                        ),
                    )
                  }
                  onClick={() => setConnecting(id)}
                >
                  {t(($) => $.channels.connect)}
                </Button>
              ) : null}
            </div>
          );
        })}
      </SettingsCard>
      <ChannelConnectDialog
        key={connecting ?? "closed"}
        agents={agents}
        initialChannel={connecting ?? undefined}
        open={connecting !== null}
        onOpenChange={(open) => {
          if (!open) setConnecting(null);
        }}
      />
      {disconnecting ? (
        <ChannelDisconnectDialog
          connection={disconnecting}
          open
          onOpenChange={(open) => {
            if (!open) setDisconnecting(null);
          }}
        />
      ) : null}
    </SettingsTab>
  );
}
