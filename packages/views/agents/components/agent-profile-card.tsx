"use client";

import { useQuery } from "@tanstack/react-query";
import type { Agent, AgentRuntime, SourceTaskRuntime } from "@multica/core/types";
import { useAgentPresenceDetail } from "@multica/core/agents";
import { useWorkspaceId } from "@multica/core/hooks";
import {
  deriveRuntimeHealth,
  providerDisplayName,
  runtimeDisplayLabel,
  type RuntimeHealth,
} from "@multica/core/runtimes";
import { agentListOptions, memberListOptions } from "@multica/core/workspace/queries";
import { resolvePublicFileUrl } from "@multica/core/workspace/avatar-url";
import { runtimeListOptions } from "@multica/core/runtimes/queries";
import { useWorkspacePaths } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { ActorAvatar as ActorAvatarBase } from "@multica/ui/components/common/actor-avatar";
import { Settings2 } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { AppLink } from "../../navigation";
import { HealthIcon } from "../../runtimes/components/shared";
import { availabilityConfig } from "../presence";
import { VisibilityBadge } from "./visibility-badge";
import { SmartRuntimeAgentBadge } from "./agent-runtime-hover";
import { useT } from "../../i18n";

interface AgentProfileCardProps {
  agentId: string;
  sourceTaskRuntime?: SourceTaskRuntime | null;
}

function trimString(value: unknown): string {
  return typeof value === "string" ? value.trim() : "";
}

function sourceTaskRuntimeToAgentRuntime(
  sourceTaskRuntime: SourceTaskRuntime,
): AgentRuntime | null {
  const runtimeId = trimString(sourceTaskRuntime.runtime_id);
  const runtimeName = trimString(sourceTaskRuntime.runtime_name);
  const hintName =
    sourceTaskRuntime.runtime_config_hint?.kind === "agent"
      ? trimString(sourceTaskRuntime.runtime_config_hint.runtime_name)
      : "";
  const provider = trimString(sourceTaskRuntime.runtime_provider);
  const providerLabel = provider ? providerDisplayName(provider) : "";
  const customName = trimString(sourceTaskRuntime.runtime_custom_name) || null;
  const runtimeMode =
    sourceTaskRuntime.runtime_mode === "cloud" ? "cloud" : "local";
  const ownerId = trimString(sourceTaskRuntime.runtime_owner_id) || null;
  if (
    !runtimeName &&
    !hintName &&
    !customName &&
    !provider &&
    !ownerId &&
    runtimeMode !== "cloud"
  ) {
    return null;
  }
  const name = runtimeName || hintName || providerLabel || runtimeId;
  return {
    id: runtimeId,
    workspace_id: "",
    daemon_id: null,
    name,
    custom_name: customName,
    runtime_mode: runtimeMode,
    provider,
    launch_header: provider,
    status:
      sourceTaskRuntime.runtime_status === "offline" ? "offline" : "online",
    device_info: "",
    metadata: {},
    owner_id: ownerId,
    visibility: "private",
    profile_id: null,
    last_seen_at: sourceTaskRuntime.runtime_last_seen_at ?? null,
    created_at: "",
    updated_at: "",
  };
}

function sourceTaskRuntimeModelLabel(
  sourceTaskRuntime: SourceTaskRuntime,
): string {
  const hint = sourceTaskRuntime.runtime_config_hint;
  if (hint?.kind === "agent") {
    const fromHint = trimString(hint.model_label) || trimString(hint.model_name);
    if (fromHint) return fromHint;
  }
  return trimString(sourceTaskRuntime.effective_model);
}

export function AgentProfileCard({
  agentId,
  sourceTaskRuntime,
}: AgentProfileCardProps) {
  const { t } = useT("agents");
  const wsId = useWorkspaceId();
  const { role } = useCurrentMember(wsId);
  const canOpenProfile = role !== null && role !== "guest";
  const p = useWorkspacePaths();
  const { data: agents = [], isLoading: agentsLoading } = useQuery(agentListOptions(wsId));
  const { data: members = [] } = useQuery(memberListOptions(wsId));
  const { data: runtimes = [] } = useQuery({
    ...runtimeListOptions(wsId),
    enabled: canOpenProfile,
  });

  const agent = agents.find((a) => a.id === agentId);

  if (agentsLoading && !agent) {
    return (
      <div className="flex items-center gap-3">
        <Skeleton className="h-10 w-10 rounded-full" />
        <div className="flex-1 space-y-1.5">
          <Skeleton className="h-4 w-28" />
          <Skeleton className="h-3 w-20" />
        </div>
      </div>
    );
  }

  if (!agent) {
    return (
      <div className="text-caption text-muted-foreground">{t(($) => $.profile_card.unavailable)}</div>
    );
  }

  // Smart agents leave the template's runtime_id empty; the agent list
  // payload carries the viewer's effective runtime configuration, so the
  // card resolves the runtime and model the agent would actually use for
  // this member instead of reading "Unknown runtime". When hovering a comment
  // authored by a specific run, prefer that run's hydrated snapshot so cross-
  // issue comments reflect the machine/model that actually produced the reply.
  const isSmart = agent.share_runtime === false;
  const current = agent.runtime_config_summary?.current ?? null;
  const sourceRuntimeId = trimString(sourceTaskRuntime?.runtime_id);
  const runtime = sourceTaskRuntime
    ? ((canOpenProfile && sourceRuntimeId
        ? runtimes.find((r) => r.id === sourceRuntimeId)
        : null) ?? sourceTaskRuntimeToAgentRuntime(sourceTaskRuntime))
    : canOpenProfile
      ? (runtimes.find(
          (r) => r.id === (isSmart ? current?.runtime_id ?? "" : agent.runtime_id),
        ) ?? null)
      : null;
  const ownerId = sourceTaskRuntime
    ? (runtime?.owner_id ?? sourceTaskRuntime.runtime_owner_id ?? agent.owner_id)
    : agent.owner_id;
  const owner = ownerId
    ? members.find((m) => m.user_id === ownerId) ?? null
    : null;
  const displayModel = sourceTaskRuntime
    ? sourceTaskRuntimeModelLabel(sourceTaskRuntime)
    : isSmart && current
      ? current.source === "user_preference"
        ? current.runtime_id
          ? current.model
          : ""
        : current.strategy === "recommended"
          ? (agent.runtime_config_summary?.recommended.model ?? "")
          : current.runtime_id
            ? current.model
            : agent.model
      : agent.model;
  const displayThinkingLevel = sourceTaskRuntime
    ? sourceTaskRuntime.effective_thinking_level !== undefined
      ? trimString(sourceTaskRuntime.effective_thinking_level)
      : isSmart
        ? ""
        : agent.thinking_level
    : isSmart && current
      ? current.source === "user_preference"
        ? current.runtime_id
          ? current.thinking_level
          : ""
        : current.strategy === "recommended"
          ? (agent.runtime_config_summary?.recommended.thinking_level ?? "")
          : current.runtime_id
            ? current.thinking_level
            : agent.thinking_level
      : agent.thinking_level;
  const isArchived = !!agent.archived_at;
  const initials = agent.name
    .split(" ")
    .map((w) => w[0])
    .join("")
    .toUpperCase()
    .slice(0, 2);

  return (
    // `group` enables the hover-only Detail link on the top-right —
    // it fades in only when the user is hovering the card chrome,
    // staying out of the way during a quick glance.
    <div className="group flex flex-col gap-3 text-left">
      {/* Header — avatar + name + availability on the left, "Detail →" link
          on the right (hover-only). Card stays minimal: only the 3-state
          availability dot is surfaced here; last-task state lives in the
          agents list and the agent detail page. */}
      <div className="flex items-start gap-3">
        {/* Base avatar rather than the ActorAvatar wrapper: this card IS a
            hover-card payload, so it must not nest another hover card or
            profile link inside itself. */}
        <ActorAvatarBase
          name={agent.name}
          initials={initials}
          avatarUrl={resolvePublicFileUrl(agent.avatar_url)}
          isAgent
          size="xl"
        />
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-1.5">
            <p className="truncate text-body font-semibold">{agent.name}</p>
            <SmartRuntimeAgentBadge
              shareRuntime={agent.share_runtime}
              archived={isArchived}
            />
            {!isArchived && <VisibilityBadge value={agent.visibility} compact />}
            {isArchived && (
              <span className="rounded-md bg-muted px-1.5 py-0.5 text-micro font-medium text-muted-foreground">
                {t(($) => $.row.archived)}
              </span>
            )}
          </div>
          {!isArchived && (
            <AgentAvailabilityLine wsId={wsId} agentId={agent.id} />
          )}
        </div>
        {!isArchived && canOpenProfile && (
          <AppLink
            href={p.agentDetail(agent.id)}
            className="mr-1 mt-0.5 shrink-0 text-caption font-normal text-brand opacity-0 transition-opacity group-hover:opacity-100"
          >
            {t(($) => $.profile_card.detail_link)}
          </AppLink>
        )}
      </div>

      {/* Description */}
      {agent.description && (
        <p className="line-clamp-2 text-caption text-muted-foreground">
          {agent.description}
        </p>
      )}

      {/* Meta rows — runtime (where it lives), model (what powers it),
          skills (what it knows), owner (who manages it). Model + effort
          are surfaced here so a quick hover answers "which model is this
          agent running?" without opening the detail page. */}
      <div className="flex flex-col gap-1.5 text-caption">
        <RuntimeRow agent={agent} runtime={runtime} />
        <ModelRow model={displayModel} thinkingLevel={displayThinkingLevel} />
        {agent.skills.length > 0 && (
          <SkillsRow skills={agent.skills.map((s) => s.name)} />
        )}
        {owner && <MetaRow label={t(($) => $.profile_card.owner_label)} value={owner.name} />}
      </div>

      {!isArchived && canOpenProfile && (
        <div className="border-t pt-3">
          <Button
            variant="outline"
            size="xs"
            render={<AppLink href={`${p.agentDetail(agent.id)}?view=general`} />}
            nativeButton={false}
          >
            <Settings2 />
            {t(($) => $.detail.settings)}
          </Button>
        </div>
      )}
    </div>
  );
}

// Compact availability line under the agent name — single 3-state signal
// (online / unstable / offline). Last-task state is intentionally NOT
// shown here; it belongs in the agents list and the detail page where
// there's room for icon + label + reason without crowding the popover.
function AgentAvailabilityLine({
  wsId,
  agentId,
}: {
  wsId: string | undefined;
  agentId: string;
}) {
  const { t } = useT("agents");
  const detail = useAgentPresenceDetail(wsId, agentId);
  if (detail === "loading") {
    return <Skeleton className="mt-0.5 h-3 w-16" />;
  }
  const av = availabilityConfig[detail.availability];
  return (
    <div className="mt-0.5 inline-flex items-center gap-1.5">
      <span className={`h-1.5 w-1.5 rounded-full ${av.dotClass}`} />
      <span className={`text-caption ${av.textClass}`}>{t(($) => $.availability[detail.availability])}</span>
    </div>
  );
}

// Compact runtime row — wifi-style health icon + runtime name. The icon
// shape (Wifi / WifiOff) plus colour reflects the live runtime health derived
// from a visible runtime + clock, or the coarse projection when that row is
// private; cloud runtimes always read as online.
// This is duplicate signal with the availability dot above by design —
// the dot is the agent's effective availability (which mostly tracks
// runtime health), and seeing the same wifi icon next to the runtime
// name confirms WHICH runtime is the one currently in the dot's state.
function RuntimeRow({
  agent,
  runtime,
}: {
  agent: Agent;
  runtime: AgentRuntime | null;
}) {
  const { t } = useT("agents");
  const isCloud =
    runtime?.runtime_mode === "cloud" ||
    (!runtime && agent.runtime_mode === "cloud");
  const health: RuntimeHealth = isCloud
    ? "online"
    : runtime
      ? deriveRuntimeHealth(runtime, Date.now())
      : agent.runtime_availability === "online"
        ? "online"
        : agent.runtime_availability === "unstable"
          ? "recently_lost"
          : "offline";
  const label = runtime
    ? runtimeDisplayLabel(runtime)
    : isCloud
      ? t(($) => $.row.fallback_runtime_cloud)
      : t(($) => $.profile_card.unknown_runtime);
  return (
    <div className="flex items-center gap-1.5">
      <span className="w-12 shrink-0 text-muted-foreground">{t(($) => $.profile_card.runtime_label)}</span>
      <HealthIcon health={health} className="h-3 w-3 shrink-0" />
      <TruncatedTooltip content={label}>
        <span className="min-w-0 truncate">
          {label}
        </span>
      </TruncatedTooltip>
    </div>
  );
}

// Model row — the runtime-native model id the agent runs (`agent.model`),
// with the reasoning/effort token appended as a small badge whenever the
// agent pins one. An empty model means "no override": the runtime CLI's own
// default decides at run time, so we render a "Runtime default" placeholder
// rather than a bare dash. The model id is mono so provider-slug ids like
// `claude-opus-4-8` stay legible. The effort badge is gated on `effort`
// alone (NOT on `hasModel`): a `Runtime default` agent can still persist a
// `thinking_level` override that applies at run time against the runtime's
// default model, and the whole point of this row is to surface that runtime
// info at a glance — hiding it would misreport the agent's real config.
function ModelRow({
  model,
  thinkingLevel,
}: {
  model: string;
  thinkingLevel?: string;
}) {
  const { t } = useT("agents");
  const normalizedModel = trimString(model);
  const hasModel = normalizedModel.length > 0;
  const effort = trimString(thinkingLevel);
  return (
    <div className="flex items-center gap-1.5">
      <span className="w-12 shrink-0 text-muted-foreground">
        {t(($) => $.profile_card.model_label)}
      </span>
      {hasModel ? (
        <TruncatedTooltip content={normalizedModel}>
          <span className="min-w-0 truncate font-mono text-micro">
            {normalizedModel}
          </span>
        </TruncatedTooltip>
      ) : (
        <span className="min-w-0 truncate text-muted-foreground">
          {t(($) => $.profile_card.model_unset)}
        </span>
      )}
      {effort && (
        <span className="shrink-0 rounded-md bg-muted px-1.5 py-0.5 text-micro font-medium text-muted-foreground">
          {effort}
        </span>
      )}
    </div>
  );
}

function MetaRow({
  label,
  value,
  mono,
}: {
  label: string;
  value: string;
  mono?: boolean;
}) {
  return (
    <div className="flex items-center gap-1.5">
      <span className="w-12 shrink-0 text-muted-foreground">{label}</span>
      <TruncatedTooltip content={value}>
        <span className={`truncate ${mono ? "font-mono text-micro" : ""}`}>
          {value}
        </span>
      </TruncatedTooltip>
    </div>
  );
}

function SkillsRow({ skills }: { skills: string[] }) {
  const { t } = useT("agents");
  const visible = skills.slice(0, 3);
  const overflow = skills.length - visible.length;
  return (
    // `items-start` (not center): skill chips wrap to multiple lines, and a
    // vertically-centred label would drift down next to the middle chip —
    // making the first chip look like it belongs to the row above. Pin the
    // label to the first chip row; `pt-0.5` lines its text up with the chip
    // text (chips carry `py-0.5`). Each chip truncates so one long skill name
    // can't blow out the card width.
    <div className="flex items-start gap-1.5">
      <span className="w-12 shrink-0 pt-0.5 text-muted-foreground">{t(($) => $.profile_card.skills_label)}</span>
      <div className="flex min-w-0 flex-wrap gap-1">
        {visible.map((s) => (
          <TruncatedTooltip key={s} content={s}>
            <span
              className="max-w-full truncate rounded-md bg-muted px-1.5 py-0.5 text-micro font-medium text-muted-foreground"
            >
              {s}
            </span>
          </TruncatedTooltip>
        ))}
        {overflow > 0 && (
          <span className="shrink-0 rounded-md bg-muted px-1.5 py-0.5 text-micro font-medium text-muted-foreground">
            +{overflow}
          </span>
        )}
      </div>
    </div>
  );
}
