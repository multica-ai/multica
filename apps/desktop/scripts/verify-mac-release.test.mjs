// @vitest-environment node
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it, vi } from "vitest";

import { verifyMacRelease } from "./verify-mac-release.mjs";

const fixtureRoots = [];
const context = (publish = "always", platform = "darwin") => {
  const appOutDir = mkdtempSync(join(tmpdir(), "multica mac release "));
  fixtureRoots.push(appOutDir);
  const resources = join(appOutDir, "Multica.app", "Contents", "Resources");
  mkdirSync(resources, { recursive: true });
  writeFileSync(join(resources, "app-update.yml"), "provider: github\nowner: multica-ai\nrepo: multica\n");
  return {
    appOutDir,
    electronPlatformName: platform,
    packager: { info: { options: { publish } }, appInfo: { productFilename: "Multica" } },
  };
};
afterEach(() => {
  for (const root of fixtureRoots.splice(0)) rmSync(root, { recursive: true, force: true });
});

describe("macOS release validation before upload", () => {
  it("loads through electron-builder's actual hook resolver", async () => {
    const require = createRequire(import.meta.url);
    const { resolveFunction } = createRequire(require.resolve("electron-builder"))("app-builder-lib/out/util/resolve");
    const hook = await resolveFunction("module", new URL("./verify-mac-release.mjs", import.meta.url).pathname, "afterSign");
    const execute = vi.fn();
    hook(context(), execute);
    expect(execute).toHaveBeenCalledTimes(2);
  });

  it.each(["always", "onTag", "onTagOrDraft"])("assesses the notarized app when publishing with %s", (policy) => {
    const ctx = context(policy);
    const app = join(ctx.appOutDir, "Multica.app");
    const execute = vi.fn();
    verifyMacRelease(ctx, execute);
    expect(execute.mock.calls.map(([command, args]) => [command, args])).toEqual([
      ["spctl", ["--assess", "--type", "execute", "--verbose", app]],
      ["xcrun", ["stapler", "validate", app]],
    ]);
    expect(execute.mock.calls.every(([, , options]) => options.timeout === 60_000)).toBe(true);
  });

  it.each(["missing", "empty", "directory"])("stops publication with %s updater configuration", (state) => {
    const ctx = context();
    const config = join(ctx.appOutDir, "Multica.app", "Contents", "Resources", "app-update.yml");
    rmSync(config);
    if (state === "empty") writeFileSync(config, " \n");
    if (state === "directory") mkdirSync(config);
    const execute = vi.fn();
    expect(() => verifyMacRelease(ctx, execute)).toThrow(/app-update\.yml/);
    expect(execute).not.toHaveBeenCalled();
  });

  it.each(["spctl", "xcrun"])("stops publication when %s fails", (failing) => {
    const execute = vi.fn((command) => { if (command === failing) throw new Error("validation failed"); });
    expect(() => verifyMacRelease(context(), execute)).toThrow("validation failed");
    if (failing === "spctl") expect(execute).toHaveBeenCalledTimes(1);
  });

  it("keeps unsigned local builds and other platforms unchanged without updater configuration", () => {
    const execute = vi.fn();
    const contexts = [
      ...["never", ""].map((policy) => context(policy)),
      ...["win32", "linux"].map((platform) => context("always", platform)),
    ];
    for (const ctx of contexts) {
      rmSync(join(ctx.appOutDir, "Multica.app"), { recursive: true });
      verifyMacRelease(ctx, execute);
    }
    expect(execute).not.toHaveBeenCalled();
  });
});
