import { mkdir, readFile, rename, writeFile } from "node:fs/promises";
import { dirname, join } from "node:path";
import type { UpdaterPreferences } from "../shared/updater-types";

export const DEFAULT_UPDATER_PREFERENCES: UpdaterPreferences = {
  automaticUpdates: true,
};

export function updaterPreferencesPath(userDataPath: string): string {
  return join(userDataPath, "updater-preferences.json");
}

function parseUpdaterPreferences(value: unknown): UpdaterPreferences {
  if (typeof value !== "object" || value === null) {
    return { ...DEFAULT_UPDATER_PREFERENCES };
  }

  const candidate = value as {
    automaticUpdates?: unknown;
    dismissedVersion?: unknown;
  };
  const automaticUpdates =
    typeof candidate.automaticUpdates === "boolean"
      ? candidate.automaticUpdates
      : DEFAULT_UPDATER_PREFERENCES.automaticUpdates;
  const dismissedVersion =
    typeof candidate.dismissedVersion === "string" &&
    candidate.dismissedVersion.trim().length > 0
      ? candidate.dismissedVersion.trim()
      : undefined;

  return dismissedVersion !== undefined
    ? { automaticUpdates, dismissedVersion }
    : { automaticUpdates };
}

export async function loadUpdaterPreferences(
  filePath: string,
): Promise<UpdaterPreferences> {
  try {
    return parseUpdaterPreferences(JSON.parse(await readFile(filePath, "utf-8")));
  } catch {
    return { ...DEFAULT_UPDATER_PREFERENCES };
  }
}

export async function saveUpdaterPreferences(
  filePath: string,
  preferences: UpdaterPreferences,
): Promise<void> {
  await mkdir(dirname(filePath), { recursive: true });
  const temporaryPath = `${filePath}.tmp`;
  await writeFile(temporaryPath, JSON.stringify(preferences, null, 2), "utf-8");
  await rename(temporaryPath, filePath);
}
