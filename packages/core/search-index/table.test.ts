// @vitest-environment node
import { QueryClient } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "../api";
import { issueStatusKeys } from "../issue-statuses/queries";
import { labelKeys } from "../labels/queries";
import type { IssueTableRowsRequest } from "../types";
import { workspaceKeys } from "../workspace/queries";
import { getLocalSearchIndex } from "./instance";
import { LocalTableCursorError, listIssueTableRows } from "./table";

vi.mock("../api", () => ({ api: { listIssueTableRows: vi.fn() } }));
vi.mock("./instance", () => {
  const index = {
    isTableServing: vi.fn(),
    awaitFresh: vi.fn(),
    attachedUserId: vi.fn(),
    queryTable: vi.fn(),
  };
  return { getLocalSearchIndex: () => index };
});

const index = getLocalSearchIndex() as unknown as {
  isTableServing: ReturnType<typeof vi.fn>;
  awaitFresh: ReturnType<typeof vi.fn>;
  attachedUserId: ReturnType<typeof vi.fn>;
  queryTable: ReturnType<typeof vi.fn>;
};

const request: IssueTableRowsRequest = {
  query: { scope: { kind: "workspace" }, filters: {}, sort: { field: "position", direction: "asc" } },
  group: { kind: "none" },
  group_key: null,
  hierarchy: { enabled: false },
  parent_id: null,
};
const serverAnswer = { query_fingerprint: "sha256:x", group_key: null, parent_id: null, total: 0, rows: [], branch_total: 0, next_cursor: null };
const localAnswer = { ...serverAnswer, query_fingerprint: "local:x" };

function client(): QueryClient {
  // The app client keeps server data until something invalidates it.
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } });
  qc.setQueryData(workspaceKeys.list(), [{ id: "ws", slug: "acme", issue_prefix: "MUL" }]);
  qc.setQueryData(issueStatusKeys.list("ws"), {
    statuses: [{ key: "todo", name: "Todo", category: "unstarted", position: 1, is_system: true, color: "#000" }],
  });
  qc.setQueryData(labelKeys.list("ws"), { labels: [] });
  return qc;
}

beforeEach(() => {
  vi.mocked(api.listIssueTableRows).mockReset().mockResolvedValue(serverAnswer);
  index.isTableServing.mockReset().mockReturnValue(true);
  index.awaitFresh.mockReset().mockResolvedValue(true);
  index.attachedUserId.mockReset().mockReturnValue("user");
  index.queryTable.mockReset().mockResolvedValue(localAnswer);
});

describe("listIssueTableRows", () => {
  it("answers from the copy with the catalogs this tab holds", async () => {
    await expect(listIssueTableRows(client(), "ws", request)).resolves.toEqual(localAnswer);
    expect(api.listIssueTableRows).not.toHaveBeenCalled();
    expect(index.queryTable).toHaveBeenCalledWith(
      "ws",
      { op: "rows", request },
      expect.objectContaining({
        userId: "user",
        issuePrefix: "MUL",
        statuses: [{ key: "todo", name: "Todo", category: "unstarted", position: 1, is_system: true }],
      }),
      false,
    );
  });

  it("asks the server while the copy is not current", async () => {
    index.isTableServing.mockReturnValue(false);
    await expect(listIssueTableRows(client(), "ws", request)).resolves.toBe(serverAnswer);
    index.isTableServing.mockReturnValue(true);
    index.awaitFresh.mockResolvedValue(false);
    await expect(listIssueTableRows(client(), "ws", request)).resolves.toBe(serverAnswer);
    expect(index.queryTable).not.toHaveBeenCalled();
  });

  it("asks the server when the copy declines the request", async () => {
    index.queryTable.mockResolvedValue(null);
    await expect(listIssueTableRows(client(), "ws", request)).resolves.toBe(serverAnswer);
  });

  it("asks the server when a local answer does not pass the response schema", async () => {
    index.queryTable.mockResolvedValue({ rows: "not rows" });
    await expect(listIssueTableRows(client(), "ws", request)).resolves.toBe(serverAnswer);
  });

  it("continues a server cursor on the server without waiting for the copy", async () => {
    const next = { ...request, page: { limit: 50, cursor: "eyJ2IjoxfQ" } };
    await expect(listIssueTableRows(client(), "ws", next)).resolves.toBe(serverAnswer);
    expect(index.awaitFresh).not.toHaveBeenCalled();
  });

  it("sends a request the copy can never answer straight to the server", async () => {
    const working = { ...request, query: { ...request.query, filters: { working_only: true } } };
    await expect(listIssueTableRows(client(), "ws", working)).resolves.toBe(serverAnswer);
    expect(index.awaitFresh).not.toHaveBeenCalled();
    expect(index.queryTable).not.toHaveBeenCalled();
  });

  it("never sends a local cursor to the server", async () => {
    index.isTableServing.mockReturnValue(false);
    index.queryTable.mockResolvedValue(null);
    const next = { ...request, page: { limit: 50, cursor: "local1.abc" } };
    await expect(listIssueTableRows(client(), "ws", next)).rejects.toBeInstanceOf(LocalTableCursorError);
    expect(index.queryTable).toHaveBeenCalledWith("ws", { op: "rows", request: next }, expect.anything(), true);
    expect(api.listIssueTableRows).not.toHaveBeenCalled();
  });
});
