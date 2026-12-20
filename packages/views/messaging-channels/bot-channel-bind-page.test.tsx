import { StrictMode } from "react";
import { fireEvent, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { api, ApiError } from "@multica/core/api";
import { renderWithI18n } from "../test/i18n";
import { BotChannelBindPage } from "./bot-channel-bind-page";

const auth = vi.hoisted(() => ({
  user: null as { id: string } | null,
  isLoading: false,
}));
const push = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (state: typeof auth) => unknown) => selector(auth),
}));
vi.mock("../navigation/context", () => ({
  useNavigation: () => ({ push }),
}));
vi.mock("@multica/core/api", async (original) => ({
  ...(await original<typeof import("@multica/core/api")>()),
  api: { redeemChannelBindingToken: vi.fn() },
}));

describe("messaging channel binding", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    auth.user = null;
  });

  it.each([["max", "MAX"], ["express", "eXpress"]] as const)(
    "preserves an unauthenticated %s binding link through sign-in",
    (provider, display) => {
      renderWithI18n(<BotChannelBindPage provider={provider} token="abc +/" />);
      expect(screen.getByRole("heading")).toHaveTextContent(`Link your ${display} account`);
      fireEvent.click(screen.getByRole("button", { name: "Sign in" }));
      const expected = `/${provider}/bind?token=abc%20%2B%2F`;
      expect(push).toHaveBeenCalledWith(`/login?next=${encodeURIComponent(expected)}`);
      expect(api.redeemChannelBindingToken).not.toHaveBeenCalled();
    },
  );

  it.each(["max", "express"] as const)("redeems a %s token only once in StrictMode", async (provider) => {
    auth.user = { id: "u1" };
    vi.mocked(api.redeemChannelBindingToken).mockResolvedValue({
      status: "bound",
      workspace_id: "ws-1",
      installation_id: "i1",
    });
    renderWithI18n(
      <StrictMode><BotChannelBindPage provider={provider} token="single-use" /></StrictMode>,
    );
    expect(await screen.findByText("Account linked")).toBeInTheDocument();
    expect(api.redeemChannelBindingToken).toHaveBeenCalledExactlyOnceWith(provider, "single-use");
  });

  it.each([
    [400, /invalid or expired/],
    [403, /isn't a member/],
    [409, /already linked/],
    [503, /Something went wrong/],
  ] as const)("reports a binding failure with HTTP status %s", async (status, message) => {
    auth.user = { id: "u1" };
    vi.mocked(api.redeemChannelBindingToken).mockRejectedValue(new ApiError("private detail", status, ""));
    renderWithI18n(<BotChannelBindPage provider="express" token="tok" />);
    expect(await screen.findByRole("alert")).toHaveTextContent(message);
  });
});
