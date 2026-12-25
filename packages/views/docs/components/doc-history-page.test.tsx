import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import type { Doc, DocVersion } from "@multica/core/types";
import { DocHistoryPage } from "./doc-history-page";
import enDocs from "../../locales/en/docs.json";

const { apiMock } = vi.hoisted(() => ({
  apiMock: {
    getDoc: vi.fn(),
    listDocVersions: vi.fn(),
    getDocVersion: vi.fn(),
    updateDoc: vi.fn(),
  },
}));

vi.mock("@multica/core/api", () => ({ api: apiMock, ApiError: class extends Error {} }));
vi.mock("@multica/core/hooks", async (original) => ({
  ...(await original<object>()),
  useWorkspaceId: () => "ws-1",
}));
vi.mock("@multica/core/appearance", () => ({ useReducedMotion: () => true }));
vi.mock("@multica/core/paths", async (original) => ({
  ...(await original<object>()),
  useWorkspacePaths: () => ({
    docs: () => "/ws/docs",
    docDetail: (id: string) => `/ws/docs/${id}`,
    docFolder: (id: string) => `/ws/docs/folders/${id}`,
    docHistory: (id: string) => `/ws/docs/${id}/history`,
  }),
}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: (_type: string, id: string) => (id === "agent-1" ? "Lambda" : "Jiayuan") }),
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({ push: vi.fn() }),
  AppLink: ({ children, href, className }: { children: React.ReactNode; href: string; className?: string }) => (
    <a href={href} className={className}>
      {children}
    </a>
  ),
}));
vi.mock("../../editor", () => ({
  ReadonlyContent: ({ content }: { content: string }) => <div>{content}</div>,
}));
vi.mock("../../layout/breadcrumb-header", () => ({
  BreadcrumbHeader: () => <header />,
}));

const doc: Doc = {
  id: "doc-1",
  workspaceId: "ws-1",
  folderId: null,
  title: "Q2 Plan",
  content: "Current body",
  revision: 3,
  versionCount: 2,
  visibility: "workspace",
  ownerId: null,
  createdByType: "member",
  createdById: "user-1",
  updatedByType: "agent",
  updatedById: "agent-1",
  createdAt: "2026-12-20T00:00:00Z",
  updatedAt: "2026-12-21T00:00:00Z",
};

const versions: DocVersion[] = [
  {
    docId: "doc-1",
    number: 2,
    title: "Q2 Plan",
    authorType: "agent",
    authorId: "agent-1",
    message: "Expanded section 3",
    action: "edit",
    actionRef: null,
    taskId: "task-2",
    issueId: null,
    docThreadId: "thread-doc-level",
    docThreadQuote: "",
    contributors: [],
    createdAt: "2026-12-21T00:00:00Z",
    updatedAt: "2026-12-21T00:00:00Z",
    content: "Expanded body",
  },
  {
    docId: "doc-1",
    number: 1,
    title: "Q2 Plan",
    authorType: "agent",
    authorId: "agent-1",
    message: "Tightened intro",
    action: "edit",
    actionRef: null,
    taskId: "task-1",
    issueId: null,
    docThreadId: "thread-quoted",
    docThreadQuote: "ship on Friday",
    contributors: [],
    createdAt: "2026-12-20T12:00:00Z",
    updatedAt: "2026-12-20T12:00:00Z",
    content: "Tightened body",
  },
];

let qc: QueryClient;

beforeEach(() => {
  vi.clearAllMocks();
  qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  apiMock.getDoc.mockResolvedValue(doc);
  apiMock.listDocVersions.mockResolvedValue(versions);
  apiMock.getDocVersion.mockImplementation((_id: string, num: number) =>
    Promise.resolve(versions.find((v) => v.number === num)),
  );
});

afterEach(() => {
  cleanup();
  qc.clear();
});

it("labels document-level discussion edits without a trailing empty quote and keeps quoted attribution intact", async () => {
  render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { docs: enDocs } }}>
        <DocHistoryPage docId="doc-1" />
      </I18nProvider>
    </QueryClientProvider>,
  );

  // Version 2 is from a document-level comment (empty quote): clean fallback label & link.
  const docLevelLink = await screen.findByRole("link", { name: "From doc comment" });
  expect(docLevelLink.getAttribute("href")).toBe("/ws/docs/doc-1?thread=thread-doc-level");
  expect(screen.getAllByText("From doc comment")).toHaveLength(2); // sidebar row + detail link
  expect(screen.queryByText(/^From comment:\s*$/)).toBeNull();

  // Version 1 is from an anchored comment: keeps quote text in both list & detail link.
  expect(screen.getByText("From comment: ship on Friday")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: /v1/ }));
  const quotedLink = await screen.findByRole("link", { name: "From comment: ship on Friday" });
  expect(quotedLink.getAttribute("href")).toBe("/ws/docs/doc-1?thread=thread-quoted");
});

function mount() {
  render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { docs: enDocs } }}>
        <DocHistoryPage docId="doc-1" />
      </I18nProvider>
    </QueryClientProvider>,
  );
}

it("shows what a version changed, and says when there is nothing earlier", async () => {
  mount();
  fireEvent.click(await screen.findByRole("button", { name: "Show changes" }));

  expect((await screen.findByRole("group", { name: "Removed" })).textContent).toContain("Tightened body");
  expect(screen.getByRole("group", { name: "Added" }).textContent).toContain("Expanded body");
  expect(screen.getByRole("combobox", { name: "Compare with" }).textContent).toContain("v1");

  // The view stays on while stepping through versions.
  fireEvent.click(screen.getByRole("button", { name: /v1/ }));
  expect(await screen.findByText(/This is the first version/)).toBeTruthy();
});

it("reads from the older version to the newer one whichever is selected", async () => {
  mount();
  fireEvent.click(await screen.findByRole("button", { name: /v1/ }));
  fireEvent.click(await screen.findByRole("button", { name: "Show changes" }));
  fireEvent.click(screen.getByRole("combobox", { name: "Compare with" }));
  fireEvent.click(await screen.findByRole("option", { name: "v2" }));

  expect((await screen.findByRole("group", { name: "Removed" })).textContent).toContain("Tightened body");
  expect(screen.getByRole("group", { name: "Added" }).textContent).toContain("Expanded body");
});

it("folds long unchanged stretches", async () => {
  const body = (last: string) => ["one", "two", "three", "four", last].join("\n\n");
  apiMock.getDocVersion.mockImplementation((_id: string, num: number) =>
    Promise.resolve({ ...versions.find((v) => v.number === num)!, content: body(num === 1 ? "old" : "new") }),
  );
  mount();
  fireEvent.click(await screen.findByRole("button", { name: "Show changes" }));
  const unfold = await screen.findByRole("button", { name: "Show 3 unchanged blocks" });
  expect(screen.queryByText(/two/)).toBeNull();
  fireEvent.click(unfold);
  expect(screen.getByText(/two/)).toBeTruthy();
});
