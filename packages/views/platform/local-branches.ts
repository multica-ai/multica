// Desktop-only helpers for the branches a local folder received.
//
// The repository is on this machine, so the answer comes from the bundled
// `multica` CLI through the main process — never from the server. On web there is
// no filesystem and no git, so these degrade to "not supported" and the caller
// hides the affordance instead of showing an empty state that looks like work.

export type LocalBranchState = "pending" | "merged" | "missing" | "unknown";

/** One file the branch touches, as git names it. */
export interface LocalBranchFile {
  path: string;
  /** "added" | "modified" | "deleted" | "renamed" | "other". */
  status: string;
}

export interface LocalBranch {
  branch: string;
  state: LocalBranchState;
  merged_into?: string;
  commit?: string;
  delivered_at?: string;
  /** What merging would bring in, against the branch it would land in. */
  files?: LocalBranchFile[];
  files_total?: number;
  additions?: number;
  deletions?: number;
}

export type LocalBranchesResult =
  | { ok: true; branches: LocalBranch[] }
  | { ok: false; branches: []; reason: "unsupported" | "failed"; error?: string };

/** Same vocabulary the CLI reports; the UI translates each one. */
export type LocalBranchMergeReason =
  | "merged"
  | "already_merged"
  /** The branch is in, but the member's uncommitted edits were left conflicted. */
  | "merged_stash_conflict"
  /** The branch is in after clearing untracked copies identical to its own. */
  | "merged_cleaned_untracked"
  | "detached_head"
  | "conflict"
  /** Untracked files in the folder would be overwritten; nothing was touched. */
  | "untracked_conflict"
  | "branch_missing"
  | "busy"
  | "rollback_failed"
  | "git_error"
  | "path_unavailable"
  | "invalid_request";

export type LocalBranchMergeResult =
  /** `message` names the files whose uncommitted edits the merge could not reapply. */
  | { ok: true; reason: string; commit?: string; message?: string }
  | {
      ok: false;
      reason: LocalBranchMergeReason | string;
      message?: string;
      /** Every untracked file in the way; `message` names only the first few. */
      paths?: string[];
      error?: string;
    };

interface DesktopLocalBranchesAPI {
  listLocalBranches?: (path: string) => Promise<{ ok: boolean; branches: LocalBranch[]; error?: string }>;
  mergeLocalBranch?: (
    path: string,
    branch: string,
  ) => Promise<{
    ok: boolean;
    reason?: string;
    message?: string;
    paths?: string[];
    commit?: string;
    error?: string;
  }>;
}

function api(): DesktopLocalBranchesAPI | undefined {
  if (typeof window === "undefined") return undefined;
  return (window as unknown as { desktopAPI?: DesktopLocalBranchesAPI }).desktopAPI;
}

/**
 * Whether this shell can inspect folders at all. Callers use it to decide
 * between rendering the merge affordance and rendering nothing.
 */
export function canInspectLocalBranches(): boolean {
  return typeof api()?.listLocalBranches === "function";
}

export async function listLocalBranches(path: string): Promise<LocalBranchesResult> {
  const call = api()?.listLocalBranches;
  if (!call) return { ok: false, branches: [], reason: "unsupported" };
  try {
    const result = await call(path);
    if (!result.ok) {
      return { ok: false, branches: [], reason: "failed", error: result.error };
    }
    return { ok: true, branches: result.branches ?? [] };
  } catch (err) {
    return {
      ok: false,
      branches: [],
      reason: "failed",
      error: err instanceof Error ? err.message : String(err),
    };
  }
}

export async function mergeLocalBranch(
  path: string,
  branch: string,
): Promise<LocalBranchMergeResult> {
  const call = api()?.mergeLocalBranch;
  if (!call) return { ok: false, reason: "invalid_request", error: "unsupported" };
  try {
    const result = await call(path, branch);
    if (result.ok) {
      return { ok: true, reason: result.reason ?? "merged", commit: result.commit, message: result.message };
    }
    return {
      ok: false,
      reason: result.reason ?? "git_error",
      message: result.message,
      paths: result.paths,
      error: result.error,
    };
  } catch (err) {
    return {
      ok: false,
      reason: "git_error",
      message: err instanceof Error ? err.message : String(err),
    };
  }
}
