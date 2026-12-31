// @vitest-environment jsdom

import { beforeEach, describe, expect, it, vi } from "vitest";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { Agent } from "@multica/core/types";
import { renderWithI18n } from "../../../test/i18n";

vi.mock("sonner", () => ({
  toast: {
    error: vi.fn(),
    success: vi.fn(),
  },
}));

import { RuntimeConfigTab } from "./runtime-config-tab";

function renderTab(runtimeConfig: Record<string, unknown>) {
  const onSave = vi.fn().mockResolvedValue(undefined);
  const agent = {
    id: "agent-1",
    workspace_id: "ws-1",
    name: "Agent",
    runtime_config: runtimeConfig,
  } as Agent;
  renderWithI18n(<RuntimeConfigTab agent={agent} onSave={onSave} />);
  return onSave;
}

describe("RuntimeConfigTab", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("keeps the runtime brief choice when routing is saved", async () => {
    const user = userEvent.setup();
    const onSave = renderTab({ mode: "local", runtime_brief: "minimal" });

    await user.type(
      screen.getByLabelText("Underlying model override"),
      "openrouter/some-model",
    );
    await user.click(screen.getByRole("button", { name: "Save" }));

    expect(onSave).toHaveBeenCalledWith({
      runtime_config: {
        mode: "local",
        model_override: "openrouter/some-model",
        runtime_brief: "minimal",
      },
    });
  });

  it("saves routing alone for an agent on the full brief", async () => {
    const user = userEvent.setup();
    const onSave = renderTab({ mode: "local" });

    await user.type(
      screen.getByLabelText("Underlying model override"),
      "openrouter/some-model",
    );
    await user.click(screen.getByRole("button", { name: "Save" }));

    expect(onSave).toHaveBeenCalledWith({
      runtime_config: { mode: "local", model_override: "openrouter/some-model" },
    });
  });
});
