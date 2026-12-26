import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { Agent } from "@multica/core/types";
import type { AgentPresenceDetail } from "@multica/core/agents";
import type { DroppedFileSystemEntry } from "@multica/core/squads";
import { renderWithI18n } from "../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../navigation";
import { ImportSquadModal } from "./import-squad";

const mocks = vi.hoisted(() => ({
  agents: [] as Agent[],
  presenceByAgent: new Map<string, AgentPresenceDetail>(),
  uploadFile: vi.fn(),
  createIssue: vi.fn(),
  invalidateQueries: vi.fn(),
  toastSuccess: vi.fn(),
}));

vi.mock("@tanstack/react-query", () => ({
  useQuery: () => ({ data: mocks.agents, isPending: false }),
  useQueryClient: () => ({ invalidateQueries: mocks.invalidateQueries }),
}));

vi.mock("@multica/core/agents/use-agent-presence", () => ({
  useWorkspacePresenceMap: () => ({
    byAgent: mocks.presenceByAgent,
    loading: false,
  }),
}));

vi.mock("@multica/core/api", () => ({
  api: {
    uploadFile: mocks.uploadFile,
    createIssue: mocks.createIssue,
  },
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/paths", () => ({
  issueRouteRef: (issue: { id: string; identifier?: string | null }) =>
    issue.identifier || issue.id,
  useWorkspacePaths: () => ({
    issueDetail: (ref: string) => `/acme/issues/${ref}`,
    runtimes: () => "/acme/runtimes",
  }),
}));
vi.mock("@multica/core/issues/queries", () => ({
  issueKeys: { all: () => ["issues"] },
}));
vi.mock("@multica/core/workspace/queries", () => ({
  agentListOptions: () => ({ queryKey: ["agents"] }),
}));
vi.mock("../common/actor-avatar", () => ({ ActorAvatar: () => null }));
vi.mock("sonner", () => ({
  toast: { success: mocks.toastSuccess, error: vi.fn() },
}));

function makeAgent(overrides: Partial<Agent>): Agent {
  return {
    id: "a-1",
    workspace_id: "ws-1",
    name: "Worker",
    description: "",
    avatar_url: null,
    status: "idle",
    runtime_id: "rt-1",
    runtime_mode: "local",
    runtime_config: {},
    visibility: "workspace",
    max_concurrent_tasks: 1,
    owner_id: null,
    archived_at: null,
    archived_by: null,
    created_at: "2026-10-01T00:00:00Z",
    updated_at: "2026-10-01T00:00:00Z",
    ...overrides,
  } as Agent;
}

function presence(
  availability: AgentPresenceDetail["availability"],
): AgentPresenceDetail {
  return {
    availability,
    workload: "idle",
    runningCount: 0,
    queuedCount: 0,
    capacity: 1,
  };
}

function renderModal(data?: Record<string, unknown> | null) {
  const onClose = vi.fn();
  const adapter: NavigationAdapter = {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/acme/squads",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (path) => path,
  };
  renderWithI18n(
    <NavigationProvider value={adapter}>
      <ImportSquadModal open onClose={onClose} data={data} />
    </NavigationProvider>,
  );
  return { onClose, adapter };
}

beforeEach(() => {
  mocks.agents = [
    makeAgent({ id: "a-worker", name: "Builder", status: "idle" }),
    makeAgent({
      id: "a-mika",
      name: "Mika",
      status: "idle",
      system_key: "mika",
    } as Partial<Agent>),
  ];
  mocks.presenceByAgent = new Map([
    ["a-worker", presence("online")],
    ["a-mika", presence("online")],
  ]);
  mocks.uploadFile.mockReset().mockResolvedValue({
    id: "att-1",
    filename: "jsquad.squad",
    url: "/api/files/att-1/jsquad.squad",
    download_url: "https://files.example/att-1",
    markdown_url: "/api/files/att-1/jsquad.squad",
    content_type: "application/zip",
    size_bytes: 1200,
  });
  mocks.createIssue.mockReset().mockResolvedValue({
    id: "iss-1",
    identifier: "ACME-42",
  });
  mocks.invalidateQueries.mockReset();
  mocks.toastSuccess.mockReset();
});

describe("ImportSquadModal", () => {
  it("defaults to online Mika, uploads an initial .squad package, creates an issue, and navigates to it", async () => {
    const user = userEvent.setup();
    const initialFile = new File(["zip"], "jsquad.squad", {
      type: "application/zip",
    });
    const { onClose, adapter } = renderModal({
      initialFile,
      squadName: "JSquad",
      sourceWorkspaceName: "Origin WS",
    });

    expect(screen.getByText("jsquad.squad")).toBeInTheDocument();
    expect(screen.getByText(/from Origin WS/)).toBeInTheDocument();
    expect(screen.getByText("Mika")).toBeInTheDocument();

    await user.type(
      screen.getByLabelText("Customization"),
      "Bind all agents to local Claude runtime",
    );
    await user.click(screen.getByRole("button", { name: "Start import" }));

    await waitFor(() => {
      expect(mocks.uploadFile).toHaveBeenCalledWith(initialFile);
      expect(mocks.createIssue).toHaveBeenCalledWith(
        expect.objectContaining({
          title: "Import squad: JSquad",
          status: "todo",
          assignee_type: "agent",
          assignee_id: "a-mika",
          attachment_ids: ["att-1"],
        }),
      );
    });
    const payload = mocks.createIssue.mock.calls[0]?.[0] as {
      description: string;
    };
    expect(payload.description).toContain("Bind all agents to local Claude runtime");
    expect(payload.description).toContain("!file[jsquad.squad](/api/files/att-1/jsquad.squad)");
    expect(onClose).toHaveBeenCalled();
    expect(adapter.push).toHaveBeenCalledWith("/acme/issues/ACME-42");
  });

  it("picks another online agent when Mika's runtime is offline even if agent.status is idle", async () => {
    const user = userEvent.setup();
    mocks.presenceByAgent = new Map([
      ["a-mika", presence("offline")],
      ["a-worker", presence("online")],
    ]);
    const initialFile = new File(["zip"], "jsquad.squad", {
      type: "application/zip",
    });

    renderModal({ initialFile, squadName: "JSquad" });

    expect(screen.getByText("Builder")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Start import" }));

    await waitFor(() => {
      expect(mocks.createIssue).toHaveBeenCalledWith(
        expect.objectContaining({
          assignee_id: "a-worker",
        }),
      );
    });
  });

  it("blocks submission and links to Runtimes when every agent runtime is offline", async () => {
    const user = userEvent.setup();
    mocks.presenceByAgent = new Map([
      ["a-mika", presence("offline")],
      ["a-worker", presence("offline")],
    ]);
    const { onClose, adapter } = renderModal({
      initialFile: new File(["zip"], "jsquad.squad", { type: "application/zip" }),
    });

    expect(screen.getByText(/No agents are online right now/i)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Start import" })).toBeDisabled();

    await user.click(screen.getByRole("button", { name: "Open runtimes" }));
    expect(onClose).toHaveBeenCalled();
    expect(adapter.push).toHaveBeenCalledWith("/acme/runtimes");
  });

  it("supports importing from a GitHub URL and blocks credential-bearing URLs inline", async () => {
    const user = userEvent.setup();
    const { adapter } = renderModal();

    await user.click(screen.getByRole("tab", { name: "GitHub URL" }));
    const input = screen.getByPlaceholderText("https://github.com/owner/squad-repo");

    // Credential-bearing URL must be rejected inline and never submitted.
    await user.type(
      input,
      "https://ghp_1234567890abcdefghijklmnopqrstuvwxyz@github.com/multica-ai/engineering-squad?token=secret",
    );
    expect(
      screen.getByRole("alert"),
    ).toHaveTextContent(/credentials, tokens, query parameters/i);
    expect(screen.getByRole("button", { name: "Start import" })).toBeDisabled();

    await user.clear(input);
    await user.type(input, "https://github.com/multica-ai/engineering-squad");
    await user.click(screen.getByRole("button", { name: "Start import" }));

    await waitFor(() => {
      expect(mocks.createIssue).toHaveBeenCalledWith(
        expect.objectContaining({
          title: "Import squad: engineering-squad",
          assignee_type: "agent",
          assignee_id: "a-mika",
          attachment_ids: undefined,
        }),
      );
    });
    expect(mocks.uploadFile).not.toHaveBeenCalled();
    expect(adapter.push).toHaveBeenCalledWith("/acme/issues/ACME-42");
  });

  it("packs a dragged squad folder onto the dropzone through the folder pipeline", async () => {
    renderModal();

    const makeFileEntry = (name: string, text: string): DroppedFileSystemEntry => ({
      isFile: true,
      isDirectory: false,
      name,
      file: (resolve) => resolve(new File([text], name)),
    });
    const folderEntry: DroppedFileSystemEntry = {
      isFile: false,
      isDirectory: true,
      name: "team-folder",
      createReader: () => {
        let read = false;
        return {
          readEntries: (resolve) => {
            if (read) {
              resolve([]);
              return;
            }
            read = true;
            resolve([
              makeFileEntry("SQUAD.md", "---\nname: Dropped Team\nmode: direct\n---\n\nRules."),
            ]);
          },
        };
      },
    };

    const dropHint = screen.getByText(/Drop a \.squad/i);
    const dropZone = dropHint.closest("div.rounded-lg") as HTMLElement;
    fireEvent.drop(dropZone, {
      dataTransfer: {
        items: [{ kind: "file", webkitGetAsEntry: () => folderEntry }],
        files: [],
      },
    });

    await waitFor(() => {
      expect(screen.getByText("dropped-team.squad")).toBeInTheDocument();
    });
    expect(screen.getByText("1 file", { exact: false })).toBeInTheDocument();
  });

  it("disables submission and explains when no runtime-bound agents exist", () => {
    mocks.agents = [makeAgent({ id: "a-no-rt", runtime_id: "" })];
    mocks.presenceByAgent = new Map();
    renderModal({
      initialFile: new File(["zip"], "jsquad.squad", { type: "application/zip" }),
    });

    expect(
      screen.getByText(/No agents with an active runtime in this workspace yet/),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Start import" })).toBeDisabled();
  });
});
