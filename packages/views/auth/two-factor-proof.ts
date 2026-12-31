"use client";

import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import { classifyTwoFactorError, type TwoFactorFailure } from "@multica/core/two-factor";
import type {
  PasskeyCeremony,
  TwoFactorMethod,
  TwoFactorStatus,
  TwoFactorVerification,
} from "@multica/core/types";
import { useT } from "../i18n";
import { getPasskey, isPasskeyPromptDismissed, passkeysUsable } from "./passkey";
import { isTwoFactorCodeComplete, useTwoFactorFailureMessage } from "./two-factor-code-entry";

const subscribeToNothing = () => () => {};

/**
 * `passkeysUsable()` for rendering: false on the server and while hydrating,
 * the real answer in the browser.
 */
export function usePasskeysUsable(): boolean {
  return useSyncExternalStore(subscribeToNothing, passkeysUsable, () => false);
}

/**
 * The account's methods that work here, most convenient first. Recovery codes
 * are left out: not everything that asks for a second step takes one.
 */
export function verificationMethods(
  status: TwoFactorStatus | undefined,
  passkeysHere: boolean,
): readonly Exclude<TwoFactorMethod, "recovery_code">[] {
  if (!status) return [];
  return [
    ...(passkeysHere && status.passkeys_available && status.passkeys.length > 0
      ? (["passkey"] as const)
      : []),
    ...(status.totp_enabled && status.totp_available ? (["totp"] as const) : []),
  ];
}

export interface TwoFactorProofEntry {
  /** The methods offered, in order. */
  methods: readonly TwoFactorMethod[];
  /** The method being asked for; null when none is offered. */
  method: TwoFactorMethod | null;
  setMethod: (method: TwoFactorMethod) => void;
  code: string;
  setCode: (code: string) => void;
  error: string;
  /** Increments on every rejected code, to replay the shake. */
  shakeKey: number;
  /** A proof is being collected or sent. Stays true once it was accepted. */
  busy: boolean;
  /** Whether `submit` has something to send. */
  canSubmit: boolean;
  /** Sends the typed code, or asks for the passkey and sends its answer. */
  submit: () => void;
  /** Sends `code` now, for the moment the last authenticator digit lands. */
  submitCode: (code: string) => void;
  /** Back to asking, as if nothing had been tried. */
  reset: () => void;
}

/**
 * The state of one prompt for a second step: which method, what was typed,
 * what went wrong. The sign-in step and the settings dialogs render it their
 * own way and share how a proof is collected and what a rejection does.
 */
export function useTwoFactorProofEntry({
  methods,
  beginPasskey,
  onProof,
  onFailure,
  describeFailure,
}: {
  /** The methods to offer here, in order of preference. */
  methods: readonly TwoFactorMethod[];
  /** Starts the passkey ceremony. Needed when `methods` has "passkey". */
  beginPasskey?: () => Promise<PasskeyCeremony>;
  /**
   * Sends the proof with whatever it authorizes. Reject with the server's
   * error to keep asking; once it resolves the entry stays busy, because the
   * caller is moving on.
   */
  onProof: (proof: TwoFactorVerification) => Promise<void>;
  /** Sees every failure first; return true when it has been dealt with. */
  onFailure?: (failure: TwoFactorFailure) => boolean;
  /** A sentence for a failure this prompt words itself; null for the shared one. */
  describeFailure?: (failure: TwoFactorFailure) => string | null;
}): TwoFactorProofEntry {
  const { t } = useT("auth");
  const failureMessage = useTwoFactorFailureMessage();
  const [chosen, setChosen] = useState<TwoFactorMethod | null>(null);
  const [code, setCodeState] = useState("");
  const [error, setError] = useState("");
  const [shakeKey, setShakeKey] = useState(0);
  const [busy, setBusy] = useState(false);
  // Guards a second submit before the first one's render lands.
  const busyRef = useRef(false);
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  // The choice holds only while it is still offered.
  const method = chosen && methods.includes(chosen) ? chosen : (methods[0] ?? null);

  const release = () => {
    busyRef.current = false;
    setBusy(false);
  };

  const fail = (err: unknown) => {
    const failure = classifyTwoFactorError(err);
    if (onFailure?.(failure)) return;
    release();
    setCodeState("");
    if (failure.kind === "invalid_code" || failure.kind === "rate_limited") setShakeKey((k) => k + 1);
    setError(describeFailure?.(failure) ?? failureMessage(failure));
  };

  const send = (proof: TwoFactorVerification) => {
    onProof(proof).then(() => {}, fail);
  };

  const submitCode = (value: string) => {
    if (busyRef.current || method === null || method === "passkey") return;
    if (!isTwoFactorCodeComplete(method, value)) return;
    busyRef.current = true;
    setBusy(true);
    setError("");
    send({ method, code: value.trim() });
  };

  const submitPasskey = () => {
    if (busyRef.current || !beginPasskey) return;
    busyRef.current = true;
    setBusy(true);
    setError("");
    beginPasskey().then((ceremony) => {
      getPasskey(ceremony.options).then(
        (credential) => {
          // Whatever asked for the proof is gone; do not act on its behalf.
          if (!mounted.current) return;
          send({ method: "passkey", ceremony: ceremony.ceremony, credential });
        },
        (err: unknown) => {
          release();
          setError(
            isPasskeyPromptDismissed(err)
              ? t(($) => $.two_factor.passkey_dismissed)
              : t(($) => $.two_factor.passkey_failed),
          );
        },
      );
    }, fail);
  };

  return {
    methods,
    method,
    setMethod: (next) => {
      setChosen(next);
      setCodeState("");
      setError("");
    },
    code,
    setCode: (value) => {
      if (error) setError("");
      setCodeState(value);
    },
    error,
    shakeKey,
    busy,
    canSubmit:
      method === "passkey" ? Boolean(beginPasskey) : method !== null && isTwoFactorCodeComplete(method, code),
    submit: () => (method === "passkey" ? submitPasskey() : submitCode(code)),
    submitCode,
    reset: () => {
      release();
      setCodeState("");
      setError("");
    },
  };
}
