/**
 * A corpus of real Markdown from this repository (docs site pages, the
 * root READMEs and guides) plus the synthetic fixtures, each run through
 * the editor codec (MUL-10675). For every document it records the raw
 * Markdown, the codec's canonical form (what a live save stores) and the
 * Yjs state (what the live document is).
 *
 * Usage: node --import tsx bench/corpus.ts <out.json>
 */
import "../src/dom";
import { readFileSync, readdirSync, statSync, writeFileSync } from "node:fs";
import { join, relative } from "node:path";
import * as Y from "yjs";
import { createDocumentCodec } from "@multica/views/editor/schema/codec";
import { fixtures, inlineHtml64k, worstCases } from "./fixtures";

const root = new URL("../../..", import.meta.url).pathname;
const codec = createDocumentCodec();

function files(dir: string): string[] {
  return readdirSync(dir).flatMap((f) => {
    const p = join(dir, f);
    return statSync(p).isDirectory() ? files(p) : p.endsWith(".mdx") || p.endsWith(".md") ? [p] : [];
  });
}

const sources: [string, string][] = [
  ...files(join(root, "apps/docs/content")).map((p) => [relative(root, p), readFileSync(p, "utf8")] as [string, string]),
  ...readdirSync(root)
    .filter((f) => f.endsWith(".md"))
    .map((f) => [f, readFileSync(join(root, f), "utf8")] as [string, string]),
  ...Object.entries({ ...fixtures, ...worstCases, inline_html64k: inlineHtml64k }).map(([k, v]) => [`fixture:${k}`, v] as [string, string]),
];

const docs = [];
for (const [name, text] of sources) {
  // Frontmatter is not editor content; cap at the content limit.
  const raw = [...text.replace(/^---\n[\s\S]*?\n---\n/, "")].slice(0, 65_536).join("");
  const ydoc = codec.createYDoc(raw);
  const canonical = codec.ydocToMarkdown(ydoc);
  // A canonical form is a fixed point: parsing it again gives it back.
  const again = codec.ydocToMarkdown(codec.createYDoc(canonical));
  docs.push({ name, raw, canonical, stable: again === canonical, ystate: Buffer.from(Y.encodeStateAsUpdate(ydoc)).toString("base64") });
}
writeFileSync(process.argv[2] ?? "corpus.json", JSON.stringify({ docs }));
const changed = docs.filter((d) => d.canonical !== d.raw.trim()).length;
console.log(`${docs.length} documents; round trip changes ${changed} (${((100 * changed) / docs.length).toFixed(0)}%); canonical form unstable in ${docs.filter((d) => !d.stable).length}`);
