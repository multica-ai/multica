import http from "node:http";

const socketPath = process.env.MULTICA_QWEN_BRIDGE;
if (!socketPath) {
  console.error("Qwen bridge is not available");
  process.exit(1);
}
const args = process.argv.slice(2);
const request = http.request({ socketPath, path: "/qwen", method: "POST",
  headers: { "X-Qwen-Arguments": JSON.stringify(args) } }, response => {
  response.pipe(response.statusCode === 200 ? process.stdout : process.stderr);
  response.once("end", () => {
    process.exitCode = response.statusCode === 200 ? Number(response.trailers["x-qwen-exit"] ?? 1) : 1;
  });
  response.once("error", () => { process.exitCode = 1; });
});
request.once("error", () => {
  console.error("Qwen bridge disconnected");
  process.exitCode = 1;
});
if (args.length === 1) request.end();
else process.stdin.pipe(request);
for (const signal of ["SIGINT", "SIGTERM"]) process.once(signal, () => request.destroy());
