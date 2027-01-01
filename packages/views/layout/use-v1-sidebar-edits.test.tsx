// @vitest-environment jsdom
import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, renderHook } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { RESOURCES } from "../locales";
import { useV1SidebarEdits } from "./use-v1-sidebar-edits";

const { get, put, toastError } = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn(), toastError: vi.fn() }));

vi.mock("sonner", () => ({ toast: { error: toastError } }));
vi.mock("@multica/core/api", () => ({
  api: { getIssueViewPreference: get, putIssueViewPreference: put },
}));

function renderEdits() {
  const qc = new QueryClient();
  return renderHook(() => useV1SidebarEdits("ws-1", { projects: true }), {
    wrapper: ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>
        <I18nProvider locale="en" resources={RESOURCES}>{children}</I18nProvider>
      </QueryClientProvider>
    ),
  });
}

describe("useV1SidebarEdits", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    put.mockImplementation(async (input) => ({ ...input, scope_id: null, updated_at: "2026-12-25T00:00:01Z" }));
  });

  it("says a project was not added when the list cannot be read, then adds it once it can", async () => {
    get.mockRejectedValue(Object.assign(new Error("HTTP 500"), { status: 500 }));
    const { result } = renderEdits();
    await act(() => result.current.addProject("p2"));
    expect(toastError).toHaveBeenCalledExactlyOnceWith(
      "The sidebar hadn't loaded, so your change wasn't saved. Try again.",
      { id: "v1-sidebar-not-loaded" },
    );
    expect(put).not.toHaveBeenCalled();

    get.mockResolvedValue({
      scope_type: "v1_projects", scope_id: null, updated_at: "2026-12-25T00:00:00Z",
      prefs: { projectOrder: ["p1"], addedProjectIds: [], removedProjectIds: [] },
    });
    await act(() => result.current.addProject("p2"));
    expect(toastError).toHaveBeenCalledTimes(1);
    expect(put.mock.calls[0]?.[0].prefs.projectOrder).toEqual(["p1", "p2"]);
  });
});
