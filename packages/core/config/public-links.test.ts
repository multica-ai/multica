// @vitest-environment node
import { describe, expect, it } from "vitest";
import { AppConfigSchema } from "../api/schemas";
import {
  DEFAULT_PUBLIC_LINKS,
  OFFICIAL_DOCS_URL,
  publicLinksFromConfig,
  resolveDocsBaseUrl,
} from "./public-links";

describe("publicLinksFromConfig", () => {
  it("keeps the official defaults when the server sends nothing", () => {
    expect(publicLinksFromConfig(AppConfigSchema.parse({}))).toEqual(DEFAULT_PUBLIC_LINKS);
  });

  it("reads every configured field", () => {
    const links = publicLinksFromConfig(
      AppConfigSchema.parse({
        docs_url: "https://docs.example.com/docs/",
        support_email: "help@example.com",
        feedback_url: "https://tracker.example.com/new",
        feedback_disabled: true,
        official_links_hidden: true,
        github_stars_disabled: true,
      }),
    );
    expect(links).toEqual({
      docsUrl: "https://docs.example.com/docs",
      supportEmail: "help@example.com",
      feedbackUrl: "https://tracker.example.com/new",
      feedbackDisabled: true,
      officialLinksHidden: true,
      githubStarsDisabled: true,
    });
  });

  it("accepts a same-origin docs path", () => {
    expect(publicLinksFromConfig({ docs_url: "/docs" }).docsUrl).toBe("/docs");
  });

  it.each([
    "javascript:alert(1)",
    "//evil.example.com/docs",
    "/docs/../admin",
    "/docs?x=1",
    "https://user:pass@docs.example.com",
    "docs",
    "https://docs.example.com/a\tb",
    "https://docs.example.com/a\nb",
    "/docs\u0000",
    "/do cs",
  ])("drops the unsafe docs root %j", (docs_url) => {
    expect(publicLinksFromConfig({ docs_url }).docsUrl).toBe("");
  });

  it("drops malformed support email and feedback URLs", () => {
    const links = publicLinksFromConfig({
      support_email: "not-an-email",
      feedback_url: "javascript:alert(1)",
    });
    expect(links.supportEmail).toBe("");
    expect(links.feedbackUrl).toBe("");
  });

  it("rejects URLs carrying whitespace or control characters instead of normalizing them", () => {
    expect(publicLinksFromConfig({ feedback_url: "https://tracker.example.com/\nnew" }).feedbackUrl).toBe("");
    expect(publicLinksFromConfig({ feedback_url: "https://tracker.example.com/a b" }).feedbackUrl).toBe("");
  });

  it("ignores non-boolean switches", () => {
    const parsed = AppConfigSchema.parse({ official_links_hidden: "true", github_stars_disabled: 1 });
    const links = publicLinksFromConfig(parsed);
    expect(links.officialLinksHidden).toBe(false);
    expect(links.githubStarsDisabled).toBe(false);
  });
});

describe("resolveDocsBaseUrl", () => {
  it("uses the official docs when nothing is configured", () => {
    expect(resolveDocsBaseUrl("", "https://app.example.com")).toBe(OFFICIAL_DOCS_URL);
  });

  it("keeps an absolute configured root", () => {
    expect(resolveDocsBaseUrl("https://docs.example.com/docs", null)).toBe(
      "https://docs.example.com/docs",
    );
  });

  it("resolves a same-origin path against the app origin", () => {
    expect(resolveDocsBaseUrl("/docs", "https://app.example.com/")).toBe(
      "https://app.example.com/docs",
    );
  });

  it.each([null, "file://", "app://local"])(
    "falls back to the official docs without an http(s) origin (%s)",
    (origin) => {
      expect(resolveDocsBaseUrl("/docs", origin)).toBe(OFFICIAL_DOCS_URL);
    },
  );
});
