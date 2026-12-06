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
// protocol-level ping/pong invisibly to JS, so the only health signal
// available to application code is inbound traffic.
//
// Once a socket is authenticated, every HEARTBEAT_INTERVAL_MS the client
// checks whether anything arrived during the last interval. If not, it
// probes: it sends an app-level {"type":"ping"} (the server replies
// {"type":"pong"}, server/internal/realtime/hub.go) and declares the socket
// dead only if no frame at all arrives after the ping within
// PROBE_TIMEOUT_MS. Never closing on a stale timestamp alone matters after
// the page was paused (sleep, background throttling): the first timer to run
// sees a long silence even on a socket that is still healthy. Durations use
// the monotonic clock, so a wall-clock adjustment cannot fake or hide one.
const HEARTBEAT_INTERVAL_MS = 45_000;
const PROBE_TIMEOUT_MS = 10_000;

const monotonicNow = () => performance.now();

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
  /** Runs only while the current socket is authenticated. */
  private heartbeatTimer: ReturnType<typeof setInterval> | null = null;
  /** Reply window of the in-flight probe; at most one probe at a time. */
  private probeTimer: ReturnType<typeof setTimeout> | null = null;
  /** Monotonic time of the current socket's last inbound frame, parseable or not. */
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
    // Nothing from a previous socket may judge this one: it starts probing
    // only after it authenticates (onAuthenticated → startHeartbeat).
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

    const ws = new WebSocket(url.toString());
    this.ws = ws;

    // Every callback ignores a socket that is no longer the current one: a
    // socket given up on by the heartbeat can still deliver a late frame or
    // close event, and must not touch the state of its replacement.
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
      // Update before any parsing: even an unparseable or non-conforming
      // frame is proof the TCP path is alive, which is all the half-open
      // detection below cares about. A frame arriving after a ping also
      // answers the in-flight probe.
      this.lastFrameAt = monotonicNow();
      this.clearProbe();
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
      // Heartbeat reply: its only job was updating lastFrameAt above.
      if ((msg as any).type === "pong") return;
      this.logger.debug("received", msg.type);
      const observer = getRealtimeObserver();
      if (observer) {
        runWithSyncCauses([observer.onEvent(msg, false)], () => this.dispatch(msg));
      } else {
        this.dispatch(msg);
      }
    };

    ws.onclose = () => this.handleSocketClosed(ws);

    ws.onerror = () => {
      // Suppress — onclose handles reconnect; errors during StrictMode
      // double-fire are expected in dev and harmless.
    };
  }

  /**
   * One-shot teardown of the current socket followed by the normal backoff.
   * Reached from `onclose`, or directly from a failed probe: after close() on
   * an unresponsive peer the browser may wait for the closing handshake to
   * time out before firing `onclose`, so the heartbeat does not wait for it.
   * Detaching the handlers makes that late `onclose` a no-op, so one dead
   * socket schedules exactly one reconnect.
   */
  private handleSocketClosed(ws: WebSocket) {
    if (this.ws !== ws) return;
    ws.onopen = null;
    ws.onmessage = null;
    ws.onclose = null;
    ws.onerror = null;
    this.ws = null;
    this.stopHeartbeat();
    this.scheduleReconnect();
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
    // Probe only once the server has accepted this socket: a socket stuck in
    // auth limbo is torn down by the server, not by us.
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

  private startHeartbeat() {
    this.stopHeartbeat();
    this.lastFrameAt = monotonicNow();
    this.heartbeatTimer = setInterval(() => {
      const quietFor = monotonicNow() - (this.lastFrameAt ?? 0);
      if (quietFor >= HEARTBEAT_INTERVAL_MS) this.probe();
    }, HEARTBEAT_INTERVAL_MS);
  }

  private stopHeartbeat() {
    if (this.heartbeatTimer) {
      clearInterval(this.heartbeatTimer);
      this.heartbeatTimer = null;
    }
    this.clearProbe();
    this.lastFrameAt = null;
  }

  private clearProbe() {
    if (this.probeTimer) {
      clearTimeout(this.probeTimer);
      this.probeTimer = null;
    }
  }

  /**
   * Sends an app-level ping and gives the socket PROBE_TIMEOUT_MS to deliver
   * any frame; onmessage clears the timer, so only traffic received after the
   * ping counts. Calls made while a probe is in flight join it. A socket
   * that stays silent is closed and handed straight to the reconnect backoff;
   * once re-authenticated, the reconnect callbacks refetch what was missed.
   * `ping`/`pong` are transport frames, not WSEventType business events, so
   * they are serialized directly, like the auth frame in onopen.
   */
  private probe() {
    const ws = this.ws;
    if (!this.heartbeatTimer || !ws || ws.readyState !== WebSocket.OPEN) return;
    if (this.probeTimer) return;
    ws.send(JSON.stringify({ type: "ping" }));
    this.probeTimer = setTimeout(() => {
      this.probeTimer = null;
      if (this.ws !== ws) return;
      this.logger.warn(
        `ws: no reply to ping within ${PROBE_TIMEOUT_MS / 1000}s,` +
          " closing suspected half-open connection",
      );
      ws.close();
      this.handleSocketClosed(ws);
    }, PROBE_TIMEOUT_MS);
  }

  /**
   * Probes the connection now instead of at the next heartbeat tick. The
   * platform layer calls it when a dead socket is most likely to be found —
   * the page becoming visible again after sleep, the network coming back
   * online. A healthy socket answers the ping and is left untouched; before
   * authentication this is a no-op.
   */
  checkHealth() {
    this.probe();
  }

  /** Close the socket the way a network drop would; the usual reconnect follows. */
  drop() {
    this.ws?.close();
  }

  disconnect() {
    this.stopHeartbeat();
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
