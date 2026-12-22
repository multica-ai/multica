// Re-validate payloads arriving from the guest page. The guest script is
// helpful but untrusted: a hostile page can post anything through the same
// channel, so every bound, allow-list, and redaction is applied again here
// before a payload reaches the renderer or an issue.

import {
  GRAB_BUDGET,
  GRAB_SAFE_ATTRIBUTE_NAMES,
  GRAB_SECRET_PATTERNS,
  type GrabComputedStyles,
  type GrabPayload,
  type GrabRect,
} from "./grab-types";

const SAFE_URL_PROTOCOLS = new Set(["http:", "https:", "file:"]);

const STYLE_KEYS: readonly (keyof GrabComputedStyles)[] = [
  "display",
  "position",
  "width",
  "height",
  "margin",
  "padding",
  "color",
  "backgroundColor",
  "border",
  "borderRadius",
  "fontFamily",
  "fontSize",
  "fontWeight",
  "lineHeight",
  "textAlign",
  "zIndex",
];

function clampStr(value: unknown, max: number): string {
  const str = typeof value === "string" ? value : "";
  return str.length <= max ? str : `${str.slice(0, max)} (truncated)`;
}

function safeNum(value: unknown, fallback = 0): number {
  return typeof value === "number" && Number.isFinite(value) ? value : fallback;
}

function containsSecret(value: string): boolean {
  const lower = value.toLowerCase();
  return GRAB_SECRET_PATTERNS.some((pattern) => lower.includes(pattern));
}

/** Drop query strings and fragments, and reject anything but web/file URLs. */
export function sanitizeGrabUrl(raw: unknown): string {
  const str = typeof raw === "string" ? raw.trim() : "";
  if (!str) return "";
  try {
    const url = new URL(str);
    if (url.protocol === "about:") {
      return url.href === "about:blank" ? "about:blank" : "";
    }
    if (!SAFE_URL_PROTOCOLS.has(url.protocol)) return "";
    url.search = "";
    url.hash = "";
    return url.toString();
  } catch {
    return "";
  }
}

function safeRect(value: unknown): GrabRect {
  if (!value || typeof value !== "object") {
    return { x: 0, y: 0, width: 0, height: 0 };
  }
  const rect = value as Record<string, unknown>;
  return {
    x: safeNum(rect.x),
    y: safeNum(rect.y),
    width: Math.max(0, safeNum(rect.width)),
    height: Math.max(0, safeNum(rect.height)),
  };
}

function safeAttributes(value: unknown): Record<string, string> {
  if (!value || typeof value !== "object") return {};
  const filtered: Record<string, string> = {};
  for (const [key, raw] of Object.entries(value as Record<string, unknown>)) {
    const name = key.toLowerCase();
    const isAria = name.startsWith("aria-");
    if (!isAria && !GRAB_SAFE_ATTRIBUTE_NAMES.has(name)) continue;
    const str = clampStr(raw, GRAB_BUDGET.attributeValueMaxLength);
    if ((name === "href" || name === "src" || name === "action") && str) {
      // A URL is sanitized structurally — query and fragment gone — so a token
      // that lived there leaves with them. What remains is a plain address.
      filtered[name] = sanitizeGrabUrl(str);
    } else if (containsSecret(str)) {
      filtered[name] = "[redacted]";
    } else {
      filtered[name] = str;
    }
  }
  return filtered;
}

function safeNullable(value: unknown, max: number): string | null {
  const str = clampStr(value, max);
  if (!str) return null;
  return containsSecret(str) ? "[redacted]" : str;
}

function clampArray(value: unknown, maxEntries: number, maxEntry: number): string[] {
  const items = Array.isArray(value) ? value : [];
  return items.slice(0, maxEntries).map((item) => clampStr(item, maxEntry)).filter(Boolean);
}

/**
 * Validate an untrusted guest payload. Returns null when the shape is not a
 * grab at all; a merely oversized or dirty payload comes back clamped.
 */
export function clampGrabPayload(raw: unknown): GrabPayload | null {
  if (!raw || typeof raw !== "object") return null;
  const obj = raw as Record<string, unknown>;
  if (!obj.page || typeof obj.page !== "object") return null;
  if (!obj.target || typeof obj.target !== "object") return null;

  const page = obj.page as Record<string, unknown>;
  const target = obj.target as Record<string, unknown>;
  const accessibility = (target.accessibility ?? {}) as Record<string, unknown>;
  const computed = (target.computedStyles ?? {}) as Record<string, unknown>;

  const styles = {} as Record<keyof GrabComputedStyles, string>;
  for (const key of STYLE_KEYS) styles[key] = clampStr(computed[key], 200);

  return {
    page: {
      sanitizedUrl: sanitizeGrabUrl(page.sanitizedUrl),
      title: clampStr(page.title, GRAB_BUDGET.titleMaxLength),
      viewportWidth: safeNum(page.viewportWidth),
      viewportHeight: safeNum(page.viewportHeight),
      scrollX: safeNum(page.scrollX),
      scrollY: safeNum(page.scrollY),
      devicePixelRatio: safeNum(page.devicePixelRatio, 1),
      capturedAt: clampStr(page.capturedAt, GRAB_BUDGET.capturedAtMaxLength),
    },
    target: {
      tagName: clampStr(target.tagName, 50).toLowerCase(),
      selector: clampStr(target.selector, GRAB_BUDGET.selectorMaxLength),
      textSnippet: clampStr(target.textSnippet, GRAB_BUDGET.textSnippetMaxLength),
      htmlSnippet: clampStr(target.htmlSnippet, GRAB_BUDGET.htmlSnippetMaxLength),
      attributes: safeAttributes(target.attributes),
      accessibility: {
        role: safeNullable(accessibility.role, 100),
        accessibleName: safeNullable(accessibility.accessibleName, 300),
        ariaLabel: safeNullable(accessibility.ariaLabel, 300),
        ariaLabelledBy: safeNullable(accessibility.ariaLabelledBy, 300),
      },
      rectViewport: safeRect(target.rectViewport),
      rectPage: safeRect(target.rectPage),
      computedStyles: styles,
      reactComponents: safeNullable(target.reactComponents, GRAB_BUDGET.reactComponentsMaxLength),
      sourceFile: safeNullable(target.sourceFile, GRAB_BUDGET.sourceFileMaxLength),
    },
    nearbyText: clampArray(
      obj.nearbyText,
      GRAB_BUDGET.nearbyTextMaxEntries,
      GRAB_BUDGET.nearbyTextEntryMaxLength,
    ),
    ancestorPath: clampArray(
      obj.ancestorPath,
      GRAB_BUDGET.ancestorPathMaxEntries,
      GRAB_BUDGET.ancestorEntryMaxLength,
    ),
  };
}
