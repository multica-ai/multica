import { QueryClient } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";

const calls = vi.hoisted(() => [] as string[]);
vi.mock("./session-teardown-steps", () => ({
  sessionTeardown: {
    reportAuthSession: () => calls.push("report"),
    resetTabs: () => calls.push("tabs"),
    closeOverlay: () => calls.push("overlay"),
    clearDaemonToken: async () => calls.push("daemon-token"),
    stopDaemon: async () => {
      await Promise.resolve();
      calls.push("daemon-stopped");
    },
  },
}));

import { switchServer } from "./switch-server";

describe("switchServer", () => {
  const selectServer = vi.fn();
  const reload = vi.fn();

  beforeEach(() => {
    calls.length = 0;
    reload.mockReset();
    localStorage.setItem("multica_token", "token-of-the-old-server");
    selectServer.mockReset().mockImplementation(async () => {
      calls.push(`select:${localStorage.getItem("multica_token")}`);
      return { ok: true };
    });
    Object.defineProperty(window, "desktopAPI", {
      configurable: true,
      value: { selectServer },
    });
  });

  // The token names no server: one that survived would go to the new server.
  it("ends the session, daemon included, before the server changes", async () => {
    await switchServer({ kind: "cloud" }, new QueryClient(), reload);

    expect(calls.slice(-3)).toEqual(["daemon-token", "daemon-stopped", "select:null"]);
    expect(reload).toHaveBeenCalledTimes(1);
  });

  it("does not reload when the choice could not be saved", async () => {
    selectServer.mockResolvedValue({ ok: false, reason: "save_failed" });

    await expect(
      switchServer({ kind: "cloud" }, new QueryClient(), reload),
    ).resolves.toEqual({ ok: false, reason: "save_failed" });
    expect(reload).not.toHaveBeenCalled();
  });
});
