/**
 * Sync latency under load (MUL-10675). Editors type into ordinary docs
 * while an agent keeps rewriting a 64K raw-HTML doc through the internal
 * write endpoint; we measure how long an ordinary edit takes to reach a
 * second editor of the same doc. Uses the editor's client library, one
 * shared socket per simulated tab.
 *
 * Usage: node --import tsx bench/load.ts <collab http url> <seconds> <heavy: none|write|write5s> [docs] [interval ms]
 * Prints one JSON line.
 */
import "../src/dom";
import * as Y from "yjs";
import { HocuspocusProvider, HocuspocusProviderWebsocket } from "@hocuspocus/provider";
import { COLLAB_FIELD } from "@multica/views/editor/schema/codec";
import { signTicket, type Actor } from "../src/ticket";
import { inlineHtml64k } from "./fixtures";

const [collabHttp = "http://127.0.0.1:18095", secondsArg = "30", heavy = "none", docsArg = "20", intervalArg = "100"] = process.argv.slice(2);
const seconds = Number(secondsArg);
const docCount = Number(docsArg);
const interval = Number(intervalArg);
const WARMUP_MS = 3000;
const SECRET = "bench-secret";
const HEAVY_DOC = "doc:0193a1b2-c3d4-7e5f-8a9b-00000000beef";
const writer: Actor = { type: "member", id: "11111111-1111-1111-1111-111111111111", name: "Writer" };
const reader: Actor = { type: "member", id: "22222222-2222-2222-2222-222222222222", name: "Reader" };
const agent: Actor = { type: "agent", id: "33333333-3333-3333-3333-333333333333", name: "Lambda" };
const docName = (i: number) => `doc:0193a1b2-c3d4-7e5f-8a9b-${i.toString(16).padStart(12, "0")}`;
const ticket = (actor: Actor, document: string) =>
  signTicket({ document, workspaceId: "ws-bench", actor, readOnly: false, expiresAt: Math.floor(Date.now() / 1000) + 600 }, SECRET);

const wsUrl = collabHttp.replace(/^http/, "ws");
// Two tabs per side, each multiplexing half the docs.
const sockets = [0, 1, 2, 3].map(() => new HocuspocusProviderWebsocket({ url: wsUrl }));
const latencies: number[] = [];
const providers: HocuspocusProvider[] = [];
let startAt = 0;

interface Pair { name: string; w: Y.Doc; r: Y.Doc; wp: HocuspocusProvider; rp: HocuspocusProvider; sent: Map<number, number>; seq: number }
const pairs: Pair[] = [];
for (let i = 1; i <= docCount; i++) {
  const name = docName(i);
  const w = new Y.Doc();
  const r = new Y.Doc();
  const wp = new HocuspocusProvider({ websocketProvider: sockets[i % 2]!, name, document: w, token: () => ticket(writer, name) });
  const rp = new HocuspocusProvider({ websocketProvider: sockets[2 + (i % 2)]!, name, document: r, token: () => ticket(reader, name) });
  wp.attach();
  rp.attach();
  providers.push(wp, rp);
  const pair: Pair = { name, w, r, wp, rp, sent: new Map(), seq: 0 };
  r.getMap("bench").observe(() => {
    const seq = r.getMap("bench").get("seq") as number | undefined;
    if (seq === undefined) return;
    // Seeing edit `seq` means every earlier edit of this writer arrived
    // too (one client's updates integrate in order), even when several
    // reached the reader in one update.
    const now = performance.now();
    for (const [s, at] of pair.sent) {
      if (s > seq) continue;
      pair.sent.delete(s);
      if (at >= startAt + WARMUP_MS) latencies.push(now - at);
    }
  });
  pairs.push(pair);
}

const until = Date.now() + 15000;
while (!pairs.every((p) => p.wp.isSynced && p.rp.isSynced)) {
  if (Date.now() > until) throw new Error("editors did not sync");
  await new Promise((r) => setTimeout(r, 20));
}

startAt = performance.now();
const endAt = startAt + seconds * 1000;

// Each writer types one character every `interval` ms, with the sequence
// number in the same transaction, so the reader can time its arrival.
const timers = pairs.map((p, i) =>
  setTimeout(function tick() {
    if (performance.now() > endAt) return;
    p.seq++;
    p.sent.set(p.seq, performance.now());
    p.w.transact(() => {
      const first = p.w.getXmlFragment(COLLAB_FIELD).get(0);
      const text = first instanceof Y.XmlElement ? first.get(0) : null;
      if (text instanceof Y.XmlText) text.insert(0, "x");
      p.w.getMap("bench").set("seq", p.seq);
    });
    setTimeout(tick, interval);
  }, (i * interval) / pairs.length),
);

// The heavy load: an agent rewrites the 64K raw-HTML doc through the API,
// one write after another, each a whole-document write with its base.
const heavyTimes: number[] = [];
const heavyStatus: Record<string, number> = {};
async function heavyLoop() {
  let base: string | undefined;
  let n = 0;
  while (performance.now() < endAt) {
    const content = `${inlineHtml64k.slice(0, -40)} <b>rev ${n++}</b>`;
    const t = performance.now();
    const res = await fetch(`${collabHttp}/internal/documents/${encodeURIComponent(HEAVY_DOC)}/write`, {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-Collab-Secret": SECRET },
      body: JSON.stringify({ actor: agent, content, ...(base ? { base_content: base } : {}) }),
    });
    await res.text();
    heavyStatus[res.status] = (heavyStatus[res.status] ?? 0) + 1;
    if (t >= startAt + WARMUP_MS) heavyTimes.push(performance.now() - t);
    base = content;
    // write5s: one rewrite every 5 s instead of back to back.
    if (heavy === "write5s") await new Promise((r) => setTimeout(r, Math.max(0, 5000 - (performance.now() - t))));
  }
}
const heavyDone = heavy.startsWith("write") ? Promise.all([heavyLoop()]) : Promise.resolve();

await new Promise((r) => setTimeout(r, seconds * 1000 + 1500));
await heavyDone;
timers.forEach(clearTimeout);

const q = (xs: number[], p: number) => {
  if (!xs.length) return null;
  const s = [...xs].sort((a, b) => a - b);
  return +s[Math.min(s.length - 1, Math.floor(p * s.length))]!.toFixed(1);
};
const sentTotal = pairs.reduce((n, p) => n + p.seq, 0);
console.log(
  JSON.stringify({
    target: collabHttp,
    heavy,
    docs: docCount,
    interval_ms: interval,
    seconds,
    edits_sent: sentTotal,
    edits_timed: latencies.length,
    // Sent after the warm-up but not seen by the reader before the end.
    edits_undelivered: pairs.reduce((n, p) => n + [...p.sent.values()].filter((at) => at >= startAt + WARMUP_MS).length, 0),
    p50: q(latencies, 0.5),
    p95: q(latencies, 0.95),
    p99: q(latencies, 0.99),
    max: q(latencies, 1),
    over_100ms: latencies.filter((x) => x > 100).length,
    heavy_writes: heavyTimes.length,
    heavy_status: heavyStatus,
    heavy_p50: q(heavyTimes, 0.5),
    heavy_max: q(heavyTimes, 1),
  }),
);
for (const p of providers) p.destroy();
for (const s of sockets) s.destroy();
process.exit(0);
