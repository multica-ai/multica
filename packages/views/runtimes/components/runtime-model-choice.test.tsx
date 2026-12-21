import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import type { AgentRuntime } from "@multica/core/types";

const modelDropdownSpy = vi.fn();

vi.mock("../../agents/components/model-dropdown", () => ({
  ModelDropdown: (props: {
    runtimeId: string | null;
    runtimeOnline?: boolean;
    value: string;
    onChange: (value: string) => void;
    disabled?: boolean;
    workspaceSlug?: string;
  }) => {
    modelDropdownSpy(props);
    return (
      <div data-testid="model-dropdown">
        <button
          type="button"
          disabled={props.disabled}
          onClick={() => props.onChange("claude-sonnet-4-6")}
        >
          pick model
        </button>
      </div>
    );
  },
}));

vi.mock("../../agents/components/runtime-picker", () => ({
  RuntimePicker: (props: {
    runtimes: AgentRuntime[];
    selectedRuntimeId: string;
    onSelect: (id: string) => void;
    disabled?: boolean;
  }) => (
    <div data-testid="runtime-picker">
      {props.runtimes.map((rt) => (
        <button
          key={rt.id}
          type="button"
          disabled={props.disabled}
          onClick={() => props.onSelect(rt.id)}
        >
          {rt.name}
        </button>
      ))}
    </div>
  ),
}));

import { RuntimeModelChoice } from "./runtime-model-choice";

const RT_A: AgentRuntime = {
  id: "rt-a",
  workspace_id: "ws-1",
  daemon_id: "daemon-1",
  name: "MacBook · Claude",
  runtime_mode: "local",
  provider: "claude",
  status: "online",
  device_info: "macOS",
  metadata: {},
  owner_id: "user-1",
  visibility: "private",
  launch_header: "",
  last_seen_at: "2026-01-01T00:00:00Z",
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

const RT_B: AgentRuntime = {
  ...RT_A,
  id: "rt-b",
  name: "MacBook · Codex",
  provider: "codex",
  status: "offline",
};

describe("RuntimeModelChoice", () => {
  beforeEach(() => {
    modelDropdownSpy.mockClear();
  });

  it("resets the model when switching runtimes", () => {
    const onChange = vi.fn();
    render(
      <RuntimeModelChoice
        runtimes={[RT_A, RT_B]}
        value={{ runtimeId: "rt-a", model: "claude-opus-4-6" }}
        onChange={onChange}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: "MacBook · Codex" }));
    expect(onChange).toHaveBeenCalledWith({ runtimeId: "rt-b", model: "" });
  });

  it("preserves the model when re-selecting the same runtime", () => {
    const onChange = vi.fn();
    render(
      <RuntimeModelChoice
        runtimes={[RT_A, RT_B]}
        value={{ runtimeId: "rt-a", model: "claude-opus-4-6" }}
        onChange={onChange}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: "MacBook · Claude" }));
    expect(onChange).toHaveBeenCalledWith({
      runtimeId: "rt-a",
      model: "claude-opus-4-6",
    });
  });

  it("forwards workspaceSlug and online state to ModelDropdown in list layout", () => {
    const onChange = vi.fn();
    render(
      <RuntimeModelChoice
        layout="list"
        workspaceSlug="acme"
        runtimes={[RT_A, RT_B]}
        value={{ runtimeId: "rt-a", model: "" }}
        onChange={onChange}
      />,
    );

    expect(modelDropdownSpy).toHaveBeenLastCalledWith(
      expect.objectContaining({
        workspaceSlug: "acme",
        runtimeId: "rt-a",
        runtimeOnline: true,
      }),
    );

    fireEvent.click(screen.getByRole("button", { name: "pick model" }));
    expect(onChange).toHaveBeenCalledWith({
      runtimeId: "rt-a",
      model: "claude-sonnet-4-6",
    });
  });
});
