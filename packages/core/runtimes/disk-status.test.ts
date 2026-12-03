// @vitest-environment node
import { describe, expect, it } from "vitest";
import { readRuntimeDiskPressure } from "./disk-status";

const GiB = 1024 ** 3;

describe("readRuntimeDiskPressure", () => {
  it("reads a low report from an online runtime", () => {
    expect(
      readRuntimeDiskPressure({
        status: "online",
        metadata: {
          disk: { level: "low", free_bytes: 3 * GiB, total_bytes: 100 * GiB, low_threshold_bytes: 5 * GiB, critical_threshold_bytes: GiB },
        },
      }),
    ).toEqual({ level: "low", freeBytes: 3 * GiB, lowThresholdBytes: 5 * GiB, criticalThresholdBytes: GiB });
  });

  it("returns null with room, without a report, or offline", () => {
    expect(readRuntimeDiskPressure({ status: "online", metadata: { disk: { level: "ok", low_threshold_bytes: 5 * GiB } } })).toBeNull();
    expect(readRuntimeDiskPressure({ status: "online", metadata: {} })).toBeNull();
    expect(readRuntimeDiskPressure({ status: "offline", metadata: { disk: { level: "critical" } } })).toBeNull();
  });

  it("falls back on malformed or unknown values", () => {
    expect(readRuntimeDiskPressure({ status: "online", metadata: { disk: { level: "full" } } })).toBeNull();
    expect(readRuntimeDiskPressure({ status: "online", metadata: { disk: "low" } })).toBeNull();
    expect(
      readRuntimeDiskPressure({ status: "online", metadata: { disk: { level: "critical", free_bytes: "x", low_threshold_bytes: -1 } } }),
    ).toEqual({ level: "critical", freeBytes: null, lowThresholdBytes: 0, criticalThresholdBytes: 0 });
  });
});
