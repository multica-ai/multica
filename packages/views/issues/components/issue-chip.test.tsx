import { render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useQuery } from "@tanstack/react-query";
import { IssueChip } from "./issue-chip";

vi.mock("@tanstack/react-query", () => ({
  hashKey: (key: readonly unknown[]) => JSON.stringify(key),
  useQuery: vi.fn(),
  useQueryClient: () => ({
    getQueryCache: () => ({
      subscribe: () => () => {},
      get: () => undefined,
    }),
  }),
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "workspace-1",
}));

vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => ({
    iconOf: () => null,
    colorOf: (status: string) =>
      status === "awaiting_response" ? "#f97316" : null,
  }),
}));

vi.mock("@multica/core/issues/queries", () => ({
  issueKeys: {
    detail: (wsId: string, issueId: string) => ["issues", wsId, "detail", issueId],
  },
  issueListOptions: () => ({ queryKey: ["issues"] }),
  issueDetailOptions: (_workspaceId: string, issueId: string) => ({
    queryKey: ["issue", issueId],
  }),
  issueSummaryOptions: (_workspaceId: string, issueId: string) => ({
    queryKey: ["issue-summary", issueId],
  }),
}));

vi.mock("./status-icon", () => ({
  StatusIcon: ({
    status,
    category,
    color,
    className,
  }: {
    status: string;
    category?: string;
    color?: string | null;
    className?: string;
  }) => (
    <svg
      data-testid="status-icon"
      data-status={status}
      data-category={category}
      data-color={color}
      className={className}
    />
  ),
}));

const mockUseQuery = vi.mocked(useQuery);

describe("IssueChip", () => {
  beforeEach(() => {
    mockUseQuery.mockImplementation((options: { queryKey?: readonly unknown[] }) => {
      if (options.queryKey?.[0] === "issues") {
        return {
          data: [
            {
              id: "issue-1",
              identifier: "MUL-3405",
              title: "A very long issue title that should stay inside a narrow chat bubble",
              status: "todo",
            },
            {
              id: "issue-2",
              identifier: "MUL-6956",
              title: "Custom status color in Chat",
              status: "awaiting_response",
              status_category: "started",
            },
          ],
        } as ReturnType<typeof useQuery>;
      }
      return { data: undefined } as ReturnType<typeof useQuery>;
    });
  });

  it("truncates unresolved fallback labels inside the chip width", () => {
    render(
      <IssueChip
        issueId="missing-issue"
        fallbackLabel="MUL-999999999999999999999999999999999"
      />,
    );

    expect(screen.getByText("MUL-999999999999999999999999999999999"))
      .toHaveClass("min-w-0", "truncate");
  });

  it("paints a custom status with its catalog color instead of the category token", () => {
    render(<IssueChip issueId="issue-2" />);

    expect(screen.getByTestId("status-icon")).toHaveAttribute(
      "data-status",
      "awaiting_response",
    );
    expect(screen.getByTestId("status-icon")).toHaveAttribute(
      "data-category",
      "started",
    );
    expect(screen.getByTestId("status-icon")).toHaveAttribute(
      "data-color",
      "#f97316",
    );
  });
});
