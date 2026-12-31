import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { docKeys, useDocDraftStore } from "@multica/core/docs";
import type { Doc } from "@multica/core/types";
import { DocPage } from "./doc-page";
import { DocHistoryPage } from "./doc-history-page";
import enDocs from "../../locales/en/docs.json";
import enEditor from "../../locales/en/editor.json";
import enIssues from "../../locales/en/issues.json";

// A doc that no longer exists must read as gone. Retrying a 404 never helps,
// and an editor left open on a deleted doc can only fail to save.
const { apiMock, ApiError } = vi.hoisted(() => {
  class ApiError extends Error {
    constructor(
      message: string,
      public status: number,
      public statusText = "",
      public body?: unknown,
    ) {
      super(message);
    }
  }
  return {
    ApiError,
    apiMock: {
      getDoc: vi.fn(), updateDoc: vi.fn(), listDocTree: vi.fn(),
      listDocVersions: vi.fn(), getDocVersion: vi.fn(), listDocComments: vi.fn(),
      listMembers: vi.fn(), listAgents: vi.fn(),
    },
  };
});
vi.mock("@multica/core/api", () => ({ api: apiMock, ApiError }));
vi.mock("@multica/core/hooks", async (original) => ({
  ...await original<object>(), useWorkspaceId: () => "review-ws",
}));
vi.mock("@multica/core/platform", async (original) => ({
  ...await original<object>(), getCurrentWsId: () => "review-ws",
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign(vi.fn(), { getState: () => ({ user: { id: "reviewer" } }) }),
}));
vi.mock("@multica/core/paths", async (original) => ({
  ...await original<object>(), useWorkspacePaths: () => ({
    docs: () => "/review/docs", docDetail: (id: string) => `/review/docs/${id}`,
    docFolder: (id: string) => `/review/docs/folders/${id}`,
    docHistory: (id: string) => `/review/docs/${id}/history`,
  }),
}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "Reviewer", isActorLoading: () => false }),
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({ pathname: "/review/docs/runbook", push: vi.fn(), getShareableUrl: (path: string) => path, searchParams: new URLSearchParams() }),
  AppLink: ({ children, href, className }: { children: React.ReactNode; href: string; className?: string }) => (
    <a href={href} className={className}>{children}</a>
  ),
}));
vi.mock("../../editor", () => ({
  ContentEditor: ({ value, onUpdate }: { value: string; onUpdate: (value: string) => void }) => (
    <textarea aria-label="Body" value={value} onChange={(event) => onUpdate(event.target.value)} />
  ),
  ReadonlyContent: ({ content }: { content: string }) => <div>{content}</div>,
  useEditorUpload: () => ({ uploadWithToast: vi.fn() }),
}));
vi.mock("./use-doc-collab", () => ({ useDocCollab: () => ({ mode: "solo" }) }));
vi.mock("@multica/core/realtime", () => ({ useWS: () => ({ collabUrl: "ws://collab.test/collab" }) }));
vi.mock("./doc-live-session", () => ({
  liveEditingOff: new Set(["ws://collab.test/collab"]),
  peekDocLive: () => undefined,
  findDocSession: () => undefined,
  prefetchDocLive: () => Promise.resolve({ enabled: false }),
}));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));
vi.mock("../../layout/breadcrumb-header", () => ({
  BreadcrumbHeader: ({ actions }: { actions?: React.ReactNode }) => <header>{actions}</header>,
}));

const doc: Doc = {
  id: "runbook",
  workspaceId: "review-ws",
  folderId: null,
  title: "Release runbook",
  content: "Steps",
  revision: 1,
  versionCount: 1,
  visibility: "workspace",
  ownerId: null,
  createdByType: "member",
  createdById: "reviewer",
  updatedByType: "member",
  updatedById: "reviewer",
  createdAt: "2026-11-18T00:00:00Z",
  updatedAt: "2026-11-18T00:00:00Z",
};
const gone = () => new ApiError("doc not found", 404);
let qc: QueryClient;
beforeEach(() => {
  vi.clearAllMocks();
  useDocDraftStore.getState().clearDraft();
  qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  apiMock.listDocTree.mockResolvedValue({ folders: [], docs: [] });
  apiMock.listDocComments.mockResolvedValue([]);
  apiMock.listMembers.mockResolvedValue([]);
  apiMock.listAgents.mockResolvedValue([]);
});
afterEach(() => { vi.useRealTimers(); cleanup(); qc.clear(); });

function mount(children: React.ReactNode) {
  return render(<QueryClientProvider client={qc}><I18nProvider locale="en" resources={{ en: { docs: enDocs, editor: enEditor, issues: enIssues } }}>{children}</I18nProvider></QueryClientProvider>);
}

it("shows a doc that does not exist as gone, with the way back, not a Retry", async () => {
  apiMock.getDoc.mockRejectedValue(gone());
  mount(<DocPage docId="runbook" />);
  expect(await screen.findByText("Doc not found")).toBeTruthy();
  expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
  expect(screen.getByRole("link", { name: "Docs" }).getAttribute("href")).toBe("/review/docs");
});

it("removes a stale document from the cached tree after a detail 404", async () => {
  const treeKey = docKeys.tree("review-ws");
  const sibling = { ...doc, id: "guide", title: "Team guide" };
  qc.setQueryData(treeKey, { folders: [], docs: [doc, sibling] });
  apiMock.getDoc.mockRejectedValue(gone());
  mount(<DocPage docId="runbook" />);

  await screen.findByText("Doc not found");
  expect(qc.getQueryData(treeKey)).toEqual({ folders: [], docs: [sibling] });
  expect(qc.getQueryState(treeKey)?.isInvalidated).toBe(true);
});

it("control: a load that failed for another reason still offers Retry", async () => {
  apiMock.getDoc.mockRejectedValue(new ApiError("boom", 500));
  mount(<DocPage docId="runbook" />);
  expect(await screen.findByRole("button", { name: "Retry" })).toBeTruthy();
  expect(screen.queryByText("Doc not found")).toBeNull();
});

it("while the doc loads, shows its title from the tree in the page frame instead of a Loading line", async () => {
  apiMock.getDoc.mockReturnValue(new Promise(() => {}));
  apiMock.listDocTree.mockResolvedValue({ folders: [], docs: [doc] });
  mount(<DocPage docId="runbook" />);
  expect(await screen.findByText("Release runbook")).toBeTruthy();
  expect(screen.queryByText("Loading...")).toBeNull();
  expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
});

it("replaces the open editor when the doc is deleted elsewhere and keeps the unsaved text readable", async () => {
  apiMock.getDoc.mockResolvedValue(doc);
  mount(<DocPage docId="runbook" />);
  fireEvent.change(await screen.findByLabelText("Body"), { target: { value: "Steps and unsaved words" } });
  // Someone else deletes it: the realtime event refetches every doc query.
  apiMock.getDoc.mockRejectedValue(gone());
  apiMock.updateDoc.mockRejectedValue(gone());
  await act(async () => { await qc.invalidateQueries({ queryKey: docKeys.all("review-ws") }); });
  expect(await screen.findByText("Doc not found")).toBeTruthy();
  expect(screen.queryByLabelText("Body")).toBeNull();
  expect((screen.getByLabelText("Your saved draft") as HTMLTextAreaElement).value).toBe("Release runbook\n\nSteps and unsaved words");
});

it("a save answered with not found turns the editor into the gone state", async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  apiMock.getDoc.mockResolvedValueOnce(doc).mockRejectedValue(gone());
  apiMock.updateDoc.mockRejectedValue(gone());
  mount(<DocPage docId="runbook" />);
  fireEvent.change(await screen.findByLabelText("Body"), { target: { value: "More" } });
  await act(async () => { await vi.advanceTimersByTimeAsync(2000); });
  await waitFor(() => expect(apiMock.updateDoc).toHaveBeenCalled());
  expect(await screen.findByText("Doc not found")).toBeTruthy();
  expect(screen.queryByRole("button", { name: "Not saved · Retry" })).toBeNull();
});

it("keeps the conflict backup and newer unsaved edits readable after deletion", async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  const latest = { ...doc, content: "Steps from another editor", revision: 2 };
  apiMock.getDoc.mockResolvedValueOnce(doc).mockResolvedValue(latest);
  apiMock.updateDoc.mockRejectedValue(
    new ApiError("Changed", 409, "Conflict", { code: "revision_conflict" }),
  );
  mount(<DocPage docId="runbook" />);

  const body = await screen.findByLabelText<HTMLTextAreaElement>("Body");
  fireEvent.change(body, { target: { value: "Edit before the conflict" } });
  await act(async () => { await vi.advanceTimersByTimeAsync(2000); });
  fireEvent.click(
    await screen.findByRole("button", { name: "Reload latest" }),
  );
  await waitFor(() => expect(body.value).toBe(latest.content));
  fireEvent.change(body, { target: { value: "Edit after reloading" } });

  apiMock.getDoc.mockRejectedValue(gone());
  apiMock.updateDoc.mockRejectedValue(gone());
  await act(async () => {
    await qc.invalidateQueries({ queryKey: docKeys.all("review-ws") });
  });

  await screen.findByText("Doc not found");
  const backup = screen.getByLabelText<HTMLTextAreaElement>("Your saved draft");
  expect(backup.value).toBe("Release runbook\n\nEdit before the conflict");
  expect(backup.readOnly).toBe(true);
  const current = screen.getByLabelText<HTMLTextAreaElement>("Unsaved changes");
  expect(current.value).toBe("Release runbook\n\nEdit after reloading");
  expect(current.readOnly).toBe(true);
});

it("a gone doc without unsaved text shows no draft", async () => {
  apiMock.getDoc.mockRejectedValue(gone());
  mount(<DocPage docId="runbook" />);
  await screen.findByText("Doc not found");
  expect(screen.queryByLabelText("Your saved draft")).toBeNull();
});

it("the history of a doc that does not exist shows it as gone", async () => {
  apiMock.getDoc.mockRejectedValue(gone());
  apiMock.listDocVersions.mockRejectedValue(gone());
  mount(<DocHistoryPage docId="runbook" />);
  expect(await screen.findByText("Doc not found")).toBeTruthy();
  expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
});
