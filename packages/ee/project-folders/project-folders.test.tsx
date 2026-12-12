import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { act, fireEvent, renderHook, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { toast } from "sonner";
import { ApiError, setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { EMPTY_PROJECT } from "@multica/core/api/schemas";
import { useSidebarTreeStore } from "@multica/core/issues/stores/sidebar-tree-store";
import { I18nProvider } from "@multica/core/i18n/react";
import { DropdownMenu, DropdownMenuContent, DropdownMenuTrigger } from "@multica/ui/components/ui/dropdown-menu";
import { getProjectFoldersExtension, registerProjectFoldersExtension } from "@multica/views/extensions";
import { renderWithI18n } from "../test/i18n";
import { registerEE } from "../index";
import { projectFoldersExtension } from "./components";
import { folderKeys, useDeleteFolder, type ProjectFolderList } from "./data";
import { useFolderDialogStore, useProjectFoldersState } from "./state";

const ws = vi.hoisted(() => ({ handlers: new Map<string, () => void>() }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/realtime", () => ({
  useWSEvent: (event: string, handler: () => void) => ws.handlers.set(event, handler),
  useWSReconnect: (handler: () => void) => ws.handlers.set("reconnect", handler),
}));
vi.mock("@multica/core/paths", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  useWorkspacePaths: () => ({ settings: () => "/acme/settings" }),
}));
vi.mock("@multica/views/navigation", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  AppLink: ({ href, children, ...props }: React.ComponentProps<"a"> & { href: string }) => (
    <a href={href} {...props}>
      {children}
    </a>
  ),
}));
// The sidebar opens a folder's menu at the pointer; here a button stands in.
vi.mock("@multica/views/layout/collection-list", () => ({
  CollectionRowMenu: ({ label, children }: { label: string; children: ReactNode }) => (
    <DropdownMenu>
      <DropdownMenuTrigger aria-label={label}>{label}</DropdownMenuTrigger>
      <DropdownMenuContent>{children}</DropdownMenuContent>
    </DropdownMenu>
  ),
}));

const { AddMenuItems, FolderMenu, ProjectMenuItems, Host } = projectFoldersExtension;
const project = { ...EMPTY_PROJECT, id: "p1", workspace_id: "ws", title: "Pricing" };

let qc: QueryClient;
let list: ProjectFolderList;
let request: ReturnType<typeof vi.fn>;

beforeEach(() => {
  qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  list = {
    folders: [
      { id: "f2", name: "Sales", parent_id: null },
      { id: "f1", name: "Growth", parent_id: null },
    ],
    filed: [
      { project_id: "p1", folder_id: "f1" },
      { project_id: "p9", folder_id: "gone" },
    ],
  };
  request = vi.fn().mockImplementation(async (path: string, init?: RequestInit) => {
    if (path === "/api/project-folders" && !init) return list;
    const moved = path.match(/^\/api\/project-folders\/([^/]+)\/move$/);
    if (moved) return { id: moved[1], name: "Moved", parent_id: JSON.parse(String(init?.body)).parent_id };
    if (path === "/api/project-folders") {
      const body = JSON.parse(String(init?.body));
      return { id: "f3", name: body.name, parent_id: body.parent_id };
    }
    return undefined;
  });
  setApiInstance({ request } as unknown as ApiClient);
  useFolderDialogStore.getState().close();
  useSidebarTreeStore.setState({ expanded: [] });
});
afterEach(() => {
  qc.clear();
  useSidebarTreeStore.setState({ projectOrder: [] });
});

function wrapper({ children }: { children: ReactNode }) {
  return (
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: {} }}>
        {children}
      </I18nProvider>
    </QueryClientProvider>
  );
}

function renderInMenu(items: ReactNode) {
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <DropdownMenu>
        <DropdownMenuTrigger>Open</DropdownMenuTrigger>
        <DropdownMenuContent>{items}</DropdownMenuContent>
      </DropdownMenu>
      <Host />
    </QueryClientProvider>,
  );
}

it("lists folders by name and files only projects in folders that still exist", async () => {
  const { result } = renderHook(() => useProjectFoldersState("ws"), { wrapper });
  await waitFor(() => expect(result.current.canFile).toBe(true));
  expect(result.current.folders.map((f) => f.name)).toEqual(["Growth", "Sales"]);
  expect([...result.current.folderOf]).toEqual([["p1", "f1"]]);
  expect(result.current.labels.addTo("Growth")).toBe("Add to Growth");

  act(() => result.current.moveProject("p1", null));
  await waitFor(() =>
    expect(request).toHaveBeenCalledWith("/api/project-folders/file", {
      method: "POST",
      body: JSON.stringify({ project_id: "p1", folder_id: null }),
    }),
  );
});

it("moves a project between folders from its menu", async () => {
  const user = userEvent.setup();
  renderInMenu(<ProjectMenuItems project={project} />);
  await user.click(screen.getByRole("button", { name: "Open" }));
  await user.click(await screen.findByRole("menuitem", { name: "Move to folder" }));
  const sales = await screen.findByRole("menuitem", { name: "Sales" });
  await waitFor(() => expect(sales).not.toHaveAttribute("aria-disabled"));
  fireEvent.click(sales);
  await waitFor(() =>
    expect(request).toHaveBeenCalledWith("/api/project-folders/file", {
      method: "POST",
      body: JSON.stringify({ project_id: "p1", folder_id: "f2" }),
    }),
  );
});

it("shows the move toast after the menu unmounts", async () => {
  let finish!: () => void;
  request.mockImplementation(async (path: string, init?: RequestInit) => {
    if (path === "/api/project-folders/file") {
      await new Promise<void>((resolve) => {
        finish = resolve;
      });
      return undefined;
    }
    if (path === "/api/project-folders" && !init) return list;
    return undefined;
  });
  function MenuThenGone() {
    const [shown, setShown] = useState(true);
    return (
      <>
        <button type="button" onClick={() => setShown(false)}>
          Hide menu
        </button>
        {shown ? (
          <DropdownMenu>
            <DropdownMenuTrigger>Open</DropdownMenuTrigger>
            <DropdownMenuContent>
              <ProjectMenuItems project={project} />
            </DropdownMenuContent>
          </DropdownMenu>
        ) : (
          <span>Menu gone</span>
        )}
      </>
    );
  }
  const success = vi.spyOn(toast, "success");
  renderWithI18n(
    <QueryClientProvider client={qc}>
      <MenuThenGone />
    </QueryClientProvider>,
  );
  fireEvent.click(screen.getByRole("button", { name: "Open" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: "Move to folder" }));
  const sales = await screen.findByRole("menuitem", { name: "Sales" });
  await waitFor(() => expect(sales).not.toHaveAttribute("aria-disabled"));
  fireEvent.click(sales);
  await waitFor(() =>
    expect(request).toHaveBeenCalledWith("/api/project-folders/file", {
      method: "POST",
      body: JSON.stringify({ project_id: "p1", folder_id: "f2" }),
    }),
  );
  fireEvent.click(screen.getByRole("button", { name: "Hide menu" }));
  expect(screen.getByText("Menu gone")).toBeInTheDocument();
  expect(success).not.toHaveBeenCalled();

  act(() => finish());
  await waitFor(() => expect(success).toHaveBeenCalledWith("Moved to Sales"));
  success.mockRestore();
});

it("lists folders in the menu in the sidebar's manual order", async () => {
  useSidebarTreeStore.setState({ projectOrder: ["p1", "f2", "f1"] });
  const user = userEvent.setup();
  renderInMenu(<ProjectMenuItems project={project} />);
  await user.click(screen.getByRole("button", { name: "Open" }));
  await user.click(await screen.findByRole("menuitem", { name: "Move to folder" }));
  await screen.findByRole("menuitem", { name: "Sales" });
  const names = screen.getAllByRole("menuitem").map((item) => item.textContent);
  expect(names.indexOf("Sales")).toBeLessThan(names.indexOf("Growth"));
});

it("creates a folder from the add menu", async () => {
  const user = userEvent.setup();
  renderInMenu(<AddMenuItems />);
  await user.click(screen.getByRole("button", { name: "Open" }));
  await user.click(await screen.findByRole("menuitem", { name: "New folder" }));
  await user.type(await screen.findByRole("textbox", { name: "Folder name" }), "Partners");
  await user.click(screen.getByRole("button", { name: "Create folder" }));
  await waitFor(() =>
    expect(request).toHaveBeenCalledWith("/api/project-folders", {
      method: "POST",
      body: JSON.stringify({ name: "Partners", parent_id: null }),
    }),
  );
});

it("moves a project out of its folder", async () => {
  const user = userEvent.setup();
  renderInMenu(<ProjectMenuItems project={project} />);
  await user.click(screen.getByRole("button", { name: "Open" }));
  await user.click(await screen.findByRole("menuitem", { name: "Move to folder" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: "Remove from folder" }));
  await waitFor(() =>
    expect(request).toHaveBeenCalledWith("/api/project-folders/file", {
      method: "POST",
      body: JSON.stringify({ project_id: "p1", folder_id: null }),
    }),
  );
});

it("offers a new project, a subfolder, rename, move and delete from a folder's menu", async () => {
  const user = userEvent.setup();
  renderWithI18n(
    <QueryClientProvider client={qc}>
      <FolderMenu folder={{ id: "f1", name: "Growth", parent_id: null }} />
    </QueryClientProvider>,
  );
  await user.click(screen.getByRole("button", { name: "Actions for Growth" }));
  await waitFor(() =>
    expect(screen.getAllByRole("menuitem").map((item) => item.textContent)).toEqual([
      "New project",
      "New subfolder",
      "Rename folder",
      "Move to folder",
      "Delete folder",
    ]),
  );
});

it("creates a subfolder in the folder", async () => {
  const user = userEvent.setup();
  renderInMenu(<AddMenuItems parent={{ id: "f1", name: "Growth", parent_id: null }} />);
  await user.click(screen.getByRole("button", { name: "Open" }));
  await user.click(await screen.findByRole("menuitem", { name: "New subfolder" }));
  expect(await screen.findByRole("heading", { name: "New folder in Growth" })).toBeVisible();
  await user.type(screen.getByRole("textbox", { name: "Folder name" }), "Ads");
  await user.click(screen.getByRole("button", { name: "Create folder" }));
  await waitFor(() =>
    expect(request).toHaveBeenCalledWith("/api/project-folders", {
      method: "POST",
      body: JSON.stringify({ name: "Ads", parent_id: "f1" }),
    }),
  );
  // The new subfolder shows: its parent opens.
  await waitFor(() => expect(useSidebarTreeStore.getState().expanded).toContain("folder:f1"));
});

it("moves a folder into another, never into itself or its subfolders", async () => {
  list.folders.push({ id: "f3", name: "Ads", parent_id: "f1" });
  const user = userEvent.setup();
  renderWithI18n(
    <QueryClientProvider client={qc}>
      <FolderMenu folder={{ id: "f1", name: "Growth", parent_id: null }} />
    </QueryClientProvider>,
  );
  await user.click(screen.getByRole("button", { name: "Actions for Growth" }));
  await user.click(await screen.findByRole("menuitem", { name: "Move to folder" }));
  const sales = await screen.findByRole("menuitem", { name: "Sales" });
  expect(screen.queryByRole("menuitem", { name: "Ads" })).toBeNull();
  expect(screen.queryByRole("menuitem", { name: "Move to top level" })).toBeNull();
  await waitFor(() => expect(sales).not.toHaveAttribute("aria-disabled"));
  fireEvent.click(sales);
  await waitFor(() =>
    expect(request).toHaveBeenCalledWith("/api/project-folders/f1/move", {
      method: "POST",
      body: JSON.stringify({ parent_id: "f2" }),
    }),
  );
  await waitFor(() => expect(useSidebarTreeStore.getState().expanded).toContain("folder:f2"));
});

it("offers no move for the only top-level folder, which has nowhere to go", async () => {
  list = {
    folders: [
      { id: "f1", name: "Growth", parent_id: null },
      { id: "f3", name: "Ads", parent_id: "f1" },
    ],
    filed: [],
  };
  const user = userEvent.setup();
  renderWithI18n(
    <QueryClientProvider client={qc}>
      <FolderMenu folder={{ id: "f1", name: "Growth", parent_id: null }} />
    </QueryClientProvider>,
  );
  await user.click(screen.getByRole("button", { name: "Actions for Growth" }));
  await screen.findByRole("menuitem", { name: "Rename folder" });
  await waitFor(() => expect(request).toHaveBeenCalledWith("/api/project-folders"));
  expect(screen.queryByRole("menuitem", { name: "Move to folder" })).toBeNull();
});

it("moves a subfolder to the top level", async () => {
  list.folders.push({ id: "f3", name: "Ads", parent_id: "f1" });
  const user = userEvent.setup();
  renderWithI18n(
    <QueryClientProvider client={qc}>
      <FolderMenu folder={{ id: "f3", name: "Ads", parent_id: "f1" }} />
    </QueryClientProvider>,
  );
  await user.click(screen.getByRole("button", { name: "Actions for Ads" }));
  await user.click(await screen.findByRole("menuitem", { name: "Move to folder" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: "Move to top level" }));
  await waitFor(() =>
    expect(request).toHaveBeenCalledWith("/api/project-folders/f3/move", {
      method: "POST",
      body: JSON.stringify({ parent_id: null }),
    }),
  );
});

function FolderNames() {
  const { folders, folderOf } = useProjectFoldersState("ws");
  return <output aria-label="folders">{folders.map((f) => f.name).join(",") + "|" + [...folderOf.values()].join(",")}</output>;
}

async function deleteGrowth(answer: () => Promise<undefined>) {
  request.mockImplementation(async (path: string, init?: RequestInit) => {
    if (init?.method === "DELETE") return answer();
    if (path === "/api/project-folders") return list;
    return undefined;
  });
  const user = userEvent.setup();
  renderWithI18n(
    <QueryClientProvider client={qc}>
      <FolderNames />
      <Host />
    </QueryClientProvider>,
  );
  const names = screen.getByRole("status", { name: "folders" });
  await waitFor(() => expect(names).toHaveTextContent("Growth,Sales|f1"));
  act(() => useFolderDialogStore.getState().open({ kind: "delete", folder: { id: "f1", name: "Growth", parent_id: null } }));
  await user.click(await screen.findByRole("button", { name: "Delete folder" }));
  await waitFor(() => expect(request).toHaveBeenCalledWith("/api/project-folders/f1", { method: "DELETE" }));
  return names;
}

it("keeps a folder and its projects until the server deletes it", async () => {
  let finish!: () => void;
  const names = await deleteGrowth(() => new Promise((resolve) => (finish = () => resolve(undefined))));
  expect(names).toHaveTextContent("Growth,Sales|f1");
  expect(screen.getByRole("dialog")).toBeVisible();

  list = { folders: [{ id: "f2", name: "Sales", parent_id: null }], filed: [] };
  act(() => finish());
  await waitFor(() => expect(names).toHaveTextContent("Sales|"));
  await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
});

it("explains a delete the server refuses over a name clash one level up", async () => {
  const error = vi.spyOn(toast, "error");
  await deleteGrowth(() => Promise.reject(new ApiError("a subfolder has the same name", 409, "Conflict")));
  await waitFor(() =>
    expect(error).toHaveBeenCalledWith("A subfolder has the same name as a folder one level up. Rename it first."),
  );
  error.mockRestore();
});

it("keeps a folder and its projects when deleting it fails", async () => {
  const names = await deleteGrowth(() => Promise.reject(new Error("offline")));
  expect(await screen.findByRole("dialog")).toBeVisible();
  expect(names).toHaveTextContent("Growth,Sales|f1");
});

it("moves a deleted folder's subfolders and projects up into its parent", async () => {
  qc.setQueryData<ProjectFolderList>(folderKeys.list("ws"), {
    folders: [
      { id: "f1", name: "Growth", parent_id: null },
      { id: "f3", name: "Ads", parent_id: "f1" },
      { id: "f4", name: "Search", parent_id: "f3" },
    ],
    filed: [
      { project_id: "p1", folder_id: "f3" },
      { project_id: "p2", folder_id: "f1" },
    ],
  });
  // The refetch after the delete never answers, so the patched cache stays.
  request.mockImplementation((_path: string, init?: RequestInit) =>
    init?.method === "DELETE" ? Promise.resolve(undefined) : new Promise(() => {}),
  );
  const { result } = renderHook(() => useDeleteFolder("ws"), { wrapper });
  await act(() => result.current.mutateAsync("f3"));
  expect(qc.getQueryData(folderKeys.list("ws"))).toEqual({
    folders: [
      { id: "f1", name: "Growth", parent_id: null },
      { id: "f4", name: "Search", parent_id: "f1" },
    ],
    filed: [
      { project_id: "p1", folder_id: "f1" },
      { project_id: "p2", folder_id: "f1" },
    ],
  });
});

it("refetches folders when another member changes them", async () => {
  function Sidebar() {
    useProjectFoldersState("ws");
    return null;
  }
  renderWithI18n(
    <QueryClientProvider client={qc}>
      <Sidebar />
      <Host />
    </QueryClientProvider>,
  );
  await waitFor(() => expect(request).toHaveBeenCalledWith("/api/project-folders"));
  const calls = request.mock.calls.length;
  act(() => ws.handlers.get("project_folder:filed")!());
  await waitFor(() => expect(request.mock.calls.length).toBeGreaterThan(calls));

  const afterFiled = request.mock.calls.length;
  act(() => ws.handlers.get("project:members_changed")!());
  await waitFor(() => expect(request.mock.calls.length).toBeGreaterThan(afterFiled));
});

it("registers the folder extension in the app", () => {
  registerProjectFoldersExtension(null);
  registerEE();
  expect(getProjectFoldersExtension()).toBe(projectFoldersExtension);
  registerProjectFoldersExtension(null);
});
