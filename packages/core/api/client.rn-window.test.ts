// @vitest-environment node
import { describe, expect, it, vi } from "vitest";

describe("ApiClient module load on React Native", () => {
  it("does not throw when window exists without addEventListener", async () => {
    vi.stubGlobal("window", {});
    await expect(import("./client")).resolves.toBeDefined();
  });
});
