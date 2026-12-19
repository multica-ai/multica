/**
 * @vitest-environment jsdom
 */
import { QueryClient, QueryClientProvider, focusManager } from "@tanstack/react-query";
import { act, cleanup, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import { setApiInstance } from "@multica/core/api";
import { ApiError } from "@multica/core/api/client";
import type { ApiClient } from "@multica/core/api/client";
import { invalidateWorkspaceIssueQueriesOnReconnect } from "@multica/core/realtime";
import { renderWithI18n } from "../../test/i18n";
import { NavigationProvider } from "../../navigation";
import type { NavigationAdapter } from "../../navigation";
import { IssueDetailRoute } from "./issue-detail-route";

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

vi.mock("./issue-detail", () => ({
  IssueDetail: ({ issueId }: { issueId: string }) => <div data-testid="issue-detail">{issueId}</div>,
  IssueDetailSkeleton: () => <div data-testid="issue-detail-skeleton" />,
  IssueLoadError: () => <div data-testid="issue-load-error" />,
  IssueNotFound: () => <div data-testid="issue-not-found" />,
}));

function TestShell({ qc, children }: { qc: QueryClient; children: ReactNode }) {
  const adapter: NavigationAdapter = {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/acme/issues/ENG-99",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (p: string) => `https://app.multica.com${p}`,
  };
  return (
    <QueryClientProvider client={qc}>
      <NavigationProvider value={adapter}>{children}</NavigationProvider>
    </QueryClientProvider>
  );
}

describe("IssueDetailRoute reconnect invalidation", () => {
  beforeEach(() => {
    focusManager.setFocused(true);
  });

  afterEach(() => {
    cleanup();
    focusManager.setFocused(true);
  });

  it("recovers a failed initial route load when WS reconnect invalidation runs", async () => {
    const getIssue = vi.fn().mockRejectedValue(new ApiError("service unavailable", 503, "Service Unavailable"));

    setApiInstance({ getIssue } as unknown as ApiClient);

    const qc = new QueryClient({
      defaultOptions: { queries: { staleTime: Infinity, retry: false } },
    });

    const { getByTestId } = renderWithI18n(
      <TestShell qc={qc}>
        <IssueDetailRoute routeId="ENG-99" />
      </TestShell>,
    );

    await waitFor(() => {
      expect(getByTestId("issue-load-error")).toBeTruthy();
    });

    const callsBeforeReconnect = getIssue.mock.calls.length;
    getIssue.mockResolvedValueOnce({
      id: "issue-uuid-99",
      identifier: "ENG-99",
      title: "Recovered issue",
      status: "todo",
      priority: "medium",
      workspace_id: "ws-1",
    });

    // Simulate WS reconnect while the route is showing its load error state.
    await act(async () => {
      invalidateWorkspaceIssueQueriesOnReconnect(qc, "ws-1");
    });

    await waitFor(() => {
      expect(getIssue.mock.calls.length).toBeGreaterThan(callsBeforeReconnect);
      expect(getByTestId("issue-detail").textContent).toBe("issue-uuid-99");
    });
  });

  it("refetches only the canonical UUID entry (not the resolved identifier alias) on WS reconnect", async () => {
    const getIssue = vi.fn(async () => ({
      id: "issue-uuid-99",
      identifier: "ENG-99",
      title: "Loaded issue",
      status: "todo",
      priority: "medium",
      workspace_id: "ws-1",
    }));
    setApiInstance({ getIssue } as unknown as ApiClient);

    const qc = new QueryClient({
      defaultOptions: { queries: { staleTime: Infinity, retry: false } },
    });

    const { getByTestId } = renderWithI18n(
      <TestShell qc={qc}>
        <IssueDetailRoute routeId="ENG-99" />
      </TestShell>,
    );

    await waitFor(() => {
      expect(getByTestId("issue-detail").textContent).toBe("issue-uuid-99");
    });
    getIssue.mockClear();

    await act(async () => {
      invalidateWorkspaceIssueQueriesOnReconnect(qc, "ws-1");
    });

    await waitFor(() => {
      expect(getIssue).toHaveBeenCalledWith("issue-uuid-99");
    });
    expect(getIssue).toHaveBeenCalledTimes(1);
    expect(getIssue).not.toHaveBeenCalledWith("ENG-99");
  });

  it("does not refetch a 404 route on WS reconnect", async () => {
    const getIssue = vi.fn().mockRejectedValue(new ApiError("not found", 404, "Not Found"));
    setApiInstance({ getIssue } as unknown as ApiClient);

    const qc = new QueryClient({
      defaultOptions: { queries: { staleTime: Infinity, retry: false } },
    });

    const { getByTestId } = renderWithI18n(
      <TestShell qc={qc}>
        <IssueDetailRoute routeId="ENG-404" />
      </TestShell>,
    );

    await waitFor(() => {
      expect(getByTestId("issue-not-found")).toBeTruthy();
    });
    const callsBeforeReconnect = getIssue.mock.calls.length;

    await act(async () => {
      invalidateWorkspaceIssueQueriesOnReconnect(qc, "ws-1");
      await Promise.resolve();
    });

    expect(getIssue).toHaveBeenCalledTimes(callsBeforeReconnect);
  });
});
