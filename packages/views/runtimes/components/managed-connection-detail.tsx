"use client";

import type { ComponentType } from "react";
import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import type { ManagedCloudProvider, ManagedConnectionStatus } from "@multica/core/runtimes/managed-cloud";
import { useT } from "../../i18n";
import { ConnectionSection } from "./connection-section";
import { AlertCircle, Plus } from "@multica/ui/icons";
import { toast } from "sonner";
import type { Agent } from "@multica/core/types";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspacePaths } from "@multica/core/paths";
import { useWorkspacePresenceMap } from "@multica/core/agents";
import { isRuntimeUsableForUser } from "@multica/core/runtimes";
import { runtimeListOptions } from "@multica/core/runtimes/queries";
import { Button } from "@multica/ui/components/ui/button";
import { ManagedBodySkeleton } from "./managed-detail-layout";
import { CollectionPageState } from "../../layout/collection-page";
import { AppLink, useNavigation } from "../../navigation";
import { createPathWithParams } from "../../agents/create/squad-param";
import { ProviderLogo } from "./provider-logo";
import { ManagedStatusBadge, type ManagedBadgeStatus } from "./managed-status-badge";
import { ServingAgentList } from "./runtime-detail";
import { UsageSection } from "./usage-section";
import { agentListOptions, memberListOptions } from "@multica/core/workspace/queries";
import { OBJECT_PAGE_BODY, ObjectIdentity, ObjectPage, ObjectSection } from "../../layout/object-page";

const LAYOUT_ID = "multica_runtime_detail_layout";

type CardProps<T> = { wsId: string; data: T; canManage: boolean };
export function ManagedConnectionDetail<T extends ManagedConnectionStatus>({
  wsId, provider, title, connection, labels, Summary, Configuration,
  ConnectionCard, ExtraConnectionCard, LimitsCard, ManageCard,
}: {
  wsId: string;
  provider: ManagedCloudProvider;
  title: string;
  connection: UseQueryResult<T, Error>;
  labels: {
    status: (status: ManagedBadgeStatus) => string;
    unavailable: string; createAgent: string; configuration: string;
    notConnectedTitle: string; notConnectedHint: string; disconnected: string;
  };
  Summary: ComponentType<{ data: T; agentCount: number }>;
  Configuration: ComponentType;
  ConnectionCard: ComponentType<CardProps<T>>;
  ExtraConnectionCard?: ComponentType<CardProps<T>>;
  LimitsCard: ComponentType<CardProps<T>>;
  ManageCard: ComponentType<{ wsId: string; data: T; boundAgents: Agent[]; onDisconnected: () => void }>;
}) {
  const { t: runtimeText } = useT("runtimes");
  const paths = useWorkspacePaths();
  const navigation = useNavigation();
  const userId = useAuthStore((state) => state.user?.id ?? null);
  const { data: runtimes = [], isLoading: runtimesLoading } = useQuery(
    runtimeListOptions(wsId),
  );
  const { data: agents = [] } = useQuery(agentListOptions(wsId));
  const { data: members = [] } = useQuery(memberListOptions(wsId));
  const { byAgent: presenceMap } = useWorkspacePresenceMap(wsId);

  const segments = [{ href: paths.runtimes(), label: runtimeText(($) => $.page.title) }];
  const leaf = (
    <span className="flex min-w-0 items-center gap-1.5">
      <ProviderLogo provider={provider} className="size-3.5 shrink-0" />
      <span className="truncate">{title}</span>
    </span>
  );

  if (connection.isPending || runtimesLoading) {
    return (
      <ObjectPage type="runtime" layoutId={LAYOUT_ID} segments={segments} leaf={leaf}>
        <ManagedBodySkeleton />
      </ObjectPage>
    );
  }
  const data = connection.data;
  if (connection.isError || data?.available !== true) {
    return (
      <ObjectPage type="runtime" layoutId={LAYOUT_ID} segments={segments} leaf={leaf}>
        <CollectionPageState
          icon={AlertCircle}
          tone="destructive"
          title={
            connection.isError
              ? connection.error.message
              : labels.unavailable
          }
          actions={
            <Button
              size="sm"
              variant="outline"
              render={<AppLink href={paths.runtimes()} />}
              nativeButton={false}
            >
              {runtimeText(($) => $.detail.all_runtimes)}
            </Button>
          }
        />
      </ObjectPage>
    );
  }

  const member = members.find((m) => m.user_id === userId);
  const isAdmin = member?.role === "owner" || member?.role === "admin";
  const providerRuntimes = runtimes.filter(
    (runtime) => runtime.provider === provider,
  );
  const runtime =
    providerRuntimes.find((item) => item.status === "online") ??
    providerRuntimes[0] ??
    null;
  const boundAgents = agents.filter(
    (agent) =>
      !agent.archived_at &&
      providerRuntimes.some((item) => item.id === agent.runtime_id),
  );
  const ready =
    data.configured &&
    data.enabled &&
    data.status === "online" &&
    runtime?.status === "online";

  const failing = data.enabled && data.status === "error" && !!data.lastError;

  return (
    <ObjectPage
      type="runtime"
      layoutId={LAYOUT_ID}
      segments={segments}
      leaf={leaf}
      actions={
        ready && runtime ? (
          <Button
            size="sm"
            onClick={() =>
              navigation.push(
                createPathWithParams(paths.newAgentManual(), {
                  runtime: runtime.id,
                }),
              )
            }
          >
            <Plus aria-hidden="true" className="size-3.5" />
            {labels.createAgent}
          </Button>
        ) : undefined
      }
    >
      <div className={OBJECT_PAGE_BODY}>
        <div className="space-y-3">
          <ObjectIdentity
            media={
              <div className="flex size-12 items-center justify-center rounded-xl border bg-muted/50">
                <ProviderLogo provider={provider} className="size-6" />
              </div>
            }
            title={title}
            trailing={<ManagedStatusBadge connection={data} labelForStatus={labels.status} />}
            description={
              data.configured ? (
                <Summary data={data} agentCount={boundAgents.length} />
              ) : undefined
            }
          />
          {failing && (
            <p
              role="alert"
              className="rounded-lg border border-destructive/20 bg-destructive/5 px-3 py-2 text-caption text-destructive"
            >
              {data.lastError}
            </p>
          )}
        </div>

        {data.configured ? (
          <>
            <ConnectionCard wsId={wsId} data={data} canManage={isAdmin} />
            {ExtraConnectionCard && <ExtraConnectionCard wsId={wsId} data={data} canManage={isAdmin} />}
          </>
        ) : (
          <ConnectionSection title={labels.configuration}>
            <div className="p-4">
              {isAdmin ? (
                <Configuration />
              ) : (
                <div className="py-6 text-center">
                  <p className="text-body font-medium">
                    {labels.notConnectedTitle}
                  </p>
                  <p className="mt-1 text-caption text-muted-foreground">
                    {labels.notConnectedHint}
                  </p>
                </div>
              )}
            </div>
          </ConnectionSection>
        )}

        <ObjectSection
          title={runtimeText(($) => $.page.columns.agents)}
          count={boundAgents.length}
        >
          <ServingAgentList
            agents={boundAgents}
            presenceMap={presenceMap}
            agentHref={(id) => paths.agentDetail(id)}
          />
        </ObjectSection>

        {data.configured && (
          <LimitsCard wsId={wsId} data={data} canManage={isAdmin} />
        )}
        {runtime && isRuntimeUsableForUser(runtime, userId) && (
          <ObjectSection title={runtimeText(($) => $.detail.usage_title)}>
            <UsageSection runtime={runtime} />
          </ObjectSection>
        )}
        {isAdmin && data.configured && (
          <ManageCard
            wsId={wsId}
            data={data}
            boundAgents={boundAgents}
            onDisconnected={() => {
              navigation.replace(paths.runtimes());
              toast.success(labels.disconnected);
            }}
          />
        )}
      </div>
    </ObjectPage>
  );
}

export function ConnectionSummary({ endpoint, agents, workload }: {
  endpoint: string; agents: string; workload: string;
}) {
  return (
    <span className="flex flex-wrap items-center gap-x-1.5">
      <span>{endpoint}</span>
      <span aria-hidden="true">·</span>
      <span>{agents}</span>
      <span aria-hidden="true">·</span>
      <span className="tabular-nums">
        {workload}
      </span>
    </span>
  );
}
