import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, renderHook, waitFor } from "@testing-library/react";
import { useMemo, type ReactNode } from "react";
import { QueryClientProvider, type QueryClient } from "@tanstack/react-query";
import { createQueryClient } from "@multica/core/query-client";
import { issueKeys } from "@multica/core/issues/queries";
import { collectDeliverableFiles } from "@multica/core/attachments/deliverables";
import type { Attachment, TimelineEntry } from "@multica/core/types";
import type { IssueRouteRef } from "@multica/core/paths";
import { NavigationProvider, type NavigationAdapter } from "../../../navigation";
import { renderWithI18n } from "../../../test/i18n";

const { listTimelineMock, openAtMock, tryOpenMock, downloadMock, copyTextMock, toastMock } = vi.hoisted(() => ({
  listTimelineMock: vi.fn(),
  openAtMock: vi.fn((_key: string, _options?: { stayOnError?: boolean }) => true),
  tryOpenMock: vi.fn(() => false),
  downloadMock: vi.fn(),
  copyTextMock: vi.fn(async (_text: string) => true),
  toastMock: { success: vi.fn(), error: vi.fn() },
}));

vi.mock("@multica/core/api", () => ({ api: { listTimeline: listTimelineMock } }));
vi.mock("@multica/core/realtime", () => ({ useWSEvent: () => {}, useWSReconnect: () => {} }));
vi.mock("@multica/core/issues/mutations", () => {
  const mutation = () => ({ mutate: vi.fn(), mutateAsync: vi.fn(), isPending: false });
  return {
    useCreateComment: mutation,
    useUpdateComment: mutation,
    useDeleteComment: mutation,
    useResolveComment: mutation,
    usePinComment: mutation,
    useToggleCommentReaction: mutation,
  };
});
vi.mock("../../../editor", () => ({
  usePreviewSequence: () => ({ openAt: openAtMock }),
  useAttachmentPreview: () => ({ open: vi.fn(), tryOpen: tryOpenMock, modal: null }),
  useDownloadAttachment: () => downloadMock,
}));
vi.mock("@multica/ui/lib/clipboard", () => ({ copyText: copyTextMock }));
vi.mock("sonner", () => ({ toast: toastMock }));
vi.mock("@multica/core/paths", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/paths")>("@multica/core/paths");
  return { ...actual, useWorkspacePaths: () => actual.paths.workspace("acme") };
});

import { useIssueTimeline } from "../../hooks/use-issue-timeline";
import { OpenDeliverableOnLoad, useCopyDeliverableLink, useFreshTimelineRead } from "./deliverable-link";

function attachment(over: Partial<Attachment> & { id: string }): Attachment {
  return {
    workspace_id: "ws-1",
    issue_id: "issue-1",
    comment_id: "c-1",
    chat_session_id: null,
    chat_message_id: null,
    uploader_type: "agent",
    uploader_id: "lambda",
    filename: "调研 报告.html",
    url: `https://cdn.example.test/${over.id}`,
    download_url: `https://cdn.example.test/${over.id}?sig=1`,
    markdown_url: `https://cdn.example.test/${over.id}`,
    content_type: "text/html",
    size_bytes: 1024,
    created_at: "2026-09-20T10:00:00Z",
    ...over,
  };
}

const V1 = attachment({ id: "v1", comment_id: "c-1", created_at: "2026-09-20T10:00:00Z" });
const V2 = attachment({ id: "v2", comment_id: "c-2", created_at: "2026-09-21T10:00:00Z" });
const ONE_VERSION = collectDeliverableFiles([{ id: "c-1", attachments: [V1] }]);
const TWO_VERSIONS = collectDeliverableFiles([
  { id: "c-1", attachments: [V1] },
  { id: "c-2", attachments: [V2] },
]);

function navigation(): NavigationAdapter {
  return {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/acme/issues/MUL-1",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (p: string) => `https://app.example.test${p}`,
  };
}

function withNav(children: ReactNode) {
  return <NavigationProvider value={navigation()}>{children}</NavigationProvider>;
}

beforeEach(() => {
  vi.clearAllMocks();
});

describe("OpenDeliverableOnLoad", () => {
  function renderOpener(props: Partial<Parameters<typeof OpenDeliverableOnLoad>[0]> = {}) {
    const onOpenedInViewer = vi.fn();
    const onDone = vi.fn();
    const all = {
      name: "调研 报告.html",
      files: ONE_VERSION,
      read: "ready" as const,
      onOpenedInViewer,
      onDone,
      ...props,
    };
    const view = renderWithI18n(<OpenDeliverableOnLoad {...all} />);
    return { ...view, onOpenedInViewer, onDone, props: all };
  }

  it("opens the newest version in the page's viewer", () => {
    const { onOpenedInViewer, onDone } = renderOpener({ files: TWO_VERSIONS });
    expect(openAtMock).toHaveBeenCalledTimes(1);
    // Asks the viewer to stay on the named file if it fails to load.
    expect(openAtMock).toHaveBeenCalledWith("v2", { stayOnError: true });
    expect(onOpenedInViewer).toHaveBeenCalledTimes(1);
    // The viewer is still open; the host puts the address back when it closes.
    expect(onDone).not.toHaveBeenCalled();
  });

  it("opens the new version when the same link is visited after a re-upload", () => {
    const first = renderOpener({ files: ONE_VERSION });
    expect(openAtMock).toHaveBeenLastCalledWith("v1", { stayOnError: true });
    first.unmount();

    renderOpener({ files: TWO_VERSIONS });
    expect(openAtMock).toHaveBeenLastCalledWith("v2", { stayOnError: true });
  });

  it("waits for the timeline before deciding", () => {
    const { rerender, onDone, props } = renderOpener({ files: [], read: "pending" });
    expect(openAtMock).not.toHaveBeenCalled();
    expect(onDone).not.toHaveBeenCalled();
    expect(toastMock.error).not.toHaveBeenCalled();

    rerender(<OpenDeliverableOnLoad {...props} files={ONE_VERSION} read="ready" />);
    expect(openAtMock).toHaveBeenCalledWith("v1", { stayOnError: true });
    expect(toastMock.error).not.toHaveBeenCalled();
  });

  it("does not re-open when a new version arrives while the page is open", () => {
    const { rerender, props } = renderOpener({ files: ONE_VERSION });
    rerender(<OpenDeliverableOnLoad {...props} files={TWO_VERSIONS} />);
    expect(openAtMock).toHaveBeenCalledTimes(1);
  });

  it("says so, and gives the address back, when no deliverable has the name", () => {
    const { onDone, onOpenedInViewer } = renderOpener({ name: "missing.html" });
    expect(openAtMock).not.toHaveBeenCalled();
    expect(toastMock.error).toHaveBeenCalledWith(
      expect.stringContaining("missing.html"),
    );
    expect(onDone).toHaveBeenCalledTimes(1);
    expect(onOpenedInViewer).not.toHaveBeenCalled();
  });

  it("falls back to the standalone viewer or a download outside the sequence", () => {
    // Not in the sequence: the opener's check and the fallback's both say so.
    openAtMock.mockReturnValueOnce(false).mockReturnValueOnce(false);
    const zip = collectDeliverableFiles([
      {
        id: "c-1",
        attachments: [attachment({ id: "zip", filename: "bundle.zip", content_type: "application/zip" })],
      },
    ]);
    const { onDone, onOpenedInViewer } = renderOpener({ name: "bundle.zip", files: zip });
    expect(tryOpenMock).toHaveBeenCalled();
    expect(downloadMock).toHaveBeenCalledWith("zip");
    expect(onOpenedInViewer).not.toHaveBeenCalled();
    expect(onDone).toHaveBeenCalledTimes(1);
  });
});

describe("useCopyDeliverableLink", () => {
  it("copies the latest-version link, not a link to one upload", async () => {
    const { result } = renderHook(() => useCopyDeliverableLink("MUL-1" as IssueRouteRef), {
      wrapper: ({ children }) => withNav(children),
    });
    result.current?.("调研 报告.html");
    await waitFor(() => expect(toastMock.success).toHaveBeenCalled());
    expect(copyTextMock).toHaveBeenCalledWith(
      "https://app.example.test/acme/issues/MUL-1/deliverables/%E8%B0%83%E7%A0%94%20%E6%8A%A5%E5%91%8A.html",
    );
  });

  it("reports a failed copy", async () => {
    copyTextMock.mockResolvedValueOnce(false);
    const { result } = renderHook(() => useCopyDeliverableLink("MUL-1" as IssueRouteRef), {
      wrapper: ({ children }) => withNav(children),
    });
    result.current?.("report.html");
    await waitFor(() => expect(toastMock.error).toHaveBeenCalled());
  });

  it("offers nothing without an issue to link into", () => {
    const { result } = renderHook(() => useCopyDeliverableLink(undefined), {
      wrapper: ({ children }) => withNav(children),
    });
    expect(result.current).toBeUndefined();
  });
});

describe("deliverable-link fresh timeline reads", () => {
const ISSUE = "issue-1";
const NAME = "report.html";

function freshAttachment(id: string, commentId: string): Attachment {
  return {
    id,
    workspace_id: "ws-1",
    issue_id: ISSUE,
    comment_id: commentId,
    chat_session_id: null,
    chat_message_id: null,
    uploader_type: "agent",
    uploader_id: "lambda",
    filename: NAME,
    url: `https://cdn.example.test/${id}`,
    download_url: `https://cdn.example.test/${id}?sig=1`,
    markdown_url: `https://cdn.example.test/${id}`,
    content_type: "text/html",
    size_bytes: 1024,
    created_at: `2026-09-2${commentId.slice(-1)}T10:00:00Z`,
  };
}

function comment(id: string, files: Attachment[]): TimelineEntry {
  return {
    type: "comment",
    id,
    actor_type: "agent",
    actor_id: "lambda",
    content: "",
    created_at: files[0]!.created_at,
    updated_at: files[0]!.created_at,
    attachments: files,
  } as TimelineEntry;
}

const WITH_V1 = [comment("c-1", [freshAttachment("v1", "c-1")])];
const WITH_V2 = [...WITH_V1, comment("c-2", [freshAttachment("v2", "c-2")])];

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

// What IssueDetail does with a deliverable link, minus the rest of the page.
function LinkedIssue({ onDone }: { onDone: () => void }) {
  const { timeline, dataUpdatedAt } = useIssueTimeline(ISSUE);
  const files = useMemo(() => collectDeliverableFiles(timeline), [timeline]);
  const read = useFreshTimelineRead(ISSUE, NAME, dataUpdatedAt);
  return (
    <OpenDeliverableOnLoad
      name={NAME}
      files={files}
      read={read}
      onOpenedInViewer={() => {}}
      onDone={onDone}
    />
  );
}

function renderLink(qc: QueryClient) {
  const onDone = vi.fn();
  renderWithI18n(
    <QueryClientProvider client={qc}>
      <LinkedIssue onDone={onDone} />
    </QueryClientProvider>,
  );
  return { onDone };
}

let qc: QueryClient;
beforeEach(() => {
  vi.clearAllMocks();
  qc = createQueryClient();
  qc.setDefaultOptions({ queries: { ...qc.getDefaultOptions().queries, retryDelay: 0 } });
});

describe("a deliverable link with the issue's timeline already cached", () => {
  it("opens the version the server has now, not the cached one", async () => {
    // An earlier visit cached v1; v2 was uploaded since, and the cache was
    // invalidated (or not) on the way back.
    qc.setQueryData(issueKeys.timeline(ISSUE), WITH_V1);
    await qc.invalidateQueries({ queryKey: issueKeys.timeline(ISSUE), refetchType: "none" });
    const reply = deferred<TimelineEntry[]>();
    listTimelineMock.mockReturnValueOnce(reply.promise);

    const { onDone } = renderLink(qc);
    expect(openAtMock).not.toHaveBeenCalled();

    await act(async () => reply.resolve(WITH_V2));
    expect(openAtMock).toHaveBeenCalledTimes(1);
    expect(openAtMock).toHaveBeenCalledWith("v2", { stayOnError: true });
    expect(onDone).not.toHaveBeenCalled();
  });

  it("reads the server even when the cache counts as fresh", async () => {
    // staleTime: Infinity, not invalidated: mounting alone would not refetch.
    qc.setQueryData(issueKeys.timeline(ISSUE), WITH_V1);
    const reply = deferred<TimelineEntry[]>();
    listTimelineMock.mockReturnValueOnce(reply.promise);

    renderLink(qc);
    expect(listTimelineMock).toHaveBeenCalledTimes(1);
    expect(openAtMock).not.toHaveBeenCalled();

    await act(async () => reply.resolve(WITH_V2));
    expect(openAtMock).toHaveBeenCalledWith("v2", { stayOnError: true });
  });

  it("does not call a file missing because a cached timeline is empty", async () => {
    qc.setQueryData(issueKeys.timeline(ISSUE), []);
    await qc.invalidateQueries({ queryKey: issueKeys.timeline(ISSUE), refetchType: "none" });
    const reply = deferred<TimelineEntry[]>();
    listTimelineMock.mockReturnValueOnce(reply.promise);

    const { onDone } = renderLink(qc);
    expect(toastMock.error).not.toHaveBeenCalled();
    expect(onDone).not.toHaveBeenCalled();

    await act(async () => reply.resolve(WITH_V1));
    expect(openAtMock).toHaveBeenCalledWith("v1", { stayOnError: true });
    expect(toastMock.error).not.toHaveBeenCalled();
    expect(onDone).not.toHaveBeenCalled();
  });

  it("still reports a file the current timeline really does not have", async () => {
    qc.setQueryData(issueKeys.timeline(ISSUE), WITH_V1);
    listTimelineMock.mockResolvedValueOnce([]);

    const { onDone } = renderLink(qc);
    await act(async () => {});
    expect(openAtMock).not.toHaveBeenCalled();
    expect(toastMock.error).toHaveBeenCalledWith(expect.stringContaining(NAME));
    expect(onDone).toHaveBeenCalledTimes(1);
  });
});

describe("a deliverable link whose timeline read fails", () => {
  it("says the load failed and keeps the link, instead of calling the file missing", async () => {
    qc.setQueryData(issueKeys.timeline(ISSUE), []);
    // The app retries a failed query once; both attempts fail here.
    listTimelineMock.mockRejectedValue(new Error("offline"));

    const { onDone } = renderLink(qc);
    await vi.waitFor(() => expect(toastMock.error).toHaveBeenCalledTimes(1), { timeout: 5000 });
    expect(toastMock.error).toHaveBeenCalledWith(expect.stringMatching(/load|reload/i));
    expect(toastMock.error).not.toHaveBeenCalledWith(expect.stringContaining("No deliverable"));
    expect(openAtMock).not.toHaveBeenCalled();
    // The address keeps the link, so reloading tries again.
    expect(onDone).not.toHaveBeenCalled();
  });
});
});
