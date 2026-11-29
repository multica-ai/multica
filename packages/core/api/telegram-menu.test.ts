// @vitest-environment node
import { afterEach, expect, test, vi } from "vitest";
import { ApiClient } from "./client";
const client = new ApiClient("https://api.example.test");
afterEach(() => vi.unstubAllGlobals());

test("menu API falls back on malformed data and defaults optional response fields", async () => {
  const fetcher = vi
    .fn()
    .mockResolvedValue(new Response(JSON.stringify({ menu: null })));
  vi.stubGlobal("fetch", fetcher);
  await expect(
    client.getTelegramMenu("workspace", "installation"),
  ).resolves.toEqual({ menu: null, members: [], sync_results: [] });
  fetcher.mockResolvedValue(
    new Response(JSON.stringify({ menu: { audience: { mode: "future" } } })),
  );
  await expect(
    client.getTelegramMenu("workspace", "installation"),
  ).resolves.toEqual({ menu: null, members: [], sync_results: [] });
});

test("menu PATCH preserves omission and explicit removal without credentials", async () => {
  const fetcher = vi
    .fn()
    .mockImplementation(
      async () =>
        new Response(
          JSON.stringify({ menu: null, members: [], sync_results: [] }),
        ),
    );
  vi.stubGlobal("fetch", fetcher);
  await client.updateTelegramMenu("workspace", "installation", {});
  expect(fetcher.mock.calls[0]?.[1]).toMatchObject({
    method: "PATCH",
    body: "{}",
  });
  await client.updateTelegramMenu("workspace", "installation", { menu: null });
  expect(fetcher.mock.calls[1]?.[1]).toMatchObject({
    method: "PATCH",
    body: '{"menu":null}',
  });
});
