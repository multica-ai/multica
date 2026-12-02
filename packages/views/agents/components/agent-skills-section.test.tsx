import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { Agent } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { AgentSkillsSection } from "./agent-skills-section";

vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: { listSkills: vi.fn().mockResolvedValue([]), removeAgentSkill: vi.fn() },
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("./skill-add-dialog", () => ({ SkillAddDialog: () => null }));

function renderSection(agent: Partial<Agent>) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <AgentSkillsSection
        agent={{ id: "agent-1", skills: [], ...agent } as Agent}
        canEdit
        onManage={vi.fn()}
      />
    </QueryClientProvider>,
  );
}

afterEach(cleanup);

describe("AgentSkillsSection restricted skills", () => {
  it("counts skills the viewer can't see next to the visible ones", () => {
    renderSection({
      skills: [{ id: "skill-1", name: "review", description: "" }],
      restricted_skill_count: 2,
    });
    expect(screen.getByText("review")).toBeInTheDocument();
    expect(screen.getByText("2 restricted skills")).toBeInTheDocument();
    expect(
      screen.getByLabelText("2 restricted skills. This agent still uses them, but you don't have access."),
    ).toBeInTheDocument();
    expect(screen.queryByText("No skills assigned")).toBeNull();
  });

  it("shows only visible skills when nothing is hidden", () => {
    renderSection({ skills: [{ id: "skill-1", name: "review", description: "" }] });
    expect(screen.queryByText(/restricted skill/)).toBeNull();
  });
});
