import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { SquadExportPreview, Workspace } from "@multica/core/types";
import { useSquadImportHandoffStore } from "@multica/core/squads/stores";
import { renderWithI18n } from "../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../navigation";
import { ExportSquadModal } from "./export-squad";

const mocks = vi.hoisted(() => ({
  preview: null as SquadExportPreview | null,
  workspaces: [] as Workspace[],
  openModal: vi.fn(),
  exportSquad: vi.fn(),
  toastSuccess: vi.fn(),
  toastInfo: vi.fn(),
  toastError: vi.fn(),
}));

vi.mock("@tanstack/react-query", () => ({
  useQuery: (options: { queryKey?: readonly unknown[] }) => {
    const key = options.queryKey ?? [];
    if (key[0] === "workspaces") {
      return { data: mocks.workspaces, isPending: false, isError: false };
    }
    return {
      data: mocks.preview,
      isPending: false,
      isError: mocks.preview === null,
    };
  },
}));

vi.mock("@multica/core/api", () => ({
  api: {
    getSquadExportPreview: vi.fn(),
    exportSquad: mocks.exportSquad,
  },
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({ id: "ws-1", slug: "alpha", name: "Alpha" }),
  paths: {
    workspace: (slug: string) => ({ squads: () => `/${slug}/squads` }),
  },
}));
vi.mock("@multica/core/modals", () => ({
  useModalStore: { getState: () => ({ open: mocks.openModal }) },
}));
vi.mock("@multica/core/workspace/queries", () => ({
  workspaceListOptions: () => ({ queryKey: ["workspaces"] }),
}));
vi.mock("../common/actor-avatar", () => ({ ActorAvatar: () => null }));
vi.mock("../workspace/workspace-avatar", () => ({ WorkspaceAvatar: () => null }));
vi.mock("sonner", () => ({
  toast: {
    success: mocks.toastSuccess,
    info: mocks.toastInfo,
    error: mocks.toastError,
  },
}));

const PREVIEW: SquadExportPreview = {
  squad: {
    id: "sq-1",
    name: "JSquad",
    description: "Core engineering squad",
    handoff_mode: "direct",
  },
  members: [
    {
      key: "agent:a-lead",
      member_type: "agent",
      member_id: "a-lead",
      name: "Xeon",
      role: "Squad Leader",
      is_leader: true,
      is_archived: false,
      accessible: true,
      skill_ids: [],
    },
    {
      key: "agent:a-dev",
      member_type: "agent",
      member_id: "a-dev",
      name: "Lambda",
      role: "Principal Engineer",
      is_leader: false,
      is_archived: false,
      accessible: true,
      skill_ids: ["sk-1", "sk-2"],
    },
    {
      key: "member:u-1",
      member_type: "member",
      member_id: "u-1",
      name: "Alex",
      role: "Decision Maker",
      is_leader: false,
      is_archived: false,
      accessible: true,
      skill_ids: [],
    },
    {
      key: "agent:a-private",
      member_type: "agent",
      member_id: "a-private",
      name: "Secret",
      role: "Private",
      is_leader: false,
      is_archived: false,
      accessible: false,
      skill_ids: [],
    },
  ],
  skills: [
    {
      id: "sk-1",
      name: "pr-review",
      description: "Review PRs",
      origin_type: "github",
      source_url: "https://github.com/multica-ai/skills",
      agent_ids: ["a-dev"],
    },
    {
      id: "sk-2",
      name: "local-playbook",
      description: "Playbook",
      origin_type: "manual",
      source_url: "",
      agent_ids: ["a-dev"],
    },
  ],
};

function renderModal(overrides?: Partial<NavigationAdapter>) {
  const onClose = vi.fn();
  const adapter: NavigationAdapter = {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/alpha/squads",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (path) => path,
    ...overrides,
  };
  renderWithI18n(
    <NavigationProvider value={adapter}>
      <ExportSquadModal
        open
        onClose={onClose}
        data={{ squadId: "sq-1", squadName: "JSquad" }}
      />
    </NavigationProvider>,
  );
  return { onClose, adapter };
}

beforeEach(() => {
  mocks.preview = PREVIEW;
  mocks.workspaces = [
    { id: "ws-1", slug: "alpha", name: "Alpha" } as Workspace,
    { id: "ws-2", slug: "beta", name: "Beta" } as Workspace,
  ];
  mocks.openModal.mockReset();
  mocks.exportSquad.mockReset().mockResolvedValue({
    blob: new Blob(["zip-bytes"], { type: "application/zip" }),
    filename: "jsquad.squad",
  });
  mocks.toastSuccess.mockReset();
  mocks.toastInfo.mockReset();
  mocks.toastError.mockReset();
  useSquadImportHandoffStore.getState().setPending(null);
  vi.spyOn(URL, "createObjectURL").mockReturnValue("blob:test");
  vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => {});
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe("ExportSquadModal", () => {
  it("lists members and skills, keeps leader locked, and filters payload on download", async () => {
    const user = userEvent.setup();
    const { onClose } = renderModal();

    expect(screen.getByText("Export JSquad")).toBeInTheDocument();
    expect(screen.getByText("Xeon")).toBeInTheDocument();
    expect(screen.getByText("Lambda")).toBeInTheDocument();
    expect(screen.getByText("Decision Maker")).toBeInTheDocument();
    expect(screen.getByText("Restricted")).toBeInTheDocument();
    expect(screen.getByText("pr-review")).toBeInTheDocument();
    expect(screen.getByText("local-playbook")).toBeInTheDocument();

    // Uncheck Lambda -> skills owned solely by Lambda disappear from export selection.
    await user.click(screen.getByText("Lambda"));
    expect(screen.queryByText("pr-review")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Download .squad" }));
    await waitFor(() => {
      expect(mocks.exportSquad).toHaveBeenCalledWith("sq-1", {
        include_member_keys: ["agent:a-lead", "member:u-1"],
        include_skill_ids: [],
      });
    });
    expect(mocks.toastSuccess).toHaveBeenCalled();
    expect(onClose).toHaveBeenCalled();
  });

  it("hands the exported .squad package off to another workspace via the handoff store", async () => {
    const user = userEvent.setup();
    const { onClose, adapter } = renderModal();

    await user.click(screen.getByRole("button", { name: "Copy to workspace" }));
    await user.click(await screen.findByRole("menuitem", { name: "Beta" }));

    await waitFor(() => {
      expect(adapter.push).toHaveBeenCalledWith("/beta/squads");
    });
    const pending = useSquadImportHandoffStore.getState().takeForWorkspace("beta");
    expect(pending).not.toBeNull();
    expect(pending?.file.name).toBe("jsquad.squad");
    expect(pending?.sourceWorkspaceName).toBe("Alpha");
    expect(onClose).toHaveBeenCalled();
  });

  it("falls back to downloading when the target workspace is open in another desktop window", async () => {
    const user = userEvent.setup();
    const { onClose, adapter } = renderModal({
      workspacesInOtherWindows: () => ["beta"],
    });

    await user.click(screen.getByRole("button", { name: "Copy to workspace" }));
    await user.click(await screen.findByRole("menuitem", { name: "Beta" }));

    await waitFor(() => {
      expect(mocks.toastInfo).toHaveBeenCalled();
    });
    expect(adapter.push).not.toHaveBeenCalled();
    expect(onClose).toHaveBeenCalled();
  });

  it("disables and excludes skills marked unsafe_source_url with guidance", async () => {
    const user = userEvent.setup();
    mocks.preview = {
      ...PREVIEW,
      members: PREVIEW.members.map((m) =>
        m.member_id === "a-dev"
          ? { ...m, skill_ids: ["sk-1", "sk-unsafe"] }
          : m,
      ),
      skills: [
        PREVIEW.skills[0]!,
        {
          id: "sk-unsafe",
          name: "token-skill",
          description: "Has query token",
          origin_type: "github",
          source_url: "",
          unsafe_source_url: true,
          agent_ids: ["a-dev"],
        },
      ],
    };

    renderModal();

    expect(screen.getByText("Unsafe URL")).toBeInTheDocument();
    expect(
      screen.getByText(/cannot be shared until cleaned/i),
    ).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Download .squad" }));
    await waitFor(() => {
      expect(mocks.exportSquad).toHaveBeenCalledWith("sq-1", {
        include_member_keys: ["agent:a-lead", "agent:a-dev", "member:u-1"],
        include_skill_ids: ["sk-1"],
      });
    });
  });

  it("disables and excludes bundled skills marked unsafe_content and surfaces flagged file paths", async () => {
    const user = userEvent.setup();
    mocks.preview = {
      ...PREVIEW,
      members: PREVIEW.members.map((m) =>
        m.member_id === "a-dev"
          ? { ...m, skill_ids: ["sk-2", "sk-unsafe-file"] }
          : m,
      ),
      skills: [
        PREVIEW.skills[1]!,
        {
          id: "sk-unsafe-file",
          name: "secret-script-skill",
          description: "Script has hardcoded token",
          origin_type: "manual",
          source_url: "",
          unsafe_content: true,
          unsafe_files: ["scripts/leak.py"],
          agent_ids: ["a-dev"],
        },
      ],
    };

    renderModal();

    expect(screen.getByText("Sensitive file")).toBeInTheDocument();
    expect(screen.getByText(/scripts\/leak\.py/i)).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Download .squad" }));
    await waitFor(() => {
      expect(mocks.exportSquad).toHaveBeenCalledWith("sq-1", {
        include_member_keys: ["agent:a-lead", "agent:a-dev", "member:u-1"],
        include_skill_ids: ["sk-2"],
      });
    });
  });
});
