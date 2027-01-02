// @vitest-environment node
import { describe, expect, it } from "vitest";
import { HERO_CARD_IDS } from "../site/demo/hero-demo";
import { createLandingDict } from "./dictionary";

describe("createLandingDict", () => {
  it("reuses the English copy for locales without their own dictionary", () => {
    expect(createLandingDict("fr")).toEqual(createLandingDict("en"));
  });

  it("serves translated copy for locales with a dictionary", () => {
    const en = createLandingDict("en");
    for (const locale of ["zh-Hans", "ja", "ko", "pt-BR"] as const) {
      expect(createLandingDict(locale).faq.headline).not.toBe(en.faq.headline);
    }
  });

  it("translates the home page and site chrome instead of inheriting English", () => {
    const en = createLandingDict("en");
    for (const locale of ["zh-Hans", "ja", "ko", "pt-BR"] as const) {
      const t = createLandingDict(locale);
      expect(t.home.hero.headline).not.toBe(en.home.hero.headline);
      expect(t.home.hero.lead).not.toBe(en.home.hero.lead);
      expect(t.site.footer.tagline).not.toBe(en.site.footer.tagline);
      expect(t.home.features.items.skills.body).not.toBe(en.home.features.items.skills.body);
      expect(t.home.logoWall.title).not.toBe(en.home.logoWall.title);
      expect(t.site.nav.resources).not.toBe(en.site.nav.resources);
      expect(t.site.cta.title).not.toBe(en.site.cta.title);
    }
  });

  it("gives every locale the same mockup copy as English, with a title for every hero card", () => {
    const en = createLandingDict("en");
    for (const locale of ["en", "zh-Hans", "ja", "ko", "pt-BR"] as const) {
      const t = createLandingDict(locale);
      expect(shape(t.demo)).toEqual(shape(en.demo));
      for (const key of ["ship", "triage", "checks"] as const) {
        expect(Object.keys(t.demo.hero[key].cards).sort()).toEqual([...new Set(HERO_CARD_IDS[key])].sort());
      }
      if (locale !== "en") {
        expect(t.demo.hero.ship.focus.title).not.toBe(en.demo.hero.ship.focus.title);
        expect(t.demo.app.leaveComment).not.toBe(en.demo.app.leaveComment);
      }
    }
  });

  it("translates the pricing page with the same plans and comparison as English", () => {
    const en = createLandingDict("en");
    const marks = (t: ReturnType<typeof createLandingDict>) =>
      t.pricing.compare.groups.map((group) => group.rows.map((row) => row.cells.map((cell) => typeof cell === "boolean" ? cell : "value")));
    for (const locale of ["zh-Hans", "ja", "ko", "pt-BR"] as const) {
      const t = createLandingDict(locale);
      expect(shape(t.pricing)).toEqual(shape(en.pricing));
      expect(marks(t)).toEqual(marks(en));
      expect(t.pricing.title).not.toBe(en.pricing.title);
      expect(t.pricing.enterprise.title).not.toBe(en.pricing.enterprise.title);
      expect(t.pricing.plans.scale.audience).not.toBe(en.pricing.plans.scale.audience);
      expect(t.pricing.plans.business.features[0]!.label).not.toBe(en.pricing.plans.business.features[0]!.label);
    }
  });

  it("translates every page's title and share card", () => {
    const en = createLandingDict("en");
    for (const locale of ["zh-Hans", "ja", "ko", "pt-BR"] as const) {
      const meta = createLandingDict(locale).meta;
      for (const [page, copy] of Object.entries(meta)) {
        const english = en.meta[page as keyof typeof meta];
        expect(copy.description).not.toBe(english.description);
        expect(copy.ogDescription).not.toBe(english.ogDescription);
      }
    }
  });
});

/** Every key path and array length, without the strings. */
function shape(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(shape);
  if (value && typeof value === "object") {
    return Object.fromEntries(Object.entries(value).map(([key, item]) => [key, shape(item)]));
  }
  return typeof value;
}
