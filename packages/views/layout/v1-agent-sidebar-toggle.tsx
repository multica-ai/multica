"use client";

import { useMemo } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Star } from "@multica/ui/icons";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { DropdownMenuItem } from "@multica/ui/components/ui/dropdown-menu";
import { cn } from "@multica/ui/lib/utils";
import type { AgentPresenceDetail } from "@multica/core/agents";
import { useAuthStore } from "@multica/core/auth";
import { chatKeys, chatSessionsOptions } from "@multica/core/chat/queries";
import { useWorkspaceId } from "@multica/core/hooks";
import {
  V1_SIDEBAR_AGENTS_ENABLED,
  agentEntryKey,
  getV1LatestChatByAgent,
  isV1AgentInSidebar,
  resolveV1SidebarAgents,
  squadEntryKey,
  useV1SidebarPrefs,
} from "@multica/core/navigation";
import { useV1SidebarEdits } from "./use-v1-sidebar-edits";
import { useIsGuest } from "@multica/core/permissions";
import type { Agent, ChatSession, Squad } from "@multica/core/types";
import { useT } from "../i18n";
import { useAppShell } from "./app-shell-context";

const EMPTY_AGENTS: Agent[] = [];
const EMPTY_SQUADS: Squad[] = [];
const EMPTY_SESSIONS: ChatSession[] = [];
const EMPTY_PRESENCE_MAP: ReadonlyMap<string, AgentPresenceDetail> = new Map();

export type V1AgentSidebarTarget =
  | { kind: "agent"; agent: Pick<Agent, "id" | "owner_id" | "archived_at"> }
  | { kind: "squad"; squad: Pick<Squad, "id" | "creator_id" | "archived_at"> };

function useV1AgentSidebarState(
  wsId: string,
  entry: V1AgentSidebarTarget,
  lastChatAtOverride?: number,
) {
  const qc = useQueryClient();
  const userId = useAuthStore((s) => s.user?.id ?? null);
  const v1SidebarPrefs = useV1SidebarPrefs(wsId);
  const v1SidebarActions = useV1SidebarEdits(wsId);

  const needsSessionLookup = entry.kind === "agent" && lastChatAtOverride === undefined;
  const { data: sessions = EMPTY_SESSIONS } = useQuery({
    ...chatSessionsOptions(wsId),
    enabled: needsSessionLookup && !!wsId,
  });

  const lastChatAt = useMemo(() => {
    if (entry.kind === "squad") return 0;
    if (lastChatAtOverride !== undefined) return lastChatAtOverride;
    return getV1LatestChatByAgent(sessions).get(entry.agent.id) ?? 0;
  }, [entry, lastChatAtOverride, sessions]);

  const inSidebar = isV1AgentInSidebar({
    entry,
    prefs: v1SidebarPrefs,
    lastChatAt,
    userId,
  });

  const key =
    entry.kind === "agent"
      ? agentEntryKey(entry.agent.id)
      : squadEntryKey(entry.squad.id);

  const toggle = () => {
    if (inSidebar) {
      v1SidebarActions.removeAgent(key, Math.max(Date.now(), lastChatAt));
    } else {
      const cachedAgents =
        qc.getQueryData<Agent[]>(["workspaces", wsId, "agents"]) ?? EMPTY_AGENTS;
      const cachedSquads =
        qc.getQueryData<Squad[]>(["workspaces", wsId, "squads"]) ?? EMPTY_SQUADS;
      const cachedSessions =
        qc.getQueryData<ChatSession[]>(chatKeys.sessions(wsId)) ?? sessions;
      const { visible } = resolveV1SidebarAgents({
        agents: cachedAgents,
        squads: cachedSquads,
        sessions: cachedSessions,
        byAgent: EMPTY_PRESENCE_MAP,
        activeKey: null,
        userId,
        prefs: v1SidebarPrefs,
      });
      v1SidebarActions.addAgent(
        key,
        visible.map((item) => item.key),
      );
    }
  };

  return { inSidebar, toggle };
}

/**
 * Icon-only star button for the All Agents and All Squads directory tables,
 * matching `V1ProjectSidebarStarCell` in All Projects and All Views.
 */
export function V1AgentSidebarStarCell({
  wsId,
  entry,
  lastChatAt,
}: {
  wsId: string;
  entry: V1AgentSidebarTarget;
  lastChatAt?: number;
}) {
  const { t: tLayout } = useT("layout");
  const { inSidebar, toggle } = useV1AgentSidebarState(wsId, entry, lastChatAt);

  return (
    <IconButton
      label={
        inSidebar
          ? tLayout(($) => $.v1.remove_from_sidebar)
          : tLayout(($) => $.v1.add_to_sidebar)
      }
      aria-pressed={inSidebar}
      size="icon-xs"
      className={inSidebar ? "text-warning" : "text-muted-foreground"}
      onClick={toggle}
    >
      <Star className={cn(inSidebar && "fill-current")} />
    </IconButton>
  );
}

function V1AgentSidebarMenuItemInner({
  wsId,
  entry,
  lastChatAt,
  iconClassName,
}: {
  wsId: string;
  entry: V1AgentSidebarTarget;
  lastChatAt?: number;
  iconClassName: string;
}) {
  const { t: tLayout } = useT("layout");
  const { inSidebar, toggle } = useV1AgentSidebarState(wsId, entry, lastChatAt);

  return (
    <DropdownMenuItem onClick={toggle}>
      <Star className={cn(iconClassName, inSidebar && "fill-current text-warning")} />
      {inSidebar
        ? tLayout(($) => $.v1.remove_from_sidebar)
        : tLayout(($) => $.v1.add_to_sidebar)}
    </DropdownMenuItem>
  );
}

function V1AgentSidebarMenuItemGate({
  entry,
  lastChatAt,
  iconClassName,
}: {
  entry: V1AgentSidebarTarget;
  lastChatAt?: number;
  iconClassName: string;
}) {
  const wsId = useWorkspaceId();
  const guest = useIsGuest(wsId || undefined);

  if (guest || !wsId) return null;

  return (
    <V1AgentSidebarMenuItemInner
      wsId={wsId}
      entry={entry}
      lastChatAt={lastChatAt}
      iconClassName={iconClassName}
    />
  );
}

/**
 * Dropdown menu item ("Add to sidebar" / "Remove from sidebar") shared by
 * agent & squad row menus, detail page menus, and 1:1 chat headers. Renders
 * nothing outside Multica 1.0, for guests, or for archived entries so classic
 * layout and isolated tests stay untouched.
 */
export function V1AgentSidebarMenuItem({
  entry,
  lastChatAt,
  iconClassName = "size-3.5",
}: {
  entry: V1AgentSidebarTarget;
  lastChatAt?: number;
  iconClassName?: string;
}) {
  const shell = useAppShell();
  const archived =
    entry.kind === "agent"
      ? Boolean(entry.agent.archived_at)
      : Boolean(entry.squad.archived_at);

  if (!V1_SIDEBAR_AGENTS_ENABLED || !shell?.v1Enabled || archived) return null;

  return (
    <V1AgentSidebarMenuItemGate
      entry={entry}
      lastChatAt={lastChatAt}
      iconClassName={iconClassName}
    />
  );
}
