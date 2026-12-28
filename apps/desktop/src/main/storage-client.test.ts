// @vitest-environment node
import { describe, expect, it, vi } from "vitest";
import { classifyCliStorageError, fetchStorageReportAt } from "./storage-client";
import type { StorageReport } from "../shared/daemon-types";

const minimalReport: StorageReport = {
  workspaces_root: "/tmp/workspaces",
  generated_at: "2026-12-25T10:00:00Z",
  tasks: [],
  workspaces: [],
  total_task_count: 0,
  total_workspace_count: 0,
  total_size_bytes: 0,
  total_artifact_size_bytes: 0,
  total_physical_bytes: 0,
  total_reclaimable_bytes: 0,
  total_artifact_reclaimable_bytes: 0,
  total_artifact_ratio: 0,
  repo_cache_size_bytes: 0,
  repo_cache_physical_bytes: 0,
  repo_cache_count: 0,
};

describe("fetchStorageReportAt", () => {
  it("forwards async=true, include_git, and refresh query parameters", async () => {
    const fetchImpl = vi.fn(async () =>
      new Response(JSON.stringify({ ...minimalReport, scanning: true, has_snapshot: false }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );

    const res = await fetchStorageReportAt(
      19514,
      { includeGit: false, refresh: true, async: true },
      fetchImpl as unknown as typeof fetch,
    );

    expect(res.ok).toBe(true);
    const [url] = fetchImpl.mock.calls[0] as unknown as [string];
    expect(url).toBe("http://127.0.0.1:19514/disk-usage?include_git=false&refresh=true&async=true");
  });

  it("maps abort/timeout errors to scan_timeout with daemon source", async () => {
    const fetchImpl = vi.fn(async (_url: string, init?: RequestInit) => {
      await new Promise((_resolve, reject) => {
        init?.signal?.addEventListener("abort", () => {
          const err = new Error("This operation was aborted");
          err.name = "AbortError";
          reject(err);
        });
      });
      throw new Error("unreachable");
    });

    const res = await fetchStorageReportAt(
      19514,
      { includeGit: true },
      fetchImpl as unknown as typeof fetch,
      15,
    );

    expect(res).toEqual({
      ok: false,
      code: "scan_timeout",
      source: "daemon",
      error: "Storage scan timed out.",
    });
  });

  it("surfaces async scan_error when no snapshot is available", async () => {
    const fetchImpl = vi.fn(async () =>
      new Response(
        JSON.stringify({
          ...minimalReport,
          scanning: false,
          has_snapshot: false,
          scan_error: "permission denied",
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      ),
    );

    const res = await fetchStorageReportAt(
      19514,
      { async: true },
      fetchImpl as unknown as typeof fetch,
    );

    expect(res).toEqual({
      ok: false,
      source: "daemon",
      error: "permission denied",
    });
  });

  it("returns daemon source on non-2xx HTTP responses and maps 504 to scan_timeout", async () => {
    const fetch500 = vi.fn(async () => new Response("boom", { status: 500 }));
    const res500 = await fetchStorageReportAt(19514, undefined, fetch500 as unknown as typeof fetch);

    expect(res500).toEqual({
      ok: false,
      source: "daemon",
      error: "boom",
    });

    const fetch504 = vi.fn(async () => new Response("context deadline exceeded", { status: 504 }));
    const res504 = await fetchStorageReportAt(19514, undefined, fetch504 as unknown as typeof fetch);
    expect(res504).toEqual({
      ok: false,
      code: "scan_timeout",
      source: "daemon",
      error: "context deadline exceeded",
    });
  });

  it("maps structured scan_error_code and deadline messages to scan_timeout when no snapshot exists", async () => {
    const fetchCode = vi.fn(async () =>
      new Response(
        JSON.stringify({
          ...minimalReport,
          scanning: false,
          has_snapshot: false,
          scan_error: "slow disk",
          scan_error_code: "scan_timeout",
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      ),
    );
    expect(await fetchStorageReportAt(19514, { async: true }, fetchCode as unknown as typeof fetch)).toEqual({
      ok: false,
      code: "scan_timeout",
      source: "daemon",
      error: "slow disk",
    });

    const fetchDeadline = vi.fn(async () =>
      new Response(
        JSON.stringify({
          ...minimalReport,
          scanning: false,
          has_snapshot: false,
          scan_error: "context deadline exceeded",
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      ),
    );
    expect(await fetchStorageReportAt(19514, { async: true }, fetchDeadline as unknown as typeof fetch)).toEqual({
      ok: false,
      code: "scan_timeout",
      source: "daemon",
      error: "context deadline exceeded",
    });
  });

  it("passes snapshot through with ok=true when scan_error accompanies an existing snapshot", async () => {
    const reportWithSnap = {
      ...minimalReport,
      scanning: false,
      has_snapshot: true,
      scan_error: "context deadline exceeded",
      scan_error_code: "scan_timeout" as const,
    };
    const fetchImpl = vi.fn(async () =>
      new Response(JSON.stringify(reportWithSnap), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );

    const res = await fetchStorageReportAt(19514, { async: true }, fetchImpl as unknown as typeof fetch);
    expect(res).toEqual({ ok: true, report: reportWithSnap, source: "daemon" });
  });
});

describe("classifyCliStorageError", () => {
  it("maps killed CLI execFile timeout to scan_timeout with cli source", () => {
    const err = Object.assign(new Error("Command timed out"), { killed: true });
    expect(classifyCliStorageError(err)).toEqual({
      ok: false,
      code: "scan_timeout",
      source: "cli",
      error: "Storage scan timed out.",
    });
  });

  it("preserves raw message and cli source for other CLI errors", () => {
    expect(classifyCliStorageError(new Error("ENOENT"))).toEqual({
      ok: false,
      source: "cli",
      error: "ENOENT",
    });
  });
});
