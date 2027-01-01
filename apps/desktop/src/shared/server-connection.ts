import { deriveAppUrl, normalizeHttpUrl } from "./runtime-config";

export const SERVER_TEST_CHANNEL = "server:test";
export const SERVER_SELECT_CHANNEL = "server:select";

export type ServerTestFailure =
  | "invalid_url"
  | "timeout"
  | "unreachable"
  | "certificate"
  | "not_multica";

export type ServerTestResult =
  | {
      ok: true;
      apiUrl: string;
      appUrl: string;
      /** False when `appUrl` is a guess the person should confirm. */
      appUrlCertain: boolean;
    }
  | { ok: false; reason: ServerTestFailure };

export type ServerSelection =
  | { kind: "cloud" }
  | { kind: "custom"; apiUrl: string; appUrl: string };

export type ServerSelectResult =
  | { ok: true }
  | { ok: false; reason: "invalid_url" | "invalid_app_url" | "save_failed" };

/**
 * Reads an address the way people type one. Without a scheme, hosts on this
 * machine or a private network get `http`, everything else `https`. Returns
 * null when it cannot be a server address.
 */
export function parseServerAddress(input: string): string | null {
  const value = input.trim();
  if (!value) return null;
  try {
    const hasScheme = /^[a-z][a-z\d+.-]*:\/\//i.test(value);
    let url = new URL(hasScheme ? value : `http://${value}`);
    if (!hasScheme && !isPrivateHost(url.hostname)) {
      url = new URL(`https://${value}`);
    }
    if (url.username || url.password) return null;
    return normalizeHttpUrl(url.toString(), "server address");
  } catch {
    return null;
  }
}

export function isLoopbackHost(hostname: string): boolean {
  return (
    hostname === "localhost" ||
    hostname.endsWith(".localhost") ||
    hostname === "[::1]" ||
    /^127\.\d+\.\d+\.\d+$/.test(hostname)
  );
}

function isPrivateHost(hostname: string): boolean {
  if (isLoopbackHost(hostname)) return true;
  if (hostname.startsWith("[")) return /^\[(f[cd]|fe[89ab])/i.test(hostname);
  if (!hostname.includes(".")) return true;
  if (/\.(local|lan|internal|home\.arpa)$/i.test(hostname)) return true;
  if (!/^\d+\.\d+\.\d+\.\d+$/.test(hostname)) return false;
  const [a = 0, b = 0] = hostname.split(".").map(Number);
  return (
    a === 10 ||
    (a === 172 && b >= 16 && b <= 31) ||
    (a === 192 && b === 168) ||
    (a === 169 && b === 254) ||
    (a === 100 && b >= 64 && b <= 127)
  );
}

/**
 * Picks the web app address for a server from what its public config
 * announces. A server set up on its own machine announces `localhost`, which
 * means something else on any other computer: keep its port, but point it at
 * the host that was actually reached, and ask for confirmation.
 */
export function resolveServerAppUrl(
  apiUrl: string,
  announced: unknown,
): { appUrl: string; appUrlCertain: boolean } {
  const reported =
    typeof announced === "string" ? parseServerAddress(announced) : null;
  if (!reported) return { appUrl: deriveAppUrl(apiUrl), appUrlCertain: false };

  const app = new URL(reported);
  const api = new URL(apiUrl);
  if (isLoopbackHost(app.hostname) && !isLoopbackHost(api.hostname)) {
    app.hostname = api.hostname;
    return {
      appUrl: normalizeHttpUrl(app.toString(), "appUrl"),
      appUrlCertain: false,
    };
  }
  return { appUrl: reported, appUrlCertain: true };
}
