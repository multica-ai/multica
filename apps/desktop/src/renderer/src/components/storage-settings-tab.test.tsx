import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { render, screen, fireEvent, waitFor, act } from "@testing-library/react";
import { toast } from "sonner";
import { StorageSettingsTab } from "./storage-settings-tab";
import type { StorageReport } from "../../../shared/daemon-types";

vi.mock("sonner", () => ({
  toast: { success: vi.fn(), warning: vi.fn(), error: vi.fn() },
}));

vi.mock("@multica/views/i18n", () => ({
  useT: () => ({
    t: (selector: (s: Record<string, unknown>) => unknown, vars?: Record<string, unknown>) => {
      const proxy = (prefix = ""): unknown =>
        new Proxy(() => prefix, {
          get: (_target, prop) => {
            if (prop === Symbol.toPrimitive || prop === "toString" || prop === "valueOf") {
              return () => prefix;
            }
            return proxy(prefix ? `${prefix}.${String(prop)}` : String(prop));
          },
        });
      const key = String(selector(proxy() as Record<string, unknown>));
      return vars ? `${key}:${JSON.stringify(vars)}` : key;
    },
  }),
}));

const sampleReport: StorageReport = {
  workspaces_root: "/Users/dev/multica_workspaces",
  generated_at: "2026-12-09T12:00:00Z",
  tasks: [
    {
      workspace_id: "ws-1",
      workspace_short: "multica-ai",
      task_short: "mul-10884-11111111",
      display_label: "MUL-10884",
      path: "/Users/dev/multica_workspaces/ws-1/mul-10884-11111111",
      kind: "issue",
      parent_status: "in_progress",
      age_seconds: 120,
      size_bytes: 5 * 1024 ** 3,
      artifact_size_bytes: 4 * 1024 ** 3,
      physical_bytes: 5 * 1024 ** 3,
      reclaimable_bytes: 4 * 1024 ** 3,
      artifact_reclaimable_bytes: 3 * 1024 ** 3,
      git_state: "running",
      is_active: true,
      safe_to_delete: false,
    },
    {
      workspace_id: "ws-1",
      workspace_short: "multica-ai",
      task_short: "mul-10841-22222222",
      display_label: "MUL-10841",
      path: "/Users/dev/multica_workspaces/ws-1/mul-10841-22222222",
      kind: "issue",
      parent_status: "done",
      age_seconds: 3 * 86400,
      size_bytes: 7 * 1024 ** 3,
      artifact_size_bytes: 5 * 1024 ** 3,
      physical_bytes: 4 * 1024 ** 3,
      reclaimable_bytes: 4 * 1024 ** 3,
      artifact_reclaimable_bytes: 3 * 1024 ** 3,
      dedup_saved_bytes: 3 * 1024 ** 3,
      has_pnpm_virtual_store: true,
      git_state: "merged",
      is_active: false,
      safe_to_delete: true,
    },
    {
      workspace_id: "ws-1",
      workspace_short: "multica-ai",
      task_short: "chat-33333333",
      display_label: "chat-33333333",
      path: "/Users/dev/multica_workspaces/ws-1/chat-33333333",
      kind: "chat",
      parent_status: "",
      age_seconds: 2 * 86400,
      size_bytes: 3 * 1024 ** 3,
      artifact_size_bytes: 2 * 1024 ** 3,
      physical_bytes: 3 * 1024 ** 3,
      reclaimable_bytes: 3 * 1024 ** 3,
      artifact_reclaimable_bytes: 2 * 1024 ** 3,
      git_state: "dirty",
      is_active: false,
      protection_reason: "uncommitted_changes",
      safe_to_delete: false,
    },
  ],
  workspaces: [],
  repo_caches: [
    {
      workspace_id: "ws-1",
      name: "legacy-demo",
      path: "/Users/dev/multica_workspaces/.repos/ws-1/legacy-demo.git",
      size_bytes: 1024 ** 3,
      physical_bytes: 1024 ** 3,
      worktree_count: 0,
      safe_to_remove: true,
    },
  ],
  total_task_count: 3,
  total_workspace_count: 1,
  total_size_bytes: 15 * 1024 ** 3,
  total_artifact_size_bytes: 11 * 1024 ** 3,
  total_physical_bytes: 12 * 1024 ** 3,
  total_reclaimable_bytes: 11 * 1024 ** 3,
  total_artifact_reclaimable_bytes: 8 * 1024 ** 3,
  total_artifact_ratio: 0.73,
  repo_cache_size_bytes: 1024 ** 3,
  repo_cache_physical_bytes: 1024 ** 3,
  repo_cache_count: 1,
  max_bytes: 50 * 1024 ** 3,
  safe_reclaimable_bytes: 5 * 1024 ** 3,
};

describe("StorageSettingsTab", () => {
  const getStorage = vi.fn();
  const cleanStorage = vi.fn();
  const revealStoragePath = vi.fn();

  beforeEach(() => {
    vi.resetAllMocks();
    vi.useRealTimers();
    getStorage.mockResolvedValue({ ok: true, report: sampleReport, source: "daemon" });
    cleanStorage.mockResolvedValue({
      ok: true,
      result: {
        mode: "safe_gc",
        dry_run: true,
        items: [
          {
            path: "/Users/dev/multica_workspaces/ws-1/mul-10841-22222222",
            action: "clean",
            bytes_reclaimed: 4 * 1024 ** 3,
            removed: false,
          },
        ],
        total_items: 1,
        total_bytes_reclaimed: 4 * 1024 ** 3,
        skipped: 0,
      },
    });
    revealStoragePath.mockResolvedValue({ ok: true });

    (window as unknown as { daemonAPI: unknown }).daemonAPI = {
      getStorage,
      cleanStorage,
      revealStoragePath,
    };
  });

  it("renders simplified workspaces without exposing internal bare repo caches and filters to cleanable items", async () => {
    render(<StorageSettingsTab />);
    await waitFor(() => expect(screen.getByText("MUL-10884")).toBeTruthy());
    expect(screen.getByText("MUL-10841")).toBeTruthy();
    expect(screen.getByText("chat-33333333")).toBeTruthy();
    // Internal `.repos` bare cache rows are intentionally hidden from end users.
    expect(screen.queryByText("legacy-demo")).toBeNull();

    const cleanableTab = screen.getByRole("tab", { name: /desktop\.storage\.filter_cleanable/ });
    fireEvent.click(cleanableTab);
    expect(screen.getByText("MUL-10841")).toBeTruthy();
    expect(screen.queryByText("MUL-10884")).toBeNull();
    expect(screen.queryByText("chat-33333333")).toBeNull();
  });

  it("checks reclaimable space via dry-run and shows a concise confirmation without raw internal paths", async () => {
    render(<StorageSettingsTab />);
    await waitFor(() => expect(screen.getByText("MUL-10841")).toBeTruthy());

    const cleanBtn = screen.getByRole("button", { name: /desktop\.storage\.clean_space/ });
    fireEvent.click(cleanBtn);

    await waitFor(() =>
      expect(cleanStorage).toHaveBeenCalledWith({ mode: "safe_gc", dry_run: true }),
    );
    expect(await screen.findByText("desktop.storage.cleanup_title")).toBeTruthy();
    expect(screen.queryByText(/ws-1\/mul-10841/)).toBeNull();
  });

  it("warns explicitly before force-deleting a dirty workspace", async () => {
    render(<StorageSettingsTab />);
    await waitFor(() => expect(screen.getByText("chat-33333333")).toBeTruthy());

    const deleteButtons = screen.getAllByRole("button", { name: "desktop.storage.action_delete" });
    fireEvent.click(deleteButtons[1]!);

    expect(await screen.findByText("desktop.storage.delete_dirty_warning")).toBeTruthy();
  });

  it("shows error toast instead of success toast when deletion fails with zero items cleaned", async () => {
    cleanStorage.mockResolvedValueOnce({
      ok: true,
      result: {
        mode: "delete",
        dry_run: false,
        items: [],
        total_items: 0,
        total_bytes_reclaimed: 0,
        skipped: 1,
        errors: ["task became active before deletion"],
      },
    });

    render(<StorageSettingsTab />);
    await waitFor(() => expect(screen.getByText("MUL-10841")).toBeTruthy());

    const deleteButtons = screen.getAllByRole("button", { name: "desktop.storage.action_delete" });
    fireEvent.click(deleteButtons[0]!);
    const confirmBtn = await screen.findByRole("button", { name: "desktop.storage.confirm_delete" });
    fireEvent.click(confirmBtn);

    await waitFor(() => expect(toast.error).toHaveBeenCalledTimes(1));
    expect(toast.success).not.toHaveBeenCalled();
  });

  it("shows warning toast when safe cleanup partially succeeds with errors", async () => {
    cleanStorage
      .mockResolvedValueOnce({
        ok: true,
        result: {
          mode: "safe_gc",
          dry_run: true,
          items: [],
          total_items: 2,
          total_bytes_reclaimed: 4 * 1024 ** 3,
          skipped: 0,
        },
      })
      .mockResolvedValueOnce({
        ok: true,
        result: {
          mode: "safe_gc",
          dry_run: false,
          items: [],
          total_items: 1,
          total_bytes_reclaimed: 2 * 1024 ** 3,
          skipped: 1,
          errors: ["active task protected"],
        },
      });

    render(<StorageSettingsTab />);
    await waitFor(() => expect(screen.getByText("MUL-10841")).toBeTruthy());

    fireEvent.click(screen.getByRole("button", { name: /desktop\.storage\.clean_space/ }));
    const confirmBtn = await screen.findByRole("button", {
      name: "desktop.storage.confirm_cleanup",
    });
    fireEvent.click(confirmBtn);

    await waitFor(() => expect(toast.warning).toHaveBeenCalledTimes(1));
    expect(toast.success).not.toHaveBeenCalled();
  });

  it("localizes the expected load failure and keeps raw detail for unexpected ones", async () => {
    getStorage.mockResolvedValue({
      ok: false,
      code: "daemon_unavailable",
      error: "Local daemon is not running and CLI is unavailable.",
    });
    const { unmount } = render(<StorageSettingsTab />);
    expect(await screen.findByText("desktop.storage.error_daemon_unavailable")).toBeTruthy();
    expect(screen.queryByText(/CLI is unavailable/)).toBeNull();
    unmount();

    getStorage.mockResolvedValue({ ok: false, error: "HTTP 500" });
    render(<StorageSettingsTab />);
    expect(await screen.findByText("HTTP 500")).toBeTruthy();
  });

  it("localizes cleanup and reveal errors reported by the main process", async () => {
    cleanStorage.mockResolvedValueOnce({
      ok: false,
      code: "daemon_stopped",
      error: "Start the local daemon to clean workspace directories.",
    });
    revealStoragePath.mockResolvedValueOnce({
      ok: false,
      code: "reveal_rejected",
      error: "Path is outside managed workspaces root",
    });

    render(<StorageSettingsTab />);
    await waitFor(() => expect(screen.getByText("MUL-10841")).toBeTruthy());

    fireEvent.click(screen.getByRole("button", { name: /desktop\.storage\.clean_space/ }));
    await waitFor(() =>
      expect(toast.error).toHaveBeenCalledWith(
        'desktop.storage.toast_clean_failed:{"error":"desktop.storage.offline_notice"}',
      ),
    );

    fireEvent.click(screen.getAllByRole("button", { name: "desktop.storage.action_reveal" })[0]!);
    await waitFor(() =>
      expect(toast.error).toHaveBeenCalledWith("desktop.storage.error_reveal_failed"),
    );
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("avoids duplicate CLI scan when daemon is offline on initial progressive load", async () => {
    getStorage.mockResolvedValue({ ok: true, report: sampleReport, source: "cli" });

    render(<StorageSettingsTab />);
    await waitFor(() => expect(screen.getByText("MUL-10841")).toBeTruthy());

    expect(getStorage).toHaveBeenCalledTimes(1);
  });

  it("fails fast on first scan timeout without chaining a second request or showing 0 B placeholder", async () => {
    getStorage.mockResolvedValueOnce({
      ok: false,
      code: "scan_timeout",
      source: "daemon",
      error: "Storage scan timed out.",
    });

    render(<StorageSettingsTab />);
    expect(await screen.findByText("desktop.storage.error_scan_timeout")).toBeTruthy();
    expect(getStorage).toHaveBeenCalledTimes(1);
    expect(screen.queryByText("0 B")).toBeNull();
    expect(screen.queryByText("desktop.storage.empty_title")).toBeNull();

    // Retry while no report exists should return to skeleton and force refresh=true to clear any sticky daemon error.
    let resolveRetry!: (value: unknown) => void;
    getStorage.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveRetry = resolve;
        }),
    );
    fireEvent.click(screen.getByRole("button", { name: "desktop.storage.retry" }));
    expect(getStorage).toHaveBeenLastCalledWith({
      includeGit: false,
      refresh: true,
      async: true,
    });
    expect(screen.getByRole("status")).toBeTruthy();

    resolveRetry({
      ok: true,
      source: "daemon",
      report: { ...sampleReport, scanning: false, has_snapshot: true, with_git: true },
    });
    expect(await screen.findByText("MUL-10841")).toBeTruthy();
  });

  it("polls async daemon scans, shows progress, and stops polling on unmount", async () => {
    vi.useFakeTimers();
    getStorage
      .mockResolvedValueOnce({
        ok: true,
        source: "daemon",
        report: {
          ...sampleReport,
          tasks: [],
          total_task_count: 0,
          scanning: true,
          has_snapshot: false,
          with_git: false,
          scan_phase: "disk",
          scanned_tasks: 12,
          total_tasks: 40,
        },
      })
      .mockResolvedValueOnce({
        ok: true,
        source: "daemon",
        report: {
          ...sampleReport,
          scanning: false,
          has_snapshot: true,
          with_git: true,
        },
      });

    const { unmount } = render(<StorageSettingsTab />);
    await act(async () => {
      await Promise.resolve();
    });

    expect(
      screen.getByText('desktop.storage.scanning_progress:{"scanned":12,"total":40}'),
    ).toBeTruthy();

    await act(async () => {
      vi.advanceTimersByTime(800);
      await Promise.resolve();
    });
    expect(screen.getByText("MUL-10841")).toBeTruthy();
    expect(getStorage).toHaveBeenCalledTimes(2);

    unmount();
    await act(async () => {
      vi.advanceTimersByTime(5_000);
      await Promise.resolve();
    });
    expect(getStorage).toHaveBeenCalledTimes(2);
  });

  it("cancels scheduled async poll when unmounted while still scanning", async () => {
    vi.useFakeTimers();
    getStorage.mockResolvedValue({
      ok: true,
      source: "daemon",
      report: {
        ...sampleReport,
        tasks: [],
        scanning: true,
        has_snapshot: false,
        scan_phase: "disk",
        scanned_tasks: 1,
        total_tasks: 10,
      },
    });

    const { unmount } = render(<StorageSettingsTab />);
    await act(async () => {
      await Promise.resolve();
    });
    expect(getStorage).toHaveBeenCalledTimes(1);

    unmount();
    await act(async () => {
      vi.advanceTimersByTime(3_000);
      await Promise.resolve();
    });
    expect(getStorage).toHaveBeenCalledTimes(1);
  });

  it("surfaces a non-blocking error banner when legacy daemon second stage fails", async () => {
    getStorage
      .mockResolvedValueOnce({ ok: true, report: sampleReport, source: "daemon" })
      .mockResolvedValueOnce({
        ok: false,
        code: "scan_timeout",
        source: "daemon",
        error: "Storage scan timed out.",
      });

    render(<StorageSettingsTab />);
    expect(await screen.findByText("MUL-10841")).toBeTruthy();
    expect(await screen.findByText("desktop.storage.error_scan_timeout")).toBeTruthy();
    expect(getStorage).toHaveBeenCalledTimes(2);
  });

  it("localizes deadline scan_error with existing snapshot on both initial and polled responses", async () => {
    vi.useFakeTimers();
    getStorage
      .mockResolvedValueOnce({
        ok: true,
        source: "daemon",
        report: {
          ...sampleReport,
          scanning: true,
          has_snapshot: true,
          with_git: true,
          scanned_tasks: 1,
          total_tasks: 3,
        },
      })
      .mockResolvedValueOnce({
        ok: true,
        source: "daemon",
        report: {
          ...sampleReport,
          scanning: false,
          has_snapshot: true,
          with_git: true,
          scan_error: "context deadline exceeded",
        },
      });

    render(<StorageSettingsTab />);
    await act(async () => {
      await Promise.resolve();
    });
    expect(screen.getByText("MUL-10841")).toBeTruthy();
    // Existing snapshot refresh should not render skeleton progress copy.
    expect(screen.queryByText(/desktop\.storage\.scanning_progress/)).toBeNull();

    await act(async () => {
      vi.advanceTimersByTime(800);
      await Promise.resolve();
    });
    expect(screen.getByText("MUL-10841")).toBeTruthy();
    expect(screen.getByText("desktop.storage.error_scan_timeout")).toBeTruthy();
    expect(screen.queryByText("context deadline exceeded")).toBeNull();
  });

  it("surfaces scan_error_code on initial non-scanning snapshot response", async () => {
    getStorage.mockResolvedValueOnce({
      ok: true,
      source: "daemon",
      report: {
        ...sampleReport,
        scanning: false,
        has_snapshot: true,
        with_git: true,
        scan_error: "slow disk",
        scan_error_code: "scan_timeout",
      },
    });

    render(<StorageSettingsTab />);
    expect(await screen.findByText("MUL-10841")).toBeTruthy();
    expect(await screen.findByText("desktop.storage.error_scan_timeout")).toBeTruthy();
  });

  it("preserves the previous full report during a refresh and sends force=false for clean deletes", async () => {
    vi.useFakeTimers();
    const baseReportDuringRefresh: StorageReport = {
      ...sampleReport,
      safe_reclaimable_bytes: 0,
      scanning: true,
      has_snapshot: true,
      with_git: false,
      tasks: sampleReport.tasks.map((task) =>
        task.is_active
          ? task
          : { ...task, git_state: "unknown", safe_to_delete: false, protection_reason: "" },
      ),
    };
    const nextFullReport: StorageReport = {
      ...sampleReport,
      scanning: false,
      has_snapshot: true,
      with_git: true,
      tasks: sampleReport.tasks.map((task) =>
        task.task_short === "mul-10841-22222222"
          ? { ...task, display_label: "MUL-10841-UPDATED" }
          : task,
      ),
    };
    getStorage
      .mockResolvedValueOnce({
        ok: true,
        source: "daemon",
        report: { ...sampleReport, scanning: false, has_snapshot: true, with_git: true },
      })
      .mockResolvedValueOnce({
        ok: true,
        source: "daemon",
        report: baseReportDuringRefresh,
      })
      .mockResolvedValueOnce({
        ok: true,
        source: "daemon",
        report: nextFullReport,
      });
    cleanStorage.mockResolvedValueOnce({
      ok: true,
      result: { mode: "delete", dry_run: false, items: [], total_items: 1, total_bytes_reclaimed: 4 * 1024 ** 3, skipped: 0 },
    });

    render(<StorageSettingsTab />);
    await act(async () => {
      await Promise.resolve();
    });
    expect(screen.getByText("MUL-10841")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "desktop.storage.refresh" }));
    await act(async () => {
      await Promise.resolve();
    });

    // Cleanable count must stay 1 (not drop to 0) while base report with unknown Git states is pending.
    expect(
      screen.getByRole("tab", { name: /desktop\.storage\.filter_cleanable/ }).textContent,
    ).toContain("1");

    const deleteButtons = screen.getAllByRole("button", { name: "desktop.storage.action_delete" });
    expect(deleteButtons[0]!.hasAttribute("disabled")).toBe(false);
    fireEvent.click(deleteButtons[0]!);
    expect(screen.queryByText("desktop.storage.delete_dirty_warning")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "desktop.storage.confirm_delete" }));
    await act(async () => {
      await Promise.resolve();
    });
    expect(cleanStorage).toHaveBeenCalledWith({
      mode: "delete",
      target_paths: ["/Users/dev/multica_workspaces/ws-1/mul-10841-22222222"],
      force: false,
    });

    // When the new full report arrives, UI updates to the new snapshot.
    await act(async () => {
      vi.advanceTimersByTime(800);
      await Promise.resolve();
    });
    expect(screen.getByText("MUL-10841-UPDATED")).toBeTruthy();
  });

  it("keeps the previous full report when a refresh fails with a base-only report", async () => {
    const failedBaseReport: StorageReport = {
      ...sampleReport,
      safe_reclaimable_bytes: 0,
      scanning: false,
      has_snapshot: true,
      with_git: false,
      scan_error: "context deadline exceeded",
      scan_error_code: "scan_timeout",
      tasks: sampleReport.tasks.map((task) =>
        task.is_active
          ? task
          : { ...task, git_state: "unknown", safe_to_delete: false, protection_reason: "" },
      ),
    };
    getStorage
      .mockResolvedValueOnce({
        ok: true,
        source: "daemon",
        report: { ...sampleReport, scanning: false, has_snapshot: true, with_git: true },
      })
      .mockResolvedValueOnce({
        ok: true,
        source: "daemon",
        report: failedBaseReport,
      });
    cleanStorage.mockResolvedValueOnce({
      ok: true,
      result: { mode: "delete", dry_run: false, items: [], total_items: 1, total_bytes_reclaimed: 4 * 1024 ** 3, skipped: 0 },
    });

    render(<StorageSettingsTab />);
    expect(await screen.findByText("MUL-10841")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "desktop.storage.refresh" }));
    expect(await screen.findByText("desktop.storage.error_scan_timeout")).toBeTruthy();
    expect(
      screen.getByRole("tab", { name: /desktop\.storage\.filter_cleanable/ }).textContent,
    ).toContain("1");

    const deleteButtons = screen.getAllByRole("button", { name: "desktop.storage.action_delete" });
    fireEvent.click(deleteButtons[0]!);
    expect(screen.queryByText("desktop.storage.delete_dirty_warning")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "desktop.storage.confirm_delete" }));
    await waitFor(() =>
      expect(cleanStorage).toHaveBeenCalledWith({
        mode: "delete",
        target_paths: ["/Users/dev/multica_workspaces/ws-1/mul-10841-22222222"],
        force: false,
      }),
    );
  });

  it("disables delete on initial load until Git states are known", async () => {
    vi.useFakeTimers();
    getStorage
      .mockResolvedValueOnce({
        ok: true,
        source: "daemon",
        report: {
          ...sampleReport,
          scanning: true,
          has_snapshot: true,
          with_git: false,
          tasks: sampleReport.tasks.map((task) =>
            task.is_active
              ? task
              : { ...task, git_state: "unknown", safe_to_delete: false, protection_reason: "" },
          ),
        },
      })
      .mockResolvedValueOnce({
        ok: true,
        source: "daemon",
        report: { ...sampleReport, scanning: false, has_snapshot: true, with_git: true },
      });

    render(<StorageSettingsTab />);
    await act(async () => {
      await Promise.resolve();
    });
    const disabledButtons = screen.getAllByRole("button", { name: "desktop.storage.action_delete" });
    expect(disabledButtons.every((btn) => btn.hasAttribute("disabled"))).toBe(true);

    await act(async () => {
      vi.advanceTimersByTime(800);
      await Promise.resolve();
    });
    const enabledButtons = screen.getAllByRole("button", { name: "desktop.storage.action_delete" });
    expect(enabledButtons.every((btn) => !btn.hasAttribute("disabled"))).toBe(true);
  });
});
