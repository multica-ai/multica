// Opt-in first run only. Keep both loopback bindings until the file is
// written so the OS cannot choose the same port for both services.
import { once } from "node:events";
import { readFileSync, writeFileSync } from "node:fs";
import { createServer } from "node:net";

async function bind(port) {
  const server = createServer().listen(port, "127.0.0.1");
  await once(server, "listening");
  server.unref();
  return server.address().port;
}

let env = readFileSync(".env.example", "utf8");
for (const key of ["PORT", "FRONTEND_PORT"]) {
  const setting = new RegExp("^" + key + "=([0-9]+)$", "m");
  const match = env.match(setting);
  if (!match) throw new Error("Missing numeric " + key + " in .env.example");
  try {
    await bind(Number(match[1]));
  } catch (error) {
    if (error.code !== "EADDRINUSE") throw error;
    const port = await bind(0);
    env = env.replace(setting, key + "=" + port);
    console.log(key + " " + match[1] + " is busy; using " + port);
  }
}
writeFileSync(".env", env, { flag: "wx" });
