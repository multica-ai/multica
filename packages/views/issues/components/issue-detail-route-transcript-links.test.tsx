import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { act, render, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { NavigationProvider } from "../../navigation";
import { IssueDetailRoute } from "./issue-detail-route";
import { LinkedTranscriptDialog } from "./linked-transcript-dialog";

vi.mock("./issue-detail", async () => {
  const actual = await vi.importActual<typeof import("./issue-detail")>("./issue-detail");
  return { ...actual, IssueDetail: vi.fn(() => null) };
});

vi.mock("./linked-transcript-dialog", () => ({
  LinkedTranscriptDialog: vi.fn(() => null),
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/paths", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/paths")>(
    "@multica/core/paths",
  );
  return {
    ...actual,
    useCurrentWorkspace: () => ({ id: "ws-1", name: "Acme", slug: "acme" }),
    useWorkspacePaths: () => actual.paths.workspace("acme"),
  };
});

const replace = vi.fn();
const TASK_ID = "0b7f3c2e-1d4a-4b6e-9f00-123456789abc";

describe("IssueDetailRoute transcript deep links", () => {
  const issueId = "cb240efb-154c-42a8-ae92-42b02676feca";
  let qc: QueryClient;

  beforeEach(() => {
    replace.mockClear();
    vi.mocked(LinkedTranscriptDialog).mockClear();
    setApiInstance({
      getIssue: vi.fn().mockResolvedValue({ id: issueId, identifier: "TRS-134" }),
    } as unknown as ApiClient);
    qc = new QueryClient({
      defaultOptions: { queries: { staleTime: Infinity, retry: false } },
    });
  });

  afterEach(() => {
    qc.clear();
  });

  function route(hash: string, routeId = "TRS-134") {
    return (
      <QueryClientProvider client={qc}>
        <NavigationProvider
          value={{
            push: vi.fn(),
            replace,
            back: vi.fn(),
            pathname: `/acme/issues/${routeId}`,
            searchParams: new URLSearchParams(),
            hash,
            getShareableUrl: (p: string) => `https://app.multica.com${p}`,
          }}
        >
          <IssueDetailRoute routeId={routeId} />
        </NavigationProvider>
      </QueryClientProvider>
    );
  }

  const lastDialogProps = () => vi.mocked(LinkedTranscriptDialog).mock.lastCall?.[0];

  it("opens the transcript a #transcript- fragment names", async () => {
    render(route(`#transcript-${TASK_ID}`));
    await waitFor(() => expect(LinkedTranscriptDialog).toHaveBeenCalled());
    expect(lastDialogProps()).toMatchObject({ issueId, taskId: TASK_ID });
  });

  it("does not open a transcript for other fragments", async () => {
    render(route("#comment-abc"));
    await waitFor(() => expect(replace).not.toHaveBeenCalled());
    expect(LinkedTranscriptDialog).not.toHaveBeenCalled();
  });

  it("keeps the fragment through the UUID rewrite and opens only on the canonical page", async () => {
    const { rerender } = render(route(`#transcript-${TASK_ID}`, issueId));
    await waitFor(() => {
      expect(replace).toHaveBeenCalledWith(`/acme/issues/TRS-134#transcript-${TASK_ID}`);
    });
    expect(LinkedTranscriptDialog).not.toHaveBeenCalled();

    rerender(route(`#transcript-${TASK_ID}`));
    expect(lastDialogProps()).toMatchObject({ taskId: TASK_ID });
  });

  it("closes on close without rewriting the address, and reopens on a later visit", async () => {
    const { rerender } = render(route(`#transcript-${TASK_ID}`));
    await waitFor(() => expect(LinkedTranscriptDialog).toHaveBeenCalled());

    const callsBeforeClose = vi.mocked(LinkedTranscriptDialog).mock.calls.length;
    act(() => lastDialogProps()?.onClose());
    expect(replace).not.toHaveBeenCalled();

    // The fragment is still there, but this run stays closed.
    rerender(route(`#transcript-${TASK_ID}`));
    expect(vi.mocked(LinkedTranscriptDialog).mock.calls.length).toBe(callsBeforeClose);

    // Following the same link again after the fragment cleared reopens it.
    rerender(route(""));
    rerender(route(`#transcript-${TASK_ID}`));
    expect(vi.mocked(LinkedTranscriptDialog).mock.calls.length).toBeGreaterThan(callsBeforeClose);
  });

  it("opens another run linked after closing one", async () => {
    const otherTask = "5c1d2e3f-4a5b-4c6d-8e7f-0123456789ab";
    const { rerender } = render(route(`#transcript-${TASK_ID}`));
    await waitFor(() => expect(LinkedTranscriptDialog).toHaveBeenCalled());
    act(() => lastDialogProps()?.onClose());

    rerender(route(`#transcript-${otherTask}`));
    expect(lastDialogProps()).toMatchObject({ taskId: otherTask });
  });
});
