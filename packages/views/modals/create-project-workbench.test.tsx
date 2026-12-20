import React from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useProjectDraftStore } from "@multica/core/projects";
import { agentListOptions, memberListOptions } from "@multica/core/workspace/queries";
import { runtimeListOptions } from "@multica/core/runtimes";
import { issueWorkflowKeys } from "@multica/core/issue-workflows";
import type { Agent, AgentRuntime, IssueWorkflow } from "@multica/core/types";
import { renderWithI18n } from "../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../navigation";

const mocks = vi.hoisted(() => ({
  createProject: vi.fn().mockResolvedValue({ id: "p-new" }),
  push: vi.fn(),
  replace: vi.fn(),
}));

vi.mock("@multica/core/auth", () => {
  const state = { user: { id: "user-1" } };
  return {
    useAuthStore: Object.assign(
      (selector: (s: typeof state) => unknown) => selector(state),
      { getState: () => state },
    ),
  };
});

vi.mock("@multica/core/projects/mutations", () => ({
  useCreateProject: () => ({ mutateAsync: mocks.createProject }),
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "workspace-1",
}));

vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({
    id: "workspace-1",
    name: "Test Workspace",
    slug: "test-workspace",
    repos: [],
    feature_flags: { project_workbench_v0: true },
  }),
  useWorkspacePaths: () => ({
    projectDetail: (id: string) => `/test-workspace/projects/${id}`,
    newAgent: () => "/test-workspace/agents/new",
    projects: () => "/test-workspace/projects",
  }),
}));

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "User One" }),
}));

vi.mock("../editor", () => {
  const ContentEditor = React.forwardRef<
    { getMarkdown: () => string },
    { placeholder?: string; defaultValue?: string; onUpdate?: (md: string) => void }
  >(({ placeholder, defaultValue = "", onUpdate }, ref) => {
    const [val, setVal] = React.useState(defaultValue);
    const valRef = React.useRef(val);
    valRef.current = val;
    React.useImperativeHandle(ref, () => ({
      getMarkdown: () => valRef.current,
    }));
    return (
      <textarea
        placeholder={placeholder}
        value={val}
        onChange={(e) => {
          setVal(e.target.value);
          valRef.current = e.target.value;
          onUpdate?.(e.target.value);
        }}
      />
    );
  });
  ContentEditor.displayName = "ContentEditor";

  return {
    ContentEditor,
    TitleEditor: ({
      placeholder,
      defaultValue = "",
      onChange,
      onSubmit,
    }: {
      placeholder?: string;
      defaultValue?: string;
      onChange?: (value: string) => void;
      onSubmit?: () => void;
    }) => {
      const [val, setVal] = React.useState(defaultValue);
      return (
        <input
          placeholder={placeholder}
          value={val}
          onChange={(e) => {
            setVal(e.target.value);
            onChange?.(e.target.value);
          }}
          onKeyDown={(e) => {
            if (e.key === "Enter") {
              e.preventDefault();
              onSubmit?.();
            }
          }}
        />
      );
    },
  };
});

vi.mock("../issues/components/priority-icon", () => ({
  PriorityIcon: () => <span data-testid="priority-icon" />,
}));

vi.mock("../common/actor-avatar", () => ({
  ActorAvatar: () => <span data-testid="actor-avatar" />,
}));

vi.mock("../projects/components/project-start-date-picker", () => ({
  ProjectStartDatePicker: () => <button type="button">Start date</button>,
}));

vi.mock("../projects/components/project-due-date-picker", () => ({
  ProjectDueDatePicker: () => <button type="button">Due date</button>,
}));

vi.mock("@multica/ui/components/ui/dialog", () => ({
  Dialog: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
  DialogContent: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
  DialogTitle: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
}));

vi.mock("@multica/ui/components/ui/dropdown-menu", () => ({
  DropdownMenu: ({ children }: { children: React.ReactNode }) => <>{children}</>,
  DropdownMenuTrigger: ({ render }: { render: React.ReactNode }) => <>{render}</>,
  DropdownMenuContent: ({ children }: { children: React.ReactNode }) => <>{children}</>,
  DropdownMenuGroup: ({ children }: { children: React.ReactNode }) => <>{children}</>,
  DropdownMenuLabel: ({ children }: { children: React.ReactNode }) => <>{children}</>,
  DropdownMenuItem: ({
    children,
    onClick,
    ...rest
  }: {
    children: React.ReactNode;
    onClick?: () => void;
    "data-testid"?: string;
  }) => (
    <button type="button" onClick={onClick} {...rest}>
      {children}
    </button>
  ),
}));

vi.mock("@multica/ui/components/ui/popover", () => ({
  Popover: ({ children }: { children: React.ReactNode }) => <>{children}</>,
  PopoverTrigger: ({ render }: { render: React.ReactNode }) => <>{render}</>,
  PopoverContent: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
}));

vi.mock("@multica/ui/components/ui/tooltip", () => ({
  Tooltip: ({ children }: { children: React.ReactNode }) => <>{children}</>,
  TooltipTrigger: ({ render }: { render: React.ReactNode }) => <>{render}</>,
  TooltipContent: ({ children }: { children: React.ReactNode }) => (
    <div role="tooltip">{children}</div>
  ),
}));

vi.mock("@multica/ui/components/common/emoji-picker", () => ({
  EmojiPicker: () => null,
}));

vi.mock("sonner", () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
  },
}));

import { CreateProjectModal } from "./create-project";

const AGENT_1: Agent = {
  id: "agent-1",
  workspace_id: "workspace-1",
  runtime_id: "rt-1",
  name: "Alpha Lead",
  description: "Generalist lead",
  instructions: "",
  avatar_url: null,
  runtime_mode: "local",
  runtime_config: {},
  custom_args: [],
  visibility: "workspace",
  permission_mode: "public_to",
  invocation_targets: [{ target_type: "workspace", target_id: null }],
  status: "idle",
  max_concurrent_tasks: 1,
  model: "",
  owner_id: "user-1",
  skills: [],
  created_at: "2026-08-15T00:00:00Z",
  updated_at: "2026-08-15T00:00:00Z",
  archived_at: null,
  archived_by: null,
};

const AGENT_NEW: Agent = {
  ...AGENT_1,
  id: "agent-new",
  name: "Brand New Lead",
  description: "Freshly created agent",
};

const WORKFLOWS: IssueWorkflow[] = [
  {
    id: "wf-default",
    workspace_id: "workspace-1",
    name: "Default",
    description: "",
    owner_id: "user-1",
    project_ids: [],
    is_default: true,
    steps: [],
    created_at: "2026-08-15T00:00:00Z",
    updated_at: "2026-08-15T00:00:00Z",
  },
  {
    id: "wf-custom",
    workspace_id: "workspace-1",
    name: "Release Train",
    description: "",
    owner_id: "user-1",
    project_ids: [],
    is_default: false,
    steps: [],
    created_at: "2026-08-15T00:00:00Z",
    updated_at: "2026-08-15T00:00:00Z",
  },
];

function renderModal(options?: {
  agents?: Agent[];
  data?: { leadAgentId?: string };
  onClose?: () => void;
}) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  });
  qc.setQueryData(memberListOptions("workspace-1").queryKey, [
    {
      id: "member-1",
      workspace_id: "workspace-1",
      user_id: "user-1",
      name: "User One",
      email: "user@example.com",
      avatar_url: null,
      role: "admin",
      created_at: "2026-08-15T00:00:00Z",
    },
  ]);
  qc.setQueryData(agentListOptions("workspace-1").queryKey, options?.agents ?? [AGENT_1]);
  qc.setQueryData(runtimeListOptions("workspace-1").queryKey, [
    { id: "rt-1", status: "online", provider: "claude" } as unknown as AgentRuntime,
  ]);
  qc.setQueryData(issueWorkflowKeys.list("workspace-1"), { workflows: WORKFLOWS });

  const nav: NavigationAdapter = {
    push: mocks.push,
    replace: mocks.replace,
    back: vi.fn(),
    pathname: "/test-workspace/projects",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (p: string) => `https://app.example${p}`,
  };

  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <NavigationProvider value={nav}>
        <CreateProjectModal onClose={options?.onClose ?? vi.fn()} data={options?.data} />
      </NavigationProvider>
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  window.localStorage.clear();
  useProjectDraftStore.getState().clearDraft();
});

describe("CreateProjectModal workbench flow", () => {
  it("exposes Workflow in the More options menu and submits the chosen workflow_id", async () => {
    const user = userEvent.setup();
    renderModal();

    await user.type(screen.getByPlaceholderText(/project title/i), "Workbench Launch");
    await user.click(screen.getByTestId("create-project-more-workflow"));
    await user.click(screen.getByRole("button", { name: /Release Train/i }));
    await user.click(screen.getByTestId("create-project-submit"));

    expect(mocks.createProject).toHaveBeenCalledTimes(1);
    expect(mocks.createProject).toHaveBeenCalledWith(
      expect.objectContaining({
        title: "Workbench Launch",
        lead_agent_id: "agent-1",
        workflow_id: "wf-custom",
      }),
    );
  });

  it("flushes draft and passes return params when creating an agent for this project, then restores on return", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    const firstRender = renderModal({ onClose });

    await user.type(screen.getByPlaceholderText(/project title/i), "Q4 Migration");
    await user.type(
      screen.getByPlaceholderText(/add goal or initial context/i),
      "Migrate billing tables safely",
    );
    await user.click(screen.getByTestId("create-project-more-workflow"));
    await user.click(screen.getByRole("button", { name: /Release Train/i }));

    await user.click(screen.getByTestId("create-project-lead-agent-row"));
    await user.click(screen.getByTestId("lead-agent-create-new"));

    expect(onClose).toHaveBeenCalledTimes(1);
    expect(mocks.push).toHaveBeenCalledWith(
      "/test-workspace/agents/new?from=create-project&return_to=%2Ftest-workspace%2Fprojects",
    );
    expect(useProjectDraftStore.getState().draft).toMatchObject({
      title: "Q4 Migration",
      description: "Migrate billing tables safely",
      workflowId: "wf-custom",
    });

    firstRender.unmount();

    // Simulate returning from agent creation with the newly created agent selected.
    renderModal({ agents: [AGENT_1, AGENT_NEW], data: { leadAgentId: AGENT_NEW.id } });

    expect(screen.getByPlaceholderText(/project title/i)).toHaveValue("Q4 Migration");
    expect(
      screen.getByPlaceholderText(/add goal or initial context/i),
    ).toHaveValue("Migrate billing tables safely");
    expect(screen.getByTestId("create-project-lead-agent-row").textContent).toContain(
      "Brand New Lead",
    );

    await user.click(screen.getByTestId("create-project-submit"));
    expect(mocks.createProject).toHaveBeenCalledWith(
      expect.objectContaining({
        title: "Q4 Migration",
        description: "Migrate billing tables safely",
        lead_agent_id: AGENT_NEW.id,
        workflow_id: "wf-custom",
      }),
    );
  });
});
