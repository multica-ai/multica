import { act, renderHook } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { useActiveIssueViewStore } from "@multica/core/issue-views/active-view-store";
import { useIssueViewUrlSync } from "./use-issue-view-url-sync";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("next/navigation", () => ({
  useSearchParams: () => new URLSearchParams(window.location.search),
}));

const setView = (id: string | null) =>
  useActiveIssueViewStore.getState().setActive("ws:project:p", id);
const mount = () => renderHook(() =>
  useIssueViewUrlSync({ scope_type: "project", scope_id: "p" }),
);

afterEach(() => {
  setView(null);
  window.history.replaceState(null, "", "/");
});

it("does not reopen tasks from a previously active view after returning to chat", () => {
  window.history.replaceState(null, "", "/projects/p?view=table");
  const first = mount();
  expect(useActiveIssueViewStore.getState().active["ws:project:p"]).toBe("table");
  first.unmount();
  window.history.replaceState(null, "", "/projects/p");
  const second = mount();
  expect(window.location.search).toBe("");
  act(() => setView("board"));
  expect(window.location.search).toBe("?view=board");
  second.unmount();
});
