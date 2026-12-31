import http from "node:http";
import { readFileSync } from "node:fs";
import { dirname, extname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { filterFeedback, getFacets, loadFeedback } from "./src/filter.mjs";

const __dirname = dirname(fileURLToPath(import.meta.url));
const PUBLIC_DIR = join(__dirname, "public");

const CONTENT_TYPES = {
  ".html": "text/html; charset=utf-8",
  ".css": "text/css; charset=utf-8",
  ".js": "application/javascript; charset=utf-8",
  ".json": "application/json; charset=utf-8",
};

export function createApp({ items = loadFeedback() } = {}) {
  return http.createServer((req, res) => {
    const url = new URL(req.url ?? "/", "http://127.0.0.1");

    if (req.method === "GET" && url.pathname === "/api/feedback") {
      const filters = {
        status: url.searchParams.get("status") ?? "",
        category: url.searchParams.get("category") ?? "",
        q: url.searchParams.get("q") ?? "",
      };
      const filtered = filterFeedback(items, filters);
      res.writeHead(200, { "Content-Type": "application/json; charset=utf-8" });
      res.end(
        JSON.stringify({
          total: items.length,
          filteredCount: filtered.length,
          filters,
          facets: getFacets(items),
          items: filtered,
        }),
      );
      return;
    }

    if (req.method === "GET") {
      const requested = url.pathname === "/" ? "/index.html" : url.pathname;
      const safeName = requested.replace(/^\/+/, "");
      if (safeName.includes("..") || safeName.includes("/")) {
        res.writeHead(404, { "Content-Type": "text/plain; charset=utf-8" });
        res.end("Not found");
        return;
      }
      const filePath = join(PUBLIC_DIR, safeName);
      try {
        const body = readFileSync(filePath);
        const type = CONTENT_TYPES[extname(filePath)] ?? "application/octet-stream";
        res.writeHead(200, { "Content-Type": type });
        res.end(body);
        return;
      } catch {
        res.writeHead(404, { "Content-Type": "text/plain; charset=utf-8" });
        res.end("Not found");
        return;
      }
    }

    res.writeHead(405, { "Content-Type": "text/plain; charset=utf-8" });
    res.end("Method not allowed");
  });
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const port = Number(process.env.PORT ?? 4173);
  const host = process.env.HOST ?? "127.0.0.1";
  const server = createApp();
  server.listen(port, host, () => {
    console.log(`Beacon Feedback listening on http://${host}:${port}`);
  });
}
