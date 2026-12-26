// @vitest-environment node
import { describe, expect, it } from "vitest";
import { parseInlineLinks } from "./components/inline-links";
import type { DocumentBlocks, DocumentSection } from "./i18n";
import { TERMS } from "./terms-content";

function flatten(sections: DocumentSection[]): DocumentSection[] {
  return sections.flatMap((section) => [section, ...flatten(section.subsections ?? [])]);
}

const sections = flatten(TERMS.sections);
const texts = (blocks: DocumentBlocks) => [
  ...(blocks.paragraphs ?? []),
  ...(blocks.bullets ?? []),
  ...(blocks.closing ?? []),
];
const allText = [TERMS.title, TERMS.meta, ...texts(TERMS.intro), ...sections.flatMap((s) => [s.heading, ...texts(s)])];

describe("terms of service content", () => {
  it("has no unresolved drafting placeholders or leftover Markdown", () => {
    for (const text of allText) {
      expect(text).not.toMatch(/\[link\]|\[DATE\]|\[Note|TODO|TBD/i);
      expect(text).not.toContain("**");
    }
  });

  it("gives every section a heading and some content", () => {
    for (const section of sections) {
      expect(section.heading.trim()).not.toBe("");
      expect(texts(section).length + (section.subsections?.length ?? 0), section.heading).toBeGreaterThan(0);
    }
  });

  it("keeps clause headings unique among their siblings", () => {
    for (const group of [TERMS.sections, ...sections.map((s) => s.subsections ?? [])]) {
      const headings = group.map((s) => s.heading);
      expect(new Set(headings).size).toBe(headings.length);
    }
  });

  it("links only to absolute or mailto targets", () => {
    for (const text of allText) {
      for (const segment of parseInlineLinks(text)) {
        if (segment.type === "link") expect(segment.href).toMatch(/^(https:\/\/|mailto:)/);
      }
    }
  });
});
