import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import type { MyChannelBinding } from "@multica/core/types";
import enCommon from "../../locales/en/common.json";
import enSettings from "../../locales/en/settings.json";

const mockApi = vi.hoisted(() => ({
  listMyChannelBindings: vi.fn(),
  deleteMyChannelBinding: vi.fn(),
}));
const mockToast = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn() }));

vi.mock("sonner", () => ({ toast: mockToast }));
vi.mock("@multica/core/auth", () => {
  const state = { user: { id: "u1" } };
  return {
    useAuthStore: Object.assign((selector: (s: typeof state) => unknown) => selector(state), {
      getState: () => state,
    }),
  };
});
vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: mockApi,
}));

import { ApiError } from "@multica/core/api";
import { LinkedChatAccountsSection } from "./linked-chat-accounts-section";

function binding(over: Partial<MyChannelBinding>): MyChannelBinding {
  return {
    id: "b1",
    workspace_id: "ws-1",
    workspace_name: "Acme",
    channel_type: "slack",
    channel_user_id: "U123",
    channel_user_name: "Ada",
    agent_name: "Release Bot",
    bound_at: "2026-11-01T12:00:00Z",
    ...over,
  };
}
const SLACK = binding({});
const WECOM = binding({
  id: "b2",
  workspace_name: "Globex",
  channel_type: "wecom",
  channel_user_id: "T-ada",
  channel_user_name: "",
  agent_name: "",
});

function renderSection() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <I18nProvider locale="en" resources={{ en: { common: enCommon, settings: enSettings } }}>
      <QueryClientProvider client={client}>
        <LinkedChatAccountsSection />
      </QueryClientProvider>
    </I18nProvider>,
  );
}

async function openDialog(name: string) {
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: `Unlink ${name}` }));
  const dialog = await screen.findByRole("alertdialog");
  return { dialog, confirm: () => user.click(within(dialog).getByRole("button", { name: "Unlink" })) };
}

describe("LinkedChatAccountsSection", () => {
  beforeEach(() => {
    vi.resetAllMocks();
    mockApi.listMyChannelBindings.mockResolvedValue({ bindings: [SLACK, WECOM] });
    mockApi.deleteMyChannelBinding.mockResolvedValue(undefined);
  });

  it("shows each account with its platform, bot and workspace", async () => {
    mockApi.listMyChannelBindings.mockResolvedValue({
      bindings: [SLACK, WECOM, binding({ id: "b3", channel_type: "matrix", channel_user_name: "Eve" })],
    });
    renderSection();
    expect(await screen.findByText("Ada")).toBeInTheDocument();
    expect(screen.getByText("Slack · U123")).toBeInTheDocument();
    expect(screen.getAllByText(/^Acme · Release Bot · Linked /)).toHaveLength(2);
    // Without a name the id is the title, and is not repeated below it.
    expect(screen.getByText("T-ada")).toBeInTheDocument();
    expect(screen.getByText("WeCom")).toBeInTheDocument();
    // A platform this client does not know can still be unlinked.
    expect(screen.getByText("matrix · U123")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Unlink Eve" })).toBeInTheDocument();
  });

  it("unlinks after confirmation and reads the list again", async () => {
    renderSection();
    const { dialog, confirm } = await openDialog("Ada");
    expect(dialog).toHaveTextContent(/Ada will no longer run as you in Acme.*every Slack bot/);
    expect(mockApi.deleteMyChannelBinding).not.toHaveBeenCalled();

    mockApi.listMyChannelBindings.mockResolvedValue({ bindings: [WECOM] });
    await confirm();
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(mockApi.deleteMyChannelBinding).toHaveBeenCalledWith("b1");
    await waitFor(() => expect(screen.queryByText("Ada")).toBeNull());
    expect(mockToast.success).toHaveBeenCalledTimes(1);
  });

  it("treats an account that is already gone as unlinked", async () => {
    mockApi.deleteMyChannelBinding.mockRejectedValue(new ApiError("gone", 404, ""));
    renderSection();
    const { dialog, confirm } = await openDialog("T-ada");
    expect(dialog).not.toHaveTextContent(/Slack/);
    await confirm();
    await waitFor(() => expect(mockToast.success).toHaveBeenCalledTimes(1));
    expect(mockToast.error).not.toHaveBeenCalled();
  });

  it("keeps the account and the dialog when unlinking fails", async () => {
    mockApi.deleteMyChannelBinding.mockRejectedValue(new ApiError("down", 500, ""));
    renderSection();
    const { confirm } = await openDialog("Ada");
    await confirm();
    await waitFor(() => expect(mockToast.error).toHaveBeenCalledTimes(1));
    expect(screen.getByRole("alertdialog")).toBeInTheDocument();
    expect(screen.getByText("Ada")).toBeInTheDocument();
  });

  it("tells an empty list from one that did not load", async () => {
    mockApi.listMyChannelBindings.mockRejectedValueOnce(new ApiError("down", 500, ""));
    renderSection();
    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn't load linked chat accounts.");
    expect(screen.queryByText("No chat accounts linked.")).toBeNull();
    mockApi.listMyChannelBindings.mockResolvedValue({ bindings: [] });
    await userEvent.setup().click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByText("No chat accounts linked.")).toBeInTheDocument();
  });

  it("stays out of the page on a server without the list", async () => {
    mockApi.listMyChannelBindings.mockRejectedValue(new ApiError("not found", 404, ""));
    renderSection();
    await waitFor(() => expect(screen.queryByText("Linked chat accounts")).toBeNull());
  });
});
