import { fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../test/i18n";

const apiMocks = vi.hoisted(() => ({
  createCliLoginCode: vi.fn(),
}));

vi.mock("@multica/core/api", async () => {
  const { ApiError } =
    await vi.importActual<typeof import("@multica/core/api")>("@multica/core/api");
  return { ApiError, api: apiMocks };
});

const clipboardMocks = vi.hoisted(() => ({
  copyText: vi.fn(),
}));

vi.mock("@multica/ui/lib/clipboard", () => clipboardMocks);

import { ApiError } from "@multica/core/api";
import { CliRemoteAuthorizePage } from "./cli-remote-authorize-page";

// RFC 7636 Appendix B challenge.
const CHALLENGE = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM";
const CODE = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";

function renderPage(codeChallenge = CHALLENGE, onSwitchAccount = vi.fn()) {
  renderWithI18n(
    <CliRemoteAuthorizePage
      email="user@example.com"
      codeChallenge={codeChallenge}
      onSwitchAccount={onSwitchAccount}
    />,
  );
  return { onSwitchAccount };
}

describe("CliRemoteAuthorizePage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    clipboardMocks.copyText.mockResolvedValue(true);
  });

  it("mints a code only after explicit approval, then shows and copies it", async () => {
    apiMocks.createCliLoginCode.mockResolvedValueOnce({ code: CODE, expires_in: 300 });
    renderPage();

    expect(screen.getByText(/user@example.com/)).toBeInTheDocument();
    expect(screen.getByText(/close this page/)).toBeInTheDocument();
    expect(apiMocks.createCliLoginCode).not.toHaveBeenCalled();
    expect(screen.queryByTestId("cli-remote-code")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Authorize" }));

    expect(await screen.findByTestId("cli-remote-code")).toHaveTextContent(CODE);
    expect(apiMocks.createCliLoginCode).toHaveBeenCalledWith(CHALLENGE);
    expect(screen.getByText(/expires in 5 min/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Copy code" }));
    await waitFor(() => expect(clipboardMocks.copyText).toHaveBeenCalledWith(CODE));
  });

  it("keeps the approval screen and shows the error when minting fails", async () => {
    apiMocks.createCliLoginCode.mockRejectedValueOnce(new Error("rate limited"));
    renderPage();

    fireEvent.click(screen.getByRole("button", { name: "Authorize" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("rate limited");
    expect(screen.queryByTestId("cli-remote-code")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Authorize" })).toBeEnabled();
  });

  it("tells the user the link is used up when its login already succeeded", async () => {
    apiMocks.createCliLoginCode.mockRejectedValueOnce(
      new ApiError("this sign-in link has already been used", 410, "Gone"),
    );
    renderPage();

    fireEvent.click(screen.getByRole("button", { name: "Authorize" }));

    expect(await screen.findByText("Sign-in link already used")).toBeInTheDocument();
    expect(screen.getByText(/run multica login --remote/)).toBeInTheDocument();
    expect(screen.queryByTestId("cli-remote-code")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Authorize" })).not.toBeInTheDocument();
  });

  it("treats an unreadable mint response as a failure instead of showing an empty code", async () => {
    apiMocks.createCliLoginCode.mockResolvedValueOnce({ code: "", expires_in: 0 });
    renderPage();

    fireEvent.click(screen.getByRole("button", { name: "Authorize" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Could not create a sign-in code",
    );
    expect(screen.queryByTestId("cli-remote-code")).not.toBeInTheDocument();
  });

  it.each(["", "short", `${CHALLENGE}x`, `${CHALLENGE.slice(0, 42)}=`])(
    "refuses a malformed challenge %j without offering approval",
    (challenge) => {
      renderPage(challenge);

      expect(screen.getByText("Incomplete sign-in link")).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Authorize" })).not.toBeInTheDocument();
      expect(apiMocks.createCliLoginCode).not.toHaveBeenCalled();
    },
  );

  it("offers switching accounts before approval", () => {
    const { onSwitchAccount } = renderPage();

    fireEvent.click(screen.getByRole("button", { name: "Switch account" }));

    expect(onSwitchAccount).toHaveBeenCalledTimes(1);
  });
});
