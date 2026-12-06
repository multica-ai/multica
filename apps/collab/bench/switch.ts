/**
 * Switching check (MUL-10675): a document edited under one collab server
 * is picked up by the other with no conversion, no epoch reset, and an
 * editor's open copy keeps syncing. This is what makes a gradual rollout
 * and a rollback between the Node and Go services safe.
 *
 * Usage: node --import tsx bench/switch.ts <phase a|b> <label> <collab url> <api url> <state file>
 *   a: join, type a line, flush, keep the editor's local copy in <state file>
 *   b: rejoin from that local copy (as a tab that stayed open), check, type, flush
 */
import "../src/dom";
import { readFileSync, writeFileSync } from "node:fs";
import * as Y from "yjs";
import { HocuspocusProvider } from "@hocuspocus/provider";
import { createDocumentCodec, COLLAB_FIELD } from "@multica/views/editor/schema/codec";
import { signTicket } from "../src/ticket";

const [phase, label, collabHttp, apiUrl, stateFile] = process.argv.slice(2) as [string, string, string, string, string];
const DOC = "doc:0193a1b2-c3d4-7e5f-8a9b-000000000002";
const ada = { type: "member" as const, id: "11111111-1111-1111-1111-111111111111", name: "Ada" };
const codec = createDocumentCodec();
const ticket = () =>
  signTicket({ document: DOC, workspaceId: "ws-bench", actor: ada, readOnly: false, expiresAt: Math.floor(Date.now() / 1000) + 300 }, "bench-secret");

const doc = new Y.Doc();
if (phase === "b") Y.applyUpdate(doc, readFileSync(stateFile));
const epoch = doc.getMap("meta").get("epoch") as string | undefined;
const closes: string[] = [];
const provider = new HocuspocusProvider({
  url: collabHttp.replace(/^http/, "ws"),
  name: DOC,
  document: doc,
  token: () => JSON.stringify({ ticket: ticket(), epoch }),
  onClose: ({ event }) => closes.push(event.reason),
});
const until = Date.now() + 8000;
while (!provider.isSynced) {
  if (Date.now() > until) throw new Error("not synced");
  await new Promise((r) => setTimeout(r, 20));
}
await new Promise((r) => setTimeout(r, 500));
if (closes.includes("document-reset")) throw new Error(`${label}: the server reset the document`);
const p = new Y.XmlElement("paragraph");
p.insert(0, [new Y.XmlText(`Typed under ${label}`)]);
doc.getXmlFragment(COLLAB_FIELD).insert(0, [p]);
await new Promise((r) => setTimeout(r, 300));
const flush = await fetch(`${collabHttp}/internal/documents/${encodeURIComponent(DOC)}/flush`, {
  method: "POST",
  headers: { "X-Collab-Secret": "bench-secret", "Content-Type": "application/json" },
  body: "{}",
});
if (flush.status !== 200) throw new Error(`flush ${flush.status}`);
const stored = (await (await fetch(`${apiUrl}/_debug/doc?name=${encodeURIComponent(DOC)}`)).json()) as { content: string; ystate: string };
const live = codec.ydocToMarkdown(doc);
if (stored.content !== live) throw new Error(`${label}: stored Markdown differs from the editor's copy`);
const storedEpoch = (() => {
  const d = new Y.Doc();
  Y.applyUpdate(d, Buffer.from(stored.ystate, "base64"));
  return d.getMap("meta").get("epoch");
})();
if (epoch && storedEpoch !== epoch) throw new Error(`${label}: epoch changed`);
writeFileSync(stateFile, Y.encodeStateAsUpdate(doc));
provider.destroy();
const lines = live.split("\n\n").filter((l) => l.startsWith("Typed under")).join(" | ");
console.log(`OK phase ${phase} on ${label}: epoch ${String(storedEpoch).slice(0, 8)}…, lines: ${lines}`);
process.exit(0);
