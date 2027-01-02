// @vitest-environment jsdom

import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import type {
  RuntimeModel,
  RuntimeModelListRequest,
} from "@multica/core/types";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../../../locales/en/common.json";
import enAgents from "../../../locales/en/agents.json";
import enIssues from "../../../locales/en/issues.json";

const TEST_RESOURCES = {
  en: { common: enCommon, agents: enAgents, issues: enIssues },
};

const mockInitiateListModels = vi.hoisted(() => vi.fn());
const mockGetListModelsResult = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/api", () => ({
  api: {
    initiateListModels: (...args: unknown[]) =>
      mockInitiateListModels(...args),
    getListModelsResult: (...args: unknown[]) =>
      mockGetListModelsResult(...args),
  },
}));

import { ThinkingPropRow, ThinkingSettingField } from "./thinking-prop-row";

const CLAUDE_MODEL: RuntimeModel = {
  id: "claude-sonnet-4-6",
  label: "Claude Sonnet 4.6",
  default: true,
  thinking: {
    supported_levels: [
      { value: "none", label: "None" },
      { value: "low", label: "Low" },
      { value: "medium", label: "Medium" },
      { value: "high", label: "High" },
    ],
    default_level: "medium",
  },
};

// Model without thinking metadata — what the row sees when the agent's
// model swap landed on a non-thinking runtime, or when the daemon catalog
// shrank and stopped emitting `thinking` for this id.
const NO_THINKING_MODEL: RuntimeModel = {
  id: "gemini-2.5-pro",
  label: "Gemini 2.5 Pro",
  default: true,
};

// Codex flagship: flagged Default and advertises the widest catalog
// (up to `ultra`). For an empty (follow-config) codex model the row must NOT
// borrow this entry's levels — that's the MUL-4347 fix.
const CODEX_DEFAULT_MODEL: RuntimeModel = {
  id: "gpt-5.6-sol",
  label: "GPT-5.6 Sol",
  default: true,
  thinking: {
    supported_levels: [
      { value: "low", label: "Low" },
      { value: "medium", label: "Medium" },
      { value: "high", label: "High" },
      { value: "max", label: "Max" },
      { value: "ultra", label: "Ultra" },
    ],
    default_level: "high",
  },
};

// omp advertises a per-model effort catalog but marks no Default at all, and
// `omp models --json` sorts by provider/id — so no entry here is the one omp
// would actually run for an empty model. It also clamps a requested level to
// whichever model its own default role resolves to, which is why an empty omp
// model must not preview any entry (MUL-7412).
const OMP_MODEL: RuntimeModel = {
  id: "devin/swe-2",
  label: "SWE-2",
  thinking: {
    supported_levels: [
      { value: "off", label: "Off" },
      { value: "medium", label: "Medium" },
      { value: "high", label: "High" },
      { value: "max", label: "Max" },
    ],
  },
};

function listResult(models: RuntimeModel[]): RuntimeModelListRequest {
  return {
    id: "req-1",
    runtime_id: "runtime-1",
    status: "completed",
    models,
    supported: true,
    created_at: "2026-05-20T00:00:00Z",
    updated_at: "2026-05-20T00:00:00Z",
  };
}

function renderRow(
  props: Partial<React.ComponentProps<typeof ThinkingPropRow>> = {},
) {
  const onChange = vi.fn();
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const utils = render(
    // PropRow uses CSS subgrid, so wrap with the same column tracks the
    // inspector parent declares — otherwise the row mounts without a
    // grid context and the column layout warns. Behaviour we care about
    // (visibility + clear flow) is independent of layout.
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      <QueryClientProvider client={queryClient}>
        <div className="grid grid-cols-[auto_1fr] gap-x-2 gap-y-0.5">
          <ThinkingPropRow
            runtimeId="runtime-1"
            runtimeOnline
            provider="claude"
            model="claude-sonnet-4-6"
            value=""
            canEdit
            onChange={onChange}
            {...props}
          />
        </div>
      </QueryClientProvider>
    </I18nProvider>,
  );
  return { ...utils, onChange, queryClient };
}

describe("ThinkingPropRow", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockInitiateListModels.mockResolvedValue(listResult([CLAUDE_MODEL]));
    mockGetListModelsResult.mockResolvedValue(listResult([CLAUDE_MODEL]));
  });

  afterEach(() => {
    cleanup();
  });

  it("offers Kiro's discovered effort levels and saves the selected token", async () => {
    mockInitiateListModels.mockResolvedValue(listResult([{
      id: "claude-opus-4.7",
      label: "claude-opus-4.7",
      default: true,
      thinking: {
        supported_levels: [
          { value: "low", label: "Low" },
          { value: "xhigh", label: "Xhigh" },
          { value: "max", label: "Max" },
        ],
        default_level: "xhigh",
      },
    }]));
    const { onChange } = renderRow({
      provider: "kiro",
      model: "claude-opus-4.7",
    });

    await screen.findByText("Thinking");
    fireEvent.click(screen.getByRole("button"));
    fireEvent.click(await screen.findByText("Max"));
    expect(onChange).toHaveBeenCalledWith("max");
  });

  it("offers discovered OpenCode variants and emits the native token for saving", async () => {
    mockInitiateListModels.mockResolvedValue(listResult([{
      id: "opencode-go/deepseek-v4.1-flash",
      label: "opencode-go/deepseek-v4.1-flash",
      provider: "opencode-go",
      thinking: {
        supported_levels: [
          { value: "low", label: "Low" },
          { value: "high", label: "High" },
          { value: "fast-mode", label: "Fast Mode" },
        ],
      },
    }]));
    const { onChange } = renderRow({
      provider: "opencode",
      model: "opencode-go/deepseek-v4.1-flash",
    });

    await screen.findByText("Thinking");
    fireEvent.click(screen.getByRole("button"));
    fireEvent.click(await screen.findByText("Fast Mode"));
    expect(onChange).toHaveBeenCalledWith("fast-mode");
  });

  it("hides the row when the active model has no thinking levels and nothing is persisted", async () => {
    mockInitiateListModels.mockResolvedValue(listResult([NO_THINKING_MODEL]));
    renderRow({ model: "gemini-2.5-pro", value: "" });

    // ThinkingPropRow returns null when levels are empty and value is
    // empty — both initially (data undefined) and after discovery
    // (NO_THINKING_MODEL has no `thinking` block). The `useQuery` hook
    // runs before the early null return on first render, so the
    // subscription is established and discovery still fires. In
    // production this is also covered by the sibling ModelPicker
    // mounted next to the row in agent-detail-inspector.
    await waitFor(() => {
      expect(mockInitiateListModels).toHaveBeenCalled();
    });
    await waitFor(() => {
      expect(screen.queryByText("Thinking")).toBeNull();
    });
  });

  it("hides the row while the runtime is offline (no query fires)", () => {
    renderRow({ runtimeOnline: false, value: "" });

    // Query disabled when runtimeOnline=false, so no models, levels stay
    // empty, value is empty → row stays hidden.
    expect(screen.queryByText("Thinking")).toBeNull();
    expect(mockInitiateListModels).not.toHaveBeenCalled();
  });

  it("renders the row with the persisted raw token when levels are empty but value is set (stale orphan)", async () => {
    // The agent persisted `thinking_level=xhigh` while it was on a
    // thinking-capable model, then was swapped to gemini (or the CLI
    // catalog shrank). PR1's behavior is daemon-side warn/drop, not a
    // synchronous DB clear, so the frontend must surface the orphan
    // token and let the user clear it explicitly.
    mockInitiateListModels.mockResolvedValue(listResult([NO_THINKING_MODEL]));
    renderRow({ model: "gemini-2.5-pro", value: "xhigh" });

    await screen.findByText("Thinking");
    // The picker chip carries the raw value when it's not in the catalog.
    expect(await screen.findByText("xhigh")).toBeInTheDocument();
  });

  it("clears the orphan value via the picker footer, emitting onChange(\"\")", async () => {
    mockInitiateListModels.mockResolvedValue(listResult([NO_THINKING_MODEL]));
    const { onChange } = renderRow({
      model: "gemini-2.5-pro",
      value: "xhigh",
    });

    // Wait until the row mounts with the orphan value, then open the
    // popover and fire the clear footer. The footer is the only target
    // matching the i18n `thinking_clear_title` copy.
    await screen.findByText("xhigh");
    fireEvent.click(screen.getByRole("button"));
    const clearButton = await screen.findByRole("button", { name: "Follow CLI config" });
    fireEvent.click(clearButton);

    expect(onChange).toHaveBeenCalledWith("");
  });

  it("lets a ZCode model without reasoning metadata clear an old level", async () => {
    mockInitiateListModels.mockResolvedValue(listResult([NO_THINKING_MODEL]));
    const { onChange } = renderRow({ provider: "zcode", model: NO_THINKING_MODEL.id, value: "max" });
    await screen.findByText("max");
    fireEvent.click(screen.getByRole("button"));
    fireEvent.click(await screen.findByRole("button", { name: "Follow CLI config" }));
    expect(onChange).toHaveBeenCalledWith("");
  });

  it("renders the row with the matched label when the model still advertises the value", async () => {
    renderRow({ value: "high" });

    await screen.findByText("Thinking");
    // Both the chip and the tooltip carry "High".
    expect((await screen.findAllByText("High")).length).toBeGreaterThan(0);
  });

  it("renders the row with \"Follow CLI config\" when value is empty and the model exposes levels", async () => {
    renderRow({ value: "" });

    await screen.findByText("Thinking");
    // Empty value means Multica omits --effort, so the local CLI's
    // config decides — chip + tooltip both read "Follow CLI config".
    expect((await screen.findAllByText("Follow CLI config")).length).toBeGreaterThan(0);
  });

  it("inherits the base Claude model catalog for a context-tagged model", async () => {
    renderRow({ model: "claude-sonnet-4-6[1m]", value: "" });

    await screen.findByText("Thinking");
    expect((await screen.findAllByText("Follow CLI config")).length).toBeGreaterThan(0);
  });

  it("hides the picker for an empty codex model — it must not borrow the Default's catalog (MUL-4347)", async () => {
    // Empty model on codex follows config.toml, which can resolve to any
    // installed model. Previewing gpt-5.6-sol's levels (the flagged Default,
    // the only one with `ultra`) would offer a level the real model may not
    // support. With no persisted value the row hides entirely.
    mockInitiateListModels.mockResolvedValue(
      listResult([CODEX_DEFAULT_MODEL]),
    );
    mockGetListModelsResult.mockResolvedValue(
      listResult([CODEX_DEFAULT_MODEL]),
    );
    renderRow({ provider: "codex", model: "", value: "" });

    await waitFor(() => {
      expect(mockInitiateListModels).toHaveBeenCalled();
    });
    await waitFor(() => {
      expect(screen.queryByText("Thinking")).toBeNull();
    });
    // Crucially, `Ultra` from the Default entry is never offered.
    expect(screen.queryByText("Ultra")).toBeNull();
  });

  it("still surfaces a persisted level on an empty codex model so it can be cleared", async () => {
    // The clear-stale path must survive: an already-persisted `ultra` (set
    // before the model was cleared) renders the row so the user can drop it,
    // even though the picker offers no per-model levels.
    mockInitiateListModels.mockResolvedValue(
      listResult([CODEX_DEFAULT_MODEL]),
    );
    mockGetListModelsResult.mockResolvedValue(
      listResult([CODEX_DEFAULT_MODEL]),
    );
    const { onChange } = renderRow({
      provider: "codex",
      model: "",
      value: "ultra",
    });

    await screen.findByText("Thinking");
    expect(await screen.findByText("ultra")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button"));
    const clearButton = await screen.findByRole("button", { name: "Follow CLI config" });
    fireEvent.click(clearButton);
    expect(onChange).toHaveBeenCalledWith("");
  });

  it("still previews the Default model's levels for an empty model on other providers", async () => {
    // Other providers keep the existing behavior: an empty model previews the
    // flagged Default entry's catalog. Only codex and omp are fenced off,
    // because only their empty-model resolution is unknowable here.
    renderRow({ provider: "claude", model: "", value: "" });

    await screen.findByText("Thinking");
    // CLAUDE_MODEL (Default) advertises Low/Medium/High — the picker shows them.
    expect((await screen.findAllByText("Follow CLI config")).length).toBeGreaterThan(0);
  });

  it("hides the picker for an empty omp model — no catalog entry is omp's real default (MUL-7412)", async () => {
    // omp marks no Default and sorts by provider/id, so previewing any entry
    // would offer levels the model omp actually resolves may silently clamp.
    mockInitiateListModels.mockResolvedValue(listResult([OMP_MODEL]));
    mockGetListModelsResult.mockResolvedValue(listResult([OMP_MODEL]));
    renderRow({ provider: "omp", model: "", value: "" });

    await waitFor(() => {
      expect(mockInitiateListModels).toHaveBeenCalled();
    });
    // findByText, not queryByText: the catalog arrives asynchronously, so a
    // synchronous "is it absent yet" check passes before the data could have
    // rendered and would hold even if the row were about to appear. This waits
    // the full timeout and fails if the row ever shows up.
    await expect(screen.findByText("Thinking")).rejects.toThrow();
    // None of the entry's levels leak into the picker.
    expect(screen.queryByText("Max")).toBeNull();
  });

  it("previews the catalog for an omp model that is pinned", async () => {
    // The pinned case is the whole point of the fix: the picker must appear.
    mockInitiateListModels.mockResolvedValue(listResult([OMP_MODEL]));
    mockGetListModelsResult.mockResolvedValue(listResult([OMP_MODEL]));
    renderRow({ provider: "omp", model: "devin/swe-2", value: "" });

    await screen.findByText("Thinking");
    expect(
      (await screen.findAllByText("Follow CLI config")).length,
    ).toBeGreaterThan(0);
  });

  it("still surfaces a persisted level on an empty omp model so it can be cleared", async () => {
    mockInitiateListModels.mockResolvedValue(listResult([OMP_MODEL]));
    mockGetListModelsResult.mockResolvedValue(listResult([OMP_MODEL]));
    const { onChange } = renderRow({
      provider: "omp",
      model: "",
      value: "max",
    });

    await screen.findByText("Thinking");
    expect(await screen.findByText("max")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button"));
    const clearButton = await screen.findByRole("button", { name: "Follow CLI config" });
    fireEvent.click(clearButton);
    expect(onChange).toHaveBeenCalledWith("");
  });

  it("hides the picker for an empty antigravity model and shows it for pinned or legacy-suffixed models", async () => {
    const AGY_MODEL: RuntimeModel = {
      id: "gemini-4-neon",
      label: "Gemini 4 Neon",
      provider: "antigravity",
      thinking: {
        supported_levels: [
          { value: "low", label: "Low" },
          { value: "high", label: "High" },
          { value: "xhigh", label: "Extra high" },
        ],
      },
    };
    mockInitiateListModels.mockResolvedValue(listResult([AGY_MODEL]));
    mockGetListModelsResult.mockResolvedValue(listResult([AGY_MODEL]));

    const { unmount } = renderRow({
      provider: "antigravity",
      model: "",
      value: "",
    });
    await waitFor(() => {
      expect(mockInitiateListModels).toHaveBeenCalled();
    });
    await expect(screen.findByText("Thinking")).rejects.toThrow();
    unmount();

    // Pinned base model renders the thinking picker.
    const pinned = renderRow({
      provider: "antigravity",
      model: "gemini-4-neon",
      value: "",
    });
    await screen.findByText("Thinking");
    pinned.unmount();

    // Legacy effort-suffixed model ID also resolves its base model's levels,
    // displays the built-in tier without writing it back, and lets an explicit
    // override revert to that model tier with empty-string semantics.
    const onLegacyChange = vi.fn();
    const legacyRow = renderRow({
      provider: "antigravity",
      model: "gemini-4-neon-high",
      value: "",
      onChange: onLegacyChange,
    });
    await screen.findByText("Thinking");
    expect((await screen.findAllByText("High (from model)")).length).toBeGreaterThan(0);
    expect(onLegacyChange).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button"));
    expect(await screen.findByText("Extra high")).toBeInTheDocument();
    legacyRow.unmount();

    // Explicit override takes precedence and clears back to "" with model-level copy.
    const onOverrideChange = vi.fn();
    const overrideRow = renderRow({
      provider: "antigravity",
      model: "gemini-4-neon-high",
      value: "low",
      onChange: onOverrideChange,
    });
    await screen.findByText("Thinking");
    expect((await screen.findAllByText("Low")).length).toBeGreaterThan(0);
    fireEvent.click(screen.getByRole("button"));
    const restoreBtn = await screen.findByRole("button", { name: "Restore model level High" });
    fireEvent.click(restoreBtn);
    expect(onOverrideChange).toHaveBeenCalledWith("");
    overrideRow.unmount();

    // General settings field mirrors the same inherited label in read-only and override modes.
    const fieldClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    const onFieldChange = vi.fn();
    const fieldView = render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={fieldClient}>
          <ThinkingSettingField
            label="Thinking"
            runtimeId="rt-1"
            runtimeOnline
            provider="antigravity"
            model="gemini-4-neon-high"
            value=""
            canEdit={false}
            onChange={onFieldChange}
          />
        </QueryClientProvider>
      </I18nProvider>,
    );
    expect(await screen.findByText("High (from model)")).toBeInTheDocument();
    expect(screen.queryByText("Follow CLI config")).toBeNull();
    fieldView.rerender(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={fieldClient}>
          <ThinkingSettingField
            label="Thinking"
            runtimeId="rt-1"
            runtimeOnline
            provider="antigravity"
            model="gemini-4-neon-high"
            value="low"
            canEdit
            onChange={onFieldChange}
          />
        </QueryClientProvider>
      </I18nProvider>,
    );
    fireEvent.click(await screen.findByRole("button", { name: /Thinking/ }));
    fireEvent.click(await screen.findByRole("button", { name: "Restore model level High" }));
    expect(onFieldChange).toHaveBeenCalledWith("");
    fieldView.unmount();

    // Unsupported manual effort suffix stays fail-closed (never borrows Pro levels).
    const PRO_MODEL: RuntimeModel = {
      id: "gemini-3.1-pro",
      label: "Gemini 3.1 Pro",
      provider: "antigravity",
      thinking: {
        supported_levels: [
          { value: "low", label: "Low" },
          { value: "high", label: "High" },
        ],
      },
    };
    mockInitiateListModels.mockResolvedValue(listResult([PRO_MODEL]));
    mockGetListModelsResult.mockResolvedValue(listResult([PRO_MODEL]));
    renderRow({
      provider: "antigravity",
      model: "gemini-3.1-pro-xhigh",
      value: "",
    });
    await waitFor(() => {
      expect(mockInitiateListModels).toHaveBeenCalled();
    });
    await expect(screen.findByText("Thinking")).rejects.toThrow();
  });
});
