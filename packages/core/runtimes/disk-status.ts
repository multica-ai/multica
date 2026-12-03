import { z } from "zod";
import type { AgentRuntime } from "../types";

/**
 * Disk pressure the daemon reports in its heartbeat, stored by the server in
 * `metadata.disk`. While the level is not `ok` the daemon claims no new runs;
 * at `critical` it also stops the runs of the source using the most disk.
 */
export interface RuntimeDiskPressure {
  level: "low" | "critical";
  /** Free space, rounded down by the daemon; null when not reported. */
  freeBytes: number | null;
  lowThresholdBytes: number;
  criticalThresholdBytes: number;
}

const byteCount = z.number().nonnegative().catch(0);

const DiskStatusSchema = z.object({
  // Unknown levels from a newer daemon read as no pressure rather than a
  // warning the UI cannot explain.
  level: z.enum(["ok", "low", "critical"]).catch("ok"),
  free_bytes: z.number().nonnegative().optional().catch(undefined),
  low_threshold_bytes: byteCount,
  critical_threshold_bytes: byteCount,
});

/**
 * The disk pressure an online runtime's daemon last reported, or null when it
 * has room, has not reported, or is offline (an offline runtime's report is
 * stale).
 */
export function readRuntimeDiskPressure(
  runtime: Pick<AgentRuntime, "status" | "metadata">,
): RuntimeDiskPressure | null {
  if (runtime.status !== "online") return null;
  const parsed = DiskStatusSchema.safeParse(runtime.metadata?.disk);
  if (!parsed.success || parsed.data.level === "ok") return null;
  return {
    level: parsed.data.level,
    freeBytes: parsed.data.free_bytes ?? null,
    lowThresholdBytes: parsed.data.low_threshold_bytes,
    criticalThresholdBytes: parsed.data.critical_threshold_bytes,
  };
}
