// @vitest-environment jsdom

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, screen } from "@testing-library/react";
import { configStore } from "@multica/core/config";
import { QODER_AGENT_ENVIRONMENT_FLAG } from "@multica/core/feature-flags";
import { renderWithI18n } from "../../test/i18n";

const apiMocks = vi.hoisted(() => ({
  getQoderConnection: vi.fn(),
  listQoderWorkspaceEnvironments: vi.fn(),
}));
vi.mock("@multica/core/api", () => ({ api: apiMocks }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));

import { QoderEnvironmentSelect } from "./qoder-environment-select";

beforeEach(() => {
  configStore.getState().setFeatureFlags({
    [QODER_AGENT_ENVIRONMENT_FLAG]: true,
  });
  apiMocks.getQoderConnection.mockResolvedValue({
    environmentId: "env_default",
  });
  apiMocks.listQoderWorkspaceEnvironments.mockResolvedValue([
    { id: "env_default", name: "Web", archivedAt: null, type: "cloud" },
    { id: "env_old", name: "Old", archivedAt: "2026-01-01", type: "cloud" },
    { id: "env_self", name: "Self", archivedAt: null, type: "self_hosted" },
  ]);
});

afterEach(() => {
  cleanup();
  configStore.getState().setFeatureFlags({});
  vi.clearAllMocks();
});

function mount(value = "") {
  renderWithI18n(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <QoderEnvironmentSelect value={value} onChange={vi.fn()} />
    </QueryClientProvider>,
  );
}

describe("QoderEnvironmentSelect", () => {
  it("offers the connection default environment by name", async () => {
    mount();
    expect(
      await screen.findByText("Use connection default environment (Web)"),
    ).toBeInTheDocument();
  });

  it("warns when the selected environment is archived", async () => {
    mount("env_old");
    expect(
      await screen.findByText(
        "The selected environment is archived. Choose another environment.",
      ),
    ).toBeInTheDocument();
  });

  it("warns when the selected environment is unavailable", async () => {
    mount("env_gone");
    expect(
      await screen.findByText(
        "The selected environment env_gone is unavailable. Choose another environment.",
      ),
    ).toBeInTheDocument();
  });

  it("stays hidden while the feature flag is off", () => {
    configStore
      .getState()
      .setFeatureFlags({ [QODER_AGENT_ENVIRONMENT_FLAG]: false });
    mount();
    expect(screen.queryByText("Environment")).not.toBeInTheDocument();
    expect(apiMocks.listQoderWorkspaceEnvironments).not.toHaveBeenCalled();
  });
});
