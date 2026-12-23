// @vitest-environment node
import { QueryClient } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { configStore } from "../config";
import { BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG } from "../feature-flags";
import { billingAvailabilityOptions } from "./availability";

const getConfig = vi.hoisted(() => vi.fn());
vi.mock("../api", () => ({ api: { getConfig } }));

const read = () =>
  new QueryClient({ defaultOptions: { queries: { retry: false } } }).fetchQuery(
    billingAvailabilityOptions(),
  );

describe("billingAvailabilityOptions", () => {
  beforeEach(() => {
    getConfig.mockReset();
    configStore.getState().setFeatureFlags({ other_flag: false });
  });

  it("turns billing on without touching any other flag", async () => {
    getConfig.mockResolvedValue({
      feature_flags: { [BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG]: true, other_flag: true },
    });

    await expect(read()).resolves.toBe(true);
    expect(configStore.getState().featureFlags).toEqual({
      [BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG]: true,
      other_flag: false,
    });
  });

  it("keeps what is known when the answer omits the switch", async () => {
    configStore.getState().setFeatureFlags({ [BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG]: true });
    getConfig.mockResolvedValue({});

    await expect(read()).resolves.toBe(true);
  });

  it("keeps what is known when the read fails", async () => {
    configStore.getState().setFeatureFlags({ [BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG]: true });
    getConfig.mockRejectedValue(new Error("offline"));

    await expect(read()).rejects.toThrow("offline");
    expect(configStore.getState().featureFlags[BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG]).toBe(true);
  });
});
