import type { WSMessage, WSEventType } from "../types/events";
import { type Logger, noopLogger } from "../logger";
import { getRealtimeObserver, runWithSyncCauses } from "./realtime-observer";
import { BULK_ROUTE_TIMEOUT_MS, bulkWsUrl, suspendBulkRoute } from "./bulk-route";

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

// A task subscription the server could not authorize because its lookup
// failed (not because it was refused) is asked for again after this long, so a
// database blip does not leave an open transcript frozen until the next
// reconnect.
const TASK_SUBSCRIBE_RETRY_MS = 5_000;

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
  // Whether the current socket was dialed on the bulk address (./bulk-route),
  // and whether the previous attempt failed there. A browser does not say why
  // a handshake failed, so the next attempt simply uses the normal address.
  private onBulkRoute = false;
  private bulkRouteFailed = false;
  // One-shot per connection. A non-conforming frame can repeat hundreds of
  // times per session, so we log the first drop and suppress the rest. Reset
  // on each connect() so a fresh connection logs once again.
  private badFrameLogged = false;
  private onReconnectCallbacks = new Set<() => void>();
  private anyHandlers = new Set<(msg: WSMessage) => void>();
  private status: WSConnectionStatus = "connecting";
  private statusListeners = new Set<() => void>();
  private logger: Logger;
  // Runs whose `task:message` frames this connection asks for, each with the
  // callbacks of the views that hold it open (MUL-11279). The server sends an
  // issue run's frames to this client only while it is subscribed to the run,
  // so every (re)authenticated connection asks again for all of them.
  private taskSubscriptions = new Map<string, Set<{ onSubscribed?: () => void }>>();
  // A hidden page asks for no runs; the views keep their subscriptions and
  // get them back, with an `onSubscribed` refetch, when the page shows again.
  private taskSubscriptionsPaused = false;
  // At most one pending lookup_failed retry per run. Anything that asks the
  // server again, confirms, or ends the subscription supersedes it.
  private taskRetryTimers = new Map<string, ReturnType<typeof setTimeout>>();

  /**
   * Reads the current token at connect time. A reconnect can happen long
   * after this client was built — long enough for a sliding session to have
   * been renewed in between — so the token the auth frame carries has to be
   * looked up now, not captured once (MUL-7436).
   */
  private getToken: (() => string | null) | undefined;

  constructor(
    url: string,
    options?: {
      logger?: Logger;
      cookieAuth?: boolean;
      identity?: WSClientIdentity;
      getToken?: () => string | null;
    },
  ) {
    this.baseUrl = url;
    this.logger = options?.logger ?? noopLogger;
    this.cookieAuth = options?.cookieAuth ?? false;
    this.identity = options?.identity;
    this.getToken = options?.getToken;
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
    this.badFrameLogged = false;
    this.setStatus(this.reconnectAttempt > 0 || this.needsRecovery ? "reconnecting" : "connecting");
    const bulkUrl = this.bulkRouteFailed ? null : bulkWsUrl();
    this.onBulkRoute = bulkUrl !== null;
    const url = new URL(bulkUrl ?? this.baseUrl);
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
    // Tells the server this client subscribes to the runs it shows, so it can
    // stop receiving every other run's transcript frames (MUL-11279).
    url.searchParams.set("task_messages", "subscribed");

    const ws = new WebSocket(url.toString());
    this.ws = ws;
    if (this.onBulkRoute) {
      // A browser can wait minutes for an address that never answers.
      setTimeout(() => {
        if (this.ws === ws && this.status !== "connected") ws.close();
      }, BULK_ROUTE_TIMEOUT_MS);
    }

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
      if (
        frameType === "subscribe_ack" ||
        frameType === "subscribe_error" ||
        frameType === "unsubscribe_ack"
      ) {
        this.onScopeFrame(frameType, msg.payload);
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
      this.bulkRouteFailed = this.onBulkRoute && this.status !== "connected";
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
    const base = Math.min(
      RECONNECT_BASE_DELAY_MS * 2 ** this.reconnectAttempt,
      RECONNECT_MAX_DELAY_MS,
    );
    // ±20 % jitter so clients that disconnected at the same time don't
    // reconnect in lockstep.
    const jitter = base * 0.2 * (Math.random() * 2 - 1);
    const delay = Math.round(
      Math.min(base + jitter, RECONNECT_MAX_DELAY_MS),
    );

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

  private onAuthenticated() {
    this.logger.info("connected");
    const recoveredConnection =
      this.hasConnectedBefore || this.reconnectAttempt > 0 || this.needsRecovery;
    this.reconnectAttempt = 0;
    this.needsRecovery = false;
    this.lastActivityAt = Date.now();
    if (this.bulkRouteFailed) {
      this.bulkRouteFailed = false;
      suspendBulkRoute();
    }
    this.setStatus("connected");
    this.startHeartbeat();
    // A new connection starts with no subscriptions on the server.
    for (const taskId of this.taskSubscriptions.keys()) {
      this.sendTaskScopeFrame("subscribe", taskId);
    }
    if (recoveredConnection) {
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
    if (
      this.status === "reconnecting" ||
      (this.status === "connecting" && options?.force)
    ) {
      // Do not tear down an in-flight reconnect handshake when visibilitychange
      // and focus fire back-to-back on the same activation. Explicit network
      // recovery (`online`, force: true) or manual retry still replaces the socket.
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
    if (!options?.force && Date.now() - this.lastActivityAt < PROBE_MIN_IDLE_MS) {
      return;
    }
    this.sendPing();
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

  /** Reconnect if this socket is on the bulk address, which was just changed or removed. */
  leaveBulkRoute() {
    if (this.onBulkRoute) this.drop();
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
    this.lastActivityAt = 0;
    this.handlers.clear();
    this.anyHandlers.clear();
    this.onReconnectCallbacks.clear();
    this.statusListeners.clear();
    this.taskSubscriptions.clear();
    this.cancelTaskRetry();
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

  /**
   * Receive this run's `task:message` frames while the returned function has
   * not been called. Calls are counted per run, so several views can show the
   * same run. `onSubscribed` runs each time the server confirms the
   * subscription — after every reconnect and every return from a hidden page
   * too — and should refetch the transcript: frames written before that
   * moment were not sent to this client.
   */
  subscribeTask(taskId: string, onSubscribed?: () => void): () => void {
    const entry = { onSubscribed };
    let entries = this.taskSubscriptions.get(taskId);
    if (!entries) {
      entries = new Set();
      this.taskSubscriptions.set(taskId, entries);
      this.sendTaskScopeFrame("subscribe", taskId);
    }
    entries.add(entry);
    return () => {
      const current = this.taskSubscriptions.get(taskId);
      if (!current?.delete(entry) || current.size > 0) return;
      this.taskSubscriptions.delete(taskId);
      this.sendTaskScopeFrame("unsubscribe", taskId);
    };
  }

  /** Stop asking for run transcripts while the page is hidden. */
  setTaskSubscriptionsPaused(paused: boolean) {
    if (this.taskSubscriptionsPaused === paused) return;
    this.taskSubscriptionsPaused = paused;
    this.cancelTaskRetry();
    // Send the change itself, not through sendTaskScopeFrame, which drops
    // every frame while paused.
    if (!this.canSendScopeFrame()) return;
    for (const taskId of this.taskSubscriptions.keys()) {
      this.ws!.send(
        JSON.stringify({
          type: paused ? "unsubscribe" : "subscribe",
          payload: { scope: "task", id: taskId },
        }),
      );
    }
  }

  private canSendScopeFrame() {
    // Before auth_ack the server reads a frame as the auth frame.
    return this.status === "connected" && this.ws?.readyState === WebSocket.OPEN;
  }

  private sendTaskScopeFrame(type: "subscribe" | "unsubscribe", taskId: string) {
    this.cancelTaskRetry(taskId);
    if (this.taskSubscriptionsPaused || !this.canSendScopeFrame()) return;
    this.ws!.send(JSON.stringify({ type, payload: { scope: "task", id: taskId } }));
  }

  private onScopeFrame(type: string, payload: unknown) {
    const { scope, id, error } = (payload ?? {}) as {
      scope?: string;
      id?: string;
      error?: string;
    };
    if (scope !== "task" || !id) return;
    if (type === "subscribe_ack") {
      this.cancelTaskRetry(id);
      // A run released before its ack arrived has no entries left to notify.
      for (const entry of this.taskSubscriptions.get(id) ?? []) {
        try {
          entry.onSubscribed?.();
        } catch {
          // ignore subscriber callback errors
        }
      }
      return;
    }
    if (type === "subscribe_error") {
      this.logger.warn("ws: task subscription refused", id, error);
      if (error !== "lookup_failed") return;
      this.cancelTaskRetry(id);
      this.taskRetryTimers.set(
        id,
        setTimeout(() => {
          this.taskRetryTimers.delete(id);
          if (this.taskSubscriptions.has(id)) this.sendTaskScopeFrame("subscribe", id);
        }, TASK_SUBSCRIBE_RETRY_MS),
      );
    }
  }

  /** Cancel the pending retry for one run, or for every run. */
  private cancelTaskRetry(taskId?: string) {
    for (const [id, timer] of this.taskRetryTimers) {
      if (taskId !== undefined && id !== taskId) continue;
      clearTimeout(timer);
      this.taskRetryTimers.delete(id);
    }
  }
}
