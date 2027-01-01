/**
 * Mobile WebSocket transport.
 *
 * Layer 1 of the realtime stack — owns a single socket, knows nothing about
 * React, AppState, NetInfo, or business events. Just: dial, redial with
 * backoff, dispatch frames to handlers.
 *
 * Differs from packages/core/api/ws-client.ts:
 *   - Exponential backoff with full jitter (1s base, 30s cap) — web's fixed
 *     3s reconnect would stampede the server when 1000+ phones wake up
 *     together after iOS suspends them.
 *   - Three-state lifecycle (idle / active / paused) so the provider can
 *     pause on background and resume on foreground without racing the
 *     auto-reconnect timer.
 *   - Detaches socket handlers BEFORE close() to avoid the spurious
 *     onclose-triggered reconnect that bites RN (close is async over the
 *     bridge — see facebook/react-native#9465).
 *   - Token-mode auth only (no cookies on native).
 *
 * Server compatibility: same protocol as web/desktop. Sends
 *   {type:"auth", payload:{token}} as first frame; expects {type:"auth_ack"}
 *   before any business events. workspace_slug + client_platform passed as
 *   query params on the upgrade URL (RN's WebSocket can't set headers).
 */
import type {
  WSEventPayload,
  WSEventType,
  WSMessage,
} from "@multica/core/types";
import { normalizeTaskMessagePayload } from "@multica/core/api/schemas";

/** Generic handler used internally by the dispatcher map. Each `on<E>()`
 *  call narrows this to `(payload: WSEventPayload<E>, actorId?) => void`
 *  at the call site — callers get the precise payload type and never
 *  need a `as XxxPayload` cast. */
type EventHandler = (payload: unknown, actorId?: string) => void;
type AnyHandler = (msg: WSMessage) => void;

interface Logger {
  info: (...args: unknown[]) => void;
  warn: (...args: unknown[]) => void;
  debug: (...args: unknown[]) => void;
}

const noopLogger: Logger = {
  info: () => {},
  warn: () => {},
  debug: () => {},
};

export interface WSClientOptions {
  /** wss://host/ws — no query params; the client appends them. */
  url: string;
  /** Bearer token sent as the first frame. */
  token: string;
  /** Reads the CURRENT token at auth-frame time. A reconnect can happen long
   *  after this client was built — long enough for a sliding session to have
   *  been renewed in between — so `token` above is only the value to fall
   *  back on when no reader is supplied (MUL-7436). */
  getToken?: () => string | null;
  /** Workspace slug — server resolves to UUID and gates membership. */
  workspaceSlug: string;
  /** Mobile app version, surfaced to server logs for debuggability. */
  clientVersion?: string;
  logger?: Logger;
}

const RECONNECT_BASE_MS = 1_000;
const RECONNECT_CAP_MS = 30_000;
const RECONNECT_MAX_EXPONENT = 6; // 1s → 64s ceiling, capped at 30s

// React Native does not surface WebSocket control Ping/Pong frames to
// JavaScript. The server sends control pings, but an iOS/NAT half-open socket
// can still look OPEN here forever. Its `/ws` handler also supports text
// {type:"ping"} → {type:"pong"}, which gives the mobile transport an
// observable liveness check without changing the protocol.
const HEARTBEAT_INTERVAL_MS = 25_000;
const HEARTBEAT_TIMEOUT_MS = 10_000;

// A task subscription the server could not authorize because its lookup
// failed (not because it was refused) is asked for again after this long.
const TASK_SUBSCRIBE_RETRY_MS = 5_000;

/**
 * Lifecycle state — drives whether onclose schedules a reconnect:
 *   idle    — never connected, or fully disconnected. No reconnect on close.
 *   active  — wants to be connected. onclose → schedule reconnect.
 *   paused  — caller asked us to be off (e.g. app backgrounded). onclose
 *             does nothing; resume() reopens.
 */
type State = "idle" | "active" | "paused";

export class WSClient {
  private ws: WebSocket | null = null;
  private state: State = "idle";
  private reconnectAttempt = 0;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private heartbeatTimer: ReturnType<typeof setInterval> | null = null;
  private pongTimer: ReturnType<typeof setTimeout> | null = null;
  private awaitingPong = false;
  private hasConnectedBefore = false;
  // The socket that received auth_ack. Before it, the server reads any frame
  // as the auth frame, so subscriptions wait for it.
  private authenticatedSocket: WebSocket | null = null;
  // Runs whose task:message frames this connection asks for, each with the
  // callbacks of the screens holding it open (MUL-11279). The server sends an
  // issue run's frames to this client only while it is subscribed to the run.
  private readonly taskSubscriptions = new Map<string, Set<{ onSubscribed?: () => void }>>();
  // At most one pending lookup_failed retry per run. Anything that asks the
  // server again, confirms, or ends the subscription supersedes it.
  private readonly taskRetryTimers = new Map<string, ReturnType<typeof setTimeout>>();

  private readonly handlers = new Map<WSEventType, Set<EventHandler>>();
  private readonly anyHandlers = new Set<AnyHandler>();
  private readonly onReconnectCallbacks = new Set<() => void>();

  private readonly opts: WSClientOptions;
  private readonly logger: Logger;

  constructor(opts: WSClientOptions) {
    this.opts = opts;
    this.logger = opts.logger ?? noopLogger;
  }

  // ── public lifecycle ────────────────────────────────────────────────

  /** Idle → active. Initial connect. */
  connect() {
    if (this.state === "active") return;
    this.state = "active";
    this.openSocket();
  }

  /** Anything → idle. Full teardown — used on unmount / sign-out. */
  disconnect() {
    this.state = "idle";
    this.clearReconnect();
    this.teardownSocket();
    this.reconnectAttempt = 0;
    this.hasConnectedBefore = false;
    this.taskSubscriptions.clear();
    this.cancelTaskRetry();
  }

  /** Active → paused. Used by the provider when AppState=background.
   *  iOS will kill backgrounded sockets within seconds anyway; closing
   *  cleanly avoids the kernel-level reset surfacing as an error on
   *  resume. */
  pause() {
    if (this.state !== "active") return;
    this.state = "paused";
    this.clearReconnect();
    this.teardownSocket();
  }

  /** Return to the foreground with one fresh socket. An active socket may
   *  also need replacing after iOS silently drops the connection. */
  resume() {
    if (this.state === "idle") return;
    this.state = "active";
    this.forceReconnect();
  }

  /** Force a fresh socket without going through paused. Used when NetInfo
   *  reports we just came back online — the existing socket is likely a
   *  zombie (TCP keepalive timeout takes minutes; we want seconds). */
  forceReconnect() {
    if (this.state !== "active") return;
    this.clearReconnect();
    this.teardownSocket();
    this.reconnectAttempt = 0;
    this.openSocket();
  }

  // ── public subscription ─────────────────────────────────────────────

  on<E extends WSEventType>(
    event: E,
    handler: (payload: WSEventPayload<E>, actorId?: string) => void,
  ) {
    let set = this.handlers.get(event);
    if (!set) {
      set = new Set();
      this.handlers.set(event, set);
    }
    // Store as the erased EventHandler in the map; the public signature
    // gives callers the typed payload at the call site.
    set.add(handler as EventHandler);
    return () => {
      this.handlers.get(event)?.delete(handler as EventHandler);
    };
  }

  onAny(handler: AnyHandler) {
    this.anyHandlers.add(handler);
    return () => {
      this.anyHandlers.delete(handler);
    };
  }

  /** Fires every time auth_ack arrives AFTER the first one — i.e. on each
   *  reconnect. Subscribers use this to invalidate query caches because
   *  any events between disconnect and reconnect were lost (no replay
   *  in v1). */
  onReconnect(cb: () => void) {
    this.onReconnectCallbacks.add(cb);
    return () => {
      this.onReconnectCallbacks.delete(cb);
    };
  }

  send(message: WSMessage) {
    if (this.ws?.readyState === WebSocket.OPEN) {
      this.ws.send(JSON.stringify(message));
    }
  }

  /** Receive this run's task:message frames until the returned function is
   *  called. Calls are counted per run. `onSubscribed` runs each time the
   *  server confirms the subscription, after every reconnect too, and should
   *  refetch the transcript: frames written before it were not sent here. */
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

  // ── internal ────────────────────────────────────────────────────────

  private openSocket() {
    const url = new URL(this.opts.url);
    url.searchParams.set("workspace_slug", this.opts.workspaceSlug);
    url.searchParams.set("client_platform", "mobile");
    url.searchParams.set("client_os", "ios");
    if (this.opts.clientVersion) {
      url.searchParams.set("client_version", this.opts.clientVersion);
    }
    // Tells the server this client subscribes to the runs it shows, so it can
    // stop receiving every other run's transcript frames (MUL-11279).
    url.searchParams.set("task_messages", "subscribed");

    const ws = new WebSocket(url.toString());
    this.ws = ws;
    this.logger.info("[ws] dialing", url.toString().replace(/token=[^&]*/, "token=…"));

    ws.onopen = () => {
      this.logger.info("[ws] socket open, sending auth frame");
      ws.send(
        JSON.stringify({
          type: "auth",
          payload: { token: this.opts.getToken?.() ?? this.opts.token },
        }),
      );
    };

    ws.onmessage = (event) => {
      let msg: WSMessage;
      try {
        msg = JSON.parse(event.data as string) as WSMessage;
      } catch {
        this.logger.warn("[ws] non-JSON frame ignored");
        return;
      }

      // Validate the envelope before transport frames or business dispatch.
      // JSON primitives (including null) and non-string types are not events.
      const type = (msg as { type?: unknown } | null)?.type;
      if (typeof type !== "string" || !type) {
        // Server-side error frames have shape {error: "..."}; log and drop.
        // Reconnect loop is bounded by auth-store's 401 handler eventually
        // tearing this client down via disconnect().
        this.logger.warn("[ws] frame without a string type", event.data);
        return;
      }
      if (type === "auth_ack") {
        this.onAuthenticated();
        return;
      }
      if (type === "pong") {
        this.onPong();
        return;
      }
      if (type === "subscribe_ack" || type === "subscribe_error" || type === "unsubscribe_ack") {
        this.onScopeFrame(type, msg.payload);
        return;
      }
      if (type === "task:message") {
        msg.payload = normalizeTaskMessagePayload(msg.payload);
      }
      this.logger.debug("[ws] event", type);
      const set = this.handlers.get(msg.type);
      if (set) {
        for (const handler of set) handler(msg.payload, msg.actor_id);
      }
      for (const handler of this.anyHandlers) handler(msg);
    };

    ws.onerror = () => {
      // onerror is always paired with onclose — let onclose handle
      // reconnect. Logging here adds noise during normal teardown.
    };

    ws.onclose = () => {
      const wasOurs = this.ws === ws;
      // If we already swapped in a new socket, this onclose is from a
      // detached old one — ignore. (We try to detach handlers in
      // teardownSocket() but RN may dispatch onclose async over the bridge.)
      if (!wasOurs) return;

      this.ws = null;
      this.clearHeartbeat();
      this.logger.warn("[ws] socket closed");
      if (this.state === "active") this.scheduleReconnect();
    };
  }

  private onAuthenticated() {
    this.reconnectAttempt = 0;
    this.authenticatedSocket = this.ws;
    this.logger.info("[ws] authenticated");
    this.startHeartbeat();
    // A new connection starts with no subscriptions on the server.
    for (const taskId of this.taskSubscriptions.keys()) {
      this.sendTaskScopeFrame("subscribe", taskId);
    }
    if (this.hasConnectedBefore) {
      for (const cb of this.onReconnectCallbacks) {
        try {
          cb();
        } catch (err) {
          this.logger.warn("[ws] onReconnect callback threw", err);
        }
      }
    }
    this.hasConnectedBefore = true;
  }

  private sendTaskScopeFrame(type: "subscribe" | "unsubscribe", taskId: string) {
    this.cancelTaskRetry(taskId);
    const ws = this.ws;
    if (!ws || ws !== this.authenticatedSocket || ws.readyState !== WebSocket.OPEN) return;
    ws.send(JSON.stringify({ type, payload: { scope: "task", id: taskId } }));
  }

  private onScopeFrame(type: string, payload: unknown) {
    const { scope, id, error } = (payload ?? {}) as { scope?: string; id?: string; error?: string };
    if (scope !== "task" || !id) return;
    if (type === "subscribe_ack") {
      this.cancelTaskRetry(id);
      for (const entry of this.taskSubscriptions.get(id) ?? []) {
        try {
          entry.onSubscribed?.();
        } catch (err) {
          this.logger.warn("[ws] task subscription callback threw", err);
        }
      }
      return;
    }
    if (type === "subscribe_error") {
      this.logger.warn("[ws] task subscription refused", id, error);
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

  private scheduleReconnect() {
    this.reconnectAttempt += 1;
    // Full jitter: random in [0, ceiling]. Spreads thundering herds when
    // many clients reconnect simultaneously (post-server-restart, post-
    // network-flap). AWS Builders' Library "Timeouts, retries, and backoff
    // with jitter" is the canonical reference.
    const exp = Math.min(this.reconnectAttempt, RECONNECT_MAX_EXPONENT);
    const ceiling = Math.min(RECONNECT_BASE_MS * 2 ** exp, RECONNECT_CAP_MS);
    const delay = Math.floor(Math.random() * ceiling);
    this.logger.info(
      `[ws] reconnecting in ${delay}ms (attempt ${this.reconnectAttempt})`,
    );
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null;
      if (this.state === "active") this.openSocket();
    }, delay);
  }

  private clearReconnect() {
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
  }

  /**
   * An application-level heartbeat is deliberately scoped to authenticated,
   * foreground sockets. A missed pong is treated like any other disconnect:
   * close the stale socket and feed recovery through the existing exponential
   * backoff + full-jitter scheduler rather than immediately redialing.
   */
  private startHeartbeat() {
    this.clearHeartbeat();
    this.sendHeartbeat();
    this.heartbeatTimer = setInterval(
      () => this.sendHeartbeat(),
      HEARTBEAT_INTERVAL_MS,
    );
  }

  private sendHeartbeat() {
    if (this.state !== "active" || this.ws?.readyState !== WebSocket.OPEN) {
      return;
    }

    this.awaitingPong = true;
    try {
      // `ping`/`pong` are transport frames rather than business events, so
      // they intentionally stay outside WSEventType / WSMessage.
      this.ws.send(JSON.stringify({ type: "ping" }));
    } catch {
      this.reconnectAfterHeartbeatFailure();
      return;
    }

    this.pongTimer = setTimeout(() => {
      if (this.awaitingPong) {
        this.logger.warn("[ws] heartbeat timed out");
        this.reconnectAfterHeartbeatFailure();
      }
    }, HEARTBEAT_TIMEOUT_MS);
  }

  private onPong() {
    if (!this.awaitingPong) return;
    this.awaitingPong = false;
    if (this.pongTimer) {
      clearTimeout(this.pongTimer);
      this.pongTimer = null;
    }
    this.logger.debug("[ws] heartbeat pong");
  }

  private reconnectAfterHeartbeatFailure() {
    if (this.state !== "active") return;
    this.teardownSocket();
    // Do not use forceReconnect(): health failures must retain the normal
    // exponential-backoff + full-jitter protection used by onclose.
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
    // Detach BEFORE close — onclose firing after teardown would re-enter
    // the reconnect path against a discarded socket.
    ws.onopen = null;
    ws.onmessage = null;
    ws.onerror = null;
    ws.onclose = null;
    try {
      ws.close();
    } catch {
      // close() can throw if the socket is already in CLOSING/CLOSED;
      // harmless.
    }
    this.ws = null;
  }
}
