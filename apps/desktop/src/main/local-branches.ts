import { ipcMain } from "electron";
import { execFile } from "child_process";
import { isAbsolute } from "path";
import { resolveCliBinary } from "./daemon-manager";

// The branches a folder received, and merging one of them, are facts about this
// machine: the repository is the only source of truth, and the server never sees
// it. The renderer therefore asks the main process, which runs the bundled
// `multica` CLI — the same command a member can run in a terminal — instead of
// growing a second, divergent copy of the git logic in TypeScript.
//
// Nothing here holds state: every call is one short-lived process.

const LIST_TIMEOUT_MS = 30_000;
// A merge waits for the folder lock (up to 5s), runs git, and reports. Five
// minutes covers a large repository without leaving the click hanging forever.
const MERGE_TIMEOUT_MS = 5 * 60_000;

export interface LocalBranch {
  branch: string;
  state: "pending" | "merged" | "missing" | "unknown";
  merged_into?: string;
  commit?: string;
  delivered_at?: string;
  files?: { path: string; status: string }[];
  files_total?: number;
  additions?: number;
  deletions?: number;
}

export interface LocalBranchListResult {
  ok: boolean;
  branches: LocalBranch[];
  error?: string;
}

export interface LocalBranchMergeResult {
  ok: boolean;
  reason?: string;
  message?: string;
  /** Every untracked file in the way; `message` names only the first few. */
  paths?: string[];
  commit?: string;
  error?: string;
}

export function setupLocalBranches(): void {
  ipcMain.handle("local-branches:list", (_event, path: unknown) => {
    if (!isFolderArgument(path)) return { ok: false, branches: [], error: "invalid folder" };
    return runBranchCli<LocalBranchListResult>(["list", "--path", path, "--output", "json"], LIST_TIMEOUT_MS, {
      ok: false,
      branches: [],
    });
  });

  ipcMain.handle("local-branches:merge", (_event, path: unknown, branch: unknown) => {
    if (!isFolderArgument(path) || !isBranchArgument(branch)) {
      return { ok: false, reason: "invalid_request", error: "invalid folder or branch" };
    }
    return runBranchCli<LocalBranchMergeResult>(
      ["merge", "--path", path, "--branch", branch, "--output", "json"],
      MERGE_TIMEOUT_MS,
      { ok: false },
    );
  });
}

/**
 * The CLI has to be told which folder to look at, so anything that is not an
 * absolute path is refused before a process starts. The branch is a ref name;
 * one that starts with a dash would be read as a flag.
 */
function isFolderArgument(value: unknown): value is string {
  return typeof value === "string" && value.length > 0 && isAbsolute(value) && !value.startsWith("-");
}

function isBranchArgument(value: unknown): value is string {
  if (typeof value !== "string") return false;
  if (value.length === 0 || value.length > 512 || value.startsWith("-")) return false;
  return !/[\s\0]/.test(value);
}

async function runBranchCli<T>(args: string[], timeout: number, fallback: T): Promise<T> {
  const bin = await resolveCliBinary();
  if (!bin) {
    return { ...fallback, error: "the multica CLI is not available" } as T;
  }

  return new Promise<T>((resolve) => {
    execFile(bin, ["branch", ...args], { timeout, maxBuffer: 4 * 1024 * 1024 }, (err, stdout) => {
      // A failed merge still prints its full answer on stdout and exits
      // non-zero, so parse first and only fall back to the error.
      const parsed = parseJson<T>(stdout);
      if (parsed) {
        resolve(parsed);
        return;
      }
      const message = err instanceof Error ? err.message : String(err ?? "no output");
      resolve({ ...fallback, error: message } as T);
    });
  });
}

function parseJson<T>(stdout: string): T | null {
  const text = stdout.trim();
  if (!text.startsWith("{")) return null;
  try {
    return JSON.parse(text) as T;
  } catch {
    return null;
  }
}
