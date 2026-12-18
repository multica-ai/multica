// @vitest-environment jsdom

import { describe, it, expect, vi, beforeEach } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { Agent } from "@multica/core/types";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../../locales/en/common.json";
import enAgents from "../../locales/en/agents.json";

const TEST_RESOURCES = { en: { common: enCommon, agents: enAgents } };

const mockListSkills = vi.hoisted(() => vi.fn());
const mockAddAgentSkills = vi.hoisted(() => vi.fn());
const mockSetAgentSkills = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/api", () => ({
  api: {
    listSkills: (...args: unknown[]) => mockListSkills(...args),
    addAgentSkills: (...args: unknown[]) => mockAddAgentSkills(...args),
    setAgentSkills: (...args: unknown[]) => mockSetAgentSkills(...args),
  },
}));

vi.mock("sonner", () => ({ toast: { error: vi.fn(), success: vi.fn() } }));

import { SkillAddDialog } from "./skill-add-dialog";

const agent = {
  id: "agent-1",
  workspace_id: "ws-1",
  skills: [
    { id: "paused", name: "Paused skill", description: "", enabled: false },
    { id: "restricted", name: "Pricing playbook", description: "", enabled: false, restricted: true },
  ],
} as unknown as Agent;

function skillSummary(id: string, name: string) {
  return {
    id,
    workspace_id: "ws-1",
    name,
    description: "",
    config: {},
    created_by: null,
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
    visibility: "workspace",
    visible_to: [],
  };
}

describe("SkillAddDialog", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockListSkills.mockResolvedValue([skillSummary("paused", "Paused skill"), skillSummary("new", "Release checklist")]);
    mockAddAgentSkills.mockResolvedValue(undefined);
  });

  it("adds only the picked skills, leaving existing bindings and their paused state alone", async () => {
    const user = userEvent.setup();
    const onOpenChange = vi.fn();
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
          <SkillAddDialog agent={agent} open onOpenChange={onOpenChange} />
        </QueryClientProvider>
      </I18nProvider>,
    );

    await user.click(await screen.findByText("Release checklist"));
    await user.click(screen.getByRole("button", { name: /Add 1/ }));

    await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false));
    expect(mockAddAgentSkills).toHaveBeenCalledWith("agent-1", { skill_ids: ["new"] });
    expect(mockSetAgentSkills).not.toHaveBeenCalled();
  });
});
