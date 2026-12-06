/**
 * Compares how yjs and ygo read the editor's documents (MUL-10675): the
 * same walk of the Yjs tree (element names, attributes with their types,
 * text deltas with marks) in both, document by document.
 *
 * Usage: node --import tsx bench/ytree.ts <fixtures.json> <go tree output.json>
 */
import { readFileSync } from "node:fs";
import * as Y from "yjs";
import { isDeepStrictEqual } from "node:util";

type Node = { name?: string; attrs?: Record<string, unknown>; children?: Node[]; delta?: { insert: unknown; attributes?: Record<string, unknown> }[] };

function walk(child: Y.XmlElement | Y.XmlText): Node {
  if (child instanceof Y.XmlElement) {
    const attrs = child.getAttributes() as Record<string, unknown>;
    const n: Node = { name: child.nodeName };
    if (Object.keys(attrs).length) n.attrs = attrs;
    const children = child.toArray().map((c) => walk(c as Y.XmlElement | Y.XmlText));
    if (children.length) n.children = children;
    return n;
  }
  const delta = (child.toDelta() as { insert: unknown; attributes?: Record<string, unknown> }[]).map((d) => (d.attributes ? { insert: d.insert, attributes: d.attributes } : { insert: d.insert }));
  return delta.length ? { delta } : {};
}

const [fixturesPath, goPath] = process.argv.slice(2) as [string, string];
const { docs } = JSON.parse(readFileSync(fixturesPath, "utf8")) as { docs: { name: string; ystate: string | null }[] };
const goTrees = JSON.parse(readFileSync(goPath, "utf8")) as Record<string, Node[]>;
let equal = 0;
let total = 0;
const issues = new Map<string, number>();
function diff(a: unknown, b: unknown, path: string): string | null {
  if (isDeepStrictEqual(a, b)) return null;
  if (a && b && typeof a === "object" && typeof b === "object") {
    for (const k of new Set([...Object.keys(a), ...Object.keys(b)])) {
      const d = diff((a as Record<string, unknown>)[k], (b as Record<string, unknown>)[k], `${path}.${k}`);
      if (d) return d;
    }
  }
  return `${path}: yjs ${JSON.stringify(a)} vs ygo ${JSON.stringify(b)}`;
}
for (const d of docs) {
  if (!d.ystate) continue;
  total++;
  const doc = new Y.Doc();
  Y.applyUpdate(doc, Buffer.from(d.ystate, "base64"));
  const js = doc.getXmlFragment("default").toArray().map((c) => walk(c as Y.XmlElement | Y.XmlText));
  // Go omits empty maps and slices the same way; normalize JSON round trip.
  const a = JSON.parse(JSON.stringify(js));
  const b = JSON.parse(JSON.stringify(goTrees[d.name] ?? null));
  const first = diff(a, b, d.name);
  if (!first) equal++;
  else {
    const kind = first.replace(/^[^.]*/, "").replace(/\.\d+/g, "[]").split(":")[0]!;
    issues.set(kind, (issues.get(kind) ?? 0) + 1);
    if (issues.get(kind) === 1) console.log("first difference:", first.slice(0, 300));
  }
}
console.log(`${equal}/${total} documents read identically`);
for (const [k, n] of issues) console.log(`  ${n} documents differ first at ${k}`);
