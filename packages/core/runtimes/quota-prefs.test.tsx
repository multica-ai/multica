/**
 * @vitest-environment jsdom
 */
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { setApiInstance } from "../api";
import type { ApiClient } from "../api/client";
import type { IssueViewPreference } from "../api/schemas";
import { createQueryClient } from "../query-client";
import { issueViewPreferenceOptions } from "../issue-views/preferences";
import {
  EMPTY_RUNTIME_QUOTA_PREFS,
  RUNTIME_QUOTA_PREFS_SCOPE,
  computeHideRuntimeQuota,
  computeRestoreAllRuntimeQuotas,
  computeRestoreRuntimeQuota,
  runtimeQuotaPrefsFromDoc,
  runtimeQuotaPrefsToDoc,
  useRuntimeQuotaActions,
  useRuntimeQuotaPrefs,
} from "./quota-prefs";

afterEach(() => {
  cleanup();
});

describe("runtime quota prefs helpers", () => {
  it("parses valid documents and ignores malformed, blank, or duplicate entries", () => {
    expect(runtimeQuotaPrefsFromDoc(null)).toEqual(EMPTY_RUNTIME_QUOTA_PREFS);
    expect(runtimeQuotaPrefsFromDoc(undefined)).toEqual(EMPTY_RUNTIME_QUOTA_PREFS);
    expect(runtimeQuotaPrefsFromDoc([])).toEqual(EMPTY_RUNTIME_QUOTA_PREFS);
    expect(runtimeQuotaPrefsFromDoc("bad")).toEqual(EMPTY_RUNTIME_QUOTA_PREFS);
    expect(
      runtimeQuotaPrefsFromDoc({
        hidden_runtime_ids: ["rt-1", " ", 42, null, "rt-2", "rt-1", " rt-3 "],
      }),
    ).toEqual({ hiddenRuntimeIds: ["rt-1", "rt-2", "rt-3"] });
    expect(
      runtimeQuotaPrefsToDoc({ hiddenRuntimeIds: ["rt-1", "rt-1", "rt-2", ""] }),
    ).toEqual({ hidden_runtime_ids: ["rt-1", "rt-2"] });
  });

  it("computes hide, restore, and restore-all transitions immutably", () => {
    const start = EMPTY_RUNTIME_QUOTA_PREFS;
    const one = computeHideRuntimeQuota(start, "rt-1");
    expect(one).toEqual({ hiddenRuntimeIds: ["rt-1"] });
    expect(computeHideRuntimeQuota(one, "rt-1")).toBe(one);
    expect(computeHideRuntimeQuota(one, "   ")).toBe(one);

    const two = computeHideRuntimeQuota(one, "rt-2");
    expect(two).toEqual({ hiddenRuntimeIds: ["rt-1", "rt-2"] });
    expect(computeRestoreRuntimeQuota(two, "rt-1")).toEqual({
      hiddenRuntimeIds: ["rt-2"],
    });
    expect(computeRestoreRuntimeQuota(two, "missing")).toBe(two);
    expect(computeRestoreAllRuntimeQuotas()).toEqual(EMPTY_RUNTIME_QUOTA_PREFS);
  });
});

describe("useRuntimeQuotaPrefs & useRuntimeQuotaActions", () => {
  it("composes back-to-back hides optimistically and persists merged docs", async () => {
    const qc = createQueryClient();
    let stored: IssueViewPreference = {
      scope_type: "runtime_quota",
      scope_id: "user-1",
      prefs: { hidden: [], order: [], hidden_runtime_ids: [] },
      updated_at: "2026-12-30T10:00:00Z",
    };
    const put = vi.fn(async (body: { prefs: Record<string, unknown> }) => {
      stored = {
        scope_type: "runtime_quota",
        scope_id: "user-1",
        prefs: { hidden: [], order: [], ...body.prefs },
        updated_at: "2026-12-30T10:00:01Z",
      };
      return stored;
    });
    const get = vi.fn(async () => stored);
    setApiInstance({
      getIssueViewPreference: get,
      putIssueViewPreference: put,
    } as unknown as ApiClient);

    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );
    const { result } = renderHook(
      () => ({
        prefs: useRuntimeQuotaPrefs("ws-1"),
        actions: useRuntimeQuotaActions("ws-1"),
      }),
      { wrapper },
    );

    await waitFor(() => expect(result.current.prefs.isSuccess).toBe(true));

    await act(async () => {
      const p1 = result.current.actions.hideRuntime("rt-1");
      const p2 = result.current.actions.hideRuntime("rt-2");
      await Promise.all([p1, p2]);
    });

    expect(put).toHaveBeenCalledTimes(2);
    expect(put.mock.calls[0]![0]).toMatchObject({
      scope_type: "runtime_quota",
      prefs: { hidden_runtime_ids: ["rt-1"] },
      changed_keys: ["hidden_runtime_ids"],
    });
    expect(put.mock.calls[1]![0]).toMatchObject({
      scope_type: "runtime_quota",
      prefs: { hidden_runtime_ids: ["rt-1", "rt-2"] },
      changed_keys: ["hidden_runtime_ids"],
    });
    await waitFor(() =>
      expect(result.current.prefs.hiddenRuntimeIds).toEqual(["rt-1", "rt-2"]),
    );

    await act(async () => {
      await result.current.actions.restoreRuntime("rt-1");
    });
    expect(put).toHaveBeenCalledTimes(3);
    expect(put.mock.calls[2]![0]).toMatchObject({
      prefs: { hidden_runtime_ids: ["rt-2"] },
    });
    await waitFor(() =>
      expect(result.current.prefs.hiddenRuntimeIds).toEqual(["rt-2"]),
    );

    await act(async () => {
      await result.current.actions.restoreAll();
    });
    expect(put).toHaveBeenCalledTimes(4);
    expect(put.mock.calls[3]![0]).toMatchObject({
      prefs: { hidden_runtime_ids: [] },
    });
    await waitFor(() =>
      expect(result.current.prefs.hiddenRuntimeIds).toEqual([]),
    );
    qc.clear();
  });

  it("rolls back, reports error, and clears latestSent so a retry succeeds cleanly", async () => {
    const qc = createQueryClient();
    const initial: IssueViewPreference = {
      scope_type: "runtime_quota",
      scope_id: "user-1",
      prefs: { hidden: [], order: [], hidden_runtime_ids: ["rt-existing"] },
      updated_at: "2026-12-30T10:00:00Z",
    };
    const key = issueViewPreferenceOptions("ws-1", RUNTIME_QUOTA_PREFS_SCOPE).queryKey;
    qc.setQueryData(key, initial);
    const get = vi.fn().mockResolvedValue(initial);
    const put = vi
      .fn()
      .mockRejectedValueOnce(new Error("boom"))
      .mockResolvedValueOnce({
        ...initial,
        prefs: { hidden: [], order: [], hidden_runtime_ids: ["rt-existing", "rt-2"] },
        updated_at: "2026-12-30T10:00:02Z",
      });
    setApiInstance({
      getIssueViewPreference: get,
      putIssueViewPreference: put,
    } as unknown as ApiClient);
    const onSaveFailed = vi.fn();

    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );
    const { result } = renderHook(
      () => ({
        prefs: useRuntimeQuotaPrefs("ws-1"),
        actions: useRuntimeQuotaActions("ws-1", { onSaveFailed }),
      }),
      { wrapper },
    );

    await act(async () => {
      await result.current.actions.hideRuntime("rt-1");
    });

    expect(onSaveFailed).toHaveBeenCalledTimes(1);
    expect(result.current.prefs.hiddenRuntimeIds).toEqual(["rt-existing"]);

    // Retry with a different id must build from the rolled-back state, not stale "rt-1".
    await act(async () => {
      await result.current.actions.hideRuntime("rt-2");
    });
    expect(put.mock.calls[1]![0]).toMatchObject({
      prefs: { hidden_runtime_ids: ["rt-existing", "rt-2"] },
    });
    qc.clear();
  });

  it("does not resurrect a failed hide in queued concurrent writes and preserves subsequent clicks", async () => {
    const qc = createQueryClient();
    const initial: IssueViewPreference = {
      scope_type: "runtime_quota",
      scope_id: "user-1",
      prefs: { hidden: [], order: [], hidden_runtime_ids: [] },
      updated_at: "2026-12-30T10:00:00Z",
    };
    let stored = initial;
    const key = issueViewPreferenceOptions("ws-1", RUNTIME_QUOTA_PREFS_SCOPE).queryKey;
    qc.setQueryData(key, initial);

    const requests: Array<{
      body: { prefs: Record<string, unknown> };
      resolve: (doc: IssueViewPreference) => void;
      reject: (err: Error) => void;
    }> = [];
    const put = vi.fn(
      (body: { prefs: Record<string, unknown> }) =>
        new Promise<IssueViewPreference>((resolve, reject) => {
          requests.push({ body, resolve, reject });
        }),
    );
    const get = vi.fn(async () => stored);
    setApiInstance({
      getIssueViewPreference: get,
      putIssueViewPreference: put,
    } as unknown as ApiClient);
    const onSaveFailed = vi.fn();

    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );
    const { result } = renderHook(
      () => ({
        prefs: useRuntimeQuotaPrefs("ws-1"),
        actions: useRuntimeQuotaActions("ws-1", { onSaveFailed }),
      }),
      { wrapper },
    );

    let pA!: Promise<boolean>;
    let pB!: Promise<boolean>;
    act(() => {
      pA = result.current.actions.hideRuntime("rt-a");
      pB = result.current.actions.hideRuntime("rt-b");
    });

    await waitFor(() => expect(requests).toHaveLength(1));
    expect(requests[0]!.body.prefs).toEqual({ hidden_runtime_ids: ["rt-a"] });
    await waitFor(() =>
      expect(result.current.prefs.hiddenRuntimeIds).toEqual(["rt-a", "rt-b"]),
    );

    // Fail hide(A) while hide(B) is queued: B must recompute against [] without A.
    await act(async () => {
      requests[0]!.reject(new Error("boom-a"));
      expect(await pA).toBe(false);
    });
    expect(onSaveFailed).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(requests).toHaveLength(2));
    expect(requests[1]!.body.prefs).toEqual({ hidden_runtime_ids: ["rt-b"] });
    await waitFor(() =>
      expect(result.current.prefs.hiddenRuntimeIds).toEqual(["rt-b"]),
    );

    // Queue hide(C) while hide(B) is still in flight: C must build on B, not [].
    let pC!: Promise<boolean>;
    act(() => {
      pC = result.current.actions.hideRuntime("rt-c");
    });
    await waitFor(() =>
      expect(result.current.prefs.hiddenRuntimeIds).toEqual(["rt-b", "rt-c"]),
    );
    expect(requests).toHaveLength(2);

    await act(async () => {
      stored = {
        scope_type: "runtime_quota",
        scope_id: "user-1",
        prefs: { hidden: [], order: [], hidden_runtime_ids: ["rt-b"] },
        updated_at: "2026-12-30T10:00:02Z",
      };
      requests[1]!.resolve(stored);
    });
    await waitFor(() => expect(requests).toHaveLength(3));
    expect(requests[2]!.body.prefs).toEqual({
      hidden_runtime_ids: ["rt-b", "rt-c"],
    });

    await act(async () => {
      stored = {
        scope_type: "runtime_quota",
        scope_id: "user-1",
        prefs: { hidden: [], order: [], hidden_runtime_ids: ["rt-b", "rt-c"] },
        updated_at: "2026-12-30T10:00:03Z",
      };
      requests[2]!.resolve(stored);
      expect(await Promise.all([pB, pC])).toEqual([true, true]);
    });

    expect(onSaveFailed).toHaveBeenCalledTimes(1);
    await waitFor(() =>
      expect(result.current.prefs.hiddenRuntimeIds).toEqual(["rt-b", "rt-c"]),
    );
    qc.clear();
  });

  it("skips redundant restore when an in-flight hide of the same id fails", async () => {
    const qc = createQueryClient();
    const initial: IssueViewPreference = {
      scope_type: "runtime_quota",
      scope_id: "user-1",
      prefs: { hidden: [], order: [], hidden_runtime_ids: [] },
      updated_at: "2026-12-30T10:00:00Z",
    };
    const key = issueViewPreferenceOptions("ws-1", RUNTIME_QUOTA_PREFS_SCOPE).queryKey;
    qc.setQueryData(key, initial);

    const requests: Array<{ reject: (err: Error) => void }> = [];
    const put = vi.fn(
      () =>
        new Promise<IssueViewPreference>((_resolve, reject) => {
          requests.push({ reject });
        }),
    );
    const get = vi.fn(async () => initial);
    setApiInstance({
      getIssueViewPreference: get,
      putIssueViewPreference: put,
    } as unknown as ApiClient);
    const onSaveFailed = vi.fn();

    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );
    const { result } = renderHook(
      () => ({
        prefs: useRuntimeQuotaPrefs("ws-1"),
        actions: useRuntimeQuotaActions("ws-1", { onSaveFailed }),
      }),
      { wrapper },
    );

    let pHide!: Promise<boolean>;
    let pRestore!: Promise<boolean>;
    act(() => {
      pHide = result.current.actions.hideRuntime("rt-a");
      pRestore = result.current.actions.restoreRuntime("rt-a");
    });

    await waitFor(() => expect(requests).toHaveLength(1));
    await act(async () => {
      requests[0]!.reject(new Error("boom"));
      expect(await Promise.all([pHide, pRestore])).toEqual([false, true]);
    });

    expect(put).toHaveBeenCalledTimes(1);
    expect(onSaveFailed).toHaveBeenCalledTimes(1);
    await waitFor(() =>
      expect(result.current.prefs.hiddenRuntimeIds).toEqual([]),
    );
    qc.clear();
  });
});
