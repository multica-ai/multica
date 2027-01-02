import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { StrictMode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Issue } from "@multica/core/types";
import { QueryClientProvider } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { createQueryClient } from "@multica/core/query-client";

const createIssueMock = vi.mocked(api.createIssue);
const recordAssigneePickMock = vi.fn();
const toastSuccessMock = vi.fn();
const toastErrorMock = vi.fn();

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
    error: (...args: unknown[]) => toastErrorMock(...args),
    dismiss: vi.fn(),
  },
}));

vi.mock("@multica/core/appearance", () => ({
  useReducedMotion: () => true,
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/api", () => ({ api: { createIssue: vi.fn() } }));

vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => ({
    categoryOf: (s: string) => (s === "backlog" ? "unstarted" : "unstarted"),
    colorOf: () => undefined,
    iconOf: () => undefined,
  }),
}));

vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return { ...actual, useWorkspacePaths: () => actual.paths.workspace("acme") };
});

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

function renderPopover(popover: React.ReactElement) {
  return render(<QueryClientProvider client={createQueryClient()}>{popover}</QueryClientProvider>);
}

describe("InlineCreateIssuePopover", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("prefills title, submits with doc backlink, calls onCreated and onClose", async () => {
    createIssueMock.mockResolvedValueOnce(MOCK_ISSUE);
    const onCreated = vi.fn();
    const onClose = vi.fn();
    const onOpenFullForm = vi.fn();
    const anchor = document.createElement("div");

    renderPopover(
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
    expect(createIssueMock).not.toHaveBeenCalled();

    // Real Enter submits
    fireEvent.keyDown(input, { key: "Enter" });

    await waitFor(() => {
      expect(createIssueMock).toHaveBeenCalledWith({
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
    createIssueMock.mockRejectedValueOnce(new Error("network timeout"));
    const onCreated = vi.fn();
    const onClose = vi.fn();

    renderPopover(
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
    renderPopover(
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
    renderPopover(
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

const createdIssue = {
  id: "issue-1", workspace_id: "ws-1", identifier: "ACM-1",
  title: "Draft onboarding checklist", status: "todo",
} as Issue;

const pendingViews: { view: ReturnType<typeof render>; client: ReturnType<typeof createQueryClient> }[] = [];

function renderPendingCreate() {
  const client = createQueryClient();
  let resolve!: (issue: Issue) => void;
  let reject!: (error: unknown) => void;
  createIssueMock.mockReturnValueOnce(new Promise<Issue>((done, fail) => {
    resolve = done;
    reject = fail;
  }));
  const onCreated = vi.fn();
  const onClose = vi.fn();
  const view = render(
    <StrictMode>
      <QueryClientProvider client={client}>
        <InlineCreateIssuePopover
          anchor={null}
          initialTitle="Draft onboarding checklist"
          sourceDoc={{ id: "doc-1", title: "Team handbook" }}
          onCreated={onCreated}
          onOpenFullForm={vi.fn()}
          onClose={onClose}
        />
      </QueryClientProvider>
    </StrictMode>,
  );
  pendingViews.push({ view, client });
  return {
    client, view, onCreated, onClose, resolve, reject,
    submit: async () => {
      fireEvent.click(screen.getByRole("button", { name: /^Create issue$/i }));
      await waitFor(() => expect(api.createIssue).toHaveBeenCalledOnce());
    },
  };
}

describe("inline issue creation feedback after document navigation", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    createIssueMock.mockReset();
  });
  afterEach(() => {
    pendingViews.splice(0).forEach(({ view, client }) => {
      view.unmount();
      client.clear();
    });
  });

  it.each([false, true])("keeps error feedback when unmounted=%s", async (leave) => {
    const h = renderPendingCreate();
    await h.submit();
    if (leave) h.view.unmount();
    await act(async () => h.reject(new Error("network unavailable")));
    await waitFor(() => expect(h.client.getMutationCache().getAll()[0]?.state.status).toBe("error"));
    if (leave) {
      expect(toastErrorMock).toHaveBeenCalledExactlyOnceWith(expect.stringContaining("network unavailable"));
      expect(h.onClose).not.toHaveBeenCalled();
    } else {
      expect(screen.getByRole("alert")).toHaveTextContent("network unavailable");
      expect(toastErrorMock).not.toHaveBeenCalled();
      createIssueMock.mockResolvedValueOnce(createdIssue);
      fireEvent.click(screen.getByRole("button", { name: /^Retry$/i }));
      await waitFor(() => expect(h.onCreated).toHaveBeenCalledExactlyOnceWith(createdIssue));
      expect(api.createIssue).toHaveBeenCalledTimes(2);
      expect(h.onClose).toHaveBeenCalledOnce();
      expect(toastErrorMock).not.toHaveBeenCalled();
    }
  });

  it("uses the localized generic error after leaving when rejection has no message", async () => {
    const h = renderPendingCreate();
    await h.submit();
    h.view.unmount();
    await act(async () => h.reject(null));
    await waitFor(() => expect(h.client.getMutationCache().getAll()[0]?.state.status).toBe("error"));
    expect(toastErrorMock).toHaveBeenCalledExactlyOnceWith("Failed to create issue. Please try again.");
  });

  it.each([false, true])("keeps success feedback and only calls the owning editor when unmounted=%s", async (leave) => {
    const h = renderPendingCreate();
    await h.submit();
    if (leave) h.view.unmount();
    await act(async () => h.resolve(createdIssue));
    await waitFor(() => expect(h.client.getMutationCache().getAll()[0]?.state.status).toBe("success"));
    expect(toastSuccessMock).toHaveBeenCalledOnce();
    expect(toastErrorMock).not.toHaveBeenCalled();
    if (leave) {
      expect(h.onCreated).not.toHaveBeenCalled();
      expect(h.onClose).not.toHaveBeenCalled();
    } else {
      expect(h.onCreated).toHaveBeenCalledExactlyOnceWith(createdIssue);
      expect(h.onClose).toHaveBeenCalledOnce();
    }
  });
});
