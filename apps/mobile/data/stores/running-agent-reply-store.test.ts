// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useMobileRunningAgentReplyStore } from "./running-agent-reply-store";

const storage = vi.hoisted(() => ({
  getItemAsync: vi.fn(),
  setItemAsync: vi.fn(),
}));

vi.mock("expo-secure-store", () => storage);

describe("useMobileRunningAgentReplyStore", () => {
  beforeEach(() => {
    storage.getItemAsync.mockReset().mockResolvedValue(null);
    storage.setItemAsync.mockReset().mockResolvedValue(undefined);
    useMobileRunningAgentReplyStore.setState({
      runningAgentReply: "steer",
      prefHydrated: false,
    });
  });

  it("hydrates a persisted after_run preference once", async () => {
    storage.getItemAsync.mockResolvedValue("after_run");
    useMobileRunningAgentReplyStore.getState().hydratePreference();
    useMobileRunningAgentReplyStore.getState().hydratePreference();

    await vi.waitFor(() => {
      expect(useMobileRunningAgentReplyStore.getState().runningAgentReply).toBe("after_run");
    });
    expect(storage.getItemAsync).toHaveBeenCalledTimes(1);
    expect(storage.getItemAsync).toHaveBeenCalledWith("running-agent-reply");
  });

  it("persists changes and ignores no-op writes", async () => {
    useMobileRunningAgentReplyStore.getState().setRunningAgentReply("after_run");
    expect(useMobileRunningAgentReplyStore.getState().runningAgentReply).toBe("after_run");
    await vi.waitFor(() => {
      expect(storage.setItemAsync).toHaveBeenCalledTimes(1);
    });
    expect(storage.setItemAsync).toHaveBeenLastCalledWith("running-agent-reply", "after_run");

    useMobileRunningAgentReplyStore.getState().setRunningAgentReply("after_run");
    await Promise.resolve();
    expect(storage.setItemAsync).toHaveBeenCalledTimes(1);

    useMobileRunningAgentReplyStore.getState().setRunningAgentReply("steer");
    expect(useMobileRunningAgentReplyStore.getState().runningAgentReply).toBe("steer");
    await vi.waitFor(() => {
      expect(storage.setItemAsync).toHaveBeenCalledTimes(2);
    });
    expect(storage.setItemAsync).toHaveBeenLastCalledWith("running-agent-reply", "steer");
  });
});
