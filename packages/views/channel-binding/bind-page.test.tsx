import { StrictMode, type ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { createQueryClient } from "@multica/core/query-client";
import { I18nProvider } from "@multica/core/i18n/react";
import type { ChannelBindingPlatform } from "@multica/core/types";
import enCommon from "../locales/en/common.json";

const mockAuthState = vi.hoisted(() => ({
  user: null as { id: string; email: string } | null,
  isLoading: false,
}));
const mockApi = vi.hoisted(() => ({
  previewChannelBinding: vi.fn(),
  redeemLarkBindingToken: vi.fn(),
  redeemSlackBindingToken: vi.fn(),
  redeemDingTalkBindingToken: vi.fn(),
  redeemTelegramBindingToken: vi.fn(),
  redeemWecomBindingToken: vi.fn(),
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign(
    (selector?: (state: typeof mockAuthState) => unknown) =>
      selector ? selector(mockAuthState) : mockAuthState,
    { getState: () => mockAuthState },
  ),
}));
vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: mockApi,
}));
vi.mock("../navigation", () => ({
  AppLink: ({ href, children, ...props }: { href: string; children?: ReactNode }) => (
    <a href={href} {...props}>
      {children}
    </a>
  ),
}));

import { ApiError } from "@multica/core/api";
import { ChannelBindPage } from "./bind-page";

const PLATFORMS = [
  ["feishu", "Feishu / Lark", "/lark/bind", mockApi.redeemLarkBindingToken],
  ["slack", "Slack", "/slack/bind", mockApi.redeemSlackBindingToken],
  ["dingtalk", "DingTalk", "/dingtalk/bind", mockApi.redeemDingTalkBindingToken],
  ["telegram", "Telegram", "/telegram/bind", mockApi.redeemTelegramBindingToken],
  ["wecom", "WeCom", "/wecom/bind", mockApi.redeemWecomBindingToken],
] as const;
const REDEEMS = PLATFORMS.map(([, , , redeem]) => redeem);

const PREVIEW = {
  channel_user_id: "U123",
  channel_user_name: "Ada L",
  workspace_name: "Acme",
  agent_name: "Release Bot",
};

function renderPage(token: string | null, platform: ChannelBindingPlatform = "telegram") {
  return render(
    <StrictMode>
      <I18nProvider locale="en" resources={{ en: { common: enCommon } }}>
        <QueryClientProvider client={createQueryClient()}>
          <ChannelBindPage platform={platform} token={token} />
        </QueryClientProvider>
      </I18nProvider>
    </StrictMode>,
  );
}

const confirmButton = () => screen.findByRole("button", { name: "Link account" });

describe("ChannelBindPage", () => {
  beforeEach(() => {
    vi.resetAllMocks();
    mockAuthState.user = { id: "u1", email: "me@example.com" };
    mockAuthState.isLoading = false;
    mockApi.previewChannelBinding.mockResolvedValue(PREVIEW);
    for (const redeem of REDEEMS) redeem.mockResolvedValue({ workspace_id: "ws1" });
  });

  it.each(PLATFORMS)("%s: links only after the user confirms", async (platform, name, _path, redeem) => {
    renderPage("tok", platform);

    const confirm = await confirmButton();
    expect(mockApi.previewChannelBinding).toHaveBeenCalledWith(platform, "tok");
    for (const text of [name, "Ada L", "U123", "Acme", "Release Bot", "me@example.com"]) {
      expect(screen.getByText(text)).toBeInTheDocument();
    }
    expect(screen.getByText(/run as you/i)).toBeInTheDocument();
    for (const each of REDEEMS) expect(each).not.toHaveBeenCalled();

    fireEvent.click(confirm);
    expect(await screen.findByText("Account linked")).toBeInTheDocument();
    expect(redeem).toHaveBeenCalledTimes(1);
    expect(redeem).toHaveBeenCalledWith("tok");
    for (const each of REDEEMS) if (each !== redeem) expect(each).not.toHaveBeenCalled();
  });

  it("shows the id alone when the platform gave no name", async () => {
    mockApi.previewChannelBinding.mockResolvedValue({ ...PREVIEW, channel_user_name: "" });
    renderPage("tok");
    await confirmButton();
    expect(screen.getAllByText("U123")).toHaveLength(1);
  });

  it.each(PLATFORMS)("%s: signing in returns to the same link", (platform, _name, path) => {
    mockAuthState.user = null;
    renderPage("a+/b c", platform);
    const href = screen.getByRole("button", { name: "Sign in" }).getAttribute("href") ?? "";
    expect(href.startsWith("/login?next=")).toBe(true);
    expect(decodeURIComponent(href.slice("/login?next=".length))).toBe(`${path}?token=a%2B%2Fb%20c`);
    expect(mockApi.previewChannelBinding).not.toHaveBeenCalled();
  });

  it("asks for nothing while the session loads or without a token", () => {
    mockAuthState.isLoading = true;
    const { unmount } = renderPage("tok");
    expect(screen.queryByRole("button", { name: "Sign in" })).toBeNull();
    unmount();
    mockAuthState.isLoading = false;
    renderPage(null);
    expect(screen.getByText(/missing its token/i)).toBeInTheDocument();
    expect(mockApi.previewChannelBinding).not.toHaveBeenCalled();
  });

  const refusals = [
    [410, /invalid or expired/i],
    [409, /already linked to another Multica account/i],
    [403, /isn't a member of this workspace/i],
  ] as const;

  it.each(refusals)("a %s preview says why and offers nothing to confirm", async (status, copy) => {
    mockApi.previewChannelBinding.mockRejectedValue(new ApiError("refused", status, ""));
    renderPage("tok");
    expect(await screen.findByText(copy)).toBeInTheDocument();
    expect(screen.queryByRole("button")).toBeNull();
    expect(mockApi.previewChannelBinding).toHaveBeenCalledTimes(1);
  });

  it.each(refusals)("a %s on confirming says why", async (status, copy) => {
    mockApi.redeemTelegramBindingToken.mockRejectedValue(new ApiError("refused", status, ""));
    renderPage("tok");
    fireEvent.click(await confirmButton());
    expect(await screen.findByText(copy)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Link account" })).toBeNull();
  });

  it.each([
    ["a server failure", () => Promise.reject(new ApiError("down", 500, ""))],
    ["a malformed answer", () => Promise.resolve({ workspace_id: "" })],
  ])("can confirm again after %s", async (_name, fail) => {
    mockApi.redeemTelegramBindingToken.mockImplementationOnce(fail);
    renderPage("tok");
    fireEvent.click(await confirmButton());
    expect(await screen.findByText(/something went wrong/i)).toBeInTheDocument();
    expect(screen.queryByText("Account linked")).toBeNull();
    fireEvent.click(await confirmButton());
    expect(await screen.findByText("Account linked")).toBeInTheDocument();
  });

  it("never offers to confirm a link it cannot describe, and can load it again", async () => {
    mockApi.previewChannelBinding.mockResolvedValue({ ...PREVIEW, channel_user_id: "" });
    renderPage("tok");
    const retry = await screen.findByRole("button", { name: "Try again" }, { timeout: 5000 });
    expect(screen.queryByRole("button", { name: "Link account" })).toBeNull();
    mockApi.previewChannelBinding.mockResolvedValue(PREVIEW);
    await waitFor(() => expect(retry).toBeEnabled());
    fireEvent.click(retry);
    expect(await confirmButton()).toBeInTheDocument();
  });
});
