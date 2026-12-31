import { describe, it, expect, vi, beforeEach } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useAppearanceStore } from "@multica/core/appearance";
import { onIssueCreated, onIssueDeleted } from "@multica/core/issues/ws-updaters";
import type { Issue, IssueTreeNode, IssueTreeResponse } from "@multica/core/types";
import { I18nProvider } from "@multica/core/i18n/react";
import enIssues from "../../locales/en/issues.json";
import enCommon from "../../locales/en/common.json";
import { IssueTreeDialog } from "./issue-tree-dialog";

const TEST_RESOURCES = { en: { issues: enIssues, common: enCommon } };

const mockApiObj = vi.hoisted(() => ({
  getIssueTree: vi.fn(),
  listIssueStatuses: vi.fn().mockResolvedValue({ statuses: [] }),
}));

vi.mock("@multica/core/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/api")>();
  return {
    api: mockApiObj,
    ApiError: actual.ApiError,
  };
});

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({
    getActorName: (_type: string, id: string) => (id === "user-1" ? "Alice" : "Unknown"),
    hasActor: () => true,
  }),
}));

vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    issueDetail: (ref: string) => `/acme/issues/${ref}`,
  }),
  issueRouteRef: (issue: { id: string; identifier?: string | null }) =>
    issue.identifier ?? issue.id,
}));

vi.mock("../../navigation", () => ({
  AppLink: ({
    href,
    children,
    onClick,
    ...rest
  }: {
    href: string;
    children?: React.ReactNode;
    onClick?: (e: React.MouseEvent<HTMLAnchorElement>) => void;
    [key: string]: unknown;
  }) => (
    <a
      href={href}
      onClick={(e) => {
        e.preventDefault();
        onClick?.(e);
      }}
      {...rest}
    >
      {children}
    </a>
  ),
}));

function makeNode(
  id: string,
  identifier: string,
  title: string,
  parentId: string | null,
  status = "todo",
  number = 1,
): IssueTreeNode {
  return {
    id,
    workspace_id: "ws-1",
    number,
    identifier,
    title,
    status,
    status_category:
      status === "done"
        ? "done"
        : status === "cancelled"
          ? "closed"
          : status === "in_progress"
            ? "started"
            : "unstarted",
    priority: "none",
    assignee_type: "member",
    assignee_id: "user-1",
    parent_issue_id: parentId,
    project_id: null,
    stage: null,
  };
}

function renderTreeDialog(props: {
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  issueId?: string;
} = {}) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: Infinity } },
  });
  const onOpenChange = props.onOpenChange ?? vi.fn();
  const renderForOpen = (isOpen: boolean) => (
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      <QueryClientProvider client={qc}>
        <IssueTreeDialog
          wsId="ws-1"
          issueId={props.issueId ?? "cur-1"}
          rootIdentifierHint="TES-10"
          open={isOpen}
          onOpenChange={onOpenChange}
        />
      </QueryClientProvider>
    </I18nProvider>
  );
  const result = render(renderForOpen(props.open ?? true));
  return {
    qc,
    onOpenChange,
    ...result,
    rerenderOpen: (isOpen: boolean) => result.rerender(renderForOpen(isOpen)),
  };
}

describe("IssueTreeDialog", () => {
  beforeEach(() => {
    mockApiObj.getIssueTree.mockReset();
    mockApiObj.listIssueStatuses.mockReset().mockResolvedValue({ statuses: [] });
    useAppearanceStore.setState({ reduceMotion: false });
  });

  it("renders loading skeleton with disabled zoom controls while fetching", () => {
    mockApiObj.getIssueTree.mockReturnValue(new Promise(() => {}));
    renderTreeDialog();
    expect(screen.getByText("Loading issue tree...")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Zoom out" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Zoom in" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Fit view" })).toBeDisabled();
  });

  it("renders full tree, highlights current node, collapses branches, and zooms", async () => {
    const response: IssueTreeResponse = {
      root_id: "root-1",
      current_id: "cur-1",
      truncated: false,
      nodes: [
        makeNode("root-1", "TES-10", "Root Task", null, "in_progress", 10),
        makeNode("cur-1", "TES-11", "Current Task", "root-1", "in_progress", 11),
        makeNode("sib-1", "TES-12", "Sibling Branch", "root-1", "done", 12),
        makeNode("leaf-1", "TES-13", "Hidden Child 1", "sib-1", "done", 13),
        makeNode("leaf-2", "TES-14", "Hidden Child 2", "sib-1", "done", 14),
      ],
    };
    mockApiObj.getIssueTree.mockResolvedValue(response);

    const { onOpenChange } = renderTreeDialog();

    await waitFor(() => {
      expect(screen.getByText("Root Task")).toBeInTheDocument();
    });
    expect(screen.getByText("Current Task")).toBeInTheDocument();
    expect(screen.getByText("Current")).toBeInTheDocument();
    expect(screen.getByText("5 issues · 3 levels")).toBeInTheDocument();

    // Collapse sibling branch without closing dialog or triggering navigation
    const foldBtn = screen.getByRole("button", {
      name: "Collapse TES-12 (2 sub-issues)",
    });
    fireEvent.click(foldBtn);
    expect(onOpenChange).not.toHaveBeenCalled();
    expect(screen.getByText("3 issues · 2 levels")).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.queryByText("Hidden Child 1")).not.toBeInTheDocument();
    });

    // Expand back
    fireEvent.click(
      screen.getByRole("button", { name: "Expand TES-12 (2 sub-issues)" }),
    );
    await waitFor(() => {
      expect(screen.getByText("Hidden Child 1")).toBeInTheDocument();
    });

    // Zoom in / reset
    // Without a measured canvas, three levels open at 98% of the 880px fallback.
    const zoomIn = screen.getByRole("button", { name: "Zoom in" });
    fireEvent.click(zoomIn);
    expect(screen.getByRole("button", { name: "Reset zoom to 100%" })).toHaveTextContent("108%");
    fireEvent.click(screen.getByRole("button", { name: "Reset zoom to 100%" }));
    expect(screen.getByRole("button", { name: "Reset zoom to 100%" })).toHaveTextContent("100%");

    // Clicking a node closes the dialog on normal left-click
    const link = screen.getByRole("link", { name: /TES-10 Root Task/i });
    fireEvent.click(link);
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("does not close dialog on Cmd/Ctrl+click node navigation", async () => {
    mockApiObj.getIssueTree.mockResolvedValue({
      root_id: "root-1",
      current_id: "cur-1",
      truncated: false,
      nodes: [
        makeNode("root-1", "TES-10", "Root Task", null, "in_progress", 10),
        makeNode("cur-1", "TES-11", "Current Task", "root-1", "todo", 11),
      ],
    });
    const { onOpenChange } = renderTreeDialog();
    await waitFor(() => expect(screen.getByText("Root Task")).toBeInTheDocument());

    fireEvent.click(screen.getByRole("link", { name: /TES-10 Root Task/i }), {
      metaKey: true,
    });
    expect(onOpenChange).not.toHaveBeenCalled();
  });

  it("renders isolated single-node empty hint", async () => {
    mockApiObj.getIssueTree.mockResolvedValue({
      root_id: "cur-1",
      current_id: "cur-1",
      truncated: false,
      nodes: [makeNode("cur-1", "TES-11", "Only Task", null, "todo", 11)],
    });
    renderTreeDialog();
    await waitFor(() => {
      expect(screen.getByText("Only this issue is in the tree")).toBeInTheDocument();
    });
    expect(screen.getByText("1 issue · 1 level")).toBeInTheDocument();
  });

  it("renders error state and retries on click", async () => {
    mockApiObj.getIssueTree.mockRejectedValueOnce(new Error("Network error"));
    renderTreeDialog();

    await waitFor(() => {
      expect(screen.getByText("Failed to load issue tree")).toBeInTheDocument();
    });
    expect(screen.getByRole("button", { name: "Zoom in" })).toBeDisabled();

    mockApiObj.getIssueTree.mockResolvedValueOnce({
      root_id: "cur-1",
      current_id: "cur-1",
      truncated: false,
      nodes: [makeNode("cur-1", "TES-11", "Recovered Task", null, "todo", 11)],
    });
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() => {
      expect(screen.getByText("Recovered Task")).toBeInTheDocument();
    });
  });

  it("drops a deleted sub-issue from the open tree after the refresh window", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const root = makeNode("root-1", "TES-10", "Root Task", null, "in_progress", 10);
      const current = makeNode("cur-1", "TES-11", "Current Task", "root-1", "todo", 11);
      const doomed = makeNode("gone-1", "TES-12", "Deleted Task", "root-1", "todo", 12);
      mockApiObj.getIssueTree
        .mockResolvedValueOnce({
          root_id: "root-1",
          current_id: "cur-1",
          truncated: false,
          nodes: [root, current, doomed],
        })
        .mockResolvedValue({
          root_id: "root-1",
          current_id: "cur-1",
          truncated: false,
          nodes: [root, current],
        });
      const { qc } = renderTreeDialog();
      await waitFor(() => {
        expect(screen.getByText("Deleted Task")).toBeInTheDocument();
      });

      onIssueDeleted(qc, "ws-1", "gone-1");
      await act(async () => { await vi.advanceTimersByTimeAsync(1500); });

      await waitFor(() => {
        expect(screen.queryByText("Deleted Task")).not.toBeInTheDocument();
      });
      expect(mockApiObj.getIssueTree).toHaveBeenCalledTimes(2);
      expect(screen.queryByRole("link", { name: /TES-12/ })).not.toBeInTheDocument();
      expect(screen.getByText("Current Task")).toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

  it("drops a sub-issue deleted while the tree refresh that added it is in flight", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const root = makeNode("root-1", "TES-10", "Root Task", null, "in_progress", 10);
      const current = makeNode("cur-1", "TES-11", "Current Task", "root-1", "todo", 11);
      const added = makeNode("new-1", "TES-13", "Short-lived Task", "root-1", "todo", 13);
      const tree = (nodes: IssueTreeNode[]): IssueTreeResponse => ({
        root_id: "root-1",
        current_id: "cur-1",
        truncated: false,
        nodes,
      });
      let answerStale: (value: IssueTreeResponse) => void = () => {};
      mockApiObj.getIssueTree
        .mockResolvedValueOnce(tree([root, current]))
        .mockImplementationOnce(
          () => new Promise<IssueTreeResponse>((resolve) => (answerStale = resolve)),
        )
        .mockResolvedValue(tree([root, current]));
      const { qc } = renderTreeDialog();
      await waitFor(() => {
        expect(screen.getByText("Current Task")).toBeInTheDocument();
      });

      onIssueCreated(qc, "ws-1", {
        id: "new-1",
        workspace_id: "ws-1",
        parent_issue_id: "root-1",
        status: "todo",
      } as Issue);
      await act(async () => { await vi.advanceTimersByTimeAsync(1500); });
      await waitFor(() => expect(mockApiObj.getIssueTree).toHaveBeenCalledTimes(2));

      // Deleted before the refresh answers, with the issue still in its response.
      onIssueDeleted(qc, "ws-1", "new-1");
      answerStale(tree([root, current, added]));
      await act(async () => { await vi.advanceTimersByTimeAsync(1500); });

      await waitFor(() => {
        expect(mockApiObj.getIssueTree).toHaveBeenCalledTimes(3);
        expect(screen.queryByText("Short-lived Task")).not.toBeInTheDocument();
      });
      expect(screen.queryByRole("link", { name: /TES-13/ })).not.toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

  it("counts levels in the depth notice like the footer summary", async () => {
    mockApiObj.getIssueTree.mockResolvedValue({
      root_id: "cur-1",
      current_id: "cur-1",
      truncated: true,
      truncated_reason: "depth",
      max_depth: 20,
      nodes: [makeNode("cur-1", "TES-11", "Deep Task", null, "todo", 11)],
    });
    renderTreeDialog();
    await waitFor(() => {
      expect(
        screen.getByText("Tree exceeds 21 levels - showing the current path window"),
      ).toBeInTheDocument();
    });
  });

  it("shows dismissible truncation notice when server truncates large tree", async () => {
    mockApiObj.getIssueTree.mockResolvedValue({
      root_id: "cur-1",
      current_id: "cur-1",
      truncated: true,
      truncated_reason: "nodes",
      max_depth: 20,
      nodes: [makeNode("cur-1", "TES-11", "Large Root", null, "todo", 11)],
    });
    renderTreeDialog();

    await waitFor(() => {
      expect(
        screen.getByText(/Tree is large - showing the first 1 issues/i),
      ).toBeInTheDocument();
    });
    fireEvent.click(screen.getByRole("button", { name: "Dismiss notice" }));
    expect(
      screen.queryByText(/Tree is large - showing the first 1 issues/i),
    ).not.toBeInTheDocument();
  });

  it("surfaces refresh error instead of stale cached tree on reopen", async () => {
    mockApiObj.getIssueTree.mockResolvedValueOnce({
      root_id: "root-1",
      current_id: "cur-1",
      truncated: false,
      nodes: [
        makeNode("root-1", "TES-10", "Cached Root", null, "in_progress", 10),
        makeNode("cur-1", "TES-11", "Cached Current", "root-1", "todo", 11),
      ],
    });
    const { rerenderOpen } = renderTreeDialog();
    await waitFor(() => expect(screen.getByText("Cached Root")).toBeInTheDocument());

    rerenderOpen(false);
    mockApiObj.getIssueTree.mockRejectedValueOnce(new Error("Server error 500"));
    rerenderOpen(true);

    await waitFor(() => {
      expect(screen.getByText("Failed to load issue tree")).toBeInTheDocument();
    });
    expect(screen.queryByText("Cached Root")).not.toBeInTheDocument();

    mockApiObj.getIssueTree.mockResolvedValueOnce({
      root_id: "root-1",
      current_id: "cur-1",
      truncated: false,
      nodes: [
        makeNode("root-1", "TES-10", "Fresh Root", null, "in_progress", 10),
        makeNode("cur-1", "TES-11", "Cached Current", "root-1", "todo", 11),
      ],
    });
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() => {
      expect(screen.getByText("Fresh Root")).toBeInTheDocument();
    });
  });

  it("preserves user zoom and collapse changes when reopen background refetch settles", async () => {
    const initialTree: IssueTreeResponse = {
      root_id: "root-1",
      current_id: "cur-1",
      truncated: false,
      nodes: [
        makeNode("root-1", "TES-10", "Root Task", null, "in_progress", 10),
        makeNode("cur-1", "TES-11", "Current Task", "root-1", "in_progress", 11),
        makeNode("sib-1", "TES-12", "Sibling Branch", "root-1", "done", 12),
        makeNode("leaf-1", "TES-13", "Child Leaf", "sib-1", "done", 13),
      ],
    };
    mockApiObj.getIssueTree.mockResolvedValueOnce(initialTree);
    const { rerenderOpen } = renderTreeDialog();
    await waitFor(() => expect(screen.getByText("Child Leaf")).toBeInTheDocument());

    rerenderOpen(false);

    let resolveRefetch!: (val: IssueTreeResponse) => void;
    mockApiObj.getIssueTree.mockImplementationOnce(
      () =>
        new Promise<IssueTreeResponse>((resolve) => {
          resolveRefetch = resolve;
        }),
    );
    rerenderOpen(true);
    await waitFor(() => expect(screen.getByText("Child Leaf")).toBeInTheDocument());

    // User zooms and collapses a branch while background refetch is still pending
    fireEvent.click(screen.getByRole("button", { name: "Zoom in" }));
    expect(screen.getByRole("button", { name: "Reset zoom to 100%" })).toHaveTextContent("108%");
    fireEvent.click(screen.getByRole("button", { name: "Collapse TES-12 (1 sub-issue)" }));
    expect(screen.getByText("3 issues · 2 levels")).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.queryByText("Child Leaf")).not.toBeInTheDocument();
    });

    // Background refetch resolves with updated data — user state must remain intact
    resolveRefetch({
      ...initialTree,
      nodes: [
        makeNode("root-1", "TES-10", "Updated Root Task", null, "in_progress", 10),
        ...initialTree.nodes.slice(1),
      ],
    });

    await waitFor(() => expect(screen.getByText("Updated Root Task")).toBeInTheDocument());
    expect(screen.getByRole("button", { name: "Reset zoom to 100%" })).toHaveTextContent("108%");
    expect(screen.queryByText("Child Leaf")).not.toBeInTheDocument();
  });

  it("re-initializes collapse state and opening zoom on reopen when fresh data crosses threshold", async () => {
    const buildTree = (leafCount: number): IssueTreeResponse => {
      const nodes: IssueTreeNode[] = [
        makeNode("root-1", "TES-1", "Root", null, "in_progress", 1),
        makeNode("branch-1", "TES-2", "Done Branch", "root-1", "done", 2),
      ];
      for (let i = 1; i <= leafCount; i++) {
        nodes.push(makeNode(`leaf-${i}`, `TES-${i + 2}`, `Leaf ${i}`, "branch-1", "done", i + 2));
      }
      return {
        root_id: "root-1",
        current_id: "root-1",
        truncated: false,
        nodes,
      };
    };

    mockApiObj.getIssueTree
      .mockResolvedValueOnce(buildTree(38))
      .mockResolvedValueOnce(buildTree(39));

    const { rerenderOpen } = renderTreeDialog({ issueId: "root-1" });
    await waitFor(() => expect(screen.getByText("40 issues · 3 levels")).toBeInTheDocument());
    expect(screen.getByRole("button", { name: "Reset zoom to 100%" })).toHaveTextContent("98%");

    rerenderOpen(false);
    rerenderOpen(true);

    await waitFor(() => expect(screen.getByText("2 issues · 2 levels")).toBeInTheDocument());
    expect(screen.getByText("+39")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Reset zoom to 100%" })).toHaveTextContent("100%");
  });

  it("scrolls deep current node into view on open and reopen", async () => {
    const nodes: IssueTreeNode[] = [];
    for (let i = 0; i < 24; i++) {
      nodes.push(
        makeNode(
          `n-${i}`,
          `TES-${i + 1}`,
          `Chain ${i + 1}`,
          i === 0 ? null : `n-${i - 1}`,
          "in_progress",
          i + 1,
        ),
      );
    }
    mockApiObj.getIssueTree.mockResolvedValue({
      root_id: "n-0",
      current_id: "n-23",
      truncated: false,
      nodes,
    });

    const cwSpy = vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockImplementation(function (
      this: HTMLElement,
    ) {
      return this.dataset?.slot === "task-tree-canvas" ? 900 : 0;
    });
    const chSpy = vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockImplementation(function (
      this: HTMLElement,
    ) {
      return this.dataset?.slot === "task-tree-canvas" ? 600 : 0;
    });
    const swSpy = vi.spyOn(HTMLElement.prototype, "scrollWidth", "get").mockImplementation(function (
      this: HTMLElement,
    ) {
      return this.dataset?.slot === "task-tree-canvas" ? 6000 : 0;
    });
    const shSpy = vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockImplementation(function (
      this: HTMLElement,
    ) {
      return this.dataset?.slot === "task-tree-canvas" ? 600 : 0;
    });

    try {
      const { rerenderOpen } = renderTreeDialog({ issueId: "n-23" });
      await waitFor(() => expect(screen.getByText("Chain 24")).toBeInTheDocument());

      const canvas = document.querySelector('[data-slot="task-tree-canvas"]') as HTMLElement;
      await waitFor(() => {
        expect(canvas.scrollLeft).toBeGreaterThan(400);
      });

      rerenderOpen(false);
      canvas.scrollLeft = 0;
      rerenderOpen(true);

      await waitFor(() => {
        const reopenedCanvas = document.querySelector(
          '[data-slot="task-tree-canvas"]',
        ) as HTMLElement;
        expect(reopenedCanvas.scrollLeft).toBeGreaterThan(400);
      });
    } finally {
      cwSpy.mockRestore();
      chSpy.mockRestore();
      swSpy.mockRestore();
      shSpy.mockRestore();
    }
  });

  it("collapses branch synchronously without exit delay when reduced motion is enabled", async () => {
    useAppearanceStore.setState({ reduceMotion: true });
    mockApiObj.getIssueTree.mockResolvedValue({
      root_id: "root-1",
      current_id: "cur-1",
      truncated: false,
      nodes: [
        makeNode("root-1", "TES-10", "Root Task", null, "in_progress", 10),
        makeNode("cur-1", "TES-11", "Current Task", "root-1", "in_progress", 11),
        makeNode("sib-1", "TES-12", "Sibling Branch", "root-1", "done", 12),
        makeNode("leaf-1", "TES-13", "Hidden Child 1", "sib-1", "done", 13),
      ],
    });

    renderTreeDialog();
    await waitFor(() => expect(screen.getByText("Hidden Child 1")).toBeInTheDocument());

    fireEvent.click(screen.getByRole("button", { name: "Collapse TES-12 (1 sub-issue)" }));
    expect(screen.queryByText("Hidden Child 1")).not.toBeInTheDocument();
  });

  it("fits the whole tree on request and constrains motion wrapper and stage to scaled bounds", async () => {
    const nodes: IssueTreeNode[] = [
      makeNode("root-1", "TES-1", "Root", null, "in_progress", 1),
      makeNode("branch-1", "TES-2", "Done Branch", "root-1", "done", 2),
    ];
    for (let i = 1; i <= 38; i++) {
      nodes.push(makeNode(`leaf-${i}`, `TES-${i + 2}`, `Leaf ${i}`, "branch-1", "done", i + 2));
    }
    mockApiObj.getIssueTree.mockResolvedValue({
      root_id: "root-1",
      current_id: "root-1",
      truncated: false,
      nodes,
    });

    const cwSpy = vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockImplementation(function (
      this: HTMLElement,
    ) {
      return this.dataset?.slot === "task-tree-canvas" ? 1120 : 0;
    });
    const chSpy = vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockImplementation(function (
      this: HTMLElement,
    ) {
      return this.dataset?.slot === "task-tree-canvas" ? 674 : 0;
    });

    try {
      renderTreeDialog({ issueId: "root-1" });
      await waitFor(() => expect(screen.getByText("40 issues · 3 levels")).toBeInTheDocument());
      const zoom = screen.getByRole("button", { name: "Reset zoom to 100%" });
      expect(zoom).toHaveTextContent("100%");
      fireEvent.click(screen.getByRole("button", { name: "Fit view" }));
      expect(zoom).toHaveTextContent("25%");

      const stage = document.querySelector('[data-slot="task-tree-stage"]') as HTMLElement;
      const wrapper = document.querySelector('[data-slot="task-tree-motion-wrapper"]') as HTMLElement;
      const inner = document.querySelector('[data-slot="task-tree-inner"]') as HTMLElement;
      expect(stage).toHaveClass("overflow-hidden");

      const unscaledW = parseFloat(inner.style.width);
      const unscaledH = parseFloat(inner.style.height);
      const scaledW = parseFloat(wrapper.style.width);
      const scaledH = parseFloat(wrapper.style.height);
      const stageW = parseFloat(stage.style.width);
      const stageH = parseFloat(stage.style.height);

      expect(scaledW).toBeCloseTo(unscaledW * 0.25, 1);
      expect(scaledH).toBeCloseTo(unscaledH * 0.25, 1);
      expect(stageW).toBeCloseTo(Math.max(1120, scaledW), 1);
      expect(stageH).toBeCloseTo(Math.max(674, scaledH), 1);
    } finally {
      cwSpy.mockRestore();
      chSpy.mockRestore();
    }
  });

  it("constrains motion wrapper and scroll offset to scaled horizontal bounds for deep tree", async () => {
    const nodes: IssueTreeNode[] = [];
    for (let i = 0; i < 21; i++) {
      nodes.push(
        makeNode(
          `n-${i}`,
          `TES-${i + 1}`,
          `Chain ${i + 1}`,
          i === 0 ? null : `n-${i - 1}`,
          "in_progress",
          i + 1,
        ),
      );
    }
    mockApiObj.getIssueTree.mockResolvedValue({
      root_id: "n-0",
      current_id: "n-20",
      truncated: true,
      truncated_reason: "depth",
      max_depth: 20,
      nodes,
    });

    const cwSpy = vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockImplementation(function (
      this: HTMLElement,
    ) {
      return this.dataset?.slot === "task-tree-canvas" ? 1120 : 0;
    });
    const chSpy = vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockImplementation(function (
      this: HTMLElement,
    ) {
      return this.dataset?.slot === "task-tree-canvas" ? 674 : 0;
    });
    const swSpy = vi.spyOn(HTMLElement.prototype, "scrollWidth", "get").mockImplementation(function (
      this: HTMLElement,
    ) {
      if (this.dataset?.slot !== "task-tree-canvas") return 0;
      const stage = this.querySelector('[data-slot="task-tree-stage"]') as HTMLElement | null;
      return stage ? Math.round(parseFloat(stage.style.width)) : 1120;
    });
    const shSpy = vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockImplementation(function (
      this: HTMLElement,
    ) {
      if (this.dataset?.slot !== "task-tree-canvas") return 0;
      const stage = this.querySelector('[data-slot="task-tree-stage"]') as HTMLElement | null;
      return stage ? Math.round(parseFloat(stage.style.height)) : 674;
    });

    try {
      const { rerenderOpen } = renderTreeDialog({ issueId: "n-20" });
      await waitFor(() => expect(screen.getByText("Chain 21")).toBeInTheDocument());

      const stage = document.querySelector('[data-slot="task-tree-stage"]') as HTMLElement;
      const wrapper = document.querySelector('[data-slot="task-tree-motion-wrapper"]') as HTMLElement;
      const inner = document.querySelector('[data-slot="task-tree-inner"]') as HTMLElement;
      const canvas = document.querySelector('[data-slot="task-tree-canvas"]') as HTMLElement;

      const unscaledW = parseFloat(inner.style.width);
      const scaledW = parseFloat(wrapper.style.width);
      const stageW = parseFloat(stage.style.width);

      expect(scaledW).toBeCloseTo(unscaledW * 0.85, 1);
      expect(stageW).toBeCloseTo(scaledW, 1);

      const maxLeft = Math.round(stageW) - 1120;
      await waitFor(() => {
        expect(canvas.scrollLeft).toBeGreaterThan(400);
      });
      expect(canvas.scrollLeft).toBeLessThanOrEqual(maxLeft);

      rerenderOpen(false);
      canvas.scrollLeft = 0;
      rerenderOpen(true);

      await waitFor(() => {
        const reopenedCanvas = document.querySelector(
          '[data-slot="task-tree-canvas"]',
        ) as HTMLElement;
        expect(reopenedCanvas.scrollLeft).toBeGreaterThan(400);
        expect(reopenedCanvas.scrollLeft).toBeLessThanOrEqual(maxLeft);
      });
    } finally {
      cwSpy.mockRestore();
      chSpy.mockRestore();
      swSpy.mockRestore();
      shSpy.mockRestore();
    }
  });

  it("opens a parent with many children at full size, scrolled to the current issue", async () => {
    mockApiObj.getIssueTree.mockResolvedValue({
      root_id: "root-1",
      current_id: "kid-34",
      truncated: false,
      nodes: [
        makeNode("root-1", "TES-1", "Root Task", null, "in_progress", 1),
        ...Array.from({ length: 34 }, (_, i) =>
          makeNode(`kid-${i + 1}`, `TES-${i + 2}`, `Kid ${i + 1}`, "root-1", "todo", i + 2),
        ),
      ],
    });

    const stage = () => document.querySelector('[data-slot="task-tree-stage"]') as HTMLElement;
    const canvasSize = {
      clientWidth: () => 1120,
      clientHeight: () => 674,
      scrollWidth: () => Math.round(parseFloat(stage().style.width)),
      scrollHeight: () => Math.round(parseFloat(stage().style.height)),
    };
    const spies = (Object.keys(canvasSize) as (keyof typeof canvasSize)[]).map((prop) =>
      vi.spyOn(HTMLElement.prototype, prop, "get").mockImplementation(function (
        this: HTMLElement,
      ) {
        return this.dataset?.slot === "task-tree-canvas" && stage() ? canvasSize[prop]() : 0;
      }),
    );

    try {
      renderTreeDialog({ issueId: "kid-34" });
      await waitFor(() => expect(screen.getByText("Kid 34")).toBeInTheDocument());
      expect(screen.getByRole("button", { name: "Reset zoom to 100%" })).toHaveTextContent("100%");

      // Siblings stack, so the tree is no wider than its two levels.
      expect(stage().style.width).toBe("1120px");
      const canvas = document.querySelector('[data-slot="task-tree-canvas"]') as HTMLElement;
      // The last child is the bottom row, so the canvas scrolls to its end.
      await waitFor(() => expect(canvas.scrollTop).toBeGreaterThan(2000));
      expect(canvas.scrollTop).toBe(canvasSize.scrollHeight() - 674);
    } finally {
      spies.forEach((spy) => spy.mockRestore());
    }
  });

  it("keeps its opening zoom and position when a scrollbar changes the canvas size", async () => {
    // Four levels and seven leaves: 1164x724. In a 1108x674 canvas, 94% needs a
    // vertical scrollbar and 93% does not.
    mockApiObj.getIssueTree.mockResolvedValue({
      root_id: "root-1",
      current_id: "deep-4",
      truncated: false,
      nodes: [
        makeNode("root-1", "TES-1", "Root Task", null, "in_progress", 1),
        makeNode("deep-2", "TES-2", "Level 2", "root-1", "todo", 2),
        makeNode("deep-3", "TES-3", "Level 3", "deep-2", "todo", 3),
        makeNode("deep-4", "TES-4", "Level 4", "deep-3", "todo", 4),
        ...Array.from({ length: 6 }, (_, i) =>
          makeNode(`leaf-${i + 1}`, `TES-${i + 5}`, `Leaf ${i + 1}`, "root-1", "todo", i + 5),
        ),
      ],
    });

    const observers = new Set<() => void>();
    vi.stubGlobal(
      "ResizeObserver",
      class {
        private readonly notify: () => void;
        constructor(callback: () => void) {
          this.notify = callback;
        }
        observe(target: Element) {
          if ((target as HTMLElement).dataset?.slot === "task-tree-canvas") {
            observers.add(this.notify);
          }
        }
        unobserve() {}
        disconnect() {
          observers.delete(this.notify);
        }
      },
    );
    const slot = (name: string) =>
      document.querySelector(`[data-slot="task-tree-${name}"]`) as HTMLElement | null;
    const scrollbar = () =>
      parseFloat(slot("motion-wrapper")?.style.height ?? "0") > 674 ? 10 : 0;
    let outerWidth = 1200;
    const canvasSize = {
      offsetWidth: () => outerWidth,
      offsetHeight: () => 674,
      clientWidth: () => outerWidth - scrollbar(),
      clientHeight: () => 674,
      scrollWidth: () => Math.round(parseFloat(slot("stage")?.style.width ?? "0")),
      scrollHeight: () => Math.round(parseFloat(slot("stage")?.style.height ?? "0")),
    };
    const spies = (Object.keys(canvasSize) as (keyof typeof canvasSize)[]).map((prop) =>
      vi.spyOn(HTMLElement.prototype, prop, "get").mockImplementation(function (
        this: HTMLElement,
      ) {
        return this.dataset?.slot === "task-tree-canvas" ? canvasSize[prop]() : 0;
      }),
    );

    try {
      renderTreeDialog({ issueId: "deep-4" });
      await waitFor(() => expect(screen.getByText("Level 4")).toBeInTheDocument());
      expect(slot("inner")!.style.width).toBe("1164px");
      expect(slot("inner")!.style.transform).toBe("scale(1)");

      // The window shrinks, then every scrollbar change is reported back.
      outerWidth = 1108;
      const states: string[] = [];
      for (let i = 0; i < 6; i++) {
        act(() => observers.forEach((notify) => notify()));
        states.push(`${slot("inner")!.style.transform} top ${slot("canvas")!.scrollTop}`);
      }
      expect(states).toEqual(Array(6).fill("scale(0.93) top 0"));
    } finally {
      spies.forEach((spy) => spy.mockRestore());
      vi.unstubAllGlobals();
    }
  });
});
