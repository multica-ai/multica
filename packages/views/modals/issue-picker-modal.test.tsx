// @vitest-environment jsdom

import { act, cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { buildIssueStatusCatalog } from "@multica/core/issue-statuses";
import type { Issue } from "@multica/core/types";
import { renderWithI18n } from "../test/i18n";

const searchIssues = vi.fn();
const localSearchReady = vi.fn(() => false);

vi.mock("@multica/core/api", () => ({
  api: { searchIssues: (params: unknown) => searchIssues(params) },
}));
vi.mock("@multica/core/search-index", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/search-index")>();
  return {
    ...actual,
    isLocalSearchReady: () => localSearchReady(),
  };
});
vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "workspace-1",
}));
vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => buildIssueStatusCatalog(undefined),
}));

import { IssuePickerCommand, IssuePickerModal } from "./issue-picker-modal";

function issue(overrides: Partial<Issue>): Issue {
  return { id: "issue", identifier: "MUL-1", title: "An issue", status: "todo", ...overrides } as Issue;
}

const ORIGINAL = issue({ id: "original", identifier: "MUL-1", title: "Tap targets too small" });
const DUPLICATE = issue({
  id: "duplicate",
  identifier: "MUL-2",
  title: "Tap targets too small on iPhone",
  status: "cancelled",
  duplicate_of: { id: "original", identifier: "MUL-1", title: "Tap targets too small", status: "todo" },
});

afterEach(() => {
  cleanup();
  searchIssues.mockReset();
  localSearchReady.mockReset();
  localSearchReady.mockReturnValue(false);
});

it("keeps a failed inline search distinct from no matches and retries in place", async () => {
  localSearchReady.mockReturnValue(true);
  searchIssues.mockRejectedValueOnce(new Error("Offline")).mockResolvedValueOnce({ issues: [] });
  renderWithI18n(
    <IssuePickerCommand
      open
      inlineLabel="Set parent issue"
      onOpenChange={vi.fn()}
      excludeIds={[]}
      onSelect={vi.fn()}
    />,
  );
  const input = screen.getByRole("combobox", { name: "Set parent issue" });
  fireEvent.change(input, { target: { value: "release" } });
  expect(screen.queryByText("No issues found.")).toBeNull();
  fireEvent.click(await screen.findByRole("button", { name: "Retry" }));
  await screen.findByText("No issues found.");
  expect(searchIssues).toHaveBeenLastCalledWith(expect.objectContaining({ q: "release" }));
  fireEvent.click(screen.getByRole("button", { name: "Clear search" }));
  expect(input).toHaveValue("");
  expect(input).toHaveFocus();
});

// The mark-as-duplicate picker must not offer an issue that is itself a
// duplicate; the server would reject it after the dialog has already closed.
describe("IssuePickerModal isSelectable", () => {
  it("drops unselectable issues from search results", async () => {
    searchIssues.mockResolvedValue({ issues: [ORIGINAL, DUPLICATE] });
    renderWithI18n(
      <IssuePickerModal
        open
        onOpenChange={() => {}}
        title="Mark as duplicate"
        description="Pick the original"
        excludeIds={[]}
        isSelectable={(candidate) => !candidate.duplicate_of}
        onSelect={() => {}}
      />,
    );

    fireEvent.change(screen.getByPlaceholderText("Search issues..."), { target: { value: "tap" } });
    await waitFor(() => expect(searchIssues).toHaveBeenCalled());
    await screen.findByText("Tap targets too small");
    expect(screen.queryByText("Tap targets too small on iPhone")).toBeNull();
  });

  it("drops unselectable issues from suggestions too", () => {
    renderWithI18n(
      <IssuePickerModal
        open
        onOpenChange={() => {}}
        title="Mark as duplicate"
        description="Pick the original"
        excludeIds={[]}
        suggestions={[{ key: "recent", heading: "Recently viewed", issues: [DUPLICATE, ORIGINAL] }]}
        isSelectable={(candidate) => !candidate.duplicate_of}
        onSelect={() => {}}
      />,
    );

    expect(screen.getByText("Recently viewed")).toBeTruthy();
    expect(screen.getByText("Tap targets too small")).toBeTruthy();
    expect(screen.queryByText("Tap targets too small on iPhone")).toBeNull();
  });
});

// A picker that stays open on select (adding a blocker) must show the click
// landed while the write is out, instead of looking frozen (MUL-10169).
describe("IssuePickerModal pending select", () => {
  it("marks the clicked row busy while the caller's write is in flight", () => {
    const onSelect = vi.fn();
    const props = {
      open: true,
      onOpenChange: () => {},
      title: "Wait for another task",
      description: "Pick a blocker",
      excludeIds: [],
      closeOnSelect: false,
      suggestions: [{ key: "recent", heading: "Recently viewed", issues: [ORIGINAL] }],
      onSelect,
    };
    const { rerender } = renderWithI18n(<IssuePickerModal {...props} />);
    expect(screen.queryByRole("status")).toBeNull();

    fireEvent.click(screen.getByText("Tap targets too small"));
    expect(onSelect).toHaveBeenCalledWith(ORIGINAL);
    rerender(<IssuePickerModal {...props} pending />);
    expect(screen.getByRole("status")).toBeTruthy();

    // A second click while pending is ignored.
    fireEvent.click(screen.getByText("Tap targets too small"));
    expect(onSelect).toHaveBeenCalledTimes(1);
  });
});

describe("IssuePickerModal fast search (MUL-11685)", () => {
  it("queries with zero debounce when local index is ready or for exact identifiers", async () => {
    vi.useFakeTimers();
    try {
      searchIssues.mockResolvedValue({ issues: [ORIGINAL] });

      localSearchReady.mockReturnValue(true);
      const { unmount } = renderWithI18n(
        <IssuePickerModal
          open
          onOpenChange={() => {}}
          title="Pick an issue"
          description="Choose one"
          excludeIds={[]}
          onSelect={() => {}}
        />,
      );
      fireEvent.change(screen.getByPlaceholderText("Search issues..."), { target: { value: "tap" } });
      await act(async () => {
        await Promise.resolve();
      });
      expect(searchIssues).toHaveBeenCalledWith(expect.objectContaining({ q: "tap" }));
      unmount();

      searchIssues.mockClear();
      localSearchReady.mockReturnValue(false);
      renderWithI18n(
        <IssuePickerModal
          open
          onOpenChange={() => {}}
          title="Pick an issue"
          description="Choose one"
          excludeIds={[]}
          onSelect={() => {}}
        />,
      );
      fireEvent.change(screen.getByPlaceholderText("Search issues..."), { target: { value: "MUL-1" } });
      await act(async () => {
        await Promise.resolve();
      });
      expect(searchIssues).toHaveBeenCalledWith(expect.objectContaining({ q: "MUL-1" }));
    } finally {
      vi.useRealTimers();
    }
  });

  it("keeps matching rows visible across consecutive keystrokes while next search is in flight", async () => {
    localSearchReady.mockReturnValue(true);
    const second = issue({ id: "second", identifier: "MUL-3", title: "Tap layout shift" });
    searchIssues.mockResolvedValueOnce({ issues: [ORIGINAL, second] });
    searchIssues.mockImplementationOnce(() => new Promise(() => {}));

    renderWithI18n(
      <IssuePickerModal
        open
        onOpenChange={() => {}}
        title="Pick an issue"
        description="Choose one"
        excludeIds={[]}
        onSelect={() => {}}
      />,
    );

    const input = screen.getByPlaceholderText("Search issues...");
    fireEvent.change(input, { target: { value: "tap" } });
    await screen.findByText("Tap targets too small");
    expect(screen.getByText("Tap layout shift")).toBeTruthy();

    fireEvent.change(input, { target: { value: "tap targets" } });
    // Matching row remains visible; non-matching row is filtered out immediately.
    expect(screen.getByText("Tap targets too small")).toBeTruthy();
    expect(screen.queryByText("Tap layout shift")).toBeNull();
  });

  it("re-ranks exact MUL-12 ahead of stale MUL-120 and disables stale non-direct rows on Enter (MUL-11685)", async () => {
    localSearchReady.mockReturnValue(true);
    const mul120 = issue({ id: "i-120", identifier: "MUL-120", title: "Bulk import" });
    const mul12 = issue({ id: "i-12", identifier: "MUL-12", title: "Original bug" });
    searchIssues
      .mockResolvedValueOnce({ issues: [mul120, mul12] })
      // MUL-12 search stays in flight
      .mockImplementationOnce(() => new Promise(() => {}))
      // Zero-intersection Search re stays in flight
      .mockImplementationOnce(() => new Promise(() => {}));

    const onSelect = vi.fn();
    renderWithI18n(
      <IssuePickerModal
        open
        onOpenChange={() => {}}
        title="Mark as duplicate"
        description="Pick the original"
        excludeIds={[]}
        onSelect={onSelect}
      />,
    );

    const input = screen.getByPlaceholderText("Search issues...");
    fireEvent.change(input, { target: { value: "MUL-1" } });
    await screen.findByText("MUL-120");

    // Narrow to MUL-12 while pending: MUL-12 moves to row 0 and Enter selects MUL-12 (not MUL-120).
    fireEvent.change(input, { target: { value: "MUL-12" } });
    const options = Array.from(document.querySelectorAll<HTMLElement>('[role="option"]'));
    expect(options[0]!.textContent).toContain("MUL-12");
    expect(options[1]!.textContent).toContain("MUL-120");
    expect(options[1]!.getAttribute("aria-disabled")).toBe("true");

    fireEvent.keyDown(input, { key: "Enter" });
    await waitFor(() => {
      expect(onSelect).toHaveBeenCalledWith(expect.objectContaining({ id: "i-12", identifier: "MUL-12" }));
    });

    // Zero-intersection query while pending keeps prior rows disabled instead of flashing Searching.
    onSelect.mockClear();
    fireEvent.change(input, { target: { value: "Search re" } });
    expect(screen.queryByText("Searching...")).toBeNull();
    const staleOptions = Array.from(document.querySelectorAll<HTMLElement>('[role="option"]'));
    expect(staleOptions.length).toBeGreaterThan(0);
    for (const opt of staleOptions) {
      expect(opt.getAttribute("aria-disabled")).toBe("true");
    }
    fireEvent.keyDown(input, { key: "Enter" });
    expect(onSelect).not.toHaveBeenCalled();
  });

  it("uses RAM searchIssuesLite during typing and resolves full issue only on select (MUL-11685)", async () => {
    const mod = await import("@multica/core/search-index");
    const liteSpy = vi.spyOn(mod, "searchIssuesLite");
    const resolveSpy = vi.spyOn(mod, "resolveSearchIssue");
    const parentFiltered = issue({
      id: "i-child",
      identifier: "MUL-50",
      title: "Search child task",
      parent_issue_id: "parent-1",
    });
    const projectFiltered = issue({
      id: "i-same-proj",
      identifier: "MUL-51",
      title: "Search same project",
      project_id: "proj-1",
    });
    const valid = issue({
      id: "i-valid",
      identifier: "MUL-52",
      title: "Search valid target",
      assignee_type: "agent",
      assignee_id: "agent-9",
    });
    searchIssues.mockResolvedValue({ issues: [parentFiltered, projectFiltered, valid] });
    localSearchReady.mockReturnValue(true);

    const onSelect = vi.fn();
    try {
      renderWithI18n(
        <IssuePickerModal
          open
          onOpenChange={() => {}}
          title="Pick an issue"
          description="Choose one"
          excludeIds={[]}
          isSelectable={(c) => c.parent_issue_id !== "parent-1" && c.project_id !== "proj-1"}
          onSelect={onSelect}
        />,
      );

      const input = screen.getByPlaceholderText("Search issues...");
      fireEvent.change(input, { target: { value: "s" } });
      fireEvent.change(input, { target: { value: "se" } });
      fireEvent.change(input, { target: { value: "sea" } });

      await screen.findByText("Search valid target");
      expect(screen.queryByText("Search child task")).toBeNull();
      expect(screen.queryByText("Search same project")).toBeNull();
      expect(liteSpy).toHaveBeenCalledTimes(3);
      expect(resolveSpy).not.toHaveBeenCalled();

      fireEvent.click(screen.getByText("Search valid target"));
      await waitFor(() => {
        expect(resolveSpy).toHaveBeenCalledTimes(1);
        expect(onSelect).toHaveBeenCalledWith(
          expect.objectContaining({
            id: "i-valid",
            assignee_type: "agent",
            assignee_id: "agent-9",
          }),
        );
      });
    } finally {
      liteSpy.mockRestore();
      resolveSpy.mockRestore();
    }
  });

  it("ignores stale hydration after close/reopen and re-checks isSelectable on hydrated full record (MUL-11685)", async () => {
    const mod = await import("@multica/core/search-index");
    const issueA = issue({ id: "i-a", identifier: "MUL-10", title: "Parent candidate A" });
    const issueB = issue({ id: "i-b", identifier: "MUL-20", title: "Parent candidate B" });
    const staleBecameDup = issue({
      id: "i-dup-now",
      identifier: "MUL-30",
      title: "Became duplicate on server",
    });

    let resolveA!: (val: Issue | null) => void;
    let resolveB!: (val: Issue | null) => void;
    const resolveSpy = vi
      .spyOn(mod, "resolveSearchIssue")
      .mockImplementationOnce(
        () =>
          new Promise<Issue | null>((resolve) => {
            resolveA = resolve;
          }),
      )
      .mockImplementationOnce(
        () =>
          new Promise<Issue | null>((resolve) => {
            resolveB = resolve;
          }),
      )
      .mockResolvedValueOnce({
        ...staleBecameDup,
        status: "cancelled",
        duplicate_of: { id: "i-orig", identifier: "MUL-1", title: "Orig", status: "todo" },
      });

    localSearchReady.mockReturnValue(true);
    searchIssues.mockResolvedValue({ issues: [issueA, issueB, staleBecameDup] });
    const onSelect = vi.fn();

    try {
      const { rerender } = renderWithI18n(
        <IssuePickerModal
          open
          onOpenChange={() => {}}
          title="Pick an issue"
          description="Choose one"
          excludeIds={[]}
          isSelectable={(c) => !c.duplicate_of}
          onSelect={onSelect}
        />,
      );

      // 1. Pick A (slow hydration), close modal, reopen, pick B (fast hydration).
      fireEvent.change(screen.getByPlaceholderText("Search issues..."), { target: { value: "Parent" } });
      await screen.findByText("Parent candidate A");
      fireEvent.click(screen.getByText("Parent candidate A"));

      rerender(
        <IssuePickerModal
          open={false}
          onOpenChange={() => {}}
          title="Pick an issue"
          description="Choose one"
          excludeIds={[]}
          isSelectable={(c) => !c.duplicate_of}
          onSelect={onSelect}
        />,
      );
      rerender(
        <IssuePickerModal
          open
          onOpenChange={() => {}}
          title="Pick an issue"
          description="Choose one"
          excludeIds={[]}
          isSelectable={(c) => !c.duplicate_of}
          onSelect={onSelect}
        />,
      );

      fireEvent.change(screen.getByPlaceholderText("Search issues..."), { target: { value: "Parent" } });
      await screen.findByText("Parent candidate B");
      fireEvent.click(screen.getByText("Parent candidate B"));

      await act(async () => {
        resolveB(issueB);
        await Promise.resolve();
      });
      await act(async () => {
        resolveA(issueA);
        await Promise.resolve();
      });

      // Only B was submitted; stale A resolution was dropped cleanly.
      expect(onSelect).toHaveBeenCalledTimes(1);
      expect(onSelect).toHaveBeenCalledWith(issueB);

      // 2. Candidate that became a duplicate upon full hydration is rejected before onSelect.
      onSelect.mockClear();
      fireEvent.change(screen.getByPlaceholderText("Search issues..."), { target: { value: "Became" } });
      await screen.findByText("Became duplicate on server");
      fireEvent.click(screen.getByText("Became duplicate on server"));
      await act(async () => {
        await Promise.resolve();
      });
      expect(onSelect).not.toHaveBeenCalled();
    } finally {
      resolveSpy.mockRestore();
    }
  });
});
