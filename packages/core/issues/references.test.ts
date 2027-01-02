// @vitest-environment node
import { QueryClient } from "@tanstack/react-query";
import { afterEach, expect, it, vi } from "vitest";
import { ApiClient, setApiInstance } from "../api";
import { issueReferenceLabels, issueReferenceOptions } from "./references";
import { onIssueUpdated } from "./ws-updaters";

afterEach(() => vi.unstubAllGlobals());

it("batches unique IDs in each workspace and refreshes only renamed targets", async () => {
  const client = new QueryClient();
  const api = new ApiClient("https://api.example.test");
  setApiInstance(api);
  const row = { id: "one", identifier: "DEV-1", title: "Original" };
  const list = vi.spyOn(api, "listIssueReferences").mockResolvedValue([row]);
  const read = (id: string, ws = "ws") => client.fetchQuery(issueReferenceOptions(ws, id));
  const values = await Promise.all([read("one"), read("one"), read("deleted"), read("two", "other")]);
  expect(values).toEqual([row, row, null, null]);
  expect(list.mock.calls).toEqual([["ws", ["one", "deleted"]], ["other", ["two"]]]);
  onIssueUpdated(client, "ws", { id: "one", title: "New", revision: 2 }, { titleChanged: true });
  list.mockResolvedValue([{ ...row, title: "New" }]);
  expect((await read("one"))?.title).toBe("New");
  expect(await read("deleted")).toBeNull();
  expect(list).toHaveBeenCalledTimes(3);
  client.clear();
});

it("binds reference reads to the requested workspace and handles malformed responses", async () => {
  const fetch = vi.fn().mockResolvedValue(Response.json({ issues: [{ title: "no id" }] }));
  vi.stubGlobal("fetch", fetch);
  const api = new ApiClient("https://api.example.test");
  await expect(api.listIssueReferences("ws", ["a", "b"])).resolves.toEqual([]);
  const [url, init] = fetch.mock.calls[0]!;
  expect(new URL(url).searchParams.get("ids")).toBe("a,b");
  expect(new Headers(init.headers).get("X-Workspace-ID")).toBe("ws");
});

it("bounds export batches and omits missing target labels", async () => {
  const api = new ApiClient("https://api.example.test");
  setApiInstance(api);
  const list = vi.spyOn(api, "listIssueReferences").mockResolvedValueOnce([
    { id: "1", identifier: "DEV-1", title: "Visible" },
  ]).mockResolvedValue([]);
  const ids = new Set(Array.from({ length: 101 }, (_, i) => String(i)));
  const labels = await issueReferenceLabels("ws", ids);
  expect(list.mock.calls.map(([, batch]) => batch.length)).toEqual([100, 1]);
  expect([...labels]).toEqual([["1", "DEV-1 Visible"]]);
});
