import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { WSClient } from "./ws-client";
import {
  computeWsReconnectDelay,
  WS_RECONNECT_ACCELERATE_JITTER_MS,
  WS_RECONNECT_ACCELERATE_THROTTLE_MS,
} from "./ws-reconnect-policy";
import type { WSMessage } from "../types/events";

// Capture URL passed to WebSocket so we can assert the connect-time
// query string.  We don't simulate the full WS lifecycle here — only the
// upgrade URL construction, which is what carries client identity.
class FakeWebSocket {
  static lastUrl: string | null = null;
  static lastInstance: FakeWebSocket | null = null;
  // Fields read by WSClient.connect()/disconnect(), all no-op here.
  onopen: (() => void) | null = null;
  onmessage: ((ev: { data: string }) => void) | null = null;
  onclose: (() => void) | null = null;
  onerror: (() => void) | null = null;
  readyState = 0;
  constructor(url: string) {
    FakeWebSocket.lastUrl = url;
    FakeWebSocket.lastInstance = this;
  }
  close() {}
  sent: string[] = [];
  send(frame: string) {
    this.sent.push(frame);
  }
}

describe("WSClient", () => {
  beforeEach(() => {
    FakeWebSocket.lastUrl = null;
    FakeWebSocket.lastInstance = null;
    vi.stubGlobal("WebSocket", FakeWebSocket as unknown as typeof WebSocket);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("includes client identity in the upgrade URL when configured", () => {
    const ws = new WSClient("ws://example.test/ws", {
      identity: { platform: "desktop", version: "1.2.3", os: "macos" },
    });
    ws.setAuth("tok", "acme");
    ws.connect();

    const url = new URL(FakeWebSocket.lastUrl!);
    expect(url.searchParams.get("workspace_slug")).toBe("acme");
    expect(url.searchParams.get("client_platform")).toBe("desktop");
    expect(url.searchParams.get("client_version")).toBe("1.2.3");
    expect(url.searchParams.get("client_os")).toBe("macos");
    // Token must never appear in the URL — it is delivered as the first
    // WS message in token mode.
    expect(url.searchParams.has("token")).toBe(false);
  });

  it("omits client_* params when identity is not configured", () => {
    const ws = new WSClient("ws://example.test/ws");
    ws.setAuth("tok", "acme");
    ws.connect();

    const url = new URL(FakeWebSocket.lastUrl!);
    expect(url.searchParams.has("client_platform")).toBe(false);
    expect(url.searchParams.has("client_version")).toBe(false);
    expect(url.searchParams.has("client_os")).toBe(false);
  });

  it("only includes the identity fields that are set", () => {
    const ws = new WSClient("ws://example.test/ws", {
      identity: { platform: "cli" },
    });
    ws.setAuth("tok", "acme");
    ws.connect();

    const url = new URL(FakeWebSocket.lastUrl!);
    expect(url.searchParams.get("client_platform")).toBe("cli");
    expect(url.searchParams.has("client_version")).toBe(false);
    expect(url.searchParams.has("client_os")).toBe(false);
  });

  it("truncates the logged payload when an unparseable frame is large", () => {
    const logger = {
      debug: vi.fn(),
      info: vi.fn(),
      warn: vi.fn(),
      error: vi.fn(),
    };
    const ws = new WSClient("ws://example.test/ws", { logger });
    ws.connect();

    const huge = "x".repeat(5000);
    FakeWebSocket.lastInstance!.onmessage?.({ data: huge });

    expect(logger.warn).toHaveBeenCalledTimes(1);
    const [, summary] = logger.warn.mock.calls[0] as [string, string];
    expect(summary.length).toBeLessThan(huge.length);
    expect(summary).toContain("truncated");
    expect(summary).toContain("5000");
    expect(summary.startsWith("x".repeat(200))).toBe(true);
  });

  it("logs and skips malformed frames without breaking later messages", () => {
    const logger = {
      debug: vi.fn(),
      info: vi.fn(),
      warn: vi.fn(),
      error: vi.fn(),
    };
    const ws = new WSClient("ws://example.test/ws", { logger });
    const handler = vi.fn();
    ws.on("issue:updated", handler);
    ws.connect();

    expect(() => {
      FakeWebSocket.lastInstance!.onmessage?.({ data: `{"type":"issue` });
    }).not.toThrow();

    FakeWebSocket.lastInstance!.onmessage?.({
      data: JSON.stringify({
        type: "issue:updated",
        payload: { id: "issue-1" },
      }),
    });

    expect(logger.warn).toHaveBeenCalledWith(
      "ws: received unparseable message",
      `{"type":"issue`,
    );
    expect(handler).toHaveBeenCalledWith(
      { id: "issue-1" },
      undefined,
      undefined,
    );
  });

  it("drops frames without a string type without throwing, and keeps dispatching", () => {
    // Regression for MUL-3418: a frame whose parsed JSON lacks a string `type`
    // (an out-of-protocol frame, or a bare JSON primitive) used to throw an
    // uncaught TypeError out of onmessage via `msg.type.split(...)` in a
    // downstream onAny handler, flooding `$exception` telemetry.
    const logger = {
      debug: vi.fn(),
      info: vi.fn(),
      warn: vi.fn(),
      error: vi.fn(),
    };
    const ws = new WSClient("ws://example.test/ws", { logger });

    // A downstream consumer that assumes a string type, exactly like the
    // realtime sync's onAny dispatcher.
    const anyHandler = vi.fn((msg: WSMessage) => msg.type.split(":")[0]);
    ws.onAny(anyHandler);
    const issueHandler = vi.fn();
    ws.on("issue:updated", issueHandler);
    ws.connect();

    const badFrames = [
      JSON.stringify({ payload: {} }), // object, no type
      "42", // bare number
      "true", // bare bool
      "[]", // array
    ];
    for (const data of badFrames) {
      expect(() => {
        FakeWebSocket.lastInstance!.onmessage?.({ data });
      }).not.toThrow();
    }

    // Bad frames never reached any handler.
    expect(anyHandler).not.toHaveBeenCalled();
    expect(issueHandler).not.toHaveBeenCalled();

    // A valid frame after the bad ones still dispatches normally.
    FakeWebSocket.lastInstance!.onmessage?.({
      data: JSON.stringify({ type: "issue:updated", payload: { id: "i-1" } }),
    });
    expect(issueHandler).toHaveBeenCalledWith({ id: "i-1" }, undefined, undefined);
    expect(anyHandler).toHaveBeenCalledTimes(1);

    // The drop is logged at most once per connection despite four bad frames.
    expect(logger.warn).toHaveBeenCalledTimes(1);
    expect(logger.warn.mock.calls[0]?.[0]).toBe(
      "ws: dropping frame without a string type",
    );
  });

  it("passes actor_id and actor_type to event handlers", () => {
    const ws = new WSClient("ws://example.test/ws");
    ws.setAuth("tok", "acme");
    ws.connect();

    const handler = vi.fn();
    ws.on("issue:created", handler);

    const fakeWs = (ws as any).ws as FakeWebSocket;
    fakeWs.onmessage?.({
      data: JSON.stringify({
        type: "issue:created",
        payload: { id: "issue-1" },
        actor_id: "user-123",
        actor_type: "user",
      }),
    });

    expect(handler).toHaveBeenCalledWith(
      { id: "issue-1" },
      "user-123",
      "user",
    );
  });

  // ── Reconnect backoff tests ────────────────────────────────────────

  describe("reconnect backoff", () => {
    let setTimeoutSpy: ReturnType<typeof vi.spyOn>;

    beforeEach(() => {
      vi.useFakeTimers();
      setTimeoutSpy = vi.spyOn(globalThis, "setTimeout");
    });

    afterEach(() => {
      setTimeoutSpy.mockRestore();
      vi.useRealTimers();
    });

    /** Return the delay (ms) passed to the most recent setTimeout call. */
    function lastTimerDelay(): number {
      const calls = setTimeoutSpy.mock.calls;
      return calls[calls.length - 1]?.[1] as number;
    }

    function simulateDisconnect() {
      FakeWebSocket.lastInstance!.onclose?.();
    }

    /** Simulate the server acknowledging the auth token. In token mode the
     *  client sends `{type:"auth"}` on open, and the server replies with
     *  `{type:"auth_ack"}`. Only then does `onAuthenticated()` fire and
     *  reset the reconnect counter. */
    function simulateAuthAck() {
      FakeWebSocket.lastInstance!.onmessage?.({
        data: JSON.stringify({ type: "auth_ack" }),
      });
    }

    it("reports connecting, connected, then reconnecting until the next auth ack", () => {
      const ws = new WSClient("ws://example.test/ws");
      const listener = vi.fn();
      ws.onStatusChange(listener);
      ws.setAuth("tok", "acme");
      ws.connect();
      expect(ws.getStatus()).toBe("connecting");

      simulateAuthAck();
      expect(ws.getStatus()).toBe("connected");

      simulateDisconnect();
      expect(ws.getStatus()).toBe("reconnecting");
      vi.runOnlyPendingTimers();
      expect(ws.getStatus()).toBe("reconnecting");

      simulateAuthAck();
      expect(ws.getStatus()).toBe("connected");
      expect(listener).toHaveBeenCalledTimes(3);
    });

    it("uses ~1000ms base delay for the first reconnect attempt", () => {
      // Pin Math.random so jitter is deterministic: random()=0.5 → jitter=0.
      vi.stubGlobal(
        "Math",
        new Proxy(Math, {
          get(target, prop) {
            if (prop === "random") return () => 0.5;
            return (target as any)[prop];
          },
        }),
      );

      const ws = new WSClient("ws://example.test/ws");
      ws.connect();
      simulateDisconnect();

      expect(lastTimerDelay()).toBe(1000);
    });

    it("doubles the base delay on consecutive failures (exponential)", () => {
      vi.stubGlobal(
        "Math",
        new Proxy(Math, {
          get(target, prop) {
            if (prop === "random") return () => 0.5;
            return (target as any)[prop];
          },
        }),
      );

      const ws = new WSClient("ws://example.test/ws");
      ws.connect();

      // Attempt 1: base = 1000 * 2^0 = 1000
      simulateDisconnect();
      expect(lastTimerDelay()).toBe(1000);

      // Fire the timer → connect() → new FakeWebSocket → simulate disconnect
      vi.advanceTimersByTime(1000);
      // Attempt 2: base = 1000 * 2^1 = 2000
      simulateDisconnect();
      expect(lastTimerDelay()).toBe(2000);

      vi.advanceTimersByTime(2000);
      // Attempt 3: base = 1000 * 2^2 = 4000
      simulateDisconnect();
      expect(lastTimerDelay()).toBe(4000);

      vi.advanceTimersByTime(4000);
      // Attempt 4: base = 1000 * 2^3 = 8000
      simulateDisconnect();
      expect(lastTimerDelay()).toBe(8000);
    });

    it("caps the delay at 30s even after many failures", () => {
      vi.stubGlobal(
        "Math",
        new Proxy(Math, {
          get(target, prop) {
            if (prop === "random") return () => 0.5;
            return (target as any)[prop];
          },
        }),
      );

      const ws = new WSClient("ws://example.test/ws");
      ws.connect();

      // Drive through enough failures to exceed the cap:
      // 2^5 = 32000 > 30000, so attempt 6 should be capped.
      const delays = [1000, 2000, 4000, 8000, 16000];
      for (const d of delays) {
        simulateDisconnect();
        expect(lastTimerDelay()).toBe(d);
        vi.advanceTimersByTime(d);
      }

      // Attempt 6: 1000 * 2^5 = 32000 → capped to 30000
      simulateDisconnect();
      expect(lastTimerDelay()).toBe(30000);
    });

    it("applies jitter so delays vary with Math.random", () => {
      // Stub Math.random to alternate between 0 (jitter = -20%) and
      // 1 (jitter = +20%), producing deterministic min/max delays.
      let callCount = 0;
      vi.stubGlobal(
        "Math",
        new Proxy(Math, {
          get(target, prop) {
            if (prop === "random") return () => (callCount++ % 2 === 0 ? 0 : 1);
            return (target as any)[prop];
          },
        }),
      );

      const ws = new WSClient("ws://example.test/ws");

      // First disconnect: random()=0 → jitter = 1000 * 0.2 * (0*2-1) = -200 → 800ms
      ws.connect();
      simulateDisconnect();
      const delay1 = lastTimerDelay();

      // Second disconnect: random()=1 → jitter = 1000 * 0.2 * (1*2-1) = +200 → 1200ms
      vi.clearAllTimers();
      ws.disconnect();
      ws.connect();
      simulateDisconnect();
      const delay2 = lastTimerDelay();

      // The two delays must differ and fall within [800, 1200].
      expect(delay1).toBe(800);
      expect(delay2).toBe(1200);
    });

    it("resets the attempt counter on successful authentication", () => {
      vi.stubGlobal(
        "Math",
        new Proxy(Math, {
          get(target, prop) {
            if (prop === "random") return () => 0.5;
            return (target as any)[prop];
          },
        }),
      );

      const ws = new WSClient("ws://example.test/ws");
      ws.setAuth("tok", "acme");
      ws.connect();

      // Two failures: delays 1000, 2000
      simulateDisconnect();
      expect(lastTimerDelay()).toBe(1000);
      vi.advanceTimersByTime(1000);

      simulateDisconnect();
      expect(lastTimerDelay()).toBe(2000);
      vi.advanceTimersByTime(2000);

      // Successful connection resets the counter.
      simulateAuthAck();

      // Next failure should be back to the base delay.
      simulateDisconnect();
      expect(lastTimerDelay()).toBe(1000);
    });

    it("notifies reconnect when the initial connection succeeds only after a retry", () => {
      const ws = new WSClient("ws://example.test/ws");
      ws.setAuth("tok", "acme");
      const onReconnect = vi.fn();
      ws.onReconnect(onReconnect);
      ws.connect();

      simulateDisconnect();
      vi.runOnlyPendingTimers();
      simulateAuthAck();

      expect(onReconnect).toHaveBeenCalledTimes(1);
    });

    it("keeps retrying indefinitely with capped delay", () => {
      vi.stubGlobal(
        "Math",
        new Proxy(Math, {
          get(target, prop) {
            if (prop === "random") return () => 0.5;
            return (target as any)[prop];
          },
        }),
      );

      const logger = {
        debug: vi.fn(),
        info: vi.fn(),
        warn: vi.fn(),
        error: vi.fn(),
      };
      const ws = new WSClient("ws://example.test/ws", { logger });
      ws.connect();

      // Drive past the old 20-attempt limit — all should schedule a reconnect.
      for (let i = 0; i < 25; i++) {
        simulateDisconnect();
        const delay = lastTimerDelay();
        // Once past attempt 5 (base > 30000), delay should be capped at 30s.
        if (i >= 5) {
          expect(delay).toBe(30000);
        }
        vi.advanceTimersByTime(delay);
      }

      // The 26th disconnect should STILL schedule a reconnect (no give-up).
      const timerCountBefore = setTimeoutSpy.mock.calls.length;
      simulateDisconnect();
      expect(setTimeoutSpy.mock.calls.length).toBe(timerCountBefore + 1);
      expect(lastTimerDelay()).toBe(30000);
      // No "giving up" error should have been logged.
      expect(logger.error).not.toHaveBeenCalled();
    });

    it("disconnect() cancels a pending reconnect and resets the counter", () => {
      vi.stubGlobal(
        "Math",
        new Proxy(Math, {
          get(target, prop) {
            if (prop === "random") return () => 0.5;
            return (target as any)[prop];
          },
        }),
      );

      const ws = new WSClient("ws://example.test/ws");
      ws.connect();

      // Two failures to bump the counter.
      simulateDisconnect();
      vi.advanceTimersByTime(1000);
      simulateDisconnect();
      // A reconnect timer is now pending.

      // Explicit disconnect should cancel the pending timer.
      ws.disconnect();
      vi.advanceTimersByTime(10_000);
      // No new WebSocket should have been created after the disconnect.
      // The last URL should still be from the second connect() call.

      // A fresh connect() after disconnect should start from attempt 0.
      ws.connect();
      simulateDisconnect();
      expect(lastTimerDelay()).toBe(1000);
    });
  });
});

// A socket can be reconnecting hours after the provider built this client —
// long enough for a sliding session to have been renewed. Sending the token
// captured at construction would authenticate the new connection with a
// credential on its way out (MUL-7436).
describe("WSClient session renewal", () => {
  beforeEach(() => {
    FakeWebSocket.lastUrl = null;
    FakeWebSocket.lastInstance = null;
    vi.stubGlobal("WebSocket", FakeWebSocket as unknown as typeof WebSocket);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("reads the current token on every connect", () => {
    let current = "token-v1";
    const ws = new WSClient("ws://example.test/ws", {
      getToken: () => current,
    });
    ws.setAuth("token-v1", "acme");

    ws.connect();
    FakeWebSocket.lastInstance!.onopen!();
    expect(JSON.parse(FakeWebSocket.lastInstance!.sent[0]!)).toEqual({
      type: "auth",
      payload: { token: "token-v1" },
    });

    // Session renewed between connections.
    current = "token-v2";

    ws.connect();
    FakeWebSocket.lastInstance!.onopen!();
    expect(JSON.parse(FakeWebSocket.lastInstance!.sent[0]!)).toEqual({
      type: "auth",
      payload: { token: "token-v2" },
    });
  });

  it("sends no auth frame in cookie mode, where the cookie rides the upgrade", () => {
    const ws = new WSClient("ws://example.test/ws", {
      cookieAuth: true,
      getToken: () => "should-not-be-used",
    });
    ws.setAuth(null, "acme");

    ws.connect();
    FakeWebSocket.lastInstance!.onopen!();

    expect(FakeWebSocket.lastInstance!.sent).toEqual([]);
  });
});

describe("WSClient liveness heartbeat and recovery probes", () => {
  class OpenableFakeWebSocket extends FakeWebSocket {
    static OPEN = 1;
    closed = false;
    constructor(url: string) {
      super(url);
      this.readyState = OpenableFakeWebSocket.OPEN;
    }
    override close() {
      this.closed = true;
      this.readyState = 3;
    }
  }

  beforeEach(() => {
    vi.useFakeTimers();
    FakeWebSocket.lastUrl = null;
    FakeWebSocket.lastInstance = null;
    vi.stubGlobal(
      "WebSocket",
      OpenableFakeWebSocket as unknown as typeof WebSocket,
    );
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  function authenticate(ws: WSClient) {
    ws.setAuth("tok", "acme");
    ws.connect();
    const sock = FakeWebSocket.lastInstance as OpenableFakeWebSocket;
    sock.onopen?.();
    sock.onmessage?.({ data: JSON.stringify({ type: "auth_ack" }) });
    return sock;
  }

  it("pings after 30s of silence, swallows pong frames, and stays connected", () => {
    const ws = new WSClient("ws://example.test/ws");
    const onAny = vi.fn();
    ws.onAny(onAny);
    const sock = authenticate(ws);

    vi.advanceTimersByTime(30_000);
    expect(sock.sent.map((f) => JSON.parse(f))).toEqual([
      { type: "auth", payload: { token: "tok" } },
      { type: "ping" },
    ]);

    sock.onmessage?.({ data: JSON.stringify({ type: "pong" }) });
    expect(onAny).not.toHaveBeenCalled();

    // Pong cleared the 10s deadline — socket stays open and connected.
    vi.advanceTimersByTime(15_000);
    expect(sock.closed).toBe(false);
    expect(ws.getStatus()).toBe("connected");
    ws.disconnect();
  });

  it("skips idle ping when server frames arrived within the heartbeat interval", () => {
    const ws = new WSClient("ws://example.test/ws");
    const sock = authenticate(ws);

    vi.advanceTimersByTime(20_000);
    sock.onmessage?.({
      data: JSON.stringify({ type: "comment:created", payload: {} }),
    });

    vi.advanceTimersByTime(10_000);
    // Only the initial auth frame was sent; traffic 10s ago proved liveness.
    expect(sock.sent).toHaveLength(1);
    ws.disconnect();
  });

  it("tears down a zombie socket on pong timeout and fires onReconnect once recovered", () => {
    vi.stubGlobal(
      "Math",
      new Proxy(Math, {
        get(target, prop) {
          if (prop === "random") return () => 0.5;
          return (target as any)[prop];
        },
      }),
    );

    const ws = new WSClient("ws://example.test/ws");
    const onReconnect = vi.fn();
    ws.onReconnect(onReconnect);
    const firstSock = authenticate(ws);

    // 30s idle triggers ping; 10s without pong tears down the zombie socket.
    vi.advanceTimersByTime(30_000);
    expect(firstSock.sent.at(-1)).toBe(JSON.stringify({ type: "ping" }));

    vi.advanceTimersByTime(10_000);
    expect(firstSock.closed).toBe(true);
    expect(ws.getStatus()).toBe("reconnecting");

    // Reconnect timer fires after 1000ms and authenticates a fresh socket.
    vi.advanceTimersByTime(1_000);
    const secondSock = FakeWebSocket.lastInstance as OpenableFakeWebSocket;
    expect(secondSock).not.toBe(firstSock);
    secondSock.onopen?.();
    secondSock.onmessage?.({ data: JSON.stringify({ type: "auth_ack" }) });

    expect(ws.getStatus()).toBe("connected");
    expect(onReconnect).toHaveBeenCalledTimes(1);
    ws.disconnect();
  });

  it("probe() skips recent activity, pings after 5s idle, and immediately redials while reconnecting", () => {
    const ws = new WSClient("ws://example.test/ws");
    const onReconnect = vi.fn();
    ws.onReconnect(onReconnect);
    const sock1 = authenticate(ws);

    // Immediately after auth: non-forced probe is a no-op; forced probe pings.
    ws.probe();
    expect(sock1.sent).toHaveLength(1);
    ws.probe({ force: true });
    expect(sock1.sent.at(-1)).toBe(JSON.stringify({ type: "ping" }));
    sock1.onmessage?.({ data: JSON.stringify({ type: "pong" }) });

    // After 5s of silence, focus/visibility probe sends a ping.
    vi.advanceTimersByTime(5_000);
    ws.probe();
    expect(sock1.sent).toHaveLength(3);
    expect(sock1.sent.at(-1)).toBe(JSON.stringify({ type: "ping" }));

    // Disconnect enters backoff; probe() skips waiting and dials immediately.
    sock1.onclose?.();
    expect(ws.getStatus()).toBe("reconnecting");
    ws.probe();
    const sock2 = FakeWebSocket.lastInstance as OpenableFakeWebSocket;
    expect(sock2).not.toBe(sock1);
    sock2.onopen?.();
    sock2.onmessage?.({ data: JSON.stringify({ type: "auth_ack" }) });
    expect(onReconnect).toHaveBeenCalledTimes(1);
    ws.disconnect();
  });

  it("probe() preserves reconnect recovery even when the initial connection failed before authenticating", () => {
    const ws = new WSClient("ws://example.test/ws");
    const onReconnect = vi.fn();
    ws.onReconnect(onReconnect);
    ws.setAuth("tok", "acme");
    ws.connect();

    // First socket fails before auth_ack.
    FakeWebSocket.lastInstance!.onclose?.();
    expect(ws.getStatus()).toBe("reconnecting");

    // Online/focus probe resets backoff and dials immediately.
    ws.probe({ force: true });
    const sock2 = FakeWebSocket.lastInstance as OpenableFakeWebSocket;
    sock2.onopen?.();
    sock2.onmessage?.({ data: JSON.stringify({ type: "auth_ack" }) });

    expect(ws.getStatus()).toBe("connected");
    expect(onReconnect).toHaveBeenCalledTimes(1);
    ws.disconnect();
  });

  it("probe() reuses an in-flight reconnect dial on back-to-back calls, while force: true still redials", () => {
    const ws = new WSClient("ws://example.test/ws");
    const onReconnect = vi.fn();
    ws.onReconnect(onReconnect);
    const sock1 = authenticate(ws);

    // Drop into reconnect backoff, then simulate visibilitychange -> focus.
    sock1.onclose?.();
    expect(ws.getStatus()).toBe("reconnecting");

    ws.probe();
    const sock2 = FakeWebSocket.lastInstance as OpenableFakeWebSocket;
    expect(sock2).not.toBe(sock1);
    expect(sock2.closed).toBe(false);

    // Second non-forced probe while sock2 is still dialing must reuse sock2.
    ws.probe();
    expect(FakeWebSocket.lastInstance).toBe(sock2);
    expect(sock2.closed).toBe(false);

    // Forced probe (online event) still replaces the in-flight socket.
    ws.probe({ force: true });
    const sock3 = FakeWebSocket.lastInstance as OpenableFakeWebSocket;
    expect(sock3).not.toBe(sock2);
    expect(sock2.closed).toBe(true);

    sock3.onopen?.();
    sock3.onmessage?.({ data: JSON.stringify({ type: "auth_ack" }) });
    expect(ws.getStatus()).toBe("connected");
    expect(onReconnect).toHaveBeenCalledTimes(1);
    ws.disconnect();
  });

  it("uses computeReconnectDelay with visibility context and defers onReconnect while hidden", () => {
    let hidden = true;
    const ws = new WSClient("ws://example.test/ws", {
      isHidden: () => hidden,
      computeReconnectDelay: (attempt, ctx) =>
        computeWsReconnectDelay(attempt, { ...ctx, random: () => 0 }),
    });
    const onReconnect = vi.fn();
    ws.onReconnect(onReconnect);
    const sock1 = authenticate(ws);

    // Drop while hidden -> waits at least 10s (background tier 0 min).
    sock1.onclose?.();
    expect(ws.getStatus()).toBe("reconnecting");
    vi.advanceTimersByTime(9_999);
    expect(FakeWebSocket.lastInstance).toBe(sock1);

    vi.advanceTimersByTime(1);
    const sock2 = FakeWebSocket.lastInstance as OpenableFakeWebSocket;
    expect(sock2).not.toBe(sock1);
    sock2.onopen?.();
    sock2.onmessage?.({ data: JSON.stringify({ type: "auth_ack" }) });

    // Connected in the background, but onReconnect stays deferred until visible.
    expect(ws.getStatus()).toBe("connected");
    expect(onReconnect).not.toHaveBeenCalled();

    // Still hidden -> handleVisibilityResume is a no-op.
    ws.handleVisibilityResume();
    expect(onReconnect).not.toHaveBeenCalled();

    // A second drop+recovery while still hidden coalesces into one notification.
    sock2.onclose?.();
    vi.advanceTimersByTime(10_000);
    const sock3 = FakeWebSocket.lastInstance as OpenableFakeWebSocket;
    sock3.onopen?.();
    sock3.onmessage?.({ data: JSON.stringify({ type: "auth_ack" }) });
    expect(onReconnect).not.toHaveBeenCalled();

    // Switching back to visible flushes onReconnect exactly once.
    hidden = false;
    ws.handleVisibilityResume();
    expect(onReconnect).toHaveBeenCalledTimes(1);

    // Repeated visibility resumes do not double-fire.
    ws.handleVisibilityResume();
    expect(onReconnect).toHaveBeenCalledTimes(1);
    ws.disconnect();
  });

  it("accelerates a long background backoff on visibility resume with throttle and jitter", () => {
    vi.spyOn(Math, "random").mockReturnValue(0.5);
    let hidden = true;
    const ws = new WSClient("ws://example.test/ws", {
      isHidden: () => hidden,
      computeReconnectDelay: (attempt, ctx) =>
        computeWsReconnectDelay(attempt, { ...ctx, random: () => 1 }),
    });
    const sock1 = authenticate(ws);

    // Drop immediately -> within throttle window (1500ms), resume does not accelerate yet.
    sock1.onclose?.();
    hidden = false;
    ws.handleVisibilityResume();
    vi.advanceTimersByTime(WS_RECONNECT_ACCELERATE_JITTER_MS);
    expect(FakeWebSocket.lastInstance).toBe(sock1);

    // Once past the throttle interval, resume cuts the 45s timer to ~150ms.
    vi.advanceTimersByTime(WS_RECONNECT_ACCELERATE_THROTTLE_MS);
    ws.handleVisibilityResume();
    expect(FakeWebSocket.lastInstance).toBe(sock1);

    vi.advanceTimersByTime(Math.round(0.5 * WS_RECONNECT_ACCELERATE_JITTER_MS));
    const sock2 = FakeWebSocket.lastInstance as OpenableFakeWebSocket;
    expect(sock2).not.toBe(sock1);

    // Back-to-back resume while sock2 is dialing does not tear down sock2.
    ws.handleVisibilityResume();
    expect(FakeWebSocket.lastInstance).toBe(sock2);
    expect(sock2.closed).toBe(false);
    ws.disconnect();
  });

  it("clears pending deferred reconnect notification on disconnect", () => {
    let hidden = true;
    const ws = new WSClient("ws://example.test/ws", {
      isHidden: () => hidden,
      computeReconnectDelay: () => 1_000,
    });
    const onReconnect = vi.fn();
    ws.onReconnect(onReconnect);
    const sock1 = authenticate(ws);

    sock1.onclose?.();
    vi.advanceTimersByTime(1_000);
    const sock2 = FakeWebSocket.lastInstance as OpenableFakeWebSocket;
    sock2.onopen?.();
    sock2.onmessage?.({ data: JSON.stringify({ type: "auth_ack" }) });
    expect(onReconnect).not.toHaveBeenCalled();

    ws.disconnect();
    hidden = false;
    ws.handleVisibilityResume();
    expect(onReconnect).not.toHaveBeenCalled();
  });
});
