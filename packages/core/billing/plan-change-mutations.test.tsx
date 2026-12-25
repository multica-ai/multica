// @vitest-environment jsdom

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { api } from "../api";
import { autopilotKeys } from "../autopilots/queries";
import { appCallUsageKeys } from "./app-call-limit";
import { guestLimitKeys } from "./guest-limit";
import { memberLimitKeys } from "./member-limit";
import { workspaceFeatureKeys } from "./paid-features";
import { storageUsageKeys } from "./storage-limit";
import {
  useCancelScheduledWorkspacePlanChange,
  useChangeWorkspacePlan,
  useStartWorkspaceTrial,
} from "./workspace-subscription-mutations";
import { workspaceSubscriptionKeys } from "./workspace-subscription-queries";

vi.mock("../api", () => ({
  api: {
    cancelScheduledWorkspacePlanChange: vi.fn(),
    changeWorkspacePlan: vi.fn(),
    startWorkspaceTrial: vi.fn(),
  },
  ApiError: class ApiError extends Error {},
}));

const planReads = (wsId: string) => [
  workspaceSubscriptionKeys.summary(wsId),
  workspaceFeatureKeys.all(wsId),
  autopilotKeys.usage(wsId),
  appCallUsageKeys.all(wsId),
  storageUsageKeys.all(wsId),
  memberLimitKeys.all(wsId),
  guestLimitKeys.all(wsId),
];

function setup() {
  const client = new QueryClient();
  for (const wsId of ["ws-1", "ws-2"]) {
    for (const key of planReads(wsId)) client.setQueryData(key, {});
  }
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  );
  const stale = (wsId: string) =>
    planReads(wsId).map((key) => client.getQueryState(key)?.isInvalidated);
  return { wrapper, stale };
}

afterEach(() => vi.clearAllMocks());

describe("plan-changing mutations", () => {
  it("re-reads everything the plan decides after a plan switch, for that workspace only", async () => {
    vi.mocked(api.changeWorkspacePlan).mockResolvedValue(null);
    const { wrapper, stale } = setup();
    const { result } = renderHook(() => useChangeWorkspacePlan("ws-1"), { wrapper });

    await act(() => result.current.mutateAsync({} as never));

    expect(stale("ws-1")).toEqual(planReads("ws-1").map(() => true));
    expect(stale("ws-2")).toEqual(planReads("ws-2").map(() => false));
  });

  it("re-reads everything the plan decides after a trial starts", async () => {
    vi.mocked(api.startWorkspaceTrial).mockResolvedValue(null);
    const { wrapper, stale } = setup();
    const { result } = renderHook(() => useStartWorkspaceTrial("ws-1"), { wrapper });

    await act(() => result.current.mutateAsync(undefined));

    expect(stale("ws-1")).toEqual(planReads("ws-1").map(() => true));
  });

  it.each([
    ["kept", () => Promise.resolve()],
    ["refused", () => Promise.reject(new Error("changed"))],
  ])("re-reads only the summary after a scheduled change is %s", async (_name, answer) => {
    vi.mocked(api.cancelScheduledWorkspacePlanChange).mockImplementation(answer);
    const { wrapper, stale } = setup();
    const { result } = renderHook(() => useCancelScheduledWorkspacePlanChange("ws-1"), { wrapper });

    await act(() => result.current.mutateAsync().catch(() => undefined));

    expect(stale("ws-1")).toEqual(planReads("ws-1").map((_key, index) => index === 0));
  });
});
