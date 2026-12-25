"use client";

import {
  useEffect,
  useMemo,
  useState,
  useCallback,
  useSyncExternalStore,
  type ReactNode,
} from "react";
import { useQueryClient } from "@tanstack/react-query";
import { WSClient } from "../api/ws-client";
import type { WSEventType, StorageAdapter } from "../types";
import type { ClientIdentity } from "../platform/types";
import type { StoreApi, UseBoundStore } from "zustand";
import type { AuthState } from "../auth/store";
import {
  getCurrentSlug,
  getCurrentWsId,
  subscribeToCurrentSlug,
} from "../platform/workspace-storage";
import { useLocalSearchIndexSync } from "../search-index/hooks";
import { useGitHubConnectionStore } from "../github/connection-store";
import { configStore } from "../config";
import { createLogger } from "../logger";
import { useIsGuest } from "../permissions/use-current-member";
import { issueKeys } from "../issues/queries";
import {
  agentTaskSnapshotKeys,
  workspaceWorkingAgentsKeys,
} from "../agents/queries";
import { inboxKeys } from "../inbox/queries";
import { workspaceKeys } from "../workspace/queries";
import { useRealtimeSync, type RealtimeSyncStores } from "./use-realtime-sync";
import { WSContext, type WSStatus } from "./context";

const GUEST_REFRESH_MS = 30_000;
/**
 * How often active workspace projections (boards, lists, sidebar, working
 * agents, inbox) refresh while the realtime socket is disconnected. Zero extra
 * requests when `connected`; starts after one full interval so normal startup
 * handshakes and short blips never trigger a poll.
 */
export const DISCONNECTED_WORKSPACE_REFRESH_MS = 15_000;

type EventHandler = (payload: unknown, actorId?: string, actorType?: string) => void;

export { useWS, useOptionalWS, type WSStatus } from "./context";

/** The co-editing service is served next to realtime: `…/ws` → `…/collab`. */
export function collabUrlFromWsUrl(wsUrl: string): string {
  const url = new URL(wsUrl, globalThis.location?.href ?? "http://localhost");
  if (url.protocol === "http:") url.protocol = "ws:";
  if (url.protocol === "https:") url.protocol = "wss:";
  url.pathname = url.pathname.replace(/\/ws\/?$/, "") + "/collab";
  url.search = "";
  return url.toString();
}

export interface WSProviderProps {
  children: ReactNode;
  /** WebSocket server URL (e.g. "ws://localhost:8080/ws") */
  wsUrl: string;
  /** Platform-created auth store instance */
  authStore: UseBoundStore<StoreApi<AuthState>>;
  /** Platform-specific storage adapter for reading auth tokens */
  storage: StorageAdapter;
  /** When true, use HttpOnly cookies instead of token query param for WS auth. */
  cookieAuth?: boolean;
  /** Identifies the WS client to the server (sent as query params on the upgrade URL). */
  identity?: ClientIdentity;
  /** Optional callback for showing toast messages (platform-specific, e.g. sonner) */
  onToast?: (message: string, type?: "info" | "error") => void;
}

export function WSProvider({
  children,
  wsUrl,
  authStore,
  storage,
  cookieAuth,
  identity,
  onToast,
}: WSProviderProps) {
  const user = authStore((s) => s.user);
  // Reactive read of the current workspace slug (URL-driven singleton in
  // packages/core/platform/workspace-storage.ts). When the workspace switches,
  // the useEffect below tears down the old WS connection and opens a new one
  // bound to the new workspace slug. SSR snapshot is `null` because this
  // provider only renders client-side under CoreProvider.
  const wsSlug = useSyncExternalStore(
    subscribeToCurrentSlug,
    getCurrentSlug,
    () => null,
  );
  const wsId = useSyncExternalStore(subscribeToCurrentSlug, getCurrentWsId, () => null);
  const [wsClient, setWsClient] = useState<WSClient | null>(null);
  // The server streams nothing to a guest (MUL-9420), so a guest polls the
  // queries on screen instead of holding a socket.
  const isGuest = useIsGuest(wsId);
  const queryClient = useQueryClient();
  useEffect(() => {
    if (!isGuest) return;
    const refresh = () => void queryClient.invalidateQueries({ type: "active" });
    const timer = window.setInterval(refresh, GUEST_REFRESH_MS);
    window.addEventListener("focus", refresh);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener("focus", refresh);
    };
  }, [isGuest, queryClient]);

  useEffect(() => () => useGitHubConnectionStore.getState().reset(), [user?.id]);

  // Depend on identity primitives instead of the object reference so a parent
  // re-render that passes a new `{ platform, version, os }` literal does not
  // tear down and reconnect the WS when nothing about the identity actually
  // changed.
  const identityPlatform = identity?.platform;
  const identityVersion = identity?.version;
  const identityOS = identity?.os;

  useEffect(() => {
    if (!user || !wsSlug || isGuest) return;

    // In token mode we need a token from storage; in cookie mode the HttpOnly
    // cookie is sent automatically with the WS upgrade request.
    const token = cookieAuth ? null : storage.getItem("multica_token");
    if (!cookieAuth && !token) return;

    const ws = new WSClient(wsUrl, {
      logger: createLogger("ws"),
      cookieAuth,
      // Re-read on every (re)connect instead of pinning the token captured
      // below: a session renewed since this effect ran would otherwise keep
      // reconnecting with a credential that is on its way to expiring.
      getToken: cookieAuth ? undefined : () => storage.getItem("multica_token"),
      identity:
        identityPlatform || identityVersion || identityOS
          ? {
              platform: identityPlatform,
              version: identityVersion,
              os: identityOS,
            }
          : undefined,
    });
    ws.setAuth(token, wsSlug);
    ws.setTaskSubscriptionsPaused(document.visibilityState === "hidden");
    setWsClient(ws);
    ws.connect();

    const onOnline = () => ws.probe({ force: true });
    const onFocus = () => ws.probe();
    const onVisibilityChange = () => {
      const visible = document.visibilityState === "visible";
      ws.setTaskSubscriptionsPaused(!visible);
      if (visible) ws.probe();
    };
    window.addEventListener("online", onOnline);
    window.addEventListener("focus", onFocus);
    document.addEventListener("visibilitychange", onVisibilityChange);
    const unsubscribeConfig = configStore.subscribe((config, previous) => {
      if (config.bulkApiUrl !== previous.bulkApiUrl) ws.leaveBulkRoute();
    });

    return () => {
      unsubscribeConfig();
      window.removeEventListener("online", onOnline);
      window.removeEventListener("focus", onFocus);
      document.removeEventListener("visibilitychange", onVisibilityChange);
      ws.disconnect();
      setWsClient(null);
    };
  }, [
    user,
    wsSlug,
    isGuest,
    wsUrl,
    storage,
    cookieAuth,
    identityPlatform,
    identityVersion,
    identityOS,
  ]);

  const stores: RealtimeSyncStores = { authStore };

  // Centralized WS -> store sync (uses state so it re-subscribes when WS changes)
  useRealtimeSync(wsClient, stores, onToast);

  // Keeps this workspace's local search index attached and caught up.
  useLocalSearchIndexSync(wsClient, user?.id ?? null, wsId, wsSlug, isGuest);

  const subscribe = useCallback(
    (event: WSEventType, handler: EventHandler) => {
      if (!wsClient) return () => {};
      return wsClient.on(event, handler);
    },
    [wsClient],
  );

  const onReconnectCb = useCallback(
    (callback: () => void) => {
      if (!wsClient) return () => {};
      return wsClient.onReconnect(callback);
    },
    [wsClient],
  );

  const subscribeStatus = useCallback(
    (listener: () => void) => {
      if (!wsClient) return () => {};
      return wsClient.onStatusChange(listener);
    },
    [wsClient],
  );

  const getStatus = useCallback(
    (): WSStatus => wsClient?.getStatus() ?? "offline",
    [wsClient],
  );

  const reconnect = useCallback(() => {
    wsClient?.probe({ force: true });
  }, [wsClient]);

  const wsStatus = useSyncExternalStore(
    subscribeStatus,
    getStatus,
    () => "offline" as WSStatus,
  );

  // Fallback refresh for active workspace views (boards, lists, sidebar,
  // working-agent indicators, inbox) when a member's realtime socket is stuck
  // disconnected (e.g. a reverse proxy that does not forward `/ws`). Never
  // runs while `connected` or `offline`, skips hidden tabs, and never loops
  // queries that are in an error state.
  useEffect(() => {
    if (
      isGuest ||
      !wsId ||
      (wsStatus !== "connecting" && wsStatus !== "reconnecting")
    ) {
      return;
    }
    let stopped = false;
    let timer: ReturnType<typeof setTimeout> | null = null;
    let missedWhileHidden = false;
    const nonErrored = { predicate: (query: { state: { status: string } }) => query.state.status !== "error" };

    const refresh = async () => {
      if (stopped) return;
      if (typeof document !== "undefined" && document.visibilityState === "hidden") {
        missedWhileHidden = true;
        return;
      }
      missedWhileHidden = false;
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: issueKeys.all(wsId), ...nonErrored }),
        queryClient.invalidateQueries({ queryKey: issueKeys.tasksAll(), ...nonErrored }),
        queryClient.invalidateQueries({ queryKey: issueKeys.timelineAll(), ...nonErrored }),
        queryClient.invalidateQueries({ queryKey: workspaceWorkingAgentsKeys.all(wsId), ...nonErrored }),
        queryClient.invalidateQueries({ queryKey: agentTaskSnapshotKeys.all(wsId), ...nonErrored }),
        queryClient.invalidateQueries({ queryKey: inboxKeys.all(wsId), ...nonErrored }),
        // Carries the issue prefix that local search names issues with.
        queryClient.invalidateQueries({ queryKey: workspaceKeys.list(), ...nonErrored }),
      ]);
      if (!stopped) {
        timer = setTimeout(() => void refresh(), DISCONNECTED_WORKSPACE_REFRESH_MS);
      }
    };

    const onVisibilityChange = () => {
      if (stopped || document.visibilityState !== "visible") return;
      if (missedWhileHidden) {
        if (timer) {
          clearTimeout(timer);
          timer = null;
        }
        void refresh();
      }
    };

    timer = setTimeout(() => void refresh(), DISCONNECTED_WORKSPACE_REFRESH_MS);
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", onVisibilityChange);
    }
    return () => {
      stopped = true;
      if (timer) clearTimeout(timer);
      if (typeof document !== "undefined") {
        document.removeEventListener("visibilitychange", onVisibilityChange);
      }
    };
  }, [isGuest, wsId, wsStatus, queryClient]);

  const subscribeTask = useCallback(
    (taskId: string, onSubscribed: () => void) => {
      if (!wsClient) return () => {};
      return wsClient.subscribeTask(taskId, onSubscribed);
    },
    [wsClient],
  );

  const collabUrl = useMemo(() => collabUrlFromWsUrl(wsUrl), [wsUrl]);

  return (
    <WSContext.Provider
      value={{
        collabUrl,
        subscribe,
        onReconnect: onReconnectCb,
        subscribeStatus,
        getStatus,
        reconnect,
        subscribeTask,
      }}
    >
      {children}
    </WSContext.Provider>
  );
}
