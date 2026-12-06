import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { WSClient } from "./ws-client";
import type { WSMessage } from "../types/events";

// Capture URL passed to WebSocket so we can assert the connect-time
// query string.  We don't simulate the full WS lifecycle here — only the
// upgrade URL construction, which is what carries client identity.
class FakeWebSocket {
  static lastUrl: string | null = null;
  static lastInstance: FakeWebSocket | null = null;
  // Constants of the real WebSocket class. WSClient branches on
  // WebSocket.OPEN; heartbeat tests also need CLOSED to emulate the
  // browser having completed a close so repeated probes stay no-ops.
  static readonly OPEN = 1;
  static readonly CLOSED = 3;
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

  // ── Half-open heartbeat tests ───────────────────────────────────────
  //
  // A half-open socket is one where the browser still reports OPEN and
  // onclose never fires, but nothing the server sends ever arrives. Only
  // inbound frames prove the path alive: after 45s without one the client
  // pings, and a socket that sends nothing back within 10s is torn down
  // into the normal reconnect path.

  describe("half-open heartbeat", () => {
    const PING = JSON.stringify({ type: "ping" });

    beforeEach(() => {
      vi.useFakeTimers();
      // Pin jitter so every first reconnect delay is exactly 1000ms.
      vi.spyOn(Math, "random").mockReturnValue(0.5);
    });

    afterEach(() => {
      vi.restoreAllMocks();
      vi.useRealTimers();
    });

    function openSocket(client: WSClient): FakeWebSocket {
      client.connect();
      const ws = FakeWebSocket.lastInstance!;
      ws.readyState = FakeWebSocket.OPEN;
      ws.onopen?.();
      return ws;
    }

    /** Connect and authenticate. With no token set, onopen authenticates
     *  immediately, so the heartbeat is running. */
    function authenticatedClient() {
      const client = new WSClient("ws://localhost:8080/ws");
      const ws = openSocket(client);
      return { client, ws };
    }

    function pingCount(ws: FakeWebSocket): number {
      return ws.sent.filter((frame) => frame === PING).length;
    }

    function receive(ws: FakeWebSocket, frame: object) {
      ws.onmessage?.({ data: JSON.stringify(frame) });
    }

    /** Spy on close() that also moves the socket out of OPEN, as a real
     *  browser does synchronously. It never fires onclose: against an
     *  unresponsive peer the browser can wait a long time before it does. */
    function spyClose(ws: FakeWebSocket) {
      return vi
        .spyOn(ws, "close")
        .mockImplementation(() => (ws.readyState = FakeWebSocket.CLOSED));
    }

    it("pings only after a full interval without inbound frames", () => {
      const { ws } = authenticatedClient();

      // Busy socket: business frames keep arriving, no ping needed.
      for (let i = 0; i < 4; i++) {
        vi.advanceTimersByTime(30_000);
        receive(ws, { type: "issue:updated", payload: {} });
      }
      expect(pingCount(ws)).toBe(0);

      // Idle for a full interval: the next tick pings.
      vi.advanceTimersByTime(90_000);
      expect(pingCount(ws)).toBe(1);
    });

    it("keeps an idle socket that answers pings, and does not dispatch the pong", () => {
      const { client, ws } = authenticatedClient();
      const closeSpy = spyClose(ws);
      const anyHandler = vi.fn();
      client.onAny(anyHandler);

      for (let i = 0; i < 4; i++) {
        vi.advanceTimersByTime(45_000);
        receive(ws, { type: "pong" });
      }
      vi.advanceTimersByTime(10_000);
      expect(pingCount(ws)).toBe(4);
      expect(closeSpy).not.toHaveBeenCalled();
      expect(anyHandler).not.toHaveBeenCalled();
    });

    it("tears down a socket that does not answer and reconnects without waiting for onclose", () => {
      const { ws } = authenticatedClient();
      const closeSpy = spyClose(ws);

      vi.advanceTimersByTime(45_000);
      expect(pingCount(ws)).toBe(1);
      vi.advanceTimersByTime(9_999);
      expect(closeSpy).not.toHaveBeenCalled();

      vi.advanceTimersByTime(1);
      expect(closeSpy).toHaveBeenCalledTimes(1);

      // onclose never fired, yet the backoff already started.
      vi.advanceTimersByTime(1_000);
      expect(FakeWebSocket.lastInstance).not.toBe(ws);
    });

    it("reconnects and refetches only once when the old socket's onclose arrives late", () => {
      const client = new WSClient("ws://localhost:8080/ws");
      const onReconnect = vi.fn();
      client.onReconnect(onReconnect);
      const oldWs = openSocket(client);
      const lateOnclose = oldWs.onclose;
      spyClose(oldWs);

      vi.advanceTimersByTime(55_000); // ping, then no reply in the window
      vi.advanceTimersByTime(1_000); // backoff → new socket
      const newWs = FakeWebSocket.lastInstance!;
      expect(newWs).not.toBe(oldWs);
      newWs.readyState = FakeWebSocket.OPEN;
      newWs.onopen?.();
      expect(onReconnect).toHaveBeenCalledTimes(1);

      // The browser finally reports the old socket closed.
      lateOnclose?.();
      vi.advanceTimersByTime(30_000);
      expect(FakeWebSocket.lastInstance).toBe(newWs);
      expect(onReconnect).toHaveBeenCalledTimes(1);
    });

    it("leaves a reconnected socket alone until it authenticates", () => {
      const client = new WSClient("ws://localhost:8080/ws");
      client.setAuth("tok", "acme");
      const oldWs = openSocket(client);
      receive(oldWs, { type: "auth_ack" });
      spyClose(oldWs);
      vi.advanceTimersByTime(55_000); // old socket declared dead
      vi.advanceTimersByTime(1_000); // backoff → new socket

      // New socket is OPEN and has sent its auth frame, but auth_ack is slow.
      const newWs = FakeWebSocket.lastInstance!;
      const closeSpy = spyClose(newWs);
      newWs.readyState = FakeWebSocket.OPEN;
      newWs.onopen?.();
      vi.advanceTimersByTime(5 * 60_000);
      client.checkHealth(); // e.g. the page became visible
      vi.advanceTimersByTime(60_000);
      expect(pingCount(newWs)).toBe(0);
      expect(closeSpy).not.toHaveBeenCalled();

      // Once authenticated, its own heartbeat starts from a fresh clock.
      receive(newWs, { type: "auth_ack" });
      vi.advanceTimersByTime(44_999);
      expect(pingCount(newWs)).toBe(0);
      vi.advanceTimersByTime(1);
      expect(pingCount(newWs)).toBe(1);
    });

    it("ignores frames from a socket it already gave up on", () => {
      const client = new WSClient("ws://localhost:8080/ws");
      const oldWs = openSocket(client);
      const lateOnmessage = oldWs.onmessage;
      const anyHandler = vi.fn();
      client.onAny(anyHandler);
      spyClose(oldWs);
      vi.advanceTimersByTime(56_000); // dead → backoff → new socket
      const newWs = openSocket(client);
      const closeSpy = spyClose(newWs);

      // New socket goes silent; a late frame from the old one must not
      // count as its sign of life, nor reach subscribers.
      vi.advanceTimersByTime(45_000);
      lateOnmessage?.({ data: JSON.stringify({ type: "issue:updated", payload: {} }) });
      vi.advanceTimersByTime(10_000);
      expect(anyHandler).not.toHaveBeenCalled();
      expect(closeSpy).toHaveBeenCalledTimes(1);
    });

    it("checkHealth() probes a healthy socket without closing it, and repeated calls share one probe", () => {
      const { client, ws } = authenticatedClient();
      const closeSpy = spyClose(ws);

      // Page resumes after a long pause: visibility and online fire together.
      vi.advanceTimersByTime(30_000);
      client.checkHealth();
      client.checkHealth();
      expect(pingCount(ws)).toBe(1);

      receive(ws, { type: "pong" });
      vi.advanceTimersByTime(10_000);
      expect(closeSpy).not.toHaveBeenCalled();
    });

    it("keeps a socket whose pong arrives while the wall clock is set back", () => {
      const { client, ws } = authenticatedClient();
      const closeSpy = spyClose(ws);

      client.checkHealth();
      vi.setSystemTime(Date.now() - 100);
      vi.advanceTimersByTime(30);
      receive(ws, { type: "pong" });
      vi.advanceTimersByTime(10_000);
      expect(closeSpy).not.toHaveBeenCalled();
    });

    it("does not count frames from before the ping as a reply", () => {
      // Authenticate and probe in the same millisecond: the auth_ack must not
      // answer a probe that was sent after it.
      const client = new WSClient("ws://localhost:8080/ws");
      client.setAuth("tok", "acme");
      const ws = openSocket(client);
      const closeSpy = spyClose(ws);
      receive(ws, { type: "auth_ack" });
      client.checkHealth();
      expect(pingCount(ws)).toBe(1);

      vi.advanceTimersByTime(10_000);
      expect(closeSpy).toHaveBeenCalledTimes(1);
    });

    it("runs a single heartbeat when the same socket is acknowledged twice", () => {
      const client = new WSClient("ws://localhost:8080/ws");
      client.setAuth("tok", "acme");
      const ws = openSocket(client);
      receive(ws, { type: "auth_ack" });
      receive(ws, { type: "auth_ack" });

      vi.advanceTimersByTime(45_000);
      expect(pingCount(ws)).toBe(1);
    });

    it("stops probing once disconnect() has been called", () => {
      const { client, ws } = authenticatedClient();
      vi.advanceTimersByTime(45_000); // probe in flight
      client.disconnect();
      const sentAfterDisconnect = ws.sent.slice();

      vi.advanceTimersByTime(300_000);
      client.checkHealth();
      expect(ws.sent).toEqual(sentAfterDisconnect);
      expect(FakeWebSocket.lastInstance).toBe(ws);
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
