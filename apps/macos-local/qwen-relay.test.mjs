import assert from "node:assert/strict";
import { once } from "node:events";
import http from "node:http";
import { test } from "node:test";
import { modelEndpoint, startQwenRelay } from "./qwen-relay.mjs";

test("Qwen relay streams only the pinned model and destination, and cancels upstream", { timeout: 10_000 }, async t => {
  const messages = [];
  let cancelled;
  const upstreamCancelled = new Promise(resolve => { cancelled = resolve; });
  const upstream = http.createServer(async (req, res) => {
    const chunks = [];
    for await (const chunk of req) chunks.push(chunk);
    const payload = JSON.parse(Buffer.concat(chunks));
    messages.push({ path: req.url, headers: req.headers, payload });
    if (payload.max_tokens === 3) {
      res.writeHead(302, { Location: "/wrong-target" }).end();
      return;
    }
    res.writeHead(200, { "Content-Type": "text/event-stream" });
    res.write("data: fixture-stream\n\n");
    if (payload.max_tokens === 2) res.once("close", cancelled);
    else res.end();
  }).listen(0, "127.0.0.1");
  await once(upstream, "listening");
  t.after(() => { upstream.closeAllConnections(); upstream.close(); });

  const endpoint = `http://127.0.0.1:${upstream.address().port}/pinned/v1/messages`;
  const relay = await startQwenRelay({ endpoint, model: "fixture-model", apiKey: "fixture-upstream-key", token: "fixture-client-token" });
  t.after(() => relay.close());
  const body = { model: "fixture-model", stream: true, messages: [{ role: "user", content: "fixture" }] };
  const request = (path, extra = {}, headers = {}, signal) => fetch(`http://127.0.0.1:${relay.port}${path}`, {
    method: "POST", headers: { "content-type": "application/json", "x-api-key": "fixture-client-token", ...headers },
    body: JSON.stringify({ ...body, ...extra }), signal,
  });
  assert.equal(modelEndpoint("https://example.invalid/inference/"), "https://example.invalid/inference/v1/messages");
  assert.throws(() => modelEndpoint("http://example.invalid/inference"));
  assert.equal((await request("/v1/messages?target=other")).status, 404);
  assert.equal((await request("/v1/models")).status, 404);
  assert.equal((await request("/v1/messages", { model: "another-model" })).status, 400);
  assert.equal((await request("/v1/messages", { base_url: "https://example.invalid" })).status, 400);
  assert.equal((await request("/v1/messages", { tools: [{ type: "web_search", name: "search" }] })).status, 400);
  assert.equal((await request("/v1/messages", {}, { "x-api-key": "wrong" })).status, 401);
  assert.equal(messages.length, 0);

  const response = await request("/v1/messages", {}, { Authorization: "should-not-forward" });
  assert.equal(await response.text(), "data: fixture-stream\n\n");
  assert.equal(messages[0].path, "/pinned/v1/messages");
  assert.equal(messages[0].headers["x-api-key"], "fixture-upstream-key");
  assert.equal(messages[0].headers.authorization, undefined);
  assert.deepEqual(messages[0].payload, body);

  const redirect = await request("/v1/messages", { max_tokens: 3 });
  assert.equal(redirect.status, 502);
  assert.equal(redirect.headers.get("location"), null);
  assert.equal(messages.length, 2);

  const abort = new AbortController();
  const streaming = await request("/v1/messages", { max_tokens: 2 }, {}, abort.signal);
  assert.equal(new TextDecoder().decode((await streaming.body.getReader().read()).value), "data: fixture-stream\n\n");
  abort.abort();
  await upstreamCancelled;
});
