// @vitest-environment node
import { describe, expect, it } from "vitest";
import { readGitHubInstallGrant } from "./install-grant";

const token = (payload: unknown) =>
  `${Buffer.from(JSON.stringify(payload)).toString("base64url")}.signature`;

describe("readGitHubInstallGrant", () => {
  it("reads the workspace and the offered accounts from a server grant", () => {
    const grant = {
      workspace_id: "ws-1",
      connection_id: "1700000000-nonce",
      installations: [{ id: 42, login: "acme-org" }],
    };
    expect(readGitHubInstallGrant(token({
      ...grant,
      expires_at: 1_700_000_600,
      installations: [{ id: 42, login: "acme-org", type: "Organization" }],
    }))).toEqual(grant);
  });

  it.each([
    "",
    "not a grant",
    token(null),
    token({ workspace_id: "ws-1", connection_id: "c", installations: [] }),
    token({ workspace_id: "ws-1", connection_id: "c", installations: [{ id: "42", login: "acme-org" }] }),
  ])("ignores a malformed grant: %s", (value) => {
    expect(readGitHubInstallGrant(value)).toBeNull();
  });
});
