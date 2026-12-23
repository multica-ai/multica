// @vitest-environment jsdom

import { beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../../locales/en/common.json";
import enDocs from "../../locales/en/docs.json";
import { NavigationProvider } from "../../navigation/context";
import type { NavigationAdapter } from "../../navigation/types";

const TEST_RESOURCES = { en: { common: enCommon, docs: enDocs } };

const mockViewer = vi.hoisted(() => ({ role: "member" as "owner" | "admin" | "member" | "guest" | null }));
const mockWorkspace = vi.hoisted(() => ({
  current: { id: "ws-1", slug: "acme", settings: {} as Record<string, unknown> },
}));
const mockTree = vi.hoisted(() => ({
  current: {
    folders: [],
    docs: [{ id: "doc-1", title: "Live Architecture Doc" }],
  } as { folders: unknown[]; docs: { id: string; title: string }[] } | undefined,
}));
const seenQueryOptions = vi.hoisted(() => ({ enabled: undefined as boolean | undefined }));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => mockWorkspace.current,
  useWorkspacePaths: () => ({
    docDetail: (id: string) => `/acme/docs/${id}`,
  }),
}));

vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({ role: mockViewer.role, userId: "viewer-1", member: null, isLoading: mockViewer.role === null }),
}));

vi.mock("@tanstack/react-query", async () => {
  const actual = await vi.importActual<typeof import("@tanstack/react-query")>(
    "@tanstack/react-query",
  );
  return {
    ...actual,
    useQuery: (opts: { enabled?: boolean }) => {
      seenQueryOptions.enabled = opts.enabled;
      return { data: mockTree.current, isLoading: false };
    },
  };
});

import { DocMentionCard } from "./doc-mention-card";

function makeAdapter(overrides: Partial<NavigationAdapter> = {}): NavigationAdapter {
  return {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/acme/issues/MUL-1",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (p) => `https://app.example${p}`,
    ...overrides,
  };
}

function renderCard(adapter: NavigationAdapter, fallbackLabel?: string) {
  return render(
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      <NavigationProvider value={adapter}>
        <DocMentionCard docId="doc-1" fallbackLabel={fallbackLabel} />
      </NavigationProvider>
    </I18nProvider>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  cleanup();
  mockViewer.role = "member";
  mockWorkspace.current = { id: "ws-1", slug: "acme", settings: {} };
  seenQueryOptions.enabled = undefined;
  mockTree.current = {
    folders: [],
    docs: [{ id: "doc-1", title: "Live Architecture Doc" }],
  };
});

describe("DocMentionCard", () => {
  it("renders a navigable doc link with the live tree title for non-guests", () => {
    const push = vi.fn();
    renderCard(makeAdapter({ push }), "Old Title");

    const link = screen.getByRole("link", { name: "Live Architecture Doc" });
    expect(link).toHaveAttribute("href", "/acme/docs/doc-1");
    expect(seenQueryOptions.enabled).toBe(true);

    fireEvent.click(link);
    expect(push).toHaveBeenCalledWith("/acme/docs/doc-1");
  });

  it("skips doc-tree queries and renders a static chip for guests", () => {
    mockViewer.role = "guest";
    const push = vi.fn();
    renderCard(makeAdapter({ push }), "Architecture Spec");

    expect(seenQueryOptions.enabled).toBe(false);
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    // Uses the markdown fallback label rather than stale cached tree titles.
    const chipText = screen.getByText("Architecture Spec");
    expect(chipText).toBeInTheDocument();

    fireEvent.click(chipText);
    expect(push).not.toHaveBeenCalled();
  });

  it("skips doc-tree queries and renders a static chip when Docs is disabled for the workspace", () => {
    mockWorkspace.current = { id: "ws-1", slug: "acme", settings: { docs_enabled: false } };
    const push = vi.fn();
    renderCard(makeAdapter({ push }), "Architecture Spec");

    expect(seenQueryOptions.enabled).toBe(false);
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    const chipText = screen.getByText("Architecture Spec");
    expect(chipText).toBeInTheDocument();

    fireEvent.click(chipText);
    expect(push).not.toHaveBeenCalled();
  });

  it("stays fail-closed while viewer role is unresolved and activates once member role resolves", () => {
    mockViewer.role = null;
    const push = vi.fn();
    const adapter = makeAdapter({ push });
    const { rerender } = renderCard(adapter, "Architecture Spec");

    expect(seenQueryOptions.enabled).toBe(false);
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    fireEvent.click(screen.getByText("Architecture Spec"));
    expect(push).not.toHaveBeenCalled();

    mockViewer.role = "member";
    rerender(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <NavigationProvider value={adapter}>
          <DocMentionCard docId="doc-1" fallbackLabel="Architecture Spec" />
        </NavigationProvider>
      </I18nProvider>,
    );

    expect(seenQueryOptions.enabled).toBe(true);
    const link = screen.getByRole("link", { name: "Live Architecture Doc" });
    fireEvent.click(link);
    expect(push).toHaveBeenCalledWith("/acme/docs/doc-1");
  });
});
