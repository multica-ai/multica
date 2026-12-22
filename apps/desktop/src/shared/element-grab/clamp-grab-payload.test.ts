// @vitest-environment node
import { describe, expect, it } from "vitest";
import { GRAB_BUDGET } from "./grab-types";
import { clampGrabPayload, sanitizeGrabUrl } from "./clamp-grab-payload";

function payload(overrides: Record<string, unknown> = {}): unknown {
  return {
    page: {
      sanitizedUrl: "https://app.example.com/path?access_token=secret#frag",
      title: "Example",
      viewportWidth: 1280,
      viewportHeight: 800,
      scrollX: 0,
      scrollY: 40,
      devicePixelRatio: 2,
      capturedAt: "2026-01-01T00:00:00.000Z",
    },
    target: {
      tagName: "BUTTON",
      selector: "main > button",
      textSnippet: "Save",
      htmlSnippet: "<button>Save</button>",
      attributes: {
        id: "save",
        class: "primary",
        onclick: "steal()",
        href: "https://example.com/next?token=abc",
        "data-secret": "should-drop",
        "aria-label": "Save changes",
      },
      accessibility: { role: "button", accessibleName: "Save", ariaLabel: "Save changes" },
      rectViewport: { x: 10, y: 20, width: 100, height: 30 },
      rectPage: { x: 10, y: 60, width: 100, height: 30 },
      computedStyles: { display: "inline-flex", color: "rgb(0, 0, 0)" },
      reactComponents: "<App> <Toolbar> <SaveButton>",
      sourceFile: "src/toolbar.tsx:42:5",
    },
    nearbyText: ["Cancel", "Discard"],
    ancestorPath: ["html", "body", "main", "button"],
    ...overrides,
  };
}

describe("sanitizeGrabUrl", () => {
  it("strips query strings and fragments", () => {
    expect(sanitizeGrabUrl("https://host/path?token=abc&x=1#section")).toBe(
      "https://host/path",
    );
  });

  it("rejects non-web protocols", () => {
    expect(sanitizeGrabUrl("javascript:alert(1)")).toBe("");
    expect(sanitizeGrabUrl("data:text/html,hi")).toBe("");
  });

  it("keeps about:blank and drops other about urls", () => {
    expect(sanitizeGrabUrl("about:blank")).toBe("about:blank");
    expect(sanitizeGrabUrl("about:srcdoc")).toBe("");
  });
});

describe("clampGrabPayload", () => {
  it("returns null for non-payload input", () => {
    expect(clampGrabPayload(null)).toBeNull();
    expect(clampGrabPayload("nope")).toBeNull();
    expect(clampGrabPayload({ page: {} })).toBeNull();
  });

  it("keeps the safe subset and redacts the rest", () => {
    const clamped = clampGrabPayload(payload());
    expect(clamped).not.toBeNull();
    expect(clamped?.page.sanitizedUrl).toBe("https://app.example.com/path");
    expect(clamped?.target.tagName).toBe("button");
    expect(clamped?.target.attributes).toEqual({
      id: "save",
      class: "primary",
      href: "https://example.com/next",
      "aria-label": "Save changes",
    });
    expect(clamped?.target.reactComponents).toBe("<App> <Toolbar> <SaveButton>");
    expect(clamped?.target.sourceFile).toBe("src/toolbar.tsx:42:5");
    expect(clamped?.target.computedStyles.display).toBe("inline-flex");
    expect(clamped?.target.computedStyles.fontSize).toBe("");
  });

  it("redacts secret-shaped attribute values", () => {
    const clamped = clampGrabPayload(
      payload({
        target: {
          ...(payload() as { target: Record<string, unknown> }).target,
          attributes: { title: "your api_key is here" },
        },
      }),
    );
    expect(clamped?.target.attributes.title).toBe("[redacted]");
  });

  it("nulls react metadata that carries a secret", () => {
    const clamped = clampGrabPayload(
      payload({
        target: {
          ...(payload() as { target: Record<string, unknown> }).target,
          sourceFile: "src/auth?access_token=abc:1",
        },
      }),
    );
    expect(clamped?.target.sourceFile).toBe("[redacted]");
  });

  it("truncates oversized snippets at the budget", () => {
    const clamped = clampGrabPayload(
      payload({
        target: {
          ...(payload() as { target: Record<string, unknown> }).target,
          htmlSnippet: "x".repeat(GRAB_BUDGET.htmlSnippetMaxLength + 50),
        },
      }),
    );
    expect(clamped?.target.htmlSnippet.endsWith("(truncated)")).toBe(true);
    expect(clamped?.target.htmlSnippet.length).toBeLessThan(
      GRAB_BUDGET.htmlSnippetMaxLength + 20,
    );
  });

  it("caps nearby text and ancestor entries", () => {
    const clamped = clampGrabPayload(
      payload({
        nearbyText: Array.from({ length: 30 }, (_, i) => `item ${i}`),
        ancestorPath: Array.from({ length: 30 }, (_, i) => `div${i}`),
      }),
    );
    expect(clamped?.nearbyText).toHaveLength(GRAB_BUDGET.nearbyTextMaxEntries);
    expect(clamped?.ancestorPath).toHaveLength(GRAB_BUDGET.ancestorPathMaxEntries);
  });

  it("survives a payload with missing nested objects", () => {
    const clamped = clampGrabPayload({
      page: {},
      target: { tagName: "div" },
    });
    expect(clamped?.target.selector).toBe("");
    expect(clamped?.target.accessibility.role).toBeNull();
    expect(clamped?.target.reactComponents).toBeNull();
    expect(clamped?.target.rectViewport).toEqual({ x: 0, y: 0, width: 0, height: 0 });
  });
});
