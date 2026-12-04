import { defaultStorage } from "../platform/storage";
import type { StorageAdapter } from "../types/storage";
import {
  CLOUD_APP_URL,
  normalizeCommandURL,
  type DaemonSetupConfig,
} from "../runtimes/commands";

/**
 * Where an AI coding tool reads the setup manual, and which server it connects
 * to. The manual is served by the web app at `<appUrl>/setup.md`, so a
 * self-hosted deployment hands out its own copy.
 */
export type AiSetupTarget =
  | {
      status: "ready";
      manualUrl: string;
      /** Set only for self-hosted servers; Cloud is the CLI's default. */
      selfHost: { serverUrl: string; appUrl: string } | null;
    }
  | { status: "loading" | "unavailable" };

export function aiSetupTarget(config: DaemonSetupConfig): AiSetupTarget {
  if (config.status === "loading") return { status: "loading" };
  if (config.status !== "ready") return { status: "unavailable" };

  if (config.target === "self_host") {
    const serverUrl = normalizeCommandURL(config.serverUrl);
    const appUrl = normalizeCommandURL(config.appUrl);
    if (!serverUrl || !appUrl) return { status: "unavailable" };
    return {
      status: "ready",
      manualUrl: `${appUrl}/setup.md`,
      selfHost: { serverUrl, appUrl },
    };
  }

  if (config.target !== "cloud") return { status: "unavailable" };
  return { status: "ready", manualUrl: `${CLOUD_APP_URL}/setup.md`, selfHost: null };
}

const aiSetupKey = (wsId: string) => `multica:onboarding:ai-setup:${wsId}`;

/**
 * Whether the user handed this workspace's setup to an AI tool. Persisted so a
 * reload returns to the progress view instead of the method picker while the
 * AI is still working.
 */
export function isAiSetupActive(
  wsId: string,
  storage: StorageAdapter = defaultStorage,
): boolean {
  return storage.getItem(aiSetupKey(wsId)) === "1";
}

export function setAiSetupActive(
  wsId: string,
  active: boolean,
  storage: StorageAdapter = defaultStorage,
): void {
  if (active) storage.setItem(aiSetupKey(wsId), "1");
  else storage.removeItem(aiSetupKey(wsId));
}
