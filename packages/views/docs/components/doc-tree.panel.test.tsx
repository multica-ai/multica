import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { docKeys, useDocSidebarStore } from "@multica/core/docs";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { DocTree } from "./doc-tree";
import enDocs from "../../locales/en/docs.json";

const apiMock = vi.hoisted(() => ({
  listDocTree: vi.fn(),
  listMembers: vi.fn(),
  listAgents: vi.fn(),
  createDoc: vi.fn(),
  createDocFolder: vi.fn(),
  renameDocFolder: vi.fn(),
  updateDoc: vi.fn(),
}));
const navMock = vi.hoisted(() => ({
  pathname: "/docs/open",
  push: vi.fn(),
  getShareableUrl: (href: string) => `https://app.multica.ai${href}`,
}));
const copyMock = vi.hoisted(() => vi.fn().mockResolvedValue(true));

vi.mock("@multica/core/api", () => ({ api: apiMock }));
vi.mock("@multica/core/hooks", async (original) => ({
  ...await original<object>(), useWorkspaceId: () => "ws",
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (select: (s: { user: { id: string } }) => unknown) => select({ user: { id: "me" } }),
}));
vi.mock("@multica/core/paths", async (original) => ({
  ...await original<object>(), useWorkspacePaths: () => ({
    docs: () => "/docs", docDetail: (id: string) => `/docs/${id}`, docFolder: (id: string) => `/docs/folders/${id}`,
  }),
}));
vi.mock("@multica/core/appearance", async (original) => ({
  ...await original<object>(),
  useReducedMotion: () => true,
}));
vi.mock("@multica/ui/lib/clipboard", () => ({ copyText: copyMock }));
vi.mock("../../navigation", () => ({
  useNavigation: () => navMock,
  AppLink: ({ children, ...props }: React.ComponentProps<"a">) => <a {...props}>{children}</a>,
}));
vi.mock("./use-prefetch-doc", () => ({ usePrefetchDoc: () => () => ({}), useWarmDocPage: () => undefined }));

const doc = (
  id: string,
  title: string,
  folderId: string | null = null,
  extra: Record<string, unknown> = {},
) => ({
  id,
  title,
  folderId,
  position: null,
  revision: 1,
  versionCount: 1,
  createdByType: "member",
  createdById: "me",
  updatedByType: "member",
  updatedById: "me",
  createdAt: "2026-11-18T00:00:00Z",
  updatedAt: "2026-11-18T00:00:00Z",
  ...extra,
});

const folder = (
  id: string,
  title: string,
  parentId: string | null = null,
  extra: Record<string, unknown> = {},
) => ({
  id,
  title,
  parentId,
  position: null,
  workspaceId: "ws",
  createdByType: "member",
  createdById: "me",
  createdAt: "2026-11-18T00:00:00Z",
  updatedAt: "2026-11-18T00:00:00Z",
  ...extra,
});

let qc: QueryClient;
beforeEach(() => {
  vi.clearAllMocks();
  localStorage.clear();
  navMock.pathname = "/docs/open";
  useDocSidebarStore.setState({
    expandedFolderIds: [],
    sort: "manual",
    showCount: false,
    lastRevealedKey: null,
  });
  qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  qc.setQueryData(docKeys.tree("ws"), {
    folders: [folder("specs", "Specs")],
    docs: [doc("inside", "Inside", "specs"), doc("open", "Open"), doc("other", "Other")],
  });
  qc.setQueryData(workspaceKeys.agents("ws"), []);
  qc.setQueryData(workspaceKeys.members("ws"), [{ user_id: "me", role: "member" }]);
});
afterEach(() => { cleanup(); qc.clear(); });

function renderTree() {
  return render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { docs: enDocs } }}>
        <DocTree />
      </I18nProvider>
    </QueryClientProvider>,
  );
}

it("renders the shared panel title, defaults folders collapsed, and lights the open doc", () => {
  renderTree();

  expect(screen.getByRole("heading", { level: 2, name: "Docs" })).toBeTruthy();
  const specs = screen.getByRole("button", { name: "Specs" });
  expect(specs.getAttribute("aria-expanded")).toBe("false");
  expect(screen.queryByRole("link", { name: "Inside" })).toBeNull();

  const open = screen.getByRole("link", { name: "Open" });
  expect(open.getAttribute("aria-current")).toBe("page");
  expect(open.closest('[data-mc="nav-item"]')?.getAttribute("data-active")).toBe("true");
  const other = screen.getByRole("link", { name: "Other" });
  expect(other.getAttribute("aria-current")).toBeNull();
  expect(other.closest('[data-mc="nav-item"]')?.getAttribute("data-active")).toBe("false");
});

it("persists collapse state across unmount/remount (space switch)", () => {
  const { unmount } = renderTree();
  const specs = screen.getByRole("button", { name: "Specs" });
  fireEvent.click(specs);
  expect(specs.getAttribute("aria-expanded")).toBe("true");
  expect(screen.getByRole("link", { name: "Inside" })).toBeTruthy();

  // Switching spaces unmounts DocTree; remounting preserves expanded folders.
  unmount();
  renderTree();
  expect(screen.getByRole("button", { name: "Specs" }).getAttribute("aria-expanded")).toBe("true");
  expect(screen.getByRole("link", { name: "Inside" })).toBeTruthy();

  // Collapsing it again persists across the next remount.
  fireEvent.click(screen.getByRole("button", { name: "Specs" }));
  cleanup();
  renderTree();
  expect(screen.getByRole("button", { name: "Specs" }).getAttribute("aria-expanded")).toBe("false");
});

it("auto-reveals the open doc's ancestor chain once, and keeps manual collapse across remounts", async () => {
  navMock.pathname = "/docs/inside";
  const { unmount } = renderTree();

  const specs = screen.getByRole("button", { name: "Specs" });
  await waitFor(() => expect(specs.getAttribute("aria-expanded")).toBe("true"));
  expect(screen.getByRole("link", { name: "Inside" })).toBeTruthy();

  // Manually collapsing stays collapsed and marks the folder with data-located.
  fireEvent.click(specs);
  expect(specs.getAttribute("aria-expanded")).toBe("false");
  expect(specs.closest("[data-doc-folder]")?.hasAttribute("data-located")).toBe(true);

  // Remounting on the same doc (e.g. space switch / reload) must not re-expand it.
  unmount();
  renderTree();
  const remounted = screen.getByRole("button", { name: "Specs" });
  expect(remounted.getAttribute("aria-expanded")).toBe("false");
  expect(remounted.closest("[data-doc-folder]")?.hasAttribute("data-located")).toBe(true);
});

it("supports ArrowRight and ArrowLeft keyboard navigation on folders", () => {
  renderTree();
  const specs = screen.getByRole("button", { name: "Specs" });
  expect(specs.getAttribute("aria-expanded")).toBe("false");

  fireEvent.keyDown(specs, { key: "ArrowRight" });
  expect(specs.getAttribute("aria-expanded")).toBe("true");

  fireEvent.keyDown(specs, { key: "ArrowLeft" });
  expect(specs.getAttribute("aria-expanded")).toBe("false");
});

it("folder row actions are siblings of the disclosure and never fold the folder", () => {
  useDocSidebarStore.setState({ expandedFolderIds: ["specs"] });
  renderTree();

  const toggle = screen.getByRole("button", { name: "Specs" });
  const more = screen.getByRole("button", { name: "More actions for Specs" });
  expect(toggle.getAttribute("aria-expanded")).toBe("true");
  expect(toggle.contains(more)).toBe(false);

  fireEvent.click(more);
  expect(toggle.getAttribute("aria-expanded")).toBe("true");
  expect(screen.getByRole("link", { name: "Inside" })).toBeTruthy();

  fireEvent.click(toggle);
  expect(toggle.getAttribute("aria-expanded")).toBe("false");
});

it("marks an expanded folder with nothing in it as empty", () => {
  useDocSidebarStore.setState({ expandedFolderIds: ["specs", "drafts"] });
  qc.setQueryData(docKeys.tree("ws"), {
    folders: [folder("specs", "Specs"), folder("drafts", "Drafts")],
    docs: [doc("inside", "Inside", "specs")],
  });
  renderTree();

  expect(screen.getAllByText("Empty folder")).toHaveLength(1);
  const drafts = screen.getByRole("button", { name: "Drafts" }).closest("li");
  expect(drafts?.textContent).toContain("Empty folder");

  fireEvent.click(screen.getByRole("button", { name: "Drafts" }));
  expect(screen.queryByText("Empty folder")).toBeNull();
});

it.each([
  ["Open", "link", ["Rename", "Copy link", "Move to...", "Delete"]],
  ["Specs", "button", ["New doc", "New folder", "Open folder", "Rename", "Copy link", "Move to..."]],
] as const)("right-clicking %s opens its row menu", async (name, role, items) => {
  renderTree();

  const event = new MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: 40, clientY: 60 });
  fireEvent(screen.getByRole(role, { name }), event);

  expect(event.defaultPrevented).toBe(true);
  for (const item of items) expect(await screen.findByRole("menuitem", { name: item })).toBeTruthy();
  const row = screen.getByRole("button", { name: `More actions for ${name}` }).closest(".group\\/row");
  expect(row?.hasAttribute("data-menu-open")).toBe(true);

  fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape" });
  await waitFor(() => expect(row?.hasAttribute("data-menu-open")).toBe(false));
});

it("supports inline folder rename and copies shareable link from row menu", async () => {
  apiMock.renameDocFolder.mockResolvedValue({ ...folder("specs", "Product Specs") });
  renderTree();

  fireEvent.click(screen.getByRole("button", { name: "More actions for Specs" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: "Copy link" }));
  expect(copyMock).toHaveBeenCalledWith("https://app.multica.ai/docs/folders/specs");

  fireEvent.click(screen.getByRole("button", { name: "More actions for Specs" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: "Rename" }));
  const input = await screen.findByRole("textbox", { name: "Rename" });
  fireEvent.change(input, { target: { value: "Product Specs" } });
  fireEvent.keyDown(input, { key: "Enter" });

  await waitFor(() =>
    expect(apiMock.renameDocFolder).toHaveBeenCalledWith("specs", "Product Specs"),
  );
});

it("settings popover switches sort order, doc counts, and expand/collapse all", async () => {
  qc.setQueryData(docKeys.tree("ws"), {
    folders: [
      folder("b", "Beta", null, { position: 1 }),
      folder("a", "Alpha", null, { position: 2 }),
    ],
    docs: [doc("d1", "Doc 1", "b"), doc("d2", "Doc 2", "b")],
  });
  renderTree();

  // Manual order: Beta (pos 1) before Alpha (pos 2).
  const folderOrder = () =>
    Array.from(document.querySelectorAll("[data-doc-folder]")).map((el) =>
      el.getAttribute("data-doc-folder"),
    );
  expect(folderOrder()).toEqual(["b", "a"]);

  // Open settings popover and switch to Name (A–Z).
  fireEvent.click(screen.getByRole("button", { name: "Display settings" }));
  fireEvent.click(await screen.findByRole("radio", { name: "Name (A–Z)" }));
  expect(folderOrder()).toEqual(["a", "b"]);

  // Expand all / Collapse all.
  fireEvent.click(screen.getByRole("button", { name: "Expand all" }));
  expect(screen.getByRole("button", { name: "Beta" }).getAttribute("aria-expanded")).toBe("true");
  expect(screen.getByRole("button", { name: "Alpha" }).getAttribute("aria-expanded")).toBe("true");

  fireEvent.click(screen.getByRole("button", { name: "Collapse all" }));
  expect(screen.getByRole("button", { name: "Beta" }).getAttribute("aria-expanded")).toBe("false");
  expect(screen.getByRole("button", { name: "Alpha" }).getAttribute("aria-expanded")).toBe("false");
});

it("omits the header New button and exposes New doc / New folder menus on each section", async () => {
  apiMock.listDocTree.mockResolvedValue({
    folders: [folder("specs", "Specs")],
    docs: [doc("inside", "Inside", "specs"), doc("open", "Open"), doc("other", "Other")],
  });
  apiMock.createDoc.mockResolvedValue({ ...doc("created-doc", "", null), content: "", visibility: "workspace" });
  apiMock.createDocFolder.mockImplementation(({ title, parentId, visibility }) =>
    Promise.resolve(folder("created-folder", title, parentId ?? null, { visibility: visibility ?? "workspace" })),
  );
  renderTree();

  // Header only keeps Display settings, not a redundant top-level New button.
  expect(screen.queryByRole("button", { name: "New" })).toBeNull();
  expect(screen.getByRole("button", { name: "Display settings" })).toBeTruthy();

  // Workspace section '+' menu creates a workspace doc or folder.
  fireEvent.click(screen.getByRole("button", { name: "New in Workspace" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: "New doc" }));
  await waitFor(() =>
    expect(apiMock.createDoc).toHaveBeenCalledWith({
      title: "",
      folderId: null,
      visibility: "workspace",
    }),
  );

  fireEvent.click(screen.getByRole("button", { name: "New in Workspace" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: "New folder" }));
  const wsFolderInput = await screen.findByRole("textbox", { name: "New folder" });
  fireEvent.change(wsFolderInput, { target: { value: "Design" } });
  fireEvent.keyDown(wsFolderInput, { key: "Enter" });
  await waitFor(() =>
    expect(apiMock.createDocFolder).toHaveBeenCalledWith({
      title: "Design",
      parentId: null,
      visibility: "workspace",
    }),
  );

  // Only me section '+' menu creates a private doc or folder.
  fireEvent.click(screen.getByRole("button", { name: "New in Only me" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: "New doc" }));
  await waitFor(() =>
    expect(apiMock.createDoc).toHaveBeenCalledWith({
      title: "",
      folderId: null,
      visibility: "private",
    }),
  );

  fireEvent.click(screen.getByRole("button", { name: "New in Only me" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: "New folder" }));
  const privateFolderInput = await screen.findByRole("textbox", { name: "New folder" });
  fireEvent.change(privateFolderInput, { target: { value: "Scratch" } });
  fireEvent.keyDown(privateFolderInput, { key: "Enter" });
  await waitFor(() =>
    expect(apiMock.createDocFolder).toHaveBeenCalledWith({
      title: "Scratch",
      parentId: null,
      visibility: "private",
    }),
  );
});

it.each([
  ["member", "Mine", true],
  ["member", "By my agent", true],
  ["member", "Theirs", false],
  ["admin", "Theirs", true],
  ["owner", "Theirs", true],
])("role=%s on %s offers delete=%s", (role, title, expected) => {
  const deleteQc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  deleteQc.setQueryData(docKeys.tree("ws"), {
    folders: [],
    docs: [
      doc("mine", "Mine", null, { createdByType: "member", createdById: "me" }),
      doc("agent", "By my agent", null, { createdByType: "agent", createdById: "my-agent" }),
      doc("theirs", "Theirs", null, { createdByType: "member", createdById: "someone" }),
    ],
  });
  deleteQc.setQueryData(workspaceKeys.agents("ws"), [{ id: "my-agent", owner_id: "me" }]);
  deleteQc.setQueryData(workspaceKeys.members("ws"), [{ user_id: "me", role }]);

  render(
    <QueryClientProvider client={deleteQc}>
      <I18nProvider locale="en" resources={{ en: { docs: enDocs } }}>
        <DocTree />
      </I18nProvider>
    </QueryClientProvider>,
  );

  fireEvent.pointerDown(screen.getByRole("button", { name: `More actions for ${title}` }), { button: 0 });
  fireEvent.click(screen.getByRole("button", { name: `More actions for ${title}` }));
  const shown = screen.queryByRole("menuitem", { name: "Delete" }) !== null;
  fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape" });
  deleteQc.clear();
  expect(shown).toBe(expected);
});
