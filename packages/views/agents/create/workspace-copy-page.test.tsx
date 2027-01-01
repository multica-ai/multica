// @vitest-environment jsdom

import { ApiError } from "@multica/core/api";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { ComponentProps } from "react";
import type { AgentConfigurationPanel } from "./agent-configuration-panel";
import { renderWithI18n } from "../../test/i18n";
import { WorkspaceCopyPage } from "./workspace-copy-page";

const mocks = vi.hoisted(() => ({
  previewAgentCopy: vi.fn(),
  copyAgentToWorkspace: vi.fn(),
  listWorkspaces: vi.fn(),
  listAgents: vi.fn(),
  listRuntimes: vi.fn(),
  listMembers: vi.fn(),
  listSkills: vi.fn(),
  suggestAgentAvatar: vi.fn().mockResolvedValue(null),
  replace: vi.fn(),
  finish: vi.fn(),
  desktop: false,
  back: vi.fn(),
  success: vi.fn(),
  session: {},
  current: vi.fn(),
}));

vi.mock("@multica/core/api", async (original) => ({
  ...await original<typeof import("@multica/core/api")>(),
  api: mocks,
}));
vi.mock("sonner", () => ({ toast: { success: mocks.success, error: vi.fn() } }));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (select: (state: { user: null }) => unknown) => select({ user: null }),
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "target" }));
vi.mock("@multica/core/paths", () => ({
  paths: { workspace: (slug: string) => ({ agents: () => "/" + slug + "/agents" }) },
  useWorkspacePaths: () => ({ agents: () => "/agents", newAgentDone: (id: string) => "/done/" + id }),
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({ finishPageSession: mocks.desktop ? mocks.finish : undefined, replace: mocks.replace, pageSession: mocks.session, isCurrentPage: mocks.current }),
  useBackOrReplace: () => mocks.back,
}));
vi.mock("./agent-configuration-panel", () => ({
  AgentConfigurationPanel: (props: ComponentProps<typeof AgentConfigurationPanel>) => (
    <>
      <button onClick={() => props.onRuntimeSelect?.("local")}>{props.draft.name}</button>
      <button onClick={() => props.onChange({
        ...props.draft, skillIds: new Set([...props.draft.skillIds, "extra"]),
      })}>Add extra skill</button>
      <button onClick={() => props.onRuntimeSelect?.("qoder")}>Qoder</button>
    </>
  ),
}));

function renderCopy() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <WorkspaceCopyPage source="origin" agentId="agent" />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  mocks.session = {};
  mocks.desktop = false;
  mocks.current.mockReturnValue(true);
  mocks.listWorkspaces.mockResolvedValue([]);
  mocks.listAgents.mockResolvedValue([]);
  mocks.listRuntimes.mockResolvedValue([{ id: "local", status: "online", owner_id: "user", visibility: "public" },
    { id: "qoder", provider: "qoder_cloud", status: "online", owner_id: "user", visibility: "public" }]);
  mocks.listMembers.mockResolvedValue([]);
  mocks.listSkills.mockResolvedValue([{ id: "local-skill", name: "Review" }]);
  mocks.previewAgentCopy.mockResolvedValue(preview);
  mocks.copyAgentToWorkspace.mockResolvedValue({ id: "new" });
});

const preview = {
  source_version: "v1", max_concurrent_tasks: 3, tool_details_visibility: "restricted",
  name: "Reviewer", description: "", instructions: "Read the diff", model: "old-model",
  conversation_starters: [], skill_names: ["Review", "Missing"],
};

afterEach(cleanup);

it.each([
  { scenario: "archived namesake", name: "Reviewer", archivedAt: "2026-01-01T00:00:00Z", conflict: false },
  { scenario: "active namesake", name: "Reviewer", archivedAt: null, conflict: true },
  { scenario: "different name", name: "Writer", archivedAt: null, conflict: false },
])("checks destination name availability for $scenario", async ({ name, archivedAt, conflict }) => {
  mocks.listAgents.mockResolvedValue([{ id: "other", name, archived_at: archivedAt }]);
  renderCopy();
  fireEvent.click(await screen.findByText("Reviewer"));
  await screen.findByRole("checkbox", { name: "Review" });
  const create = screen.getByRole("button", { name: /create agent/i });
  if (conflict) {
    expect(create).toBeDisabled();
  } else {
    expect(create).toBeEnabled();
  }
});

it("requires a destination runtime and explicit skill selection before creating", async () => {
  renderCopy();
  const skill = await screen.findByRole("checkbox", { name: "Review" });
  expect(skill).not.toBeChecked();
  expect(screen.getByText(/Missing ·/)).toBeTruthy();
  const create = screen.getByRole("button", { name: /create agent/i });
  expect(create).toBeDisabled();
  fireEvent.click(skill);
  fireEvent.click(screen.getByText("Reviewer"));
  await waitFor(() => expect(create).toBeEnabled());
  fireEvent.click(create);
  await waitFor(() => expect(mocks.replace).toHaveBeenCalledWith("/done/new"));
  expect(mocks.previewAgentCopy).toHaveBeenCalledWith("origin", "agent", "target");
  expect(mocks.copyAgentToWorkspace).toHaveBeenCalledWith("origin", "agent", "target",
    expect.objectContaining({
      source_version: "v1", runtime_id: "local", permission_mode: "private", skill_ids: ["local-skill"],
      instructions: "Read the diff", model: undefined,
    }));
});

it("toggles only unique matches and preserves manually added skills", async () => {
  mocks.listSkills.mockResolvedValueOnce([
    { id: "review", name: "Review" }, { id: "lint", name: "Lint" },
    { id: "a", name: "Shared" }, { id: "b", name: "Shared" },
    { id: "extra", name: "Extra" },
  ]);
  mocks.previewAgentCopy.mockResolvedValueOnce({
    ...preview, skill_names: ["Review", "Lint", "Shared", "Missing"],
  });
  renderCopy();
  expect(await screen.findByText("Matched 2/4 · Unmatched 2 · Selected 0")).toBeTruthy();
  fireEvent.click(screen.getByText("Reviewer"));
  fireEvent.click(screen.getByText("Add extra skill"));
  fireEvent.click(screen.getByRole("checkbox", { name: "Review" }));
  expect(screen.getByText(/Selected 1$/)).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "Select all matches" }));
  expect(screen.getByText(/Selected 2$/)).toBeTruthy();
  expect(screen.getByRole("checkbox", { name: "Lint" })).toBeChecked();
  fireEvent.click(screen.getByRole("button", { name: "Deselect all matches" }));
  expect(screen.getByText(/Selected 0$/)).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: /create agent/i }));
  await waitFor(() => expect(mocks.copyAgentToWorkspace).toHaveBeenCalledWith(
    "origin", "agent", "target", expect.objectContaining({ skill_ids: ["extra"] }),
  ));
});

it("offers no bulk action when no skills match", async () => {
  mocks.listSkills.mockResolvedValueOnce([]);
  renderCopy();
  expect(await screen.findByText("Matched 0/2 · Unmatched 2 · Selected 0")).toBeTruthy();
  expect(screen.queryByRole("button", { name: "Select all matches" })).toBeNull();
});

it("does not create an agent when cancelled", async () => {
  renderCopy();
  fireEvent.click(await screen.findByRole("button", { name: /cancel/i }));
  expect(mocks.back).toHaveBeenCalled();
  expect(mocks.copyAgentToWorkspace).not.toHaveBeenCalled();
});

it("finishes the desktop tab before returning to the source workspace", async () => {
  mocks.desktop = true;
  mocks.listWorkspaces.mockResolvedValue([{ id: "origin", slug: "source" }]);
  renderCopy();
  fireEvent.click(await screen.findByRole("button", { name: /cancel/i }));
  expect(mocks.finish).toHaveBeenCalledWith("/agents", { dismiss: true });
  expect(mocks.replace).toHaveBeenCalledWith("/source/agents");
  expect(mocks.finish).toHaveBeenCalledBefore(mocks.replace);
});

it("never opens an editable draft on access failure", async () => {
  mocks.previewAgentCopy.mockRejectedValueOnce(new Error("Access denied"));
  renderCopy();
  expect((await screen.findByRole("alert")).textContent).toContain("Access denied");
  expect(screen.queryByText("Reviewer")).toBeNull();
});

it("keeps edits in one desktop tab only and clears them when cancelled", async () => {
  const tab = mocks.session;
  const first = renderCopy();
  fireEvent.click(await screen.findByRole("checkbox", { name: "Review" }));
  fireEvent.click(screen.getByText("Reviewer"));
  await waitFor(() => expect(screen.getByRole("button", { name: "Create agent" })).toBeEnabled());
  first.unmount();

  mocks.session = {};
  const second = renderCopy();
  expect(await screen.findByRole("checkbox", { name: "Review" })).not.toBeChecked();
  second.unmount();

  mocks.session = tab;
  const restored = renderCopy();
  expect(await screen.findByRole("checkbox", { name: "Review" })).toBeChecked();
  expect(screen.getByRole("button", { name: "Create agent" })).toBeEnabled();
  fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
  restored.unmount();
  renderCopy();
  expect(await screen.findByRole("checkbox", { name: "Review" })).not.toBeChecked();
});

it("keeps a late completion from taking over a different tab", async () => {
  mocks.desktop = true;
  let finish!: (result: { id: string }) => void;
  mocks.copyAgentToWorkspace.mockReturnValueOnce(new Promise((resolve) => { finish = resolve; }));
  const view = renderCopy();
  fireEvent.click(await screen.findByText("Reviewer"));
  const create = screen.getByRole("button", { name: "Create agent" });
  await waitFor(() => expect(create).toBeEnabled());
  fireEvent.click(create);
  await waitFor(() => expect(screen.getByRole("button", { name: "Cancel" })).toBeDisabled());
  expect(screen.getByRole("button", { name: "Close" })).toBeDisabled();
  view.unmount();
  finish({ id: "new" });
  await waitFor(() => expect(mocks.success).toHaveBeenCalled());
  expect(mocks.finish).toHaveBeenCalledWith("/done/new");
  expect(mocks.replace).not.toHaveBeenCalled();
});

it("checks the active tab even before React unmounts the previous page", async () => {
  renderCopy();
  fireEvent.click(await screen.findByText("Reviewer"));
  const create = screen.getByRole("button", { name: "Create agent" });
  await waitFor(() => expect(create).toBeEnabled());
  mocks.current.mockReturnValue(false);
  fireEvent.click(create);
  await waitFor(() => expect(mocks.success).toHaveBeenCalled());
  expect(mocks.replace).not.toHaveBeenCalled();
});

it("blocks creation until the failed skill lookup is retried", async () => {
  mocks.listSkills.mockRejectedValueOnce(new Error("Offline"));
  renderCopy();
  fireEvent.click(await screen.findByText("Reviewer"));
  const retry = await screen.findByRole("button", { name: "Try again" });
  const create = screen.getByRole("button", { name: "Create agent" });
  expect(create).toBeDisabled();
  fireEvent.click(retry);
  expect(await screen.findByRole("checkbox", { name: "Review" })).not.toBeChecked();
  expect(create).toBeEnabled();
});

it("explains Qoder exclusions and restores selections on switching back", async () => {
  renderCopy();
  fireEvent.click(await screen.findByRole("checkbox", { name: "Review" }));
  fireEvent.click(screen.getByText("Qoder"));
  expect(screen.getByText(/Qoder Cloud Agents ignores/)).toHaveTextContent("Review");
  expect(screen.queryByRole("checkbox", { name: "Review" })).toBeNull();
  fireEvent.click(screen.getByText("Reviewer"));
  expect(screen.getByRole("checkbox", { name: "Review" })).toBeChecked();
});

it("blocks a stale draft and requires a fresh preview and runtime selection", async () => {
  mocks.copyAgentToWorkspace.mockRejectedValueOnce(new ApiError("changed", 412, "Precondition Failed"));
  renderCopy();
  fireEvent.click(await screen.findByText("Reviewer"));
  expect(screen.getByText(/Concurrency · 3/)).toBeTruthy();
  const create = screen.getByRole("button", { name: "Create agent" });
  await waitFor(() => expect(create).toBeEnabled());
  fireEvent.click(create);
  const restart = await screen.findByRole("button", { name: "Restart copy" });
  expect(screen.queryByRole("button", { name: "Create agent" })).toBeNull();
  mocks.previewAgentCopy.mockResolvedValueOnce({
    name: "Updated", source_version: "v2", max_concurrent_tasks: 5, tool_details_visibility: "everyone",
    description: "", instructions: "", model: "", conversation_starters: [], skill_names: [],
  });
  fireEvent.click(restart);
  expect(await screen.findByText("Updated")).toBeTruthy();
  expect(screen.getByText(/Concurrency · 5/)).toBeTruthy();
  expect(screen.getByRole("button", { name: "Create agent" })).toBeDisabled();
  expect(mocks.copyAgentToWorkspace).toHaveBeenCalledTimes(1);
});
