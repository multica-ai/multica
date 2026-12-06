// @vitest-environment jsdom

import { cleanup, fireEvent, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { AgentRuntime, FallbackRuntimeConfig } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import {
  FallbackRuntimesEditor,
  MAX_FALLBACK_RUNTIMES,
} from "./fallback-runtimes-editor";

vi.mock("./inspector/runtime-picker", () => ({
  RuntimePicker: ({
    value,
    onChange,
  }: {
    value: string;
    onChange: (id: string) => void;
  }) => (
    <select
      aria-label="runtime-select"
      value={value}
      onChange={(e) => onChange(e.target.value)}
    >
      <option value="rt-1">rt-1</option>
      <option value="rt-2">rt-2</option>
      <option value="rt-3">rt-3</option>
    </select>
  ),
}));

vi.mock("./inspector/model-picker", () => ({
  ModelPicker: ({
    value,
    onChange,
  }: {
    value: string;
    onChange: (model: string) => void;
  }) => (
    <input
      aria-label="model-input"
      value={value}
      onChange={(e) => onChange(e.target.value)}
    />
  ),
}));

vi.mock("./inspector/thinking-prop-row", () => ({
  ThinkingSettingField: () => null,
}));

vi.mock("./inspector/service-tier-setting-field", () => ({
  ServiceTierSettingField: () => null,
}));

const makeRuntime = (id: string, status: "online" | "offline"): AgentRuntime =>
  ({
    id,
    workspace_id: "ws-1",
    daemon_id: "d-1",
    name: id,
    runtime_mode: "local",
    provider: "claude",
    launch_header: "",
    status,
    device_info: "",
    metadata: {},
    owner_id: "u-1",
    visibility: "public",
    last_seen_at: null,
    created_at: "",
    updated_at: "",
  }) as AgentRuntime;

describe("FallbackRuntimesEditor", () => {
  afterEach(cleanup);

  const runtimes = [
    makeRuntime("rt-1", "online"),
    makeRuntime("rt-2", "online"),
    makeRuntime("rt-3", "offline"),
  ];

  it("renders empty state and adds a fallback entry picking an unused online runtime", () => {
    const onChange = vi.fn();
    renderWithI18n(
      <FallbackRuntimesEditor
        value={[]}
        primaryRuntimeId="rt-1"
        runtimes={runtimes}
        members={[]}
        currentUserId="u-1"
        onChange={onChange}
      />,
    );

    const addButton = screen.getByRole("button", { name: /add fallback/i });
    fireEvent.click(addButton);
    expect(onChange).toHaveBeenCalledWith([{ runtime_id: "rt-2" }]);
  });

  it("supports reordering and removing fallback entries", () => {
    const onChange = vi.fn();
    const initial: FallbackRuntimeConfig[] = [
      { runtime_id: "rt-2", model: "model-a" },
      { runtime_id: "rt-3", model: "model-b" },
    ];
    renderWithI18n(
      <FallbackRuntimesEditor
        value={initial}
        primaryRuntimeId="rt-1"
        runtimes={runtimes}
        members={[]}
        currentUserId="u-1"
        onChange={onChange}
      />,
    );

    const moveDownButtons = screen.getAllByRole("button", { name: /move down/i });
    fireEvent.click(moveDownButtons[0]!);
    expect(onChange).toHaveBeenCalledWith([
      { runtime_id: "rt-3", model: "model-b" },
      { runtime_id: "rt-2", model: "model-a" },
    ]);

    const removeButtons = screen.getAllByRole("button", { name: /remove fallback/i });
    fireEvent.click(removeButtons[0]!);
    expect(onChange).toHaveBeenCalledWith([{ runtime_id: "rt-3", model: "model-b" }]);
  });

  it("disables adding when max entries reached and flags duplicate primary match", () => {
    const fullList: FallbackRuntimeConfig[] = Array.from(
      { length: MAX_FALLBACK_RUNTIMES },
      (_, idx) => ({
        runtime_id: idx === 0 ? "rt-1" : "rt-2",
        model: idx === 0 ? "primary-model" : `model-${idx}`,
      }),
    );

    renderWithI18n(
      <FallbackRuntimesEditor
        value={fullList}
        primaryRuntimeId="rt-1"
        primaryModel="primary-model"
        runtimes={runtimes}
        members={[]}
        currentUserId="u-1"
        onChange={vi.fn()}
      />,
    );

    expect(screen.getByRole("button", { name: /add fallback/i })).toBeDisabled();
    expect(screen.getByText(/duplicate|matches the primary/i)).toBeInTheDocument();
  });
});
