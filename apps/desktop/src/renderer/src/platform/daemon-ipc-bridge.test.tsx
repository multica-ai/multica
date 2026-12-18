import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { runtimeKeys } from "@multica/core/runtimes";
import type { AgentRuntime } from "@multica/core/types";
import type { DaemonStatus } from "../../../shared/daemon-types";
import { useDaemonIPCBridge } from "./daemon-ipc-bridge";

function runtime(id: string, daemonId: string, status: AgentRuntime["status"], lastSeenAt: string): AgentRuntime {
  return {
    id,
    workspace_id: "ws-1",
    daemon_id: daemonId,
    name: id,
    runtime_mode: "local",
    provider: id,
    launch_header: "",
    status,
    device_info: "",
    metadata: {},
    owner_id: null,
    visibility: "private",
    last_seen_at: lastSeenAt,
    created_at: "2026-11-17T00:00:00Z",
    updated_at: "2026-11-17T00:00:00Z",
  } as AgentRuntime;
}

describe("useDaemonIPCBridge", () => {
  let emit: (status: Partial<DaemonStatus>) => void;
  let qc: QueryClient;

  beforeEach(() => {
    qc = new QueryClient();
    Object.defineProperty(window, "daemonAPI", {
      configurable: true,
      value: {
        onStatusChange: (cb: (status: Partial<DaemonStatus>) => void) => {
          emit = (status) => act(() => cb(status));
          return () => {};
        },
      },
    });
    renderHook(() => useDaemonIPCBridge("ws-1"), {
      wrapper: ({ children }: { children: ReactNode }) => (
        <QueryClientProvider client={qc}>{children}</QueryClientProvider>
      ),
    });
  });

  afterEach(() => {
    qc.clear();
    Reflect.deleteProperty(window, "daemonAPI");
  });

  const cached = () => qc.getQueryData<AgentRuntime[]>(runtimeKeys.list("ws-1"));

  it("keeps the server's status for a runtime the running daemon no longer serves", () => {
    // Claude was uninstalled: the server took it offline, the daemon runs on
    // with Codex only.
    const rows = [
      runtime("claude", "d1", "offline", "2026-11-17T10:55:10Z"),
      runtime("codex", "d1", "online", "2026-11-17T12:05:31Z"),
    ];
    qc.setQueryData(runtimeKeys.list("ws-1"), rows);

    emit({ state: "running", daemonId: "d1", agents: ["codex"] });

    expect(cached()).toEqual(rows);
  });

  it("takes every runtime of a stopped daemon offline and leaves other daemons alone", () => {
    qc.setQueryData(runtimeKeys.list("ws-1"), [
      runtime("claude", "d1", "online", "2026-11-17T12:05:31Z"),
      runtime("codex", "d1", "online", "2026-11-17T12:05:31Z"),
      runtime("kimi", "d2", "online", "2026-11-17T12:05:31Z"),
    ]);

    emit({ state: "stopped", daemonId: "d1" });

    expect(cached()?.map((rt) => [rt.id, rt.status])).toEqual([
      ["claude", "offline"],
      ["codex", "offline"],
      ["kimi", "online"],
    ]);
  });
});
