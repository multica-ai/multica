import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { docKeys } from "@multica/core/docs";
import { useRecentVisitsStore } from "@multica/core/command-bar";
import { DocsHomePage } from "./docs-home-page";
import enDocs from "../../locales/en/docs.json";
import enLayout from "../../locales/en/layout.json";

const apiMock = vi.hoisted(() => ({ listDocTree: vi.fn(), createDoc: vi.fn() }));
const push = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/api", () => ({ api: apiMock }));
vi.mock("@multica/core/hooks", async (original) => ({
  ...await original<object>(), useWorkspaceId: () => "ws",
}));
vi.mock("@multica/core/paths", async (original) => ({
  ...await original<object>(), useWorkspacePaths: () => ({
    docs: () => "/docs", docDetail: (id: string) => `/docs/${id}`, docFolder: (id: string) => `/docs/folders/${id}`,
  }),
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({ pathname: "/docs", push }),
  AppLink: ({ children, ...props }: React.ComponentProps<"a">) => <a {...props}>{children}</a>,
}));
vi.mock("@multica/core/workspace/hooks", () => ({ useActorName: () => ({ getActorName: () => "Mia" }) }));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));
vi.mock("./use-prefetch-doc", () => ({ usePrefetchDoc: () => () => ({}), useWarmDocPage: () => undefined }));

const doc = (id: string, title: string, folderId: string | null = null) => ({
  id, title, folderId, createdByType: "member", createdById: "me", updatedAt: "2026-11-18T00:00:00Z",
});

let qc: QueryClient;
beforeEach(() => {
  qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
});
afterEach(() => { cleanup(); useRecentVisitsStore.setState({ byWorkspace: {} }); qc.clear(); vi.clearAllMocks(); });

function mount(folderId?: string) {
  render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { docs: enDocs, layout: enLayout } }}>
        <DocsHomePage folderId={folderId} />
      </I18nProvider>
    </QueryClientProvider>,
  );
}

it("introduces Docs on an empty workspace and creates the first doc", async () => {
  qc.setQueryData(docKeys.tree("ws"), { folders: [], docs: [] });
  apiMock.createDoc.mockResolvedValue(doc("first", ""));
  mount();

  expect(screen.getByRole("heading", { level: 2, name: enDocs.intro.title })).toBeTruthy();
  expect(screen.getByRole("link", { name: "Read the docs" }).getAttribute("href"))
    .toBe("https://multica.ai/docs/workspace-docs");

  fireEvent.click(screen.getByRole("button", { name: "New doc" }));
  await waitFor(() => expect(push).toHaveBeenCalledWith("/docs/first"));
  expect(apiMock.createDoc).toHaveBeenCalledWith(expect.objectContaining({ title: "", folderId: null }));
});

it("lists the top level once anything exists", () => {
  qc.setQueryData(docKeys.tree("ws"), { folders: [], docs: [doc("a", "Runbook")] });
  mount();

  expect(screen.queryByRole("heading", { level: 2, name: enDocs.intro.title })).toBeNull();
  expect(screen.getByRole("link", { name: "Runbook" })).toBeTruthy();
});

it("offers to fill an empty folder instead of saying there are no docs", async () => {
  qc.setQueryData(docKeys.tree("ws"), {
    folders: [{ id: "specs", title: "Specs", parentId: null }],
    docs: [doc("a", "Runbook")],
  });
  apiMock.createDoc.mockResolvedValue(doc("new", "", "specs"));
  mount("specs");

  expect(screen.getByRole("heading", { level: 1, name: "Specs" })).toBeTruthy();
  expect(screen.getByRole("heading", { level: 2, name: "This folder is empty" })).toBeTruthy();
  expect(screen.getByText(/Create a doc in "Specs"/)).toBeTruthy();
  expect(screen.queryByText("No docs yet")).toBeNull();

  fireEvent.click(screen.getByRole("button", { name: "New folder" }));
  expect(await screen.findByRole("dialog", { name: "New folder" })).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

  fireEvent.click(screen.getByRole("button", { name: "New doc" }));
  await waitFor(() => expect(push).toHaveBeenCalledWith("/docs/new"));
  expect(apiMock.createDoc).toHaveBeenCalledWith(expect.objectContaining({ folderId: "specs" }));
});

it("says a folder link is gone and leads back to Docs", () => {
  qc.setQueryData(docKeys.tree("ws"), { folders: [], docs: [doc("a", "Runbook")] });
  mount("deleted");

  expect(screen.getByRole("heading", { level: 1, name: "Docs" })).toBeTruthy();
  expect(screen.getByRole("heading", { level: 2, name: "Folder not found" })).toBeTruthy();
  expect(screen.getByRole("link", { name: "Docs" }).getAttribute("href")).toBe("/docs");
});

it("explains a failed load and retries it", async () => {
  apiMock.listDocTree.mockRejectedValueOnce(new Error("Network unreachable"));
  mount();

  const alert = await screen.findByRole("alert");
  expect(alert.textContent).toContain("Couldn't load docs");
  expect(alert.textContent).toContain("Network unreachable");

  apiMock.listDocTree.mockResolvedValueOnce({ folders: [], docs: [doc("a", "Runbook")] });
  fireEvent.click(screen.getByRole("button", { name: "Retry" }));
  expect(await screen.findByRole("link", { name: "Runbook" })).toBeTruthy();
});

it("leads with recently viewed and updated docs once there are enough of them", () => {
  const docs = ["a", "b", "c", "d", "e", "f"].map((id, i) => ({
    ...doc(id, `Doc ${id}`, id === "b" ? "specs" : null),
    updatedByType: "member", updatedById: "me", updatedAt: `2026-11-${10 + i}T00:00:00Z`,
  }));
  qc.setQueryData(docKeys.tree("ws"), { folders: [{ id: "specs", title: "Specs", parentId: null }], docs });
  const { recordVisit } = useRecentVisitsStore.getState();
  recordVisit("ws", { type: "doc", id: "b" });
  // Deleted since, and another kind of object: neither is listed.
  recordVisit("ws", { type: "doc", id: "gone" });
  recordVisit("ws", { type: "project", id: "a" });
  mount();

  const viewed = within(screen.getByRole("region", { name: "Recently viewed" })).getAllByRole("link");
  expect(viewed.map((link) => link.getAttribute("href"))).toEqual(["/docs/b"]);
  expect(viewed[0]!.textContent).toContain("Specs");
  const updated = within(screen.getByRole("region", { name: "Recently updated" })).getAllByRole("link");
  expect(updated.map((link) => link.getAttribute("href"))).toEqual(["/docs/f", "/docs/e", "/docs/d", "/docs/c", "/docs/b"]);
});

it("keeps a small library to its plain list", () => {
  qc.setQueryData(docKeys.tree("ws"), { folders: [], docs: [doc("a", "Runbook")] });
  useRecentVisitsStore.getState().recordVisit("ws", { type: "doc", id: "a" });
  mount();
  expect(screen.queryByRole("region")).toBeNull();
  expect(screen.getAllByRole("link", { name: "Runbook" })).toHaveLength(1);
});
