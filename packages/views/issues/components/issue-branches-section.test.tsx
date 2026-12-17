// @vitest-environment jsdom

import { describe, it, expect, vi, beforeEach } from "vitest";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { renderWithI18n } from "../../test/i18n";
import en from "../../locales/en/issues.json";
import projectStrings from "../../locales/en/projects.json";

const state = vi.hoisted(() => ({
  tasks: [] as unknown[],
  branches: { ok: true, branches: [] as unknown[] } as unknown,
  mergedBranches: {} as Record<string, unknown>,
  inspectable: true,
  mergeBranch: vi.fn(),
  copyText: vi.fn(),
  toastWarning: vi.fn(),
  toastSuccess: vi.fn(),
  toastInfo: vi.fn(),
  createComment: vi.fn(),
}));

vi.mock("@tanstack/react-query", () => ({
  useQuery: (options: { queryKey?: unknown[]; select?: (data: unknown) => unknown }) => {
    const key = options?.queryKey?.[0];
    const data =
      key === "issue-tasks"
        ? state.tasks
        : key === "local-branches"
          ? state.branches
          : key === "github"
            ? state.mergedBranches
            : undefined;
    // Apply `select` like the real hook, or a row would receive the raw answer
    // its caller expects to have shaped.
    return { data: options?.select ? options.select(data) : data };
  },
  queryOptions: (options: unknown) => options,
  useQueryClient: () => ({ invalidateQueries: vi.fn() }),
}));

vi.mock("@multica/core/issues/queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/issues/queries")>()),
  issueTasksOptions: () => ({ queryKey: ["issue-tasks"], queryFn: vi.fn() }),
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "workspace-1" }));
vi.mock("@multica/core/issues/mutations", () => ({
  useCreateComment: () => ({ mutate: state.createComment }),
}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: (type: string, id: string) => (type === "agent" && id === "agent-1" ? "Dr. Designer" : "Someone") }),
}));
vi.mock("../../platform/local-branches", () => ({
  canInspectLocalBranches: () => state.inspectable,
  listLocalBranches: vi.fn(),
  mergeLocalBranch: state.mergeBranch,
}));
vi.mock("sonner", () => ({
  toast: {
    success: state.toastSuccess,
    error: vi.fn(),
    warning: state.toastWarning,
    info: state.toastInfo,
  },
}));
vi.mock("@multica/ui/lib/clipboard", () => ({ copyText: state.copyText }));

import { IssueBranchesSection, deliveredBranches } from "./issue-branches-section";

const detail = en.detail;

function task(overrides: Record<string, unknown>) {
  return {
    id: "task-1",
    issue_id: "issue-1",
    branch_name: "",
    work_dir: "",
    durable_work_dir: "",
    created_at: "2026-08-01T10:00:00Z",
    status: "completed",
    ...overrides,
  };
}

beforeEach(() => {
  state.tasks = [];
  state.branches = { ok: true, branches: [] };
  state.mergedBranches = {};
  state.inspectable = true;
  state.mergeBranch.mockReset().mockResolvedValue({ ok: true, reason: "merged" });
  state.copyText.mockReset().mockResolvedValue(true);
  state.toastWarning.mockReset();
  state.toastSuccess.mockReset();
  state.toastInfo.mockReset();
  state.createComment.mockReset();
});

describe("deliveredBranches", () => {
  // A branch delivered twice is one row, dated by the run that landed last, or
  // the section would list the same pending merge again after every run.
  it("keeps one row per branch, newest delivery first", () => {
    const rows = deliveredBranches([
      task({ branch_name: "agent/eng-1/a", durable_work_dir: "/work/site", created_at: "2026-08-01T10:00:00Z" }),
      task({ branch_name: "agent/eng-1/a", durable_work_dir: "/work/site", created_at: "2026-08-02T10:00:00Z" }),
      task({ branch_name: "agent/eng-1/b", durable_work_dir: "/work/site", created_at: "2026-08-03T10:00:00Z" }),
    ] as never);
    expect(rows.map((row) => row.branch)).toEqual(["agent/eng-1/b", "agent/eng-1/a"]);
    expect(rows[1]?.deliveredAt).toBe("2026-08-02T10:00:00Z");
  });

  // In-place runs edit the folder directly and have no branch of their own.
  it("ignores runs that delivered no branch or no folder", () => {
    expect(
      deliveredBranches([
        task({ branch_name: "agent/eng-1/a", work_dir: "/tmp/worktree" }),
        task({ branch_name: "  ", durable_work_dir: "/work/site" }),
        task({ branch_name: "agent/eng-2/c", durable_work_dir: "" }),
      ] as never).map((row) => row.branch),
    ).toEqual(["agent/eng-1/a"]);
  });
});

describe("IssueBranchesSection", () => {
  // Names come with the runs, so every client shows the row; on this computer the
  // state comes from the folder itself.
  it("shows the delivered branch with its state on the computer holding it", () => {
    state.tasks = [task({ branch_name: "agent/eng-1/fix-pricing", durable_work_dir: "/work/site" })];
    state.branches = {
      ok: true,
      branches: [{ branch: "agent/eng-1/fix-pricing", state: "pending" }],
    };
    renderWithI18n(<IssueBranchesSection issueId="issue-1" />);

    expect(screen.getByText(detail.section_branches)).toBeInTheDocument();
    expect(screen.getByText("agent/eng-1/fix-pricing")).toBeInTheDocument();
    expect(screen.getByText(projectStrings.resources.branches_state_pending)).toBeInTheDocument();
  });

  it("merges through the folder the run delivered into", async () => {
    state.tasks = [task({ branch_name: "agent/eng-1/fix-pricing", durable_work_dir: "/work/site" })];
    state.branches = {
      ok: true,
      branches: [{ branch: "agent/eng-1/fix-pricing", state: "pending" }],
    };
    renderWithI18n(<IssueBranchesSection issueId="issue-1" />);

    fireEvent.click(screen.getByRole("button", { name: projectStrings.resources.branches_merge }));

    await waitFor(() =>
      expect(state.mergeBranch).toHaveBeenCalledWith("/work/site", "agent/eng-1/fix-pricing"),
    );
  });

  // The web app has no filesystem: the branch and its merge command still help,
  // a state nobody can check would be a guess.
  it("offers the merge command without a state when nothing local can be asked", () => {
    state.inspectable = false;
    state.tasks = [task({ branch_name: "agent/eng-1/fix-pricing", durable_work_dir: "/work/site" })];
    renderWithI18n(<IssueBranchesSection issueId="issue-1" />);

    expect(screen.getByText("agent/eng-1/fix-pricing")).toBeInTheDocument();
    expect(screen.queryByText(projectStrings.resources.branches_state_pending)).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: projectStrings.resources.branches_merge }),
    ).not.toBeInTheDocument();

    fireEvent.click(
      screen.getByRole("button", {
        name: projectStrings.resources.branches_copy_merge.replace(
          "{{branch}}",
          "agent/eng-1/fix-pricing",
        ),
      }),
    );
    return waitFor(() =>
      expect(state.copyText).toHaveBeenCalledWith("git merge agent/eng-1/fix-pricing"),
    );
  });

  // What merging would bring in is the question this row exists to answer, so the
  // list is one click away instead of the row being a bare name.
  it("summarizes the changed files and lists them on demand", () => {
    state.tasks = [task({ branch_name: "agent/eng-1/fix-pricing", durable_work_dir: "/work/site" })];
    state.branches = {
      ok: true,
      branches: [
        {
          branch: "agent/eng-1/fix-pricing",
          state: "pending",
          files: [
            { path: "src/pricing.ts", status: "added" },
            { path: "README.md", status: "modified" },
          ],
          files_total: 2,
          additions: 7,
          deletions: 1,
        },
      ],
    };
    renderWithI18n(<IssueBranchesSection issueId="issue-1" />);

    expect(
      screen.getByText(
        projectStrings.resources.branches_files_summary
          .replace("{{count}}", "2")
          .replace("{{added}}", "7")
          .replace("{{removed}}", "1"),
      ),
    ).toBeInTheDocument();
    expect(screen.queryByText("src/pricing.ts")).not.toBeInTheDocument();

    fireEvent.click(
      screen.getByRole("button", {
        name: projectStrings.resources.branches_files_toggle.replace("{{count}}", "2"),
      }),
    );

    expect(screen.getByText("src/pricing.ts")).toBeInTheDocument();
    expect(screen.getByText("README.md")).toBeInTheDocument();
  });

  // Uncommitted edits are no reason to refuse a merge: git carries them across.
  // When it cannot replay them, the branch is still in — the row says so instead
  // of pretending the merge failed, and keeps the file list in the toast because
  // the row leaves the list once the branch counts as merged.
  it("warns when the merged branch could not keep the uncommitted edits", async () => {
    state.tasks = [task({ branch_name: "agent/eng-1/fix-pricing", durable_work_dir: "/work/site" })];
    state.branches = {
      ok: true,
      branches: [{ branch: "agent/eng-1/fix-pricing", state: "pending" }],
    };
    state.mergeBranch.mockResolvedValueOnce({
      ok: true,
      reason: "merged_stash_conflict",
      message: "src/pricing.ts",
    });
    renderWithI18n(<IssueBranchesSection issueId="issue-1" />);

    fireEvent.click(screen.getByRole("button", { name: projectStrings.resources.branches_merge }));

    await waitFor(() =>
      expect(state.toastWarning).toHaveBeenCalledWith(
        projectStrings.resources.branches_merged_edits_conflict,
        { description: "src/pricing.ts" },
      ),
    );
  });

  // The run's own leftovers are often the only thing in the way; clearing the
  // byte-identical copies unblocks the merge, and the row says it happened.
  it("reports clearing untracked copies of the branch's own files", async () => {
    state.tasks = [task({ branch_name: "agent/eng-1/fix-pricing", durable_work_dir: "/work/site" })];
    state.branches = {
      ok: true,
      branches: [{ branch: "agent/eng-1/fix-pricing", state: "pending" }],
    };
    state.mergeBranch.mockResolvedValueOnce({
      ok: true,
      reason: "merged_cleaned_untracked",
      message: "assets/icon.txt",
    });
    renderWithI18n(<IssueBranchesSection issueId="issue-1" />);

    fireEvent.click(screen.getByRole("button", { name: projectStrings.resources.branches_merge }));

    await waitFor(() =>
      expect(state.toastInfo).toHaveBeenCalledWith(
        projectStrings.resources.branches_merged_cleaned,
        { description: "assets/icon.txt" },
      ),
    );
  });

  it("names the untracked files standing in the way", async () => {
    state.tasks = [task({ branch_name: "agent/eng-1/fix-pricing", durable_work_dir: "/work/site" })];
    state.branches = {
      ok: true,
      branches: [{ branch: "agent/eng-1/fix-pricing", state: "pending" }],
    };
    state.mergeBranch.mockResolvedValueOnce({
      ok: false,
      reason: "untracked_conflict",
      message: "pricing.ts",
    });
    renderWithI18n(<IssueBranchesSection issueId="issue-1" />);

    fireEvent.click(screen.getByRole("button", { name: projectStrings.resources.branches_merge }));

    expect(
      await screen.findByText(
        projectStrings.resources.branches_merge_failed_untracked.replace("{{files}}", "pricing.ts"),
      ),
    ).toBeInTheDocument();
  });

  // A folder can hold dozens of files in the way. The row names three and counts
  // the rest, so the refusal stays a sentence instead of a wall of paths.
  it("counts the untracked files it does not name", async () => {
    state.tasks = [task({ branch_name: "agent/eng-1/fix-pricing", durable_work_dir: "/work/site" })];
    state.branches = {
      ok: true,
      branches: [{ branch: "agent/eng-1/fix-pricing", state: "pending" }],
    };
    state.mergeBranch.mockResolvedValueOnce({
      ok: false,
      reason: "untracked_conflict",
      message: "a.ts, b.ts, c.ts, ... (+2)",
      paths: ["a.ts", "b.ts", "c.ts", "d.ts", "e.ts"],
    });
    renderWithI18n(<IssueBranchesSection issueId="issue-1" />);

    fireEvent.click(screen.getByRole("button", { name: projectStrings.resources.branches_merge }));

    expect(
      await screen.findByText(
        projectStrings.resources.branches_merge_failed_untracked.replace(
          "{{files}}",
          "a.ts, b.ts, c.ts",
        ),
      ),
    ).toBeInTheDocument();
    expect(
      screen.getByText(
        projectStrings.resources.branches_merge_failed_untracked_more.replace("{{count}}", "2"),
      ),
    ).toBeInTheDocument();
  });

  // A merge this computer cannot finish is ordinary work for whoever is assigned.
  // The offer only exists after a refusal: before that there is nothing to hand
  // over, and the mention would be noise in the issue's history.
  it("offers the assigned agent after a merge git could not finish", async () => {
    state.tasks = [task({ branch_name: "agent/eng-1/fix-pricing", durable_work_dir: "/work/site" })];
    state.branches = {
      ok: true,
      branches: [{ branch: "agent/eng-1/fix-pricing", state: "pending" }],
    };
    state.mergeBranch.mockResolvedValueOnce({
      ok: false,
      reason: "untracked_conflict",
      message: "pricing.ts",
    });
    renderWithI18n(
      <IssueBranchesSection issueId="issue-1" assigneeType="agent" assigneeId="agent-1" />,
    );

    const askName = projectStrings.resources.branches_ask_agent.replace("{{name}}", "Dr. Designer");
    expect(screen.queryByRole("button", { name: askName })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: projectStrings.resources.branches_merge }));

    const ask = await screen.findByRole("button", { name: askName });
    fireEvent.click(ask);

    await waitFor(() => expect(state.createComment).toHaveBeenCalled());
    const content = String((state.createComment.mock.calls[0]?.[0] as { content: string }).content);
    // The mention is what actually starts the run; the instruction is what it runs.
    expect(content).toContain("mention://agent/agent-1");
    expect(content).toContain("agent/eng-1/fix-pricing");
    expect(content).toContain(
      detail.branches_agent_instruction.replace("{{branch}}", "agent/eng-1/fix-pricing"),
    );
  });

  // A human assignee (or nobody) has no agent to run the merge.
  it("offers no agent when the issue is not assigned to one", async () => {
    state.tasks = [task({ branch_name: "agent/eng-1/fix-pricing", durable_work_dir: "/work/site" })];
    state.branches = {
      ok: true,
      branches: [{ branch: "agent/eng-1/fix-pricing", state: "pending" }],
    };
    state.mergeBranch.mockResolvedValueOnce({ ok: false, reason: "conflict" });
    renderWithI18n(
      <IssueBranchesSection issueId="issue-1" assigneeType="member" assigneeId="user-1" />,
    );

    fireEvent.click(screen.getByRole("button", { name: projectStrings.resources.branches_merge }));

    expect(
      await screen.findByText(projectStrings.resources.branches_merge_failed_conflict),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", {
        name: projectStrings.resources.branches_ask_agent.replace("{{name}}", "Someone"),
      }),
    ).not.toBeInTheDocument();
  });

  it("stays out of the sidebar when no run delivered a branch", () => {
    state.tasks = [task({ work_dir: "/work/site" })];
    renderWithI18n(<IssueBranchesSection issueId="issue-1" />);
    expect(screen.queryByText(detail.section_branches)).not.toBeInTheDocument();
  });
});
