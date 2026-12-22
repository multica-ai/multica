import { useState } from "react";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { toast } from "sonner";
import { api } from "@multica/core/api";
import { inboxKeys } from "@multica/core/inbox/queries";
import { useInboxSelectionStore } from "@multica/core/inbox/selection-store";
import type { InboxItem, SnoozedInboxIssue } from "@multica/core/types";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";
import { beginInboxUndoAction, dismissInboxUndo, toastInboxUndo } from "./inbox-undo-toast";
import { useInboxSnooze, useIssueSnooze } from "./use-inbox-snooze";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/api", () => ({
  api: {
    snoozeInbox: vi.fn(),
    unsnoozeInbox: vi.fn(),
    snoozeInboxIssue: vi.fn(),
    unsnoozeInboxIssue: vi.fn(),
  },
}));
vi.mock("sonner", () => ({
  toast: {
    success: vi.fn(() => "toast-id"),
    error: vi.fn(),
    dismiss: vi.fn(),
  },
}));

const earlier = new Date("2026-11-20T09:00:00Z");
const later = new Date("2026-11-21T09:00:00Z");

function queryClient(snoozed: SnoozedInboxIssue[] = []) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity }, mutations: { retry: false } },
  });
  qc.setQueryData(inboxKeys.snoozed("ws"), snoozed);
  return qc;
}

const snoozedEntry: SnoozedInboxIssue = {
  issue_id: "i1",
  item_id: "n1",
  snoozed_until: earlier.toISOString(),
  snoozed_at: "2026-11-16T00:00:00Z",
  updates: 2,
};

function makeNav(): NavigationAdapter & { push: ReturnType<typeof vi.fn<(path: string) => void>> } {
  return {
    push: vi.fn<(path: string) => void>(),
    replace: vi.fn<(path: string) => void>(),
    back: vi.fn<() => void>(),
    pathname: "/acme/inbox",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (path: string) => path,
  };
}

function renderSnooze(
  ui: React.ReactElement,
  { qc = queryClient(), nav = makeNav() }: { qc?: QueryClient; nav?: ReturnType<typeof makeNav> } = {},
) {
  return {
    ...renderWithI18n(
      <QueryClientProvider client={qc}>
        <NavigationProvider value={nav}>{ui}</NavigationProvider>
      </QueryClientProvider>,
    ),
    qc,
    nav,
  };
}

function Snoozer({
  read,
  returnHref,
  onSnoozed,
}: {
  read?: boolean;
  returnHref?: string;
  onSnoozed?: () => void;
}) {
  const { snooze } = useInboxSnooze();
  return (
    <button
      type="button"
      onClick={() => {
        snooze({ id: "n1", issue_id: "i1", read }, later, returnHref ? { returnHref } : undefined);
        onSnoozed?.();
      }}
    >
      Snooze
    </button>
  );
}

/** The snoozing component goes away right after, as the issue header does when it opens the next issue. */
function Leaving() {
  const [here, setHere] = useState(true);
  return here ? <Snoozer onSnoozed={() => setHere(false)} /> : <span>Next issue</span>;
}

function undoFromToast() {
  const action = vi.mocked(toast.success).mock.calls[0]![1]!.action as unknown as { onClick: () => void };
  return act(async () => action.onClick());
}

describe("useInboxSnooze", () => {
  beforeEach(() => {
    // Only the clock is faked, so promises and waitFor still run.
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-11-16T06:20:00Z"));
    vi.clearAllMocks();
    vi.mocked(api.snoozeInbox).mockResolvedValue({ issue_id: "i1", snoozed_until: later.toISOString() });
    vi.mocked(api.unsnoozeInbox).mockResolvedValue({ issue_id: "i1" });
    vi.mocked(api.snoozeInboxIssue).mockResolvedValue({
      issue_id: "i1",
      item_id: "n-new",
      snoozed_until: later.toISOString(),
      count: 1,
      created: true,
    });
    vi.mocked(api.unsnoozeInboxIssue).mockResolvedValue({ issue_id: "i1", count: 0, discarded: 1 });
  });
  afterEach(() => {
    dismissInboxUndo();
    vi.useRealTimers();
  });

  it("still shows the toast with Undo after the snoozing component unmounts", async () => {
    let finish!: (value: { issue_id: string; snoozed_until: string }) => void;
    vi.mocked(api.snoozeInbox).mockImplementation(() => new Promise((resolve) => (finish = resolve)));
    renderSnooze(<Leaving />);
    fireEvent.click(screen.getByText("Snooze"));
    expect(screen.getByText("Next issue")).toBeInTheDocument();
    await waitFor(() => expect(api.snoozeInbox).toHaveBeenCalled());
    await act(async () => finish({ issue_id: "i1", snoozed_until: later.toISOString() }));

    expect(toast.success).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ action: expect.objectContaining({ label: "Undo" }) }),
    );
  });

  it("still reports a failure after the snoozing component unmounts", async () => {
    vi.mocked(api.snoozeInbox).mockRejectedValue(new Error("Snooze rejected"));
    renderSnooze(<Leaving />);
    fireEvent.click(screen.getByText("Snooze"));
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith("Snooze rejected"));
    expect(toast.success).not.toHaveBeenCalled();
  });

  it("undoes a first snooze by bringing the issue back as it was and focusing it when returnHref is set", async () => {
    const qc = queryClient();
    const invalidate = vi.spyOn(qc, "invalidateQueries");
    const { nav } = renderSnooze(<Snoozer read returnHref="/acme/inbox?issue=i1" />, { qc });
    fireEvent.click(screen.getByText("Snooze"));
    await waitFor(() => expect(toast.success).toHaveBeenCalled());
    await undoFromToast();

    expect(api.unsnoozeInbox).toHaveBeenCalledWith("n1", { read: true });
    expect(api.snoozeInbox).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(nav.push).toHaveBeenCalledWith("/acme/inbox?issue=i1"));
    expect(invalidate).toHaveBeenCalledWith({ queryKey: inboxKeys.list("ws") });
    expect(useInboxSelectionStore.getState().transitionByWorkspace.ws).toMatchObject({
      targetKey: "i1",
      direction: "prev",
    });
  });

  it("undoes a change of time by putting back the previous time without navigating to live inbox", async () => {
    const { nav } = renderSnooze(<Snoozer returnHref="/acme/inbox?issue=i1" />, { qc: queryClient([snoozedEntry]) });
    fireEvent.click(screen.getByText("Snooze"));
    await waitFor(() => expect(toast.success).toHaveBeenCalled());
    await undoFromToast();

    expect(api.snoozeInbox).toHaveBeenLastCalledWith("n1", earlier.toISOString());
    expect(api.unsnoozeInbox).not.toHaveBeenCalled();
    expect(nav.push).not.toHaveBeenCalled();
  });

  it("discards a newly created standalone issue snooze on Undo", async () => {
    function IssueSnoozer() {
      const { snoozeIssue } = useIssueSnooze();
      return (
        <button type="button" onClick={() => snoozeIssue({ id: "i1", identifier: "MUL-1", title: "Task" }, later)}>
          Snooze issue
        </button>
      );
    }
    renderWithI18n(
      <QueryClientProvider client={queryClient()}>
        <IssueSnoozer />
      </QueryClientProvider>,
    );
    fireEvent.click(screen.getByText("Snooze issue"));
    await waitFor(() => expect(toast.success).toHaveBeenCalled());
    await undoFromToast();

    expect(api.unsnoozeInboxIssue).toHaveBeenCalledWith("i1", {
      read: undefined,
      readItemId: undefined,
      discard: true,
    });
  });

  it("passes readItemId when undoing a snooze on an already-read inbox issue", async () => {
    const qc = queryClient();
    qc.setQueryData<InboxItem[]>(inboxKeys.list("ws"), [
      {
        id: "n-read",
        workspace_id: "ws",
        recipient_type: "member",
        recipient_id: "m1",
        type: "new_comment",
        severity: "info",
        issue_id: "i1",
        title: "Task",
        read: true,
        archived: false,
        created_at: "2026-11-16T05:00:00Z",
      } as InboxItem,
    ]);
    vi.mocked(api.snoozeInboxIssue).mockResolvedValue({
      issue_id: "i1",
      item_id: "n-read",
      snoozed_until: later.toISOString(),
      count: 1,
      created: false,
    });
    function IssueSnoozer() {
      const { snoozeIssue } = useIssueSnooze();
      return (
        <button type="button" onClick={() => snoozeIssue({ id: "i1" }, later)}>
          Snooze issue
        </button>
      );
    }
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <IssueSnoozer />
      </QueryClientProvider>,
    );
    fireEvent.click(screen.getByText("Snooze issue"));
    await waitFor(() => expect(toast.success).toHaveBeenCalled());
    await undoFromToast();

    expect(api.unsnoozeInboxIssue).toHaveBeenCalledWith("i1", {
      read: true,
      readItemId: "n-read",
      discard: undefined,
    });
  });

  it("dismisses a pending snooze undo toast when bringing the issue back so Z cannot discard it", async () => {
    vi.mocked(api.unsnoozeInboxIssue).mockResolvedValue({ issue_id: "i1", count: 1, discarded: 0 });
    function Controls() {
      const { snoozeIssue, unsnoozeIssue } = useIssueSnooze();
      return (
        <>
          <button type="button" onClick={() => snoozeIssue({ id: "i1" }, later)}>
            Snooze issue
          </button>
          <button type="button" onClick={() => unsnoozeIssue("i1")}>
            Bring back
          </button>
        </>
      );
    }
    renderWithI18n(
      <QueryClientProvider client={queryClient()}>
        <Controls />
      </QueryClientProvider>,
    );
    fireEvent.click(screen.getByText("Snooze issue"));
    await waitFor(() => expect(toast.success).toHaveBeenCalledTimes(1));

    fireEvent.click(screen.getByText("Bring back"));
    await waitFor(() => expect(api.unsnoozeInboxIssue).toHaveBeenCalledTimes(1));
    expect(toast.dismiss).toHaveBeenCalledWith("toast-id");

    // Pressing Z after bringing the issue back must NOT fire the stale discard undo.
    fireEvent.keyDown(document, { key: "z" });
    expect(api.unsnoozeInboxIssue).toHaveBeenCalledTimes(1);
  });

  it("does not show a success toast when unsnoozeIssue reports zero rows changed", async () => {
    vi.mocked(api.unsnoozeInboxIssue).mockResolvedValue({ issue_id: "i1", count: 0, discarded: 0 });
    function Canceller() {
      const { unsnoozeIssue } = useIssueSnooze();
      return (
        <button type="button" onClick={() => unsnoozeIssue("i1", { discard: true })}>
          Cancel snooze
        </button>
      );
    }
    renderWithI18n(
      <QueryClientProvider client={queryClient()}>
        <Canceller />
      </QueryClientProvider>,
    );
    fireEvent.click(screen.getByText("Cancel snooze"));
    await waitFor(() => expect(api.unsnoozeInboxIssue).toHaveBeenCalledTimes(1));
    expect(toast.success).not.toHaveBeenCalled();
  });

  it("preserves an unrelated archive undo toast when bringing back another issue", async () => {
    const undoArchiveA = vi.fn();
    vi.mocked(api.unsnoozeInbox).mockResolvedValue({ issue_id: "i2", count: 1, discarded: 0 });
    function BringBackB() {
      const { unsnooze } = useInboxSnooze();
      return (
        <button type="button" onClick={() => unsnooze("n2", "i2")}>
          Bring back B
        </button>
      );
    }
    renderSnooze(<BringBackB />);

    toastInboxUndo("Archived A", { label: "Undo", undo: undoArchiveA, turn: beginInboxUndoAction() });
    fireEvent.click(screen.getByText("Bring back B"));
    await waitFor(() => expect(api.unsnoozeInbox).toHaveBeenCalledWith("n2", { read: undefined }));
    expect(toast.dismiss).not.toHaveBeenCalled();

    fireEvent.keyDown(document, { key: "z" });
    expect(undoArchiveA).toHaveBeenCalledTimes(1);
  });

  it("does not show a success toast when item-level unsnooze returns malformed counts", async () => {
    vi.mocked(api.unsnoozeInbox).mockResolvedValue({
      issue_id: "i1",
      count: "0" as unknown as number,
      discarded: 0,
    });
    function SidebarBringBack() {
      const { unsnooze } = useInboxSnooze();
      return (
        <button type="button" onClick={() => unsnooze("n1", "i1")}>
          Bring back
        </button>
      );
    }
    renderSnooze(<SidebarBringBack />);

    fireEvent.click(screen.getByText("Bring back"));
    await waitFor(() => expect(api.unsnoozeInbox).toHaveBeenCalledTimes(1));
    expect(toast.success).not.toHaveBeenCalled();
  });

  it("restores previous time when undoing a rescheduled issue snooze", async () => {
    vi.mocked(api.snoozeInboxIssue).mockResolvedValue({
      issue_id: "i1",
      item_id: "n1",
      snoozed_until: later.toISOString(),
      count: 1,
      created: false,
    });
    function IssueSnoozer() {
      const { snoozeIssue } = useIssueSnooze();
      return (
        <button type="button" onClick={() => snoozeIssue({ id: "i1" }, later)}>
          Snooze issue
        </button>
      );
    }
    renderWithI18n(
      <QueryClientProvider client={queryClient([snoozedEntry])}>
        <IssueSnoozer />
      </QueryClientProvider>,
    );
    fireEvent.click(screen.getByText("Snooze issue"));
    await waitFor(() => expect(toast.success).toHaveBeenCalled());
    await undoFromToast();

    expect(api.snoozeInboxIssue).toHaveBeenLastCalledWith("i1", earlier.toISOString());
    expect(api.unsnoozeInboxIssue).not.toHaveBeenCalled();
  });

  it("matches undo scope by issueId even when item-level snooze omits issue_id", async () => {
    vi.mocked(api.unsnoozeInbox).mockResolvedValue({ issue_id: "i1", count: 1, discarded: 0 });
    function Controls() {
      const { snooze, unsnooze } = useInboxSnooze();
      return (
        <>
          <button type="button" onClick={() => snooze({ id: "n1" }, later)}>
            Reschedule item
          </button>
          <button type="button" onClick={() => unsnooze("n1", "i1")}>
            Bring back item
          </button>
        </>
      );
    }
    renderSnooze(<Controls />, { qc: queryClient([snoozedEntry]) });

    fireEvent.click(screen.getByText("Reschedule item"));
    await waitFor(() => expect(toast.success).toHaveBeenCalledTimes(1));

    fireEvent.click(screen.getByText("Bring back item"));
    await waitFor(() => expect(api.unsnoozeInbox).toHaveBeenCalledTimes(1));
    expect(toast.dismiss).toHaveBeenCalledWith("toast-id");

    // Pressing Z after bringing the item back must NOT re-snooze it.
    fireEvent.keyDown(document, { key: "z" });
    expect(api.snoozeInbox).toHaveBeenCalledTimes(1);
  });

  it("does not register a stale Undo toast when a slow reschedule resolves after Cancel snooze", async () => {
    let resolveReschedule!: (value: {
      issue_id: string;
      item_id: string;
      snoozed_until: string;
      count: number;
      created: boolean;
    }) => void;
    vi.mocked(api.snoozeInboxIssue).mockImplementation(
      () => new Promise((resolve) => (resolveReschedule = resolve)),
    );
    vi.mocked(api.unsnoozeInboxIssue).mockResolvedValue({ issue_id: "i1", count: 0, discarded: 1 });

    function Controls() {
      const { snoozeIssue, unsnoozeIssue } = useIssueSnooze();
      return (
        <>
          <button type="button" onClick={() => snoozeIssue({ id: "i1" }, later)}>
            Reschedule issue
          </button>
          <button type="button" onClick={() => unsnoozeIssue("i1", { discard: true })}>
            Cancel issue
          </button>
        </>
      );
    }
    renderSnooze(<Controls />, { qc: queryClient([snoozedEntry]) });

    // 1. Start a slow reschedule.
    fireEvent.click(screen.getByText("Reschedule issue"));
    await waitFor(() => expect(api.snoozeInboxIssue).toHaveBeenCalledTimes(1));

    // 2. Click Cancel before the reschedule resolves.
    fireEvent.click(screen.getByText("Cancel issue"));

    // 3. The earlier reschedule now resolves late -> must NOT register an Undo toast.
    await act(async () =>
      resolveReschedule({
        issue_id: "i1",
        item_id: "n1",
        snoozed_until: later.toISOString(),
        count: 1,
        created: false,
      }),
    );
    await waitFor(() => expect(api.unsnoozeInboxIssue).toHaveBeenCalledTimes(1));

    // Pressing Z must NOT resurrect the cancelled reminder.
    fireEvent.keyDown(document, { key: "z" });
    expect(api.snoozeInboxIssue).toHaveBeenCalledTimes(1);
  });
});
