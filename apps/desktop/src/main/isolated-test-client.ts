import { randomBytes, timingSafeEqual } from "node:crypto";
import { createServer } from "node:http";
import { ipcMain } from "electron";
import { openExternalSafely } from "./external-url";

/**
 * Cloud already supports loopback handoff for the CLI. The test client uses
 * that route so it can sign in without claiming the installed app's protocol.
 */
export async function startIsolatedTestLogin(appUrl: string, accept: (token: string) => void) {
  const state = randomBytes(24).toString("hex");
  const server = createServer((request, response) => {
    const url = URL.parse(request.url ?? "/", "http://127.0.0.1");
    const received = Buffer.from(url?.searchParams.get("state") ?? "");
    const token = url?.searchParams.get("token");
    if (
      request.method !== "GET" || url?.pathname !== "/callback" || !token ||
      received.length !== state.length || !timingSafeEqual(received, Buffer.from(state))
    ) {
      response.writeHead(400).end("Invalid sign-in callback.");
      return;
    }
    response.writeHead(200, { "Content-Type": "text/plain; charset=utf-8", "Cache-Control": "no-store" });
    response.end("Signed in to Multica Questions. You can close this tab.");
    clearTimeout(expiry);
    server.close();
    accept(token);
  });
  const expiry = setTimeout(() => server.close(), 5 * 60_000);
  try {
    await new Promise<void>((resolve, reject) => {
      server.once("error", reject);
      server.listen(0, "127.0.0.1", resolve);
    });
    const address = server.address();
    if (!address || typeof address === "string") throw new Error("Missing sign-in callback port.");
    const login = new URL(`${appUrl}/login`);
    login.searchParams.set("cli_callback", `http://127.0.0.1:${address.port}/callback`);
    login.searchParams.set("cli_state", state);
    await openExternalSafely(login.toString());
  } catch (error) {
    clearTimeout(expiry);
    server.close();
    throw error;
  }
}

export function setupIsolatedTestDaemon(): void {
  const prefs = { autoStart: false, autoStop: false };
  const disabled = () => ({ success: false, error: "Local daemon disabled in the test client." });
  for (const channel of ["set-target-api-url", "sync-token", "auto-start", "clear-token", "retry-install"]) {
    ipcMain.handle(`daemon:${channel}`, () => undefined);
  }
  for (const channel of ["start", "restart", "reauthenticate", "focus-environment", "open-log-file"]) {
    ipcMain.handle(`daemon:${channel}`, disabled);
  }
  ipcMain.handle("daemon:stop", () => ({ success: true }));
  ipcMain.handle("daemon:get-status", () => ({ state: "stopped" }));
  ipcMain.handle("daemon:get-host-name", () => "");
  ipcMain.handle("daemon:is-cli-installed", () => false);
  ipcMain.handle("daemon:get-prefs", () => prefs);
  ipcMain.handle("daemon:set-prefs", () => prefs);
  ipcMain.handle("daemon:probe-runtimes", () => { throw new Error(disabled().error); });
}
