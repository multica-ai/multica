/**
 * @vitest-environment jsdom
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, renderHook } from "@testing-library/react";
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

const request = { email: "a@example.com", code: "123456", workspace_ids_to_delete: [] };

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
    qc.getQueryCache().build(qc, { queryKey: accountDeletionKeys.preflight(), gcTime: Infinity });
    qc.setQueryData(accountDeletionKeys.preflight(), preflight);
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

    expect(qc.getQueryData(accountDeletionKeys.preflight())).toEqual(next);
  });

  it("marks the preflight stale when a changed answer carries none", async () => {
    deleteAccount.mockRejectedValue(new ApiError("changed", 409, "", { code: "account_deletion_changed" }));
    const { result } = renderHook(() => useDeleteAccount(), { wrapper: wrapper(qc) });

    await act(async () => {
      await result.current.mutateAsync(request).catch(() => {});
    });

    expect(qc.getQueryState(accountDeletionKeys.preflight())?.isInvalidated).toBe(true);
  });

  it("puts the blockers a code request runs into on the preflight", async () => {
    const blockers = [{ kind: "sole_owner", workspace: shared }];
    sendAccountDeletionCode.mockRejectedValue(
      new ApiError("blocked", 409, "", { code: "account_deletion_blocked", blockers }),
    );
    const { result } = renderHook(() => useSendAccountDeletionCode(), { wrapper: wrapper(qc) });

    await act(async () => {
      await result.current.mutateAsync("a@example.com").catch(() => {});
    });

    expect(qc.getQueryData(accountDeletionKeys.preflight())).toEqual({ ...preflight, blockers, can_delete: false });
  });

  it("leaves the preflight alone for a wrong code", async () => {
    deleteAccount.mockRejectedValue(new ApiError("invalid", 400, "", { code: "invalid_code" }));
    const { result } = renderHook(() => useDeleteAccount(), { wrapper: wrapper(qc) });

    await act(async () => {
      await result.current.mutateAsync(request).catch(() => {});
    });

    expect(qc.getQueryData(accountDeletionKeys.preflight())).toEqual(preflight);
    expect(qc.getQueryState(accountDeletionKeys.preflight())?.isInvalidated).toBe(false);
  });
});
