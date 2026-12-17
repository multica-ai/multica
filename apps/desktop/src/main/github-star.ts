import { execFile } from "child_process";
import { ipcMain } from "electron";
import { promisify } from "util";
import { daemonSpawnEnv } from "./daemon-spawn-env";
import {
  GITHUB_STAR_CHECK_CHANNEL,
  GITHUB_STAR_STAR_CHANNEL,
  type GithubStarActionResult,
  type GithubStarCheckResult,
  type GithubStarStatus,
} from "../shared/github-star";

const execFileAsync = promisify(execFile);

// Hardcoded target repository. IPC handlers accept no repository parameter so
// the bridge can never be repurposed into an arbitrary GitHub write primitive.
export const MULTICA_GITHUB_REPO = "multica-ai/multica";

const GH_TIMEOUT_MS = 15_000;
const CHECK_CACHE_TTL_MS = 10 * 60_000;
const CHECK_FAILURE_CACHE_TTL_MS = 60_000;

export interface ExecGhResult {
  stdout: string;
  stderr: string;
}

export type ExecGhFn = (
  file: string,
  args: readonly string[],
  options: {
    env: NodeJS.ProcessEnv;
    timeout: number;
    windowsHide: boolean;
  },
) => Promise<ExecGhResult>;

export function buildNonInteractiveGhEnv(
  baseEnv: NodeJS.ProcessEnv = process.env,
): NodeJS.ProcessEnv {
  const clean = daemonSpawnEnv(baseEnv);
  return {
    ...clean,
    GH_PROMPT_DISABLED: "1",
    GH_NO_UPDATE_NOTIFIER: "1",
    GH_NO_EXTENSION_UPDATE_NOTIFIER: "1",
    GH_SPINNER_DISABLED: "1",
    GH_PAGER: "",
    NO_COLOR: "1",
    CLICOLOR_FORCE: "0",
    GH_FORCE_TTY: "",
    GH_DEBUG: "",
    GH_TELEMETRY: clean.GH_TELEMETRY ?? "false",
  };
}

function isCommandNotFound(err: unknown): boolean {
  if (!err || typeof err !== "object") return false;
  const code = (err as NodeJS.ErrnoException).code;
  return code === "ENOENT";
}

function extractErrorText(err: unknown): string {
  if (!err || typeof err !== "object") return String(err ?? "");
  const e = err as { message?: unknown; stdout?: unknown; stderr?: unknown };
  return [e.message, e.stdout, e.stderr]
    .filter((part): part is string => typeof part === "string" && part.length > 0)
    .join("\n");
}

const defaultExecGh: ExecGhFn = async (file, args, options) => {
  const { stdout, stderr } = await execFileAsync(file, [...args], {
    encoding: "utf-8",
    env: options.env,
    timeout: options.timeout,
    windowsHide: options.windowsHide,
  });
  return { stdout: stdout ?? "", stderr: stderr ?? "" };
};

export interface GithubStarService {
  check(): Promise<GithubStarCheckResult>;
  star(): Promise<GithubStarActionResult>;
}

export function createGithubStarService(deps?: {
  exec?: ExecGhFn;
  platform?: NodeJS.Platform;
  env?: () => NodeJS.ProcessEnv;
  now?: () => number;
}): GithubStarService {
  const exec = deps?.exec ?? defaultExecGh;
  const platform = deps?.platform ?? process.platform;
  const getEnv = deps?.env ?? (() => process.env);
  const now = deps?.now ?? (() => Date.now());

  let cached: { status: GithubStarStatus; expiresAt: number } | null = null;
  let inFlightCheck: Promise<GithubStarCheckResult> | null = null;
  let inFlightStar: Promise<GithubStarActionResult> | null = null;
  let generation = 0;

  async function runCheck(): Promise<GithubStarStatus> {
    const env = buildNonInteractiveGhEnv(getEnv());
    try {
      const { stdout, stderr } = await exec(
        "gh",
        ["api", "--include", `user/starred/${MULTICA_GITHUB_REPO}`],
        { env, timeout: GH_TIMEOUT_MS, windowsHide: true },
      );
      const response = `${stdout}\n${stderr}`;
      if (/HTTP\/\S+\s+(?:200|204)\b/.test(response)) {
        return "starred";
      }
      return "unavailable";
    } catch (err) {
      const text = extractErrorText(err);
      // Only a confirmed HTTP 404 proves the active gh account has not starred
      // the repo. Auth failures (401), bot/installation tokens (403), rate
      // limits, timeouts, and missing gh all stay "unavailable".
      if (/\bHTTP\s+404\b|HTTP\/\S+\s+404\b/.test(text)) {
        return "not_starred";
      }
      return "unavailable";
    }
  }

  async function check(): Promise<GithubStarCheckResult> {
    if (cached && cached.expiresAt > now()) {
      return { status: cached.status };
    }
    if (inFlightCheck) {
      return inFlightCheck;
    }
    const checkGeneration = generation;
    inFlightCheck = runCheck()
      .then((status) => {
        if (generation !== checkGeneration) {
          return { status: cached?.status ?? status };
        }
        const ttl = status === "unavailable" ? CHECK_FAILURE_CACHE_TTL_MS : CHECK_CACHE_TTL_MS;
        cached = { status, expiresAt: now() + ttl };
        return { status };
      })
      .finally(() => {
        inFlightCheck = null;
      });
    return inFlightCheck;
  }

  async function runStar(): Promise<boolean> {
    const env = buildNonInteractiveGhEnv(getEnv());
    const args = ["api", "-X", "PUT", `user/starred/${MULTICA_GITHUB_REPO}`] as const;
    try {
      await exec("gh", args, { env, timeout: GH_TIMEOUT_MS, windowsHide: true });
      return true;
    } catch (err) {
      if (platform === "win32" && isCommandNotFound(err)) {
        try {
          await exec("wsl.exe", ["--", "gh", ...args], {
            env,
            timeout: GH_TIMEOUT_MS,
            windowsHide: true,
          });
          return true;
        } catch {
          return false;
        }
      }
      return false;
    }
  }

  async function star(): Promise<GithubStarActionResult> {
    if (inFlightStar) {
      return inFlightStar;
    }
    inFlightStar = runStar()
      .then((ok) => {
        if (ok) {
          generation += 1;
          cached = { status: "starred", expiresAt: now() + CHECK_CACHE_TTL_MS };
        }
        return { ok };
      })
      .finally(() => {
        inFlightStar = null;
      });
    return inFlightStar;
  }

  return { check, star };
}

export function setupGithubStar(): void {
  const service = createGithubStarService();
  ipcMain.handle(GITHUB_STAR_CHECK_CHANNEL, () => service.check());
  ipcMain.handle(GITHUB_STAR_STAR_CHANNEL, () => service.star());
}
