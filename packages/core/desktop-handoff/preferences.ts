"use client";

import { useCallback, useEffect, useState } from "react";
import { defaultStorage } from "../platform/storage";
import {
  supportsDesktopDeepLinkKind,
  type DesktopDeepLinkKind,
} from "./deep-link";

export type DesktopOS = "macos" | "windows" | "linux";

export const DESKTOP_AUTO_OPEN_STORAGE_KEY = "multica_desktop_auto_open";
export const DESKTOP_CONFIRMED_STORAGE_KEY = "multica_desktop_confirmed";
export const DESKTOP_CONFIRMATION_TTL_MS = 30 * 24 * 60 * 60 * 1000;

export interface ConfirmedDesktopRecord {
  os: DesktopOS;
  confirmedAt: number;
  version?: string;
  source?: "open_click" | "desktop_login";
  kinds?: DesktopDeepLinkKind[];
}

export interface KeyValueStorage {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
  removeItem(key: string): void;
}

const VALID_KINDS = new Set<DesktopDeepLinkKind>([
  "issue",
  "chat",
  "project",
  "doc",
]);

export function isDesktopOS(os: string): os is DesktopOS {
  return os === "macos" || os === "windows" || os === "linux";
}

function defaultBrowserStorage(): KeyValueStorage | null {
  if (typeof window === "undefined") return null;
  return defaultStorage;
}

const autoOpenListeners = new Set<() => void>();

function notifyAutoOpenListeners(): void {
  autoOpenListeners.forEach((listener) => listener());
}

/**
 * Whether automatic handoff to Multica Desktop is enabled on this browser.
 * Defaults to `true` (opt-out) and survives logout.
 */
export function getDesktopAutoOpenPreference(
  storage: KeyValueStorage | null = defaultBrowserStorage(),
): boolean {
  if (!storage) return true;
  try {
    return storage.getItem(DESKTOP_AUTO_OPEN_STORAGE_KEY) !== "false";
  } catch {
    return true;
  }
}

export function setDesktopAutoOpenPreference(
  enabled: boolean,
  storage: KeyValueStorage | null = defaultBrowserStorage(),
): void {
  if (!storage) return;
  try {
    storage.setItem(DESKTOP_AUTO_OPEN_STORAGE_KEY, enabled ? "true" : "false");
  } catch {
    // Storage quota or privacy mode; ignore gracefully.
  }
  notifyAutoOpenListeners();
}

/**
 * React hook for the browser-scoped auto-open preference. Uses an effect to
 * sync from localStorage after mount so SSR and initial hydration never clash.
 */
export function useDesktopAutoOpenPreference(): [
  boolean,
  (enabled: boolean) => void,
] {
  const [enabled, setEnabled] = useState(true);

  useEffect(() => {
    const sync = () => setEnabled(getDesktopAutoOpenPreference());
    sync();
    autoOpenListeners.add(sync);
    const onStorage = (e: StorageEvent) => {
      if (e.key === null || e.key === DESKTOP_AUTO_OPEN_STORAGE_KEY) sync();
    };
    window.addEventListener("storage", onStorage);
    return () => {
      autoOpenListeners.delete(sync);
      window.removeEventListener("storage", onStorage);
    };
  }, []);

  const update = useCallback((next: boolean) => {
    setEnabled(next);
    setDesktopAutoOpenPreference(next);
  }, []);

  return [enabled, update];
}

function readRawConfirmedRecord(
  storage: KeyValueStorage | null,
): ConfirmedDesktopRecord | null {
  if (!storage) return null;
  try {
    const raw = storage.getItem(DESKTOP_CONFIRMED_STORAGE_KEY);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as Partial<ConfirmedDesktopRecord> | null;
    if (!parsed || typeof parsed !== "object") return null;
    if (!parsed.os || !isDesktopOS(parsed.os)) return null;
    if (
      typeof parsed.confirmedAt !== "number" ||
      !Number.isFinite(parsed.confirmedAt)
    ) {
      return null;
    }
    const kinds = Array.isArray(parsed.kinds)
      ? parsed.kinds.filter(
          (k): k is DesktopDeepLinkKind =>
            typeof k === "string" && VALID_KINDS.has(k as DesktopDeepLinkKind),
        )
      : undefined;
    const source =
      parsed.source === "open_click" || parsed.source === "desktop_login"
        ? parsed.source
        : undefined;
    const version =
      typeof parsed.version === "string" && parsed.version.trim() !== ""
        ? parsed.version.trim()
        : undefined;
    return {
      os: parsed.os,
      confirmedAt: parsed.confirmedAt,
      ...(version ? { version } : {}),
      ...(source ? { source } : {}),
      ...(kinds && kinds.length > 0 ? { kinds } : {}),
    };
  } catch {
    return null;
  }
}

export function getConfirmedDesktop(
  os: DesktopOS,
  now = Date.now(),
  storage: KeyValueStorage | null = defaultBrowserStorage(),
): ConfirmedDesktopRecord | null {
  const record = readRawConfirmedRecord(storage);
  if (!record || record.os !== os) return null;
  const age = now - record.confirmedAt;
  if (age < 0 || age > DESKTOP_CONFIRMATION_TTL_MS) return null;
  return record;
}

export interface ConfirmDesktopInput {
  os: DesktopOS;
  version?: string;
  kind?: DesktopDeepLinkKind;
  source?: "open_click" | "desktop_login";
}

/**
 * Record that this browser has a confirmed Multica Desktop installation on
 * `os` (valid for 30 days, persisted across logout).
 */
export function confirmDesktopInstallation(
  input: ConfirmDesktopInput,
  now = Date.now(),
  storage: KeyValueStorage | null = defaultBrowserStorage(),
): void {
  if (!storage) return;
  const existing = getConfirmedDesktop(input.os, now, storage);
  const kinds = new Set<DesktopDeepLinkKind>(existing?.kinds ?? []);
  if (input.kind) kinds.add(input.kind);
  const next: ConfirmedDesktopRecord = {
    os: input.os,
    confirmedAt: now,
    ...(input.version ?? existing?.version
      ? { version: input.version ?? existing?.version }
      : {}),
    ...(input.source ?? existing?.source
      ? { source: input.source ?? existing?.source }
      : {}),
    ...(kinds.size > 0 ? { kinds: [...kinds] } : {}),
  };
  try {
    storage.setItem(DESKTOP_CONFIRMED_STORAGE_KEY, JSON.stringify(next));
  } catch {
    // Ignore storage write errors in restricted browsing modes.
  }
}

/**
 * Renew an *already-existing* browser confirmation and update its cached
 * Desktop version when the server confirms active same-OS Desktop usage,
 * without fabricating confirmation on browsers that never confirmed Desktop.
 */
export function syncConfirmedDesktopVersion(
  os: DesktopOS,
  version: string,
  now = Date.now(),
  storage: KeyValueStorage | null = defaultBrowserStorage(),
): void {
  if (!storage) return;
  const existing = getConfirmedDesktop(os, now, storage);
  if (!existing) return;
  const trimmed = version.trim();
  const next: ConfirmedDesktopRecord = {
    ...existing,
    confirmedAt: now,
    ...(trimmed ? { version: trimmed } : {}),
  };
  try {
    storage.setItem(DESKTOP_CONFIRMED_STORAGE_KEY, JSON.stringify(next));
  } catch {
    // Ignore storage write errors.
  }
}

/**
 * Whether a browser-side confirmation (used when the web tab is logged out)
 * supports opening `kind`. If a version is cached, enforce the same version
 * gate as the logged-in flow; otherwise allow issues (supported since v0.8.2),
 * chats after a Desktop-initiated web login, and any kind explicitly confirmed
 * by clicking "Open in Desktop".
 */
export function confirmedDesktopSupportsKind(
  record: ConfirmedDesktopRecord,
  kind: DesktopDeepLinkKind,
): boolean {
  if (record.version) {
    return supportsDesktopDeepLinkKind(record.version, kind);
  }
  if (kind === "issue") return true;
  if (record.kinds?.includes(kind)) return true;
  if (kind === "chat" && record.source === "desktop_login") return true;
  return false;
}
