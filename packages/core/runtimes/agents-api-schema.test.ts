// @vitest-environment node
import { describe, expect, it } from "vitest";
import { parseAgentsApiCatalog, parseAgentsApiConnection, LIMIT_BOUNDS } from "./agents-api-schema";

describe("Agents API response boundary", () => {
  it("allows up to a thousand concurrent runs", () => {
    expect(LIMIT_BOUNDS.maxConcurrency).toBe(1000);
    expect(
      parseAgentsApiConnection({ available: true, max_concurrency: 1000 })
        .maxConcurrency,
    ).toBe(1000);
  });
  it("keeps token environment injection opt-in", () => {
    expect(parseAgentsApiConnection({ available: true }).passTokenViaEnvironment).toBe(false);
    expect(
      parseAgentsApiConnection({
        available: true,
        pass_token_via_environment: true,
      }),
    ).toMatchObject({ passTokenViaEnvironment: true });
  });

  it("omits credentials and foreign provider settings from parsed responses", () => {
    const connection = parseAgentsApiConnection({
      token: "private", qoder_token: "foreign", github_tokens: ["secret"],
      pass_token_via_environment: "true",
    });
    expect(connection.passTokenViaEnvironment).toBe(false);
    for (const key of ["token", "qoder_token", "github_tokens", "repositories"]) {
      expect(connection).not.toHaveProperty(key);
    }
    expect(parseAgentsApiCatalog({ items: [{ id: "env", name: "Dev", token: "secret" }] }))
      .toEqual([{ id: "env", name: "Dev" }]);
  });
});
