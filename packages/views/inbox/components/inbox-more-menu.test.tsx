import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { toast } from "sonner";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { issueKeys } from "@multica/core/issues/queries";
import { onIssueCreated, onIssueUpdated } from "@multica/core/issues/ws-updaters";
import { createQueryClient } from "@multica/core/query-client";
import type { Agent, Issue, IssueSubscriber } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (state: { user: { id: string } }) => unknown) => selector({ user: { id: "me" } }),
}));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

import { InboxMoreMenu, InboxSettledMoreMenu } from "./inbox-more-menu";

const ISSUE_ID = "issue-1";

function mockApi({
  assignee = { assignee_type: "member", assignee_id: "someone" } as Partial<Issue>,
  subscribed = true,
  children = [] as Partial<Issue>[],
  extra = {} as Record<string, unknown>,
} = {}) {
  const issue = { id: ISSUE_ID, workspace_id: "ws-1", ...assignee } as Issue;
  const subscribers: IssueSubscriber[] = subscribed
    ? [{ issue_id: ISSUE_ID, user_type: "member", user_id: "me", reason: "commenter", created_at: "" }]
    : [];
  const agents = [{ id: "agent-mine", owner_id: "me" }] as Agent[];
  setApiInstance({
    getIssue: vi.fn(async () => issue),
    listAgents: vi.fn(async () => agents),
    listIssueSubscribers: vi.fn(async () => subscribers),
    listChildIssues: vi.fn(async () => ({ issues: [...children] })),
    ...extra,
  } as unknown as ApiClient);
}

function testQueryClient() {
  const qc = createQueryClient();
  qc.setDefaultOptions({ queries: { ...qc.getDefaultOptions().queries, retryDelay: 0 } });
  return qc;
}

function setup(options: Parameters<typeof mockApi>[0] = {}) {
  mockApi(options);
  const onConfirm = vi.fn();
  const onToggleRead = vi.fn();
  const qc = testQueryClient();
  renderWithI18n(
    <QueryClientProvider client={qc}>
      <InboxMoreMenu issueId={ISSUE_ID} userId="me" read onToggleRead={onToggleRead} onUnsubscribe={onConfirm} />
    </QueryClientProvider>,
  );
  return { onConfirm, onToggleRead, qc };
}

const openMenu = () => fireEvent.click(screen.getByRole("button", { name: "More notification actions" }));

// Without sub-issues the item acts directly, once the child count is known;
// until then it asks for the scope.
async function directItem() {
  openMenu();
  return screen.findByRole("menuitem", { name: /^Unsubscribe & archive/ });
}

describe("InboxMoreMenu", () => {
  it("marks the notification unread", async () => {
    const { onToggleRead } = setup();
    openMenu();
    fireEvent.click(await screen.findByRole("menuitem", { name: /^Mark as unread/ }));
    expect(onToggleRead).toHaveBeenCalledTimes(1);
  });

  it("leaves just this issue on an issue that is someone else's, separated from read-state toggling", async () => {
    const { onConfirm } = setup();
    const unsubItem = await directItem();
    const unreadItem = screen.getByRole("menuitem", { name: /^Mark as unread/ });
    const separators = screen.getAllByRole("separator");
    expect(
      separators.some(
        (sep) =>
          Boolean(unreadItem.compareDocumentPosition(sep) & Node.DOCUMENT_POSITION_FOLLOWING) &&
          Boolean(sep.compareDocumentPosition(unsubItem) & Node.DOCUMENT_POSITION_FOLLOWING),
      ),
    ).toBe(true);
    fireEvent.click(unsubItem);
    expect(onConfirm).toHaveBeenCalledWith("issue");
  });

  it("does not refetch children or flash the scope group when opening the menu after initial load (MUL-11438)", async () => {
    const listChildIssues = vi.fn(async () => ({ issues: [] }));
    const { qc } = setup({ extra: { listChildIssues } });
    await waitFor(() => expect(listChildIssues).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(qc.isFetching()).toBe(0));

    openMenu();
    // Direct item is present synchronously on the first frame — no scope group flash.
    expect(screen.getByRole("menuitem", { name: /^Unsubscribe & archive/ })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "This issue only" })).toBeNull();
    expect(listChildIssues).toHaveBeenCalledTimes(1);
  });

  it("recovers the sub-issue count on menu reopen after a failed background refresh (MUL-11438)", async () => {
    const child = { id: "c1", workspace_id: "ws-1", parent_issue_id: ISSUE_ID, status: "todo" } as Issue;
    let phase: "initial" | "outage" | "recovered" = "initial";
    const listChildIssues = vi.fn(async () => {
      if (phase === "initial") return { issues: [] };
      if (phase === "outage") throw new Error("503 Service Unavailable");
      return { issues: [child] };
    });
    const { qc } = setup({ extra: { listChildIssues } });
    await waitFor(() => expect(listChildIssues).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(qc.isFetching()).toBe(0));

    // A background refresh (and its automatic retries) all fail with 503.
    phase = "outage";
    await act(async () => {
      await qc.invalidateQueries({ queryKey: issueKeys.children("ws-1", ISSUE_ID) });
    });
    await waitFor(() => expect(qc.getQueryState(issueKeys.children("ws-1", ISSUE_ID))?.status).toBe("error"));
    const callsAfterOutage = listChildIssues.mock.calls.length;

    // Once the service recovers, opening the menu triggers a retry and shows the updated sub-issue count.
    phase = "recovered";
    openMenu();
    expect(await screen.findByText("This issue and its 1 sub-issue")).toBeInTheDocument();
    expect(listChildIssues.mock.calls.length).toBeGreaterThan(callsAfterOutage);
  });

  it("runs on Shift+E", async () => {
    const { onConfirm } = setup();
    await directItem();
    fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
    fireEvent.keyDown(document.body, { key: "E", code: "KeyE", shiftKey: true });
    expect(onConfirm).toHaveBeenCalledWith("issue");
  });

  it("asks for the scope when the issue has sub-issues, and opens on it with Shift+E", async () => {
    const { onConfirm } = setup({ children: [{ id: "c1" }, { id: "c2" }] });
    await waitFor(() => {
      fireEvent.keyDown(document.body, { key: "E", code: "KeyE", shiftKey: true });
      expect(screen.getByRole("menu")).toBeInTheDocument();
    });
    fireEvent.click(await screen.findByText("This issue and its 2 sub-issues"));
    expect(onConfirm).toHaveBeenCalledWith("subtree");
  });

  it("asks for the scope as soon as another client adds the first sub-issue (#12686)", async () => {
    const children: Partial<Issue>[] = [];
    const { onConfirm, qc } = setup({ children });
    await directItem();
    fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
    // An agent adds the first sub-issue. The children refetch waits for the
    // coalesced window, but Shift+E must not leave just this issue meanwhile.
    await act(async () => {
      const child = { id: "c1", workspace_id: "ws-1", parent_issue_id: ISSUE_ID, status: "todo" } as Issue;
      children.push(child);
      onIssueCreated(qc, "ws-1", child);
      // Let the query notification reach the component, as it does long
      // before any keypress.
      await new Promise((r) => setTimeout(r, 10));
    });
    fireEvent.keyDown(document.body, { key: "E", code: "KeyE", shiftKey: true });
    expect(onConfirm).not.toHaveBeenCalled();
    fireEvent.click(await screen.findByText("This issue and its sub-issues"));
    expect(onConfirm).toHaveBeenCalledWith("subtree");
  });

  it("keeps asking for the scope when the new sub-issue is edited before the refresh (#12686)", async () => {
    const children: Partial<Issue>[] = [];
    const { onConfirm, qc } = setup({ children });
    await directItem();
    fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
    await act(async () => {
      const child = { id: "c1", workspace_id: "ws-1", parent_issue_id: ISSUE_ID, status: "todo" } as Issue;
      children.push(child);
      qc.setQueryData(issueKeys.detail("ws-1", child.id), child);
      onIssueCreated(qc, "ws-1", child);
      // The agent renames it at once. The update rewrites the parent's
      // children list, which must not settle it as empty.
      onIssueUpdated(qc, "ws-1", { id: child.id, title: "renamed", revision: 2 });
      await new Promise((r) => setTimeout(r, 10));
    });
    fireEvent.keyDown(document.body, { key: "E", code: "KeyE", shiftKey: true });
    expect(onConfirm).not.toHaveBeenCalled();
    fireEvent.click(await screen.findByText("This issue and its sub-issues"));
    expect(onConfirm).toHaveBeenCalledWith("subtree");
  });

  it("stops quoting the sub-issue count while another client's sub-issue waits for the refresh (#12686)", async () => {
    const children: Partial<Issue>[] = [{ id: "c1" }];
    const { qc } = setup({ children });
    await waitFor(() => {
      fireEvent.keyDown(document.body, { key: "E", code: "KeyE", shiftKey: true });
      expect(screen.getByRole("menu")).toBeInTheDocument();
    });
    await screen.findByText("This issue and its 1 sub-issue");
    // An agent adds a second sub-issue while the menu is open. The children
    // refetch waits for the coalesced window; until it lands the menu must not
    // claim the sub-tree is one issue.
    act(() => {
      const child = { id: "c2", workspace_id: "ws-1", parent_issue_id: ISSUE_ID, status: "todo" } as Issue;
      children.push(child);
      onIssueCreated(qc, "ws-1", child);
      // An edit to the listed sub-issue patches the list in place; the count
      // is still short until the refresh lands.
      qc.setQueryData(issueKeys.detail("ws-1", "c1"), { id: "c1", parent_issue_id: ISSUE_ID } as Issue);
      onIssueUpdated(qc, "ws-1", { id: "c1", title: "renamed", revision: 2 });
    });
    await screen.findByText("This issue and its sub-issues");
    expect(screen.queryByText("This issue and its 1 sub-issue")).toBeNull();
    await screen.findByText("This issue and its 2 sub-issues", undefined, { timeout: 3000 });
  });

  it.each([
    ["assigned to the viewer", { assignee_type: "member", assignee_id: "me" }],
    ["assigned to the viewer's agent", { assignee_type: "agent", assignee_id: "agent-mine" }],
  ] as const)("does not offer unsubscribing on an issue %s", async (_, assignee) => {
    setup({ assignee });
    await new Promise((r) => setTimeout(r, 10));
    openMenu();
    await screen.findByRole("menuitem", { name: /^Mark as unread/ });
    expect(screen.queryByRole("menuitem", { name: /Unsubscribe/ })).toBeNull();
  });

  it("does not offer unsubscribing when the viewer is not subscribed", async () => {
    setup({ subscribed: false });
    await new Promise((r) => setTimeout(r, 10));
    openMenu();
    await screen.findByRole("menuitem", { name: /^Mark as unread/ });
    expect(screen.queryByRole("menuitem", { name: /Unsubscribe/ })).toBeNull();
  });
});

describe("InboxSettledMoreMenu", () => {
  beforeEach(() => vi.clearAllMocks());

  /** A request the test settles by hand, after the menu is gone. */
  function pending() {
    let settle!: { resolve: () => void; reject: (err: Error) => void };
    const call = vi.fn(() => new Promise<void>((resolve, reject) => (settle = { resolve, reject })));
    return { call, resolve: () => act(async () => settle.resolve()), reject: (e: Error) => act(async () => settle.reject(e)) };
  }

  function render(extra: Record<string, unknown>, children: Partial<Issue>[] = []) {
    mockApi({ children, extra });
    return renderWithI18n(
      <QueryClientProvider client={testQueryClient()}>
        <InboxSettledMoreMenu issueId={ISSUE_ID} />
      </QueryClientProvider>,
    );
  }

  async function pick(name: string, call: ReturnType<typeof vi.fn>) {
    fireEvent.click(await screen.findByRole("button", { name: "More notification actions" }));
    fireEvent.click(await screen.findByRole("menuitem", { name }));
    await waitFor(() => expect(call).toHaveBeenCalledWith(ISSUE_ID, "me", "member"));
  }

  it("confirms the unsubscribe after moving on to the next notification", async () => {
    const req = pending();
    const { unmount } = render({ unsubscribeFromIssue: req.call });
    await pick("Unsubscribe from this issue", req.call);
    unmount();
    await req.resolve();
    expect(toast.success).toHaveBeenCalledWith("Unsubscribed");
  });

  it("still reports a failed unsubscribe after moving on", async () => {
    const req = pending();
    const { unmount } = render({ unsubscribeFromIssue: req.call });
    await pick("Unsubscribe from this issue", req.call);
    unmount();
    await req.reject(new Error("nope"));
    expect(toast.error).toHaveBeenCalledOnce();
    expect(toast.success).not.toHaveBeenCalled();
  });

  it("reports the sub-issue unsubscribe either way after moving on", async () => {
    const ok = pending();
    const first = render({ unsubscribeFromIssueSubtree: ok.call }, [{ id: "c1" }]);
    await pick("Unsubscribe from this issue and its sub-issues", ok.call);
    first.unmount();
    await ok.resolve();
    expect(toast.success).toHaveBeenCalledWith("Unsubscribed with sub-issues");

    const fail = pending();
    const second = render({ unsubscribeFromIssueSubtree: fail.call }, [{ id: "c1" }]);
    await pick("Unsubscribe from this issue and its sub-issues", fail.call);
    second.unmount();
    await fail.reject(new Error("nope"));
    expect(toast.error).toHaveBeenCalledOnce();
  });
});
