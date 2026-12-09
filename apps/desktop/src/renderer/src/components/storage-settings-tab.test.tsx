import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { StorageSettingsTab } from "./storage-settings-tab";
import type { StorageReport } from "../../../shared/daemon-types";

import { toast } from "sonner";

vi.mock("sonner", () => ({
  toast: { success: vi.fn(), warning: vi.fn(), error: vi.fn() },
}));

vi.mock("@multica/views/i18n", () => ({
  useT: () => ({
    t: (selector: (s: Record<string, unknown>) => unknown, vars?: Record<string, unknown>) => {
      // Lightweight identity resolver returning the key tail + vars for assertions.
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
    vi.clearAllMocks();
    getStorage.mockResolvedValue({ ok: true, report: sampleReport, source: "daemon" });
    cleanStorage.mockResolvedValue({
      ok: true,
      result: {
        mode: "safe_gc",
        dry_run: true,
        items: [{ path: "/Users/dev/multica_workspaces/ws-1/mul-10841-22222222", action: "clean", bytes_reclaimed: 4 * 1024 ** 3, removed: false }],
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

  it("renders tasks, protects active tasks, and filters to safe-to-clean items", async () => {
    render(<StorageSettingsTab />);
    await waitFor(() => expect(screen.getByText("MUL-10884")).toBeTruthy());
    expect(screen.getByText("MUL-10841")).toBeTruthy();
    expect(screen.getByText("chat-33333333")).toBeTruthy();
    expect(screen.getByText("legacy-demo")).toBeTruthy();

    // Switch to "Safe to clean" tab: only MUL-10841 should remain visible.
    const safeTab = screen.getByRole("tab", { name: /desktop\.storage\.filter_safe/ });
    fireEvent.click(safeTab);
    expect(screen.getByText("MUL-10841")).toBeTruthy();
    expect(screen.queryByText("MUL-10884")).toBeNull();
    expect(screen.queryByText("chat-33333333")).toBeNull();
  });

  it("opens dry-run preview before running one-click safe cleanup", async () => {
    render(<StorageSettingsTab />);
    await waitFor(() => expect(screen.getByText("MUL-10841")).toBeTruthy());

    const cleanBtn = screen.getByRole("button", { name: /desktop\.storage\.clean_reclaimable/ });
    fireEvent.click(cleanBtn);

    await waitFor(() =>
      expect(cleanStorage).toHaveBeenCalledWith({ mode: "safe_gc", dry_run: true }),
    );
    expect(await screen.findByText("desktop.storage.preview_title")).toBeTruthy();
  });

  it("warns explicitly before force-deleting a dirty task directory", async () => {
    render(<StorageSettingsTab />);
    await waitFor(() => expect(screen.getByText("chat-33333333")).toBeTruthy());

    const deleteButtons = screen.getAllByRole("button", { name: "desktop.storage.action_delete" });
    // Second delete button belongs to the dirty chat row (MUL-10884 is active/locked, MUL-10841 is first).
    fireEvent.click(deleteButtons[1]!);

    expect(
      await screen.findByText(/desktop\.storage\.confirm_dirty_warning/),
    ).toBeTruthy();
  });

  it("shows error toast instead of success toast when clean returns errors with zero items cleaned", async () => {
    cleanStorage.mockResolvedValueOnce({
      ok: true,
      result: {
        mode: "artifacts",
        dry_run: false,
        items: [
          {
            path: sampleReport.tasks[1]!.path,
            action: "artifacts",
            bytes_reclaimed: 0,
            removed: false,
            error: "task became active before artifact cleanup",
          },
        ],
        total_items: 0,
        total_bytes_reclaimed: 0,
        skipped: 1,
        errors: ["task became active before artifact cleanup"],
      },
    });

    render(<StorageSettingsTab />);
    await waitFor(() => expect(screen.getByText("MUL-10841")).toBeTruthy());

    const artifactButtons = screen.getAllByRole("button", {
      name: "desktop.storage.action_clean_artifacts",
    });
    fireEvent.click(artifactButtons[0]!);

    await waitFor(() => expect(toast.error).toHaveBeenCalledTimes(1));
    expect(toast.success).not.toHaveBeenCalled();
  });

  it("shows warning toast when clean partially succeeds with errors", async () => {
    cleanStorage.mockResolvedValueOnce({
      ok: true,
      result: {
        mode: "artifacts",
        dry_run: false,
        items: [],
        total_items: 1,
        total_bytes_reclaimed: 1024 ** 3,
        skipped: 1,
        errors: ["active task protected"],
      },
    });

    render(<StorageSettingsTab />);
    await waitFor(() => expect(screen.getByText("MUL-10841")).toBeTruthy());

    const artifactButtons = screen.getAllByRole("button", {
      name: "desktop.storage.action_clean_artifacts",
    });
    fireEvent.click(artifactButtons[0]!);

    await waitFor(() => expect(toast.warning).toHaveBeenCalledTimes(1));
    expect(toast.success).not.toHaveBeenCalled();
  });

  it("avoids duplicate CLI scan when daemon is offline on initial progressive load", async () => {
    getStorage.mockResolvedValue({ ok: true, report: sampleReport, source: "cli" });

    render(<StorageSettingsTab />);
    await waitFor(() => expect(screen.getByText("MUL-10841")).toBeTruthy());

    expect(getStorage).toHaveBeenCalledTimes(1);
  });
});
