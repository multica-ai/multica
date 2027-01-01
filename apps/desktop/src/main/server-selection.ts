import { mkdir, rename, rm, writeFile } from "fs/promises";
import { dirname } from "path";
import {
  DEFAULT_RUNTIME_CONFIG,
  deriveWsUrl,
  type RuntimeConfig,
} from "../shared/runtime-config";
import {
  parseServerAddress,
  resolveServerAppUrl,
  type ServerSelectResult,
  type ServerTestFailure,
  type ServerTestResult,
} from "../shared/server-connection";

const SERVER_TEST_TIMEOUT_MS = 5_000;
const CONFIG_PATH = "/api/config";

type Fetch = (url: string, init: RequestInit) => Promise<Response>;

/**
 * Checks that a Multica server answers at an address, using the public config
 * the sign-in page itself reads. Sends no credentials.
 */
export async function testServer(
  address: unknown,
  fetch: Fetch,
  timeoutMs = SERVER_TEST_TIMEOUT_MS,
): Promise<ServerTestResult> {
  const requested =
    typeof address === "string" ? parseServerAddress(address) : null;
  if (!requested) return { ok: false, reason: "invalid_url" };

  let response: Response;
  let body: unknown;
  try {
    response = await fetch(`${requested}${CONFIG_PATH}`, {
      credentials: "omit",
      cache: "no-store",
      signal: AbortSignal.timeout(timeoutMs),
    });
    if (response.status >= 500) return { ok: false, reason: "unreachable" };
    body = parseJson(await response.text());
  } catch (err) {
    return { ok: false, reason: classifyFetchError(err) };
  }

  if (!response.ok || !isMulticaConfig(body)) {
    return { ok: false, reason: "not_multica" };
  }

  // Follow a redirect (http to https, say) once here, so sign-in requests go
  // straight to the address that really serves the API.
  const apiUrl =
    (response.url.endsWith(CONFIG_PATH) &&
      parseServerAddress(response.url.slice(0, -CONFIG_PATH.length))) ||
    requested;
  return { ok: true, apiUrl, ...resolveServerAppUrl(apiUrl, body.daemon_app_url) };
}

/**
 * Applies a server choice. `configPath` is null in development, where
 * desktop.json is not read: the choice then lasts until the app quits.
 */
export async function selectServer(
  selection: unknown,
  options: {
    current: RuntimeConfig | null;
    configPath: string | null;
    apply: (config: RuntimeConfig) => void;
  },
): Promise<ServerSelectResult> {
  const { current, configPath, apply } = options;
  const { kind, apiUrl: rawApiUrl, appUrl: rawAppUrl } = (selection ?? {}) as Record<
    string,
    unknown
  >;

  if (kind === "cloud") {
    try {
      if (configPath) await rm(configPath, { force: true });
    } catch {
      return { ok: false, reason: "save_failed" };
    }
    apply({ ...DEFAULT_RUNTIME_CONFIG });
    return { ok: true };
  }

  const apiUrl =
    kind === "custom" && typeof rawApiUrl === "string"
      ? parseServerAddress(rawApiUrl)
      : null;
  if (!apiUrl) return { ok: false, reason: "invalid_url" };
  const appUrl =
    typeof rawAppUrl === "string" ? parseServerAddress(rawAppUrl) : null;
  if (!appUrl) return { ok: false, reason: "invalid_app_url" };

  // A hand-written wsUrl still belongs to the server it was written for.
  const wsUrl =
    current?.apiUrl === apiUrl ? current.wsUrl : deriveWsUrl(apiUrl);
  const config: RuntimeConfig = { schemaVersion: 1, apiUrl, wsUrl, appUrl };
  try {
    if (configPath) await writeConfig(configPath, config);
  } catch {
    return { ok: false, reason: "save_failed" };
  }
  apply(config);
  return { ok: true };
}

async function writeConfig(path: string, config: RuntimeConfig): Promise<void> {
  await mkdir(dirname(path), { recursive: true });
  const temporaryPath = `${path}.tmp`;
  await writeFile(temporaryPath, `${JSON.stringify(config, null, 2)}\n`, "utf-8");
  await rename(temporaryPath, path);
}

function parseJson(text: string): unknown {
  try {
    return JSON.parse(text);
  } catch {
    return null;
  }
}

// `allow_signup` is always present, unlike most fields, which are omitted when
// empty or off.
function isMulticaConfig(body: unknown): body is { daemon_app_url?: unknown } {
  return (
    typeof body === "object" &&
    body !== null &&
    typeof (body as { allow_signup?: unknown }).allow_signup === "boolean"
  );
}

function classifyFetchError(err: unknown): ServerTestFailure {
  if (!(err instanceof Error)) return "unreachable";
  if (err.name === "TimeoutError" || err.name === "AbortError") return "timeout";
  if (/ERR_(CERT|SSL)_/.test(err.message)) return "certificate";
  if (/ERR_(CONNECTION_)?TIMED_OUT/.test(err.message)) return "timeout";
  return "unreachable";
}
