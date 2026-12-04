import { timingSafeEqual } from "node:crypto";
import http from "node:http";
import { Readable } from "node:stream";
import { pipeline } from "node:stream/promises";

const MAX_REQUEST_BYTES = 4 * 1024 * 1024;
const MESSAGES = "/v1/messages";
const INFERENCE_FIELDS = new Set([
  "model", "stream", "messages", "max_tokens", "temperature", "top_p", "top_k", "system",
  "tools", "tool_choice", "stop_sequences", "metadata", "thinking", "output_config",
]);

function localContent(content, allowToolResult = true) {
  return typeof content === "string" || (Array.isArray(content) && content.every(block => {
    if (!block) return false;
    switch (block.type) {
      case "text":
      case "thinking":
      case "redacted_thinking":
      case "tool_use":
        return true;
      case "tool_result":
        return allowToolResult && (block.content === undefined || localContent(block.content, false));
      case "image":
      case "document":
        return ["base64", "text"].includes(block.source?.type);
      default:
        return false;
    }
  }));
}

function matchesToken(value, token) {
  return typeof value === "string" && Buffer.byteLength(value) === token.length &&
    timingSafeEqual(Buffer.from(value), Buffer.from(token));
}

export function modelEndpoint(baseUrl) {
  const url = new URL(baseUrl);
  if (url.protocol !== "https:" || url.username || url.password || url.search || url.hash) {
    throw Error("Qwen model endpoint must be HTTPS without embedded credentials, query, or fragment");
  }
  url.pathname = url.pathname.replace(/\/+$/, "") + MESSAGES;
  return url.href;
}

export async function startQwenRelay({ endpoint, model, apiKey, token, forward = fetch }) {
  const requests = new Set();
  const server = http.createServer(async (req, res) => {
    const reject = (status, message) => {
      res.writeHead(status, { "Content-Type": "application/json", "Connection": "close" });
      res.end(JSON.stringify({ type: "error", error: { type: "relay_error", message } }));
    };
    if (req.method !== "POST" || req.url !== MESSAGES) return reject(404, "Unsupported inference route");
    const bearer = req.headers.authorization?.startsWith("Bearer ") ? req.headers.authorization.slice(7) : undefined;
    const useAPIKey = matchesToken(req.headers["x-api-key"], token);
    if (!useAPIKey && !matchesToken(bearer, token)) {
      return reject(401, "Invalid relay token");
    }
    if (!/^application\/json(?:\s*;|$)/i.test(req.headers["content-type"] ?? "")) {
      return reject(415, "Expected a JSON inference request");
    }
    if (requests.size >= 2) return reject(429, "Too many pending inference requests");

    const abort = new AbortController();
    requests.add(abort);
    res.once("close", () => abort.abort());
    const timer = setTimeout(() => abort.abort(), 180_000);
    try {
      const chunks = [];
      let length = 0;
      for await (const chunk of req.iterator({ destroyOnReturn: false })) {
        length += chunk.length;
        if (length > MAX_REQUEST_BYTES) return reject(413, "Inference request is too large");
        chunks.push(chunk);
      }
      let body;
      try {
        body = JSON.parse(Buffer.concat(chunks).toString());
      } catch {
        return reject(400, "Invalid inference JSON");
      }
      if (body?.model !== model || body.stream !== true ||
          !Object.keys(body).every(key => INFERENCE_FIELDS.has(key)) ||
          !Array.isArray(body.messages) || !body.messages.every(message => localContent(message?.content)) ||
          (body.system !== undefined && !localContent(body.system, false)) ||
          (body.tools !== undefined && (!Array.isArray(body.tools) || !body.tools.every(tool =>
            tool && (tool.type === undefined || tool.type === "custom") && typeof tool.name === "string")))) {
        return reject(400, "Only streaming requests for the configured model are allowed");
      }

      const upstream = await forward(endpoint, {
        method: "POST",
        redirect: "manual",
        signal: abort.signal,
        headers: {
          "Content-Type": "application/json",
          "Anthropic-Version": "2023-06-01",
          ...(useAPIKey ? { "x-api-key": apiKey } : { Authorization: `Bearer ${apiKey}` }),
        },
        body: JSON.stringify(body),
      });
      if (upstream.status !== 200 || !upstream.body ||
          !/^text\/event-stream(?:\s*;|$)/i.test(upstream.headers.get("content-type") ?? "")) {
        await upstream.body?.cancel();
        return reject(502, "Configured model service did not start an inference stream");
      }
      res.writeHead(200, { "Content-Type": "text/event-stream", "Cache-Control": "no-store" });
      res.flushHeaders();
      await pipeline(Readable.fromWeb(upstream.body), res);
    } catch {
      if (!res.headersSent && !res.destroyed) reject(502, "Configured model service is unavailable");
      else res.destroy();
    } finally {
      clearTimeout(timer);
      requests.delete(abort);
    }
  });
  server.requestTimeout = 15_000;
  server.headersTimeout = 5_000;
  await new Promise((resolve, reject) => {
    server.once("error", reject).listen(0, "127.0.0.1", resolve);
  });
  return {
    port: server.address().port,
    close() {
      for (const abort of requests) abort.abort();
      server.closeAllConnections();
      server.close();
    },
  };
}
