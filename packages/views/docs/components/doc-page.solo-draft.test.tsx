import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { useDocDraftStore } from "@multica/core/docs";
import type { Doc } from "@multica/core/types";
import { DocPage } from "./doc-page";
import enDocs from "../../locales/en/docs.json";
import enEditor from "../../locales/en/editor.json";
import enIssues from "../../locales/en/issues.json";

// Without live editing the body reaches the local draft after a pause in
// typing, not on every keystroke (MUL-10424). A page that goes away inside
// that pause must still hand the typed text to the draft.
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
  useActorName: () => ({ getActorName: () => "Reviewer" }),
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({ pathname: "/review/docs/runbook", push: vi.fn(), getShareableUrl: (path: string) => path, searchParams: new URLSearchParams() }),
  AppLink: ({ children, href, className }: { children: React.ReactNode; href: string; className?: string }) => (
    <a href={href} className={className}>{children}</a>
  ),
}));
// Holds what is typed the way the real editor's debounce does, until the
// host takes it with `flushPendingUpdate` or a blur stands in for the pause.
vi.mock("../../editor", async () => {
  const { forwardRef, useImperativeHandle, useRef, useState } = await import("react");
  return {
    ContentEditor: forwardRef(function ContentEditor(
      { value, onUpdate }: { value: string; onUpdate: (value: string) => void },
      ref,
    ) {
      const [text, setText] = useState(value);
      const pending = useRef<string | null>(null);
      useImperativeHandle(ref, () => ({
        flushPendingUpdate: () => {
          const md = pending.current;
          pending.current = null;
          return md;
        },
      }));
      return (
        <textarea
          aria-label="Body"
          value={text}
          onChange={(event) => {
            pending.current = event.target.value;
            setText(event.target.value);
          }}
          onBlur={() => {
            if (pending.current === null) return;
            onUpdate(pending.current);
            pending.current = null;
          }}
        />
      );
    }),
    ReadonlyContent: ({ content }: { content: string }) => <div>{content}</div>,
    useEditorUpload: () => ({ uploadWithToast: vi.fn() }),
  };
});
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
let qc: QueryClient;
beforeEach(() => {
  vi.clearAllMocks();
  useDocDraftStore.getState().clearDraft();
  qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  apiMock.getDoc.mockResolvedValue(doc);
  apiMock.listDocTree.mockResolvedValue({ folders: [], docs: [] });
  apiMock.listDocComments.mockResolvedValue([]);
  apiMock.listMembers.mockResolvedValue([]);
  apiMock.listAgents.mockResolvedValue([]);
});
afterEach(() => { cleanup(); qc.clear(); });

function mount(children: React.ReactNode) {
  return render(<QueryClientProvider client={qc}><I18nProvider locale="en" resources={{ en: { docs: enDocs, editor: enEditor, issues: enIssues } }}>{children}</I18nProvider></QueryClientProvider>);
}

const storedBody = () => useDocDraftStore.getState().draft.entries["review-ws:runbook"]?.content;

it("distinguishes solo editing from a rejected save and counts emoji once", async () => {
  apiMock.getDoc.mockResolvedValue({ ...doc, content: "🙂".repeat(65_536) });
  mount(<DocPage docId="runbook" />);
  const body = await screen.findByLabelText("Body");
  expect(screen.queryByText(/Live co-editing is off/)).toBeNull();
  fireEvent.change(body, { target: { value: "🙂".repeat(65_536) + "a" } });
  fireEvent.blur(body);
  expect(await screen.findByText(/Live co-editing is off/)).toBeInTheDocument();
  expect(screen.queryByRole("alert")).toBeNull();
});

it("hands text typed inside the editor's pause to the draft when the page goes away", async () => {
  mount(<DocPage docId="runbook" />);
  fireEvent.change(await screen.findByLabelText("Body"), { target: { value: "Steps and the last words" } });
  expect(storedBody()).toBeUndefined();

  window.dispatchEvent(new Event("pagehide"));

  expect(storedBody()).toBe("Steps and the last words");
});

it("keeps text typed inside the pause in the backup when the latest copy is loaded after a conflict", async () => {
  const latest = { ...doc, content: "Steps from another editor", revision: 2 };
  apiMock.getDoc.mockResolvedValueOnce(doc).mockResolvedValue(latest);
  apiMock.updateDoc.mockRejectedValue(
    new ApiError("Changed", 409, "Conflict", { code: "revision_conflict" }),
  );
  mount(<DocPage docId="runbook" />);
  const body = await screen.findByLabelText("Body");
  fireEvent.change(body, { target: { value: "Edit before the conflict" } });
  fireEvent.blur(body);
  const reload = await screen.findByRole("button", { name: "Reload latest" }, { timeout: 4000 });

  fireEvent.change(body, { target: { value: "Edit typed after the conflict" } });
  fireEvent.click(reload);

  await waitFor(() => expect(storedBody()).toBe(latest.content));
  expect(useDocDraftStore.getState().draft.entries["review-ws:runbook"]?.backup?.content).toBe(
    "Edit typed after the conflict",
  );
});

it("says why a doc refused as too long is not saved, and saves again once it is shorter", async () => {
  apiMock.updateDoc.mockRejectedValueOnce(
    new ApiError("too long", 413, "Payload Too Large", {
      code: "field_too_long", field: "content", max_chars: 65536, actual_chars: 65600,
    }),
  );
  mount(<DocPage docId="runbook" />);
  const body = await screen.findByLabelText("Body");
  fireEvent.change(body, { target: { value: "A doc grown past the limit" } });
  fireEvent.blur(body);

  const alert = await screen.findByRole("alert", {}, { timeout: 4000 });
  expect(alert.textContent).toBe(
    "Docs can be up to 65,536 characters; this one has 65,600. Changes aren't saved until you shorten it.",
  );
  expect(screen.queryByText("Saved")).toBeNull();

  apiMock.updateDoc.mockResolvedValue({ ...doc, content: "Shorter", revision: 2 });
  fireEvent.change(body, { target: { value: "Shorter" } });
  fireEvent.blur(body);
  await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  await waitFor(() => expect(apiMock.updateDoc).toHaveBeenCalledTimes(2), { timeout: 4000 });
});

it("keeps an unflushed body and locks the title while reading", async () => {
  mount(<DocPage docId="runbook" />);
  const body = await screen.findByLabelText("Body");
  fireEvent.change(body, { target: { value: "Unflushed note" } });
  fireEvent.click(screen.getByRole("button", { name: "Read" }));
  expect(screen.getByLabelText("Title")).toHaveAttribute("readonly");
  fireEvent.click(screen.getByRole("button", { name: "Edit" }));
  expect(screen.getByLabelText("Body")).toBe(body);
  expect(body).toHaveValue("Unflushed note");
  expect(screen.getByLabelText("Title")).not.toHaveAttribute("readonly");
});
