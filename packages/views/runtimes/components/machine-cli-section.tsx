import { CLI_TOOL_LARK_CLI, resolveRuntimeCLIToolStatus } from "@multica/core/runtimes";
import type { AgentRuntime } from "@multica/core/types";
import { MachineLarkCLIRow } from "../../apps/components/lark-cli-readiness";
import type { RuntimeMachine } from "./runtime-machines";
import { UpdateSection } from "./update-section";

/**
 * Pick one runtime the viewer may use as the command channel for a
 * machine-wide daemon update. The viewer may use their own runtime, or a
 * public runtime when they are a workspace owner/admin. An online runtime
 * wins so the daemon can receive the request immediately.
 */
export function machineUpdateRuntime(
  machine: RuntimeMachine,
  currentUserId: string | undefined,
  canManagePublicRuntimes: boolean,
): AgentRuntime | null {
  if (machine.mode !== "local") return null;

  const usable = currentUserId
    ? machine.runtimes.filter(
        (runtime) =>
          runtime.owner_id === currentUserId ||
          (canManagePublicRuntimes && runtime.visibility === "public"),
      )
    : [];
  return (
    usable.find((runtime) => runtime.status === "online") ??
    usable[0] ??
    null
  );
}

/**
 * Whether the machine has a CLI version or update channel to show.
 * A viewer's ability to send an update command must not gate the
 * machine-level version and manager information. The only local machine
 * without anything to report is Desktop's synthesized stopped-daemon row.
 */
export function machineHasCliInfo(
  machine: RuntimeMachine,
  updateRuntime: AgentRuntime | null,
): boolean {
  if (machine.mode !== "local") return !!machine.cliVersion;
  return (
    !!updateRuntime ||
    machine.runtimes.length > 0 ||
    !!machine.cliVersion ||
    !!machine.launchedBy
  );
}

export function MachineCliSection({
  machine,
  currentUserId,
  canManagePublicRuntimes = false,
}: {
  machine: RuntimeMachine;
  currentUserId: string | undefined;
  canManagePublicRuntimes?: boolean;
}) {
  const updateRuntime = machineUpdateRuntime(
    machine,
    currentUserId,
    canManagePublicRuntimes,
  );

  if (!machineHasCliInfo(machine, updateRuntime)) return null;

  if (machine.mode !== "local") {
    return <span className="font-mono">CLI {machine.cliVersion}</span>;
  }

  const larkCLITool =
    machine.runtimes
      .map((rt) => resolveRuntimeCLIToolStatus(rt.metadata, CLI_TOOL_LARK_CLI))
      .find((st) => st !== null && st.status !== "not_installed") ?? null;

  return (
    <div>
      <UpdateSection
        runtimeId={updateRuntime?.id ?? null}
        currentVersion={machine.cliVersion}
        isOnline={updateRuntime?.status === "online"}
        launchedBy={machine.launchedBy}
      />
      {larkCLITool && (
        <MachineLarkCLIRow
          runtimeId={updateRuntime?.id ?? null}
          machineName={machine.title}
          isOnline={updateRuntime?.status === "online"}
          tool={larkCLITool}
        />
      )}
    </div>
  );
}
