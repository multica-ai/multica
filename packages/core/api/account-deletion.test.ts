// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient, ApiError } from "./client";
import { parseAccountDeletionBlockers, parseAccountDeletionChanged } from "./schemas";

afterEach(() => vi.unstubAllGlobals());

function respond(body: unknown, status = 200) {
  const fetchMock = vi.fn().mockImplementation(async () =>
    new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } }),
  );
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

const workspace = { id: "ws-1", name: "Solo", slug: "solo", role: "owner", member_count: 1 };

describe("account deletion API", () => {
  it("parses the preflight", async () => {
    respond({
      email: "a@example.com",
      can_delete: true,
      blockers: [],
      workspaces_to_delete: [workspace],
      workspaces_to_leave: [],
    });
    const preflight = await new ApiClient("https://api.example.test").getAccountDeletionPreflight();
    expect(preflight).toMatchObject({ can_delete: true, workspaces_to_delete: [workspace], workspaces_to_leave: [] });
  });

  it("keeps unknown blocker kinds and never allows deletion while a blocker is listed", async () => {
    respond({
      email: "a@example.com",
      can_delete: true,
      blockers: [{ kind: "future_blocker", workspace: null }],
    });
    const preflight = await new ApiClient("https://api.example.test").getAccountDeletionPreflight();
    expect(preflight.can_delete).toBe(false);
    expect(preflight.blockers).toEqual([{ kind: "future_blocker", workspace: null }]);
    expect(preflight.workspaces_to_delete).toEqual([]);
  });

  it("falls back to 'cannot delete' on a malformed preflight", async () => {
    respond({ can_delete: "yes", blockers: "none" });
    const preflight = await new ApiClient("https://api.example.test").getAccountDeletionPreflight();
    expect(preflight).toEqual({
      email: "",
      can_delete: false,
      blockers: [],
      workspaces_to_delete: [],
      workspaces_to_leave: [],
    });
  });

  it("sends the typed email and the code", async () => {
    const fetchMock = respond({ status: "deleted" });
    const client = new ApiClient("https://api.example.test");
    await client.sendAccountDeletionCode("a@example.com");
    await client.deleteAccount({ email: "a@example.com", code: "123456", workspace_ids_to_delete: ["ws-1"] });
    const [codeUrl, codeInit] = fetchMock.mock.calls[0]!;
    const [deleteUrl, deleteInit] = fetchMock.mock.calls[1]!;
    expect(String(codeUrl)).toBe("https://api.example.test/api/me/deletion/code");
    expect(JSON.parse(codeInit.body)).toEqual({ email: "a@example.com" });
    expect(String(deleteUrl)).toBe("https://api.example.test/api/me/deletion");
    expect(JSON.parse(deleteInit.body)).toEqual({
      email: "a@example.com",
      code: "123456",
      workspace_ids_to_delete: ["ws-1"],
    });
  });

  it("exposes the blockers of a 409", async () => {
    respond(
      {
        error: "account deletion is blocked",
        code: "account_deletion_blocked",
        blockers: [{ kind: "sole_owner", workspace: { ...workspace, member_count: 3 } }],
      },
      409,
    );
    const err = await new ApiClient("https://api.example.test")
      .deleteAccount({ email: "a@example.com", code: "123456", workspace_ids_to_delete: [] })
      .catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(parseAccountDeletionBlockers((err as ApiError).body)).toEqual([
      { kind: "sole_owner", workspace: { ...workspace, member_count: 3 } },
    ]);
  });

  it("exposes the new preflight when more workspaces would be deleted", async () => {
    respond(
      {
        error: "more workspaces would now be deleted with your account",
        code: "account_deletion_changed",
        preflight: { email: "a@example.com", can_delete: true, blockers: [], workspaces_to_delete: [workspace] },
      },
      409,
    );
    const err = await new ApiClient("https://api.example.test")
      .deleteAccount({ email: "a@example.com", code: "123456", workspace_ids_to_delete: [] })
      .catch((e: unknown) => e);
    expect(parseAccountDeletionChanged((err as ApiError).body)).toMatchObject({
      can_delete: true,
      workspaces_to_delete: [workspace],
      workspaces_to_leave: [],
    });
    expect(parseAccountDeletionChanged({ code: "account_deletion_blocked", blockers: [] })).toBeNull();
  });

  it("returns null for errors that are not deletion blockers", () => {
    expect(parseAccountDeletionBlockers({ error: "invalid or expired code", code: "invalid_code" })).toBeNull();
    expect(parseAccountDeletionBlockers("oops")).toBeNull();
  });
});
