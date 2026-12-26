import type {
  StorageErrorCode,
  StorageFetchOptions,
  StorageFetchResult,
  StorageReport,
} from "../shared/daemon-types";

export const DEFAULT_STORAGE_FETCH_TIMEOUT_MS = 30_000;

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
    const report = (await res.json()) as StorageReport;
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
