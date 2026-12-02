import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiError } from "@multica/core/api";
import type { MemberWithUser, Skill, WorkspaceFeatures } from "@multica/core/types";
import { toast } from "sonner";
import enBilling from "../../locales/en/billing.json";
import enSkills from "../../locales/en/skills.json";
import { renderWithI18n } from "../../test/i18n";
import { SkillAccessSection } from "./skill-access-section";

const api = vi.hoisted(() => ({
  listMembers: vi.fn(),
  updateSkill: vi.fn(),
  getWorkspaceFeatures: vi.fn(),
}));
const flags = vi.hoisted(() => ({ skillMemberAccess: true }));

vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api,
}));
vi.mock("@multica/core/config", () => ({
  useFeatureEnabled: (key: string) => key === "skill_member_access" && flags.skillMemberAccess,
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("sonner", () => ({ toast: { error: vi.fn(), success: vi.fn() } }));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));
vi.mock("@multica/core/paths", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  useWorkspacePaths: () => ({ settings: () => "/acme/settings" }),
}));
vi.mock("../../navigation", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  AppLink: ({ href, children }: { href: string; children: React.ReactNode }) => <a href={href}>{children}</a>,
}));

const access = enSkills.detail.access;
const BADGE = enBilling.paid_feature.badge_label;

const MEMBERS = [
  { user_id: "creator", name: "Creator", role: "member" },
  { user_id: "u1", name: "Alice", role: "member" },
  { user_id: "u2", name: "Bob", role: "admin" },
  { user_id: "g1", name: "Guest", role: "guest" },
] as unknown as MemberWithUser[];

function skill(overrides: Partial<Skill> = {}): Skill {
  return {
    id: "skill-1", workspace_id: "ws-1", name: "review", description: "", config: {},
    created_by: "creator", created_at: "2026-11-01T00:00:00Z", updated_at: "2026-11-01T00:00:00Z",
    content: "", files: [], visibility: "workspace", visible_to: [],
    ...overrides,
  };
}

function setPlan(state: "available" | "locked") {
  api.getWorkspaceFeatures.mockResolvedValue({ features: { skill_access_members: state } } satisfies WorkspaceFeatures);
}

function renderSection(value: Skill, canEdit = true) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <SkillAccessSection skill={value} canEdit={canEdit} />
    </QueryClientProvider>,
  );
}

const membersButton = () => screen.getByRole("button", { name: access.choice.members });
const everyoneButton = () => screen.getByRole("button", { name: access.choice.workspace });

describe("SkillAccessSection", () => {
  beforeEach(() => {
    flags.skillMemberAccess = true;
    api.listMembers.mockResolvedValue(MEMBERS);
    api.updateSkill.mockImplementation(async (_id: string, patch: Partial<Skill>) => skill(patch));
    setPlan("available");
  });
  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it("limits the skill to picked members, never offering the creator or guests", async () => {
    renderSection(skill());
    await waitFor(() => expect(membersButton()).toBeEnabled());
    expect(everyoneButton()).toHaveAttribute("aria-pressed", "true");
    fireEvent.click(membersButton());
    const alice = await screen.findByRole("checkbox", { name: "Alice" });
    expect(screen.getByRole("checkbox", { name: "Bob" })).toBeInTheDocument();
    expect(screen.queryByRole("checkbox", { name: "Creator" })).not.toBeInTheDocument();
    expect(screen.queryByRole("checkbox", { name: "Guest" })).not.toBeInTheDocument();
    fireEvent.click(alice);
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(api.updateSkill).toHaveBeenCalledWith("skill-1", { visibility: "members", visible_to: ["u1"] }),
    );
    await waitFor(() => expect(toast.success).toHaveBeenCalled());
  });

  it("lets an editor keep the skill to the creator and admins with nobody picked", async () => {
    renderSection(skill());
    await waitFor(() => expect(membersButton()).toBeEnabled());
    fireEvent.click(membersButton());
    await screen.findByRole("checkbox", { name: "Alice" });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(api.updateSkill).toHaveBeenCalledWith("skill-1", { visibility: "members", visible_to: [] }),
    );
  });

  it("opens a restricted skill to everyone and clears the list", async () => {
    renderSection(skill({ visibility: "members", visible_to: ["u1"] }));
    expect(await screen.findByText("Alice")).toBeInTheDocument();
    expect(screen.getByText(access.members_note)).toBeInTheDocument();
    fireEvent.click(everyoneButton());
    await waitFor(() =>
      expect(api.updateSkill).toHaveBeenCalledWith("skill-1", { visibility: "workspace", visible_to: [] }),
    );
  });

  it("shows a read-only summary to people who can't edit the skill", async () => {
    renderSection(skill({ visibility: "members", visible_to: ["u1"] }), false);
    expect(await screen.findByText("Alice")).toBeInTheDocument();
    expect(screen.getByTestId("skill-access-readout")).toHaveTextContent(access.label.members);
    expect(screen.queryByRole("group", { name: access.group_label })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: BADGE })).not.toBeInTheDocument();
  });

  it("disables limiting access and shows the upgrade badge when the plan lacks it", async () => {
    setPlan("locked");
    renderSection(skill());
    expect(await screen.findByRole("button", { name: BADGE })).toBeInTheDocument();
    expect(membersButton()).toBeDisabled();
    expect(everyoneButton()).toHaveAttribute("aria-pressed", "true");
  });

  it("keeps an existing list reducible but offers nobody new after a downgrade", async () => {
    setPlan("locked");
    renderSection(skill({ visibility: "members", visible_to: ["u1"] }));
    expect(await screen.findByText(enBilling.paid_feature.read_only)).toBeInTheDocument();
    fireEvent.click(membersButton());
    const alice = await screen.findByRole("checkbox", { name: "Alice" });
    expect(screen.queryByRole("checkbox", { name: "Bob" })).not.toBeInTheDocument();
    fireEvent.click(alice);
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(api.updateSkill).toHaveBeenCalledWith("skill-1", { visibility: "members", visible_to: [] }),
    );
  });

  it("is hidden when the deployment doesn't offer it and the skill is open to everyone", () => {
    flags.skillMemberAccess = false;
    renderSection(skill());
    expect(screen.queryByText(access.title)).not.toBeInTheDocument();
  });

  it("still lets an editor reduce an existing list when the deployment doesn't offer it, without an upgrade prompt", async () => {
    flags.skillMemberAccess = false;
    renderSection(skill({ visibility: "members", visible_to: ["u1"] }));
    expect(await screen.findByText("Alice")).toBeInTheDocument();
    fireEvent.click(membersButton());
    expect(await screen.findByRole("checkbox", { name: "Alice" })).toBeInTheDocument();
    expect(screen.queryByRole("checkbox", { name: "Bob" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: BADGE })).not.toBeInTheDocument();
  });

  it("reports a plan refusal with the paid-feature message", async () => {
    api.updateSkill.mockRejectedValue(
      new ApiError("locked", 403, "Forbidden", { code: "feature_locked", feature: "skill_access_members" }),
    );
    renderSection(skill());
    await waitFor(() => expect(membersButton()).toBeEnabled());
    fireEvent.click(membersButton());
    fireEvent.click(await screen.findByRole("checkbox", { name: "Alice" }));
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith(enBilling.paid_feature.locked_error));
  });
});
