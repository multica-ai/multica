/**
 * Writes the documents the mock API serves (MUL-10675 benchmarks and
 * interop test). Each starts with a saved Yjs state, as a document that
 * was edited live before, so both servers load it from that state.
 *
 * Usage: node --import tsx bench/make-fixtures.ts <out.json> [normalDocs]
 */
import "../src/dom";
import { writeFileSync } from "node:fs";
import { randomUUID } from "node:crypto";
import * as Y from "yjs";
import { createDocumentCodec } from "@multica/views/editor/schema/codec";
import { fixtures, inlineHtml64k } from "./fixtures";

const codec = createDocumentCodec();
const out = process.argv[2] ?? "fixtures.json";
const normal = Number(process.argv[3] ?? 20);

const uuid = (n: number, prefix = "0193a1b2-c3d4-7e5f-8a9b-") => `${prefix}${n.toString(16).padStart(12, "0")}`;

function entry(name: string, markdown: string, workspace = "ws-bench") {
  const ydoc = codec.createYDoc(markdown);
  ydoc.getMap("meta").set("epoch", randomUUID());
  return {
    name,
    workspace_id: workspace,
    title: name.startsWith("doc:") ? "Bench" : "",
    content: codec.ydocToMarkdown(ydoc),
    revision: 1,
    ystate: Buffer.from(Y.encodeStateAsUpdate(ydoc)).toString("base64"),
    ystate_revision: 1,
  };
}

const docs = [];
for (let i = 1; i <= normal; i++) docs.push(entry(`doc:${uuid(i)}`, fixtures.normal));
docs.push(entry(`doc:${uuid(0xbeef)}`, inlineHtml64k)); // heavy doc: an imported raw-HTML page, saved live once
docs.push(entry(`doc:${uuid(0x64)}`, fixtures.md64k)); // long Markdown doc
docs.push(entry(`issue:${uuid(0x1551e)}`, fixtures.small));
// A doc whose stored content is raw HTML and has no saved state yet: its
// first load builds it from Markdown.
docs.push({ ...entry(`doc:${uuid(0x4e11)}`, "placeholder"), content: inlineHtml64k, ystate: null, ystate_revision: null });
for (const d of docs) if ([...d.content].length > 65_536) throw new Error(`${d.name} is over the content cap`);
writeFileSync(out, JSON.stringify({ docs, heavyWriteContent: inlineHtml64k }));
console.error(`wrote ${docs.length} documents to ${out}`);
