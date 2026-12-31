import { act, render } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { issueKeys } from "@multica/core/issues/queries";
import type { Issue } from "@multica/core/types";
import { MAX_MARKDOWN_CHARS } from "../../rich-content/markdown-limit";
import type { IssuePeekActions } from "../surface/peek-context";
import { IssuePeekMentionPublisher } from "./issue-peek-mention-publisher";

const mockWorkspace = vi.hoisted(() => ({
  id: "ws-1",
  slug: "dev",
  name: "Dev",
  issue_prefix: "DEV" as string | undefined,
}));

vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => mockWorkspace,
}));

const SELF = "019d61d5-0000-7000-8000-000000000099";
const A = "019d61d5-0000-7000-8000-000000000001";
const B = "019d61d5-0000-7000-8000-000000000002";
const C = "019d61d5-0000-7000-8000-000000000003";
const OTHER_WS = "019d61d5-0000-7000-8000-000000000004";

function makeIssue(id: string, identifier: string): Issue {
  return {
    id,
    workspace_id: "ws-1",
    identifier,
    title: identifier,
    description: "",
    status: "todo",
    priority: "medium",
  } as Issue;
}

function makePeekActions(): IssuePeekActions {
  return {
    open: vi.fn(),
    toggle: vi.fn(),
    close: vi.fn(),
    publishColumns: vi.fn(),
  };
}

describe("IssuePeekMentionPublisher", () => {
  beforeEach(() => {
    mockWorkspace.issue_prefix = "DEV";
  });

  it("publishes explicit mentions and cached bare identifiers without registering any QueryObservers", () => {
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    queryClient.setQueryData(issueKeys.identifier("ws-1", "DEV-2"), makeIssue(B, "DEV-2"));
    const outerPeek = makePeekActions();

    render(
      <QueryClientProvider client={queryClient}>
        <IssuePeekMentionPublisher
          issueId={SELF}
          wsId="ws-1"
          description={`See [DEV-1](mention://issue/${A}), bare DEV-2, self [DEV-99](mention://issue/${SELF}), and \`DEV-3\`.`}
          sources={[
            { content: `Follow up on MUL-99 (other workspace) and [DEV-3](mention://issue/${C}).` },
          ]}
          outerPeek={outerPeek}
        />
      </QueryClientProvider>,
    );

    expect(outerPeek.publishColumns).toHaveBeenCalledTimes(1);
    expect(outerPeek.publishColumns).toHaveBeenLastCalledWith([[A, B, C]]);
    // No useQueries observers are attached to identifier cache entries.
    const cachedDev2 = queryClient.getQueryCache().find({
      queryKey: issueKeys.identifier("ws-1", "DEV-2"),
      exact: true,
    });
    expect(cachedDev2?.getObserversCount()).toBe(0);
    // Unresolved or wrong-prefix bare identifiers do not even create cache entries.
    expect(queryClient.getQueryCache().getAll()).toHaveLength(1);
  });

  it("updates published columns reactively when a bare identifier lands in the cache later", () => {
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const outerPeek = makePeekActions();

    const { unmount } = render(
      <QueryClientProvider client={queryClient}>
        <IssuePeekMentionPublisher
          issueId={SELF}
          wsId="ws-1"
          description={`First [DEV-1](mention://issue/${A}), second DEV-2, third DEV-3, cross-ws MUL-4.`}
          sources={[]}
          outerPeek={outerPeek}
        />
      </QueryClientProvider>,
    );

    expect(outerPeek.publishColumns).toHaveBeenLastCalledWith([[A]]);
    expect(queryClient.getQueryCache().getAll()).toHaveLength(0);

    // Cross-workspace identifier landing in cache must not change published columns.
    act(() => {
      queryClient.setQueryData(issueKeys.identifier("ws-1", "MUL-4"), makeIssue(OTHER_WS, "MUL-4"));
    });
    expect(outerPeek.publishColumns).toHaveBeenCalledTimes(1);

    // Bare workspace identifier resolves via RichContent into the identifier cache.
    act(() => {
      queryClient.setQueryData(issueKeys.identifier("ws-1", "DEV-2"), makeIssue(B, "DEV-2"));
    });
    expect(outerPeek.publishColumns).toHaveBeenLastCalledWith([[A, B]]);

    // Bare workspace identifier can also resolve from a cached detail query.
    act(() => {
      queryClient.setQueryData(issueKeys.detail("ws-1", C), makeIssue(C, "DEV-3"));
    });
    expect(outerPeek.publishColumns).toHaveBeenLastCalledWith([[A, B, C]]);

    // Closing the peek unmounts the publisher, clears columns, and stops reacting.
    unmount();
    expect(outerPeek.publishColumns).toHaveBeenLastCalledWith(null);
    const callsAfterUnmount = (outerPeek.publishColumns as ReturnType<typeof vi.fn>).mock.calls.length;
    act(() => {
      queryClient.setQueryData(issueKeys.identifier("ws-1", "DEV-2"), null);
    });
    expect(outerPeek.publishColumns).toHaveBeenCalledTimes(callsAfterUnmount);
  });

  it("skips plain-text dumps over MAX_MARKDOWN_CHARS and leaves QueryCache completely untouched", () => {
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const outerPeek = makePeekActions();
    const hugeJson = JSON.stringify(
      Array.from({ length: 4000 }, (_, i) => ({
        id: i,
        identifier: `DEV-${i}`,
        title: "Payload entry for plain-text dump verification",
      })),
    );
    expect(hugeJson.length).toBeGreaterThan(MAX_MARKDOWN_CHARS);

    render(
      <QueryClientProvider client={queryClient}>
        <IssuePeekMentionPublisher
          issueId={SELF}
          wsId="ws-1"
          description={`Only [DEV-1](mention://issue/${A}) should be collected.`}
          sources={[{ content: hugeJson }]}
          outerPeek={outerPeek}
        />
      </QueryClientProvider>,
    );

    expect(outerPeek.publishColumns).toHaveBeenLastCalledWith([[A]]);
    expect(queryClient.getQueryCache().getAll()).toHaveLength(0);
  });
});
