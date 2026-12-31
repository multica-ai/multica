import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

// Mock posthog-js before importing the module under test so the module's
// top-level `import posthog from "posthog-js"` resolves to the mock.
vi.mock("posthog-js", () => {
  const mock = {
    init: vi.fn(),
    register: vi.fn(),
    reset: vi.fn(),
    identify: vi.fn(),
    capture: vi.fn(),
    captureException: vi.fn(),
    _isIdentified: vi.fn(() => false),
  };
  return { default: mock };
});

// Re-import per test so module-level `initialized` / cached super-props
// don't leak between cases.
async function loadModule() {
  vi.resetModules();
  const analytics = await import("./index");
  const posthog = (await import("posthog-js")).default as unknown as {
    init: ReturnType<typeof vi.fn>;
    register: ReturnType<typeof vi.fn>;
    reset: ReturnType<typeof vi.fn>;
    identify: ReturnType<typeof vi.fn>;
    capture: ReturnType<typeof vi.fn>;
    captureException: ReturnType<typeof vi.fn>;
    _isIdentified: ReturnType<typeof vi.fn>;
  };
  posthog.init.mockClear();
  posthog.register.mockClear();
  posthog.reset.mockClear();
  posthog.identify.mockClear();
  posthog.capture.mockClear();
  posthog.captureException.mockClear();
  posthog._isIdentified.mockReset();
  posthog._isIdentified.mockReturnValue(false);
  return { analytics, posthog };
}

beforeEach(() => {
  vi.stubGlobal("window", {});
  vi.stubGlobal("navigator", { userAgent: "Mozilla/5.0" });
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("initAnalytics super-properties", () => {
  it("registers client_type and app_version after posthog.init", async () => {
    const { analytics, posthog } = await loadModule();
    analytics.initAnalytics({ key: "k", host: "", appVersion: "1.2.3" });
    expect(posthog.register).toHaveBeenCalledWith({
      client_type: "web",
      app_version: "1.2.3",
      environment: "dev",
      event_schema_version: 2,
      is_demo: false,
    });
  });

  it("omits app_version when not provided", async () => {
    const { analytics, posthog } = await loadModule();
    analytics.initAnalytics({ key: "k", host: "" });
    expect(posthog.register).toHaveBeenCalledWith({
      client_type: "web",
      environment: "dev",
      event_schema_version: 2,
      is_demo: false,
    });
  });

  it("passes ui_host when configured alongside a first-party proxy host", async () => {
    const { analytics, posthog } = await loadModule();
    analytics.initAnalytics({
      key: "k",
      host: "/api/relay",
      uiHost: "https://us.i.posthog.com",
    });
    expect(posthog.init).toHaveBeenCalledWith(
      "k",
      expect.objectContaining({
        api_host: "/api/relay",
        ui_host: "https://us.i.posthog.com",
      }),
    );
  });

  it("detects desktop when window.electron is present", async () => {
    vi.stubGlobal("window", { electron: {} });
    const { analytics, posthog } = await loadModule();
    analytics.initAnalytics({ key: "k", host: "" });
    expect(posthog.register).toHaveBeenCalledWith({
      client_type: "desktop",
      environment: "dev",
      event_schema_version: 2,
      is_demo: false,
    });
  });
});

describe("resetAnalytics", () => {
  it("re-registers super-properties after reset so subsequent events keep client_type", async () => {
    const { analytics, posthog } = await loadModule();
    analytics.initAnalytics({ key: "k", host: "", appVersion: "1.2.3" });
    posthog.register.mockClear();

    analytics.resetAnalytics();

    // reset() wipes persisted super-props; we re-register the cached set so
    // the next session's events keep client_type + app_version.
    expect(posthog.reset).toHaveBeenCalledTimes(1);
    expect(posthog.register).toHaveBeenCalledWith({
      client_type: "web",
      app_version: "1.2.3",
      environment: "dev",
      event_schema_version: 2,
      is_demo: false,
    });
  });

  it("is a no-op when analytics was never initialized", async () => {
    const { analytics, posthog } = await loadModule();
    analytics.resetAnalytics();
    expect(posthog.reset).not.toHaveBeenCalled();
    expect(posthog.register).not.toHaveBeenCalled();
  });

  it("preserves anonymous distinct_id and buffered events when onlyIfIdentified is set on an anonymous visitor", async () => {
    const { analytics, posthog } = await loadModule();

    // Pre-init: buffer a marketing $pageview, then simulate a boot-time 401.
    analytics.captureEvent("$pageview", { $pathname: "/pricing", page_group: "marketing" });
    analytics.resetAnalytics({ onlyIfIdentified: true });

    // Once PostHog finishes initializing as anonymous, it must NOT reset and
    // must flush the buffered $pageview.
    analytics.initAnalytics({ key: "k", host: "" });
    expect(posthog.reset).not.toHaveBeenCalled();
    expect(posthog.capture).toHaveBeenCalledWith(
      "$pageview",
      expect.objectContaining({ $pathname: "/pricing", page_group: "marketing" }),
      undefined,
    );

    // Post-init 401 on an anonymous visitor must also be a no-op.
    analytics.resetAnalytics({ onlyIfIdentified: true });
    expect(posthog.reset).not.toHaveBeenCalled();
  });

  it("resets when onlyIfIdentified is set and PostHog restored an identified user across a refresh (pre-init)", async () => {
    const { analytics, posthog } = await loadModule();
    posthog._isIdentified.mockReturnValue(true);

    // Expired cookie 401 arrives before initAnalytics completes; landing pageview
    // is queued during the same boot.
    analytics.captureEvent("$pageview", { $pathname: "/", page_group: "marketing" });
    analytics.resetAnalytics({ onlyIfIdentified: true });
    analytics.initAnalytics({ key: "k", host: "", appVersion: "1.2.3" });

    // Must reset BEFORE flushing the queued pageview so the visit isn't
    // attributed to the expired user, and must re-register super-properties.
    expect(posthog.reset).toHaveBeenCalledTimes(1);
    expect(posthog.reset.mock.invocationCallOrder[0]).toBeLessThan(
      posthog.capture.mock.invocationCallOrder[0]!,
    );
    expect(posthog.register).toHaveBeenLastCalledWith({
      client_type: "web",
      app_version: "1.2.3",
      environment: "dev",
      event_schema_version: 2,
      is_demo: false,
    });
  });

  it("resets when onlyIfIdentified is set and PostHog restored an identified user across a refresh (post-init)", async () => {
    const { analytics, posthog } = await loadModule();
    posthog._isIdentified.mockReturnValue(true);
    analytics.initAnalytics({ key: "k", host: "" });
    posthog.register.mockClear();

    analytics.resetAnalytics({ onlyIfIdentified: true });
    expect(posthog.reset).toHaveBeenCalledTimes(1);
    expect(posthog.register).toHaveBeenCalledTimes(1);
  });

  it("resets when onlyIfIdentified is set and the user was identified in memory", async () => {
    const { analytics, posthog } = await loadModule();
    analytics.initAnalytics({ key: "k", host: "" });
    analytics.identify("user-1", { email: "a@example.com" });

    analytics.resetAnalytics({ onlyIfIdentified: true });
    expect(posthog.reset).toHaveBeenCalledTimes(1);
  });
});

describe("captureException", () => {
  it("buffers a pre-init exception and flushes it on init", async () => {
    const { analytics, posthog } = await loadModule();
    const err = new Error("boom");

    // Before init: buffered, nothing sent yet.
    analytics.captureException(err, { source: "global-error" });
    expect(posthog.captureException).not.toHaveBeenCalled();

    // Init flushes the buffer in order.
    analytics.initAnalytics({ key: "k", host: "" });
    expect(posthog.captureException).toHaveBeenCalledTimes(1);
    expect(posthog.captureException).toHaveBeenCalledWith(
      err,
      expect.objectContaining({ source: "global-error" }),
    );
  });

  it("sends immediately once initialized", async () => {
    const { analytics, posthog } = await loadModule();
    analytics.initAnalytics({ key: "k", host: "" });
    posthog.captureException.mockClear();

    const err = new Error("later");
    analytics.captureException(err);
    expect(posthog.captureException).toHaveBeenCalledTimes(1);
    expect(posthog.captureException).toHaveBeenCalledWith(err, expect.any(Object));
  });
});

describe("before_send $exception pipeline", () => {
  // before_send is registered inside posthog.init's config; pull it back out of
  // the mock and drive it directly. Dedupe needs a working sessionStorage.
  function makeMemoryStorage() {
    const data = new Map<string, string>();
    return {
      getItem: (k: string) => (data.has(k) ? data.get(k)! : null),
      setItem: (k: string, v: string) => void data.set(k, v),
      removeItem: (k: string) => void data.delete(k),
      clear: () => data.clear(),
      key: (i: number) => Array.from(data.keys())[i] ?? null,
      get length() {
        return data.size;
      },
    };
  }

  type BeforeSend = (
    e: { event: string; properties: Record<string, unknown> } | null,
  ) => unknown;

  function getBeforeSend(posthog: { init: ReturnType<typeof vi.fn> }): BeforeSend {
    const config = posthog.init.mock.calls[0]?.[1] as { before_send: BeforeSend };
    return config.before_send;
  }

  function excEvent() {
    return {
      event: "$exception",
      properties: {
        $exception_list: [
          {
            type: "TypeError",
            value: "Bad email bob@corp.com",
            stacktrace: {
              frames: [{ filename: "a.tsx", function: "f", lineno: 1, colno: 2 }],
            },
          },
        ],
      },
    };
  }

  beforeEach(() => {
    vi.stubGlobal("sessionStorage", makeMemoryStorage());
  });

  it("redacts the message, then drops repeats past the per-fingerprint limit", async () => {
    const { analytics, posthog } = await loadModule();
    analytics.initAnalytics({ key: "k", host: "" });
    const beforeSend = getBeforeSend(posthog);

    const first = beforeSend(excEvent()) as { properties: { $exception_list: Array<{ value: string }> } };
    // Redaction still runs before the fuse.
    expect(first.properties.$exception_list[0]!.value).toBe("Bad email [redacted]");

    expect(beforeSend(excEvent())).not.toBeNull();
    expect(beforeSend(excEvent())).not.toBeNull();
    // 4th identical exception is dropped.
    expect(beforeSend(excEvent())).toBeNull();
  });

  it("passes non-$exception events through untouched", async () => {
    const { analytics, posthog } = await loadModule();
    analytics.initAnalytics({ key: "k", host: "" });
    const beforeSend = getBeforeSend(posthog);

    const evt = { event: "$pageview", properties: { $current_url: "/acme/issues" } };
    expect(beforeSend(evt)).toBe(evt);
  });
});
