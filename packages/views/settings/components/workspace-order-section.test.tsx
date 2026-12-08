import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, screen, waitFor, within } from "@testing-library/react";
import type { DragEndEvent } from "@dnd-kit/core";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { api } from "@multica/core/api";
import type { Workspace } from "@multica/core/types";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { renderWithI18n } from "../../test/i18n";
import { WorkspaceOrderSection } from "./workspace-order-section";

vi.mock("@multica/core/api", () => ({
  api: { listWorkspaces: vi.fn(), setWorkspacePinned: vi.fn(), getBaseUrl: () => "http://localhost" },
}));

const dnd = vi.hoisted(() => ({ onDragEnd: undefined as ((event: DragEndEvent) => void) | undefined }));
vi.mock("@dnd-kit/core", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@dnd-kit/core")>();
  return {
    ...actual,
    DndContext: (props: Parameters<typeof actual.DndContext>[0]) => {
      dnd.onDragEnd = props.onDragEnd;
      return <actual.DndContext {...props} />;
    },
  };
});

vi.mock("../../navigation", () => ({
  useNavigation: () => ({ searchParams: new URLSearchParams(), pathname: "/acme/settings", replace: vi.fn() }),
}));

const workspace = (id: string, workspace_position: number | null, pinned_at: string | null = null) => ({
  id, name: id, slug: id, created_at: "2026-01-01T00:00:00Z", avatar_url: null, workspace_position, pinned_at,
}) as Workspace;

afterEach(() => vi.restoreAllMocks());

it("renders the shared order, labels drag handles, and pins a workspace", async () => {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  const rows = [workspace("Alpha", 2), workspace("Beta", 1), workspace("Pinned", 3, "2026-03-01T00:00:00Z")];
  qc.setQueryData(workspaceKeys.list(), rows);
  vi.spyOn(api, "listWorkspaces").mockResolvedValue(rows);
  const pin = vi.spyOn(api, "setWorkspacePinned").mockResolvedValue({ pinned_at: "2026-04-01T00:00:00Z" });
  renderWithI18n(<QueryClientProvider client={qc}><WorkspaceOrderSection /></QueryClientProvider>);
  const list = screen.getByRole("list", { name: "Other workspaces" });
  const items = within(list).getAllByRole("listitem");
  expect(items[0]).toHaveTextContent("Beta");
  expect(items[1]).toHaveTextContent("Alpha");
  expect(screen.getByRole("button", { name: "Reorder Beta" })).toBeVisible();
  await userEvent.click(within(list).getAllByRole("button", { name: "Pin workspace" })[0]!);
  expect(pin).toHaveBeenCalledWith("Beta", true);
  qc.clear();
});

it("keeps a dropped row in place while the order saves, and restores it when the save fails", async () => {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  const rows = [workspace("Alpha", 0), workspace("Beta", 1)];
  qc.setQueryData(workspaceKeys.list(), rows);
  vi.spyOn(api, "listWorkspaces").mockResolvedValue(rows);
  let reject!: (error: Error) => void;
  const order = vi.fn(() => new Promise<void>((_, fail) => { reject = fail; }));
  (api as unknown as { setWorkspaceOrder: typeof order }).setWorkspaceOrder = order;
  renderWithI18n(<QueryClientProvider client={qc}><WorkspaceOrderSection /></QueryClientProvider>);
  const list = screen.getByRole("list", { name: "Other workspaces" });
  const names = () => within(list).getAllByRole("listitem").map((item) => item.textContent);

  act(() => dnd.onDragEnd?.({ active: { id: "Alpha" }, over: { id: "Beta" } } as DragEndEvent));
  expect(names()).toEqual([expect.stringContaining("Beta"), expect.stringContaining("Alpha")]);
  await waitFor(() => expect(order).toHaveBeenCalledWith(["Beta", "Alpha"]));
  expect(names()).toEqual([expect.stringContaining("Beta"), expect.stringContaining("Alpha")]);

  await act(async () => reject(new Error("save failed")));
  await waitFor(() => expect(names()).toEqual([expect.stringContaining("Alpha"), expect.stringContaining("Beta")]));
  qc.clear();
});
