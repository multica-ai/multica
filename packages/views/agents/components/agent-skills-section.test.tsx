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
  it("shows a restricted skill by name with a lock and keeps it removable", () => {
    renderSection({
      skills: [
        { id: "skill-1", name: "review", description: "" },
        { id: "skill-2", name: "pricing-playbook", description: "", restricted: true },
      ],
    });
    expect(screen.getByText("review")).toBeInTheDocument();
    expect(
      screen.getByLabelText("pricing-playbook. This agent still uses it, but you don't have access."),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /pricing-playbook/ })).toBeInTheDocument();
  });

  it("marks nothing restricted for skills the viewer can open", () => {
    renderSection({ skills: [{ id: "skill-1", name: "review", description: "" }] });
    expect(screen.queryByLabelText(/don't have access/)).toBeNull();
  });
});
