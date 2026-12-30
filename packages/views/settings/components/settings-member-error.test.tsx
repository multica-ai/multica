import { useSyncExternalStore, type ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ApiError, setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { defaultQueryRetry } from "@multica/core/query-client";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { SidebarProvider } from "@multica/ui/components/ui/sidebar";
import { renderWithI18n } from "../../test/i18n";

const url = vi.hoisted(() => {
  const listeners = new Set<() => void>();
  const state = { search: "tab=taxonomy" };
  return {
    get: () => state.search,
    set: (search: string) => {
      state.search = search;
      listeners.forEach((listener) => listener());
    },
    subscribe: (listener: () => void) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
  };
});

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/paths", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/paths")>()),
  useCurrentWorkspace: () => ({ id: "ws-1", name: "Acme", slug: "acme", feature_flags: {} }),
  useWorkspacePaths: () => ({ autopilots: () => "/acme/autopilots", apps: () => "/acme/apps" }),
}));
vi.mock("@multica/core/auth", () => {
  const state = { user: { id: "user-1", name: "Ada Lovelace", avatar_url: null } };
  const useAuthStore = Object.assign(
    (selector?: (s: typeof state) => unknown) => (selector ? selector(state) : state),
    { getState: () => state },
  );
  return { useAuthStore };
});
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => <span /> }));
vi.mock("../../common/use-composio-available", () => ({ useComposioAvailable: () => false }));
vi.mock("../../navigation", () => ({
  AppLink: ({ href, children, ...rest }: { href: string; children: ReactNode }) => (
    <a href={href} {...rest}>
      {children}
    </a>
  ),
  useNavigation: () => {
    const search = useSyncExternalStore(url.subscribe, url.get);
    const go = (href: string) => url.set(href.split("?")[1] ?? "");
    return {
      getShareableUrl: (path: string) => "https://app.example" + path,
      pathname: "/acme/settings",
      searchParams: new URLSearchParams(search),
      push: go,
      replace: go,
    };
  },
  useOptionalNavigation: () => {
    const search = useSyncExternalStore(url.subscribe, url.get);
    const go = (href: string) => url.set(href.split("?")[1] ?? "");
    return {
      getShareableUrl: (path: string) => "https://app.example" + path,
      pathname: "/acme/settings",
      searchParams: new URLSearchParams(search),
      push: go,
      replace: go,
    };
  },
}));
vi.mock("../../navigation/context", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../navigation/context")>()),
  useNavigation: () => {
    const search = useSyncExternalStore(url.subscribe, url.get);
    const go = (href: string) => url.set(href.split("?")[1] ?? "");
    return {
      getShareableUrl: (path: string) => "https://app.example" + path,
      pathname: "/acme/settings",
      searchParams: new URLSearchParams(search),
      push: go,
      replace: go,
    };
  },
}));

import { MembersTab } from "./members-tab";
import { SettingsPage } from "./settings-page";

function createTestClient() {
  return new QueryClient({
    defaultOptions: {
      queries: {
        staleTime: Infinity,
        refetchOnWindowFocus: false,
        refetchOnReconnect: true,
        retry: defaultQueryRetry,
        retryDelay: 0,
      },
    },
  });
}

let listMembersMock: ReturnType<typeof vi.fn>;
let listShareLinksMock: ReturnType<typeof vi.fn>;

beforeEach(() => {
  url.set("tab=taxonomy");
  listMembersMock = vi.fn();
  listShareLinksMock = vi.fn();
  setApiInstance({
    getBaseUrl: () => "https://api.example",
    listMembers: listMembersMock,
    listShareLinks: listShareLinksMock,
    listWorkspaceInvitations: vi.fn().mockResolvedValue([]),
    listProjects: vi.fn().mockResolvedValue([]),
    getWorkspaceFeatures: vi.fn().mockResolvedValue({
      features: {},
      limits: { dashboardHistoryDays: null },
    }),
    getMemberLimit: vi.fn().mockResolvedValue(null),
    getNotificationPreferences: vi.fn().mockResolvedValue({}),
    listLabels: vi.fn().mockResolvedValue({
      labels: [
        {
          id: "lbl-1",
          workspace_id: "ws-1",
          resource_type: "issue",
          name: "Bug",
          color: "#ef4444",
          description: "Defect",
          created_at: "2026-01-01T00:00:00Z",
          updated_at: "2026-01-01T00:00:00Z",
        },
      ],
    }),
    listProperties: vi.fn().mockResolvedValue({
      properties: [
        {
          id: "prop-1",
          workspace_id: "ws-1",
          name: "Component",
          type: "select",
          description: "",
          icon: "",
          config: { options: [] },
          archived: false,
          usage_count: 1,
          created_at: "2026-01-01T00:00:00Z",
          updated_at: "2026-01-01T00:00:00Z",
        },
      ],
    }),
  } as unknown as ApiClient);
});

afterEach(() => {
  cleanup();
});

describe("Settings member-read error resilience (real QueryClient)", () => {
  it("keeps Taxonomy labels and properties usable without looping when /members fails", async () => {
    listMembersMock.mockRejectedValue(new ApiError("Server error", 500, "Internal Server Error"));
    const qc = createTestClient();
    const user = userEvent.setup();

    renderWithI18n(
      <QueryClientProvider client={qc}>
        <SidebarProvider>
          <SettingsPage />
        </SidebarProvider>
      </QueryClientProvider>,
    );

    // Default issue-labels view stays usable even though /members failed.
    expect(await screen.findByText("Bug")).toBeInTheDocument();
    expect(listMembersMock).toHaveBeenCalledTimes(2);

    // Switching to Properties (which reads memberListOptions with retryOnMount: false)
    // must render properties without re-triggering /members or looping SettingsPage.
    await user.click(screen.getByRole("tab", { name: /Properties/ }));
    expect(await screen.findByText("Component")).toBeInTheDocument();
    await new Promise((resolve) => setTimeout(resolve, 30));
    expect(listMembersMock).toHaveBeenCalledTimes(2);

    // Navigating to Members still shows a retryable error rather than looping.
    act(() => url.set("tab=members"));
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Couldn't load members.");
    await new Promise((resolve) => setTimeout(resolve, 30));
    expect(listMembersMock).toHaveBeenCalledTimes(2);
  });

  it("preserves the replacement warning in an open dialog while a reconnect refetch is in flight", async () => {
    url.set("tab=members&section=links");
    listMembersMock.mockResolvedValue([
      {
        id: "m-1",
        user_id: "user-1",
        workspace_id: "ws-1",
        role: "owner",
        name: "Ada Lovelace",
        email: "ada@acme.dev",
        avatar_url: null,
        created_at: "2025-01-08T00:00:00Z",
      },
    ]);
    let resolveRefetch!: (links: never[]) => void;
    const pendingRefetch = new Promise<never[]>((resolve) => {
      resolveRefetch = resolve;
    });
    listShareLinksMock
      .mockRejectedValueOnce(new ApiError("Server error", 500, "Internal Server Error"))
      .mockRejectedValueOnce(new ApiError("Server error", 500, "Internal Server Error"))
      .mockImplementationOnce(() => pendingRefetch);

    const qc = createTestClient();
    const user = userEvent.setup();

    renderWithI18n(
      <QueryClientProvider client={qc}>
        <MembersTab />
      </QueryClientProvider>,
    );

    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn't load general links.");
    await user.click(screen.getByRole("button", { name: "Replace general link" }));
    const dialog = await screen.findByRole("dialog", { name: "Replace general link" });
    expect(within(dialog).getByText(/old general link will stop working/)).toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Confirm replacement" })).toBeEnabled();

    // Trigger a refetch while the dialog is open (e.g. network reconnect).
    const refetchPromise = qc.refetchQueries({ queryKey: workspaceKeys.shareLinks("ws-1") });
    await waitFor(() => expect(listShareLinksMock).toHaveBeenCalledTimes(3));

    // Warning and title must remain intact while the refetch is pending.
    expect(screen.getByRole("dialog", { name: "Replace general link" })).toBe(dialog);
    expect(within(dialog).getByText(/old general link will stop working/)).toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Confirm replacement" })).toBeEnabled();
    expect(within(dialog).queryByRole("button", { name: "Generate" })).toBeNull();

    // Resolving with a confirmed empty list safely transitions to creation.
    await act(async () => {
      resolveRefetch([]);
      await refetchPromise;
    });
    expect(await screen.findByRole("dialog", { name: "Create general link" })).toBe(dialog);
    expect(within(dialog).getByRole("button", { name: "Generate" })).toBeEnabled();
  });
});
