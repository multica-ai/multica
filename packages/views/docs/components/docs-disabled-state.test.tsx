import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import type { MemberRole } from "@multica/core/types";
import enDocs from "../../locales/en/docs.json";
import enLayout from "../../locales/en/layout.json";

const apiMock = vi.hoisted(() => ({
  listDocTree: vi.fn(),
  getDoc: vi.fn(),
  listDocVersions: vi.fn(),
  createDocCollabTicket: vi.fn(),
}));
const roleRef = vi.hoisted(() => ({ current: "owner" as MemberRole | null }));
const docsEnabledRef = vi.hoisted(() => ({ current: false }));

vi.mock("@multica/core/api", () => ({ api: apiMock }));
vi.mock("@multica/core/hooks", async (original) => ({
  ...(await original<object>()),
  useWorkspaceId: () => "ws-1",
}));
vi.mock("@multica/core/paths", async (original) => ({
  ...(await original<object>()),
  useCurrentWorkspace: () => ({
    id: "ws-1",
    slug: "acme",
    settings: { docs_enabled: docsEnabledRef.current },
  }),
  useWorkspacePaths: () => ({
    inbox: () => "/acme/inbox",
    settings: () => "/acme/settings",
    docs: () => "/acme/docs",
    docDetail: (id: string) => `/acme/docs/${id}`,
    docFolder: (id: string) => `/acme/docs/folders/${id}`,
    docHistory: (id: string) => `/acme/docs/${id}/history`,
  }),
}));
vi.mock("@multica/core/permissions", async (original) => ({
  ...(await original<object>()),
  useCurrentMember: () => ({ role: roleRef.current, isLoading: false }),
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({ pathname: "/acme/docs", push: vi.fn() }),
  AppLink: ({ children, ...props }: React.ComponentProps<"a">) => <a {...props}>{children}</a>,
}));

import { DocsHomePage } from "./docs-home-page";
import { DocPage } from "./doc-page";
import { DocHistoryPage } from "./doc-history-page";

let qc: QueryClient;

beforeEach(() => {
  qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  docsEnabledRef.current = false;
  roleRef.current = "owner";
});

afterEach(() => {
  cleanup();
  qc.clear();
  vi.clearAllMocks();
});

function renderWithProviders(ui: React.ReactNode) {
  return render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { docs: enDocs, layout: enLayout } }}>
        {ui}
      </I18nProvider>
    </QueryClientProvider>,
  );
}

describe("Docs disabled state", () => {
  it("shows settings link for owners/admins on DocsHomePage without fetching /api/docs", () => {
    renderWithProviders(<DocsHomePage />);

    expect(screen.getByRole("heading", { name: enDocs.disabled.title })).toBeTruthy();
    expect(screen.getByText(enDocs.disabled.description_admin)).toBeTruthy();
    expect(
      screen.getByRole("button", { name: enDocs.disabled.open_settings }).getAttribute("href"),
    ).toBe("/acme/settings?tab=workspace&section=docs");
    expect(apiMock.listDocTree).not.toHaveBeenCalled();
  });

  it("shows back-to-inbox link for regular members", () => {
    roleRef.current = "member";
    renderWithProviders(<DocsHomePage />);

    expect(screen.getByText(enDocs.disabled.description_member)).toBeTruthy();
    expect(
      screen.getByRole("button", { name: enDocs.disabled.back_to_inbox }).getAttribute("href"),
    ).toBe("/acme/inbox");
    expect(apiMock.listDocTree).not.toHaveBeenCalled();
  });

  it("gates DocPage and DocHistoryPage before fetching doc endpoints", () => {
    const { unmount } = renderWithProviders(<DocPage docId="doc-1" />);
    expect(screen.getByRole("heading", { name: enDocs.disabled.title })).toBeTruthy();
    expect(apiMock.getDoc).not.toHaveBeenCalled();
    expect(apiMock.createDocCollabTicket).not.toHaveBeenCalled();
    unmount();

    renderWithProviders(<DocHistoryPage docId="doc-1" />);
    expect(screen.getByRole("heading", { name: enDocs.disabled.title })).toBeTruthy();
    expect(apiMock.getDoc).not.toHaveBeenCalled();
    expect(apiMock.listDocVersions).not.toHaveBeenCalled();
  });
});
