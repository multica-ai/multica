import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { Issue } from "@multica/core/types";

const mutateAsyncMock = vi.fn();
const recordAssigneePickMock = vi.fn();
const toastSuccessMock = vi.fn();

vi.mock("@floating-ui/dom", () => ({
  autoUpdate: vi.fn((_ref: unknown, _el: unknown, update: () => void) => {
    update();
    return vi.fn();
  }),
  computePosition: vi.fn(() => Promise.resolve({ x: 100, y: 200 })),
  flip: vi.fn(),
  offset: vi.fn(),
  shift: vi.fn(),
}));

vi.mock("sonner", () => ({
  toast: {
    success: (...args: unknown[]) => toastSuccessMock(...args),
    dismiss: vi.fn(),
  },
}));

vi.mock("@multica/core/appearance", () => ({
  useReducedMotion: () => true,
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/issues/mutations", () => ({
  useCreateIssue: () => ({
    mutateAsync: mutateAsyncMock,
  }),
}));

vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => ({
    categoryOf: (s: string) => (s === "backlog" ? "unstarted" : "unstarted"),
    colorOf: () => undefined,
    iconOf: () => undefined,
  }),
}));

vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    issueDetail: (ref: string) => `/acme/issues/${ref}`,
  }),
  issueRouteRef: (issue: { identifier: string }) => issue.identifier,
}));

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({
    getActorName: (_type: string, id: string) => (id === "agent-1" ? "Lambda" : id),
  }),
}));

vi.mock("../navigation", () => ({
  useOptionalNavigation: () => ({ push: vi.fn() }),
}));

vi.mock("../issues/utils/status-label", () => ({
  useStatusLabel: () => (s: string) => (s === "backlog" ? "Backlog" : "Todo"),
}));

vi.mock("../issues/components/pickers/status-picker", () => ({
  StatusPicker: ({
    triggerRender,
    onUpdate,
  }: {
    triggerRender: React.ReactElement;
    onUpdate: (u: { status: string }) => void;
  }) => (
    <div>
      {triggerRender}
      <button type="button" data-testid="pick-backlog" onClick={() => onUpdate({ status: "backlog" })}>
        Pick Backlog
      </button>
    </div>
  ),
}));

vi.mock("../issues/components/pickers/assignee-picker", () => ({
  AssigneePicker: ({
    triggerRender,
    onUpdate,
  }: {
    triggerRender: React.ReactElement;
    onUpdate: (u: { assignee_type: string; assignee_id: string }) => void;
  }) => (
    <div>
      {triggerRender}
      <button
        type="button"
        data-testid="pick-agent"
        onClick={() => onUpdate({ assignee_type: "agent", assignee_id: "agent-1" })}
      >
        Pick Agent
      </button>
    </div>
  ),
  useRecordAssigneePick: () => recordAssigneePickMock,
}));

vi.mock("../issues/components/create-run-hint", () => ({
  CreateRunHint: ({ status, assigneeId }: { status: string; assigneeId?: string }) => (
    <div data-testid="create-run-hint">
      hint:{status}:{assigneeId}
    </div>
  ),
}));

vi.mock("../common/actor-avatar", () => ({
  ActorAvatar: ({ actorId }: { actorId: string }) => <span>avatar:{actorId}</span>,
}));

vi.mock("../i18n", async () => {
  const editor = (await import("../locales/en/editor.json")).default;
  const modals = (await import("../locales/en/modals.json")).default;
  const issues = (await import("../locales/en/issues.json")).default;
  const map: Record<string, unknown> = { editor, modals, issues };
  return {
    useT: (ns: string) => ({
      t: (selector: (r: unknown) => string, vars?: Record<string, string>) => {
        let str = selector(map[ns]);
        if (vars) {
          for (const [k, v] of Object.entries(vars)) {
            str = str.replace(`{{${k}}}`, v);
          }
        }
        return str;
      },
    }),
  };
});

import { InlineCreateIssuePopover } from "./inline-create-issue-popover";

const MOCK_ISSUE = {
  id: "issue-123",
  identifier: "MUL-123",
  title: "Draft onboarding checklist",
  status: "todo",
} as unknown as Issue;

describe("InlineCreateIssuePopover", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("prefills title, submits with doc backlink, calls onCreated and onClose", async () => {
    mutateAsyncMock.mockResolvedValueOnce(MOCK_ISSUE);
    const onCreated = vi.fn();
    const onClose = vi.fn();
    const onOpenFullForm = vi.fn();
    const anchor = document.createElement("div");

    render(
      <InlineCreateIssuePopover
        anchor={anchor}
        initialTitle="Draft onboarding checklist"
        sourceDoc={{ id: "doc-9", title: "Sprint 14 Plan" }}
        onCreated={onCreated}
        onOpenFullForm={onOpenFullForm}
        onClose={onClose}
      />,
    );

    const input = screen.getByLabelText("Issue title") as HTMLInputElement;
    expect(input.value).toBe("Draft onboarding checklist");

    // Pick Backlog and Agent -> CreateRunHint renders
    fireEvent.click(screen.getByTestId("pick-backlog"));
    fireEvent.click(screen.getByTestId("pick-agent"));
    expect(screen.getByTestId("create-run-hint").textContent).toBe("hint:backlog:agent-1");

    // IME Enter must NOT submit
    fireEvent.keyDown(input, { key: "Enter", isComposing: true });
    expect(mutateAsyncMock).not.toHaveBeenCalled();

    // Real Enter submits
    fireEvent.keyDown(input, { key: "Enter" });

    await waitFor(() => {
      expect(mutateAsyncMock).toHaveBeenCalledWith({
        title: "Draft onboarding checklist",
        description: "Created from doc [Sprint 14 Plan](mention://doc/doc-9).",
        status: "backlog",
        assignee_type: "agent",
        assignee_id: "agent-1",
      });
    });

    expect(recordAssigneePickMock).toHaveBeenCalledWith("agent", "agent-1");
    expect(onCreated).toHaveBeenCalledWith(MOCK_ISSUE);
    expect(toastSuccessMock).toHaveBeenCalledTimes(1);
    expect(toastSuccessMock).toHaveBeenCalledWith(
      "Issue created",
      expect.objectContaining({
        description: "MUL-123 – Draft onboarding checklist",
        duration: 5000,
        action: expect.objectContaining({ label: "View issue" }),
      }),
    );
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("disables submit on blank title and preserves input on create failure", async () => {
    mutateAsyncMock.mockRejectedValueOnce(new Error("network timeout"));
    const onCreated = vi.fn();
    const onClose = vi.fn();

    render(
      <InlineCreateIssuePopover
        anchor={document.createElement("div")}
        initialTitle="Initial title"
        sourceDoc={{ id: "doc-1", title: "Doc" }}
        onCreated={onCreated}
        onOpenFullForm={vi.fn()}
        onClose={onClose}
      />,
    );

    const input = screen.getByLabelText("Issue title") as HTMLInputElement;
    const submitBtn = await screen.findByRole("button", { name: /Create issue/i });

    // Blank title disables submit
    fireEvent.change(input, { target: { value: "   " } });
    expect(submitBtn).toBeDisabled();

    // Restore edited title and submit -> fails -> stays open with error & retry
    fireEvent.change(input, { target: { value: "Edited title" } });
    expect(submitBtn).not.toBeDisabled();
    fireEvent.click(submitBtn);

    await waitFor(() => {
      expect(screen.getByRole("alert").textContent).toContain("network timeout");
    });
    expect(input.value).toBe("Edited title");
    expect(onCreated).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: /Retry/i })).toBeInTheDocument();
  });

  it("shows long selection hint and forwards edited draft when opening Full form", async () => {
    const onOpenFullForm = vi.fn();
    render(
      <InlineCreateIssuePopover
        anchor={document.createElement("div")}
        initialTitle="Long selection title"
        isLongSelection
        sourceDoc={{ id: "doc-1", title: "Doc" }}
        onCreated={vi.fn()}
        onOpenFullForm={onOpenFullForm}
        onClose={vi.fn()}
      />,
    );

    expect(screen.getByText(/Long selection will be replaced by a chip/i)).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("pick-backlog"));
    fireEvent.click(screen.getByTestId("pick-agent"));
    fireEvent.click(await screen.findByRole("button", { name: /Full form/i }));

    expect(onOpenFullForm).toHaveBeenCalledWith({
      title: "Long selection title",
      status: "backlog",
      assigneeType: "agent",
      assigneeId: "agent-1",
    });
  });

  it("closes on Escape when no nested picker is open", () => {
    const onClose = vi.fn();
    render(
      <InlineCreateIssuePopover
        anchor={document.createElement("div")}
        initialTitle="Task"
        sourceDoc={{ id: "doc-1", title: "Doc" }}
        onCreated={vi.fn()}
        onOpenFullForm={vi.fn()}
        onClose={onClose}
      />,
    );

    act(() => {
      fireEvent.keyDown(document, { key: "Escape" });
    });
    expect(onClose).toHaveBeenCalledTimes(1);
  });
});
