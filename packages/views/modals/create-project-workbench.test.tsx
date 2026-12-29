import React from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useProjectDraftStore } from "@multica/core/projects";
import { agentListOptions, memberListOptions } from "@multica/core/workspace/queries";
import { runtimeListOptions } from "@multica/core/runtimes";
import { issueWorkflowKeys } from "@multica/core/issue-workflows";
import type { Agent, AgentRuntime, IssueWorkflow } from "@multica/core/types";
import { renderWithI18n } from "../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../navigation";

const workspaceFlags = vi.hoisted(() => ({ current: { multica_v1: true } as Record<string, boolean> }));

const mocks = vi.hoisted(() => ({
  listAgents: vi.fn((): Promise<Agent[]> => new Promise(() => {})),
  createProject: vi.fn().mockResolvedValue({ id: "p-new" }),
  push: vi.fn(),
  replace: vi.fn(),
  dialogOpenChange: {
    current: undefined as
      | ((
          open: boolean,
          details: { reason: string; event: MouseEvent; cancel: () => void },
        ) => void)
      | undefined,
  },
}));

vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: { listAgents: mocks.listAgents },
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
    feature_flags: workspaceFlags.current,
  }),
  useWorkspacePaths: () => ({
    projectDetail: (id: string) => `/test-workspace/projects/${id}`,
    newAgent: () => "/test-workspace/agents/new",
    projects: () => "/test-workspace/projects",
  }),
}));

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({
    getActorName: (_type: string, id: string) =>
      ({ "user-1": "User One", "user-2": "User Two", "agent-1": "Alpha Lead" })[id] ?? "Unknown",
  }),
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
  Dialog: ({
    children,
    onOpenChange,
  }: {
    children: React.ReactNode;
    onOpenChange: typeof mocks.dialogOpenChange.current;
  }) => {
    mocks.dialogOpenChange.current = onOpenChange;
    return <div>{children}</div>;
  },
  DialogContent: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
  DialogTitle: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
}));

vi.mock("@multica/ui/components/ui/dropdown-menu", () => {
  // Always open. Picking an item reports the menu as closed, as Base UI does
  // once its exit animation is over.
  const Closed = React.createContext<(open: boolean) => void>(() => {});
  const Item = ({
    children,
    onClick,
    ...rest
  }: {
    children: React.ReactNode;
    onClick?: () => void;
    "data-testid"?: string;
  }) => {
    const onClosed = React.useContext(Closed);
    return (
      <button
        type="button"
        role="menuitem"
        onClick={() => {
          onClick?.();
          onClosed(false);
        }}
        {...rest}
      >
        {children}
      </button>
    );
  };
  return {
    DropdownMenu: ({
      children,
      onOpenChangeComplete = () => {},
    }: {
      children: React.ReactNode;
      onOpenChangeComplete?: (open: boolean) => void;
    }) => <Closed.Provider value={onOpenChangeComplete}>{children}</Closed.Provider>,
    DropdownMenuTrigger: ({ render }: { render: React.ReactNode }) => <>{render}</>,
    DropdownMenuContent: ({ children }: { children: React.ReactNode }) => <>{children}</>,
    DropdownMenuGroup: ({ children }: { children: React.ReactNode }) => <>{children}</>,
    DropdownMenuLabel: ({ children }: { children: React.ReactNode }) => <>{children}</>,
    DropdownMenuItem: Item,
    DropdownMenuSub: ({ children }: { children: React.ReactNode }) => <>{children}</>,
    DropdownMenuSubTrigger: ({
      children,
      ...rest
    }: {
      children: React.ReactNode;
      "data-testid"?: string;
    }) => <div {...rest}>{children}</div>,
    DropdownMenuSubContent: ({ children, className }: { children: React.ReactNode; className?: string }) => (
      <div className={className}>{children}</div>
    ),
  };
});

vi.mock("@multica/ui/components/ui/popover", () => {
  const PopoverCtx = React.createContext<{
    open: boolean;
    setOpen: (next: boolean, reason?: string, event?: Event) => void;
  }>({ open: false, setOpen: () => {} });

  return {
    Popover: ({
      open,
      onOpenChange,
      children,
    }: {
      open?: boolean;
      onOpenChange?: (
        next: boolean,
        details: { reason: string; event: Event; cancel: () => void },
      ) => void;
      children: React.ReactNode;
    }) => {
      const [internalOpen, setInternalOpen] = React.useState(false);
      const isOpen = open ?? internalOpen;
      const setOpen = (next: boolean, reason = "trigger-press", event = new Event("click")) => {
        let cancelled = false;
        onOpenChange?.(next, {
          reason,
          event,
          cancel: () => {
            cancelled = true;
          },
        });
        if (!cancelled && open === undefined) setInternalOpen(next);
      };
      return (
        <PopoverCtx.Provider value={{ open: isOpen, setOpen }}>
          {children}
        </PopoverCtx.Provider>
      );
    },
    PopoverTrigger: ({ render }: { render: React.ReactElement<{ onClick?: React.MouseEventHandler }> }) => {
      const { open, setOpen } = React.useContext(PopoverCtx);
      return React.cloneElement(render, {
        onClick: (e: React.MouseEvent) => {
          render.props.onClick?.(e);
          setOpen(!open, "trigger-press", e.nativeEvent);
        },
      });
    },
    PopoverContent: ({
      children,
      side,
      collisionAvoidance,
      "data-testid": testId,
    }: {
      children: React.ReactNode;
      side?: string;
      collisionAvoidance?: { side?: string; align?: string; fallbackAxisSide?: string };
      "data-testid"?: string;
    }) => {
      const { open, setOpen } = React.useContext(PopoverCtx);
      if (!open) return null;
      return (
        <div
          data-testid={testId}
          data-side={side}
          data-collision-side={collisionAvoidance?.side}
          onKeyDown={(e) => {
            if (e.key === "Escape") {
              setOpen(false, "escape-key", e.nativeEvent);
            }
          }}
        >
          {children}
        </div>
      );
    },
  };
});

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
  /** null leaves the list loading. */
  agents?: Agent[] | null;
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
    {
      id: "member-2",
      workspace_id: "workspace-1",
      user_id: "user-2",
      name: "User Two",
      email: "two@example.com",
      avatar_url: null,
      role: "member",
      created_at: "2026-08-15T00:00:00Z",
    },
  ]);
  if (options?.agents !== null) {
    qc.setQueryData(agentListOptions("workspace-1").queryKey, options?.agents ?? [AGENT_1]);
  }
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
  it("keeps a manual lead change after returning from agent creation", async () => {
    const user = userEvent.setup();
    renderModal({ agents: [AGENT_1, AGENT_NEW], data: { leadAgentId: AGENT_NEW.id } });

    await user.click(screen.getByTestId("create-project-lead-agent-row"));
    await user.click(screen.getByTestId(`lead-agent-option-${AGENT_1.id}`));
    await user.type(screen.getByPlaceholderText(/project title/i), "Edited draft");

    expect(useProjectDraftStore.getState().draft.leadAgentId).toBe(AGENT_1.id);
    await user.click(screen.getByTestId("create-project-submit"));
    expect(mocks.createProject).toHaveBeenCalledWith(
      expect.objectContaining({ lead_agent_id: AGENT_1.id }),
    );
  });

  it("stays open when the second click of a double-click lands on the backdrop", () => {
    const onClose = vi.fn();
    renderModal({ onClose });
    const press = (detail: number) => {
      const cancel = vi.fn();
      mocks.dialogOpenChange.current?.(false, {
        reason: "outside-press",
        event: new MouseEvent("click", { detail }),
        cancel,
      });
      return cancel;
    };

    expect(press(2)).toHaveBeenCalledTimes(1);
    expect(onClose).not.toHaveBeenCalled();
    expect(press(1)).not.toHaveBeenCalled();
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("exposes Workflow in the More options menu and submits the chosen workflow_id", async () => {
    const user = userEvent.setup();
    renderModal();

    await user.type(screen.getByPlaceholderText(/project title/i), "Workbench Launch");
    await user.click(screen.getByTestId("create-project-lead-agent-row"));
    await user.click(screen.getByTestId(`lead-agent-option-${AGENT_1.id}`));
    await user.click(screen.getByTestId("create-project-more-workflow"));
    await user.click(screen.getByRole("menuitem", { name: /Release Train/i }));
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

  it("offers only agents that can work in the private project being created", async () => {
    const user = userEvent.setup();
    const outsiders: Agent = { ...AGENT_1, id: "agent-2", name: "Outsider's Lead", owner_id: "user-2" };
    useProjectDraftStore.getState().setDraft({ visibility: "private", memberIds: ["user-1"], leadAgentId: "agent-2" });
    const first = renderModal({ agents: [AGENT_1, outsiders] });
    await user.type(screen.getByPlaceholderText(/project title/i), "Private plan");
    // Picked while the project was open to the workspace: no longer a choice.
    expect(screen.getByTestId("create-project-submit")).toBeDisabled();
    await user.click(screen.getByTestId("create-project-lead-agent-row"));
    expect(screen.getByTestId("lead-agent-option-agent-1")).toBeTruthy();
    expect(screen.queryByTestId("lead-agent-option-agent-2")).toBeNull();
    first.unmount();

    useProjectDraftStore.getState().setDraft({ leadAgentId: undefined });
    const second = renderModal({ agents: [outsiders] });
    expect(screen.getByText(/belong to people who aren’t members of this project/)).toBeTruthy();
    second.unmount();

    useProjectDraftStore.getState().setDraft({ memberIds: ["user-1", "user-2"], leadAgentId: "agent-2" });
    renderModal({ agents: [outsiders] });
    expect(screen.getByTestId("create-project-lead-agent-row")).toHaveTextContent("Outsider's Lead");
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
    await user.click(screen.getByRole("menuitem", { name: /Release Train/i }));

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

  it("opens Lead Agent picker as an inline dropdown keeping title/goal visible, and supports multi-agent selection + Escape", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    renderModal({ agents: [AGENT_1, AGENT_NEW], onClose });

    const titleInput = screen.getByPlaceholderText(/project title/i);
    const goalInput = screen.getByPlaceholderText(/add goal or initial context/i);
    await user.type(titleInput, "Inline Picker Launch");
    await user.type(goalInput, "Keep form visible while choosing Lead");

    // Multi-agent workspaces require an intentional pick.
    expect(screen.getByTestId("create-project-lead-agent-row").textContent).toContain(
      "Choose a Lead Agent",
    );
    expect(screen.getByTestId("create-project-submit")).toBeDisabled();
    expect(screen.queryByTestId("create-project-lead-agent-popover")).toBeNull();

    // Open inline dropdown: form inputs stay visible (no secondary page).
    await user.click(screen.getByTestId("create-project-lead-agent-row"));
    expect(screen.getByTestId("create-project-lead-agent-popover")).toBeTruthy();
    expect(screen.queryByTestId("create-project-lead-picker-back")).toBeNull();
    expect(titleInput).toHaveValue("Inline Picker Launch");
    expect(goalInput).toHaveValue("Keep form visible while choosing Lead");

    // Escape closes only the dropdown, never the outer dialog.
    await user.keyboard("{Escape}");
    expect(screen.queryByTestId("create-project-lead-agent-popover")).toBeNull();
    expect(onClose).not.toHaveBeenCalled();

    // Re-open, filter, select AGENT_NEW, and submit.
    await user.click(screen.getByTestId("create-project-lead-agent-row"));
    await user.type(screen.getByTestId("lead-agent-picker-search"), "Brand New");
    await user.click(screen.getByTestId(`lead-agent-option-${AGENT_NEW.id}`));

    expect(screen.queryByTestId("create-project-lead-agent-popover")).toBeNull();
    expect(screen.getByTestId("create-project-lead-agent-row").textContent).toContain(
      "Brand New Lead",
    );
    expect(screen.getByTestId("create-project-submit")).not.toBeDisabled();
    await user.click(screen.getByTestId("create-project-submit"));
    expect(mocks.createProject).toHaveBeenCalledWith(
      expect.objectContaining({
        title: "Inline Picker Launch",
        description: "Keep form visible while choosing Lead",
        lead_agent_id: AGENT_NEW.id,
      }),
    );
  });

  it("never preselects a Lead Agent, even with one agent and a stale archived id in the draft", async () => {
    const user = userEvent.setup();
    useProjectDraftStore.getState().setDraft({ leadAgentId: "archived-agent-id" });
    renderModal({ agents: [AGENT_1] });

    expect(screen.getByTestId("create-project-lead-agent-row").textContent).not.toContain(
      "Alpha Lead",
    );
    await user.type(screen.getByPlaceholderText(/project title/i), "Solo Workspace");
    expect(screen.getByTestId("create-project-submit")).toBeDisabled();
    await user.click(screen.getByTestId("create-project-lead-agent-row"));
    await user.click(screen.getByTestId(`lead-agent-option-${AGENT_1.id}`));
    expect(screen.getByTestId("create-project-submit")).not.toBeDisabled();
  });

  it("keeps the 20-agent dropdown anchored below the trigger across 20 -> 1 -> 20 search and closes cleanly on Escape", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    const twentyAgents: Agent[] = [
      { ...AGENT_1, id: "agent-liming", name: "李明", description: "Synthesis" },
      ...Array.from({ length: 19 }, (_, idx) => ({
        ...AGENT_1,
        id: `agent-opt-${idx + 1}`,
        name: `Option ${idx + 1}`,
        description: "Daily reviews",
      })),
    ];
    renderModal({ agents: twentyAgents, onClose });

    await user.type(screen.getByPlaceholderText(/project title/i), "Rehearsal");
    await user.type(
      screen.getByPlaceholderText(/add goal or initial context/i),
      "Description before choosing a lead",
    );

    await user.click(screen.getByTestId("create-project-lead-agent-row"));
    const popover = screen.getByTestId("create-project-lead-agent-popover");
    expect(popover).toHaveAttribute("data-side", "bottom");
    expect(popover).toHaveAttribute("data-collision-side", "none");

    const listbox = screen.getByRole("listbox");
    expect(listbox.className).toContain("overflow-y-auto");
    expect(listbox.className).not.toContain("h-[268px]");
    expect(screen.getByTestId("lead-agent-create-new").parentElement?.className).toContain("shrink-0");
    expect(screen.getAllByRole("option")).toHaveLength(20);

    const search = screen.getByTestId("lead-agent-picker-search");
    await user.type(search, "liming");
    expect(screen.getAllByRole("option")).toHaveLength(1);
    expect(screen.getByTestId("lead-agent-option-agent-liming")).toBeTruthy();

    await user.clear(search);
    expect(screen.getAllByRole("option")).toHaveLength(20);

    await user.keyboard("{Escape}");
    expect(screen.queryByTestId("create-project-lead-agent-popover")).toBeNull();
    expect(onClose).not.toHaveBeenCalled();
    expect(screen.getByPlaceholderText(/project title/i)).toHaveValue("Rehearsal");
    expect(screen.getByPlaceholderText(/add goal or initial context/i)).toHaveValue(
      "Description before choosing a lead",
    );
  });

  const leadTrigger = () => screen.getByTestId("create-project-lead-trigger");
  const row = () => within(screen.getByTestId("create-project-settings-row"));
  const chooseAgent = async (user: ReturnType<typeof userEvent.setup>, id: string) => {
    await user.click(screen.getByTestId("create-project-lead-agent-row"));
    await user.click(screen.getByTestId(`lead-agent-option-${id}`));
  };

  it("makes the creator the project lead without writing the default into the draft", async () => {
    const user = userEvent.setup();
    renderModal();
    expect(leadTrigger()).toHaveTextContent("Project leadUser One");
    expect(useProjectDraftStore.getState().draft.leadType).toBeUndefined();

    await user.type(screen.getByPlaceholderText(/project title/i), "Mine");
    await chooseAgent(user, "agent-1");
    await user.click(screen.getByTestId("create-project-submit"));
    expect(mocks.createProject).toHaveBeenCalledWith(
      expect.objectContaining({ lead_type: "member", lead_id: "user-1", lead_agent_id: "agent-1" }),
    );
  });

  it("keeps a chosen “no project lead” over a close and reopen", async () => {
    const user = userEvent.setup();
    const first = renderModal();
    await user.click(leadTrigger());
    await user.click(screen.getByRole("button", { name: "No lead" }));
    expect(leadTrigger()).toHaveTextContent("No project lead");
    first.unmount();

    renderModal();
    expect(leadTrigger()).toHaveTextContent("No project lead");
    await user.type(screen.getByPlaceholderText(/project title/i), "Unled");
    await chooseAgent(user, "agent-1");
    await user.click(screen.getByTestId("create-project-submit"));
    const sent = mocks.createProject.mock.calls[0]![0];
    expect(sent.lead_type).toBeUndefined();
    expect(sent.lead_id).toBeUndefined();
  });

  it("keeps the lead an older draft already had, and can change it to an agent", async () => {
    const user = userEvent.setup();
    useProjectDraftStore.getState().setDraft({ leadType: "member", leadId: "user-2" });
    renderModal();
    expect(leadTrigger()).toHaveTextContent("User Two");
    await user.click(leadTrigger());
    await user.click(screen.getByRole("button", { name: "Alpha Lead" }));
    expect(leadTrigger()).toHaveTextContent("Project leadAlpha Lead");
    expect(useProjectDraftStore.getState().draft).toMatchObject({ leadType: "agent", leadId: "agent-1" });
  });

  it("shows every non-default setting a classic draft brings along", () => {
    useProjectDraftStore.getState().setDraft({
      status: "in_progress",
      priority: "urgent",
      startDate: "2026-09-01",
      dueDate: "2026-09-30",
      workflowId: "wf-custom",
    });
    renderModal();
    expect(screen.getByTestId("create-project-status-trigger")).toHaveTextContent("In Progress");
    expect(screen.getByTestId("create-project-priority-trigger")).toHaveTextContent("Urgent");
    expect(row().getByRole("button", { name: "Start date" })).toBeTruthy();
    expect(row().getByRole("button", { name: "Due date" })).toBeTruthy();
    expect(row().getAllByText("Release Train").length).toBeGreaterThan(0);
    // Nothing is left for ⋯ to hold.
    expect(screen.queryByRole("button", { name: /more options/i })).toBeNull();
  });

  it("brings a setting out of ⋯ once chosen, and keeps it there when it is cleared", async () => {
    const user = userEvent.setup();
    renderModal();
    expect(screen.queryByTestId("create-project-priority-trigger")).toBeNull();
    await user.click(screen.getByRole("menuitem", { name: "Urgent" }));
    expect(screen.getByTestId("create-project-priority-trigger")).toHaveTextContent("Urgent");
    expect(screen.queryByTestId("create-project-more-priority")).toBeNull();
    await user.click(screen.getByRole("menuitem", { name: "No priority" }));
    expect(screen.getByTestId("create-project-priority-trigger")).toHaveTextContent("No priority");
  });

  it("names the Lead Agent a private project leaves out, says why, and does not submit it", async () => {
    const user = userEvent.setup();
    const outsider: Agent = { ...AGENT_1, id: "agent-2", name: "Outside Lead", owner_id: "user-2" };
    useProjectDraftStore.getState().setDraft({
      title: "Private plan",
      visibility: "private",
      memberIds: ["user-1"],
      leadAgentId: "agent-2",
    });
    const first = renderModal({ agents: [AGENT_1, outsider] });
    expect(screen.getByTestId("create-project-lead-agent-row")).toHaveTextContent("Outside Lead");
    expect(screen.getByTestId("create-project-lead-agent-note")).toHaveTextContent(
      "Outside Lead belongs to User Two, who isn’t a project member. Choose another agent",
    );
    expect(screen.getByTestId("create-project-submit")).toBeDisabled();
    first.unmount();

    // Nobody else to choose: the project can go ahead, without that agent.
    renderModal({ agents: [outsider] });
    expect(screen.getByTestId("create-project-lead-agent-note")).toHaveTextContent("create the project now");
    await user.click(screen.getByTestId("create-project-submit"));
    const sent = mocks.createProject.mock.calls[0]![0];
    expect(sent.lead_agent_id).toBeUndefined();
    expect(sent.trigger_lead_kickoff).toBeUndefined();
  });

  it("keeps the draft Lead Agent through a failed initial read and retry", async () => {
    const user = userEvent.setup();
    useProjectDraftStore.getState().setDraft({ title: "First project", leadAgentId: AGENT_1.id });
    mocks.listAgents.mockRejectedValueOnce(new Error("Offline")).mockResolvedValueOnce([AGENT_1]);
    renderModal({ agents: null });
    const retry = await screen.findByRole("button", { name: "Retry" });
    expect(screen.queryByText(/don’t have an agent you can use yet/)).toBeNull();
    expect(screen.getByTestId("create-project-submit")).toBeDisabled();
    await user.click(retry);
    await screen.findByText(AGENT_1.name);
    await user.click(screen.getByTestId("create-project-submit"));
    expect(mocks.createProject.mock.calls[0]![0].lead_agent_id).toBe(AGENT_1.id);
  });

  it("creates without a Lead Agent when there is none to choose, but not while the list loads", async () => {
    const user = userEvent.setup();
    useProjectDraftStore.getState().setDraft({ title: "First project" });
    const loading = renderModal({ agents: null });
    expect(screen.getByTestId("create-project-submit")).toBeDisabled();
    expect(screen.queryByText(/don’t have an agent you can use yet/)).toBeNull();
    loading.unmount();

    renderModal({ agents: [] });
    expect(screen.getByText(/don’t have an agent you can use yet/)).toBeTruthy();
    expect(screen.queryByText("Required")).toBeNull();
    await user.click(screen.getByTestId("create-project-submit"));
    expect(mocks.createProject.mock.calls[0]![0].lead_agent_id).toBeUndefined();
    expect(mocks.push).toHaveBeenCalledWith("/test-workspace/projects/p-new");
  });

  it("shows the Lead Agent picker when only new_project is enabled (multica_v1 off) and hides it when both are off", async () => {
    const user = userEvent.setup();
    workspaceFlags.current = { new_project: true, multica_v1: false };
    try {
      useProjectDraftStore.getState().setDraft({ title: "Standalone Project" });
      const view = renderModal({ agents: [AGENT_1] });
      await user.click(screen.getByTestId("create-project-lead-agent-row"));
      await user.click(screen.getByTestId(`lead-agent-option-${AGENT_1.id}`));
      await user.click(screen.getByTestId("create-project-submit"));
      expect(mocks.createProject.mock.calls[0]![0].lead_agent_id).toBe(AGENT_1.id);
      view.unmount();

      workspaceFlags.current = { new_project: false, multica_v1: false };
      renderModal({ agents: [AGENT_1] });
      expect(screen.queryByTestId("create-project-lead-agent-row")).toBeNull();
    } finally {
      workspaceFlags.current = { multica_v1: true };
    }
  });
});
