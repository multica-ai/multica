/**
 * Codec worker for the Go collab proof of concept (MUL-10675).
 *
 * Runs the editor's Markdown codec, unchanged, for a Go sync server. It is
 * stateless: every request carries the document's Yjs state (base64) and
 * the answer is Markdown and/or a Yjs update relative to that state, which
 * the Go server applies to its live copy like any client's update. The
 * logic of each op is apps/collab DocumentStore's, minus the parts the Go
 * side owns (connections, queueing, persistence).
 *
 * Framing on stdin/stdout: 4-byte big-endian length, then UTF-8 JSON.
 */
import "../src/dom";
import { randomUUID } from "node:crypto";
import * as Y from "yjs";
import { createDocumentCodec, type JSONContent } from "@multica/views/editor/schema/codec";
import { keepLiveBlocks, mergeDocuments } from "../src/merge";
import { applyTextEdits, type TextEdit } from "../src/edits";
import { MAX_CONTENT_CHARS, tooLarge } from "../src/documents";

// stdout carries the framed replies; anything a library logs goes to stderr.
console.log = console.error;
console.info = console.error;

const codec = createDocumentCodec({ cdnDomain: process.env.MULTICA_CDN_DOMAIN ?? "" });

const fromB64 = (s: string) => new Uint8Array(Buffer.from(s, "base64"));
const toB64 = (b: Uint8Array) => Buffer.from(b).toString("base64");

/** The live document as the Go server holds it. Edits made here use the
 *  room's client id, so the clock continues instead of adding a new client
 *  to the state vector on every write. */
function open(state: string, clientID?: number): Y.Doc {
  const doc = new Y.Doc();
  Y.applyUpdate(doc, fromB64(state));
  if (clientID !== undefined) doc.clientID = clientID;
  return doc;
}

function delta(doc: Y.Doc, before: Uint8Array): string {
  const update = Y.encodeStateAsUpdate(doc, before);
  // An update that adds nothing is 2 bytes (no structs, no deletes).
  return update.byteLength <= 2 ? "" : toB64(update);
}

function applyParsed(doc: Y.Doc, next: JSONContent) {
  codec.applyJSON(doc, keepLiveBlocks(codec, codec.ydocToJSON(doc), next));
}

const editBound = (text: string) => 4 * Math.max(MAX_CONTENT_CHARS, [...text].length);

type Req = Record<string, any> & { op: string; id: number };

function handle(req: Req): unknown {
  switch (req.op) {
    case "markdown":
      return { markdown: codec.ydocToMarkdown(open(req.state)) };
    case "create": {
      const doc = codec.createYDoc(req.markdown);
      doc.getMap("meta").set("epoch", randomUUID());
      return { state: toB64(Y.encodeStateAsUpdate(doc)) };
    }
    case "catchup": {
      const doc = open(req.state, req.clientID);
      const before = Y.encodeStateVector(doc);
      const target = codec.parse(req.content);
      if (codec.ydocToMarkdown(doc) !== codec.serialize(target)) applyParsed(doc, target);
      return { update: delta(doc, before) };
    }
    case "reconcile": {
      const doc = open(req.state, req.clientID);
      const before = Y.encodeStateVector(doc);
      const base = codec.parse(req.persisted);
      const stored = codec.parse(req.stored);
      const result = mergeDocuments(codec, base, codec.ydocToJSON(doc), stored);
      applyParsed(doc, result.ok ? result.doc : result.both);
      const n = result.ok ? 0 : result.conflicts.length;
      return {
        update: delta(doc, before),
        persisted: codec.serialize(stored),
        note: n
          ? `Kept both sides of ${n} conflicting edit${n === 1 ? "" : "s"}: live text first, then a change saved while live editing was unavailable`
          : "",
      };
    }
    case "write": {
      const doc = open(req.state, req.clientID);
      const before = Y.encodeStateVector(doc);
      const w = req.req as { base_revision?: number; base_content?: string; content?: string; action?: string };
      if (w.action === "restore" && w.base_revision !== undefined && w.base_revision !== req.revision) {
        return { status: "stale", content: codec.ydocToMarkdown(doc) };
      }
      let merged = false;
      if (w.content !== undefined && w.content !== null) {
        const current = codec.ydocToJSON(doc);
        const incoming = codec.parse(w.content);
        let next = incoming;
        if (w.action !== "restore" && w.base_content !== undefined && w.base_content !== null) {
          const base = codec.parse(w.base_content);
          if (codec.serialize(base) !== codec.serialize(current)) {
            const result = mergeDocuments(codec, base, current, incoming);
            if (!result.ok) return { status: "conflict", content: codec.serialize(current), conflicts: result.conflicts };
            next = result.doc;
            merged = true;
          }
        }
        if (tooLarge({ persisted: req.persisted }, codec.serialize(next))) return { status: "too_large" };
        applyParsed(doc, next);
      }
      return { status: "ok", update: delta(doc, before), merged };
    }
    case "edit": {
      const doc = open(req.state, req.clientID);
      const before = Y.encodeStateVector(doc);
      const edits = req.edits as TextEdit[];
      const current = codec.ydocToMarkdown(doc);
      let result = applyTextEdits(current, edits, editBound(current));
      if (!result.ok && typeof req.loadedRaw === "string" && current === req.persisted) {
        const raw = applyTextEdits(req.loadedRaw, edits, editBound(req.loadedRaw));
        if (raw.ok) result = raw;
      }
      if (!result.ok && result.reason === "too_large") return { status: "too_large" };
      if (!result.ok) {
        const { ok: _ok, ...failure } = result;
        return { status: "edit_failed", content: current, failure };
      }
      const next = codec.parse(result.text);
      if (tooLarge({ persisted: req.persisted }, codec.serialize(next))) return { status: "too_large" };
      applyParsed(doc, next);
      return { status: "ok", update: delta(doc, before), merged: false };
    }
  }
  throw new Error(`unknown op ${req.op}`);
}

function write(obj: unknown) {
  const body = Buffer.from(JSON.stringify(obj), "utf8");
  const hdr = Buffer.alloc(4);
  hdr.writeUInt32BE(body.length);
  process.stdout.write(Buffer.concat([hdr, body]));
}

let buf = Buffer.alloc(0);
process.stdin.on("data", (chunk: Buffer) => {
  buf = Buffer.concat([buf, chunk]);
  while (buf.length >= 4) {
    const len = buf.readUInt32BE(0);
    if (buf.length < 4 + len) break;
    const req = JSON.parse(buf.subarray(4, 4 + len).toString("utf8")) as Req;
    buf = buf.subarray(4 + len);
    let reply: unknown;
    try {
      reply = { id: req.id, ...(handle(req) as object) };
    } catch (error) {
      reply = { id: req.id, error: String(error) };
    }
    write(reply);
  }
});
process.stdin.on("end", () => process.exit(0));
write({ ready: true });
