import type { WSMessage, WSEventType } from "../types/events";
import { type Logger, noopLogger } from "../logger";
import { getRealtimeObserver, runWithSyncCauses } from "./realtime-observer";
import {
  WS_RECONNECT_ACCELERATE_JITTER_MS,
  WS_RECONNECT_ACCELERATE_THROTTLE_MS,
} from "./ws-reconnect-policy";

type EventHandler = (payload: unknown, actorId?: string, actorType?: string) => void;

// Cap how much of an unparseable frame we put into the log. A malformed or
// rogue server can stream arbitrarily large garbage, and the warn handler may
// be a console / IPC bridge whose buffers we don't want to blow.
const UNPARSEABLE_LOG_MAX_CHARS = 200;

// Reconnect backoff parameters. A flat delay causes a thundering herd when many
// clients reconnect after a server restart; exponential backoff with jitter
// spreads the reconnection attempts over time. The client retries indefinitely
// (capped at RECONNECT_MAX_DELAY_MS) because the web/desktop UI does not yet
// expose a visible disconnected state or manual retry action.
const RECONNECT_BASE_DELAY_MS = 1_000;
const RECONNECT_MAX_DELAY_MS = 30_000;

// Browsers and Electron do not surface WebSocket control Ping/Pong frames to
// JS. After the initial auth frame (or never in cookie mode) the client writes
// nothing, so a half-open TCP socket after sleep or a silent NAT/proxy drop
// can stay in `readyState === OPEN` indefinitely while dropping every server
// event. The server `/ws` handler replies `{type:"pong"}` to `{type:"ping"}`,
// matching the mobile client's liveness check without changing the protocol.
const HEARTBEAT_INTERVAL_MS = 30_000;
const HEARTBEAT_TIMEOUT_MS = 10_000;
const PROBE_MIN_IDLE_MS = 5_000;

function summarizeUnparseable(data: unknown): string {
  const text = typeof data === "string" ? data : String(data);
  if (text.length <= UNPARSEABLE_LOG_MAX_CHARS) return text;
  return `${text.slice(0, UNPARSEABLE_LOG_MAX_CHARS)}… (truncated, ${text.length} chars total)`;
}

/** Identifies the WS client to the server. Sent as `client_platform`,
 *  `client_version`, and `client_os` query parameters on the upgrade URL —
 *  browsers cannot set custom headers on WebSocket handshakes, so query
 *  params are the only portable channel. */
export interface WSClientIdentity {
  platform?: string;
  version?: string;
  os?: string;
}

/** `connecting` covers the first attempt; any later attempt is `reconnecting`. */
export type WSConnectionStatus = "connecting" | "connected" | "reconnecting";

export class WSClient {
  private ws: WebSocket | null = null;
  private baseUrl: string;
  private token: string | null = null;
  private workspaceSlug: string | null = null;
  private cookieAuth = false;
  private identity: WSClientIdentity | undefined;
  private handlers = new Map<WSEventType, Set<EventHandler>>();
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private heartbeatTimer: ReturnType<typeof setInterval> | null = null;
  private pongTimer: ReturnType<typeof setTimeout> | null = null;
  private awaitingPong = false;
  private lastActivityAt = 0;
  private reconnectAttempt = 0;
  private hasConnectedBefore = false;
  private needsRecovery = false;
  private disconnected = false;
  // One-shot per connection. A non-conforming frame can repeat hundreds of
  // times per session, so we log the first drop and suppress the rest. Reset
  // on each connect() so a fresh connection logs once again.
  private badFrameLogged = false;
  private onReconnectCallbacks = new Set<() => void>();
  private anyHandlers = new Set<(msg: WSMessage) => void>();
  private status: WSConnectionStatus = "connecting";
  private statusListeners = new Set<() => void>();
  private logger: Logger;

  /**
   * Reads the current token at connect time. A reconnect can happen long
   * after this client was built — long enough for a sliding session to have
   * been renewed in between — so the token the auth frame carries has to be
   * looked up now, not captured once (MUL-7436).
   */
  private getToken: (() => string | null) | undefined;
  private computeReconnectDelay:
    | ((attempt: number, ctx: { isHidden: boolean }) => number)
    | undefined;
  private isHidden: (() => boolean) | undefined;
  private pendingReconnectNotify = false;
  private lastConnectAttemptAt = 0;

  constructor(
    url: string,
    options?: {
      logger?: Logger;
      cookieAuth?: boolean;
      identity?: WSClientIdentity;
      getToken?: () => string | null;
      computeReconnectDelay?: (attempt: number, ctx: { isHidden: boolean }) => number;
      isHidden?: () => boolean;
    },
  ) {
    this.baseUrl = url;
    this.logger = options?.logger ?? noopLogger;
    this.cookieAuth = options?.cookieAuth ?? false;
    this.identity = options?.identity;
    this.getToken = options?.getToken;
    this.computeReconnectDelay = options?.computeReconnectDelay;
    this.isHidden = options?.isHidden;
  }

  setAuth(token: string | null, workspaceSlug: string) {
    this.token = token;
    this.workspaceSlug = workspaceSlug;
  }

  connect() {
    this.disconnected = false;
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    this.teardownSocket();
    this.lastConnectAttemptAt = Date.now();
    this.badFrameLogged = false;
    this.setStatus(this.reconnectAttempt > 0 || this.needsRecovery ? "reconnecting" : "connecting");
    const url = new URL(this.baseUrl);
    // Token is never sent as a URL query parameter — it would be logged by
    // proxies, CDNs, and browser history.  In cookie mode the HttpOnly cookie
    // is sent automatically with the upgrade request.  In token mode the token
    // is delivered as the first WebSocket message after the connection opens.
    if (this.workspaceSlug)
      url.searchParams.set("workspace_slug", this.workspaceSlug);
    if (this.identity?.platform)
      url.searchParams.set("client_platform", this.identity.platform);
    if (this.identity?.version)
      url.searchParams.set("client_version", this.identity.version);
    if (this.identity?.os)
      url.searchParams.set("client_os", this.identity.os);

    const ws = new WebSocket(url.toString());
    this.ws = ws;

    ws.onopen = () => {
      if (this.ws !== ws) return;
      const token = this.getToken?.() ?? this.token;
      if (!this.cookieAuth && token) {
        ws.send(
          JSON.stringify({ type: "auth", payload: { token } }),
        );
        return;
      }

      this.onAuthenticated();
    };

    ws.onmessage = (event) => {
      if (this.ws !== ws) return;
      let msg: WSMessage;
      try {
        msg = JSON.parse(event.data as string) as WSMessage;
      } catch {
        this.logger.warn(
          "ws: received unparseable message",
          summarizeUnparseable(event.data),
        );
        return;
      }
      // Trust boundary: a frame must be an object carrying a string `type`.
      // The server protocol guarantees this for every frame, but a
      // non-conforming frame — an out-of-protocol frame injected by a proxy /
      // browser extension, or a bare JSON primitive — must degrade to a no-op
      // here. Without this guard every downstream consumer (the onAny
      // dispatcher and every ws.on subscriber) runs against a bad shape;
      // `msg.type.split(...)` in the realtime sync threw an uncaught TypeError
      // out of onmessage and surfaced as a flood of global `$exception` events
      // (MUL-3418). Validate once at the boundary, trust the shape downstream.
      if (!msg || typeof (msg as { type?: unknown }).type !== "string") {
        if (!this.badFrameLogged) {
          this.badFrameLogged = true;
          this.logger.warn(
            "ws: dropping frame without a string type",
            summarizeUnparseable(event.data),
          );
        }
        return;
      }
      this.recordActivity();
      const frameType = (msg as { type: string }).type;
      if (frameType === "auth_ack") {
        this.onAuthenticated();
        return;
      }
      if (frameType === "pong") {
        return;
      }
      this.logger.debug("received", msg.type);
      const observer = getRealtimeObserver();
      if (observer) {
        runWithSyncCauses([observer.onEvent(msg, false)], () => this.dispatch(msg));
      } else {
        this.dispatch(msg);
      }
    };

    ws.onclose = () => {
      if (this.ws !== ws) return;
      this.clearHeartbeat();
      this.ws = null;
      this.scheduleReconnect();
    };

    ws.onerror = () => {
      // Suppress — onclose handles reconnect; errors during StrictMode
      // double-fire are expected in dev and harmless.
    };
  }

  private dispatch(msg: WSMessage) {
    const eventHandlers = this.handlers.get(msg.type);
    if (eventHandlers) {
      for (const handler of eventHandlers) {
        handler(msg.payload, msg.actor_id, msg.actor_type);
      }
    }
    for (const handler of this.anyHandlers) {
      handler(msg);
    }
  }

  /**
   * Schedule a reconnection attempt with exponential backoff and jitter.
   * Retries indefinitely with a capped delay because the web/desktop UI
   * does not yet expose a visible disconnected state or manual retry action.
   */
  private scheduleReconnect() {
    this.needsRecovery = true;
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    let delay: number;
    if (this.computeReconnectDelay) {
      const raw = this.computeReconnectDelay(this.reconnectAttempt, {
        isHidden: this.isHidden?.() ?? false,
      });
      delay = Number.isFinite(raw) ? Math.max(0, Math.round(raw)) : RECONNECT_BASE_DELAY_MS;
    } else {
      const base = Math.min(
        RECONNECT_BASE_DELAY_MS * 2 ** this.reconnectAttempt,
        RECONNECT_MAX_DELAY_MS,
      );
      // ±20 % jitter so clients that disconnected at the same time don't
      // reconnect in lockstep.
      const jitter = base * 0.2 * (Math.random() * 2 - 1);
      delay = Math.round(
        Math.min(base + jitter, RECONNECT_MAX_DELAY_MS),
      );
    }

    this.reconnectAttempt++;
    this.setStatus("reconnecting");
    this.logger.warn(
      `ws: disconnected, reconnecting in ${delay}ms (attempt ${this.reconnectAttempt})`,
    );
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null;
      this.connect();
    }, delay);
  }

  private notifyReconnect() {
    const runCallbacks = () => {
      for (const cb of this.onReconnectCallbacks) {
        try {
          cb();
        } catch {
          // ignore reconnect callback errors
        }
      }
    };
    const observer = getRealtimeObserver();
    if (observer) runWithSyncCauses([observer.onReconnect()], runCallbacks);
    else runCallbacks();
  }

  private onAuthenticated() {
    this.logger.info("connected");
    const recoveredConnection =
      this.hasConnectedBefore || this.reconnectAttempt > 0 || this.needsRecovery;
    this.reconnectAttempt = 0;
    this.needsRecovery = false;
    this.lastActivityAt = Date.now();
    this.setStatus("connected");
    this.startHeartbeat();
    if (recoveredConnection || this.pendingReconnectNotify) {
      if (this.isHidden?.()) {
        this.pendingReconnectNotify = true;
      } else {
        this.pendingReconnectNotify = false;
        this.notifyReconnect();
      }
    }
    this.hasConnectedBefore = true;
  }

  /**
   * Verify the connection is alive after sleep/wake, focus, or network
   * transitions. If currently waiting on reconnect backoff, dial immediately;
   * if connected and quiet, send an application-level ping so a half-open
   * socket times out and triggers normal reconnect recovery.
   */
  probe(options?: { force?: boolean }) {
    if (this.disconnected) return;
    if (this.status === "reconnecting") {
      // Do not tear down an in-flight reconnect handshake when visibilitychange
      // and focus fire back-to-back on the same activation. Explicit network
      // recovery (`online`, force: true) still replaces the socket.
      if (!options?.force && !this.reconnectTimer && this.ws) return;
      if (this.reconnectTimer) {
        clearTimeout(this.reconnectTimer);
        this.reconnectTimer = null;
      }
      this.reconnectAttempt = 0;
      this.connect();
      return;
    }
    if (this.status !== "connected") return;
    if (this.pendingReconnectNotify && !this.isHidden?.()) {
      this.pendingReconnectNotify = false;
      this.notifyReconnect();
    }
    if (!options?.force && Date.now() - this.lastActivityAt < PROBE_MIN_IDLE_MS) {
      return;
    }
    this.sendPing();
  }

  /**
   * Called when a hidden tab or window resumes visibility. Accelerates a
   * pending long reconnect backoff with throttle and small jitter so tabs
   * resuming together do not dial in lockstep, or probes an open connection
   * and flushes any deferred reconnect refetch notification once.
   */
  handleVisibilityResume() {
    if (this.disconnected || this.isHidden?.()) return;

    if (this.status === "reconnecting") {
      if (!this.reconnectTimer) return;
      const now = Date.now();
      if (now - this.lastConnectAttemptAt < WS_RECONNECT_ACCELERATE_THROTTLE_MS) {
        return;
      }
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
      this.lastConnectAttemptAt = now;
      const delay = Math.round(Math.random() * WS_RECONNECT_ACCELERATE_JITTER_MS);
      this.logger.info(
        `ws: visibility resumed while reconnecting, accelerating in ${delay}ms`,
      );
      this.reconnectTimer = setTimeout(() => {
        this.reconnectTimer = null;
        this.connect();
      }, delay);
      return;
    }

    if (this.status === "connected") {
      this.probe();
    }
  }

  private recordActivity() {
    this.lastActivityAt = Date.now();
    if (this.awaitingPong) {
      this.awaitingPong = false;
      if (this.pongTimer) {
        clearTimeout(this.pongTimer);
        this.pongTimer = null;
      }
    }
  }

  private startHeartbeat() {
    this.clearHeartbeat();
    this.heartbeatTimer = setInterval(
      () => this.onHeartbeatTick(),
      HEARTBEAT_INTERVAL_MS,
    );
  }

  private onHeartbeatTick() {
    if (this.disconnected || this.status !== "connected") return;
    if (typeof document !== "undefined" && document.visibilityState === "hidden") {
      return;
    }
    if (Date.now() - this.lastActivityAt < HEARTBEAT_INTERVAL_MS) return;
    this.sendPing();
  }

  private sendPing() {
    if (this.disconnected || this.status !== "connected" || this.awaitingPong) {
      return;
    }
    const openState =
      typeof WebSocket !== "undefined" && typeof WebSocket.OPEN === "number"
        ? WebSocket.OPEN
        : 1;
    if (!this.ws || this.ws.readyState !== openState) {
      return;
    }
    this.awaitingPong = true;
    try {
      this.ws.send(JSON.stringify({ type: "ping" }));
    } catch {
      this.handleHeartbeatFailure();
      return;
    }
    this.pongTimer = setTimeout(() => {
      this.pongTimer = null;
      if (this.awaitingPong) {
        this.handleHeartbeatFailure();
      }
    }, HEARTBEAT_TIMEOUT_MS);
  }

  private handleHeartbeatFailure() {
    if (this.disconnected) return;
    this.logger.warn("ws: heartbeat timed out, reconnecting");
    this.teardownSocket();
    this.scheduleReconnect();
  }

  private clearHeartbeat() {
    if (this.heartbeatTimer) {
      clearInterval(this.heartbeatTimer);
      this.heartbeatTimer = null;
    }
    if (this.pongTimer) {
      clearTimeout(this.pongTimer);
      this.pongTimer = null;
    }
    this.awaitingPong = false;
  }

  private teardownSocket() {
    this.clearHeartbeat();
    if (!this.ws) return;
    const ws = this.ws;
    // Remove handlers before close to prevent onclose from scheduling a reconnect
    ws.onopen = null;
    ws.onmessage = null;
    ws.onerror = null;
    ws.onclose = null;
    try {
      ws.close();
    } catch {
      // close() can throw if the socket is already closing/closed; harmless.
    }
    this.ws = null;
  }

  /** Close the socket the way a network drop would; the usual reconnect follows. */
  drop() {
    this.ws?.close();
  }

  disconnect() {
    this.disconnected = true;
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    this.teardownSocket();
    this.hasConnectedBefore = false;
    this.needsRecovery = false;
    this.reconnectAttempt = 0;
    this.pendingReconnectNotify = false;
    this.lastConnectAttemptAt = 0;
    this.lastActivityAt = 0;
    this.handlers.clear();
    this.anyHandlers.clear();
    this.onReconnectCallbacks.clear();
    this.statusListeners.clear();
  }

  getStatus(): WSConnectionStatus {
    return this.status;
  }

  onStatusChange(listener: () => void) {
    this.statusListeners.add(listener);
    return () => {
      this.statusListeners.delete(listener);
    };
  }

  private setStatus(next: WSConnectionStatus) {
    if (this.status === next) return;
    this.status = next;
    for (const listener of this.statusListeners) listener();
  }

  on(event: WSEventType, handler: EventHandler) {
    if (!this.handlers.has(event)) {
      this.handlers.set(event, new Set());
    }
    this.handlers.get(event)!.add(handler);
    return () => {
      this.handlers.get(event)?.delete(handler);
    };
  }

  onAny(handler: (msg: WSMessage) => void) {
    this.anyHandlers.add(handler);
    return () => {
      this.anyHandlers.delete(handler);
    };
  }

  onReconnect(callback: () => void) {
    this.onReconnectCallbacks.add(callback);
    return () => {
      this.onReconnectCallbacks.delete(callback);
    };
  }

  send(message: WSMessage) {
    if (this.ws?.readyState === WebSocket.OPEN) {
      this.ws.send(JSON.stringify(message));
    }
  }
}
