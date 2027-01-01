// @vitest-environment node
import { mkdtemp, readFile, rm, writeFile } from "fs/promises";
import { createServer, type RequestListener, type Server } from "http";
import type { AddressInfo } from "net";
import { tmpdir } from "os";
import { join } from "path";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  DEFAULT_RUNTIME_CONFIG,
  parseRuntimeConfig,
} from "../shared/runtime-config";
import { selectServer, testServer } from "./server-selection";

describe("testServer", () => {
  let server: Server | undefined;

  async function listen(handler: RequestListener): Promise<string> {
    server = createServer(handler);
    await new Promise<void>((resolve) =>
      server!.listen(0, "127.0.0.1", resolve),
    );
    return `127.0.0.1:${(server.address() as AddressInfo).port}`;
  }

  afterEach(async () => {
    server?.closeAllConnections();
    await new Promise((resolve) => (server ? server.close(resolve) : resolve(null)));
    server = undefined;
  });

  const json =
    (body: unknown): RequestListener =>
    (_req, res) => {
      res.setHeader("content-type", "application/json");
      res.end(JSON.stringify(body));
    };

  it("recognizes a Multica server and the web address it announces", async () => {
    const address = await listen(
      json({ allow_signup: true, daemon_app_url: "http://localhost:3000" }),
    );

    await expect(testServer(address, fetch)).resolves.toEqual({
      ok: true,
      apiUrl: `http://${address}`,
      appUrl: "http://localhost:3000",
      appUrlCertain: true,
    });
  });

  it("uses the address a redirect leads to", async () => {
    const address = await listen((req, res) => {
      if (req.url === "/api/config") {
        res.writeHead(302, { location: "/multica/api/config" }).end();
        return;
      }
      json({ allow_signup: false })(req, res);
    });

    await expect(testServer(address, fetch)).resolves.toMatchObject({
      ok: true,
      apiUrl: `http://${address}/multica`,
    });
  });

  it.each([
    ["a web page", (_req, res) => res.end("<html></html>")],
    ["other JSON", json({ status: "ok" })],
    ["a 404", (_req, res) => res.writeHead(404).end("{}")],
  ] satisfies [string, RequestListener][])(
    "does not take %s for a Multica server",
    async (_name, handler) => {
      const address = await listen(handler);
      await expect(testServer(address, fetch)).resolves.toEqual({
        ok: false,
        reason: "not_multica",
      });
    },
  );

  it("reports a gateway error as unreachable", async () => {
    const address = await listen((_req, res) => res.writeHead(502).end());
    await expect(testServer(address, fetch)).resolves.toEqual({
      ok: false,
      reason: "unreachable",
    });
  });

  it("gives up on a server that never answers", async () => {
    const address = await listen(() => {});
    await expect(testServer(address, fetch, 50)).resolves.toEqual({
      ok: false,
      reason: "timeout",
    });
  });

  it.each([
    ["net::ERR_CONNECTION_REFUSED", "unreachable"],
    ["net::ERR_NAME_NOT_RESOLVED", "unreachable"],
    ["net::ERR_CERT_AUTHORITY_INVALID", "certificate"],
    ["net::ERR_CONNECTION_TIMED_OUT", "timeout"],
  ])("explains %s as %s", async (message, reason) => {
    const failing = vi.fn().mockRejectedValue(new Error(message));
    await expect(testServer("localhost:1", failing)).resolves.toEqual({
      ok: false,
      reason,
    });
  });

  it.each(["", "ftp://example.com", null, 7])(
    "sends nothing for the invalid address %j",
    async (address) => {
      const unused = vi.fn();
      await expect(testServer(address, unused)).resolves.toEqual({
        ok: false,
        reason: "invalid_url",
      });
      expect(unused).not.toHaveBeenCalled();
    },
  );
});

describe("selectServer", () => {
  let dir: string;
  let configPath: string;
  const apply = vi.fn();

  beforeEach(async () => {
    apply.mockReset();
    dir = await mkdtemp(join(tmpdir(), "multica-server-selection-"));
    configPath = join(dir, ".multica", "desktop.json");
  });
  afterEach(() => rm(dir, { recursive: true, force: true }));

  const local = {
    kind: "custom",
    apiUrl: "http://localhost:8080",
    appUrl: "http://localhost:3000",
  };
  const localConfig = {
    schemaVersion: 1,
    apiUrl: "http://localhost:8080",
    wsUrl: "ws://localhost:8080/ws",
    appUrl: "http://localhost:3000",
  };

  it("saves a config the next launch can read, and applies it", async () => {
    await expect(
      selectServer(local, { current: null, configPath, apply }),
    ).resolves.toEqual({ ok: true });

    expect(parseRuntimeConfig(await readFile(configPath, "utf-8"))).toEqual(localConfig);
    expect(apply).toHaveBeenCalledWith(localConfig);
  });

  it("keeps a hand-written wsUrl only while the server stays the same", async () => {
    const current = {
      ...DEFAULT_RUNTIME_CONFIG,
      apiUrl: "http://localhost:8080",
      wsUrl: "ws://localhost:9000/socket",
    };
    await selectServer(local, { current, configPath, apply });
    expect(apply).toHaveBeenLastCalledWith({ ...localConfig, wsUrl: current.wsUrl });

    await selectServer(
      { ...local, apiUrl: "http://localhost:8081" },
      { current, configPath, apply },
    );
    expect(apply).toHaveBeenLastCalledWith(
      expect.objectContaining({ wsUrl: "ws://localhost:8081/ws" }),
    );
  });

  it("returns to Multica Cloud by removing the file", async () => {
    await selectServer(local, { current: null, configPath, apply });
    const cloud = () =>
      selectServer({ kind: "cloud" }, { current: null, configPath, apply });

    await expect(cloud()).resolves.toEqual({ ok: true });
    await expect(readFile(configPath)).rejects.toMatchObject({ code: "ENOENT" });
    expect(apply).toHaveBeenLastCalledWith(DEFAULT_RUNTIME_CONFIG);
    // Nothing to remove is fine too.
    await expect(cloud()).resolves.toEqual({ ok: true });
  });

  it("applies without writing when there is no config file to write", async () => {
    await expect(
      selectServer(local, { current: null, configPath: null, apply }),
    ).resolves.toEqual({ ok: true });
    expect(apply).toHaveBeenCalledWith(localConfig);
  });

  it.each([
    [null, "invalid_url"],
    [{ kind: "other", apiUrl: "http://localhost:8080" }, "invalid_url"],
    [{ ...local, apiUrl: "ftp://localhost" }, "invalid_url"],
    [{ ...local, appUrl: "" }, "invalid_app_url"],
  ])("refuses %j", async (selection, reason) => {
    await expect(
      selectServer(selection, { current: null, configPath, apply }),
    ).resolves.toEqual({ ok: false, reason });
    expect(apply).not.toHaveBeenCalled();
  });

  it("does not switch when the file cannot be written", async () => {
    await writeFile(join(dir, ".multica"), "a file where the folder should be");
    await expect(
      selectServer(local, { current: null, configPath, apply }),
    ).resolves.toEqual({ ok: false, reason: "save_failed" });
    expect(apply).not.toHaveBeenCalled();
  });
});
