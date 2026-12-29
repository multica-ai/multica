// @vitest-environment node
import { describe, expect, it, vi } from "vitest";

import { normalizeHostOS } from "./daemon-os";
import { healthPortForProfile } from "./daemon-profile";
import { parseDaemonPortRecord, probeProfileHealth } from "./daemon-port";

const profile = "desktop-api.multica.ai";

describe("daemon port discovery", () => {
  it("accepts only a live matching profile and PID from daemon.port", async () => {
    const probe = vi.fn(async (port: number) =>
      port === 30001
        ? { status: "running", profile, pid: 42 }
        : null,
    );
    const health = await probeProfileHealth(profile, probe, async () => ({
      port: 30001,
      pid: 42,
    }));
    expect(health?.pid).toBe(42);
    expect(probe).toHaveBeenCalledTimes(1);
  });

  it.each([
    { status: "running", profile, pid: 99 },
    { status: "running", profile: "other", pid: 42 },
    { status: "stopped", profile, pid: 42 },
  ])("ignores a stale record and probes the legacy port: %o", async (stale) => {
    const fallback = { status: "running", profile, pid: 7 };
    const probe = vi.fn(async (port: number) =>
      port === 30001 ? stale : fallback,
    );
    expect(
      await probeProfileHealth(profile, probe, async () => ({ port: 30001, pid: 42 }), async () => 7),
    ).toEqual(fallback);
    expect(probe).toHaveBeenLastCalledWith(healthPortForProfile(profile));
  });

  // Another user's Desktop derives the same profile name, and so the same port.
  it("takes a daemon on the shared port only when its PID is recorded here", async () => {
    const daemon = { status: "running", profile, pid: 7 };
    const probe = (health: object) =>
      probeProfileHealth(profile, async () => health, async () => null, async () => 42);
    expect(await probe(daemon)).toBeNull();
    expect(await probe({ status: "running", pid: 7 })).toBeNull();
    expect(await probe({ status: "running", profile })).toBeNull();
    // Older daemons report no profile and write only daemon.pid.
    expect(await probe({ status: "running", pid: 42 })).not.toBeNull();
    // WSL2 behind a Windows Desktop: shown as externally managed, as before.
    const os = normalizeHostOS(process.platform) === "linux" ? "windows" : "linux";
    expect(await probe({ ...daemon, os })).not.toBeNull();
  });

  it("reads a changed port for every poll", async () => {
    let port = 30001;
    const probe = vi.fn(async (candidate: number) =>
      candidate === port ? { status: "starting", profile, pid: 42 } : null,
    );
    const readRecord = async () => ({ port, pid: 42 });
    expect(await probeProfileHealth(profile, probe, readRecord)).not.toBeNull();
    port = 30002;
    expect(await probeProfileHealth(profile, probe, readRecord)).not.toBeNull();
    expect(probe.mock.calls.map(([candidate]) => candidate)).toEqual([30001, 30002]);
  });

  it("rejects malformed records", () => {
    for (const raw of ["", "null", "{}", '{"port":0,"pid":1}', '{"port":65536,"pid":1}', '{"port":30001,"pid":0}']) {
      expect(parseDaemonPortRecord(raw)).toBeNull();
    }
    expect(parseDaemonPortRecord('{"port":30001,"pid":42}')).toEqual({ port: 30001, pid: 42 });
  });
});
