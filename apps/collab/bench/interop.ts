/**
 * Interop check (MUL-10675): drives a collab server with the editor's own
 * client library (@hocuspocus/provider, one socket shared by several
 * documents, as doc-live-session.ts does) and checks the behaviours the
 * editor and the Go API rely on. Run it against apps/collab and against
 * the Go proof of concept; both should pass the same list.
 *
 * Usage: node --import tsx bench/interop.ts <collab http url> <mock api url>
 */
import "../src/dom";
import * as Y from "yjs";
import { HocuspocusProvider, HocuspocusProviderWebsocket } from "@hocuspocus/provider";
import { createDocumentCodec, COLLAB_FIELD } from "@multica/views/editor/schema/codec";
import { signTicket, type Actor } from "../src/ticket";

const [collabHttp = "http://127.0.0.1:8095", apiUrl = "http://127.0.0.1:8096"] = process.argv.slice(2);
const wsUrl = collabHttp.replace(/^http/, "ws");
const SECRET = process.env.COLLAB_SECRET ?? "bench-secret";
const WS = "ws-bench";
const DOC = "doc:0193a1b2-c3d4-7e5f-8a9b-000000000001";
const ISSUE = "issue:0193a1b2-c3d4-7e5f-8a9b-00000001551e";
const ada: Actor = { type: "member", id: "11111111-1111-1111-1111-111111111111", name: "Ada" };
const bob: Actor = { type: "member", id: "22222222-2222-2222-2222-222222222222", name: "Bob" };
const carol: Actor = { type: "member", id: "44444444-4444-4444-4444-444444444444", name: "Carol" };
const agent: Actor = { type: "agent", id: "33333333-3333-3333-3333-333333333333", name: "Lambda" };

const codec = createDocumentCodec();
const results: { name: string; ok: boolean; detail?: string }[] = [];
const cleanups: (() => void)[] = [];

function ticket(actor: Actor, document: string, opts: { readOnly?: boolean; ttlSec?: number } = {}) {
  return signTicket(
    { document, workspaceId: WS, actor, readOnly: opts.readOnly ?? false, expiresAt: Math.floor(Date.now() / 1000) + (opts.ttlSec ?? 300) },
    SECRET,
  );
}

async function waitFor(fn: () => boolean, ms = 5000, what = "condition") {
  const until = Date.now() + ms;
  while (!fn()) {
    if (Date.now() > until) throw new Error(`timed out waiting for ${what}`);
    await new Promise((r) => setTimeout(r, 20));
  }
}

async function check(name: string, fn: () => Promise<void>) {
  try {
    await fn();
    results.push({ name, ok: true });
  } catch (error) {
    results.push({ name, ok: false, detail: String(error) });
  }
}

function socket() {
  const s = new HocuspocusProviderWebsocket({ url: wsUrl });
  cleanups.push(() => s.destroy());
  return s;
}

function join(
  sock: HocuspocusProviderWebsocket,
  name: string,
  token: () => string | Promise<string>,
  extra: Partial<ConstructorParameters<typeof HocuspocusProvider>[0]> = {},
  document = new Y.Doc(),
) {
  const provider = new HocuspocusProvider({ websocketProvider: sock, name, document, token, ...extra } as never);
  provider.attach();
  cleanups.push(() => provider.destroy());
  return { provider, document };
}

const markdown = (doc: Y.Doc) => codec.ydocToMarkdown(doc);

async function stored(name: string) {
  const res = await fetch(`${apiUrl}/_debug/doc?name=${encodeURIComponent(name)}`);
  return (await res.json()) as { content: string; revision: number; contributors?: string[][]; ystate: string };
}

async function internal(name: string, op: string, body: unknown = {}) {
  const res = await fetch(`${collabHttp}/internal/documents/${encodeURIComponent(name)}/${op}`, {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-Collab-Secret": SECRET },
    body: JSON.stringify(body),
  });
  return { status: res.status, body: (await res.json()) as Record<string, unknown> };
}

function typeInto(doc: Y.Doc, text: string) {
  const fragment = doc.getXmlFragment(COLLAB_FIELD);
  const paragraph = new Y.XmlElement("paragraph");
  paragraph.insert(0, [new Y.XmlText(text)]);
  fragment.insert(0, [paragraph]);
}

await fetch(`${apiUrl}/_debug/reset`, { method: "POST" });

const shared = socket();
const a = join(shared, DOC, () => JSON.stringify({ ticket: ticket(ada, DOC) }));
const issueA = join(shared, ISSUE, () => ticket(ada, ISSUE));

await check("one socket carries a doc and an issue; both sync from the saved state", async () => {
  await waitFor(() => a.provider.isSynced && issueA.provider.isSynced, 8000, "both synced");
  const [d, i] = await Promise.all([stored(DOC), stored(ISSUE)]);
  if (markdown(a.document) !== d.content) throw new Error("doc content differs from stored Markdown");
  if (markdown(issueA.document) !== i.content) throw new Error("issue content differs from stored Markdown");
});

const b = join(socket(), DOC, () => ticket(bob, DOC));
await check("an edit reaches another editor of the same doc", async () => {
  await waitFor(() => b.provider.isSynced, 5000, "bob synced");
  typeInto(a.document, "Hello from Ada");
  await waitFor(() => markdown(b.document).startsWith("Hello from Ada"), 3000, "bob sees ada's edit");
});

await check("presence carries the ticket's identity, not the client's claim", async () => {
  b.provider.awareness!.setLocalStateField("user", { name: "Mallory", id: "not-bob", color: "#000" });
  await waitFor(() => {
    const state = a.provider.awareness!.getStates().get(b.document.clientID) as { user?: { name: string; id: string } } | undefined;
    return state?.user?.name === "Bob" && state.user.id === bob.id;
  }, 3000, "ada sees Bob");
});

await check("a read-only editor's change is not applied", async () => {
  const c = join(socket(), DOC, () => ticket(carol, DOC, { readOnly: true }));
  await waitFor(() => c.provider.isSynced, 5000, "carol synced");
  typeInto(c.document, "Carol was here");
  await new Promise((r) => setTimeout(r, 600));
  if (markdown(a.document).includes("Carol was here")) throw new Error("read-only edit reached ada");
});

await check("flush stores the live Markdown, byte for byte, crediting the editor", async () => {
  const res = await internal(DOC, "flush");
  if (res.status !== 200 || res.body.loaded !== true) throw new Error(`flush: ${res.status} ${JSON.stringify(res.body)}`);
  const d = await stored(DOC);
  if (d.content !== markdown(a.document)) throw new Error("stored content differs from the live document");
  if (!d.contributors?.flat().includes(`member:${ada.id}`)) throw new Error(`contributors: ${JSON.stringify(d.contributors)}`);
});

await check("an agent's find-and-replace edit lands live, is stored, and shows the agent", async () => {
  let sawAgent = false;
  const onChange = () => {
    for (const s of a.provider.awareness!.getStates().values()) {
      if ((s as { user?: { kind?: string } }).user?.kind === "agent") sawAgent = true;
    }
  };
  a.provider.awareness!.on("change", onChange);
  const res = await internal(DOC, "edit", { actor: agent, edits: [{ old_text: "Hello from Ada", new_text: "Hello from Ada and Lambda" }] });
  if (res.status !== 200) throw new Error(`edit: ${res.status} ${JSON.stringify(res.body)}`);
  await waitFor(() => markdown(b.document).startsWith("Hello from Ada and Lambda"), 3000, "bob sees the agent edit");
  const d = await stored(DOC);
  if (!d.content.startsWith("Hello from Ada and Lambda")) throw new Error("edit not stored");
  if (res.body.content !== d.content) throw new Error("edit response content differs from stored content");
  await waitFor(() => sawAgent, 2000, "agent presence");
  a.provider.awareness!.off("change", onChange);
});

await check("a whole-document write is three-way merged with live edits", async () => {
  const base = (await stored(DOC)).content;
  typeInto(a.document, "Live line typed meanwhile");
  await waitFor(() => markdown(b.document).startsWith("Live line typed meanwhile"), 3000, "live edit");
  // Far from the live edit at the top, so the two do not touch.
  const heading = base.slice(base.lastIndexOf("## Section")).split("\n")[0]!;
  const incoming = base.replace(heading, "## Rewritten by the API");
  const res = await internal(DOC, "write", { actor: agent, base_revision: (await stored(DOC)).revision, base_content: base, content: incoming });
  if (res.status !== 200 || res.body.merged !== true) throw new Error(`write: ${res.status} ${JSON.stringify(res.body).slice(0, 200)}`);
  await waitFor(() => markdown(b.document).includes("## Rewritten by the API"), 3000, "merged write");
  const md = markdown(b.document);
  if (!md.startsWith("Live line typed meanwhile")) throw new Error("live edit lost in merge");
});

await check("a stale epoch is told to start over (document-reset)", async () => {
  const reasons: string[] = [];
  join(socket(), DOC, () => JSON.stringify({ ticket: ticket(ada, DOC), epoch: "stale-epoch" }), {
    onClose: ({ event }: { event: { reason: string } }) => reasons.push(event.reason),
  });
  await waitFor(() => reasons.includes("document-reset"), 5000, "document-reset");
});

await check("a ticket for another document is refused", async () => {
  const denied: string[] = [];
  join(socket(), DOC, () => ticket(ada, ISSUE), { onAuthenticationFailed: ({ reason }: { reason: string }) => denied.push(reason) });
  await waitFor(() => denied.length > 0, 5000, "refusal");
});

await check("a ticket about to expire is renewed over the open connection", async () => {
  let asked = 0;
  const p = join(socket(), DOC, () => {
    asked++;
    return ticket(ada, DOC, { ttlSec: 62 });
  });
  await waitFor(() => p.provider.isSynced, 5000, "synced");
  await waitFor(() => asked >= 2, 15000, "token requested again");
  await new Promise((r) => setTimeout(r, 300));
  if (!p.provider.isAuthenticated) throw new Error("not authenticated after renewal");
});

await check("revalidate with close sends affected editors out (reauthenticate)", async () => {
  const reasons: string[] = [];
  const p = join(socket(), DOC, () => ticket(bob, DOC), { onClose: ({ event }: { event: { reason: string } }) => reasons.push(event.reason) });
  await waitFor(() => p.provider.isSynced, 5000, "synced");
  const res = await fetch(`${collabHttp}/internal/revalidate`, {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-Collab-Secret": SECRET },
    body: JSON.stringify({ workspace_id: WS, actor: { type: "member", id: bob.id }, close: true }),
  });
  if (res.status !== 200) throw new Error(`revalidate: ${res.status}`);
  await waitFor(() => reasons.includes("reauthenticate"), 5000, "reauthenticate close");
});

for (const c of cleanups) c();
const failed = results.filter((r) => !r.ok);
for (const r of results) console.log(`${r.ok ? "PASS" : "FAIL"}  ${r.name}${r.detail ? `\n      ${r.detail}` : ""}`);
console.log(`${results.length - failed.length}/${results.length} passed against ${collabHttp}`);
process.exit(failed.length ? 1 : 0);
