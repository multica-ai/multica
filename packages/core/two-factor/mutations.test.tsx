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
  useBeginTwoFactorPasskeyRegistration,
  useConfirmTwoFactorTotp,
  useDisableTwoFactor,
  useFinishTwoFactorPasskeyRegistration,
  useRegenerateTwoFactorRecoveryCodes,
  useRemoveTwoFactorPasskey,
  useRemoveTwoFactorTotp,
  useRenameTwoFactorPasskey,
  useSendTwoFactorEmailCode,
  useSetupTwoFactorTotp,
} from "./mutations";
import { twoFactorKeys } from "./queries";

const A = "user-a";
const B = "user-b";
const passkey = { id: "passkey-1", name: "Laptop", created_at: "2026-06-01T10:00:00Z", last_used_at: null };
const on: TwoFactorStatus = {
  available: true,
  enabled: true,
  enabled_at: "2026-05-01T10:00:00Z",
  recovery_codes_remaining: 10,
  totp_available: true,
  totp_enabled: true,
  totp_enabled_at: "2026-05-01T10:00:00Z",
  passkeys_available: true,
  passkeys: [passkey],
};
const off: TwoFactorStatus = {
  available: true,
  enabled: false,
  enabled_at: null,
  recovery_codes_remaining: 0,
  totp_available: true,
  totp_enabled: false,
  totp_enabled_at: null,
  passkeys_available: true,
  passkeys: [],
};
const totpProof = { method: "totp" as const, code: "123456" };
const passkeyProof = {
  method: "passkey" as const,
  ceremony: "ceremony-1",
  credential: { id: "credential-1", type: "public-key" },
};
const proof = { userId: A, proof: totpProof };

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
  const setupTwoFactorTotp = vi.fn();
  const removeTwoFactorTotp = vi.fn();
  const beginTwoFactorPasskeyRegistration = vi.fn();
  const finishTwoFactorPasskeyRegistration = vi.fn();
  const renameTwoFactorPasskey = vi.fn();
  const removeTwoFactorPasskey = vi.fn();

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
      setupTwoFactorTotp,
      removeTwoFactorTotp,
      beginTwoFactorPasskeyRegistration,
      finishTwoFactorPasskeyRegistration,
      renameTwoFactorPasskey,
      removeTwoFactorPasskey,
    ]) {
      mock.mockReset();
    }
    setApiInstance({
      sendTwoFactorEmailCode,
      confirmTwoFactorTotp,
      regenerateTwoFactorRecoveryCodes,
      disableTwoFactor,
      setupTwoFactorTotp,
      removeTwoFactorTotp,
      beginTwoFactorPasskeyRegistration,
      finishTwoFactorPasskeyRegistration,
      renameTwoFactorPasskey,
      removeTwoFactorPasskey,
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

  it("passes what authorizes a new method through as it was given", async () => {
    setupTwoFactorTotp.mockResolvedValue({ secret: "S", otpauth_url: "otpauth://totp/x", expires_in: 900 });
    beginTwoFactorPasskeyRegistration.mockResolvedValue({
      ceremony: "ceremony-2",
      options: { challenge: "c" },
      expires_in: 300,
    });
    const setup = renderHook(() => useSetupTwoFactorTotp(), { wrapper: wrapper(qc) });
    const begin = renderHook(() => useBeginTwoFactorPasskeyRegistration(), { wrapper: wrapper(qc) });
    await act(async () => {
      await setup.result.current.mutateAsync({ userId: A, authorization: { emailCode: "123456" } });
      await setup.result.current.mutateAsync({ userId: A, authorization: passkeyProof });
      await begin.result.current.mutateAsync({ userId: A, authorization: totpProof });
    });
    expect(setupTwoFactorTotp).toHaveBeenNthCalledWith(1, { emailCode: "123456" });
    expect(setupTwoFactorTotp).toHaveBeenNthCalledWith(2, passkeyProof);
    expect(beginTwoFactorPasskeyRegistration).toHaveBeenCalledWith(totpProof);
    // Nothing changed on the account yet.
    expect(invalidated(A)).toBe(false);
  });

  it("reads the status again when a recovery code authorized a setup, finished or not", async () => {
    const recoveryProof = { method: "recovery_code" as const, code: "AAAA-BBBB-CCCC-DDDD" };
    setupTwoFactorTotp.mockResolvedValue({ secret: "S", otpauth_url: "otpauth://totp/x", expires_in: 900 });
    beginTwoFactorPasskeyRegistration.mockResolvedValue({
      ceremony: "ceremony-2",
      options: { challenge: "c" },
      expires_in: 300,
    });

    // The code is spent once the server accepts it; the count shown is stale.
    const begin = renderHook(() => useBeginTwoFactorPasskeyRegistration(), { wrapper: wrapper(qc) });
    await act(async () => {
      await begin.result.current.mutateAsync({ userId: A, authorization: recoveryProof });
    });
    expect(invalidated(A)).toBe(true);

    qc.setQueryData(twoFactorKeys.status(A), on);
    const setup = renderHook(() => useSetupTwoFactorTotp(), { wrapper: wrapper(qc) });
    await act(async () => {
      await setup.result.current.mutateAsync({ userId: A, authorization: recoveryProof });
    });
    expect(invalidated(A)).toBe(true);
  });

  it("reads the status again once a passkey is stored or renamed", async () => {
    finishTwoFactorPasskeyRegistration.mockResolvedValue({ passkey, recovery_codes: [] });
    const finish = renderHook(() => useFinishTwoFactorPasskeyRegistration(), { wrapper: wrapper(qc) });
    await act(async () => {
      await finish.result.current.mutateAsync({
        userId: A,
        ceremony: "ceremony-2",
        credential: passkeyProof.credential,
      });
    });
    expect(finishTwoFactorPasskeyRegistration).toHaveBeenCalledWith({
      ceremony: "ceremony-2",
      credential: passkeyProof.credential,
      name: undefined,
    });
    expect(invalidated(A)).toBe(true);

    qc.setQueryData(twoFactorKeys.status(A), on);
    renameTwoFactorPasskey.mockResolvedValue({ ...passkey, name: "Office" });
    const rename = renderHook(() => useRenameTwoFactorPasskey(), { wrapper: wrapper(qc) });
    await act(async () => {
      await rename.result.current.mutateAsync({ userId: A, id: passkey.id, name: "Office" });
    });
    expect(renameTwoFactorPasskey).toHaveBeenCalledWith("passkey-1", "Office");
    expect(invalidated(A)).toBe(true);
  });

  it("takes the server's status when a method is removed, or reads it again without one", async () => {
    const withoutPasskey = { ...on, passkeys: [] };
    removeTwoFactorPasskey.mockResolvedValue(withoutPasskey);
    const removePasskey = renderHook(() => useRemoveTwoFactorPasskey(), { wrapper: wrapper(qc) });
    await act(async () => {
      await removePasskey.result.current.mutateAsync({ userId: A, id: passkey.id, proof: passkeyProof });
    });
    expect(removeTwoFactorPasskey).toHaveBeenCalledWith("passkey-1", passkeyProof);
    expect(qc.getQueryData(twoFactorKeys.status(A))).toEqual(withoutPasskey);
    expect(invalidated(A)).toBe(false);

    // The change went through, but its answer could not be read.
    removeTwoFactorTotp.mockResolvedValue(null);
    const removeTotp = renderHook(() => useRemoveTwoFactorTotp(), { wrapper: wrapper(qc) });
    await act(async () => {
      await removeTotp.result.current.mutateAsync(proof);
    });
    expect(removeTwoFactorTotp).toHaveBeenCalledWith(totpProof);
    expect(invalidated(A)).toBe(true);
  });

  it("leaves the status alone when a passkey was turned down, and reads it again on the last method", async () => {
    removeTwoFactorPasskey.mockRejectedValueOnce(
      new ApiError("passkey failed", 400, "", { code: "passkey_failed" }),
    );
    const { result } = renderHook(() => useRemoveTwoFactorPasskey(), { wrapper: wrapper(qc) });
    await act(async () => {
      await result.current
        .mutateAsync({ userId: A, id: passkey.id, proof: passkeyProof })
        .catch(() => {});
    });
    expect(invalidated(A)).toBe(false);

    removeTwoFactorPasskey.mockRejectedValueOnce(
      new ApiError("last method", 409, "", { code: "two_factor_last_method" }),
    );
    await act(async () => {
      await result.current
        .mutateAsync({ userId: A, id: passkey.id, proof: passkeyProof })
        .catch(() => {});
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
