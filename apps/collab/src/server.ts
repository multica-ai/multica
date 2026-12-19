import { randomUUID, timingSafeEqual } from "node:crypto";
import type { IncomingMessage, ServerResponse } from "node:http";
import { getHeapStatistics } from "node:v8";
import { type Connection, isTransactionOrigin, Server } from "@hocuspocus/server";
import type { DocumentCodec } from "@multica/views/editor/schema/codec";
import { CollabApi, type DocumentType } from "./api";
import type { CollabConfig } from "./config";
import {
  DOCUMENT_RESET,
  DocumentStore,
  documentEpoch,
  parseDocumentName,
  REAUTHENTICATE_CLOSE_CODE,
  REAUTHENTICATE_REASON,
  TOO_LARGE_REASON,
  type EditRequest,
  type WriteRequest,
  type WriteResult,
} from "./documents";
import { verifyTicket, type Actor, type Ticket } from "./ticket";

export { REAUTHENTICATE_REASON, TOO_LARGE_REASON };

export interface ConnectionContext {
  actor: Actor;
  workspaceId: string;
  /** Tells this connection apart from the same person's others. */
  connectionId: string;
  /** The document epoch this client's local copy came from, if it has one. */
  epoch?: string;
  /** When the last ticket this connection showed expires, in ms. */
  expiresAt: number;
  /** When the ticket this connection last showed was minted, in ms. A
   *  revocation that closes for good applies to tickets minted before it,
   *  including the one of a connection still joining when it arrived. */
  issuedAt: number;
  /** Set once the connection is asked for a fresh ticket: when it is closed
   *  unless one arrives. */
  dueBy?: number;
}

/** Refusal reason for a join the service has no room for right now. The
 *  client does not retry; its page saves without live editing. */
export const BUSY_REASON = "busy";

/** How long a revalidation turns away tickets minted before it: longer than
 *  a ticket lives (server/internal/handler/doc_collab.go docCollabTicketTTL). */
const REVOCATION_KEEP_MS = 10 * 60_000;

/** How long an admitted join counts against capacity at most before its
 *  connection opens, should nothing report that it ended. */
const JOIN_HOLD_MS = 60_000;

/** Awareness client ids one connection may speak for; a tab uses one. */
const MAX_AWARENESS_IDS = 4;

/** A join admitted by onAuthenticate whose connection is not open yet:
 *  that waits for the document to load, a round trip to the API. */
interface Join {
  actor: string;
  workspaceId: string;
  name: string;
  until: number;
}

const actorKey = (actor: Pick<Actor, "type" | "id">) => `${actor.type}:${actor.id}`;

/** A connection stays only as long as its ticket: tickets are minted after
 *  the API checks access, so asking for fresh ones is how a connection keeps
 *  proving it. */
export interface AccessTiming {
  /** How long before its ticket expires a connection is asked for a new one. */
  refreshLeadMs: number;
  /** How long a connection asked to revalidate has to show a new ticket. */
  revalidateGraceMs: number;
  /** How often connections are checked. */
  sweepMs: number;
}

export const DEFAULT_ACCESS_TIMING: AccessTiming = {
  refreshLeadMs: 60_000,
  revalidateGraceMs: 15_000,
  sweepMs: 5_000,
};

/** Who must show a fresh ticket after the API revoked some access. */
export interface RevalidateRequest {
  workspace_id: string;
  /** Only this person's or agent's connections. */
  actor?: Pick<Actor, "type" | "id">;
  /** Only connections to this document. */
  document?: string;
  /** Only connections to documents of this type. */
  type?: DocumentType;
  /** When the change happened, in ms on the API's clock. Tickets the API
   *  minted before it no longer prove access, including one a client is
   *  about to join with. */
  not_before?: number;
  /** Close the matching connections now instead of asking for a fresh
   *  ticket: the access is gone for good (a deleted account), so no ticket
   *  could keep them, and the grace period would only let them keep
   *  editing. */
  close?: boolean;
}

interface Revocation {
  req: RevalidateRequest;
  notBefore: number;
  until: number;
}

const reauthenticate = (message: string) =>
  Object.assign(new Error(message), { code: REAUTHENTICATE_CLOSE_CODE, reason: REAUTHENTICATE_REASON });

/** A join refused with `reason`; the client hears it as the refusal reason. */
const refuse = (message: string, reason: string) => Object.assign(new Error(message), { reason });

function affects(req: RevalidateRequest, workspaceId: string, actor: Actor, name: string): boolean {
  if (workspaceId !== req.workspace_id) return false;
  if (req.actor && (actor.type !== req.actor.type || actor.id !== req.actor.id)) return false;
  if (req.document && name !== req.document) return false;
  if (req.type && parseDocumentName(name)?.type !== req.type) return false;
  return true;
}

export interface Logger {
  info(msg: string, fields?: Record<string, unknown>): void;
  warn(msg: string, fields?: Record<string, unknown>): void;
  error(msg: string, fields?: Record<string, unknown>): void;
}

const MAX_BODY_BYTES = 8 << 20;

/** The provider token is `{"ticket": "...", "epoch": "..."}` so a
 *  reconnecting client can say which copy of the document it holds. A bare
 *  ticket is accepted too. */
function parseToken(token: string): { ticket: string; epoch?: string } {
  if (!token.startsWith("{")) return { ticket: token };
  const parsed = JSON.parse(token) as { ticket?: unknown; epoch?: unknown };
  if (typeof parsed.ticket !== "string") throw new Error("malformed token");
  return { ticket: parsed.ticket, epoch: typeof parsed.epoch === "string" ? parsed.epoch : undefined };
}

export function createCollabServer(
  config: CollabConfig,
  codec: DocumentCodec,
  log: Logger,
  timing: AccessTiming = DEFAULT_ACCESS_TIMING,
) {
  const api = new CollabApi(config.apiUrl, config.secret);
  const store = new DocumentStore(api, codec, log);
  const revocations: Revocation[] = [];
  /** Per document, which connection each awareness client id belongs to. */
  const awarenessOwners = new Map<string, Map<number, string>>();
  /** How many awareness client ids each connection holds. */
  const awarenessClaims = new Map<string, number>();
  /** By connection id. */
  const joining = new Map<string, Join>();

  function pruneRevocations(now: number) {
    while (revocations.length && revocations[0]!.until <= now) revocations.shift();
  }

  function revoked(ticket: Ticket, name: string, now = Date.now()): boolean {
    pruneRevocations(now);
    return revocations.some(
      (r) => ticket.issuedAt < r.notBefore && affects(r.req, ticket.workspaceId, ticket.actor, name),
    );
  }

  /** Whether a revocation that closes for good covers this connection. It
   *  is checked again once a join finishes and on every message, because
   *  revalidate only reaches connections that are already open. */
  function closedForGood(context: ConnectionContext, name: string, now = Date.now()): boolean {
    pruneRevocations(now);
    return revocations.some(
      (r) => r.req.close === true && context.issuedAt < r.notBefore && affects(r.req, context.workspaceId, context.actor, name),
    );
  }

  /** Refuses a join the service has no room for, counting joins admitted
   *  but still waiting for their document. Documents already open or
   *  loading keep taking joins; only loading another one is refused. */
  function checkCapacity(ticket: Ticket, name: string, now = Date.now()) {
    const actor = actorKey(ticket.actor);
    let held = 0;
    for (const [, connection] of connections()) {
      const other = connection.context?.actor;
      if (other && actorKey(other) === actor) held++;
    }
    const loading = new Set<string>();
    for (const [id, join] of joining) {
      if (join.until <= now) {
        joining.delete(id);
        continue;
      }
      if (join.actor === actor) held++;
      if (join.workspaceId === ticket.workspaceId && !store.holds(join.name)) loading.add(join.name);
    }
    if (held >= config.maxConnectionsPerActor) {
      log.warn("connection refused: too many for one actor", { actor, held });
      throw refuse("too many live connections", BUSY_REASON);
    }
    if (store.holds(name) || server.hocuspocus.documents.has(name) || loading.has(name)) return;
    if (store.documentsIn(ticket.workspaceId) + loading.size >= config.maxDocumentsPerWorkspace) {
      log.warn("connection refused: workspace holds too many live documents", { workspace_id: ticket.workspaceId });
      throw refuse("too many live documents in this workspace", BUSY_REASON);
    }
    const heap = getHeapStatistics();
    if (heap.used_heap_size > config.maxHeapRatio * heap.heap_size_limit) {
      log.warn("connection refused: memory is short", { used: heap.used_heap_size, limit: heap.heap_size_limit });
      throw refuse("live editing is short of memory", BUSY_REASON);
    }
  }

  const server = new Server<ConnectionContext>({
    port: config.port,
    quiet: true,
    debounce: config.storeDebounceMs,
    maxDebounce: config.storeMaxDebounceMs,
    // Keep the doc warm for the debounce window after the last editor leaves,
    // so a quick reconnect does not reload it.
    unloadImmediately: false,
    // Applies before authentication too.
    websocketOptions: { maxPayload: config.maxMessageBytes },

    async onAuthenticate({ token, documentName, connectionConfig }) {
      const { ticket, epoch } = parseToken(token);
      const verified = verifyTicket(ticket, config.secret);
      if (verified.document !== documentName) throw new Error("ticket is for another document");
      if (!parseDocumentName(documentName)) throw new Error("unknown document");
      // Minted before access changed: the client asks for a new ticket.
      if (revoked(verified, documentName)) throw reauthenticate("ticket predates a revocation");
      if (store.isOversized(documentName)) throw refuse("document is too large to edit live", TOO_LARGE_REASON);
      // Nothing is awaited from the check to the hold, so joins arriving
      // together each see the ones admitted before them.
      checkCapacity(verified, documentName);
      const connectionId = randomUUID();
      joining.set(connectionId, {
        actor: actorKey(verified.actor),
        workspaceId: verified.workspaceId,
        name: documentName,
        until: Date.now() + JOIN_HOLD_MS,
      });
      if (verified.readOnly) connectionConfig.readOnly = true;
      return {
        actor: verified.actor,
        workspaceId: verified.workspaceId,
        connectionId,
        epoch,
        expiresAt: verified.expiresAt * 1000,
        issuedAt: verified.issuedAt,
      };
    },

    async connected({ context, connection, documentName }) {
      if (context?.connectionId) joining.delete(context.connectionId);
      // Access or live editing may have ended while the document loaded.
      if (store.isDetaching(documentName)) {
        connection.close(DOCUMENT_RESET);
      } else if (store.isOversized(documentName) || (context && closedForGood(context, documentName))) {
        connection.close({ code: REAUTHENTICATE_CLOSE_CODE, reason: REAUTHENTICATE_REASON });
      }
    },

    // A fresh ticket the client sent when asked (see checkAccess). Thrown
    // errors close the connection with their code and reason.
    async onTokenSync({ token, documentName, connection }) {
      const context = connection.context as ConnectionContext;
      let verified;
      try {
        verified = verifyTicket(parseToken(token).ticket, config.secret);
      } catch (error) {
        throw reauthenticate(String(error));
      }
      if (
        verified.document !== documentName ||
        verified.workspaceId !== context.workspaceId ||
        verified.actor.type !== context.actor.type ||
        verified.actor.id !== context.actor.id
      ) {
        throw reauthenticate("ticket is for another connection");
      }
      if (revoked(verified, documentName)) throw reauthenticate("ticket predates a revocation");
      // Follows the latest ticket both ways: a permission change that lands
      // while the connection is open applies without a reconnect.
      connection.readOnly = verified.readOnly;
      context.expiresAt = verified.expiresAt * 1000;
      context.issuedAt = verified.issuedAt;
      context.dueBy = undefined;
    },

    async onLoadDocument({ documentName }) {
      try {
        return await store.load(documentName);
      } catch (error) {
        // Every join waiting for this load fails with it.
        for (const [id, join] of joining) if (join.name === documentName) joining.delete(id);
        throw error;
      }
    },

    async beforeHandleMessage({ context, document, documentName }) {
      if (context && closedForGood(context, documentName)) throw reauthenticate("access revoked");
      if (context.epoch && context.epoch !== documentEpoch(document)) {
        throw Object.assign(new Error("document was rebuilt"), DOCUMENT_RESET);
      }
    },

    // Presence is what clients say about themselves, relayed to everyone in
    // the document. Who they are comes from their ticket instead, and a
    // client may only speak for awareness client ids it was first to use, a
    // few at most, so it cannot pose as someone else or remove their caret.
    async beforeHandleAwareness({ context, document, documentName, states, removedClients }) {
      if (!context?.connectionId) return;
      const { connectionId } = context;
      let owners = awarenessOwners.get(documentName);
      if (!owners) awarenessOwners.set(documentName, (owners = new Map()));
      const claim = (clientId: number) => {
        if (clientId === document.awareness.clientID) return false;
        const owner = owners.get(clientId);
        if (owner !== undefined) return owner === connectionId;
        const claimed = awarenessClaims.get(connectionId) ?? 0;
        if (claimed >= MAX_AWARENESS_IDS) return false;
        owners.set(clientId, connectionId);
        awarenessClaims.set(connectionId, claimed + 1);
        return true;
      };
      for (const [clientId, state] of states) {
        if (!claim(clientId)) {
          states.delete(clientId);
          continue;
        }
        if ("user" in state) {
          const user = typeof state.user === "object" && state.user !== null ? state.user : {};
          state.user = { ...user, id: context.actor.id, name: context.actor.name, kind: context.actor.type };
        }
      }
      for (const clientId of removedClients) {
        if (owners.get(clientId) !== connectionId) removedClients.delete(clientId);
      }
    },

    async onDisconnect({ documentName, context }) {
      if (!context?.connectionId) return;
      joining.delete(context.connectionId);
      awarenessClaims.delete(context.connectionId);
      const owners = awarenessOwners.get(documentName);
      if (!owners) return;
      for (const [clientId, owner] of owners) if (owner === context.connectionId) owners.delete(clientId);
      if (owners.size === 0) awarenessOwners.delete(documentName);
    },

    async onChange({ documentName, transactionOrigin, context }) {
      if (isTransactionOrigin(transactionOrigin) && transactionOrigin.source === "connection") {
        store.noteChange(documentName, context?.actor);
      }
    },

    async onStoreDocument({ documentName, document }) {
      await store.autosave(documentName, document);
    },

    async afterUnloadDocument({ documentName }) {
      store.forget(documentName);
      awarenessOwners.delete(documentName);
    },

    async onDestroy() {
      clearInterval(sweep);
    },

    async onRequest({ request, response }) {
      if (await handleRequest(request, response)) {
        // Rejecting with a falsy value stops Hocuspocus's default response.
        throw null;
      }
    },
  });
  store.hocuspocus = server.hocuspocus;

  function* connections(): Generator<[string, Connection<ConnectionContext>]> {
    for (const [name, document] of server.hocuspocus.documents) {
      for (const connection of document.getConnections()) yield [name, connection as Connection<ConnectionContext>];
    }
  }

  /** Asks a connection for a fresh ticket, closing it at `dueBy` without one. */
  function requestTicket(connection: Connection<ConnectionContext>, dueBy: number) {
    const context = connection.context;
    context.dueBy = Math.min(context.dueBy ?? Infinity, dueBy);
    connection.requestToken();
  }

  /** Closes connections past their ticket or revalidation deadline, and asks
   *  those whose ticket is about to expire for a new one. */
  function checkAccess(now = Date.now()) {
    for (const [name, connection] of connections()) {
      const context = connection.context;
      if (!context?.expiresAt) continue;
      if (now >= Math.min(context.expiresAt, context.dueBy ?? Infinity)) {
        log.info("connection access expired", { name, actor: `${context.actor.type}:${context.actor.id}` });
        connection.close({ code: REAUTHENTICATE_CLOSE_CODE, reason: REAUTHENTICATE_REASON });
      } else if (context.dueBy === undefined && context.expiresAt - now <= timing.refreshLeadMs) {
        requestTicket(connection, context.expiresAt);
      }
    }
  }
  const sweep = setInterval(() => checkAccess(), timing.sweepMs);
  sweep.unref();

  /** The API revoked some access: everyone it may affect must show a fresh
   *  ticket within the grace period or be disconnected. Those still allowed
   *  in get one without noticing. */
  function revalidate(req: RevalidateRequest): number {
    const now = Date.now();
    const dueBy = now + timing.revalidateGraceMs;
    pruneRevocations(now);
    revocations.push({ req, notBefore: req.not_before ?? now, until: now + REVOCATION_KEEP_MS });
    let asked = 0;
    for (const [name, connection] of connections()) {
      const context = connection.context;
      if (!context?.expiresAt || !affects(req, context.workspaceId, context.actor, name)) continue;
      if (req.close) {
        connection.close({ code: REAUTHENTICATE_CLOSE_CODE, reason: REAUTHENTICATE_REASON });
      } else {
        requestTicket(connection, dueBy);
      }
      asked++;
    }
    return asked;
  }

  const authorized = (request: IncomingMessage) => {
    const given = Buffer.from(String(request.headers["x-collab-secret"] ?? ""));
    const expected = Buffer.from(config.secret);
    return given.length === expected.length && timingSafeEqual(given, expected);
  };

  async function handleRequest(request: IncomingMessage, response: ServerResponse): Promise<boolean> {
    const url = new URL(request.url ?? "/", "http://collab");
    if (url.pathname === "/health") {
      send(response, 200, { ok: true, documents: server.hocuspocus.getDocumentsCount() });
      return true;
    }
    if (url.pathname === "/internal/revalidate") {
      if (request.method !== "POST") return send(response, 405, { error: "method not allowed" });
      if (!authorized(request)) return send(response, 401, { error: "unauthorized" });
      let body: RevalidateRequest;
      try {
        body = (await readJson(request)) as RevalidateRequest;
      } catch {
        return send(response, 400, { error: "invalid body" });
      }
      if (typeof body?.workspace_id !== "string" || !body.workspace_id) {
        return send(response, 400, { error: "workspace_id is required" });
      }
      if (body.not_before !== undefined && !Number.isFinite(body.not_before)) {
        return send(response, 400, { error: "not_before must be a number" });
      }
      if (body.close !== undefined && typeof body.close !== "boolean") {
        return send(response, 400, { error: "close must be a boolean" });
      }
      const asked = revalidate(body);
      log.info("revalidating connections", { ...body, asked });
      return send(response, 200, { asked });
    }
    const match = /^\/internal\/documents\/([^/]+)\/(write|edit|flush|detach)$/.exec(url.pathname);
    if (!match) return false;
    if (request.method !== "POST") return send(response, 405, { error: "method not allowed" });
    if (!authorized(request)) return send(response, 401, { error: "unauthorized" });
    const name = decodeURIComponent(match[1]!);
    const parsed = parseDocumentName(name);
    if (!parsed) return send(response, 400, { error: "unknown document" });
    try {
      if (match[2] === "detach") {
        if (parsed.type !== "doc") return send(response, 400, { error: "expected a doc" });
        await store.detach(name);
        return send(response, 200, { status: "detached" });
      }
      if (match[2] === "flush") return send(response, 200, await store.flush(name));
      const body = await readJson(request);
      const result =
        match[2] === "write"
          ? await store.write(name, body as WriteRequest)
          : await store.edit(name, body as EditRequest);
      return sendResult(response, result);
    } catch (error) {
      log.error("internal request failed", { path: url.pathname, error: String(error) });
      return send(response, 500, { error: "internal error" });
    }
  }

  return { server, store, checkAccess, revalidate };
}

function sendResult(response: ServerResponse, result: WriteResult): boolean {
  switch (result.status) {
    case "ok":
      return send(response, 200, result);
    case "gone":
      return send(response, 404, { error: "document not found" });
    case "conflict":
      return send(response, 409, { error: "merge_conflict", ...result });
    case "solo":
      return send(response, 409, result);
    case "stale":
      return send(response, 409, { error: "revision_conflict", ...result });
    case "edit_failed":
      return send(response, 409, { error: "edit_failed", ...result });
    case "too_large":
      return send(response, 413, { error: "content_too_large", ...result });
  }
}

function send(response: ServerResponse, status: number, body: unknown): true {
  response.writeHead(status, { "Content-Type": "application/json" });
  response.end(JSON.stringify(body));
  return true;
}

async function readJson(request: IncomingMessage): Promise<unknown> {
  const chunks: Buffer[] = [];
  let size = 0;
  for await (const chunk of request) {
    size += (chunk as Buffer).length;
    if (size > MAX_BODY_BYTES) throw new Error("request body too large");
    chunks.push(chunk as Buffer);
  }
  return JSON.parse(Buffer.concat(chunks).toString("utf8") || "{}");
}
