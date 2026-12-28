import { describe, expect, it } from "vitest";
import {
  buildDesktopDeepLinkUrl,
  compareSemver,
  parseDesktopHandoffTarget,
  stripOpenInWebParam,
  supportsDesktopDeepLinkKind,
} from "./deep-link";
import {
  DESKTOP_CONFIRMATION_TTL_MS,
  confirmDesktopInstallation,
  confirmedDesktopSupportsKind,
  getConfirmedDesktop,
  getDesktopAutoOpenPreference,
  setDesktopAutoOpenPreference,
  syncConfirmedDesktopVersion,
  type KeyValueStorage,
} from "./preferences";
import { canSilentlyAttemptUnconfirmedAutoOpen, isFirefoxBrowser } from "./browser";
import {
  isSameDesktopHandoffPathname,
  recordCanonicalPathRewrite,
  resetCanonicalPathRewritesForTests,
} from "./notice-store";

function makeStorage(): KeyValueStorage {
  const map = new Map<string, string>();
  return {
    getItem: (k) => map.get(k) ?? null,
    setItem: (k, v) => {
      map.set(k, v);
    },
    removeItem: (k) => {
      map.delete(k);
    },
  };
}

describe("parseDesktopHandoffTarget & buildDesktopDeepLinkUrl", () => {
  it("parses issue detail paths preserving query and comment hash", () => {
    const target = parseDesktopHandoffTarget(
      "/acme/issues/MUL-123?view=activity#comment-c1",
    );
    expect(target).toEqual({
      kind: "issue",
      workspaceSlug: "acme",
      path: "/acme/issues/MUL-123?view=activity#comment-c1",
      displayIdentifier: "MUL-123",
    });
    expect(buildDesktopDeepLinkUrl(target!, "https://multica.ai")).toBe(
      `multica://open/issue?url=${encodeURIComponent("https://multica.ai/acme/issues/MUL-123?view=activity#comment-c1")}`,
    );
  });

  it("hides raw UUIDs from issue displayIdentifier", () => {
    const target = parseDesktopHandoffTarget(
      "/acme/issues/01a1b5e5-e4c5-78d1-ab0e-9c6e708a9939",
    );
    expect(target).toMatchObject({
      kind: "issue",
      displayIdentifier: null,
    });
  });

  it("parses chat session, project detail, and doc detail/history paths", () => {
    expect(
      buildDesktopDeepLinkUrl(
        "/acme/chat?session=s-1&agent=a-1",
        "https://multica.ai",
      ),
    ).toBe(
      `multica://open/chat?url=${encodeURIComponent("https://multica.ai/acme/chat?session=s-1")}`,
    );

    expect(
      buildDesktopDeepLinkUrl(
        "/acme/projects/proj-1?tab=activity#top",
        "https://multica.ai",
      ),
    ).toBe(
      `multica://open/project?url=${encodeURIComponent("https://multica.ai/acme/projects/proj-1?tab=activity#top")}`,
    );

    expect(
      buildDesktopDeepLinkUrl(
        "/acme/docs/doc-1?comment=c1#comment-c1",
        "https://multica.ai",
      ),
    ).toBe(
      `multica://open/doc?url=${encodeURIComponent("https://multica.ai/acme/docs/doc-1?comment=c1#comment-c1")}`,
    );

    expect(
      buildDesktopDeepLinkUrl("/acme/docs/doc-1/history", "https://multica.ai"),
    ).toBe(
      `multica://open/doc?url=${encodeURIComponent("https://multica.ai/acme/docs/doc-1/history")}`,
    );
  });

  it("strips open_in_web when parsing and building links", () => {
    expect(
      stripOpenInWebParam("/acme/issues/MUL-1?view=activity&open_in_web=1#comment-c1"),
    ).toEqual({
      path: "/acme/issues/MUL-1?view=activity#comment-c1",
      hadParam: true,
    });
    expect(
      buildDesktopDeepLinkUrl(
        "/acme/issues/MUL-1?open_in_web=1#comment-c1",
        "https://multica.ai",
      ),
    ).toBe(
      `multica://open/issue?url=${encodeURIComponent("https://multica.ai/acme/issues/MUL-1#comment-c1")}`,
    );
  });

  it.each([
    "/acme/issues",
    "/acme/issues/MUL-1/deliverables/report.pdf",
    "/acme/chat",
    "/acme/chat?agent=a-1",
    "/acme/projects",
    "/acme/docs",
    "/acme/docs/folders/folder-1",
    "/acme/inbox",
    "/acme/settings",
    "/login",
    "//evil.com/acme/issues/MUL-1",
    "https://multica.ai/acme/issues/MUL-1",
  ])("returns null for unsupported path %s", (path) => {
    expect(parseDesktopHandoffTarget(path)).toBeNull();
    expect(buildDesktopDeepLinkUrl(path, "https://multica.ai")).toBeNull();
  });
});

describe("version compatibility", () => {
  it("compares semver including prereleases and v prefix", () => {
    expect(compareSemver("0.17.5", "0.17.4")).toBeGreaterThan(0);
    expect(compareSemver("v0.17.4", "0.17.4")).toBe(0);
    expect(compareSemver("0.17.4-rc.1", "0.17.4")).toBeLessThan(0);
    expect(compareSemver("0.17.5-canary.1", "0.17.4")).toBeGreaterThan(0);
    expect(compareSemver("unknown", "0.8.2")).toBeNull();
  });

  it("enforces per-kind minimum versions and rejects unknown versions", () => {
    expect(supportsDesktopDeepLinkKind("0.8.1", "issue")).toBe(false);
    expect(supportsDesktopDeepLinkKind("0.8.2", "issue")).toBe(true);
    expect(supportsDesktopDeepLinkKind("0.12.9", "chat")).toBe(false);
    expect(supportsDesktopDeepLinkKind("0.13.0", "chat")).toBe(true);
    expect(supportsDesktopDeepLinkKind("0.17.4", "project")).toBe(false);
    expect(supportsDesktopDeepLinkKind("0.17.4", "doc")).toBe(false);
    expect(supportsDesktopDeepLinkKind("0.17.5", "project")).toBe(true);
    expect(supportsDesktopDeepLinkKind("0.18.0", "doc")).toBe(true);
    expect(supportsDesktopDeepLinkKind("unknown", "issue")).toBe(false);
    expect(supportsDesktopDeepLinkKind("", "issue")).toBe(false);
    expect(supportsDesktopDeepLinkKind(null, "issue")).toBe(false);
  });
});

describe("preferences and confirmation storage", () => {
  it("defaults auto-open to enabled and persists opt-out", () => {
    const storage = makeStorage();
    expect(getDesktopAutoOpenPreference(storage)).toBe(true);
    setDesktopAutoOpenPreference(false, storage);
    expect(getDesktopAutoOpenPreference(storage)).toBe(false);
    setDesktopAutoOpenPreference(true, storage);
    expect(getDesktopAutoOpenPreference(storage)).toBe(true);
  });

  it("tracks 30-day browser confirmation scoped to OS and enriches version only when already confirmed", () => {
    const storage = makeStorage();
    const t0 = 1_700_000_000_000;

    // Never fabricates confirmation from server version alone.
    syncConfirmedDesktopVersion("macos", "0.18.0", t0, storage);
    expect(getConfirmedDesktop("macos", t0, storage)).toBeNull();

    confirmDesktopInstallation({ os: "macos", kind: "issue", source: "open_click" }, t0, storage);
    const confirmed = getConfirmedDesktop("macos", t0 + 1000, storage);
    expect(confirmed).not.toBeNull();
    expect(getConfirmedDesktop("windows", t0 + 1000, storage)).toBeNull();
    expect(confirmedDesktopSupportsKind(confirmed!, "issue")).toBe(true);
    expect(confirmedDesktopSupportsKind(confirmed!, "project")).toBe(false);

    // Enrich with server version when confirmed.
    syncConfirmedDesktopVersion("macos", "0.17.4", t0 + 2000, storage);
    const withOldVersion = getConfirmedDesktop("macos", t0 + 2000, storage)!;
    expect(confirmedDesktopSupportsKind(withOldVersion, "chat")).toBe(true);
    expect(confirmedDesktopSupportsKind(withOldVersion, "project")).toBe(false);

    syncConfirmedDesktopVersion("macos", "0.18.0", t0 + 3000, storage);
    const withNewVersion = getConfirmedDesktop("macos", t0 + 3000, storage)!;
    expect(confirmedDesktopSupportsKind(withNewVersion, "project")).toBe(true);
    expect(confirmedDesktopSupportsKind(withNewVersion, "doc")).toBe(true);

    // Renewing on day 29 (even with the same version) extends the 30-day TTL
    // so day 31 stays confirmed while Desktop remains in active use.
    const day = 24 * 60 * 60 * 1000;
    const day29 = t0 + 29 * day;
    syncConfirmedDesktopVersion("macos", "0.18.0", day29, storage);
    const renewed = getConfirmedDesktop("macos", t0 + 31 * day, storage);
    expect(renewed).not.toBeNull();
    expect(renewed?.confirmedAt).toBe(day29);

    // Expires 30 days after the last renewal.
    expect(
      getConfirmedDesktop("macos", day29 + DESKTOP_CONFIRMATION_TTL_MS + 1, storage),
    ).toBeNull();
  });
});

describe("canonical pathname rewrite tracking", () => {
  it("matches case-only issue rewrites and recorded UUID-to-identifier rewrites", () => {
    resetCanonicalPathRewritesForTests();
    const uuidPath = "/acme/issues/cb240efb-154c-42a8-ae92-42b02676feca";

    // Case-only identifier normalization is recognized directly.
    expect(
      isSameDesktopHandoffPathname("/acme/issues/mul-123", "/acme/issues/MUL-123"),
    ).toBe(true);
    expect(
      isSameDesktopHandoffPathname("/acme/issues/MUL-123", "/acme/issues/MUL-456"),
    ).toBe(false);

    // UUID → identifier requires an explicit canonical rewrite record.
    expect(isSameDesktopHandoffPathname(uuidPath, "/acme/issues/MUL-123")).toBe(
      false,
    );
    recordCanonicalPathRewrite(uuidPath, "/acme/issues/MUL-123");
    expect(isSameDesktopHandoffPathname(uuidPath, "/acme/issues/MUL-123")).toBe(
      true,
    );
    expect(isSameDesktopHandoffPathname(uuidPath, "/acme/issues/mul-123")).toBe(
      true,
    );
    expect(isSameDesktopHandoffPathname(uuidPath, "/acme/issues/MUL-456")).toBe(
      false,
    );
    expect(isSameDesktopHandoffPathname(uuidPath, "/acme/issues")).toBe(false);
    resetCanonicalPathRewritesForTests();
  });
});

describe("browser silent-fail classification", () => {
  it("allows unconfirmed silent auto-open only on standalone Chromium desktop browsers", () => {
    const chrome =
      "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36";
    const edge =
      "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0";
    const safari =
      "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Safari/605.1.15";
    const firefox =
      "Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:133.0) Gecko/20100101 Firefox/133.0";
    const feishu =
      "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36 Lark/7.10.0";

    expect(canSilentlyAttemptUnconfirmedAutoOpen(chrome)).toBe(true);
    expect(canSilentlyAttemptUnconfirmedAutoOpen(edge)).toBe(true);
    expect(canSilentlyAttemptUnconfirmedAutoOpen(safari)).toBe(false);
    expect(canSilentlyAttemptUnconfirmedAutoOpen(firefox)).toBe(false);
    expect(canSilentlyAttemptUnconfirmedAutoOpen(feishu)).toBe(false);
    expect(isFirefoxBrowser(firefox)).toBe(true);
    expect(isFirefoxBrowser(chrome)).toBe(false);
  });
});
