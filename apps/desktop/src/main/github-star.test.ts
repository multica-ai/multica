// @vitest-environment node
import { describe, expect, it, vi } from "vitest";

vi.mock("electron", () => ({
  ipcMain: {
    handle: vi.fn(),
  },
}));

import {
  buildNonInteractiveGhEnv,
  createGithubStarService,
  MULTICA_GITHUB_HOST,
  MULTICA_GITHUB_REPO,
  type ExecGhFn,
} from "./github-star";

describe("buildNonInteractiveGhEnv", () => {
  it("sets non-interactive gh variables without clobbering explicit GH_TELEMETRY", () => {
    const env = buildNonInteractiveGhEnv({ PATH: "/usr/bin" });
    expect(env.GH_PROMPT_DISABLED).toBe("1");
    expect(env.GH_NO_UPDATE_NOTIFIER).toBe("1");
    expect(env.GH_SPINNER_DISABLED).toBe("1");
    expect(env.GH_PAGER).toBe("");
    expect(env.GH_TELEMETRY).toBe("false");

    const custom = buildNonInteractiveGhEnv({ PATH: "/usr/bin", GH_TELEMETRY: "true" });
    expect(custom.GH_TELEMETRY).toBe("true");
  });
});

describe("createGithubStarService", () => {
  it("pins --hostname github.com, reports starred on HTTP 204, and caches for 10 minutes", async () => {
    let clock = 1_000_000;
    const exec = vi.fn<ExecGhFn>().mockResolvedValue({
      stdout: "HTTP/2.0 204 No Content\r\n",
      stderr: "",
    });
    const service = createGithubStarService({
      exec,
      env: () => ({ PATH: "/usr/bin", GH_HOST: "ghe.internal.example" }),
      now: () => clock,
    });

    await expect(service.check()).resolves.toEqual({ status: "starred" });
    expect(exec).toHaveBeenCalledTimes(1);
    expect(exec).toHaveBeenCalledWith(
      "gh",
      ["api", "--hostname", MULTICA_GITHUB_HOST, "--include", `user/starred/${MULTICA_GITHUB_REPO}`],
      expect.objectContaining({ timeout: 15_000, windowsHide: true }),
    );

    clock += 5 * 60_000;
    await expect(service.check()).resolves.toEqual({ status: "starred" });
    expect(exec).toHaveBeenCalledTimes(1);

    clock += 6 * 60_000;
    await expect(service.check()).resolves.toEqual({ status: "starred" });
    expect(exec).toHaveBeenCalledTimes(2);
  });

  it("reports not_starred only on confirmed HTTP 404", async () => {
    const err = Object.assign(new Error("gh: Not Found (HTTP 404)"), {
      stderr: "HTTP/2.0 404 Not Found",
    });
    const exec = vi.fn<ExecGhFn>().mockRejectedValue(err);
    const service = createGithubStarService({ exec });

    await expect(service.check()).resolves.toEqual({ status: "not_starred" });
  });

  it("reports unavailable on 403 bot/installation tokens, 401, or ENOENT", async () => {
    for (const err of [
      Object.assign(new Error("gh: Resource not accessible by integration (HTTP 403)"), {}),
      Object.assign(new Error("gh: Bad credentials (HTTP 401)"), {}),
      Object.assign(new Error("spawn gh ENOENT"), { code: "ENOENT" }),
    ]) {
      const exec = vi.fn<ExecGhFn>().mockRejectedValue(err);
      const service = createGithubStarService({ exec, platform: "darwin" });
      await expect(service.check()).resolves.toEqual({ status: "unavailable" });
    }
  });

  it("deduplicates concurrent check calls", async () => {
    let resolve!: (v: { stdout: string; stderr: string }) => void;
    const exec = vi.fn<ExecGhFn>().mockReturnValue(
      new Promise((r) => {
        resolve = r;
      }),
    );
    const service = createGithubStarService({ exec });

    const p1 = service.check();
    const p2 = service.check();
    resolve({ stdout: "HTTP/2.0 204 No Content\r\n", stderr: "" });

    await expect(Promise.all([p1, p2])).resolves.toEqual([
      { status: "starred" },
      { status: "starred" },
    ]);
    expect(exec).toHaveBeenCalledTimes(1);
  });

  it("prevents a stale in-flight check from clobbering a completed star", async () => {
    let rejectCheck!: (err: unknown) => void;
    const exec = vi.fn<ExecGhFn>((_file, args) => {
      if (args.includes("PUT")) {
        return Promise.resolve({ stdout: "", stderr: "" });
      }
      return new Promise((_, rej) => {
        rejectCheck = rej;
      });
    });
    const service = createGithubStarService({ exec });

    const pendingCheck = service.check();
    await expect(service.star()).resolves.toEqual({ ok: true });
    rejectCheck(new Error("gh: Not Found (HTTP 404)"));

    await expect(pendingCheck).resolves.toEqual({ status: "starred" });
    await expect(service.check()).resolves.toEqual({ status: "starred" });
  });

  it("uses WSL consistently for both check and star on Windows when host gh is ENOENT", async () => {
    const exec = vi.fn<ExecGhFn>((file, args) => {
      if (file === "gh") {
        return Promise.reject(Object.assign(new Error("spawn gh ENOENT"), { code: "ENOENT" }));
      }
      if (args.includes("--include")) {
        return Promise.reject(
          Object.assign(new Error("gh: Not Found (HTTP 404)"), {
            stderr: "HTTP/2.0 404 Not Found",
          }),
        );
      }
      return Promise.resolve({ stdout: "", stderr: "" });
    });
    const service = createGithubStarService({ exec, platform: "win32" });

    await expect(service.check()).resolves.toEqual({ status: "not_starred" });
    expect(exec).toHaveBeenNthCalledWith(
      2,
      "wsl.exe",
      [
        "--",
        "gh",
        "api",
        "--hostname",
        MULTICA_GITHUB_HOST,
        "--include",
        `user/starred/${MULTICA_GITHUB_REPO}`,
      ],
      expect.objectContaining({ timeout: 15_000, windowsHide: true }),
    );

    await expect(service.star()).resolves.toEqual({ ok: true });
    expect(exec).toHaveBeenNthCalledWith(
      4,
      "wsl.exe",
      [
        "--",
        "gh",
        "api",
        "--hostname",
        MULTICA_GITHUB_HOST,
        "-X",
        "PUT",
        `user/starred/${MULTICA_GITHUB_REPO}`,
      ],
      expect.objectContaining({ timeout: 15_000, windowsHide: true }),
    );
  });

  it("returns ok: false when starring fails without caching starred", async () => {
    const exec = vi.fn<ExecGhFn>().mockRejectedValue(new Error("network timeout"));
    const service = createGithubStarService({ exec, platform: "darwin" });

    await expect(service.star()).resolves.toEqual({ ok: false });
  });
});
