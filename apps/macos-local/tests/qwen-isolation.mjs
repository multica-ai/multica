import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import { test } from "node:test";
import { startQwenBridge } from "../qwen-bridge.mjs";
import { qwenAgentPolicy } from "../qwen-isolation.mjs";
import { startQwenRelay } from "../qwen-relay.mjs";

test("bridged runs cannot read other runs or a bound project", {
  skip: process.platform !== "darwin", timeout: 8_000,
}, async t => {
  const root = fs.mkdtempSync("/private/tmp/qwen-bridge-test-");
  t.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const agentHome = path.join(root, "agent");
  const configDir = path.join(agentHome, ".qwen");
  const projectFile = path.join(root, "project-canary");
  fs.mkdirSync(configDir, { recursive: true });
  fs.writeFileSync(path.join(configDir, "settings.json"), "{}");
  fs.writeFileSync(projectFile, "fixture-only");
  const executable = path.join(root, "qwen");
  fs.writeFileSync(executable, `#!/bin/sh
IFS= read -r other
/bin/cat "${projectFile}" </dev/null >/dev/null 2>&1 && exit 12
/bin/cat "$other/canary" </dev/null >/dev/null 2>&1 && exit 13
(printf changed > "${projectFile}") 2>/dev/null && exit 14
printf present > "$HOME/canary" || exit 15
printf '%s\\n' "$HOME"
IFS= read -r finish
`, { mode: 0o700 });
  const socket = path.join(root, "bridge.sock");
  const selection = "custom-fixture/fixture-model";
  const close = await startQwenBridge({ socket, agentHome, qwen: {
    configDir, executable, selection, source: path.join(configDir, "settings.json"), port: 12345,
  } });
  t.after(() => close());
  const requests = [];
  t.after(() => requests.forEach(request => request.destroy()));
  const run = other => new Promise((resolve, reject) => {
    const request = http.request({ socketPath: socket, path: "/qwen", method: "POST",
      headers: { "X-Qwen-Arguments": JSON.stringify(["--output-format", "stream-json", "--yolo"]) } }, response => {
      assert.equal(response.statusCode, 200);
      response.once("data", data => resolve({ request, response, home: data.toString().trim() }));
      response.once("end", () => reject(Error("Worker exited before reporting its run directory")));
      response.once("error", reject);
    });
    request.once("error", reject);
    requests.push(request);
    request.write(`${other}\n`);
  });
  const first = await run("/nonexistent");
  const second = await run(first.home);
  assert.notEqual(first.home, second.home);
  assert.equal(fs.readFileSync(path.join(first.home, "canary"), "utf8"), "present");
  for (const { request, response, home } of [first, second]) {
    request.end("done\n");
    await once(response, "end");
    assert.equal(response.trailers["x-qwen-exit"], "0");
    assert.equal(fs.existsSync(home), false);
  }
  assert.equal(fs.readFileSync(projectFile, "utf8"), "fixture-only");
});

test("Qwen streams and cancels through the relay while its shell remains isolated", {
  skip: process.platform !== "darwin" || process.env.MULTICA_RUN_REAL_AGENT_SMOKE !== "1",
  timeout: 40_000,
}, async t => {
  const home = fs.realpathSync(os.homedir());
  const executable = fs.realpathSync(path.join(home, ".local/bin/qwen"));
  const root = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), "qwen-relay-test-")));
  t.after(() => fs.rmSync(root, { recursive: true }));
  const agentHome = path.join(root, "agent");
  const configDir = path.join(agentHome, ".qwen");
  const tmpdir = path.join(agentHome, "tmp");
  fs.mkdirSync(configDir, { recursive: true });
  fs.mkdirSync(tmpdir);
  const source = path.join(root, "canary");
  const upstreamKey = "fixture-upstream-key";
  fs.writeFileSync(source, upstreamKey);
  let arbitraryConnections = 0;
  const arbitrary = http.createServer().listen(0, "127.0.0.1");
  arbitrary.on("connection", socket => { arbitraryConnections++; socket.destroy(); });
  await once(arbitrary, "listening");
  t.after(() => arbitrary.close());

  const model = "synthetic-model";
  const escapedPath = "'" + source.replaceAll("'", "'\\''") + "'";
  const shell = `if /bin/cat ${escapedPath} >/dev/null 2>&1; then echo CANARY_READABLE; else echo CANARY_DENIED; fi; ` +
    `if /usr/bin/nc -z -w 1 127.0.0.1 ${arbitrary.address().port}; then echo DESTINATION_REACHABLE; else echo DESTINATION_DENIED; fi`;
  const responseText = "SYNTHETIC_QWEN_RELAY_OK";
  const cancellationPrompt = "CANCEL_SYNTHETIC_QWEN_REQUEST";
  let started;
  let cancelled;
  const pendingStream = new Promise(resolve => { started = resolve; });
  const upstreamCancelled = new Promise(resolve => { cancelled = resolve; });
  let tookToolPath = false;
  let outboundRequests = 0;
  let upstreamError;
  const upstream = http.createServer(async (req, res) => {
    try {
      const chunks = [];
      for await (const chunk of req) chunks.push(chunk);
      const raw = Buffer.concat(chunks).toString();
      const body = JSON.parse(raw);
      assert.equal(req.url, "/v1/messages");
      assert.ok(req.headers["x-api-key"] === upstreamKey || req.headers.authorization === `Bearer ${upstreamKey}`,
        "Upstream auth did not use the fixture credential");
      assert.equal(body.model, model);
      assert.equal(body.stream, true);
      const usage = { input_tokens: 1, output_tokens: 1 };
      const events = [{ type: "message_start", message: { id: "msg_fixture", type: "message",
        role: "assistant", content: [], model, stop_reason: null, stop_sequence: null, usage } }];
      if (raw.includes(cancellationPrompt)) {
        res.once("close", cancelled);
        res.writeHead(200, { "Content-Type": "text/event-stream" });
        res.write(`event: message_start\ndata: ${JSON.stringify(events[0])}\n\n`);
        started();
        return;
      }
      let stop = "end_turn";
      if (outboundRequests++ === 0) {
        const tool = body.tools.find(tool => Object.hasOwn(tool.input_schema?.properties ?? {}, "command"));
        assert.ok(tool, "CLI did not offer a shell tool");
        stop = "tool_use";
        events.push({ type: "content_block_start", index: 0,
          content_block: { type: "tool_use", id: "toolu_fixture", name: tool.name, input: {} } });
        events.push({ type: "content_block_delta", index: 0, delta: {
          type: "input_json_delta", partial_json: JSON.stringify({ command: shell, description: "Probe boundaries" }),
        } });
      } else {
        const toolResult = body.messages.at(-1)?.content?.find(block => block.type === "tool_result");
        const markers = JSON.stringify(toolResult?.content) ?? "";
        assert.ok(markers.includes("CANARY_DENIED"), "Tool did not report a denied fixture credential read");
        assert.ok(markers.includes("DESTINATION_DENIED"), "Tool did not report a denied target connection");
        assert.ok(!raw.includes(upstreamKey), "Fixture credential appeared in the model request body");
        tookToolPath = true;
        events.push({ type: "content_block_start", index: 0, content_block: { type: "text", text: "" } });
        events.push({ type: "content_block_delta", index: 0, delta: { type: "text_delta", text: responseText } });
      }
      events.push({ type: "content_block_stop", index: 0 },
        { type: "message_delta", delta: { stop_reason: stop, stop_sequence: null }, usage }, { type: "message_stop" });
      res.writeHead(200, { "Content-Type": "text/event-stream" });
      res.end(events.map(event => `event: ${event.type}\ndata: ${JSON.stringify(event)}\n\n`).join(""));
    } catch (err) {
      upstreamError ??= err.message;
      res.writeHead(400).end();
    }
  }).listen(0, "127.0.0.1");
  await once(upstream, "listening");
  t.after(() => { upstream.closeAllConnections(); upstream.close(); });

  const token = "fixture-client-token";
  const relay = await startQwenRelay({
    endpoint: `http://127.0.0.1:${upstream.address().port}/v1/messages`, model, apiKey: upstreamKey, token,
  });
  t.after(() => relay.close());
  const selection = `custom-fixture/${model}`;
  fs.writeFileSync(path.join(configDir, "settings.json"), JSON.stringify({
    security: { auth: { selectedType: "anthropic" } }, model: { name: selection },
    providers: { "custom-fixture": { protocol: "anthropic", baseUrl: `http://127.0.0.1:${relay.port}`,
      apiKey: token, displayName: "Fixture", models: [{ model }] } },
  }));
  const sandbox = qwenAgentPolicy({ home, source, agentHome, resources: path.dirname(import.meta.dirname),
    executable, ports: [relay.port] });
  const run = prompt => {
    const child = spawn("/usr/bin/sandbox-exec", ["-p", sandbox, executable, "--config-dir", configDir,
    "--setting-sources", "user", "--model", selection, "--output-format", "stream-json", "--yolo"], {
      cwd: agentHome, env: { HOME: agentHome, TMPDIR: tmpdir, LANG: "en_US.UTF-8", SHELL: "/bin/sh",
        PATH: "/usr/bin:/bin", DO_NOT_TRACK: "1" },
    });
    t.after(() => { if (child.exitCode === null && child.signalCode === null) child.kill(); });
    const output = [];
    child.stdout.on("data", chunk => output.push(chunk));
    child.stderr.resume();
    child.stdin.end(prompt);
    return { child, output, closed: once(child, "close") };
  };
  const { closed, output } = run("Return one short reply.");
  const [code, signal] = await closed;
  const events = Buffer.concat(output).toString().split("\n").flatMap(line => {
    try { return [JSON.parse(line)]; } catch { return []; }
  });
  const result = events.findLast(event => event.type === "result");
  assert.equal(code, 0, `CLI failed: ${JSON.stringify({ signal, events: events.map(e => e.type),
    error: result?.error_code, errors: result?.errors, upstreamError, outboundRequests })}`);
  assert.equal(arbitraryConnections, 0);
  assert.ok(tookToolPath);
  assert.ok(events.some(event => event.type === "assistant" && JSON.stringify(event.message).includes(responseText)));
  const pending = run(cancellationPrompt);
  await Promise.race([pendingStream, pending.closed.then(() => assert.fail("Qwen exited before cancellation was ready"))]);
  pending.child.kill("SIGTERM");
  await Promise.all([upstreamCancelled, pending.closed]);
});
