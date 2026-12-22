"use client";

import { createContext, use } from "react";
import type { WSConnectionStatus } from "../api/ws-client";
import type { WSEventType } from "../types";

type EventHandler = (payload: unknown, actorId?: string, actorType?: string) => void;

/** `offline` means no connection is wanted: signed out or outside a workspace. */
export type WSStatus = WSConnectionStatus | "offline";

export interface WSContextValue {
  /** WebSocket URL of the live doc co-editing service. */
  collabUrl: string;
  subscribe: (event: WSEventType, handler: EventHandler) => () => void;
  onReconnect: (callback: () => void) => () => void;
  subscribeStatus: (listener: () => void) => () => void;
  getStatus: () => WSStatus;
  /** Force an immediate reconnect or liveness probe. */
  reconnect?: () => void;
  /** See `WSClient.subscribeTask`. */
  subscribeTask: (taskId: string, onSubscribed: () => void) => () => void;
}

// Kept apart from the provider so a query module can read the connection
// without importing the realtime sync, which imports the query modules.
export const WSContext = createContext<WSContextValue | null>(null);

export function useWS() {
  const ctx = use(WSContext);
  if (!ctx) throw new Error("useWS must be used within WSProvider");
  return ctx;
}

export function useOptionalWS() {
  return use(WSContext);
}
