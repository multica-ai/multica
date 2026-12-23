import type { ReactNode } from "react";
import { beforeEach, describe, it, expect, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";

const mockBeginIsolatedDraft = vi.hoisted(() => vi.fn());
const mockEndIsolatedDraft = vi.hoisted(() => vi.fn());
const mockSetDraft = vi.hoisted(() => vi.fn());
const mockRefetchSourceContext = vi.hoisted(() => vi.fn());

vi.mock("@tanstack/react-query", () => ({
  useQuery: () => ({
    data: { capture_token: "sha256:preview-token" },
    isLoading: false,
    isFetching: false,
    isError: false,
    error: null,
    refetch: mockRefetchSourceContext,
  }),
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-test",
}));

vi.mock("@multica/core/issues/queries", () => ({
  sourceContextPreviewOptions: (wsId: string, anchorCommentId: string) => ({
    queryKey: ["source-context", "preview", wsId, anchorCommentId],
  }),
}));

vi.mock("@multica/core/issues/stores/draft-store", () => ({
  useIssueDraftStore: {
    getState: () => ({
      beginIsolatedDraft: mockBeginIsolatedDraft,
      endIsolatedDraft: mockEndIsolatedDraft,
      setDraft: mockSetDraft,
    }),
  },
}));

const mockSetExpanded = vi.hoisted(() => vi.fn());
const mockCreateModeStore = {
  expanded: false,
  setExpanded: mockSetExpanded,
};

vi.mock("@multica/core/issues/stores/create-mode-store", () => ({
  useCreateModeStore: Object.assign(
    (selector: (s: typeof mockCreateModeStore) => unknown) =>
      selector(mockCreateModeStore),
    { getState: () => mockCreateModeStore },
  ),
}));

vi.mock("@multica/ui/components/ui/dialog", () => ({
  Dialog: ({ children }: { children: ReactNode }) => <div>{children}</div>,
  DialogContent: ({
    className,
    children,
  }: {
    className?: string;
    children: ReactNode;
  }) => (
    <div data-testid="dialog-content" className={className}>
      {children}
    </div>
  ),
}));

vi.mock("./create-issue", () => ({
  CreateIssuePanel: ({
    data,
    isExpanded,
    setIsExpanded,
  }: {
    data?: Record<string, unknown> | null;
    isExpanded?: boolean;
    setIsExpanded?: (v: boolean) => void;
  }) => (
    <div>
      <button type="button" onClick={() => setIsExpanded?.(!isExpanded)}>
        toggle size
      </button>
      panel · {String(data?.anchor_comment_id ?? "ordinary")} ·{" "}
      {data?.source_context_expanded ? "expanded" : "collapsed"}
      <span data-testid="panel-assignee">
        {data?.assignee_type ? `${String(data.assignee_type)}:${String(data.assignee_id)}` : "none"}
      </span>
      <span data-testid="panel-desc">{String(data?.initial_description ?? "")}</span>
      <button
        type="button"
        onClick={() =>
          (data?.source_context_on_expanded_change as ((expanded: boolean) => void) | undefined)?.(
            !data?.source_context_expanded,
          )
        }
      >
        toggle source context
      </button>
    </div>
  ),
  createIssueDialogContentClass: (isExpanded: boolean) =>
    `unified-dialog-class ${isExpanded ? "unified-expanded" : "unified-compact"}`,
}));

import { CreateIssueDialog } from "./create-issue-dialog";

function contentClass() {
  return screen.getByTestId("dialog-content").className;
}

describe("CreateIssueDialog", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockCreateModeStore.expanded = false;
  });

  it("opens at the size the dialog was last left at", () => {
    mockCreateModeStore.expanded = true;
    render(<CreateIssueDialog onClose={vi.fn()} />);
    expect(contentClass()).toContain("unified-expanded");

    fireEvent.click(screen.getByRole("button", { name: "toggle size" }));
    expect(mockSetExpanded).toHaveBeenCalledWith(false);
  });

  it("opens compact when the dialog was last left compact", () => {
    render(<CreateIssueDialog onClose={vi.fn()} />);
    expect(contentClass()).toContain("unified-compact");

    fireEvent.click(screen.getByRole("button", { name: "toggle size" }));
    expect(mockSetExpanded).toHaveBeenCalledWith(true);
  });

  it("normalizes legacy agent_id, squad_id, and prompt payloads and isolates prompt-seeded sessions", () => {
    const view = render(
      <CreateIssueDialog
        onClose={vi.fn()}
        data={{ agent_id: "agent-1", prompt: "Fix login contrast" }}
      />,
    );
    expect(mockBeginIsolatedDraft).toHaveBeenCalledTimes(1);
    expect(mockSetDraft).toHaveBeenCalledWith({ description: "Fix login contrast" });
    expect(screen.getByTestId("panel-assignee")).toHaveTextContent("agent:agent-1");
    expect(screen.getByTestId("panel-desc")).toHaveTextContent("Fix login contrast");
    view.unmount();
    expect(mockEndIsolatedDraft).toHaveBeenCalledTimes(1);

    render(<CreateIssueDialog onClose={vi.fn()} data={{ squad_id: "squad-9" }} />);
    expect(screen.getByTestId("panel-assignee")).toHaveTextContent("squad:squad-9");
  });

  it("seeds isolated drafts with title, description, and attachments", () => {
    const view = render(
      <CreateIssueDialog
        onClose={vi.fn()}
        data={{
          isolated_draft: true,
          initial_title: "Recovered",
          prompt: "Recovered body",
        }}
      />,
    );
    expect(mockBeginIsolatedDraft).toHaveBeenCalledTimes(1);
    expect(mockSetDraft).toHaveBeenCalledWith({
      title: "Recovered",
      description: "Recovered body",
    });
    view.unmount();
    expect(mockEndIsolatedDraft).toHaveBeenCalledTimes(1);
  });

  it("isolates source-context drafts and expands dialog height on preview toggle", () => {
    const view = render(
      <CreateIssueDialog
        onClose={vi.fn()}
        data={{ anchor_comment_id: "comment-source", parent_issue_id: "parent-source" }}
      />,
    );

    expect(mockBeginIsolatedDraft).toHaveBeenCalledTimes(1);
    expect(screen.getByText(/panel · comment-source · collapsed/)).toBeInTheDocument();
    expect(contentClass()).toContain("unified-compact");

    fireEvent.click(screen.getByRole("button", { name: "toggle source context" }));
    expect(screen.getByText(/panel · comment-source · expanded/)).toBeInTheDocument();
    expect(contentClass()).toContain("!h-5/6");

    view.unmount();
    expect(mockEndIsolatedDraft).toHaveBeenCalledTimes(1);
  });
});
