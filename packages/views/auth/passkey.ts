import {
  browserSupportsWebAuthn,
  startAuthentication,
  startRegistration,
  type PublicKeyCredentialCreationOptionsJSON,
  type PublicKeyCredentialRequestOptionsJSON,
} from "@simplewebauthn/browser";
import type { PasskeyCeremony, PasskeyCredentialJSON } from "@multica/core/types";
import { isDesktopApp } from "@multica/ui/hooks/use-mobile";

// Passkeys in the browser (MUL-11964). Everything that touches WebAuthn goes
// through this module, so the screens above it deal in two calls and their
// failures, and tests replace it whole.

/**
 * Whether a passkey can be created or used on this page. A passkey is bound
 * to a web origin: the page has to be served over HTTPS (or from localhost),
 * the browser has to support WebAuthn, and the Desktop app's window is not a
 * web origin at all, so passkeys are used from a browser there.
 *
 * False while rendering on the server; read it in the browser.
 */
export function passkeysUsable(): boolean {
  if (typeof window === "undefined") return false;
  if (isDesktopApp()) return false;
  const { protocol, hostname } = window.location;
  if (protocol !== "https:" && hostname !== "localhost") return false;
  return browserSupportsWebAuthn();
}

/**
 * Asks the browser to create a passkey for a ceremony the server started and
 * resolves with its answer for the server. The same options can be passed
 * again after a dismissed prompt.
 */
export async function createPasskey(options: PasskeyCeremony["options"]): Promise<PasskeyCredentialJSON> {
  const response = await startRegistration({
    optionsJSON: options as unknown as PublicKeyCredentialCreationOptionsJSON,
  });
  return response as unknown as PasskeyCredentialJSON;
}

/**
 * Asks the browser to answer a ceremony with a passkey the account already
 * has and resolves with its answer for the server.
 */
export async function getPasskey(options: PasskeyCeremony["options"]): Promise<PasskeyCredentialJSON> {
  const response = await startAuthentication({
    optionsJSON: options as unknown as PublicKeyCredentialRequestOptionsJSON,
  });
  return response as unknown as PasskeyCredentialJSON;
}

function errorName(err: unknown): string {
  return err instanceof Error ? err.name : "";
}

/**
 * Whether the browser's prompt ended without an answer: the person closed it,
 * it timed out, or another prompt replaced it. Nothing went wrong; the same
 * ceremony can be tried again.
 */
export function isPasskeyPromptDismissed(err: unknown): boolean {
  const name = errorName(err);
  return name === "NotAllowedError" || name === "AbortError";
}

/** Whether creating failed because this device already holds a passkey for the account. */
export function isPasskeyAlreadyOnDevice(err: unknown): boolean {
  return errorName(err) === "InvalidStateError";
}
