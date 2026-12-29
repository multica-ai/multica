// @vitest-environment node
import { describe, expect, it } from "vitest";
import { PLUGIN_PAGE_ROUTE_SEGMENT, pluginPagePath } from "./plugin-page";

describe("pluginPagePath", () => {
  it("builds a workspace-scoped page URL", () => {
    expect(pluginPagePath("acme", "com.example.hello", "dashboard")).toBe(
      "/acme/plugins/com.example.hello/dashboard",
    );
    expect(PLUGIN_PAGE_ROUTE_SEGMENT).toBe("plugins");
  });

  it("encodes slugs, plugin keys and surface keys", () => {
    expect(pluginPagePath("my team", "com.example/a", "my surface")).toBe(
      "/my%20team/plugins/com.example%2Fa/my%20surface",
    );
  });
});
