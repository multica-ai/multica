// @vitest-environment node
import { Alert } from "react-native";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { Issue } from "@multica/core/types";
import { ApiError } from "@/data/api";
import { StandbyBanner } from "./standby-banner";

const mocks = vi.hoisted(() => ({
  previewWorkflowHandoff: vi.fn(),
  mutate: vi.fn(),
  isPending: false,
  checkingHandoff: false,
  setCheckingHandoff: vi.fn(),
  activeTasks: [] as unknown[],
}));

vi.mock("react", async (importOriginal) => ({
  ...(await importOriginal<typeof import("react")>()),
  useState: () => [mocks.checkingHandoff, mocks.setCheckingHandoff],
}));
vi.mock("react-native", () => ({
  Alert: { alert: vi.fn() },
  Pressable: "Pressable",
  View: "View",
}));
vi.mock("@tanstack/react-query", () => ({
  useQuery: () => ({ data: mocks.activeTasks }),
}));
vi.mock("@expo/vector-icons", () => ({ Ionicons: "Ionicons" }));
vi.mock("@/components/ui/text", () => ({ Text: "Text" }));
vi.mock("@/data/api", () => ({
  ApiError: class ApiError extends Error {
    status: number;
    constructor(message: string, status: number) {
      super(message);
      this.status = status;
    }
  },
  api: {
    previewWorkflowHandoff: (...args: unknown[]) => mocks.previewWorkflowHandoff(...args),
  },
}));
vi.mock("@/data/queries/issues", () => ({
  issueActiveTasksOptions: () => ({ queryKey: ["active-tasks"] }),
}));
vi.mock("@/data/mutations/issues", () => ({
  useUpdateIssue: () => ({ mutate: mocks.mutate, isPending: mocks.isPending }),
}));
vi.mock("@/data/workspace-store", () => ({
  useWorkspaceStore: (selector: (s: { currentWorkspaceId: string }) => unknown) =>
    selector({ currentWorkspaceId: "ws-1" }),
}));
vi.mock("@/data/use-actor-name", () => ({
  useActorLookup: () => ({
    getName: (_type: string, id: string) => (id === "agent-b" ? "Agent B" : "Agent A"),
  }),
}));
vi.mock("@/lib/use-issue-statuses", () => ({
  useIssueStatuses: () => ({
    isParked: (status: string) => status === "backlog",
    labelOf: (status: string) => (status === "todo" ? "Todo" : "Backlog"),
  }),
}));
vi.mock("@/lib/use-color-scheme", () => ({
  useColorScheme: () => ({ colorScheme: "light" as const }),
}));
vi.mock("@/lib/theme", () => ({
  THEME: { light: { mutedForeground: "#666" }, dark: { mutedForeground: "#aaa" } },
}));
vi.mock("@/lib/i18n", () => ({
  useT: () => ({ t: (key: string) => key }),
}));

function parkedIssue(overrides: Partial<Issue> = {}): Issue {
  return {
    id: "issue-1",
    workspace_id: "ws-1",
    number: 1,
    identifier: "MUL-1",
    title: "Standby issue",
    description: null,
    status: "backlog",
    priority: "none",
    assignee_type: "agent",
    assignee_id: "agent-a",
    creator_type: "member",
    creator_id: "user-1",
    parent_issue_id: null,
    project_id: "proj-1",
    position: 1,
    stage: null,
    start_date: null,
    due_date: null,
    metadata: {},
    properties: {},
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

function getButton(issue: Issue = parkedIssue()) {
  const tree = StandbyBanner({ issue });
  if (!tree) throw new Error("StandbyBanner rendered null");
  return tree.props.children[1];
}

describe("StandbyBanner workflow handoff confirmation", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mocks.isPending = false;
    mocks.checkingHandoff = false;
    mocks.activeTasks = [];
  });

  it("confirms workflow handoff before moving to todo so it never silently reassigns", async () => {
    mocks.previewWorkflowHandoff.mockResolvedValue({
      from_status: "backlog",
      to_status: "todo",
      handoff: true,
      workflow_name: "Delivery",
      handler_type: "agent",
      handler_id: "agent-b",
      previous_runs: [],
    });

    const button = getButton();
    await button.props.onPress();

    expect(mocks.previewWorkflowHandoff).toHaveBeenCalledWith("issue-1", "todo", "proj-1");
    expect(mocks.mutate).not.toHaveBeenCalled();
    expect(Alert.alert).toHaveBeenCalledOnce();

    const buttons = vi.mocked(Alert.alert).mock.lastCall?.[2];
    const confirmBtn = buttons?.find((b) => b.style !== "cancel");
    confirmBtn?.onPress?.();
    expect(mocks.mutate).toHaveBeenCalledExactlyOnceWith({ status: "todo" });
  });

  it("moves directly to todo when preview reports no handoff", async () => {
    mocks.previewWorkflowHandoff.mockResolvedValue({
      from_status: "backlog",
      to_status: "todo",
      handoff: false,
      previous_runs: [],
    });

    await getButton().props.onPress();

    expect(Alert.alert).not.toHaveBeenCalled();
    expect(mocks.mutate).toHaveBeenCalledExactlyOnceWith({ status: "todo" });
  });

  it("falls back to direct move only when preview returns 404 on an older backend", async () => {
    mocks.previewWorkflowHandoff.mockRejectedValue(new ApiError("not found", 404));

    await getButton().props.onPress();

    expect(Alert.alert).not.toHaveBeenCalled();
    expect(mocks.mutate).toHaveBeenCalledExactlyOnceWith({ status: "todo" });
  });

  it("surfaces non-404 preview errors instead of silently reassigning", async () => {
    mocks.previewWorkflowHandoff.mockRejectedValue(new ApiError("server error", 500));

    await getButton().props.onPress();

    expect(mocks.mutate).not.toHaveBeenCalled();
    expect(Alert.alert).toHaveBeenCalledOnce();
  });
});
