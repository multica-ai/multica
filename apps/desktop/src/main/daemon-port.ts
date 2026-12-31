import { readFile } from "fs/promises";
import { isDaemonExternallyManaged, normalizeHostOS } from "./daemon-os";
import { healthPortForProfile, profilePidPath, profilePortPath } from "./daemon-profile";
import { parseDaemonPid } from "./daemon-recovery";

export interface DaemonPortRecord {
  port: number;
  pid: number;
}

export function parseDaemonPortRecord(raw: string): DaemonPortRecord | null {
  try {
    const value: unknown = JSON.parse(raw);
    if (!value || typeof value !== "object") return null;
    const { port, pid } = value as Record<string, unknown>;
    if (
      typeof port !== "number" ||
      !Number.isInteger(port) ||
      port < 1 ||
      port > 65535 ||
      typeof pid !== "number" ||
      !Number.isSafeInteger(pid) ||
      pid < 1
    ) return null;
    return { port, pid };
  } catch {
    return null;
  }
}

export async function readDaemonPortRecord(profile: string): Promise<DaemonPortRecord | null> {
  try {
    return parseDaemonPortRecord(await readFile(profilePortPath(profile), "utf-8"));
  } catch {
    return null;
  }
}

async function readDaemonPid(profile: string): Promise<number | null> {
  try {
    return parseDaemonPid(await readFile(profilePidPath(profile), "utf-8"));
  } catch {
    return null;
  }
}

interface ProfileHealth {
  status?: string;
  profile?: string;
  pid?: number;
  os?: string;
}

// The record can survive a crash or a supervisor handoff. Probe it on every
// call; only a live daemon with the expected identity is allowed to replace the
// profile's legacy port. This also lets Desktop follow a changed port without
// rebuilding its cached profile.
//
// The legacy port is shared by every user of the machine, so a daemon there is
// ours only if its PID is in this account's daemon.port or daemon.pid. Keep in
// sync with daemonIdentityMismatch in server/cmd/multica/cmd_daemon.go.
export async function probeProfileHealth<T extends ProfileHealth>(
  profile: string,
  probe: (port: number) => Promise<T | null>,
  readRecord: () => Promise<DaemonPortRecord | null> = () => readDaemonPortRecord(profile),
  readPid: () => Promise<number | null> = () => readDaemonPid(profile),
): Promise<T | null> {
  const record = await readRecord();
  if (record) {
    const health = await probe(record.port);
    if (
      (health?.status === "running" || health?.status === "starting") &&
      health.profile === profile &&
      health.pid === record.pid
    ) return health;
  }
  const health = await probe(healthPortForProfile(profile));
  if (!health || (health.profile !== undefined && health.profile !== profile)) return null;
  // A daemon in WSL2 keeps its records in the Linux home, out of our sight.
  if (isDaemonExternallyManaged(health.os, normalizeHostOS(process.platform))) return health;
  if (typeof health.pid !== "number") return null;
  return health.pid === record?.pid || health.pid === (await readPid()) ? health : null;
}
