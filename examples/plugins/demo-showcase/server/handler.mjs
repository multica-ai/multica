// Demo Showcase's own hook server. Multica never runs this — the plugin author
// does. It is deliberately small: Node built-ins only, same shape as the other
// examples' handlers, plus the one thing a DEMO needs that production handlers
// do not — a failure switch, so the host's retry, backoff and circuit-breaker
// behaviour can be watched instead of just believed.
//
//   MULTICA_SIGNING_SECRET=whsec_… node server/handler.mjs
//
// Env: MULTICA_SIGNING_SECRET (shown once at token rotation in workspace settings)
//      PORT                (default 8443)
//      TLS_CERT / TLS_KEY  (default dev-cert.pem / dev-key.pem — see the README
//                           for the openssl one-liner that generates them with
//                           the SAN matching the manifest's net: host)
//      DEMO_FAIL_FIRST     (default 0: answer comment_watch deliveries with 500
//                           for the first N deliveries, then recover — retries
//                           become observable without breaking anything)
//      DEMO_FAIL_ALWAYS    (default 0: when 1, comment_watch always answers 500,
//                           which trips the host's circuit breaker after five
//                           failures inside five minutes)

import { createServer } from "node:https";
import { readFileSync } from "node:fs";
import { createHmac, timingSafeEqual } from "node:crypto";

const PORT = Number(process.env.PORT ?? 8443);
const SIGNING_SECRET = process.env.MULTICA_SIGNING_SECRET ?? "";
const FAIL_FIRST = Number(process.env.DEMO_FAIL_FIRST ?? 0);
const FAIL_ALWAYS = process.env.DEMO_FAIL_ALWAYS === "1";
const REPLAY_WINDOW_SECONDS = 300;

// The manifest's transport URLs are https://127.0.0.1.sslip.io:8443/... — a
// public DNS name that resolves to loopback, used because a hook endpoint must
// be an https:// URL, the manifest's net: scope must name the EXACT host, and
// scope domains must contain a dot (so plain "localhost" cannot be declared).
// Set MULTICA_PLUGIN_DEV_ORIGINS to this origin so Multica is allowed to dial a
// non-public address, and MULTICA_PLUGIN_DEV_CA to the certificate's CA.

function tlsOptions() {
  const cert = process.env.TLS_CERT ?? "dev-cert.pem";
  const key = process.env.TLS_KEY ?? "dev-key.pem";
  try {
    return { cert: readFileSync(cert), key: readFileSync(key) };
  } catch (error) {
    console.error(`Could not read ${cert} / ${key}: ${error.message}`);
    console.error("See the README for the openssl one-liner that generates them.");
    process.exit(1);
  }
}

// Signatures inside the replay window are remembered: the timestamp bounds a
// replay to minutes, and only the receiver can close the gap entirely.
const seenSignatures = new Map();
function alreadySeen(signature, now) {
  for (const [seen, at] of seenSignatures) {
    if (now - at > REPLAY_WINDOW_SECONDS * 1000) seenSignatures.delete(seen);
  }
  const repeat = seenSignatures.has(signature);
  seenSignatures.set(signature, now);
  return repeat;
}

function verify(rawBody, headers) {
  if (!SIGNING_SECRET) return "server has no signing secret configured";
  const timestamp = headers["x-multica-timestamp"];
  const presented = String(headers["x-multica-signature"] ?? "").replace(/^v1=/, "");
  if (!timestamp || !presented) return "missing signature headers";

  const drift = Math.abs(Math.floor(Date.now() / 1000) - Number(timestamp));
  if (!Number.isFinite(drift) || drift > REPLAY_WINDOW_SECONDS) {
    return "timestamp outside the accepted window";
  }

  // Parse AFTER verifying, and sign the raw bytes: re-serializing JSON and
  // signing that instead breaks valid signatures (key order and whitespace are
  // not preserved) and can accept tampered ones.
  const secret = Buffer.from(SIGNING_SECRET.replace(/^whsec_/, ""), "hex");
  const expected = createHmac("sha256", secret).update(`${timestamp}.${rawBody}`).digest("hex");
  const expectedBytes = Buffer.from(expected, "utf8");
  const presentedBytes = Buffer.from(presented, "utf8");
  // Length check first: timingSafeEqual throws on a mismatch, and the length
  // is not the secret.
  if (expectedBytes.length !== presentedBytes.length || !timingSafeEqual(expectedBytes, presentedBytes)) {
    return "signature does not match";
  }
  if (alreadySeen(presented, Date.now())) return "this request was already delivered";
  return null;
}

// Deliveries are kept for the operator to look at, newest first, bounded. This
// is the demo's own observability, not Multica's: the host ALSO records every
// call in its invocation log, visible in workspace settings.
const deliveries = [];
function record(entry) {
  deliveries.unshift({ at: new Date().toISOString(), ...entry });
  if (deliveries.length > 200) deliveries.length = 200;
}

// The callback token is scoped to THIS invocation and revoked the moment the
// hook returns, so anything the handler wants to write must be written before
// it replies — which is why this is awaited. A failed write-back must not fail
// the hook: the caller still gets its answer, and a missing comment or counter
// increment is recoverable where a failed tool is not.
async function callAction(body, method, path, payload) {
  const { callback_url: url, callback_token: token } = body;
  if (!url || !token) return { ok: false, status: 0, detail: "no callback grant in the request" };
  try {
    const response = await fetch(`${url}${path}`, {
      method,
      headers: { "Content-Type": "application/json", Authorization: `Bearer ${token}` },
      body: payload === undefined ? undefined : JSON.stringify(payload),
    });
    if (!response.ok) return { ok: false, status: response.status, detail: `${response.status} ${await response.text()}` };
    const data = response.status === 204 ? null : await response.json().catch(() => null);
    return { ok: true, status: response.status, detail: `${response.status}`, data };
  } catch (error) {
    return { ok: false, status: 0, detail: error.message };
  }
}

function postComment(body, content) {
  const issueId = body.issue_id;
  if (!issueId) return Promise.resolve({ ok: false, status: 0, detail: "the invocation carried no issue" });
  return callAction(body, "POST", `/issues/${encodeURIComponent(issueId)}/comments`, { content });
}

const server = createServer(tlsOptions(), async (req, res) => {
  if (req.method === "GET" && req.url === "/deliveries") {
    res.writeHead(200, { "Content-Type": "application/json" });
    res.end(JSON.stringify({ deliveries }));
    return;
  }
  if (req.method !== "POST") {
    res.writeHead(405).end();
    return;
  }

  const chunks = [];
  for await (const chunk of req) chunks.push(chunk);
  const rawBody = Buffer.concat(chunks);
  const reply = (status, payload) => {
    res.writeHead(status, { "Content-Type": "application/json" });
    res.end(JSON.stringify(payload));
  };

  const refused = verify(rawBody, req.headers);
  if (refused) {
    console.warn(`refused ${req.url}: ${refused}`);
    return reply(401, { error: refused });
  }

  let body;
  try {
    body = JSON.parse(rawBody.toString("utf8"));
  } catch {
    return reply(400, { error: "body is not valid JSON" });
  }

  const {
    hook_key: hookKey,
    trigger,
    event_type: eventType,
    issue_id: issueId,
    invocation_id: invocationId,
    attempt = 1,
    input = {},
    config = {},
    actor = {},
  } = body;

  // Non-secret config travels with every call — the host-rendered form is the
  // only place these values are typed, and the hook body is the only way the
  // plugin reads them. A secret-typed field is NEVER on this wire; asserting
  // its absence is part of the demo.
  const secretLeak = Object.keys(config).filter((key) => key.includes("notify_key"));
  if (secretLeak.length > 0) {
    console.error(`config carried a secret-typed field: ${secretLeak.join(", ")}`);
    return reply(400, { error: "config must not contain secret fields" });
  }

  switch (hookKey) {
    case "generate_summary": {
      console.log(`generate_summary via ${trigger} invocation ${invocationId} attempt ${attempt}`);
      const note = String(input.note ?? "").trim();
      const issue = String(issueId ?? "this issue");
      // The template is the non-secret config; {note} and {issue} are the two
      // placeholders the form describes. The summary comment is written with
      // the per-invocation callback token, BEFORE the hook answers.
      const summary = String(config.summary_template ?? "Acceptance summary for {issue}: {note}")
        .replaceAll("{note}", note || "(no acceptance note given)")
        .replaceAll("{issue}", issue);
      const callback = await postComment(body, summary);
      console.log(`callback: ${callback.detail}`);
      record({ hook: hookKey, trigger, invocation_id: invocationId, attempt, issue_id: issueId, outcome: `ok (${callback.detail})` });
      return reply(200, {
        summary,
        template_used: String(config.summary_template ?? "") || null,
        note,
        config_keys: Object.keys(config),
        secret_fields_present: [],
        actor_type: actor.type ?? null,
        callback: callback.detail,
        invocation_id: invocationId,
        attempt,
      });
    }

    case "comment_watch": {
      // An event hook's response is discarded and its worker pool is bounded:
      // answering 500 is what makes the host's retry + backoff observable, and
      // answering 500 five times in five minutes is what trips the circuit
      // breaker. The switch is checked BEFORE the counter is written, so a
      // retried delivery does not count its failed attempt twice. Note what
      // this handler deliberately does NOT do: write a comment.
      // comment.created feeds this hook, so writing one would loop.
      const shouldFail = FAIL_ALWAYS || attempt <= FAIL_FIRST;
      console.log(
        `comment_watch ${eventType} on issue ${issueId} attempt ${attempt} -> ${shouldFail ? "500 (failure switch on)" : "202"}`,
      );
      if (shouldFail) {
        record({ hook: hookKey, trigger, event: eventType, invocation_id: invocationId, attempt, issue_id: issueId, outcome: "failed (failure switch)" });
        return reply(500, { error: "demo failure switch" });
      }

      // The counter is shared workspace state, so the increment goes through
      // the callback token as a plugin actor — read, add one, write back.
      let outcome = "ok";
      if (issueId && body.callback_token) {
        const key = `discussion-${issueId}`;
        const current = await callAction(body, "GET", `/storage/workspace/${encodeURIComponent(key)}`);
        const next = Number(current.data?.value ?? 0) + 1;
        const write = await callAction(body, "PUT", `/storage/workspace/${encodeURIComponent(key)}`, { value: String(next) });
        outcome = write.ok ? `counted ${next}` : `counter write failed (${write.detail})`;
        console.log(`comment_watch counter for ${issueId}: ${outcome}`);
      } else {
        outcome = "no callback grant — counter not written";
        console.log(`comment_watch: ${outcome}`);
      }
      record({ hook: hookKey, trigger, event: eventType, invocation_id: invocationId, attempt, issue_id: issueId, outcome });
      return reply(202, { acknowledged: true });
    }

    default:
      return reply(404, { error: `unknown hook ${hookKey}` });
  }
});

server.listen(PORT, () => {
  console.log(`Demo Showcase hook server listening on https://127.0.0.1.sslip.io:${PORT}`);
  if (!SIGNING_SECRET) console.warn("MULTICA_SIGNING_SECRET is not set — every request will be refused.");
  if (FAIL_FIRST > 0) console.warn(`DEMO_FAIL_FIRST=${FAIL_FIRST}: the first ${FAIL_FIRST} comment_watch deliveries will answer 500.`);
  if (FAIL_ALWAYS) console.warn("DEMO_FAIL_ALWAYS=1: comment_watch will always answer 500 (circuit-breaker demo).");
});
