import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { chatKeys } from "@multica/core/chat/queries";
import type { TaskMessagePayload } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { CommitChanges, TaskCommitChanges } from "./commit-changes";

vi.mock("@multica/core/api", () => ({ api: { listTaskMessages: vi.fn() } }));
const message: TaskMessagePayload = {
  task_id: "33333333-3333-4333-8333-333333333333",
  issue_id: "issue",
  seq: 1,
  type: "tool_use",
  tool: "multica_commit_diff",
  created_at: "2026-11-11T00:00:00Z",
  input: {
    repository: "demo",
    repository_id: "repo-1",
    base: "a".repeat(40),
    head: "b".repeat(40),
    changes: [
      {
        path: "src/main.ts",
        kind: "modify",
        diff: "@@ -1 +1 @@\n-old value\n+new value",
      },
      { path: "image.png", kind: "add", binary: true },
    ],
  },
};
describe("CommitChanges", () => {
  it("opens a read-only commit range and switches between text and binary files", async () => {
    renderWithI18n(<CommitChanges messages={[message]} />);
    fireEvent.click(screen.getByRole("button", { name: "Run changes · 2 files" }));
    expect(await screen.findByRole("dialog", { name: "Run changes" })).toBeInTheDocument();
    expect(screen.getByText("demo")).toBeInTheDocument();
    expect(screen.getByText("Commits")).toBeInTheDocument();
    expect(screen.getByText("aaaaaaaa → bbbbbbbb")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Commits" })).not.toBeInTheDocument();
    expect(screen.getByRole("dialog")).toHaveTextContent("new value");
    fireEvent.click(screen.getByRole("button", { name: "image.png" }));
    expect(
      screen.getByText("No textual diff is available."),
    ).toBeInTheDocument();
  });
  it("shows file changes when the run ends on the same commit", async () => {
    renderWithI18n(
      <CommitChanges messages={[{
        ...message,
        input: { ...message.input, worktree: true, head: "a".repeat(40) },
      }]} />,
    );
    fireEvent.click(screen.getByRole("button", { name: "Run changes · 2 files" }));
    expect(await screen.findByText("Working tree, start to end")).toBeInTheDocument();
    expect(screen.getByRole("dialog")).toHaveTextContent("new value");
  });
  it("shows the incomplete status in place of a truncated file count", () => {
    renderWithI18n(
      <CommitChanges messages={[{ ...message, input: { ...message.input, truncated: true } }]} />,
      { locale: "zh-Hans" },
    );
    expect(screen.getByRole("button", { name: "本轮文件变化 · 记录不完整" })).toBeInTheDocument();
  });
  it("shows omitted repositories before the file viewer even when recorded repositories have no changes", async () => {
    renderWithI18n(
      <CommitChanges messages={[{
        ...message,
        input: { ...message.input, changes: [], repositories_omitted: true },
      }]} />,
      { locale: "zh-Hans" },
    );
    fireEvent.click(screen.getByRole("button", { name: "本轮文件变化 · 记录不完整" }));
    expect(await screen.findByText("每轮最多采集前 8 个仓库，其他仓库的变化可能未显示。")).toBeInTheDocument();
  });
  it("shows the incomplete status when a file's diff could not be read", async () => {
    renderWithI18n(<CommitChanges messages={[{
      ...message,
      input: {
        ...message.input,
        changes: [{ path: "src/main.ts", kind: "modify", unavailable: true }],
      },
    }]} />);
    fireEvent.click(screen.getByRole("button", { name: "Run changes · Incomplete record" }));
    expect(await screen.findByRole("button", { name: "src/main.ts" })).toBeInTheDocument();
    expect(screen.getByText("This file’s diff could not be recorded in full. Review it in the repository.")).toBeInTheDocument();
  });
  it("opens commits before an empty working tree and keeps all comparisons selectable", async () => {
    const worktree = {
      ...message,
      seq: 2,
      input: { ...message.input, kind: "worktree", changes: [] },
    };
    const draft = {
      ...message,
      seq: 3,
      input: { ...message.input, kind: "draft", changes: [{ path: "draft.txt", kind: "add" }] },
    };
    renderWithI18n(<CommitChanges messages={[message, worktree, draft]} />);
    expect(screen.getByText("src/main.ts, image.png")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Run changes · 3 files" }));
    expect(await screen.findByRole("button", { name: "Commits", pressed: true })).toBeInTheDocument();
    expect(screen.getByRole("dialog")).toHaveTextContent("new value");
    fireEvent.click(screen.getByRole("button", { name: "Working tree, start to end" }));
    expect(screen.getByText("No net working tree changes.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Working tree changes could not be recorded." })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Saved draft" }));
    expect(screen.getByRole("button", { name: "draft.txt" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "src/main.ts" })).not.toBeInTheDocument();
  });
  it("shows a capture failure even without any recorded changes", async () => {
    renderWithI18n(
      <CommitChanges messages={[{
        ...message,
        input: { ...message.input, kind: "worktree", unavailable: true, base: undefined, changes: [] },
      }]} />,
    );
    fireEvent.click(screen.getByRole("button", { name: "Run changes · Incomplete record" }));
    expect(await screen.findByText("Working tree changes could not be recorded.")).toBeInTheDocument();
    expect(screen.queryByText("No net working tree changes.")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Working tree changes could not be recorded." })).not.toBeInTheDocument();
  });
  it("opens a readable comparison when the working tree exhausted the patch budget", async () => {
    renderWithI18n(<CommitChanges messages={[message, {
      ...message,
      seq: 2,
      input: {
        ...message.input,
        kind: "worktree",
        truncated: true,
        changes: [{ path: "src/main.ts", kind: "modify", truncated: true }],
      },
    }]} />);
    fireEvent.click(screen.getByRole("button", { name: "Run changes · Incomplete record" }));
    expect(await screen.findByRole("button", { name: "Commits", pressed: true })).toBeInTheDocument();
    expect(screen.getByRole("dialog")).toHaveTextContent("new value");
    fireEvent.click(screen.getByRole("button", { name: "Working tree, start to end" }));
    expect(screen.getByText("This file’s diff could not be recorded in full. Review it in the repository.")).toBeInTheDocument();
  });
  it("shows long patches without a second expansion inside the changes dialog", async () => {
    renderWithI18n(<CommitChanges messages={[{
      ...message,
      input: {
        ...message.input,
        changes: [{ path: "notes.txt", kind: "add", diff: "@@ -0,0 +1,30 @@\n" + Array.from({ length: 30 }, (_, i) => `+line ${i}`).join("\n") }],
      },
    }]} />);
    fireEvent.click(screen.getByRole("button", { name: "Run changes · 1 file" }));
    await screen.findByRole("dialog");
    expect(screen.queryByRole("button", { name: /show all/i })).not.toBeInTheDocument();
    expect(screen.getByText("line 29").closest("pre")).not.toHaveClass("max-h-52", "overflow-hidden");
  });
  it("selects a recorded patch before an omitted file while keeping the omitted file selectable", async () => {
    renderWithI18n(<CommitChanges messages={[{
      ...message,
      input: {
        ...message.input,
        truncated: true,
        changes: [{ path: "large.txt", kind: "modify", truncated: true }, { path: "src/main.ts", kind: "modify", diff: "@@ -1 +1 @@\n-old value\n+new value" }],
      },
    }]} />);
    fireEvent.click(screen.getByRole("button", { name: "Run changes · Incomplete record" }));
    expect(await screen.findByRole("button", { name: "src/main.ts" })).toHaveAttribute("aria-current", "true");
    expect(screen.getByRole("dialog")).toHaveTextContent("new value");
    fireEvent.click(screen.getByRole("button", { name: "large.txt" }));
    expect(screen.getByText("This file’s diff could not be recorded in full. Review it in the repository.")).toBeInTheDocument();
  });
  it("keeps cached changes reviewable when a refresh fails and allows retrying", async () => {
    vi.mocked(api.listTaskMessages).mockReset().mockRejectedValue(new Error("offline"));
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    client.setQueryData(chatKeys.taskMessages(message.task_id), [message]);
    renderWithI18n(
      <QueryClientProvider client={client}>
        <TaskCommitChanges task={{ id: message.task_id, completed_at: null }} />
      </QueryClientProvider>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Run changes · 2 files" }));
    expect(await screen.findByRole("button", { name: "Retry loading changes" })).toBeInTheDocument();
    expect(screen.getByRole("dialog")).toHaveTextContent("new value");
    vi.mocked(api.listTaskMessages).mockResolvedValue([message]);
    fireEvent.click(screen.getByRole("button", { name: "Retry loading changes" }));
    await waitFor(() => expect(screen.queryByRole("button", { name: "Retry loading changes" })).not.toBeInTheDocument());
    expect(screen.getByRole("dialog")).toHaveTextContent("new value");
    client.clear();
  });
  it("shows partial capture failure on the default comparison for the affected repository", async () => {
    const unavailableWorktree = {
      ...message,
      seq: 2,
      input: { ...message.input, kind: "worktree", unavailable: true, changes: [] },
    };
    const otherRepository = {
      ...message,
      seq: 3,
      input: { ...message.input, repository: "other", repository_id: "repo-2" },
    };
    renderWithI18n(<CommitChanges messages={[message, unavailableWorktree, otherRepository]} />);
    fireEvent.click(screen.getByRole("button", { name: "Run changes · 2 repositories · Incomplete record" }));
    expect(await screen.findByRole("button", { name: "Commits", pressed: true })).toBeInTheDocument();
    const failure = "Working tree changes could not be recorded.";
    fireEvent.click(screen.getByRole("button", { name: failure }));
    expect(screen.getByRole("button", { name: "Working tree, start to end", pressed: true })).toHaveFocus();
    expect(screen.getByRole("status")).toHaveTextContent(failure);
    expect(screen.queryByRole("button", { name: failure })).not.toBeInTheDocument();
    fireEvent.click(within(screen.getByRole("group", { name: "other" })).getByRole("button", { name: "src/main.ts" }));
    expect(screen.queryByText(failure)).not.toBeInTheDocument();
  });
  it("does not turn ordinary tool events into commit comparisons", () => {
    const { container } = renderWithI18n(
      <CommitChanges messages={[{ ...message, tool: "patch_apply" }]} />,
    );
    expect(container).toBeEmptyDOMElement();
  });
  it("does not request an uncached transcript to decide whether to show the button", () => {
    vi.mocked(api.listTaskMessages).mockClear();
    const client = new QueryClient();
    renderWithI18n(
      <QueryClientProvider client={client}>
        <TaskCommitChanges task={{ id: message.task_id, completed_at: null }} />
      </QueryClientProvider>,
    );
    expect(screen.queryByRole("button", { name: /Run changes/ })).not.toBeInTheDocument();
    expect(api.listTaskMessages).not.toHaveBeenCalled();
  });
  it("hides clean comparisons in both the transcript and chat", () => {
    const clean = [{ ...message, input: { ...message.input, changes: [] } }];
    const client = new QueryClient();
    client.setQueryData(chatKeys.taskMessages(message.task_id), clean);
    renderWithI18n(
      <QueryClientProvider client={client}>
        <TaskCommitChanges task={{ id: message.task_id, completed_at: null }} />
        <CommitChanges messages={clean} />
      </QueryClientProvider>,
    );
    expect(screen.queryAllByRole("button", { name: /Run changes/ })).toHaveLength(0);
  });
});

it.each([
  ["mount", "未能完成所有仓库的检查。"],
  ["repository", "仓库不可用"],
])("explains the missing %s in a scoped run", async (reason, explanation) => {
  renderWithI18n(<CommitChanges messages={[{
    ...message, input: { repository: "api", repository_id: "api", kind: "worktree",
      changes: [], unavailable: true, scope_error: reason },
  }]} />, { locale: "zh-Hans" });
  fireEvent.click(screen.getByRole("button", { name: "本轮文件变化 · 记录不完整" }));
  expect(await screen.findByText(explanation)).toBeInTheDocument();
});

it("warns when the working tree comparison spans branches", async () => {
  renderWithI18n(<CommitChanges messages={[{
    ...message, input: { ...message.input, kind: "worktree", branch_changed: true },
  }]} />);
  fireEvent.click(screen.getByRole("button", { name: "Run changes · 2 files" }));
  expect(await screen.findByText(/Git branch changed or detached HEAD moved/)).toBeInTheDocument();
});

it("groups duplicate paths by repository and keeps clones separate from readable files", async () => {
  const clone = {
    ...message, seq: 3, input: { repository: "lib", repository_id: "3", kind: "worktree",
      unavailable: true, scope_error: "new", changes: [] },
  };
  const web = {
    ...message, seq: 2, input: { ...message.input, repository: "web", repository_id: "2",
      changes: [{ path: "src/main.ts", kind: "modify", diff: "@@ -1 +1 @@\n-a\n+web patch" }] },
  };
  renderWithI18n(<CommitChanges messages={[clone, message, web]} />);
  expect(screen.queryByText(/demo\/src/)).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Run changes · 3 repositories · 3 files · New repository" }));
  const dialog = await screen.findByRole("dialog");
  const group = screen.getByRole("group", { name: "web" });
  expect(dialog).toHaveTextContent("new value");
  fireEvent.click(within(group).getByRole("button", { name: "src/main.ts" }));
  expect(dialog).toHaveTextContent("web patch");
  fireEvent.click(screen.getByRole("button", { name: "web" }));
  expect(within(group).queryByText("src/main.ts")).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "lib" }));
  expect(dialog).toHaveTextContent("No baseline was available");
  expect(dialog).not.toHaveTextContent("web patch");
});

it("shows the repository limit without a fake mount failure or empty-state message", async () => {
  renderWithI18n(<CommitChanges messages={[{
    ...message, input: { repository: "product", repository_id: "mount", kind: "worktree",
      changes: [], unavailable: true, repositories_omitted: true, scope_error: "limit" },
  }]} />);
  fireEvent.click(screen.getByRole("button", { name: "Run changes · Incomplete record" }));
  const dialog = await screen.findByRole("dialog");
  expect(dialog).toHaveTextContent("Only the first 8 repositories are recorded");
  expect(dialog).not.toHaveTextContent("Some repositories could not be checked");
  expect(dialog).not.toHaveTextContent("No file-change record");
  expect(within(dialog).queryByRole("navigation")).not.toBeInTheDocument();
});
