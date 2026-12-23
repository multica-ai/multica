import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { useAppearanceStore } from "@multica/core/appearance";
import { configStore } from "@multica/core/config";
import { COMPOSIO_MCP_APPS_FLAG } from "@multica/core/feature-flags";
import { I18nProvider } from "@multica/core/i18n/react";
import type { AppRequest, AppsOverview } from "@multica/core/types";
import { toast } from "sonner";
import { getTestResources } from "../test/i18n";
import enSettings from "../locales/en/settings.json";
import { NavigationProvider, type NavigationAdapter } from "../navigation";
import { CHAT_COLUMN, CHAT_GUTTER } from "../chat/components/chat-column";
import { ChatAppRequests, InboxAppRequest, IssueAppRequests } from "./app-requests";

vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));
vi.mock("@multica/core/api", () => ({
  ApiError: class ApiError extends Error { status = 0; },
  api: {
    listAppRequests: vi.fn(), listAppCatalog: vi.fn(), getAppsOverview: vi.fn(),
    approveAppRequest: vi.fn(), rejectAppRequest: vi.fn(), connectApp: vi.fn(),
  },
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: (type: string) => (type === "agent" ? "Ops Assistant" : "Dev") }),
}));
const viewer = vi.hoisted(() => ({ id: "me" }));
vi.mock("@multica/core/auth", () => {
  const state = () => ({ user: viewer });
  return { useAuthStore: Object.assign((sel: (s: ReturnType<typeof state>) => unknown) => sel(state()), { getState: state }) };
});

let request: AppRequest;
let overview: AppsOverview;

beforeEach(() => {
  configStore.getState().setFeatureFlags({ [COMPOSIO_MCP_APPS_FLAG]: true });
  viewer.id = "me";
  request = {
    id: "req-1", kind: "connect", status: "pending", agent_id: "a1", issue_id: "i1", chat_session_id: null,
    approver_user_id: "me", account_scope: "personal", toolkit_slug: "googlecalendar", tool_slug: "",
    action_class: "read", summary: "I need your Google Calendar to find a free slot.", error: null, reason: null,
    redacted: false, adds_app: true, expires_at: "2026-11-24T12:06:00Z", decided_by: null, decided_at: null,
    created_at: "2026-11-17T12:00:00Z",
  };
  overview = { catalog_mode: "all", can_manage: false, team: [], personal: [], agent_apps: [] };
  vi.mocked(api.listAppRequests).mockImplementation(async () => ({ requests: [request], next_before: null }));
  vi.mocked(api.listAppCatalog).mockResolvedValue({
    catalog_mode: "all",
    apps: [{ slug: "googlecalendar", name: "Google Calendar", curated: true }],
  });
  vi.mocked(api.getAppsOverview).mockImplementation(async () => overview);
  vi.mocked(api.approveAppRequest).mockResolvedValue(null);
  vi.mocked(api.rejectAppRequest).mockResolvedValue(null);
});

function renderInboxRequest(chatSessionId: string | null = null) {
  const navigation: NavigationAdapter = {
    push: vi.fn(), replace: vi.fn(), back: vi.fn(),
    pathname: "/ws/inbox", searchParams: new URLSearchParams(), hash: "",
    getShareableUrl: (p) => p,
  };
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <I18nProvider locale="en" resources={getTestResources()}>
        <NavigationProvider value={navigation}>
          <InboxAppRequest requestId={request.id} chatSessionId={chatSessionId} />
        </NavigationProvider>
      </I18nProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

function renderCard() {
  const navigation: NavigationAdapter = {
    push: vi.fn(), replace: vi.fn(), back: vi.fn(),
    pathname: "/ws/issues/i1", searchParams: new URLSearchParams(), hash: "",
    getShareableUrl: (p) => p,
  };
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <I18nProvider locale="en" resources={getTestResources()}>
        <NavigationProvider value={navigation}>
          <IssueAppRequests issueId="i1" />
        </NavigationProvider>
      </I18nProvider>
    </QueryClientProvider>,
  );
}

function renderChat() {
  const navigation: NavigationAdapter = {
    push: vi.fn(), replace: vi.fn(), back: vi.fn(),
    pathname: "/ws/chat", searchParams: new URLSearchParams(), hash: "",
    getShareableUrl: (p) => p,
  };
  return render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <I18nProvider locale="en" resources={getTestResources()}>
        <NavigationProvider value={navigation}>
          <ChatAppRequests sessionId="chat-1" />
        </NavigationProvider>
      </I18nProvider>
    </QueryClientProvider>,
  );
}

describe("Chat app requests", () => {
  // MUL-11709: the card used its own px-4 wrapper and ran wider than the
  // messages and composer; it must sit in the shared conversation column.
  it("renders the card inside the shared chat gutter and reading column", async () => {
    request = { ...request, issue_id: null, chat_session_id: "chat-1" };
    const { container } = renderChat();
    await screen.findByText("Ops Assistant wants to use Google Calendar");
    const slot = container.querySelector('[data-slot="chat-app-requests"]');
    expect(slot).toHaveClass(...CHAT_GUTTER.split(" "));
    expect(slot?.firstElementChild).toHaveClass(...CHAT_COLUMN.split(" "));
  });

  it("renders nothing when no request is pending", async () => {
    request = { ...request, issue_id: null, chat_session_id: "chat-1", status: "approved" };
    const { container } = renderChat();
    await waitFor(() => expect(api.listAppRequests).toHaveBeenCalled());
    expect(container.querySelector('[data-slot="chat-app-requests"]')).toBeNull();
  });

  it("settles the last chat approval card on the narrative tier and exits instantly under reduced motion", async () => {
    request = { ...request, issue_id: null, chat_session_id: "chat-1", status: "pending" };
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const navigation: NavigationAdapter = {
      push: vi.fn(), replace: vi.fn(), back: vi.fn(),
      pathname: "/ws/chat", searchParams: new URLSearchParams(), hash: "",
      getShareableUrl: (p) => p,
    };
    const { container } = render(
      <QueryClientProvider client={client}>
        <I18nProvider locale="en" resources={getTestResources()}>
          <NavigationProvider value={navigation}>
            <ChatAppRequests sessionId="chat-1" />
          </NavigationProvider>
        </I18nProvider>
      </QueryClientProvider>,
    );

    await screen.findByText("Ops Assistant wants to use Google Calendar");
    const slot = container.querySelector<HTMLElement>('[data-slot="chat-app-requests"]');
    expect(slot).toHaveAttribute("data-motion-tier", "narrative");

    // Flip to approved under reduced motion -> unmounts immediately once refetched.
    useAppearanceStore.setState({ reduceMotion: true });
    try {
      request = { ...request, status: "approved" };
      await client.invalidateQueries();
      await waitFor(() =>
        expect(container.querySelector('[data-slot="chat-app-requests"]')).toBeNull(),
      );
    } finally {
      useAppearanceStore.setState({ reduceMotion: false });
    }
  });
});

describe("App request card for a new app", () => {
  it("asks to use the app by name and says answering adds it to the agent", async () => {
    renderCard();
    expect(await screen.findByText("Ops Assistant wants to use Google Calendar")).toBeVisible();
    expect(screen.getByText("New app for this agent")).toBeVisible();
    expect(screen.getByText("Answering adds Google Calendar to Ops Assistant for future runs.")).toBeVisible();
    expect(screen.getByRole("button", { name: "Decline" })).toBeVisible();
    expect(screen.queryByRole("button", { name: "I've connected it" })).not.toBeInTheDocument();
  });

  it("connects through the pre-connect notice when the approver has no account", async () => {
    const user = userEvent.setup();
    renderCard();
    await user.click(await screen.findByRole("button", { name: "Connect Google Calendar" }));
    expect(await screen.findByRole("dialog", { name: "Connect Google Calendar" })).toBeVisible();
    expect(api.connectApp).not.toHaveBeenCalled();
    expect(api.approveAppRequest).not.toHaveBeenCalled();
  });

  it("adds the app with the approver's existing account", async () => {
    overview.personal = [{ id: "c1", toolkit_slug: "googlecalendar", status: "active", connected_at: "", last_used_at: null }];
    const user = userEvent.setup();
    renderCard();
    await user.click(await screen.findByRole("button", { name: "Add Google Calendar to Ops Assistant" }));
    await waitFor(() => expect(api.approveAppRequest).toHaveBeenCalledWith("req-1", undefined));
  });

  it("shows others the request without the approver's actions", async () => {
    viewer.id = "someone-else";
    renderCard();
    expect(await screen.findByText("Ops Assistant wants to use Google Calendar")).toBeVisible();
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
    expect(api.getAppsOverview).not.toHaveBeenCalled();
  });
});

describe("App request card for an app the agent already has", () => {
  it("keeps the connect-then-confirm flow, with the app's display name", async () => {
    request.adds_app = false;
    const user = userEvent.setup();
    renderCard();
    expect(await screen.findByText("Ops Assistant asks you to connect Google Calendar")).toBeVisible();
    expect(screen.queryByText("New app for this agent")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "I've connected it" })).toBeVisible();
    await user.click(screen.getByRole("button", { name: "Connect Google Calendar" }));
    expect(await screen.findByRole("dialog", { name: "Connect Google Calendar" })).toBeVisible();
    expect(api.connectApp).not.toHaveBeenCalled();
  });
});

describe("Direct approve and reject toast wording", () => {
  it("promises continuation when approving or declining a resumable issue request", async () => {
    request.adds_app = false;
    const user = userEvent.setup();
    renderCard();
    await user.click(await screen.findByRole("button", { name: "I've connected it" }));
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith(enSettings.connected_apps.request.toast_approved));

    vi.mocked(toast.success).mockClear();
    await user.click(screen.getByRole("button", { name: "Decline" }));
    await user.click(screen.getByRole("button", { name: "Decline" }));
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith(enSettings.connected_apps.request.toast_rejected));
  });

  it("uses Approved and Declined without promising continuation on non-resumable requests", async () => {
    request.issue_id = null;
    request.chat_session_id = null;
    request.adds_app = true;
    overview.personal = [{ id: "c1", toolkit_slug: "googlecalendar", status: "active", connected_at: "", last_used_at: null }];
    const user = userEvent.setup();
    renderInboxRequest(null);

    await user.click(await screen.findByRole("button", { name: "Add Google Calendar to Ops Assistant" }));
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith(enSettings.connected_apps.request.status.approved));
    expect(toast.success).not.toHaveBeenCalledWith(enSettings.connected_apps.request.toast_approved);

    vi.mocked(toast.success).mockClear();
    await user.click(screen.getByRole("button", { name: "Decline" }));
    await user.click(screen.getByRole("button", { name: "Decline" }));
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith(enSettings.connected_apps.request.status.rejected));
    expect(toast.success).not.toHaveBeenCalledWith(enSettings.connected_apps.request.toast_rejected);
  });

  it("uses Approved without promising continuation on I've connected it for non-resumable requests", async () => {
    request.issue_id = null;
    request.chat_session_id = null;
    request.adds_app = false;
    const user = userEvent.setup();
    renderInboxRequest(null);

    await user.click(await screen.findByRole("button", { name: "I've connected it" }));
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith(enSettings.connected_apps.request.status.approved));
    expect(toast.success).not.toHaveBeenCalledWith(enSettings.connected_apps.request.toast_approved);
  });
});
