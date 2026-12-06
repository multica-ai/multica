/**
 * Per-step cost of what the Node collab service does on its event loop
 * (MUL-10675). Usage: node --import tsx bench/segments.ts [iterations]
 * Prints one JSON object per fixture with the median and p95 in ms.
 */
import "../src/dom";
import * as Y from "yjs";
import { createDocumentCodec } from "@multica/views/editor/schema/codec";
import { mergeDocuments, keepLiveBlocks } from "../src/merge";
import { applyTextEdits } from "../src/edits";
import { fixtures as base, inlineHtml64k } from "./fixtures";

const fixtures = { ...base, html64k_inline: inlineHtml64k };
type FixtureName = keyof typeof fixtures;

const codec = createDocumentCodec();
const iterations = Number(process.argv[2] ?? 15);

function time(fn: () => unknown, n = iterations): { p50: number; p95: number; max: number } {
  fn(); // warm
  const xs: number[] = [];
  for (let i = 0; i < n; i++) {
    const t = performance.now();
    fn();
    xs.push(performance.now() - t);
  }
  xs.sort((a, b) => a - b);
  const q = (p: number) => +xs[Math.min(xs.length - 1, Math.floor(p * xs.length))]!.toFixed(2);
  return { p50: q(0.5), p95: q(0.95), max: +xs.at(-1)!.toFixed(2) };
}

const codePoints = (s: string) => [...s].length;
const only = process.argv[3]?.split(",");
for (const name of Object.keys(fixtures) as FixtureName[]) {
  if (only && !only.includes(name)) continue;
  const md = fixtures[name];
  const ydoc = codec.createYDoc(md);
  const state = Y.encodeStateAsUpdate(ydoc);
  const json = codec.ydocToJSON(ydoc);
  const canonical = codec.serialize(json);
  // An agent's typical find-and-replace: one sentence in the middle.
  const mid = canonical.indexOf("\n\n", canonical.length / 2) + 2;
  const quote = canonical.slice(mid, canonical.indexOf("\n", mid + 1));
  const edited = canonical.replace(quote, quote + " (edited)");
  const result: Record<string, unknown> = {
    fixture: name,
    chars: codePoints(md),
    state_bytes: state.byteLength,
    blocks: json.content?.length ?? 0,
    round_trip_identical: canonical === md.trim(),
    // Pure Yjs work, which a Go server would do natively.
    yjs_apply_state: time(() => Y.applyUpdate(new Y.Doc(), state)),
    yjs_encode_state: time(() => Y.encodeStateAsUpdate(ydoc)),
    persist_body: time(() => JSON.stringify({ content: canonical, ystate: Buffer.from(Y.encodeStateAsUpdate(ydoc)).toString("base64") })),
    // Codec work (Tiptap/ProseMirror + marked + happy-dom).
    md_parse: time(() => codec.parse(md)),
    create_ydoc: time(() => codec.createYDoc(md)),
    ydoc_to_markdown: time(() => codec.ydocToMarkdown(ydoc)),
    // What one API/agent write costs on the event loop, end to end.
    edit_path: time(() => {
      const doc = new Y.Doc();
      Y.applyUpdate(doc, state);
      const current = codec.ydocToMarkdown(doc);
      const r = applyTextEdits(current, [{ old_text: quote, new_text: quote + " (edited)" }]);
      if (!r.ok) throw new Error("edit failed");
      const next = codec.parse(r.text);
      codec.serialize(next);
      codec.applyJSON(doc, keepLiveBlocks(codec, codec.ydocToJSON(doc), next));
    }),
    write_merge_path: time(() => {
      const base = codec.parse(canonical);
      const current = codec.ydocToJSON(ydoc);
      const incoming = codec.parse(edited);
      mergeDocuments(codec, base, current, incoming);
    }, Math.max(3, Math.floor(iterations / 3))),
  };
  console.log(JSON.stringify(result));
}
