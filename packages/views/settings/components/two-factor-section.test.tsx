import type { ReactNode } from "react";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent, { type UserEvent } from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterAll, afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { toast } from "sonner";
import { api } from "@multica/core/api";
import { ApiClient, ApiError } from "@multica/core/api/client";
import type { TwoFactorStatus } from "@multica/core/types";
import { copyText } from "@multica/ui/lib/clipboard";
import { renderWithI18n } from "../../test/i18n";
import { TwoFactorSection } from "./two-factor-section";

vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: {
    getTwoFactorStatus: vi.fn(),
    sendTwoFactorEmailCode: vi.fn(),
    setupTwoFactorTotp: vi.fn(),
    confirmTwoFactorTotp: vi.fn(),
    regenerateTwoFactorRecoveryCodes: vi.fn(),
    disableTwoFactor: vi.fn(),
  },
}));

let reducedMotion = false;
vi.mock("@multica/core/appearance", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/appearance")>()),
  useReducedMotion: () => reducedMotion,
}));

// The signed-in account, in the auth store's callable-plus-getState shape.
const authState = { user: { id: "user-a", email: "a@example.com" } };
vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign((selector: (s: typeof authState) => unknown) => selector(authState), {
    getState: () => authState,
  }),
}));

vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));
vi.mock("@multica/ui/lib/clipboard", () => ({ copyText: vi.fn() }));
vi.mock("react-qr-code", () => ({
  QRCode: ({ value }: { value: string }) => <div data-testid="qr-code" data-value={value} />,
}));

// The shared Dialog is a Base UI portal; the flow lives in its body. The
// stand-in keeps the two ways out a real one has (Escape or a click outside,
// and the corner button) so a dialog that must stay open can be seen to.
vi.mock("@multica/ui/components/ui/dialog", () => ({
  Dialog: ({
    children,
    open,
    onOpenChange,
  }: {
    children: ReactNode;
    open: boolean;
    onOpenChange: (open: boolean) => void;
  }) =>
    open ? (
      <div role="dialog">
        {children}
        <button type="button" onClick={() => onOpenChange(false)}>
          dismiss
        </button>
      </div>
    ) : null,
  DialogContent: ({
    children,
    showCloseButton = true,
  }: {
    children: ReactNode;
    showCloseButton?: boolean;
  }) => <div data-close-button={String(showCloseButton)}>{children}</div>,
  DialogHeader: ({ children }: { children: ReactNode }) => <div>{children}</div>,
  DialogTitle: ({ children }: { children: ReactNode }) => <h1>{children}</h1>,
  DialogDescription: ({ children }: { children: ReactNode }) => <p>{children}</p>,
  DialogFooter: ({ children }: { children: ReactNode }) => <div>{children}</div>,
}));

const off: TwoFactorStatus = {
  available: true,
  enabled: false,
  enabled_at: null,
  recovery_codes_remaining: 0,
};
const on: TwoFactorStatus = {
  available: true,
  enabled: true,
  enabled_at: "2026-05-01T12:00:00Z",
  recovery_codes_remaining: 8,
};
const SECRET = "JBSWY3DPEHPK3PXP";
const OTPAUTH_URL = `otpauth://totp/Multica:a@example.com?secret=${SECRET}&issuer=Multica`;
const CODES = Array.from({ length: 10 }, (_, i) => `AAAA-BBBB-CCCC-00${String(i).padStart(2, "0")}`);
const NEW_CODES = CODES.map((code) => code.replace("AAAA", "ZZZZ"));

function renderSection() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  const view = renderWithI18n(
    <QueryClientProvider client={qc}>
      <TwoFactorSection />
    </QueryClientProvider>,
  );
  return { ...view, qc };
}

const dialog = () => within(screen.getByRole("dialog"));
const invalidCode = () => new ApiError("invalid code", 400, "Bad Request", { code: "invalid_code" });

async function openSetup(user: UserEvent) {
  await user.click(await screen.findByRole("button", { name: "Turn on" }));
  await dialog().findByText("We sent a verification code to a@example.com. Enter it to continue.");
}

async function reachAuthenticatorStep(user: UserEvent) {
  await openSetup(user);
  await user.type(dialog().getByLabelText("Verification code"), "123456");
  await user.click(dialog().getByRole("button", { name: "Continue" }));
  await dialog().findByTestId("qr-code");
}

describe("TwoFactorSection", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    reducedMotion = false;
    vi.mocked(api.getTwoFactorStatus).mockResolvedValue(off);
    vi.mocked(api.sendTwoFactorEmailCode).mockResolvedValue(undefined);
    vi.mocked(api.setupTwoFactorTotp).mockResolvedValue({
      secret: SECRET,
      otpauth_url: OTPAUTH_URL,
      expires_in: 900,
    });
    vi.mocked(api.confirmTwoFactorTotp).mockResolvedValue(CODES);
    vi.mocked(api.regenerateTwoFactorRecoveryCodes).mockResolvedValue(NEW_CODES);
    vi.mocked(api.disableTwoFactor).mockResolvedValue(off);
    vi.mocked(copyText).mockResolvedValue(true);
  });
  afterEach(() => vi.unstubAllGlobals());
  // input-otp re-syncs its selection on short timers after every change and
  // never clears them. Let the last test's fire before jsdom is torn down.
  afterAll(() => new Promise<void>((resolve) => setTimeout(resolve, 100)));

  describe("availability", () => {
    it("renders nothing while the server has the feature off", async () => {
      vi.mocked(api.getTwoFactorStatus).mockResolvedValue({ ...off, available: false });
      const { container } = renderSection();
      await waitFor(() => expect(api.getTwoFactorStatus).toHaveBeenCalled());
      expect(container).toBeEmptyDOMElement();
      expect(screen.queryByText("Two-step verification")).not.toBeInTheDocument();
    });

    it("renders nothing against a server that does not know the endpoint", async () => {
      const fetchMock = vi.fn().mockImplementation(async () =>
        new Response(JSON.stringify({ error: "not found" }), {
          status: 404,
          headers: { "Content-Type": "application/json" },
        }),
      );
      vi.stubGlobal("fetch", fetchMock);
      const client = new ApiClient("https://api.example.test");
      vi.mocked(api.getTwoFactorStatus).mockImplementation(() => client.getTwoFactorStatus());

      const { container } = renderSection();
      await waitFor(() => expect(fetchMock).toHaveBeenCalled());
      await waitFor(() => expect(container).toBeEmptyDOMElement());
    });

    it("renders nothing while the status is loading or could not be read", async () => {
      vi.mocked(api.getTwoFactorStatus).mockRejectedValue(new Error("network"));
      const { container } = renderSection();
      expect(container).toBeEmptyDOMElement();
      await waitFor(() => expect(api.getTwoFactorStatus).toHaveBeenCalled());
      expect(container).toBeEmptyDOMElement();
    });
  });

  describe("turning it on", () => {
    it("goes from the emailed code through the authenticator to recovery codes that must be saved", async () => {
      vi.mocked(api.getTwoFactorStatus).mockResolvedValueOnce(off).mockResolvedValue({
        ...on,
        recovery_codes_remaining: 10,
      });
      const user = userEvent.setup();
      renderSection();

      expect(await screen.findByText("Two-step verification")).toBeInTheDocument();
      expect(
        screen.getByText("Ask for a code from an authenticator app each time you sign in."),
      ).toBeInTheDocument();
      expect(screen.queryByText("Recovery codes")).not.toBeInTheDocument();
      expect(api.sendTwoFactorEmailCode).not.toHaveBeenCalled();

      // (a) Opening the dialog sends the code; nothing to click first.
      await openSetup(user);
      expect(api.sendTwoFactorEmailCode).toHaveBeenCalledTimes(1);
      expect(dialog().getByRole("button", { name: "Resend in 60s" })).toBeDisabled();
      expect(dialog().getByRole("button", { name: "Continue" })).toBeDisabled();

      await user.type(dialog().getByLabelText("Verification code"), "123456");
      await user.click(dialog().getByRole("button", { name: "Continue" }));

      // (b) The secret, as a QR code and as text to type or copy.
      expect(await dialog().findByTestId("qr-code")).toHaveAttribute("data-value", OTPAUTH_URL);
      expect(api.setupTwoFactorTotp).toHaveBeenCalledWith("123456");
      expect(dialog().getByText(SECRET)).toBeInTheDocument();
      const copyKey = dialog().getByRole("button", { name: "Copy key" });
      await user.click(copyKey);
      expect(copyText).toHaveBeenCalledWith(SECRET);
      await waitFor(() =>
        expect(copyKey.querySelector("[data-slot='copy-check-icon']")).toHaveAttribute("data-copied"),
      );
      expect(dialog().getByRole("button", { name: "Turn on" })).toBeDisabled();

      await user.type(dialog().getByLabelText("Authenticator code"), "654321");
      await user.click(dialog().getByRole("button", { name: "Turn on" }));

      // (c) The recovery codes, shown this once.
      expect(await dialog().findByText(CODES[0]!)).toBeInTheDocument();
      expect(dialog().getByText("Save your recovery codes")).toBeInTheDocument();
      expect(api.confirmTwoFactorTotp).toHaveBeenCalledWith("654321");
      for (const code of CODES) expect(dialog().getByText(code)).toBeInTheDocument();
      expect(dialog().queryByTestId("qr-code")).not.toBeInTheDocument();

      // The section behind already shows the account as protected.
      expect(await screen.findByText("10 unused")).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Turn off" })).toBeInTheDocument();

      // Neither Escape, a click outside, nor a corner button gets rid of them.
      expect(screen.getByRole("dialog").querySelector("[data-close-button]")).toHaveAttribute(
        "data-close-button",
        "false",
      );
      await user.click(dialog().getByRole("button", { name: "dismiss" }));
      expect(dialog().getByText(CODES[0]!)).toBeInTheDocument();

      const copyCodes = dialog().getByRole("button", { name: "Copy" });
      await user.click(copyCodes);
      expect(copyText).toHaveBeenLastCalledWith(CODES.join("\n"));
      await waitFor(() =>
        expect(copyCodes.querySelector("[data-slot='copy-check-icon']")).toHaveAttribute("data-copied"),
      );

      await user.click(dialog().getByRole("button", { name: "I've saved these codes" }));
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    });

    it("downloads the recovery codes as a text file", async () => {
      const createObjectURL = vi.spyOn(URL, "createObjectURL").mockReturnValue("blob:recovery-codes");
      const revokeObjectURL = vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => {});
      const clicked: { download: string; href: string }[] = [];
      const click = vi
        .spyOn(HTMLAnchorElement.prototype, "click")
        .mockImplementation(function (this: HTMLAnchorElement) {
          clicked.push({ download: this.download, href: this.href });
        });
      const user = userEvent.setup();
      renderSection();

      try {
        await reachAuthenticatorStep(user);
        await user.type(dialog().getByLabelText("Authenticator code"), "654321");
        await user.click(dialog().getByRole("button", { name: "Turn on" }));
        await user.click(await dialog().findByRole("button", { name: "Download" }));

        expect(clicked).toEqual([{ download: "multica-recovery-codes.txt", href: "blob:recovery-codes" }]);
        const blob = createObjectURL.mock.calls[0]![0] as Blob;
        expect(blob.type).toBe("text/plain;charset=utf-8");
        expect(await blob.text()).toBe(`${CODES.join("\n")}\n`);
      } finally {
        click.mockRestore();
        createObjectURL.mockRestore();
        revokeObjectURL.mockRestore();
      }
    });

    it("says so when the recovery codes could not be copied", async () => {
      const user = userEvent.setup();
      renderSection();

      await reachAuthenticatorStep(user);
      await user.type(dialog().getByLabelText("Authenticator code"), "654321");
      await user.click(dialog().getByRole("button", { name: "Turn on" }));
      vi.mocked(copyText).mockResolvedValue(false);
      await user.click(await dialog().findByRole("button", { name: "Copy" }));

      await waitFor(() =>
        expect(toast.error).toHaveBeenCalledWith("Couldn't copy. Select the text and copy it manually."),
      );
    });

    it("keeps the email step on a wrong emailed code", async () => {
      vi.mocked(api.setupTwoFactorTotp).mockRejectedValueOnce(invalidCode());
      const user = userEvent.setup();
      renderSection();

      await openSetup(user);
      await user.type(dialog().getByLabelText("Verification code"), "000000");
      await user.click(dialog().getByRole("button", { name: "Continue" }));

      expect(await dialog().findByRole("alert")).toHaveTextContent("Invalid or expired code.");
      expect(dialog().getByLabelText("Verification code")).toHaveValue("");
      expect(dialog().queryByTestId("qr-code")).not.toBeInTheDocument();
    });

    it("uses the code already sent when the dialog is reopened within a minute", async () => {
      vi.mocked(api.sendTwoFactorEmailCode).mockRejectedValueOnce(
        new ApiError("slow down", 429, "Too Many Requests", { error: "slow down" }, 42_000),
      );
      const user = userEvent.setup();
      renderSection();

      await openSetup(user);

      expect(dialog().getByRole("button", { name: "Resend in 42s" })).toBeDisabled();
      expect(dialog().queryByRole("alert")).not.toBeInTheDocument();
    });

    it("says so when the code could not be sent, and sends again on request", async () => {
      vi.mocked(api.sendTwoFactorEmailCode).mockRejectedValueOnce(new Error("network"));
      const user = userEvent.setup();
      renderSection();

      await user.click(await screen.findByRole("button", { name: "Turn on" }));
      expect(await dialog().findByRole("alert")).toHaveTextContent("Couldn't send the code.");
      expect(dialog().queryByText(/We sent a verification code/)).not.toBeInTheDocument();

      await user.click(dialog().getByRole("button", { name: "Resend code" }));

      await dialog().findByText("We sent a verification code to a@example.com. Enter it to continue.");
      expect(api.sendTwoFactorEmailCode).toHaveBeenCalledTimes(2);
      expect(dialog().queryByRole("alert")).not.toBeInTheDocument();
    });

    it("keeps the authenticator step on a wrong code", async () => {
      vi.mocked(api.confirmTwoFactorTotp).mockRejectedValueOnce(invalidCode());
      const user = userEvent.setup();
      renderSection();

      await reachAuthenticatorStep(user);
      await user.type(dialog().getByLabelText("Authenticator code"), "000000");
      await user.click(dialog().getByRole("button", { name: "Turn on" }));

      expect(await dialog().findByRole("alert")).toHaveTextContent("That code didn't work. Try again.");
      expect(dialog().getByTestId("qr-code")).toBeInTheDocument();
      expect(dialog().getByLabelText("Authenticator code")).toHaveValue("");
      expect(dialog().queryByText("Save your recovery codes")).not.toBeInTheDocument();
    });

    it("starts over with a new emailed code when the setup timed out", async () => {
      vi.mocked(api.confirmTwoFactorTotp).mockRejectedValueOnce(
        new ApiError("setup expired", 400, "Bad Request", { code: "two_factor_setup_expired" }),
      );
      const user = userEvent.setup();
      renderSection();

      await reachAuthenticatorStep(user);
      await user.type(dialog().getByLabelText("Authenticator code"), "654321");
      await user.click(dialog().getByRole("button", { name: "Turn on" }));

      expect(await dialog().findByRole("alert")).toHaveTextContent("Setup timed out. Start again.");
      expect(dialog().queryByTestId("qr-code")).not.toBeInTheDocument();
      expect(dialog().getByLabelText("Verification code")).toHaveValue("");
      await waitFor(() => expect(api.sendTwoFactorEmailCode).toHaveBeenCalledTimes(2));
    });

    it("can be cancelled before anything is turned on", async () => {
      reducedMotion = true;
      const user = userEvent.setup();
      renderSection();

      await reachAuthenticatorStep(user);
      await user.click(dialog().getByRole("button", { name: "Cancel" }));

      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      expect(api.confirmTwoFactorTotp).not.toHaveBeenCalled();
      expect(screen.getByRole("button", { name: "Turn on" })).toBeInTheDocument();
    });
  });

  describe("while it is on", () => {
    beforeEach(() => {
      vi.mocked(api.getTwoFactorStatus).mockResolvedValue(on);
    });

    it("shows since when and how many recovery codes are left", async () => {
      renderSection();

      const since = new Intl.DateTimeFormat("en", { dateStyle: "medium" }).format(new Date(on.enabled_at!));
      expect(await screen.findByText(`On since ${since}`)).toBeInTheDocument();
      expect(screen.getByText("8 unused")).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Turn off" })).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Regenerate" })).toBeInTheDocument();
      expect(screen.queryByText(/Running low/)).not.toBeInTheDocument();
    });

    it.each([2, 1, 0])("nudges to regenerate with %i recovery codes left", async (remaining) => {
      vi.mocked(api.getTwoFactorStatus).mockResolvedValue({ ...on, recovery_codes_remaining: remaining });
      renderSection();

      expect(await screen.findByText(`${remaining} unused`)).toBeInTheDocument();
      expect(screen.getByRole("status")).toHaveTextContent("Running low. Regenerate to get a new set.");
    });

    it("says it is on without a date when the server sent none it can read", async () => {
      vi.mocked(api.getTwoFactorStatus).mockResolvedValue({ ...on, enabled_at: "not a date" });
      renderSection();

      expect(await screen.findByText("On")).toBeInTheDocument();
    });

    it("regenerates the recovery codes after an authenticator code and shows the new ones once", async () => {
      const user = userEvent.setup();
      renderSection();

      await user.click(await screen.findByRole("button", { name: "Regenerate" }));
      expect(dialog().getByText("Regenerate recovery codes")).toBeInTheDocument();
      expect(dialog().getByText("Your current recovery codes will stop working.")).toBeInTheDocument();
      const submit = dialog().getByRole("button", { name: "Regenerate" });
      expect(submit).toBeDisabled();
      expect(api.regenerateTwoFactorRecoveryCodes).not.toHaveBeenCalled();

      await user.type(dialog().getByLabelText("Authenticator code"), "654321");
      await user.click(submit);

      expect(await dialog().findByText(NEW_CODES[0]!)).toBeInTheDocument();
      expect(dialog().getByText("Save your recovery codes")).toBeInTheDocument();
      expect(api.regenerateTwoFactorRecoveryCodes).toHaveBeenCalledWith({ method: "totp", code: "654321" });
      for (const code of NEW_CODES) expect(dialog().getByText(code)).toBeInTheDocument();
      // The count on the row is read again from the server.
      await waitFor(() => expect(api.getTwoFactorStatus).toHaveBeenCalledTimes(2));

      await user.click(dialog().getByRole("button", { name: "dismiss" }));
      expect(dialog().getByText(NEW_CODES[0]!)).toBeInTheDocument();
      await user.click(dialog().getByRole("button", { name: "I've saved these codes" }));
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    });

    it("regenerates with a recovery code, sent as typed", async () => {
      const user = userEvent.setup();
      renderSection();

      await user.click(await screen.findByRole("button", { name: "Regenerate" }));
      await user.click(dialog().getByRole("button", { name: "Use a recovery code" }));
      await user.type(dialog().getByLabelText("Recovery code"), " aaaa-bbbb-cccc-0001 ");
      await user.click(dialog().getByRole("button", { name: "Regenerate" }));

      await dialog().findByText(NEW_CODES[0]!);
      expect(api.regenerateTwoFactorRecoveryCodes).toHaveBeenCalledWith({
        method: "recovery_code",
        code: "aaaa-bbbb-cccc-0001",
      });
    });

    it("turns it off after a code and goes back to the off state", async () => {
      const user = userEvent.setup();
      renderSection();

      await user.click(await screen.findByRole("button", { name: "Turn off" }));
      expect(dialog().getByText("Turn off two-step verification")).toBeInTheDocument();
      expect(dialog().getByText("Signing in will no longer ask for a second code.")).toBeInTheDocument();
      expect(api.disableTwoFactor).not.toHaveBeenCalled();

      await user.type(dialog().getByLabelText("Authenticator code"), "654321");
      await user.click(dialog().getByRole("button", { name: "Turn off" }));

      await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
      expect(api.disableTwoFactor).toHaveBeenCalledWith({ method: "totp", code: "654321" });
      expect(toast.success).toHaveBeenCalledWith("Two-step verification turned off");
      expect(await screen.findByRole("button", { name: "Turn on" })).toBeInTheDocument();
      expect(screen.queryByText("Recovery codes")).not.toBeInTheDocument();
    });

    it("stays on after a wrong code", async () => {
      vi.mocked(api.disableTwoFactor).mockRejectedValueOnce(invalidCode());
      const user = userEvent.setup();
      renderSection();

      await user.click(await screen.findByRole("button", { name: "Turn off" }));
      await user.type(dialog().getByLabelText("Authenticator code"), "000000");
      await user.click(dialog().getByRole("button", { name: "Turn off" }));

      expect(await dialog().findByRole("alert")).toHaveTextContent("That code didn't work. Try again.");
      expect(dialog().getByLabelText("Authenticator code")).toHaveValue("");
      expect(toast.success).not.toHaveBeenCalled();
      expect(screen.getByText("8 unused")).toBeInTheDocument();
    });

    it("says when to try again after too many wrong codes", async () => {
      vi.mocked(api.regenerateTwoFactorRecoveryCodes).mockRejectedValueOnce(
        new ApiError("locked", 429, "Too Many Requests", { code: "two_factor_locked" }),
      );
      const user = userEvent.setup();
      renderSection();

      await user.click(await screen.findByRole("button", { name: "Regenerate" }));
      await user.type(dialog().getByLabelText("Authenticator code"), "000000");
      await user.click(dialog().getByRole("button", { name: "Regenerate" }));

      expect(await dialog().findByRole("alert")).toHaveTextContent("Too many wrong codes. Try again later.");
    });
  });
});
