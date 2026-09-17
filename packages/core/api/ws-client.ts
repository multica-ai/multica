import type { WSMessage, WSEventType } from "../types/events";
import { type Logger, noopLogger } from "../logger";
import { getRealtimeObserver, runWithSyncCauses } from "./realtime-observer";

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

// Half-open detection. A socket can die without the browser ever noticing:
// a NAT/proxy silently drops the idle connection, the OS sleeps and wakes,
// or the network path changes (Wi-Fi ↔ VPN ↔ LAN). In every one of those
// cases readyState stays OPEN, no close frame ever arrives, `onclose` never
// fires, and the reconnect backoff above never starts — the UI shows live
// data that has secretly stopped updating. Browsers handle the
// protocol-level ping/pong invisible to JS, so the only health signal
// available to application code is inbound traffic. The client therefore
// sends its own {"type":"ping"} app-level frame (the server replies
// {"type":"pong"}, server/internal/realtime/hub.go) every
// HEARTBEAT_INTERVAL_MS — short enough to also keep an idle socket fed
// under the server's 60s pongWait read deadline — and force-closes a socket
// from which nothing (pong or business event) has arrived for
// HEARTBEAT_SILENCE_TIMEOUT_MS. The 3x multiplier tolerates two missed
// heartbeat replies, avoiding reconnect churn on brief network stalls.
const HEARTBEAT_INTERVAL_MS = 45_000;
const HEARTBEAT_SILENCE_TIMEOUT_MS = 3 * HEARTBEAT_INTERVAL_MS;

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
  private reconnectAttempt = 0;
  private hasConnectedBefore = false;
  // One-shot per connection. A non-conforming frame can repeat hundreds of
  // times per session, so we log the first drop and suppress the rest. Reset
  // on each connect() so a fresh connection logs once again.
  private badFrameLogged = false;
  /** Interval sending app-level pings and checking the silence window. */
  private heartbeatTimer: ReturnType<typeof setInterval> | null = null;
  /** Epoch ms of the last inbound frame — any frame, parseable or not. */
  private lastFrameAt: number | null = null;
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
    this.badFrameLogged = false;
    this.setStatus(this.reconnectAttempt > 0 ? "reconnecting" : "connecting");
    // A heartbeat interval from a previous connection must not survive into
    // this one: its ticks would close over the *new* socket before auth
    // completes, and a stale lastFrameAt could misjudge the fresh connection.
    this.stopHeartbeat();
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

    this.ws = new WebSocket(url.toString());

    this.ws.onopen = () => {
      const token = this.getToken?.() ?? this.token;
      if (!this.cookieAuth && token) {
        this.ws!.send(
          JSON.stringify({ type: "auth", payload: { token } }),
        );
        return;
      }

      this.onAuthenticated();
    };

    this.ws.onmessage = (event) => {
      // Update before any parsing: even an unparseable or non-conforming
      // frame is proof the TCP path is alive, which is all the half-open
      // detection below cares about.
      this.lastFrameAt = Date.now();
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
      if ((msg as any).type === "auth_ack") {
        this.onAuthenticated();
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

    this.ws.onclose = () => {
      this.stopHeartbeat();
      this.scheduleReconnect();
    };

    this.ws.onerror = () => {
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
    this.reconnectTimer = setTimeout(() => this.connect(), delay);
  }

  private onAuthenticated() {
    this.logger.info("connected");
    // Start the heartbeat only once the server has accepted this socket:
    // unauthenticated connections are short-lived by design, and a socket
    // stuck in auth limbo gets torn down by the server, not by us.
    this.startHeartbeat();
    const recoveredConnection = this.hasConnectedBefore || this.reconnectAttempt > 0;
    this.reconnectAttempt = 0;
    this.setStatus("connected");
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
   * Runs the half-open detection cycle: send an application-level ping, then
   * check the silence window. One interval drives both jobs because the ping
   * itself is the traffic that should reset the window on a healthy socket —
   * the server's {"type":"pong"} reply updates lastFrameAt via onmessage
   * before the next tick's silence check.
   */
  private startHeartbeat() {
    this.stopHeartbeat();
    this.lastFrameAt = Date.now();
    this.heartbeatTimer = setInterval(() => {
      this.sendPing();
      this.checkHealth();
    }, HEARTBEAT_INTERVAL_MS);
  }

  private stopHeartbeat() {
    if (this.heartbeatTimer) {
      clearInterval(this.heartbeatTimer);
      this.heartbeatTimer = null;
    }
  }

  /** `ping`/`pong` are transport control frames, not WSEventType business
   *  events — serialized directly, same bypass as the auth frame in onopen. */
  private sendPing() {
    if (this.ws?.readyState === WebSocket.OPEN) {
      this.ws.send(JSON.stringify({ type: "ping" }));
    }
  }

  /**
   * Force-closes a socket that has received nothing for the silence window —
   * by then the connection is a one-way black hole: readyState is OPEN, the
   * server's answers go nowhere, and `onclose` will never fire on its own.
   * Closing deliberately enters the normal onclose → scheduleReconnect →
   * connect path, so recovery reuses the entire existing machinery
   * (backoff, auth re-negotiation, reconnect callbacks, cache refetches).
   *
   * Public so the platform layer can probe on transition points where a
   * half-open socket is most likely to be discovered — a tab returning to
   * visibility after sleep, the network coming back online — instead of
   * waiting for the next interval tick.
   */
  checkHealth() {
    if (this.lastFrameAt === null) return;
    if (!this.ws || this.ws.readyState !== WebSocket.OPEN) return;
    const silentFor = Date.now() - this.lastFrameAt;
    if (silentFor < HEARTBEAT_SILENCE_TIMEOUT_MS) return;
    this.logger.warn(
      `ws: no inbound frames for ${Math.round(silentFor / 1000)}s` +
        ` (>${Math.round(HEARTBEAT_SILENCE_TIMEOUT_MS / 1000)}s heartbeat window),` +
        " closing suspected half-open connection",
    );
    this.ws.close();
  }

  /** Close the socket the way a network drop would; the usual reconnect follows. */
  drop() {
    this.ws?.close();
  }

  disconnect() {
    this.stopHeartbeat();
    this.lastFrameAt = null;
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    if (this.ws) {
      // Remove handlers before close to prevent onclose from scheduling a reconnect
      this.ws.onclose = null;
      this.ws.onerror = null;
      this.ws.close();
      this.ws = null;
    }
    this.hasConnectedBefore = false;
    this.reconnectAttempt = 0;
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
