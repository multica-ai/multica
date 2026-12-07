// @vitest-environment node
import { describe, expect, it } from "vitest";
import { parseInlineLinks } from "./inline-links";
import { createLandingDict } from "../i18n/dictionary";

describe("parseInlineLinks", () => {
  it("returns plain text untouched", () => {
    expect(parseInlineLinks("No links here.")).toEqual([
      { type: "text", text: "No links here." },
    ]);
  });

  it("splits links at any position in the sentence", () => {
    expect(
      parseInlineLinks("See [Privacy](/privacy) or [Discord](https://x.y)."),
    ).toEqual([
      { type: "text", text: "See " },
      { type: "link", label: "Privacy", href: "/privacy" },
      { type: "text", text: " or " },
      { type: "link", label: "Discord", href: "https://x.y" },
      { type: "text", text: "." },
    ]);
    expect(parseInlineLinks("[隐私政策](/privacy)里写清楚了。")).toEqual([
      { type: "link", label: "隐私政策", href: "/privacy" },
      { type: "text", text: "里写清楚了。" },
    ]);
  });
});

describe("trust pages copy", () => {
  const dicts = (["en", "zh-Hans", "ja", "ko"] as const).map((locale) =>
    createLandingDict(locale),
  );

  it("links the privacy consent to the privacy policy in every locale", () => {
    for (const t of dicts) {
      expect(t.contactSales.consent.privacyLinkHref).toBe("/privacy");
    }
  });

  it("keeps the placeholder legal entity out of every locale", () => {
    for (const t of dicts) {
      expect(JSON.stringify(t)).not.toContain("Multica, Inc");
    }
  });

  it("keeps every locale's FAQ in step", () => {
    const [en, ...others] = dicts;
    for (const t of others) {
      expect(t.faq.items).toHaveLength(en!.faq.items.length);
    }
  });

  it("translates the privacy page in every locale", () => {
    const [en, ...others] = dicts;
    for (const t of others) {
      expect(t.privacy.title).not.toBe(en!.privacy.title);
      expect(t.privacy.sections).toHaveLength(en!.privacy.sections.length);
    }
  });
});
