import { z } from "zod";
import { parseWithFallback } from "@multica/core/api/schema";
import type {
  StorageErrorCode,
  StorageFetchOptions,
  StorageFetchResult,
  StorageReport,
} from "../shared/daemon-types";

export const DEFAULT_STORAGE_FETCH_TIMEOUT_MS = 30_000;

const StorageGitStateSchema = z.enum([
  "running",
  "merged",
  "unchanged",
  "pushed_unmerged",
  "dirty",
  "unpushed",
  "no_repo",
  "unknown",
]);

const StorageErrorCodeSchema = z.enum([
  "daemon_unavailable",
  "daemon_stopped",
  "reveal_rejected",
  "scan_timeout",
]);

const StorageTaskItemSchema = z
  .object({
    workspace_id: z.string().default(""),
    workspace_short: z.string().default(""),
    task_short: z.string().default(""),
    display_label: z.string().optional(),
    path: z.string().default(""),
    kind: z.string().default(""),
    parent_id: z.string().optional(),
    parent_status: z.string().default(""),
    local_directory: z.boolean().optional(),
    age_seconds: z.number().default(0),
    size_bytes: z.number().default(0),
    artifact_size_bytes: z.number().default(0),
    physical_bytes: z.number().default(0),
    reclaimable_bytes: z.number().default(0),
    artifact_reclaimable_bytes: z.number().default(0),
    dedup_saved_bytes: z.number().optional(),
    has_pnpm_virtual_store: z.boolean().optional(),
    scan_truncated: z.boolean().optional(),
    git_state: StorageGitStateSchema.optional().catch("unknown"),
    is_active: z.boolean().optional(),
    protection_reason: z.string().optional(),
    safe_to_delete: z.boolean().optional(),
  })
  .loose();

const StorageRepoCacheItemSchema = z
  .object({
    workspace_id: z.string().default(""),
    name: z.string().default(""),
    path: z.string().default(""),
    size_bytes: z.number().default(0),
    physical_bytes: z.number().default(0),
    worktree_count: z.number().default(0),
    last_modified: z.string().optional(),
    safe_to_remove: z.boolean().default(false),
  })
  .loose();

const StorageWorkspaceSummarySchema = z
  .object({
    workspace_id: z.string().default(""),
    workspace_short: z.string().default(""),
    task_count: z.number().default(0),
    size_bytes: z.number().default(0),
    artifact_size_bytes: z.number().default(0),
    physical_bytes: z.number().default(0),
    reclaimable_bytes: z.number().default(0),
    artifact_reclaimable_bytes: z.number().default(0),
    artifact_ratio: z.number().default(0),
    oldest_age_seconds: z.number().default(0),
  })
  .loose();

export const StorageReportSchema = z
  .object({
    workspaces_root: z.string().default(""),
    generated_at: z.string().default(""),
    tasks: z
      .array(StorageTaskItemSchema)
      .nullish()
      .transform((v) => v ?? []),
    workspaces: z
      .array(StorageWorkspaceSummarySchema)
      .nullish()
      .transform((v) => v ?? []),
    repo_caches: z
      .array(StorageRepoCacheItemSchema)
      .nullish()
      .transform((v) => v ?? undefined),
    total_task_count: z.number().default(0),
    total_workspace_count: z.number().default(0),
    total_size_bytes: z.number().default(0),
    total_artifact_size_bytes: z.number().default(0),
    total_physical_bytes: z.number().default(0),
    total_reclaimable_bytes: z.number().default(0),
    total_artifact_reclaimable_bytes: z.number().default(0),
    total_artifact_ratio: z.number().default(0),
    repo_cache_size_bytes: z.number().default(0),
    repo_cache_physical_bytes: z.number().default(0),
    repo_cache_count: z.number().default(0),
    trash_size_bytes: z.number().optional(),
    trash_entry_count: z.number().optional(),
    orphan_session_bytes: z.number().optional(),
    orphan_session_count: z.number().optional(),
    max_bytes: z.number().optional(),
    safe_reclaimable_bytes: z.number().optional(),
    // Keep async fields undefined when omitted so older daemons stay distinguishable.
    scanning: z.boolean().optional(),
    has_snapshot: z.boolean().optional(),
    with_git: z.boolean().optional(),
    scanned_tasks: z.number().optional(),
    total_tasks: z.number().optional(),
    scan_phase: z.enum(["disk", "git"]).optional().catch(undefined),
    scan_error: z.string().optional(),
    scan_error_code: StorageErrorCodeSchema.optional().catch(undefined),
  })
  .loose();

export function parseStorageReport(
  raw: unknown,
  endpoint = "GET /disk-usage",
): StorageReport | null {
  return parseWithFallback<StorageReport | null>(raw, StorageReportSchema, null, {
    endpoint,
  });
}

const SCAN_TIMEOUT_ERROR_RE = /context deadline exceeded|timed out/i;

export function classifyStorageScanErrorCode(
  code?: StorageErrorCode,
  message?: string,
): StorageErrorCode | undefined {
  if (code) return code;
  if (message && SCAN_TIMEOUT_ERROR_RE.test(message)) return "scan_timeout";
  return undefined;
}

function isAbortError(err: unknown): boolean {
  if (!err || typeof err !== "object") return false;
  const name = (err as { name?: unknown }).name;
  return name === "AbortError" || name === "TimeoutError";
}

export async function fetchStorageReportAt(
  port: number,
  opts?: StorageFetchOptions,
  fetchImpl: typeof fetch = fetch,
  timeoutMs = DEFAULT_STORAGE_FETCH_TIMEOUT_MS,
): Promise<StorageFetchResult> {
  const includeGit = opts?.includeGit !== false;
  const refresh = opts?.refresh === true;
  const asyncMode = opts?.async === true;

  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeoutMs);
  try {
    const qs = new URLSearchParams({
      include_git: includeGit ? "true" : "false",
      refresh: refresh ? "true" : "false",
    });
    if (asyncMode) {
      qs.set("async", "true");
    }
    const res = await fetchImpl(`http://127.0.0.1:${port}/disk-usage?${qs.toString()}`, {
      signal: controller.signal,
    });
    if (!res.ok) {
      const text = (await res.text()) || `HTTP ${res.status}`;
      if (res.status === 504) {
        return {
          ok: false,
          code: "scan_timeout",
          source: "daemon",
          error: text || "Storage scan timed out.",
        };
      }
      return {
        ok: false,
        source: "daemon",
        error: text,
      };
    }
    const raw: unknown = await res.json();
    const report = parseStorageReport(raw, "GET /disk-usage");
    if (!report) {
      return {
        ok: false,
        source: "daemon",
        error: "Invalid storage report response from daemon.",
      };
    }
    if (!report.scanning && report.has_snapshot === false && report.scan_error) {
      const code = classifyStorageScanErrorCode(report.scan_error_code, report.scan_error);
      return {
        ok: false,
        ...(code ? { code } : {}),
        source: "daemon",
        error: report.scan_error,
      };
    }
    return { ok: true, report, source: "daemon" };
  } catch (err) {
    if (controller.signal.aborted || isAbortError(err)) {
      return {
        ok: false,
        code: "scan_timeout",
        source: "daemon",
        error: "Storage scan timed out.",
      };
    }
    return {
      ok: false,
      source: "daemon",
      error: err instanceof Error ? err.message : String(err),
    };
  } finally {
    clearTimeout(timer);
  }
}

export function classifyCliStorageError(err: unknown): Extract<StorageFetchResult, { ok: false }> {
  if (err && typeof err === "object" && (err as { killed?: unknown }).killed === true) {
    return {
      ok: false,
      code: "scan_timeout",
      source: "cli",
      error: "Storage scan timed out.",
    };
  }
  return {
    ok: false,
    source: "cli",
    error: err instanceof Error ? err.message : String(err),
  };
}
