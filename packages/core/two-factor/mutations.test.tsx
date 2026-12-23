/**
 * @vitest-environment jsdom
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, renderHook } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";

import { setApiInstance } from "../api";
import { ApiError, type ApiClient } from "../api/client";
import type { TwoFactorStatus } from "../types";
import {
  useConfirmTwoFactorTotp,
  useDisableTwoFactor,
  useRegenerateTwoFactorRecoveryCodes,
  useSendTwoFactorEmailCode,
} from "./mutations";
import { twoFactorKeys } from "./queries";

const A = "user-a";
const B = "user-b";
const on: TwoFactorStatus = {
  available: true,
  enabled: true,
  enabled_at: "2026-05-01T10:00:00Z",
  recovery_codes_remaining: 10,
};
const off: TwoFactorStatus = { available: true, enabled: false, enabled_at: null, recovery_codes_remaining: 0 };
const proof = { userId: A, method: "totp" as const, code: "123456" };

function wrapper(qc: QueryClient) {
  return function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
  };
}

describe("two-step verification mutations", () => {
  let qc: QueryClient;
  const sendTwoFactorEmailCode = vi.fn();
  const confirmTwoFactorTotp = vi.fn();
  const regenerateTwoFactorRecoveryCodes = vi.fn();
  const disableTwoFactor = vi.fn();

  const invalidated = (userId: string) => qc.getQueryState(twoFactorKeys.status(userId))?.isInvalidated;

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
    // An observer keeps the entry alive the way the settings section does.
    qc.getQueryCache().build(qc, { queryKey: twoFactorKeys.status(A), gcTime: Infinity });
    qc.setQueryData(twoFactorKeys.status(A), on);
    for (const mock of [
      sendTwoFactorEmailCode,
      confirmTwoFactorTotp,
      regenerateTwoFactorRecoveryCodes,
      disableTwoFactor,
    ]) {
      mock.mockReset();
    }
    setApiInstance({
      sendTwoFactorEmailCode,
      confirmTwoFactorTotp,
      regenerateTwoFactorRecoveryCodes,
      disableTwoFactor,
    } as unknown as ApiClient);
  });

  afterEach(() => qc.clear());

  it("reads the status again once it is on or the codes are replaced", async () => {
    confirmTwoFactorTotp.mockResolvedValue(["AAAA-BBBB-CCCC-DDDD"]);
    const confirm = renderHook(() => useConfirmTwoFactorTotp(), { wrapper: wrapper(qc) });
    await act(async () => {
      await confirm.result.current.mutateAsync({ userId: A, code: "123456" });
    });
    expect(confirmTwoFactorTotp).toHaveBeenCalledWith("123456");
    expect(invalidated(A)).toBe(true);

    qc.setQueryData(twoFactorKeys.status(A), on);
    expect(invalidated(A)).toBe(false);
    regenerateTwoFactorRecoveryCodes.mockResolvedValue(["EEEE-FFFF-GGGG-HHHH"]);
    const regenerate = renderHook(() => useRegenerateTwoFactorRecoveryCodes(), { wrapper: wrapper(qc) });
    await act(async () => {
      await regenerate.result.current.mutateAsync(proof);
    });
    expect(regenerateTwoFactorRecoveryCodes).toHaveBeenCalledWith({ method: "totp", code: "123456" });
    expect(invalidated(A)).toBe(true);
  });

  it("takes the server's status when it is turned off", async () => {
    disableTwoFactor.mockResolvedValue(off);
    const { result } = renderHook(() => useDisableTwoFactor(), { wrapper: wrapper(qc) });
    await act(async () => {
      await result.current.mutateAsync(proof);
    });
    expect(qc.getQueryData(twoFactorKeys.status(A))).toEqual(off);
  });

  it("leaves the status alone on a wrong code", async () => {
    disableTwoFactor.mockRejectedValue(new ApiError("invalid", 400, "", { code: "invalid_code" }));
    const { result } = renderHook(() => useDisableTwoFactor(), { wrapper: wrapper(qc) });
    await act(async () => {
      await result.current.mutateAsync(proof).catch(() => {});
    });
    expect(qc.getQueryData(twoFactorKeys.status(A))).toEqual(on);
    expect(invalidated(A)).toBe(false);
  });

  it("reads the status again when the server says the one on screen is wrong", async () => {
    sendTwoFactorEmailCode.mockRejectedValue(
      new ApiError("already on", 409, "", { code: "two_factor_already_enabled" }),
    );
    const send = renderHook(() => useSendTwoFactorEmailCode(), { wrapper: wrapper(qc) });
    await act(async () => {
      await send.result.current.mutateAsync({ userId: A }).catch(() => {});
    });
    expect(invalidated(A)).toBe(true);

    qc.setQueryData(twoFactorKeys.status(A), on);
    regenerateTwoFactorRecoveryCodes.mockRejectedValue(
      new ApiError("not on", 409, "", { code: "two_factor_not_enabled" }),
    );
    const regenerate = renderHook(() => useRegenerateTwoFactorRecoveryCodes(), { wrapper: wrapper(qc) });
    await act(async () => {
      await regenerate.result.current.mutateAsync(proof).catch(() => {});
    });
    expect(invalidated(A)).toBe(true);
  });

  it("reads the status again when the answer to turning it on could not be read", async () => {
    confirmTwoFactorTotp.mockRejectedValue(new Error("Invalid recovery codes response"));
    const { result } = renderHook(() => useConfirmTwoFactorTotp(), { wrapper: wrapper(qc) });
    await act(async () => {
      await result.current.mutateAsync({ userId: A, code: "123456" }).catch(() => {});
    });
    expect(invalidated(A)).toBe(true);
  });

  it("writes nothing for an account that is no longer cached", async () => {
    disableTwoFactor.mockResolvedValue(off);
    const { result } = renderHook(() => useDisableTwoFactor(), { wrapper: wrapper(qc) });
    await act(async () => {
      await result.current.mutateAsync({ ...proof, userId: B });
    });
    expect(qc.getQueryState(twoFactorKeys.status(B))).toBeUndefined();
    expect(qc.getQueryData(twoFactorKeys.status(A))).toEqual(on);
  });
});
