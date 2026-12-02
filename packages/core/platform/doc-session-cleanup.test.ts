// @vitest-environment jsdom
import { QueryClient } from "@tanstack/react-query";
import { afterEach, expect, it } from "vitest";
import { clearClientSessionData } from "./session-cleanup";
import { setCurrentWorkspace } from "./workspace-storage";

afterEach(() => {
  setCurrentWorkspace(null, null);
  localStorage.clear();
});

it("clears document drafts on an expired-session cold start before opening Docs", async () => {
  // Do not import the Docs store here: cleanup must preload it itself.
  const privateDraft = JSON.stringify({
    state: {
      draft: { entries: { "ws:doc": { content: "Previous user's draft" } } },
    },
    version: 0,
  });
  localStorage.setItem("doc-drafts:acme", privateDraft);
  localStorage.setItem("doc-drafts:globex", privateDraft);
  localStorage.setItem("multica_locale", "zh-Hans");
  const client = new QueryClient(); // No cached workspace list at cold start.

  clearClientSessionData(client);

  expect(localStorage.getItem("doc-drafts:acme")).toBeNull();
  expect(localStorage.getItem("doc-drafts:globex")).toBeNull();
  expect(localStorage.getItem("multica_locale")).toBe("zh-Hans");

});
