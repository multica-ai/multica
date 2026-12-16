/**
 * @vitest-environment jsdom
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";

import { setApiInstance } from "../api";
import { ApiError, type ApiClient } from "../api/client";
import type { AccountDeletionPreflight } from "../types";
import { useDeleteAccount, useSendAccountDeletionCode } from "./mutations";
import { accountDeletionKeys } from "./queries";

const solo = { id: "ws-1", name: "Solo", slug: "solo", role: "owner", member_count: 1 };
const shared = { id: "ws-2", name: "Shared", slug: "shared", role: "owner", member_count: 3 };

const preflight: AccountDeletionPreflight = {
  email: "a@example.com",
  can_delete: true,
  blockers: [],
  workspaces_to_delete: [],
  workspaces_to_leave: [shared],
};

const A = "user-a";
const B = "user-b";
const request = { userId: A, email: "a@example.com", code: "123456", workspace_ids_to_delete: [] };

function wrapper(qc: QueryClient) {
  return function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
  };
}

describe("account deletion mutations", () => {
  let qc: QueryClient;
  const deleteAccount = vi.fn();
  const sendAccountDeletionCode = vi.fn();

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
    // An observer keeps the entry alive the way the open dialog does.
    qc.getQueryCache().build(qc, { queryKey: accountDeletionKeys.preflight(A), gcTime: Infinity });
    qc.setQueryData(accountDeletionKeys.preflight(A), preflight);
    deleteAccount.mockReset();
    sendAccountDeletionCode.mockReset();
    setApiInstance({ deleteAccount, sendAccountDeletionCode } as unknown as ApiClient);
  });

  afterEach(() => qc.clear());

  it("replaces the preflight with the one a changed answer carries", async () => {
    const next = { ...preflight, workspaces_to_delete: [solo] };
    deleteAccount.mockRejectedValue(
      new ApiError("changed", 409, "", { code: "account_deletion_changed", preflight: next }),
    );
    const { result } = renderHook(() => useDeleteAccount(), { wrapper: wrapper(qc) });

    await act(async () => {
      await result.current.mutateAsync(request).catch(() => {});
    });

    expect(qc.getQueryData(accountDeletionKeys.preflight(A))).toEqual(next);
  });

  it("marks the preflight stale when a changed answer carries none", async () => {
    deleteAccount.mockRejectedValue(new ApiError("changed", 409, "", { code: "account_deletion_changed" }));
    const { result } = renderHook(() => useDeleteAccount(), { wrapper: wrapper(qc) });

    await act(async () => {
      await result.current.mutateAsync(request).catch(() => {});
    });

    expect(qc.getQueryState(accountDeletionKeys.preflight(A))?.isInvalidated).toBe(true);
  });

  it("puts the blockers a code request runs into on the preflight", async () => {
    const blockers = [{ kind: "sole_owner", workspace: shared }];
    sendAccountDeletionCode.mockRejectedValue(
      new ApiError("blocked", 409, "", { code: "account_deletion_blocked", blockers }),
    );
    const { result } = renderHook(() => useSendAccountDeletionCode(), { wrapper: wrapper(qc) });

    await act(async () => {
      await result.current.mutateAsync({ userId: A, email: "a@example.com" }).catch(() => {});
    });

    expect(qc.getQueryData(accountDeletionKeys.preflight(A))).toEqual({ ...preflight, blockers, can_delete: false });
  });

  it("leaves the preflight alone for a wrong code", async () => {
    deleteAccount.mockRejectedValue(new ApiError("invalid", 400, "", { code: "invalid_code" }));
    const { result } = renderHook(() => useDeleteAccount(), { wrapper: wrapper(qc) });

    await act(async () => {
      await result.current.mutateAsync(request).catch(() => {});
    });

    expect(qc.getQueryData(accountDeletionKeys.preflight(A))).toEqual(preflight);
    expect(qc.getQueryState(accountDeletionKeys.preflight(A))?.isInvalidated).toBe(false);
  });

  it("writes nothing for an account whose session ended before the answer came", async () => {
    let reject!: (err: unknown) => void;
    deleteAccount.mockImplementation(() => new Promise((_, r) => (reject = r)));
    const { result } = renderHook(() => useDeleteAccount(), { wrapper: wrapper(qc) });
    let settled!: Promise<unknown>;
    act(() => {
      settled = result.current.mutateAsync(request).catch(() => {});
    });
    await waitFor(() => expect(deleteAccount).toHaveBeenCalled());

    // A signs out, which clears the cached queries, and B opens the dialog.
    // The request itself is still in flight.
    qc.getQueryCache().clear();
    qc.getQueryCache().build(qc, { queryKey: accountDeletionKeys.preflight(B), gcTime: Infinity });
    const forB = { ...preflight, email: "b@example.com" };
    qc.setQueryData(accountDeletionKeys.preflight(B), forB);

    await act(async () => {
      reject(
        new ApiError("changed", 409, "", {
          code: "account_deletion_changed",
          preflight: { ...preflight, workspaces_to_delete: [solo] },
        }),
      );
      await settled;
    });

    expect(qc.getQueryState(accountDeletionKeys.preflight(A))).toBeUndefined();
    expect(qc.getQueryData(accountDeletionKeys.preflight(B))).toEqual(forB);
  });
});
