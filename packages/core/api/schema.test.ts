// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { z } from "zod";
import { ApiClient, ApiError } from "./client";
import { parseWithFallback } from "./schema";
import { CreateIssueResponseSchema } from "./schemas";

// Helper: stub fetch with a single JSON response. Status defaults to 200.
function stubFetchJson(body: unknown, status = 200) {
  vi.stubGlobal(
    "fetch",
    vi.fn().mockResolvedValue(
      new Response(typeof body === "string" ? body : JSON.stringify(body), {
        status,
        headers: { "Content-Type": "application/json" },
      }),
    ),
  );
}

afterEach(() => {
  vi.unstubAllGlobals();
});

// These tests cover the five failure modes that white-screened the desktop
// app in past incidents. The contract is: a malformed response degrades to
// an empty/safe shape, never throws into React.
describe("ApiClient schema fallback", () => {
  describe("workspace pin responses", () => {
    it("defaults missing or malformed pinned_at to null and falls back on malformed lists", async () => {
      const ws = { id: "ws-1", name: "One", slug: "one", description: null, context: null, settings: {}, repos: [], issue_prefix: "ONE", avatar_url: null, created_at: "2026-01-01", updated_at: "2026-01-01" };
      const client = new ApiClient("https://api.example.test");
      stubFetchJson([ws, { ...ws, id: "ws-2", pinned_at: 123 }]);
      expect((await client.listWorkspaces()).map((item) => item.pinned_at)).toEqual([null, null]);
      stubFetchJson({ invalid: true });
      await expect(client.listWorkspaces()).resolves.toEqual([]);
      stubFetchJson({ pinned_at: 123 });
      await expect(client.setWorkspacePinned("ws-1", true)).resolves.toEqual({ pinned_at: null });
      expect(vi.mocked(fetch).mock.calls[0]?.[1]).toMatchObject({ method: "PUT", body: JSON.stringify({ pinned: true }) });
    });
  });

  describe("VCS repository import", () => {
    it("keeps legacy connections visible without enabling discovery", async () => {
      const connection = {
        id: "conn", workspace_id: "ws", provider: "gitea", instance_url: "https://git.example.test",
        account_login: "alice", webhook_url: "", webhook_path: "/hook", created_at: "2026-11-17T00:00:00Z",
      };
      stubFetchJson({
        connections: [{ ...connection, provider: "new-forge" }, connection],
        configured: true, can_manage: true,
      });
      const response = await new ApiClient("https://api.example.test").listVCSConnections("ws");
      expect(response.connections).toHaveLength(1);
      expect(response.connections[0]).toMatchObject({ ...connection, repository_browse_configured: false });
    });

    it("requests a page from the selected connection and tolerates missing fields", async () => {
      const client = new ApiClient("https://api.example.test");
      const repo = { id: 7, full_name: "org/api", clone_url: "https://git.example.test/org/api.git", private: true, archived: false };
      stubFetchJson({ repositories: [repo, { id: "unknown" }], next_page: 3 });
      await expect(client.listVCSConnectionRepositories("ws", "conn", 2)).resolves.toEqual({
        repositories: [{ ...repo, description: null }], next_page: 3, url_mismatch_count: 0,
      });
      expect(vi.mocked(fetch).mock.calls[0]?.[0]).toBe("https://api.example.test/api/workspaces/ws/vcs/connections/conn/repositories?page=2");

      stubFetchJson({ repositories: [], next_page: 2, url_mismatch_count: 4 });
      await expect(client.listVCSConnectionRepositories("ws", "conn", 1)).resolves.toEqual({
        repositories: [], next_page: 2, url_mismatch_count: 4,
      });

      stubFetchJson({ repositories: [{ id: 7 }], next_page: "bad", url_mismatch_count: -1 });
      await expect(client.listVCSConnectionRepositories("ws", "conn", 1)).resolves.toEqual({
        repositories: [], next_page: null, url_mismatch_count: 0,
      });
    });
  });

  describe("GitHub repository import", () => {
    it("accepts attributed connections alongside legacy rows without a connector name", async () => {
      const installation = { id: "inst-1", workspace_id: "ws-1", account_login: "alice", account_type: "User", account_avatar_url: null, created_at: "2026-11-17T00:00:00Z" };
      stubFetchJson({ installations: [installation, { ...installation, id: "inst-2", account_login: "acme-org", connected_by: "Ada" }], can_manage: false });
      const response = await new ApiClient("https://api.example.test").listGitHubInstallations("ws-1");
      expect(response.installations).toEqual([installation, { ...installation, id: "inst-2", account_login: "acme-org", connected_by: "Ada" }]);
      expect(response.can_manage).toBe(false);
      expect(response.installations.every((row) => row.installation_id === undefined)).toBe(true);
    });

    it("falls back safely when installation or repository responses are malformed", async () => {
      stubFetchJson({ installations: "not-an-array", configured: true });
      const client = new ApiClient("https://api.example.test");
      await expect(client.listGitHubInstallations("ws-1")).resolves.toEqual({
        installations: [],
        configured: false,
        repository_browse_configured: false,
        can_manage: false,
      });

      stubFetchJson({ repositories: [{ id: "wrong-type" }] });
      await expect(
        client.listGitHubInstallationRepositories("ws-1", "installation-1"),
      ).resolves.toEqual({
        repositories: [],
        total_count: 0,
        next_page: null,
      });
    });

    it.each([undefined, "all", "selected", "future-selection", 42])("handles repository selection metadata safely (%s)", async (selection) => {
      stubFetchJson({ repositories: [], total_count: 0, next_page: null, repository_selection: selection });
      const client = new ApiClient("https://api.example.test");
      const response = await client.listGitHubInstallationRepositories("ws-1", "install-1");
      expect(response.repository_selection).toBe(selection === undefined ? undefined : selection === "all" || selection === "selected" ? selection : "unknown");
    });

    it.each([undefined, "desktop-nonce", 42])("accepts missing or malformed connect correlation metadata (%s)", async (connectionID) => {
      stubFetchJson({ configured: true, url: "https://github.com/apps/test/installations/new", connection_id: connectionID });
      const client = new ApiClient("https://api.example.test");
      const response = await client.getGitHubConnectURL("ws-1", { desktop: true });
      expect(response.configured).toBe(true);
      expect(response.connection_id).toBe(typeof connectionID === "string" ? connectionID : undefined);
      expect(vi.mocked(fetch).mock.calls[0]?.[0]).toBe("https://api.example.test/api/workspaces/ws-1/github/connect?desktop=1");
    });

    it("sends the confirmed grant and installation, and tolerates a malformed answer", async () => {
      const client = new ApiClient("https://api.example.test");
      const installation = {
        id: "row-1",
        workspace_id: "ws-1",
        installation_id: 42,
        account_login: "acme-org",
        account_type: "Organization",
        account_avatar_url: null,
        created_at: "2026-01-01T00:00:00Z",
      };
      stubFetchJson(installation);
      await expect(
        client.bindGitHubInstallation("ws-1", { grant: "payload.signature", installation_id: 42 }),
      ).resolves.toEqual(installation);
      const [url, init] = vi.mocked(fetch).mock.calls[0]!;
      expect(url).toBe("https://api.example.test/api/workspaces/ws-1/github/installations");
      expect(init?.method).toBe("POST");
      expect(JSON.parse(String(init?.body))).toEqual({ grant: "payload.signature", installation_id: 42 });

      stubFetchJson({ id: 42 });
      await expect(
        client.bindGitHubInstallation("ws-1", { grant: "payload.signature", installation_id: 42 }),
      ).resolves.toBeNull();
    });

    it("uses the unified GitHub connect endpoint", async () => {
      stubFetchJson({
        configured: true,
        url: "https://github.com/apps/multica/installations/new",
      });
      const client = new ApiClient("https://api.example.test");

      await client.getGitHubConnectURL("ws-1");

      const fetchMock = vi.mocked(fetch);
      expect(fetchMock).toHaveBeenCalledWith(
        "https://api.example.test/api/workspaces/ws-1/github/connect",
        expect.any(Object),
      );
    });
  });

  describe("listTimeline", () => {
    it("falls back to an empty array when the body is null", async () => {
      stubFetchJson(null);
      const client = new ApiClient("https://api.example.test");
      const entries = await client.listTimeline("issue-1");
      expect(entries).toEqual([]);
    });

    it("falls back when the body is not an array", async () => {
      stubFetchJson({ wrong: "shape" });
      const client = new ApiClient("https://api.example.test");
      const entries = await client.listTimeline("issue-1");
      expect(entries).toEqual([]);
    });

    it("accepts a new entry type rather than crashing on enum drift", async () => {
      stubFetchJson([
        {
          type: "future_kind", // not in TS union
          id: "e-1",
          actor_type: "member",
          actor_id: "u-1",
          created_at: "2026-01-01T00:00:00Z",
        },
      ]);
      const client = new ApiClient("https://api.example.test");
      const entries = await client.listTimeline("issue-1");
      expect(entries).toHaveLength(1);
      expect(entries[0]?.type).toBe("future_kind");
    });

    // Forward-compat: when the server adds a new field to an existing
    // shape, `.loose()` lets it pass through unchanged. Without `.loose()`
    // zod 4 strips it, which would silently break a future TS type that
    // adopts the field — see schemas.ts header comment.
    it("preserves unknown fields the schema didn't list", async () => {
      stubFetchJson([
        {
          type: "comment",
          id: "e-1",
          actor_type: "member",
          actor_id: "u-1",
          created_at: "2026-01-01T00:00:00Z",
          // New server-side field not present in TimelineEntrySchema:
          future_field: { nested: "value" },
        },
      ]);
      const client = new ApiClient("https://api.example.test");
      const entries = await client.listTimeline("issue-1");
      const entry = entries[0] as unknown as Record<string, unknown>;
      expect(entry.future_field).toEqual({ nested: "value" });
    });
  });

  describe("listIssues", () => {
    it("falls back to an empty list when the response is malformed", async () => {
      // `issues` having the wrong type triggers the fallback. An object
      // with only unexpected keys would *succeed* parsing now (every
      // declared field has a default) and just pass the extras through
      // via `.loose()`, so we use a wrong-type payload here instead.
      stubFetchJson({ issues: "not-an-array", total: 0 });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listIssues();
      expect(res).toEqual({ issues: [], total: 0 });
    });
  });

  describe("listSkills", () => {
    const baseSkill = {
      id: "skill-1",
      workspace_id: "ws-1",
      name: "review-helper",
      description: "",
      config: {},
      created_by: null,
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
    };
    const skillLabel = {
      id: "label-1",
      workspace_id: "ws-1",
      resource_type: "skill",
      name: "mattpocock",
      color: "#3b82f6",
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
    };

    it("falls back to an empty list when the response is malformed", async () => {
      stubFetchJson({ skills: "not-an-array" });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listSkills();
      expect(res).toEqual([]);
    });

    it.each([{ body: { skills: [] } }, { body: null }, { body: [{ id: "missing-identity" }] }])(
      "rejects malformed skill lists for absence checks while preserving rendering fallback: %j",
      async ({ body }) => {
        stubFetchJson(body);
        const client = new ApiClient("https://api.example.test");
        await expect(client.listSkills()).resolves.toEqual([]);
        stubFetchJson(body);
        await expect(client.listSkills({ requireValidResponse: true })).rejects.toThrow("Invalid skill list response");
      },
    );

    it("does not accept a defaulted 204 response as proof of absence", async () => {
      vi.stubGlobal("fetch", vi.fn().mockImplementation(async () => new Response(null, { status: 204 })));
      const client = new ApiClient("https://api.example.test");
      await expect(client.listSkills()).resolves.toEqual([]);
      await expect(client.listSkills({ requireValidResponse: true })).rejects.toThrow("Invalid skill list response");
    });

    it("accepts a verified empty list and older valid rows for absence checks", async () => {
      const client = new ApiClient("https://api.example.test");
      stubFetchJson([]);
      await expect(client.listSkills({ requireValidResponse: true })).resolves.toEqual([]);
      stubFetchJson([baseSkill]);
      await expect(client.listSkills({ requireValidResponse: true })).resolves.toMatchObject([{ id: "skill-1", name: "review-helper" }]);
    });

    it("treats a missing labels field as an empty array (older backends)", async () => {
      stubFetchJson([baseSkill]);
      const client = new ApiClient("https://api.example.test");
      const res = await client.listSkills();
      expect(res).toHaveLength(1);
      expect(res[0]?.id).toBe("skill-1");
      expect(res[0]?.labels).toEqual([]);
      // List parsing must not invent detail-only fields (GH #2174).
      expect(res[0]).not.toHaveProperty("content");
      expect(res[0]).not.toHaveProperty("files");
    });

    it("keeps a well-formed labels array", async () => {
      stubFetchJson([{ ...baseSkill, labels: [skillLabel] }]);
      const client = new ApiClient("https://api.example.test");
      const res = await client.listSkills();
      expect(res[0]?.labels?.map((l) => l.id)).toEqual(["label-1"]);
      expect(res[0]?.labels?.[0]?.resource_type).toBe("skill");
    });

    it("defaults visibility to the whole workspace when an older server omits it", async () => {
      stubFetchJson([baseSkill]);
      const [skill] = await new ApiClient("https://api.example.test").listSkills();
      expect(skill).toMatchObject({ visibility: "workspace", visible_to: [] });
    });

    it("keeps a member list and reads malformed visibility fields as the defaults", async () => {
      stubFetchJson([
        { ...baseSkill, visibility: "members", visible_to: ["user-2"] },
        { ...baseSkill, id: "skill-2", visibility: "team-only", visible_to: "user-2" },
        { ...baseSkill, id: "skill-3", visibility: null, visible_to: null },
      ]);
      const skills = await new ApiClient("https://api.example.test").listSkills();
      expect(skills.map((s) => [s.id, s.visibility, s.visible_to])).toEqual([
        ["skill-1", "members", ["user-2"]],
        ["skill-2", "workspace", []],
        ["skill-3", "workspace", []],
      ]);
    });

    it("catches malformed labels to [] without dropping the skill", async () => {
      stubFetchJson([{ ...baseSkill, labels: [{ nope: true }] }]);
      const client = new ApiClient("https://api.example.test");
      const res = await client.listSkills();
      expect(res).toHaveLength(1);
      expect(res[0]?.id).toBe("skill-1");
      expect(res[0]?.labels).toEqual([]);
    });
  });

  describe("getSkill / updateSkill", () => {
    const skill = {
      id: "skill-1",
      workspace_id: "ws-1",
      name: "review-helper",
      content: "# Review",
      files: [],
    };

    it("defaults the fields older servers omit", async () => {
      stubFetchJson(skill);
      await expect(new ApiClient("https://api.example.test").getSkill("skill-1")).resolves.toMatchObject({
        id: "skill-1",
        visibility: "workspace",
        visible_to: [],
      });
    });

    it("sends the access change and reads the saved member list back", async () => {
      stubFetchJson({ ...skill, visibility: "members", visible_to: ["user-2"] });
      const saved = await new ApiClient("https://api.example.test").updateSkill("skill-1", {
        visibility: "members",
        visible_to: ["user-2"],
      });
      expect(saved).toMatchObject({ visibility: "members", visible_to: ["user-2"] });
      expect(vi.mocked(fetch).mock.calls[0]?.[1]).toMatchObject({
        method: "PUT",
        body: JSON.stringify({ visibility: "members", visible_to: ["user-2"] }),
      });
    });

    it("fails instead of inventing an id-less skill from a malformed response", async () => {
      const client = new ApiClient("https://api.example.test");
      stubFetchJson({ name: "no-id" });
      await expect(client.getSkill("skill-1")).rejects.toThrow("malformed skill");
      stubFetchJson({ name: "no-id" });
      await expect(client.updateSkill("skill-1", { name: "x" })).rejects.toThrow("malformed skill");
    });
  });

  describe("getIssue", () => {
    // Unlike a list, a single issue has no safe-empty shape, and the bare
    // identifier autolink caches this result for 5 minutes. A malformed 2xx
    // must therefore fail the call instead of becoming a truthy issue with an
    // `undefined` id — and it must fail with something OTHER than an
    // ApiError 404, which `issueIdentifierOptions` maps to "no such issue".
    const validIssue = {
      id: "issue-1",
      workspace_id: "ws-1",
      number: 1,
      identifier: "MUL-1",
      title: "Existing",
      description: null,
      status: "todo",
      priority: "none",
      assignee_type: null,
      assignee_id: null,
      creator_type: "member",
      creator_id: "user-1",
      parent_issue_id: null,
      project_id: null,
      position: 0,
      start_date: null,
      due_date: null,
      created_at: "2025-01-01T00:00:00Z",
      updated_at: "2025-01-01T00:00:00Z",
    };

    it("resolves a well-formed issue, defaulting the fields older servers omit", async () => {
      stubFetchJson({ ...validIssue, unknown_field: "kept" });
      const client = new ApiClient("https://api.example.test");
      const issue = await client.getIssue("MUL-1");
      expect(issue.id).toBe("issue-1");
      expect(issue.stage).toBeNull();
      expect(issue.metadata).toEqual({});
      expect(issue.properties).toEqual({});
    });

    it("rejects a 200 body that is not a usable issue (no truthy issue with an undefined id)", async () => {
      stubFetchJson({ not: "an issue" });
      const client = new ApiClient("https://api.example.test");
      await expect(client.getIssue("MUL-1")).rejects.toThrow();
    });

    it("rejects a 200 body whose required field drifted type", async () => {
      stubFetchJson({ ...validIssue, number: "1" });
      const client = new ApiClient("https://api.example.test");
      await expect(client.getIssue("MUL-1")).rejects.toThrow();
    });

    it("does not disguise a malformed body as a 404", async () => {
      stubFetchJson({ id: "issue-1" });
      const client = new ApiClient("https://api.example.test");
      await expect(client.getIssue("MUL-1")).rejects.not.toBeInstanceOf(
        ApiError,
      );
    });

    it("still surfaces a real 404 as an ApiError so autolink can resolve to null", async () => {
      stubFetchJson({ error: "issue not found" }, 404);
      const client = new ApiClient("https://api.example.test");
      await expect(client.getIssue("TES-1")).rejects.toMatchObject({
        status: 404,
      });
    });
  });

  describe("createIssue", () => {
    // The create modal decides whether to run its label-attach fallback by
    // reading `labels` off the parsed response, and treats a rejection as a
    // failed create (keep the draft, failure toast). So: a valid issue with
    // any labels shape resolves (labels absent → undefined, valid → Label[],
    // malformed → undefined), but a body that isn't a usable issue rejects
    // rather than fabricating a blank "success".
    const validIssue = {
      id: "issue-1",
      workspace_id: "ws-1",
      number: 1,
      identifier: "MUL-1",
      title: "Created",
      description: null,
      status: "todo",
      priority: "none",
      assignee_type: null,
      assignee_id: null,
      creator_type: "member",
      creator_id: "user-1",
      parent_issue_id: null,
      project_id: null,
      position: 0,
      stage: null,
      start_date: null,
      due_date: null,
      metadata: {},
      properties: {},
      created_at: "2025-01-01T00:00:00Z",
      updated_at: "2025-01-01T00:00:00Z",
    };
    const label = {
      id: "label-1",
      workspace_id: "ws-1",
      name: "bug",
      color: "#ef4444",
      created_at: "2025-01-01T00:00:00Z",
      updated_at: "2025-01-01T00:00:00Z",
    };

    it("keeps labels undefined when the backend omits the field (older backend)", async () => {
      stubFetchJson(validIssue, 201);
      const client = new ApiClient("https://api.example.test");
      const issue = await client.createIssue({ title: "Created" });
      expect(issue.id).toBe("issue-1");
      expect(issue.labels).toBeUndefined();
    });

    it.each([true, false, undefined, null, "off"])("validates the create PR override %s without breaking older responses", (value) => {
      const parsed = CreateIssueResponseSchema.parse({ ...validIssue, pr_auto_complete_disabled: value });
      expect(parsed.pr_auto_complete_disabled).toBe(typeof value === "boolean" ? value : undefined);
    });

    it("validates a well-formed labels array", async () => {
      stubFetchJson({ ...validIssue, labels: [label] }, 201);
      const client = new ApiClient("https://api.example.test");
      const issue = await client.createIssue({ title: "Created" });
      expect(issue.labels?.map((l) => l.id)).toEqual(["label-1"]);
    });

    it("degrades a null labels field to undefined so the client falls back", async () => {
      stubFetchJson({ ...validIssue, labels: null }, 201);
      const client = new ApiClient("https://api.example.test");
      const issue = await client.createIssue({ title: "Created" });
      // The issue itself still parses; only the malformed labels degrade.
      expect(issue.id).toBe("issue-1");
      expect(issue.labels).toBeUndefined();
    });

    it("degrades a labels array of the wrong element shape to undefined", async () => {
      stubFetchJson({ ...validIssue, labels: [{ nope: true }] }, 201);
      const client = new ApiClient("https://api.example.test");
      const issue = await client.createIssue({ title: "Created" });
      expect(issue.id).toBe("issue-1");
      expect(issue.labels).toBeUndefined();
    });

    it("rejects when the whole response body is not a usable issue (no fake success)", async () => {
      stubFetchJson({ not: "an issue" }, 201);
      const client = new ApiClient("https://api.example.test");
      await expect(client.createIssue({ title: "Created" })).rejects.toThrow();
    });

    it("rejects when the created issue has an empty id", async () => {
      stubFetchJson({ ...validIssue, id: "" }, 201);
      const client = new ApiClient("https://api.example.test");
      await expect(client.createIssue({ title: "Created" })).rejects.toThrow();
    });

    it("refuses a notification override before either create on a legacy server", async () => {
      const request = { title: "Launch", notify_level: "mute" } as const;
      for (const fromComment of [false, true]) {
        stubFetchJson({});
        const client = new ApiClient("https://api.example.test");
        const create = fromComment
          ? client.createCommentSubIssue("anchor", { mode: "manual", capture_token: "capture", issue: request })
          : client.createIssue(request);
        await expect(create).rejects.toThrow("Update the server");
        expect(fetch).toHaveBeenCalledTimes(1);
        expect(vi.mocked(fetch).mock.calls[0]?.[0]).toBe("https://api.example.test/api/config");
      }
    });

    it("pins notification level reads and writes to the issue workspace", async () => {
      const client = new ApiClient("https://api.example.test");
      for (const level of [undefined, "mute"] as const) {
        stubFetchJson({ notify_level: "mute" });
        await client.issueNotifyLevel("issue-1", level, { workspace: { workspaceId: "ws-1" } });
        expect(vi.mocked(fetch).mock.calls[0]?.[1]?.headers).toMatchObject({
          "X-Workspace-ID": "ws-1", "X-Workspace-Slug": "",
        });
      }
    });

    it("rejects unknown or unconfirmed notification levels", async () => {
      const client = new ApiClient("https://api.example.test");
      stubFetchJson({ notify_level: "unknown" });
      await expect(client.issueNotifyLevel("issue-1")).rejects.toThrow();
      stubFetchJson({ notify_level: "mentions" });
      await expect(client.issueNotifyLevel("issue-1", "mute")).rejects.toThrow();
      stubFetchJson({ notify_level: "default" });
      await expect(client.issueNotifyLevel("issue-1", "default")).resolves.toBe("default");
      expect(vi.mocked(fetch).mock.calls[0]?.[1]).toMatchObject({
        method: "PUT", body: JSON.stringify({ notify_level: "default" }),
      });
    });

    it("fails closed before POST when create properties are unsupported", async () => {
      const fetchMock = vi.fn().mockResolvedValue(
        new Response(JSON.stringify({}), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      );
      vi.stubGlobal("fetch", fetchMock);
      const client = new ApiClient("https://api.example.test");

      await expect(
        client.createIssue({ title: "Created", properties: { "property-1": "value" } }),
      ).rejects.toThrow("does not support atomic custom properties");
      expect(fetchMock).toHaveBeenCalledTimes(1);
      expect(fetchMock.mock.calls[0]?.[0]).toBe("https://api.example.test/api/config");
      expect(fetchMock.mock.calls.some(([, init]) => init?.method === "POST")).toBe(false);
    });

    it("preflights properties and requires the canonical response snapshot", async () => {
      const fetchMock = vi
        .fn()
        .mockResolvedValueOnce(
          new Response(JSON.stringify({ issue_create_properties_supported: true }), {
            status: 200,
            headers: { "Content-Type": "application/json" },
          }),
        )
        .mockResolvedValueOnce(
          new Response(
            JSON.stringify({
              ...validIssue,
              properties: { "property-1": ["first", "second"] },
            }),
            { status: 201, headers: { "Content-Type": "application/json" } },
          ),
        );
      vi.stubGlobal("fetch", fetchMock);
      const client = new ApiClient("https://api.example.test");

      await expect(
        client.createIssue({
          title: "Created",
          properties: { "property-1": ["second", "first", "second"] },
        }),
      ).resolves.toMatchObject({ properties: { "property-1": ["first", "second"] } });
      expect(fetchMock).toHaveBeenCalledTimes(2);
      expect(fetchMock.mock.calls[1]?.[1]).toMatchObject({ method: "POST" });
    });

    it("reports a created identifier when the response property snapshot mismatches", async () => {
      const fetchMock = vi
        .fn()
        .mockResolvedValueOnce(
          new Response(JSON.stringify({ issue_create_properties_supported: true }), {
            status: 200,
            headers: { "Content-Type": "application/json" },
          }),
        )
        .mockResolvedValueOnce(
          new Response(JSON.stringify(validIssue), {
            status: 201,
            headers: { "Content-Type": "application/json" },
          }),
        );
      vi.stubGlobal("fetch", fetchMock);
      const client = new ApiClient("https://api.example.test");

      await expect(
        client.createIssue({ title: "Created", properties: { "property-1": "value" } }),
      ).rejects.toThrow("Issue MUL-1 was created");
    });
  });

  describe("comment source-context sub-issues", () => {
    it("preflights manual sub-issue properties and validates their snapshot", async () => {
      const issue = {
        id: "issue-2",
        workspace_id: "ws-1",
        number: 2,
        identifier: "MUL-2",
        title: "Child",
        description: null,
        status: "todo",
        priority: "none",
        assignee_type: null,
        assignee_id: null,
        creator_type: "member",
        creator_id: "user-1",
        parent_issue_id: "issue-1",
        project_id: null,
        position: 0,
        stage: null,
        start_date: null,
        due_date: null,
        metadata: {},
        properties: { "property-1": true },
        created_at: "2025-01-01T00:00:00Z",
        updated_at: "2025-01-01T00:00:00Z",
      };
      const fetchMock = vi
        .fn()
        .mockResolvedValueOnce(
          new Response(JSON.stringify({ issue_create_properties_supported: true }), {
            status: 200,
            headers: { "Content-Type": "application/json" },
          }),
        )
        .mockResolvedValueOnce(
          new Response(JSON.stringify(issue), {
            status: 201,
            headers: { "Content-Type": "application/json" },
          }),
        );
      vi.stubGlobal("fetch", fetchMock);
      const client = new ApiClient("https://api.example.test");

      await expect(
        client.createCommentSubIssue("comment-1", {
          mode: "manual",
          capture_token: "token",
          issue: { title: "Child", properties: { "property-1": true } },
        }),
      ).resolves.toMatchObject({ id: "issue-2" });
      expect(fetchMock).toHaveBeenCalledTimes(2);
      expect(fetchMock.mock.calls[1]?.[0]).toBe(
        "https://api.example.test/api/comments/comment-1/sub-issues",
      );
    });

    it("uses the dedicated endpoint for agent creation", async () => {
      stubFetchJson({ task_id: "task-1" }, 202);
      const client = new ApiClient("https://api.example.test");
      await expect(client.createCommentSubIssue("comment-1", {
        mode: "agent",
        capture_token: "sha256:digest:issue",
        quick_create: { agent_id: "agent-1", prompt: "new work" },
      })).resolves.toEqual({ task_id: "task-1" });
      expect(fetch).toHaveBeenCalledWith(
        "https://api.example.test/api/comments/comment-1/sub-issues",
        expect.objectContaining({ method: "POST" }),
      );
    });

    it.each([404, 405])("maps server status %s to source_context_server_unsupported", async (status) => {
      stubFetchJson({ error: "not found" }, status);
      const client = new ApiClient("https://api.example.test");
      await expect(client.createCommentSubIssue("comment-1", {
        mode: "agent",
        capture_token: "token",
        quick_create: { agent_id: "agent-1", prompt: "new work" },
      })).rejects.toMatchObject({ body: { code: "source_context_server_unsupported" } });
    });

    it("rejects a malformed source-context retry response", async () => {
      stubFetchJson({ id: 42 }, 202);
      const client = new ApiClient("https://api.example.test");
      await expect(client.retrySourceContextQuickCreate("task-1")).rejects.toThrow(
        "Invalid source-context retry response",
      );
    });
  });

  describe("searchIssues", () => {
    it("falls back to an empty result when the response is malformed", async () => {
      stubFetchJson({ issues: "not-an-array", total: 0 });
      const client = new ApiClient("https://api.example.test");
      const res = await client.searchIssues({ q: "bug" });
      expect(res).toEqual({ issues: [] });
    });

    it("accepts a response without an exact total", async () => {
      stubFetchJson({ issues: [] });
      const client = new ApiClient("https://api.example.test");
      const res = await client.searchIssues({ q: "bug" });
      expect(res).toEqual({ issues: [] });
    });

    it.each([
      [true, true],
      ["yes", undefined],
      [null, undefined],
    ])("reads comments_incomplete %j as %j", async (raw, want) => {
      stubFetchJson({ issues: [], comments_incomplete: raw });
      const client = new ApiClient("https://api.example.test");
      const res = await client.searchIssues({ q: "bug", allow_partial: true });
      expect(res.comments_incomplete).toBe(want);
    });

    it("asks for partial results only when the caller accepts them", async () => {
      const fetchMock = vi.fn(async (_url: string) => Response.json({ issues: [] }));
      vi.stubGlobal("fetch", fetchMock);
      const client = new ApiClient("https://api.example.test");
      await client.searchIssues({ q: "bug" });
      await client.searchIssues({ q: "bug", allow_partial: true });
      const params = fetchMock.mock.calls.map(([url]) => new URL(url).searchParams.get("allow_partial"));
      expect(params).toEqual([null, "true"]);
    });
  });

  describe("searchProjects", () => {
    it("falls back to an empty result when the response is malformed", async () => {
      stubFetchJson({ projects: "not-an-array", total: 0 });
      const client = new ApiClient("https://api.example.test");
      const res = await client.searchProjects({ q: "roadmap" });
      expect(res).toEqual({ projects: [] });
    });

    it("accepts a response without an exact total", async () => {
      stubFetchJson({ projects: [] });
      const client = new ApiClient("https://api.example.test");
      const res = await client.searchProjects({ q: "roadmap" });
      expect(res).toEqual({ projects: [] });
    });
  });

  // Local search index sync applies whatever these return to the local copy,
  // so a malformed body rejects instead of degrading to an empty page.
  describe("search index sync", () => {
    it("sends the workspace slug and parses a snapshot page", async () => {
      const fetchMock = vi.fn().mockResolvedValue(
        new Response(
          JSON.stringify({
            issues: [],
            comments: [{ id: "c1", issue_id: "i1", content: "hi", created_at: "2026-01-01T00:00:00.5Z" }],
            projects: [],
            next_after_number: 200,
            done: false,
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        ),
      );
      vi.stubGlobal("fetch", fetchMock);
      const client = new ApiClient("https://api.example.test");

      const page = await client.getSearchIndexSnapshot({ workspaceSlug: "acme", afterNumber: 0, limit: 200 });

      expect(page.comments).toHaveLength(1);
      expect(page.done).toBe(false);
      const [url, init] = fetchMock.mock.calls[0]!;
      expect(String(url)).toBe("https://api.example.test/api/search-index/snapshot?after_number=0&limit=200");
      expect((init as RequestInit).headers).toMatchObject({ "X-Workspace-Slug": "acme" });
    });

    it("rejects malformed manifest, snapshot, and changes bodies", async () => {
      const client = new ApiClient("https://api.example.test");

      stubFetchJson({ cursor: "", issue_count: 0, comment_count: 0, project_count: 0, text_bytes: 0 });
      await expect(client.getSearchIndexManifest({ workspaceSlug: "acme" })).rejects.toThrow(/Malformed response/);

      stubFetchJson({ issues: "nope", comments: [], projects: [], next_after_number: 0, done: true });
      await expect(client.getSearchIndexSnapshot({ workspaceSlug: "acme", afterNumber: 0 })).rejects.toThrow(
        /Malformed response/,
      );

      stubFetchJson({ issues: [], comments: [], projects: [], cursor: "c2", has_more: false });
      await expect(client.getSearchIndexChanges({ workspaceSlug: "acme", cursor: "c1" })).rejects.toThrow(
        /Malformed response/,
      );
    });

    it("surfaces an expired cursor as a 410 ApiError", async () => {
      stubFetchJson({ error: "search index cursor expired; rebuild the local index" }, 410);
      const client = new ApiClient("https://api.example.test");
      const err = await client.getSearchIndexChanges({ workspaceSlug: "acme", cursor: "c1" }).catch((e) => e);
      expect(err).toBeInstanceOf(ApiError);
      expect((err as ApiError).status).toBe(410);
    });
  });

  describe("listAutopilots", () => {
    const baseAutopilot = {
      id: "ap-1",
      workspace_id: "ws-1",
      title: "Daily triage",
      description: null,
      assignee_id: "agent-1",
      status: "active",
      execution_mode: "run_only",
      issue_title_template: null,
      created_by_type: "member",
      created_by_id: "user-1",
      last_run_at: null,
      created_at: "2026-06-01T00:00:00Z",
      updated_at: "2026-06-01T00:00:00Z",
    };

    it("falls back to an empty list when the response is malformed", async () => {
      stubFetchJson({ autopilots: "not-an-array", total: 1 });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listAutopilots();
      expect(res).toEqual({ autopilots: [], total: 0 });
    });

    it("accepts an old-server row without assignee_type or derived fields", async () => {
      // Pre-MUL-2429 servers omit assignee_type; servers older than the
      // list-derived-fields change omit trigger_kinds/next_run_at/
      // last_run_status. Both must parse, not fall back.
      stubFetchJson({ autopilots: [baseAutopilot], total: 1 });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listAutopilots();
      expect(res.autopilots).toHaveLength(1);
      expect(res.autopilots[0]?.assignee_type).toBe("agent");
      expect(res.autopilots[0]?.trigger_kinds).toBeUndefined();
      expect(res.autopilots[0]?.last_run_status).toBeUndefined();
    });

    it("passes derived fields through and tolerates enum drift", async () => {
      stubFetchJson({
        autopilots: [
          {
            ...baseAutopilot,
            assignee_type: "squad",
            trigger_kinds: ["schedule", "some_future_kind"],
            next_run_at: "2026-06-13T09:00:00Z",
            last_run_status: "some_future_status",
            schedules: [{ cron_expression: "0 9 * * *", timezone: "Asia/Shanghai" }, { cron_expression: "0 1 * * *" }],
          },
        ],
        total: 1,
      });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listAutopilots();
      expect(res.autopilots[0]?.trigger_kinds).toEqual([
        "schedule",
        "some_future_kind",
      ]);
      expect(res.autopilots[0]?.next_run_at).toBe("2026-06-13T09:00:00Z");
      expect(res.autopilots[0]?.last_run_status).toBe("some_future_status");
      expect(res.autopilots[0]?.schedules).toEqual([
        { cron_expression: "0 9 * * *", timezone: "Asia/Shanghai" },
        { cron_expression: "0 1 * * *", timezone: "UTC" },
      ]);
    });

    it("keeps the row when its schedules are malformed", async () => {
      stubFetchJson({ autopilots: [{ ...baseAutopilot, schedules: [{ cron: 5 }] }], total: 1 });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listAutopilots();
      expect(res.autopilots).toHaveLength(1);
      expect(res.autopilots[0]?.schedules).toBeUndefined();
    });
  });

  describe("listDingTalkInstallations", () => {
    it("falls back to a safe empty shape when the response is malformed", async () => {
      // `installations` with the wrong type triggers the fallback; the panel
      // must not white-screen on `configured`/`install_supported`.
      stubFetchJson({ installations: "not-an-array", configured: true });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listDingTalkInstallations("ws-1");
      expect(res).toEqual({ installations: [], configured: false });
    });

    it("tolerates an old-server row and a missing install_supported flag", async () => {
      stubFetchJson({
        installations: [{ id: "dt-1", status: "active" }],
        configured: true,
        // install_supported omitted (predates the flag) -> undefined, not a crash
        future_field: true,
      });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listDingTalkInstallations("ws-1");
      expect(res.installations).toHaveLength(1);
      expect(res.configured).toBe(true);
      expect(res.install_supported).toBeUndefined();
      expect(res.installations[0]?.agent_available).toBeUndefined();
    });

    it("preserves the orphaned-Agent marker from a new server", async () => {
      stubFetchJson({
        installations: [
          { id: "dt-orphan", status: "active", agent_available: false },
        ],
        configured: true,
      });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listDingTalkInstallations("ws-1");
      expect(res.installations[0]?.agent_available).toBe(false);
    });

    it("parses linked DingTalk identities from a new-server row", async () => {
      stubFetchJson({
        installations: [
          {
            id: "dt-1",
            status: "active",
            bound_dingtalk_user_ids: ["staff-1001"],
          },
        ],
        configured: true,
        install_supported: true,
      });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listDingTalkInstallations("ws-1");
      expect(res.installations[0]?.bound_dingtalk_user_ids).toEqual(["staff-1001"]);
    });

    it("defaults missing or malformed linked identities to an empty list", async () => {
      stubFetchJson({
        installations: [
          { id: "dt-old", status: "active" },
          {
            id: "dt-broken",
            status: "active",
            bound_dingtalk_user_ids: "staff-1001",
          },
        ],
        configured: true,
      });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listDingTalkInstallations("ws-1");
      expect(res.installations[0]?.bound_dingtalk_user_ids).toEqual([]);
      expect(res.installations[1]?.bound_dingtalk_user_ids).toEqual([]);
    });
  });

  describe("Telegram integration", () => {
    it("falls back to a safe empty installation list when the response is malformed", async () => {
      stubFetchJson({ installations: "not-an-array", configured: true });
      const client = new ApiClient("https://api.example.test");
      await expect(client.listTelegramInstallations("ws-1")).resolves.toEqual({
        installations: [],
        configured: false,
      });
    });

    it("defaults fields omitted by an older server", async () => {
      stubFetchJson({
        installations: [{ id: "tg-1", status: "active" }],
        configured: true,
      });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listTelegramInstallations("ws-1");
      expect(res.installations[0]).toMatchObject({
        id: "tg-1",
        workspace_id: "",
        agent_id: "",
        bot_id: "",
        bot_username: "",
      });
      expect(res.install_supported).toBeUndefined();
    });

    it("falls back safely when register and redeem responses are malformed", async () => {
      stubFetchJson({ id: 123 });
      const client = new ApiClient("https://api.example.test");
      await expect(
        client.registerTelegramBot("ws-1", "agent-1", { bot_token: "token" }),
      ).resolves.toMatchObject({ id: "", status: "revoked" });

      stubFetchJson({ workspace_id: 123 });
      await expect(client.redeemTelegramBindingToken("bind-token")).resolves.toEqual({
        workspace_id: "",
        installation_id: "",
        telegram_user_id: "",
      });
    });
  });

  describe("linked chat accounts", () => {
    const client = new ApiClient("https://api.example.test");

    it("keeps a link's preview readable when optional fields are missing", async () => {
      stubFetchJson({ channel_user_id: "T-1", workspace_name: "Acme", extra: true });
      await expect(client.previewChannelBinding("wecom", "tok")).resolves.toMatchObject({
        channel_user_id: "T-1",
        channel_user_name: "",
        workspace_name: "Acme",
        agent_name: "",
      });
    });

    it("falls back safely on malformed responses", async () => {
      stubFetchJson({ channel_user_id: 1 });
      await expect(client.previewChannelBinding("slack", "tok")).resolves.toEqual({
        channel_user_id: "",
        channel_user_name: "",
        workspace_name: "",
        agent_name: "",
      });
      stubFetchJson({ bindings: "none" });
      await expect(client.listMyChannelBindings()).resolves.toEqual({ bindings: [] });
    });

    it("keeps an account on a platform this client does not know", async () => {
      stubFetchJson({ bindings: [{ id: "b1", channel_type: "matrix", channel_user_id: "@ada" }] });
      const { bindings } = await client.listMyChannelBindings();
      expect(bindings).toMatchObject([
        { id: "b1", channel_type: "matrix", channel_user_id: "@ada", agent_name: "", bound_at: "" },
      ]);
    });
  });

  describe("listDingTalkGroups", () => {
    it("preserves bot activity metadata for each group relationship", async () => {
      stubFetchJson({
        groups: [
          {
            conversation_id: "cid-platform",
            conversation_title: "Platform",
            bots: [
              {
                installation_id: "inst-1",
                agent_id: "agent-1",
                bot_name: "Release Bot",
                bot_identity_issue: "",
                last_active_at: "2026-08-19T08:00:00Z",
                mention_count: 18,
              },
            ],
          },
        ],
        group_discovery_supported: true,
      });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listDingTalkGroups("ws-1");
      expect(res.groups[0]?.bots[0]).toMatchObject({
        last_active_at: "2026-08-19T08:00:00Z",
        mention_count: 18,
      });
    });

    it("uses an agent-scoped endpoint for Agent detail group visibility", async () => {
      stubFetchJson({ groups: [], group_discovery_supported: true });
      const client = new ApiClient("https://api.example.test");
      await client.listAgentDingTalkGroups("agent-1");
      expect(vi.mocked(fetch)).toHaveBeenCalledWith(
        "https://api.example.test/api/agents/agent-1/dingtalk/groups",
        expect.any(Object),
      );
    });

    it("requests one inactive installation page and can forget an observation", async () => {
      stubFetchJson({ groups: [], group_discovery_supported: true });
      const client = new ApiClient("https://api.example.test");
      await client.listDingTalkGroups("ws-1", {
        activity: "inactive",
        installationId: "inst-1",
        offset: 20,
        limit: 10,
      });
      expect(vi.mocked(fetch)).toHaveBeenLastCalledWith(
        "https://api.example.test/api/workspaces/ws-1/dingtalk/groups?activity=inactive&installation_id=inst-1&offset=20&limit=10",
        expect.any(Object),
      );

      vi.mocked(fetch).mockResolvedValueOnce(new Response(null, { status: 204 }));
      await client.forgetDingTalkGroup("ws-1", "inst-1", "cid/encoded");
      expect(vi.mocked(fetch)).toHaveBeenLastCalledWith(
        "https://api.example.test/api/workspaces/ws-1/dingtalk/installations/inst-1/groups/cid%2Fencoded",
        expect.objectContaining({ method: "DELETE" }),
      );
    });

    it("treats an older backend's missing endpoint as an empty group list", async () => {
      stubFetchJson({ error: "not found" }, 404);
      const client = new ApiClient("https://api.example.test");
      await expect(client.listDingTalkGroups("ws-1")).resolves.toEqual({
        groups: [],
        group_discovery_supported: false,
      });
    });

    it("treats an older backend's admin-only group inventory as unsupported for members", async () => {
      stubFetchJson({ error: "forbidden" }, 403);
      const client = new ApiClient("https://api.example.test");
      await expect(client.listDingTalkGroups("ws-1")).resolves.toEqual({
        groups: [],
        group_discovery_supported: false,
      });
    });

    it("does not hide a real group-list server failure", async () => {
      stubFetchJson({ error: "unavailable" }, 503);
      const client = new ApiClient("https://api.example.test");
      await expect(client.listDingTalkGroups("ws-1")).rejects.toMatchObject({
        status: 503,
      });
    });

    it("falls back to an empty group list when the response is malformed", async () => {
      stubFetchJson({ groups: "not-an-array" });
      const client = new ApiClient("https://api.example.test");
      await expect(client.listDingTalkGroups("ws-1")).resolves.toEqual({
        groups: [],
        group_discovery_supported: false,
      });
    });

    it("defaults additive bot identity fields and isolates a malformed bot list", async () => {
      stubFetchJson({
        groups: [
          {
            conversation_id: "cid-platform",
            conversation_title: "Platform",
            bots: [{ installation_id: "inst-1", agent_id: "agent-1" }],
          },
          {
            conversation_id: "cid-old-server",
            bots: "not-an-array",
          },
        ],
        group_discovery_supported: true,
        future_field: true,
      });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listDingTalkGroups("ws-1");
      expect(res.group_discovery_supported).toBe(true);
      expect(res.groups).toEqual([
        {
          conversation_id: "cid-platform",
          conversation_title: "Platform",
          bots: [
            {
              installation_id: "inst-1",
              agent_id: "agent-1",
              bot_name: "",
              bot_identity_issue: "",
            },
          ],
        },
        {
          conversation_id: "cid-old-server",
          conversation_title: "",
          bots: [],
        },
      ]);
    });
  });

  describe("listWecomInstallations", () => {
    it("falls back to a safe empty shape when the response is malformed", async () => {
      stubFetchJson({ installations: "not-an-array", configured: true });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listWecomInstallations("ws-1");
      expect(res).toEqual({ installations: [], configured: false });
    });

    // The settings tab shows the QR install entry point only when this is
    // exactly true, so the flag has to survive parsing.
    it("keeps both install flags, and treats a missing one as off", async () => {
      stubFetchJson({
        installations: [{ id: "wc-1", status: "active" }],
        configured: true,
        install_supported: true,
        scan_install_supported: true,
        future_field: true,
      });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listWecomInstallations("ws-1");
      expect(res.install_supported).toBe(true);
      expect(res.scan_install_supported).toBe(true);

      // A server that predates the scan flow sends neither, and must not be
      // read as "scanning is available".
      stubFetchJson({ installations: [], configured: true });
      const older = await client.listWecomInstallations("ws-1");
      expect(older.scan_install_supported).toBeUndefined();
      expect(older.scan_install_supported === true).toBe(false);
    });

    // The flag has to be VALIDATED, not merely passed through: this object is
    // loose, so an undeclared key would survive parsing untouched.
    it("does not let a non-boolean scan flag through unvalidated", async () => {
      stubFetchJson({
        installations: [],
        configured: true,
        scan_install_supported: "yes",
      });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listWecomInstallations("ws-1");
      expect(res.scan_install_supported).toBeUndefined();
    });
  });

  describe("getConfig", () => {
    it("preserves an omitted daemon setup target for legacy self-host detection", async () => {
      stubFetchJson({
        daemon_server_url: "https://api.example.com",
        daemon_app_url: "https://app.example.com",
      });
      const config = await new ApiClient("https://api.example.test").getConfig();
      expect(config.daemon_setup_target).toBeUndefined();
      expect(config.daemon_server_url).toBe("https://api.example.com");
      expect(config.daemon_app_url).toBe("https://app.example.com");
    });

    it.each([null, 123, {}, "unexpected", "unknown"])(
      "does not infer Cloud from an unrecognized daemon setup target: %j",
      async (target) => {
        stubFetchJson({
          daemon_setup_target: target,
          daemon_server_url: "https://api.example.com",
          daemon_app_url: "https://app.example.com",
        });
        const config = await new ApiClient("https://api.example.test").getConfig();
        expect(config.daemon_setup_target).toBe("unknown");
      },
    );

    it.each(["cloud", "self_host"])("preserves the confirmed daemon setup target %s", async (target) => {
      stubFetchJson({ cdn_domain: "", daemon_setup_target: target });
      const config = await new ApiClient("https://api.example.test").getConfig();
      expect(config.daemon_setup_target).toBe(target);
    });

    it("drops malformed daemon setup URLs instead of throwing", async () => {
      stubFetchJson({
        cdn_domain: "cdn.example.com",
        allow_signup: true,
        daemon_server_url: { wrong: "shape" },
        daemon_app_url: 123,
        workspace_creation_disabled: false,
        feature_flags: { composio_mcp_apps: true },
      });
      const client = new ApiClient("https://api.example.test");
      const config = await client.getConfig();
      expect(config.cdn_domain).toBe("cdn.example.com");
      expect(config.allow_signup).toBe(true);
      expect(config.daemon_server_url).toBeUndefined();
      expect(config.daemon_app_url).toBeUndefined();
      expect(config.feature_flags?.composio_mcp_apps).toBe(true);
    });

    it.each([
      ["an older server that does not say", {}, false],
      ["a server that says something else", { passkey_sign_in_available: "yes" }, false],
      ["a server that has it on", { passkey_sign_in_available: true }, true],
    ])("offers passkey sign-in only when the server says so: %s", async (_name, body, want) => {
      stubFetchJson({ cdn_domain: "", ...body });
      const config = await new ApiClient("https://api.example.test").getConfig();
      expect(config.passkey_sign_in_available).toBe(want);
    });
  });

  describe("listComments", () => {
    it("returns [] when the response is not an array", async () => {
      stubFetchJson({ wrong: "shape" });
      const client = new ApiClient("https://api.example.test");
      const comments = await client.listComments("issue-1");
      expect(comments).toEqual([]);
    });
  });

  describe("previewCommentTriggers", () => {
    it("returns an empty agent list when the response is malformed", async () => {
      stubFetchJson({ agents: "not-an-array" });
      const client = new ApiClient("https://api.example.test");
      const preview = await client.previewCommentTriggers("issue-1", "hello");
      expect(preview).toEqual({ agents: [] });
    });
  });

  describe("listIssueSubscribers", () => {
    it("returns [] when the response is null", async () => {
      stubFetchJson(null);
      const client = new ApiClient("https://api.example.test");
      const subs = await client.listIssueSubscribers("issue-1");
      expect(subs).toEqual([]);
    });

    const subscriber = (delivery?: unknown) => ({
      issue_id: "issue-1",
      user_type: "member",
      user_id: "user-1",
      reason: "commenter",
      created_at: "2026-01-01T00:00:00Z",
      ...(delivery === undefined ? {} : { delivery }),
    });

    it("keeps each valid delivery tier", async () => {
      stubFetchJson(["all", "key_updates", "delegated"].map(subscriber));
      const client = new ApiClient("https://api.example.test");
      const subs = await client.listIssueSubscribers("issue-1");
      expect(subs.map((s) => s.delivery)).toEqual(["all", "key_updates", "delegated"]);
    });

    it.each([
      { name: "missing", delivery: undefined },
      { name: "unknown", delivery: "muted" },
      { name: "malformed", delivery: 42 },
      { name: "null", delivery: null },
    ])("keeps the row without a tier when delivery is $name", async ({ delivery }) => {
      stubFetchJson([subscriber(delivery)]);
      const client = new ApiClient("https://api.example.test");
      const subs = await client.listIssueSubscribers("issue-1");
      expect(subs).toHaveLength(1);
      expect(subs[0]).toMatchObject({ user_id: "user-1", reason: "commenter" });
      expect(subs[0]!.delivery).toBeUndefined();
    });
  });

  describe("listChildIssues", () => {
    it("returns { issues: [] } when the issues field is missing", async () => {
      stubFetchJson({});
      const client = new ApiClient("https://api.example.test");
      const res = await client.listChildIssues("issue-1");
      expect(res).toEqual({ issues: [] });
    });
  });

  describe("getIssueTree", () => {
    it("parses valid tree payload with lenient optional node defaults", async () => {
      stubFetchJson({
        root_id: "root-1",
        current_id: "cur-1",
        nodes: [
          {
            id: "root-1",
            workspace_id: "ws-1",
            number: 1,
            identifier: "TES-1",
            title: "Root",
            status: "in_progress",
            future_field: "ignored",
          },
        ],
      });
      const client = new ApiClient("https://api.example.test");
      const res = await client.getIssueTree("cur-1");
      expect(res).toMatchObject({
        root_id: "root-1",
        current_id: "cur-1",
        truncated: false,
      });
      expect(res.nodes[0]).toMatchObject({
        id: "root-1",
        identifier: "TES-1",
        parent_issue_id: null,
        priority: "none",
      });
    });

    it("throws on malformed tree response missing root_id or current_id", async () => {
      stubFetchJson({ nodes: [] });
      const client = new ApiClient("https://api.example.test");
      await expect(client.getIssueTree("cur-1")).rejects.toThrow("malformed");
    });
  });

  describe("listIssueDuplicates", () => {
    it("falls back to an empty relation when the body is null", async () => {
      stubFetchJson(null);
      const client = new ApiClient("https://api.example.test");
      const res = await client.listIssueDuplicates("issue-1");
      expect(res).toEqual({ duplicate_of: null, duplicates: [] });
    });

    it("defaults missing fields instead of failing", async () => {
      stubFetchJson({});
      const client = new ApiClient("https://api.example.test");
      const res = await client.listIssueDuplicates("issue-1");
      expect(res).toEqual({ duplicate_of: null, duplicates: [] });
    });
  });

  describe("getChildIssueProgress", () => {
    it("validates the response before query selectors iterate it", async () => {
      stubFetchJson({ progress: "invalid" });
      const client = new ApiClient("https://api.example.test");

      await expect(client.getChildIssueProgress()).resolves.toEqual({
        progress: [],
      });
    });
  });

  describe("listIssuePullRequestSummaries", () => {
    it("drops a malformed row instead of blanking every card's PR chips", async () => {
      stubFetchJson({
        pull_requests: [
          {
            issue_id: "issue-1",
            id: "pr-1",
            repo_owner: "acme",
            repo_name: "widget",
            number: 1,
            state: "merged",
            html_url: "https://github.com/acme/widget/pull/1",
          },
          { issue_id: "issue-1", id: "pr-2", number: "two" },
        ],
      });
      const client = new ApiClient("https://api.example.test");

      await expect(client.listIssuePullRequestSummaries()).resolves.toEqual({
        pull_requests: [
          {
            issue_id: "issue-1",
            id: "pr-1",
            provider: "github",
            repo_owner: "acme",
            repo_name: "widget",
            number: 1,
            title: "",
            state: "merged",
            html_url: "https://github.com/acme/widget/pull/1",
          },
        ],
      });
    });

    it("falls back to no PRs when the list is not an array", async () => {
      stubFetchJson({ pull_requests: "invalid" });
      const client = new ApiClient("https://api.example.test");

      await expect(client.listIssuePullRequestSummaries()).resolves.toEqual({
        pull_requests: [],
      });
    });
  });

  describe("listAutopilotDeliveries", () => {
    it("falls back to an empty list when the body is null", async () => {
      stubFetchJson(null);
      const client = new ApiClient("https://api.example.test");
      const res = await client.listAutopilotDeliveries("ap-1");
      expect(res).toEqual({ deliveries: [], total: 0 });
    });

    it("falls back to an empty list when `deliveries` is not an array", async () => {
      stubFetchJson({ deliveries: "not-an-array", total: 0 });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listAutopilotDeliveries("ap-1");
      expect(res).toEqual({ deliveries: [], total: 0 });
    });

    it("accepts an unknown future status value rather than dropping the row", async () => {
      // Server-side enum drift (e.g. new `quarantined` state). The list
      // must still surface the row; downstream UI code's `default` arm
      // handles unknown values with a generic visual.
      stubFetchJson({
        deliveries: [
          {
            id: "d-1",
            workspace_id: "ws-1",
            autopilot_id: "ap-1",
            trigger_id: "t-1",
            provider: "github",
            event: "pull_request.opened",
            dedupe_key: "abc",
            dedupe_source: "x-github-delivery",
            signature_status: "valid",
            status: "quarantined",
            attempt_count: 1,
            content_type: "application/json",
            response_status: 200,
            autopilot_run_id: null,
            replayed_from_delivery_id: null,
            error: null,
            received_at: "2026-01-01T00:00:00Z",
            last_attempt_at: "2026-01-01T00:00:00Z",
            created_at: "2026-01-01T00:00:00Z",
          },
        ],
        total: 1,
      });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listAutopilotDeliveries("ap-1");
      expect(res.deliveries).toHaveLength(1);
      expect(res.deliveries[0]?.status).toBe("quarantined");
      expect(res.deliveries[0]?.dispatch_attempts).toBe(0);
      expect(res.deliveries[0]?.available_at).toBe("");
    });
  });

  describe("getAutopilotDelivery", () => {
    it("falls back to a placeholder carrying the requested id", async () => {
      stubFetchJson({ wrong: "shape" });
      const client = new ApiClient("https://api.example.test");
      const detail = await client.getAutopilotDelivery("ap-1", "d-1");
      expect(detail.id).toBe("d-1");
      expect(detail.autopilot_id).toBe("ap-1");
    });
  });

  describe("listAgentBuilderSessions", () => {
    it("falls back to no drafts when the response is malformed", async () => {
      stubFetchJson({ unexpected: "shape" });
      const client = new ApiClient("https://api.example.test");
      expect(await client.listAgentBuilderSessions()).toEqual([]);
    });

    // Losing the whole row would lose the conversation. A draft missing its
    // runtime degrades to "let the user pick one" instead.
    it("keeps a draft whose runtime the server omitted", async () => {
      stubFetchJson({
        sessions: [{ session_id: "s-1", title: "Create an agent" }],
      });
      const client = new ApiClient("https://api.example.test");
      const sessions = await client.listAgentBuilderSessions();
      expect(sessions).toHaveLength(1);
      expect(sessions[0]?.session_id).toBe("s-1");
      expect(sessions[0]?.runtime_id).toBe("");
    });

    // An installed desktop build can outrun a self-hosted backend. Without this
    // the Agents page would error instead of simply offering no drafts.
    it("treats a 404 from an older backend as no drafts", async () => {
      stubFetchJson({ error: "not found" }, 404);
      const client = new ApiClient("https://api.example.test");
      expect(await client.listAgentBuilderSessions()).toEqual([]);
    });
  });

  describe("cronPreview", () => {
    it("returns the parsed next runs", async () => {
      stubFetchJson({
        next_runs: ["2026-07-14T01:00:00Z", "2026-07-14T03:00:00Z"],
      });
      const client = new ApiClient("https://api.example.test");
      const res = await client.cronPreview({
        expr: "0 9-21/2 * * *",
        tz: "Asia/Shanghai",
      });
      expect(res).toEqual({
        next_runs: ["2026-07-14T01:00:00Z", "2026-07-14T03:00:00Z"],
      });
    });

    it("URL-encodes the expression and timezone", async () => {
      stubFetchJson({ next_runs: [] });
      const client = new ApiClient("https://api.example.test");
      await client.cronPreview({ expr: "0 9-21/2 * * 2-4", tz: "Asia/Shanghai" });
      const url = String(vi.mocked(fetch).mock.calls[0]?.[0]);
      expect(url).toContain("/api/autopilots/cron-preview?");
      expect(url).toContain("expr=0+9-21%2F2+*+*+2-4");
      expect(url).toContain("tz=Asia%2FShanghai");
    });

    it("returns an empty list verbatim when the expression never fires", async () => {
      stubFetchJson({ next_runs: [] });
      const client = new ApiClient("https://api.example.test");
      const res = await client.cronPreview({ expr: "0 0 30 2 *", tz: "UTC" });
      expect(res).toEqual({ next_runs: [] });
    });

    it("falls back to null when the response is malformed", async () => {
      // null, not [] — the caller must be able to tell "unreadable response"
      // apart from "this expression never fires".
      stubFetchJson({ next_runs: "not-an-array" });
      const client = new ApiClient("https://api.example.test");
      const res = await client.cronPreview({ expr: "0 9 * * *", tz: "UTC" });
      expect(res).toEqual({ next_runs: null });
    });

    it("falls back to null when the field is missing entirely", async () => {
      stubFetchJson({ runs: ["2026-07-14T01:00:00Z"] });
      const client = new ApiClient("https://api.example.test");
      const res = await client.cronPreview({ expr: "0 9 * * *", tz: "UTC" });
      expect(res).toEqual({ next_runs: null });
    });
  });

  describe("cloud billing", () => {
    it("falls back to an empty balance when the response is malformed", async () => {
      stubFetchJson({ balance_micro: "not-a-number" });
      const client = new ApiClient("https://api.example.test");

      await expect(client.getCloudBillingBalance()).resolves.toEqual({
        owner_id: "",
        balance_micro: 0,
        balance_credit: 0,
        updated_at: "",
      });
    });

    it("falls back to an empty transactions page when items are malformed", async () => {
      stubFetchJson({ items: "not-an-array", total: 1, page: 1, page_size: 20 });
      const client = new ApiClient("https://api.example.test");

      await expect(client.listCloudBillingTransactions()).resolves.toEqual({
        items: [],
        total: 0,
        page: 1,
        page_size: 20,
      });
    });

    it("falls back to an empty batches page when items are malformed", async () => {
      stubFetchJson({ items: "not-an-array", total: 1, page: 1, page_size: 20 });
      const client = new ApiClient("https://api.example.test");

      await expect(client.listCloudBillingBatches()).resolves.toEqual({
        items: [],
        total: 0,
        page: 1,
        page_size: 20,
      });
    });

    it("falls back to an empty top-ups page when items are malformed", async () => {
      stubFetchJson({ items: "not-an-array", total: 1, page: 1, page_size: 20 });
      const client = new ApiClient("https://api.example.test");

      await expect(client.listCloudBillingTopups()).resolves.toEqual({
        items: [],
        total: 0,
        page: 1,
        page_size: 20,
      });
    });

    it("falls back to no price tiers when the response is not an array", async () => {
      stubFetchJson({ tiers: [] });
      const client = new ApiClient("https://api.example.test");

      await expect(client.listCloudBillingPriceTiers()).resolves.toEqual([]);
    });

    it("falls back to an empty checkout session when the response is malformed", async () => {
      stubFetchJson({ order_id: 123 });
      const client = new ApiClient("https://api.example.test");

      await expect(
        client.createCloudBillingCheckoutSession({ tier_id: "starter" }),
      ).resolves.toEqual({
        order_id: "",
        session_id: "",
        url: "",
      });
    });

    it("falls back to a pending checkout status when the response is malformed", async () => {
      stubFetchJson({ status: 123 });
      const client = new ApiClient("https://api.example.test");

      await expect(client.getCloudBillingCheckoutSession("cs_test")).resolves.toEqual({
        order_id: "",
        status: "pending",
        amount_cents: 0,
        credits: 0,
        bonus_credits: 0,
        currency: "usd",
        tier_id: "",
      });
    });

    it("falls back to an empty portal URL when the response is malformed", async () => {
      stubFetchJson({ url: 123 });
      const client = new ApiClient("https://api.example.test");

      await expect(client.createCloudBillingPortalSession()).resolves.toEqual({
        url: "",
      });
    });

    it("sends the Checkout idempotency key in the header and body", async () => {
      stubFetchJson(
        {
          request_id: "request-1",
          session_id: "cs_test_1",
          url: "https://checkout.stripe.com/test-session",
        },
        201,
      );
      const client = new ApiClient("https://api.example.test");

      await expect(
        client.createWorkspaceSubscriptionCheckout({
          plan: "business",
          interval: "year",
          idempotencyKey: "checkout-intent-1",
          expectedStorageBytes: 200_000_000_000,
        }),
      ).resolves.toEqual({
        requestId: "request-1",
        sessionId: "cs_test_1",
        url: "https://checkout.stripe.com/test-session",
      });

      const fetchMock = vi.mocked(fetch);
      const init = fetchMock.mock.calls[0]?.[1] as RequestInit & {
        headers: Record<string, string>;
      };
      expect(init.headers["Idempotency-Key"]).toBe("checkout-intent-1");
      expect(JSON.parse(String(init.body))).toEqual({
        plan: "business",
        interval: "year",
        idempotency_key: "checkout-intent-1",
        expected_storage_bytes: 200_000_000_000,
      });
    });

    it("rejects unreadable or non-HTTPS Stripe URLs at the schema boundary", async () => {
      stubFetchJson(
        {
          request_id: "request-1",
          session_id: "cs_test_1",
          url: "javascript:alert(1)",
        },
        201,
      );
      const client = new ApiClient("https://api.example.test");

      await expect(
        client.createWorkspaceSubscriptionCheckout({
          plan: "pro",
          interval: "month",
          idempotencyKey: "checkout-intent-1",
        }),
      ).resolves.toBeNull();

      stubFetchJson({ url: 123 });
      await expect(
        client.createWorkspaceSubscriptionPortal("portal-intent-1"),
      ).resolves.toBeNull();
    });

    it("parses seat reconciliation into camelCase", async () => {
      stubFetchJson({
        workspace_id: "workspace-1",
        action: "restored_high_water",
        version: 8,
      });
      const client = new ApiClient("https://api.example.test");

      await expect(
        client.reconcileWorkspaceSubscriptionSeats(),
      ).resolves.toEqual({
        workspaceId: "workspace-1",
        action: "restored_high_water",
        version: 8,
      });
    });
  });
});

// Direct tests for the helper, decoupled from any specific endpoint —
// guards against an endpoint refactor masking a regression in the helper.
describe("parseWithFallback", () => {
  const opts = { endpoint: "TEST /unit" };

  it("returns parsed data on success", () => {
    const schema = z.object({ id: z.string() });
    const out = parseWithFallback({ id: "x" }, schema, { id: "fallback" }, opts);
    expect(out).toEqual({ id: "x" });
  });

  it("returns the fallback when validation fails", () => {
    const schema = z.object({ id: z.string() });
    const fallback = { id: "fallback" };
    const out = parseWithFallback({ id: 123 }, schema, fallback, opts);
    expect(out).toBe(fallback);
  });

  it("returns the fallback when data is null", () => {
    const schema = z.object({ id: z.string() });
    const fallback = { id: "fallback" };
    const out = parseWithFallback(null, schema, fallback, opts);
    expect(out).toBe(fallback);
  });
});

// Workspace subscription reads carry a specific hazard the wallet schemas do
// not: the fallback for a paid workspace must never be a shape that reads as
// Free. An older/disabled cloud, an upstream 503, or a renamed field has to surface as "unknown"
// so the UI shows "unavailable" instead of quietly downgrading a paying team.
describe("workspace subscription contract", () => {
  const entitlement = {
    workspace_id: "11111111-1111-1111-1111-111111111111",
    plan: "pro",
    status: "active",
    seats: 3,
    limits: {
      autopilot_runs: { mode: "unlimited" },
    },
    current_period_end: "2026-09-01T00:00:00Z",
    snapshot_expires_at: null,
    version: 7,
  };

  it("maps a full summary to camelCase without inventing values", async () => {
    stubFetchJson({
      entitlement,
      billing_interval: "year",
      human_members: 3,
      seat_capacity: {
        purchased: 5,
        used: 3,
        reserved: 2,
        available: 0,
        overcommitted: false,
        version: 11,
        pending_quantity: 3,
        active_purchase: {
          request_id: "22222222-2222-2222-2222-222222222222",
          target_seats: 7,
          status: "processing",
        },
      },
      cancel_at_period_end: true,
      grace_until: "2026-09-08T00:00:00Z",
      has_stripe_customer: true,
      available_actions: {
        checkout: false,
        portal: true,
        purchase_seats: false,
        change_plan: true,
      },
    });
    const client = new ApiClient("https://api.example.test");
    const summary = await client.getWorkspaceSubscriptionSummary();

    expect(summary).not.toBeNull();
    expect(summary?.entitlement.plan).toBe("pro");
    expect(summary?.entitlement.version).toBe(7);
    expect(summary?.billingInterval).toBe("year");
    expect(summary?.humanMembers).toBe(3);
    expect(summary?.seatCapacity?.purchased).toBe(5);
    expect(summary?.seatCapacity?.pendingQuantity).toBe(3);
    expect(summary?.seatCapacity?.used).toBe(3);
    expect(summary?.seatCapacity?.reserved).toBe(2);
    expect(summary?.seatCapacity?.available).toBe(0);
    expect(summary?.seatCapacity?.version).toBe(11);
    expect(summary?.seatCapacity?.activePurchase).toEqual({
      requestId: "22222222-2222-2222-2222-222222222222",
      targetSeats: 7,
      status: "processing",
      expiresAt: null,
    });
    expect(summary?.cancelAtPeriodEnd).toBe(true);
    expect(summary?.graceUntil).toBe("2026-09-08T00:00:00Z");
    expect(summary?.hasStripeCustomer).toBe(true);
    expect(summary?.availableActions).toEqual({
      checkout: false,
      portal: true,
      purchaseSeats: false,
      changePlan: true,
      checkPlanChange: false,
      cancelScheduledPlanChange: false,
      // An older cloud sends no add-on action and no add-on summary.
      purchaseAutopilotRuns: false,
      startTrial: false,
    });
    expect(summary?.autopilotAddon).toBeNull();
    expect(summary?.planChange).toBeNull();
    expect(summary?.scheduledPlanChange).toBeNull();
    expect(summary?.trial).toBeNull();
  });

  it("reads the storage limit when Cloud sends one, and nothing when it is missing or malformed (MUL-9489)", async () => {
    const client = new ApiClient("https://api.example.test");
    const read = async (storage: unknown) => {
      stubFetchJson({
        entitlement: { ...entitlement, limits: { ...entitlement.limits, ...(storage === undefined ? {} : { storage_bytes: storage }) } },
        billing_interval: null,
        human_members: 3,
        seat_capacity: null,
        cancel_at_period_end: false,
        grace_until: null,
        has_stripe_customer: false,
        available_actions: { checkout: true, portal: false, purchase_seats: false, change_plan: false },
      });
      return (await client.getWorkspaceSubscriptionSummary())?.entitlement;
    };

    expect((await read({ mode: "limited", limit: 30_000_000_000 }))?.limits.storageBytes).toEqual({
      mode: "limited",
      limit: 30_000_000_000,
    });
    expect((await read(undefined))?.limits.storageBytes).toBeNull();
    const malformed = await read({ mode: "limited", limit: "lots" });
    expect(malformed?.limits.storageBytes).toBeNull();
    expect(malformed?.plan).toBe("pro");
  });

  it("reads the autopilot add-on action and this month's add-ons", async () => {
    const base = {
      entitlement,
      billing_interval: "month",
      human_members: 3,
      seat_capacity: null,
      cancel_at_period_end: false,
      grace_until: null,
      has_stripe_customer: true,
    };
    stubFetchJson({
      ...base,
      available_actions: {
        checkout: false,
        portal: true,
        purchase_seats: true,
        purchase_autopilot_runs: true,
      },
      autopilot_addon: {
        purchased_runs: 3000,
        period_start: "2026-11-01T00:00:00Z",
        period_end: "2026-12-01T00:00:00Z",
      },
    });
    const client = new ApiClient("https://api.example.test");
    const summary = await client.getWorkspaceSubscriptionSummary();
    expect(summary?.availableActions.purchaseAutopilotRuns).toBe(true);
    expect(summary?.autopilotAddon).toEqual({
      purchasedRuns: 3000,
      periodStart: "2026-11-01T00:00:00Z",
      periodEnd: "2026-12-01T00:00:00Z",
    });

    // Malformed add-on fields never take the summary down: no add-on offered.
    stubFetchJson({
      ...base,
      available_actions: {
        checkout: false,
        portal: true,
        purchase_seats: true,
        purchase_autopilot_runs: "yes",
      },
      autopilot_addon: { purchased_runs: -1 },
    });
    const malformed = await client.getWorkspaceSubscriptionSummary();
    expect(malformed).not.toBeNull();
    expect(malformed?.availableActions.purchaseAutopilotRuns).toBe(false);
    expect(malformed?.autopilotAddon).toBeNull();
  });

  it("reads the trial's autopilot run limit, or none from an older or malformed summary", async () => {
    const client = new ApiClient("https://api.example.test");
    const base = {
      entitlement, billing_interval: null, human_members: 2, seat_capacity: null,
      cancel_at_period_end: false, grace_until: null, has_stripe_customer: false,
      available_actions: { checkout: true, portal: false, purchase_seats: false, start_trial: true },
    };
    for (const [sent, expected] of [[40, 40], [undefined, null], ["many", null], [-1, null]]) {
      stubFetchJson({ ...base, autopilot_trial_runs: sent });
      const summary = await client.getWorkspaceSubscriptionSummary();
      expect(summary).not.toBeNull();
      expect(summary?.autopilotTrialRuns ?? null).toBe(expected);
    }
  });

  it("reads when the counted autopilot usage began, or nothing from an older or malformed summary", async () => {
    const client = new ApiClient("https://api.example.test");
    const base = {
      entitlement, billing_interval: null, human_members: 2, seat_capacity: null,
      cancel_at_period_end: false, grace_until: null, has_stripe_customer: false,
      available_actions: { checkout: true, portal: false, purchase_seats: false },
    };
    const start = "2026-11-10T12:30:00.5Z";
    for (const [sent, expected] of [[start, start], [undefined, null], [7, null]]) {
      stubFetchJson({ ...base, autopilot_period_start: sent });
      const summary = await client.getWorkspaceSubscriptionSummary();
      expect(summary).not.toBeNull();
      expect(summary?.autopilotPeriodStart ?? null).toBe(expected);
    }
  });

  it("reads optional upgrade capacities without invalidating older or malformed summaries", async () => {
    const client = new ApiClient("https://api.example.test");
    const base = {
      entitlement, billing_interval: null, human_members: 2, seat_capacity: null,
      cancel_at_period_end: false, grace_until: null, has_stripe_customer: false,
      available_actions: { checkout: true, portal: false, purchase_seats: false },
    };
    const limits = { seats: 3, pro_bytes: 30, business_bytes: 300, trial_bytes: 200 };
    stubFetchJson({ ...base, storage_upgrade: limits });
    expect((await client.getWorkspaceSubscriptionSummary())?.storageUpgrade).toEqual({
      seats: 3, proBytes: 30, businessBytes: 300, trialBytes: 200,
    });
    for (const upgrade of [undefined, { ...limits, seats: 0 }, { ...limits, pro_bytes: "30" }]) {
      stubFetchJson({ ...base, storage_upgrade: upgrade });
      expect((await client.getWorkspaceSubscriptionSummary())?.storageUpgrade).toBeNull();
    }
  });

  it("reads the start-trial action and starts the trial", async () => {
    const base = {
      entitlement,
      billing_interval: null,
      human_members: 3,
      seat_capacity: null,
      cancel_at_period_end: false,
      grace_until: null,
      has_stripe_customer: false,
    };
    const actions = { checkout: true, portal: false, purchase_seats: false };
    const client = new ApiClient("https://api.example.test");

    stubFetchJson({ ...base, available_actions: { ...actions, start_trial: true } });
    expect((await client.getWorkspaceSubscriptionSummary())?.availableActions.startTrial).toBe(true);
    // An older cloud sends nothing, and a malformed value offers no trial.
    for (const startTrial of [undefined, "yes"]) {
      stubFetchJson({ ...base, available_actions: { ...actions, start_trial: startTrial } });
      const summary = await client.getWorkspaceSubscriptionSummary();
      expect(summary).not.toBeNull();
      expect(summary?.availableActions.startTrial).toBe(false);
    }

    stubFetchJson({
      ...base,
      available_actions: { ...actions, start_trial: false },
      trial: {
        plan: "business",
        state: "active",
        started_at: "2026-12-02T00:00:00Z",
        ends_at: "2026-12-16T00:00:00Z",
      },
    }, 201);
    const started = await client.startWorkspaceTrial();
    expect(started?.trial).toEqual({
      plan: "business",
      state: "active",
      startedAt: "2026-12-02T00:00:00Z",
      endsAt: "2026-12-16T00:00:00Z",
    });
    expect(vi.mocked(fetch)).toHaveBeenLastCalledWith(
      "https://api.example.test/api/cloud-subscriptions/trial",
      expect.objectContaining({ method: "POST" }),
    );

    stubFetchJson({ ...base, available_actions: { ...actions, start_trial: false } }, 201);
    await client.startWorkspaceTrial("member_limit");
    expect(vi.mocked(fetch)).toHaveBeenLastCalledWith(
      "https://api.example.test/api/cloud-subscriptions/trial?trigger_source=member_limit",
      expect.objectContaining({ method: "POST" }),
    );

    stubFetchJson({ error: "this workspace cannot start a trial", code: "trial_unavailable" }, 409);
    const err = await client.startWorkspaceTrial().catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).status).toBe(409);
  });

  it("reads a plan change that still holds the subscription", async () => {
    stubFetchJson({
      entitlement,
      billing_interval: "month",
      human_members: 3,
      seat_capacity: null,
      cancel_at_period_end: false,
      grace_until: null,
      has_stripe_customer: true,
      available_actions: {
        checkout: false,
        portal: true,
        purchase_seats: false,
        change_plan: false,
        check_plan_change: true,
      },
      plan_change: {
        target_plan: "business",
        state: "confirming",
        since: "2026-11-18T08:00:00Z",
      },
    });
    const client = new ApiClient("https://api.example.test");
    const summary = await client.getWorkspaceSubscriptionSummary();

    expect(summary?.availableActions.checkPlanChange).toBe(true);
    expect(summary?.planChange).toEqual({
      targetPlan: "business",
      state: "confirming",
      since: "2026-11-18T08:00:00Z",
    });
  });

  it.each([
    ["an unknown state", { target_plan: "business", state: "settling", since: "2026-11-18T08:00:00Z" }, "confirming"],
    ["a malformed hold", { state: "unresolved" }, null],
  ])("tolerates %s in plan_change", async (_name, planChange, expected) => {
    stubFetchJson({
      entitlement,
      billing_interval: "month",
      human_members: 3,
      seat_capacity: null,
      cancel_at_period_end: false,
      grace_until: null,
      has_stripe_customer: true,
      available_actions: { checkout: false, portal: true, purchase_seats: false },
      plan_change: planChange,
    });
    const client = new ApiClient("https://api.example.test");
    const summary = await client.getWorkspaceSubscriptionSummary();

    expect(summary).not.toBeNull();
    expect(summary?.planChange?.state ?? null).toBe(expected);
  });

  it("reads a no-card trial", async () => {
    stubFetchJson({
      entitlement: {
        ...entitlement,
        plan: "business",
        status: "trialing",
        current_period_end: "2026-12-19T08:00:00Z",
      },
      billing_interval: null,
      human_members: 7,
      seat_capacity: null,
      cancel_at_period_end: false,
      grace_until: null,
      has_stripe_customer: false,
      available_actions: { checkout: true, portal: false, purchase_seats: false },
      trial: {
        plan: "business",
        state: "active",
        started_at: "2026-12-05T08:00:00Z",
        ends_at: "2026-12-19T08:00:00Z",
      },
    });
    const client = new ApiClient("https://api.example.test");
    const summary = await client.getWorkspaceSubscriptionSummary();

    expect(summary?.entitlement.status).toBe("trialing");
    expect(summary?.trial).toEqual({
      plan: "business",
      state: "active",
      startedAt: "2026-12-05T08:00:00Z",
      endsAt: "2026-12-19T08:00:00Z",
    });
  });

  it.each([
    ["absent (an older cloud)", undefined],
    ["an unknown state", { plan: "business", state: "paused", started_at: "2026-12-05T08:00:00Z", ends_at: "2026-12-19T08:00:00Z" }],
    ["an unparseable end", { plan: "business", state: "active", started_at: "2026-12-05T08:00:00Z", ends_at: "soon" }],
    ["a missing plan", { state: "active", started_at: "2026-12-05T08:00:00Z", ends_at: "2026-12-19T08:00:00Z" }],
  ])("reads %s trial as no trial without failing the summary", async (_name, trial) => {
    stubFetchJson({
      entitlement,
      billing_interval: "month",
      human_members: 3,
      seat_capacity: null,
      cancel_at_period_end: false,
      grace_until: null,
      has_stripe_customer: true,
      available_actions: { checkout: false, portal: true, purchase_seats: false },
      ...(trial === undefined ? {} : { trial }),
    });
    const client = new ApiClient("https://api.example.test");
    const summary = await client.getWorkspaceSubscriptionSummary();

    expect(summary).not.toBeNull();
    expect(summary?.trial).toBeNull();
  });

  it("offers no plan switch when cloud does not report change_plan", async () => {
    stubFetchJson({
      entitlement,
      billing_interval: "month",
      human_members: 3,
      seat_capacity: null,
      cancel_at_period_end: false,
      grace_until: null,
      has_stripe_customer: true,
      available_actions: { checkout: false, portal: true, purchase_seats: false },
    });
    const client = new ApiClient("https://api.example.test");
    const summary = await client.getWorkspaceSubscriptionSummary();

    expect(summary?.availableActions.changePlan).toBe(false);
  });

  it("represents canceled subscriptions without current seat capacity", async () => {
    stubFetchJson({
      entitlement: { ...entitlement, plan: "free", status: "canceled" },
      billing_interval: "month",
      human_members: 3,
      seat_capacity: null,
      cancel_at_period_end: false,
      grace_until: null,
      has_stripe_customer: true,
      available_actions: {
        checkout: true,
        portal: true,
        purchase_seats: false,
      },
    });
    const client = new ApiClient("https://api.example.test");
    const summary = await client.getWorkspaceSubscriptionSummary();

    expect(summary?.entitlement.plan).toBe("free");
    expect(summary?.entitlement.status).toBe("canceled");
    expect(summary?.humanMembers).toBe(3);
    expect(summary?.seatCapacity).toBeNull();
    expect(summary?.hasStripeCustomer).toBe(true);
  });

  it("preserves unknown plans and statuses instead of coercing them", async () => {
    stubFetchJson({
      entitlement: { ...entitlement, plan: "business", status: "paused" },
      billing_interval: null,
      human_members: 9,
      seat_capacity: null,
      cancel_at_period_end: false,
      grace_until: null,
      has_stripe_customer: false,
      available_actions: {
        checkout: false,
        portal: false,
        purchase_seats: false,
      },
    });
    const client = new ApiClient("https://api.example.test");
    const summary = await client.getWorkspaceSubscriptionSummary();

    expect(summary?.entitlement.plan).toBe("business");
    expect(summary?.entitlement.status).toBe("paused");
  });

  it("returns null — never a Free-looking shape — for a malformed summary", async () => {
    stubFetchJson({ entitlement: { plan: "pro" }, human_members: "many" });
    const client = new ApiClient("https://api.example.test");
    expect(await client.getWorkspaceSubscriptionSummary()).toBeNull();
  });

  it("throws ApiError for a non-2xx summary so the caller reports unavailable", async () => {
    // An older cloud without the route, a 403, or a 503 never reaches schema
    // parsing: fetch rejects first and a React Query caller sees isError. What
    // matters for both paths is the same — no snapshot is produced, so nothing
    // can be mistaken for a Free workspace.
    for (const status of [403, 404, 503]) {
      stubFetchJson({ error: "unavailable" }, status);
      const client = new ApiClient("https://api.example.test");
      await expect(client.getWorkspaceSubscriptionSummary()).rejects.toThrow();
    }
  });

  it("returns null for a 2xx body that does not match the contract", async () => {
    // The other half of the contract: a response that arrives successfully but
    // does not conform degrades to null rather than throwing into React.
    stubFetchJson({ unexpected: "shape" });
    const client = new ApiClient("https://api.example.test");
    expect(await client.getWorkspaceSubscriptionSummary()).toBeNull();
  });

  it("accepts additive cloud fields on summary and prices", async () => {
    stubFetchJson({
      entitlement: { ...entitlement, trial_ends_at: "2026-10-01T00:00:00Z" },
      billing_interval: "month",
      human_members: 3,
      seat_capacity: null,
      cancel_at_period_end: false,
      grace_until: null,
      has_stripe_customer: true,
      available_actions: {
        checkout: false,
        portal: true,
        purchase_seats: false,
      },
      future_field: { nested: true },
    });
    const client = new ApiClient("https://api.example.test");
    expect(
      (await client.getWorkspaceSubscriptionSummary())?.entitlement.plan,
    ).toBe("pro");
  });

  const planPrices = (monthAmount: number, yearAmount: number) => ({
    month: { currency: "usd", unit_amount: monthAmount, interval: "month", interval_count: 1 },
    year: { currency: "usd", unit_amount: yearAmount, interval: "year", interval_count: 1 },
  });

  it("maps validated per-plan prices and rejects a non-positive amount", async () => {
    stubFetchJson({ pro: planPrices(1500, 14400), business: planPrices(3000, 28800) });
    const client = new ApiClient("https://api.example.test");
    const prices = await client.getWorkspaceSubscriptionPrices();
    expect(prices?.pro.month.unitAmount).toBe(1500);
    expect(prices?.pro.year.interval).toBe("year");
    expect(prices?.business.month.unitAmount).toBe(3000);
    expect(prices?.business.year.unitAmount).toBe(28800);
    // An older cloud sells no add-on pack.
    expect(prices?.autopilotAddon).toBeNull();

    // A zero or missing amount must not be rendered next to a purchase button.
    stubFetchJson({ pro: planPrices(0, 14400), business: planPrices(3000, 28800) });
    expect(await client.getWorkspaceSubscriptionPrices()).toBeNull();
  });

  it("reads the add-on pack price on its own", async () => {
    const client = new ApiClient("https://api.example.test");
    stubFetchJson({
      pro: planPrices(1500, 14400),
      business: planPrices(3000, 28800),
      autopilot_addon: { currency: "usd", unit_amount: 1000, runs_per_pack: 1000 },
    });
    expect((await client.getWorkspaceSubscriptionPrices())?.autopilotAddon).toEqual({
      currency: "usd",
      unitAmount: 1000,
      runsPerPack: 1000,
    });

    // A malformed pack price hides the add-on but keeps the plan prices.
    for (const malformed of [
      { currency: "usd", unit_amount: 0, runs_per_pack: 1000 },
      { currency: "USD", unit_amount: 1000, runs_per_pack: 1000 },
      { currency: "usd", unit_amount: 1000 },
      "1000",
    ]) {
      stubFetchJson({
        pro: planPrices(1500, 14400),
        business: planPrices(3000, 28800),
        autopilot_addon: malformed,
      });
      const prices = await client.getWorkspaceSubscriptionPrices();
      expect(prices?.pro.month.unitAmount).toBe(1500);
      expect(prices?.autopilotAddon).toBeNull();
    }
  });

  it("reads the launch discount on its own", async () => {
    const client = new ApiClient("https://api.example.test");
    const discount = {
      interval: "year",
      percent_off: 20,
      duration: "repeating",
      duration_in_months: 6,
      ends_at: "2031-01-01T00:00:00Z",
    };
    stubFetchJson({ pro: planPrices(1500, 14400), business: planPrices(3000, 28800), launch_discount: discount });
    expect((await client.getWorkspaceSubscriptionPrices())?.launchDiscount).toEqual({
      interval: "year",
      percentOff: 20,
      duration: "repeating",
      durationInMonths: 6,
      endsAt: "2031-01-01T00:00:00Z",
    });

    // None, an older cloud, or one the client cannot describe: no discount
    // shown, plan prices kept.
    for (const launchDiscount of [
      null,
      undefined,
      { ...discount, percent_off: 0 },
      { ...discount, interval: "month" },
      { ...discount, ends_at: "soon" },
      "20%",
    ]) {
      stubFetchJson({
        pro: planPrices(1500, 14400),
        business: planPrices(3000, 28800),
        launch_discount: launchDiscount,
      });
      const prices = await client.getWorkspaceSubscriptionPrices();
      expect(prices?.pro.year.unitAmount).toBe(14400);
      expect(prices?.launchDiscount).toBeNull();
    }
  });

  it("starts an add-on Checkout with the accepted price and reads the session back", async () => {
    const client = new ApiClient("https://api.example.test");
    stubFetchJson({ session_id: "cs_test_1", url: "https://checkout.stripe.com/c/pay/cs_test_1" });
    await expect(
      client.createWorkspaceAutopilotAddonCheckout({
        packs: 3,
        expectedUnitAmount: 1000,
        currency: "usd",
        idempotencyKey: "addon-1",
      }),
    ).resolves.toEqual({ sessionId: "cs_test_1", url: "https://checkout.stripe.com/c/pay/cs_test_1" });
    expect(vi.mocked(fetch)).toHaveBeenLastCalledWith(
      "https://api.example.test/api/cloud-subscriptions/autopilot-addon/checkout-sessions",
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({
          packs: 3,
          expected_unit_amount: 1000,
          currency: "usd",
          idempotency_key: "addon-1",
        }),
      }),
    );
    // A Checkout URL that is not Stripe's HTTPS page is never followed.
    stubFetchJson({ session_id: "cs_test_1", url: "javascript:alert(1)" });
    expect(
      await client.createWorkspaceAutopilotAddonCheckout({
        packs: 1,
        expectedUnitAmount: 1000,
        currency: "usd",
        idempotencyKey: "addon-2",
      }),
    ).toBeNull();

    // An unknown status keeps waiting instead of claiming an outcome.
    for (const [status, expected] of [
      ["paid", "paid"],
      ["expired", "expired"],
      ["complete", "open"],
    ] as const) {
      stubFetchJson({ session_id: "cs_test_1", status, packs: 1, runs: 1000, currency: "usd", amount: 1000 });
      expect((await client.getWorkspaceAutopilotAddonCheckout("cs_test_1"))?.status).toBe(expected);
    }
    expect(vi.mocked(fetch)).toHaveBeenLastCalledWith(
      "https://api.example.test/api/cloud-subscriptions/autopilot-addon/checkout-sessions/cs_test_1",
      expect.anything(),
    );
    stubFetchJson({ session_id: "cs_test_1", status: "paid", packs: 0, runs: 1000, currency: "usd", amount: 1000 });
    expect(await client.getWorkspaceAutopilotAddonCheckout("cs_test_1")).toBeNull();
  });

  it("rejects prices that omit a paid plan or use the retired flat shape", async () => {
    const client = new ApiClient("https://api.example.test");

    stubFetchJson({ pro: planPrices(1500, 14400) });
    expect(await client.getWorkspaceSubscriptionPrices()).toBeNull();

    stubFetchJson(planPrices(1500, 14400));
    expect(await client.getWorkspaceSubscriptionPrices()).toBeNull();
  });

  it("rejects a prices response whose interval does not match its slot", async () => {
    const client = new ApiClient("https://api.example.test");

    // An interval outside the contract.
    stubFetchJson({
      pro: {
        month: { currency: "usd", unit_amount: 1500, interval: "month", interval_count: 1 },
        year: { currency: "usd", unit_amount: 14400, interval: "week", interval_count: 1 },
      },
      business: planPrices(3000, 28800),
    });
    expect(await client.getWorkspaceSubscriptionPrices()).toBeNull();

    // Valid intervals in the wrong slots. Accepting this would let the UI quote
    // a yearly amount as the monthly price.
    stubFetchJson({
      pro: planPrices(1500, 14400),
      business: {
        month: { currency: "usd", unit_amount: 28800, interval: "year", interval_count: 1 },
        year: { currency: "usd", unit_amount: 3000, interval: "month", interval_count: 1 },
      },
    });
    expect(await client.getWorkspaceSubscriptionPrices()).toBeNull();
  });

  it("rejects a prices response whose interval count is not one", async () => {
    stubFetchJson({
      pro: {
        month: { currency: "usd", unit_amount: 1500, interval: "month", interval_count: 3 },
        year: { currency: "usd", unit_amount: 14400, interval: "year", interval_count: 1 },
      },
      business: planPrices(3000, 28800),
    });
    const client = new ApiClient("https://api.example.test");

    expect(await client.getWorkspaceSubscriptionPrices()).toBeNull();
  });

  it("maps plan change previews, including a downgrade credit", async () => {
    stubFetchJson({
      current_plan: "business",
      target_plan: "pro",
      interval: "year",
      seats: 4,
      subscription_version: 7,
      currency: "usd",
      proration_amount: -28800,
      next_invoice_amount: 57600,
      invoice_now: false,
      quoted_at: "2026-11-18T08:00:00Z",
    });
    const client = new ApiClient("https://api.example.test");
    await expect(
      client.previewWorkspacePlanChange({ plan: "pro" }),
    ).resolves.toEqual({
      currentPlan: "business",
      targetPlan: "pro",
      interval: "year",
      seats: 4,
      subscriptionVersion: 7,
      currency: "usd",
      prorationAmount: -28800,
      nextInvoiceAmount: 57600,
      invoiceNow: false,
      quotedAt: "2026-11-18T08:00:00Z",
      effectiveAt: null,
      autopilotRunsLimitAfter: null,
    });
    expect(vi.mocked(fetch)).toHaveBeenLastCalledWith(
      "https://api.example.test/api/cloud-subscriptions/plan-changes/preview",
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({ plan: "pro", accept_period_end: true }),
      }),
    );
  });

  it("quotes, confirms and cancels a downgrade for the end of the period", async () => {
    const client = new ApiClient("https://api.example.test");
    const quote = {
      current_plan: "scale",
      target_plan: "pro",
      interval: "month",
      seats: 2,
      subscription_version: 7,
      currency: "usd",
      proration_amount: 0,
      next_invoice_amount: 3000,
      invoice_now: false,
      quoted_at: "2026-11-18T08:00:00Z",
      effective_at: "2026-12-01T00:00:00Z",
    };
    stubFetchJson(quote);
    const preview = await client.previewWorkspacePlanChange({ plan: "pro" });
    expect(preview?.effectiveAt).toBe("2026-12-01T00:00:00Z");

    stubFetchJson({
      plan: "pro",
      previous_plan: "scale",
      interval: "month",
      seats: 2,
      currency: "usd",
      proration_amount: 0,
      invoice_now: false,
      effective_at: "2026-12-01T00:00:00Z",
    });
    const response = await client.changeWorkspacePlan({
      plan: "pro",
      expectedSubscriptionVersion: 7,
      quotedAt: "2026-11-18T08:00:00Z",
      acceptedProrationAmount: 0,
      currency: "usd",
      idempotencyKey: "plan-change-3",
      effectiveAt: "2026-12-01T00:00:00Z",
    });
    expect(response?.effectiveAt).toBe("2026-12-01T00:00:00Z");
    expect(
      JSON.parse(String(vi.mocked(fetch).mock.lastCall?.[1]?.body)),
    ).toMatchObject({
      accepted_proration_amount: 0,
      effective_at: "2026-12-01T00:00:00Z",
    });

    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(new Response(null, { status: 204 })),
    );
    await expect(
      client.cancelScheduledWorkspacePlanChange(),
    ).resolves.toBeUndefined();
    expect(vi.mocked(fetch)).toHaveBeenLastCalledWith(
      "https://api.example.test/api/cloud-subscriptions/plan-changes/scheduled",
      expect.objectContaining({ method: "DELETE" }),
    );
  });

  it.each([
    [
      "a scheduled change",
      { target_plan: "pro", effective_at: "2026-12-01T00:00:00Z", seats: 30 },
      { targetPlan: "pro", effectiveAt: "2026-12-01T00:00:00Z", seats: 30 },
    ],
    [
      "malformed seats",
      { target_plan: "pro", effective_at: "2026-12-01T00:00:00Z", seats: "many" },
      { targetPlan: "pro", effectiveAt: "2026-12-01T00:00:00Z", seats: null },
    ],
    ["none", null, null],
    ["a malformed date", { target_plan: "pro", effective_at: "soon" }, null],
  ])("reads %s in scheduled_plan_change", async (_name, scheduled, expected) => {
    stubFetchJson({
      entitlement,
      billing_interval: "month",
      human_members: 3,
      seat_capacity: null,
      cancel_at_period_end: false,
      grace_until: null,
      has_stripe_customer: true,
      available_actions: {
        checkout: false,
        portal: true,
        purchase_seats: false,
        change_plan: true,
        cancel_scheduled_plan_change: true,
      },
      scheduled_plan_change: scheduled,
    });
    const summary = await new ApiClient(
      "https://api.example.test",
    ).getWorkspaceSubscriptionSummary();
    expect(summary?.availableActions.cancelScheduledPlanChange).toBe(true);
    expect(summary?.scheduledPlanChange).toEqual(expected);
  });

  it("returns null for a malformed plan change preview", async () => {
    const client = new ApiClient("https://api.example.test");
    const valid = {
      current_plan: "pro",
      target_plan: "business",
      interval: "month",
      seats: 3,
      subscription_version: 7,
      currency: "usd",
      proration_amount: 4500,
      next_invoice_amount: 9000,
      invoice_now: true,
      quoted_at: "2026-11-18T08:00:00Z",
    };

    for (const malformed of [
      { ...valid, target_plan: "enterprise" },
      { ...valid, effective_at: "soon" },
      { ...valid, target_plan: "pro" },
      { ...valid, proration_amount: 45.5 },
      { ...valid, invoice_now: undefined },
      { ...valid, currency: "USD" },
    ]) {
      stubFetchJson(malformed);
      expect(
        await client.previewWorkspacePlanChange({ plan: "business" }),
      ).toBeNull();
    }
  });

  it("confirms a plan change with the accepted quote and idempotency key", async () => {
    stubFetchJson({
      plan: "business",
      previous_plan: "pro",
      interval: "month",
      seats: 3,
      currency: "usd",
      proration_amount: 4500,
      invoice_now: true,
    });
    const client = new ApiClient("https://api.example.test");
    await expect(
      client.changeWorkspacePlan({
        plan: "business",
        expectedSubscriptionVersion: 7,
        quotedAt: "2026-11-18T08:00:00Z",
        acceptedProrationAmount: 4500,
        currency: "usd",
        idempotencyKey: "plan-change-1",
        effectiveAt: null,
      }),
    ).resolves.toEqual({
      plan: "business",
      previousPlan: "pro",
      interval: "month",
      seats: 3,
      currency: "usd",
      prorationAmount: 4500,
      invoiceNow: true,
      effectiveAt: null,
    });
    expect(vi.mocked(fetch)).toHaveBeenLastCalledWith(
      "https://api.example.test/api/cloud-subscriptions/plan-changes",
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({
          plan: "business",
          expected_subscription_version: 7,
          quoted_at: "2026-11-18T08:00:00Z",
          accepted_proration_amount: 4500,
          currency: "usd",
          idempotency_key: "plan-change-1",
        }),
        headers: expect.objectContaining({ "Idempotency-Key": "plan-change-1" }),
      }),
    );

    stubFetchJson({ plan: "free", previous_plan: "pro" });
    await expect(
      client.changeWorkspacePlan({
        plan: "business",
        expectedSubscriptionVersion: 7,
        quotedAt: "2026-11-18T08:00:00Z",
        acceptedProrationAmount: 4500,
        currency: "usd",
        idempotencyKey: "plan-change-2",
        effectiveAt: null,
      }),
    ).resolves.toBeNull();
  });

  it("maps seat purchase previews and confirmations without trusting client totals", async () => {
    stubFetchJson({
      current_seats: 5,
      additional_seats: 2,
      resulting_seats: 7,
      purchase_version: 9,
      currency: "usd",
      proration_amount: 425,
      next_invoice_amount: 14000,
      quoted_at: "2026-08-21T06:00:00Z",
    });
    const client = new ApiClient("https://api.example.test");
    await expect(
      client.previewWorkspaceSeatPurchase({ additionalSeats: 2 }),
    ).resolves.toEqual({
      currentSeats: 5,
      additionalSeats: 2,
      resultingSeats: 7,
      purchaseVersion: 9,
      currency: "usd",
      prorationAmount: 425,
      nextInvoiceAmount: 14000,
      quotedAt: "2026-08-21T06:00:00Z",
    });
    expect(vi.mocked(fetch)).toHaveBeenLastCalledWith(
      "https://api.example.test/api/cloud-subscriptions/seats/purchase-preview",
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({ additional_seats: 2 }),
      }),
    );

    stubFetchJson({
      request_id: "33333333-3333-3333-3333-333333333333",
      current_seats: 5,
      additional_seats: 2,
      resulting_seats: 7,
      currency: "usd",
      proration_amount: 425,
      next_invoice_amount: 14000,
      status: "submitted",
    }, 202);
    await expect(
      client.purchaseWorkspaceSeats({
        additionalSeats: 2,
        expectedCurrentSeats: 5,
        expectedPurchaseVersion: 9,
        acceptedProrationAmount: 425,
        currency: "usd",
        idempotencyKey: "seat-request-1",
      }),
    ).resolves.toMatchObject({ resultingSeats: 7, status: "submitted" });
    expect(vi.mocked(fetch)).toHaveBeenLastCalledWith(
      "https://api.example.test/api/cloud-subscriptions/seats/purchases",
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({
          additional_seats: 2,
          expected_current_seats: 5,
          expected_purchase_version: 9,
          accepted_proration_amount: 425,
          currency: "usd",
          idempotency_key: "seat-request-1",
        }),
        headers: expect.objectContaining({ "Idempotency-Key": "seat-request-1" }),
      }),
    );
  });
});

describe("dashboard history limit (MUL-9490)", () => {
  const planPrices = (monthAmount: number, yearAmount: number) => ({
    month: { currency: "usd", unit_amount: monthAmount, interval: "month", interval_count: 1 },
    year: { currency: "usd", unit_amount: yearAmount, interval: "year", interval_count: 1 },
  });
  const prices = { pro: planPrices(1500, 14400), business: planPrices(3000, 28800) };

  it("reads plan limits from prices, and drops them alone when malformed", async () => {
    const client = new ApiClient("https://api.example.test");
    stubFetchJson({
      ...prices,
      plan_limits: {
        free: { dashboard_history_days: 30 },
        pro: { dashboard_history_days: 90 },
        business: { dashboard_history_days: 365 },
      },
    });
    expect((await client.getWorkspaceSubscriptionPrices())?.planLimits).toEqual({
      free: { dashboardHistoryDays: 30 },
      pro: { dashboardHistoryDays: 90 },
      business: { dashboardHistoryDays: 365 },
    });

    // An older Cloud sends none; the prices themselves stay usable.
    stubFetchJson(prices);
    const older = await client.getWorkspaceSubscriptionPrices();
    expect(older?.pro.month.unitAmount).toBe(1500);
    expect(older?.planLimits).toBeNull();

    // A malformed block, or a missing plan, reads as no plan limits.
    for (const planLimits of [
      "30",
      { free: { dashboard_history_days: 30 }, pro: { dashboard_history_days: 90 } },
    ]) {
      stubFetchJson({ ...prices, plan_limits: planLimits });
      const parsed = await client.getWorkspaceSubscriptionPrices();
      expect(parsed?.business.month.unitAmount).toBe(3000);
      expect(parsed?.planLimits).toBeNull();
    }

    // A malformed day count is unknown for that plan only.
    stubFetchJson({
      ...prices,
      plan_limits: {
        free: { dashboard_history_days: "30" },
        pro: { dashboard_history_days: 0 },
        business: { dashboard_history_days: 365 },
      },
    });
    expect((await client.getWorkspaceSubscriptionPrices())?.planLimits).toEqual({
      free: { dashboardHistoryDays: null },
      pro: { dashboardHistoryDays: null },
      business: { dashboardHistoryDays: 365 },
    });
  });

  it("reads the features limit and treats a missing or malformed one as none", async () => {
    const client = new ApiClient("https://api.example.test");
    const ws = "11111111-1111-1111-1111-111111111111";
    stubFetchJson({ features: {}, limits: { dashboard_history_days: 30 } });
    expect((await client.getWorkspaceFeatures(ws)).limits).toEqual({ dashboardHistoryDays: 30 });

    for (const body of [
      { features: {} },
      { features: {}, limits: null },
      { features: {}, limits: { dashboard_history_days: null } },
      { features: {}, limits: { dashboard_history_days: "30" } },
      { features: {}, limits: { dashboard_history_days: -1 } },
      { features: {}, limits: [] },
    ]) {
      stubFetchJson(body);
      expect((await client.getWorkspaceFeatures(ws)).limits).toEqual({ dashboardHistoryDays: null });
    }
  });

  it("reads the entitlement's history range when Cloud sends it", async () => {
    const client = new ApiClient("https://api.example.test");
    const summary = (limits: Record<string, unknown>) => ({
      entitlement: {
        workspace_id: "11111111-1111-1111-1111-111111111111",
        plan: "free",
        status: "active",
        seats: 1,
        limits: { autopilot_runs: { mode: "limited", limit: 200 }, ...limits },
        current_period_end: null,
        snapshot_expires_at: null,
        version: 1,
      },
      billing_interval: null,
      human_members: 1,
      seat_capacity: null,
      cancel_at_period_end: false,
      grace_until: null,
      has_stripe_customer: false,
      available_actions: { checkout: true, portal: false, purchase_seats: false },
    });
    stubFetchJson(summary({ dashboard_history_days: { mode: "limited", limit: 30 } }));
    expect((await client.getWorkspaceSubscriptionSummary())?.entitlement.limits.dashboardHistoryDays).toEqual({
      mode: "limited",
      limit: 30,
    });
    stubFetchJson(summary({}));
    const older = await client.getWorkspaceSubscriptionSummary();
    expect(older?.entitlement.limits.autopilotRuns).toEqual({ mode: "limited", limit: 200 });
    expect(older?.entitlement.limits.dashboardHistoryDays).toBeNull();
    stubFetchJson(summary({ dashboard_history_days: { mode: "limited", limit: "30" } }));
    expect((await client.getWorkspaceSubscriptionSummary())?.entitlement.limits.dashboardHistoryDays).toBeNull();
  });

  it("reports the limit header every dashboard endpoint was served under", async () => {
    const client = new ApiClient("https://api.example.test");
    const calls = [
      client.getDashboardUsageDaily.bind(client),
      client.getDashboardUsageByAgent.bind(client),
      client.getDashboardAgentRunTime.bind(client),
      client.getDashboardRunTimeDaily.bind(client),
      client.getDashboardFailuresDaily.bind(client),
      client.getDashboardFailuresByAgent.bind(client),
    ];
    for (const call of calls) {
      for (const [header, want] of [
        ["30", 30],
        [null, null],
        ["", null],
        ["abc", null],
        ["0", null],
        ["-5", null],
      ] as const) {
        const headers: Record<string, string> = { "Content-Type": "application/json" };
        if (header !== null) headers["X-Dashboard-History-Limit-Days"] = header;
        const fetchMock = vi.fn().mockResolvedValue(new Response("[]", { status: 200, headers }));
        vi.stubGlobal("fetch", fetchMock);
        const seen: (number | null)[] = [];
        const rows = await call({ days: 371, tz: "UTC", onHistoryLimit: (v) => seen.push(v) });
        expect(rows).toEqual([]);
        expect(seen).toEqual([want]);
        expect(String(fetchMock.mock.calls[0]?.[0])).toContain("days=371");
      }
    }
  });
});

describe("Scale plan schema compatibility (MUL-11768)", () => {
  const planPrices = (monthAmount: number, yearAmount: number) => ({
    month: { currency: "usd", unit_amount: monthAmount, interval: "month", interval_count: 1 },
    year: { currency: "usd", unit_amount: yearAmount, interval: "year", interval_count: 1 },
  });

  it("parses Scale prices and plan_limits.scale when present and stays compatible when absent", async () => {
    const client = new ApiClient("https://api.example.test");
    const base = { pro: planPrices(1500, 14400), business: planPrices(3000, 28800) };

    stubFetchJson({
      ...base,
      scale: planPrices(18000, 144000),
      plan_limits: {
        free: { dashboard_history_days: 30 },
        pro: { dashboard_history_days: 90 },
        business: { dashboard_history_days: 365 },
        scale: {
          dashboard_history_days: 365,
          autopilot_runs: 10000,
          app_tool_calls: 5000,
          storage_bytes: 500000000000,
        },
      },
    });
    const withScale = await client.getWorkspaceSubscriptionPrices();
    expect(withScale?.scale?.year.unitAmount).toBe(144000);
    expect(withScale?.scale?.month.unitAmount).toBe(18000);
    expect(withScale?.planLimits?.scale).toEqual({
      dashboardHistoryDays: 365,
      autopilotRuns: 10000,
      appToolCalls: 5000,
      storageBytes: 500000000000,
    });

    // Cloud before Scale Stripe prices are configured omits scale.
    stubFetchJson(base);
    const withoutScale = await client.getWorkspaceSubscriptionPrices();
    expect(withoutScale?.scale).toBeNull();
    expect(withoutScale?.pro.year.unitAmount).toBe(14400);
  });

  it("parses Scale summary with null seat_capacity and optional storage_upgrade.scale_bytes", async () => {
    const client = new ApiClient("https://api.example.test");
    stubFetchJson({
      entitlement: {
        workspace_id: "11111111-1111-1111-1111-111111111111",
        plan: "scale",
        status: "active",
        seats: 1,
        limits: {
          autopilot_runs: { mode: "limited", limit: 10000 },
          storage_bytes: { mode: "limited", limit: 500000000000 },
          dashboard_history_days: { mode: "limited", limit: 365 },
          app_tool_calls: { mode: "limited", limit: 5000 },
        },
        current_period_end: "2027-12-21T00:00:00Z",
        snapshot_expires_at: "2026-12-22T00:00:00Z",
        version: 4,
      },
      billing_interval: "year",
      human_members: 10,
      seat_capacity: null,
      cancel_at_period_end: false,
      grace_until: null,
      has_stripe_customer: true,
      storage_upgrade: {
        seats: 10,
        pro_bytes: 100000000000,
        business_bytes: 1000000000000,
        scale_bytes: 500000000000,
        trial_bytes: null,
      },
      available_actions: {
        checkout: false,
        portal: true,
        purchase_seats: false,
        change_plan: true,
        purchase_autopilot_runs: true,
      },
    });
    const summary = await client.getWorkspaceSubscriptionSummary();
    expect(summary?.entitlement.plan).toBe("scale");
    expect(summary?.seatCapacity).toBeNull();
    expect(summary?.availableActions.purchaseSeats).toBe(false);
    expect(summary?.availableActions.changePlan).toBe(true);
    expect(summary?.availableActions.purchaseAutopilotRuns).toBe(true);
    expect(summary?.storageUpgrade?.scaleBytes).toBe(500000000000);
  });
});
