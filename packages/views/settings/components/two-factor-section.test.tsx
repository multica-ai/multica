import type { ReactNode } from "react";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent, { type UserEvent } from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterAll, afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { toast } from "sonner";
import { api } from "@multica/core/api";
import { ApiClient, ApiError } from "@multica/core/api/client";
import type { PasskeyCeremony, TwoFactorPasskey, TwoFactorStatus } from "@multica/core/types";
import { copyText } from "@multica/ui/lib/clipboard";
import { createPasskey, getPasskey, passkeysUsable } from "../../auth/passkey";
import { renderWithI18n } from "../../test/i18n";
import { TwoFactorSection } from "./two-factor-section";

vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: {
    getTwoFactorStatus: vi.fn(),
    sendTwoFactorEmailCode: vi.fn(),
    setupTwoFactorTotp: vi.fn(),
    confirmTwoFactorTotp: vi.fn(),
    removeTwoFactorTotp: vi.fn(),
    beginTwoFactorPasskeyRegistration: vi.fn(),
    finishTwoFactorPasskeyRegistration: vi.fn(),
    beginTwoFactorPasskeyVerification: vi.fn(),
    renameTwoFactorPasskey: vi.fn(),
    removeTwoFactorPasskey: vi.fn(),
    regenerateTwoFactorRecoveryCodes: vi.fn(),
    disableTwoFactor: vi.fn(),
  },
}));

// The browser's side of a passkey never runs here: the module that talks to
// WebAuthn is replaced whole.
vi.mock("../../auth/passkey", () => ({
  passkeysUsable: vi.fn(),
  createPasskey: vi.fn(),
  getPasskey: vi.fn(),
  isPasskeyPromptDismissed: (err: unknown) => err instanceof Error && err.name === "NotAllowedError",
  isPasskeyAlreadyOnDevice: (err: unknown) => err instanceof Error && err.name === "InvalidStateError",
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
  totp_available: true,
  totp_enabled: false,
  totp_enabled_at: null,
  passkeys_available: false,
  passkeys: [],
};
// On with an authenticator app, the only method before passkeys.
const on: TwoFactorStatus = {
  available: true,
  enabled: true,
  enabled_at: "2026-05-01T12:00:00Z",
  recovery_codes_remaining: 8,
  totp_available: true,
  totp_enabled: true,
  totp_enabled_at: "2026-05-01T12:00:00Z",
  passkeys_available: false,
  passkeys: [],
};
const laptop: TwoFactorPasskey = {
  id: "passkey-laptop",
  name: "Work laptop",
  created_at: "2026-06-02T09:00:00Z",
  last_used_at: "2026-06-20T18:30:00Z",
};
const phone: TwoFactorPasskey = {
  id: "passkey-phone",
  name: "Phone",
  created_at: "2026-06-10T09:00:00Z",
  last_used_at: null,
};
const CREATION: PasskeyCeremony = {
  ceremony: "ceremony-create",
  options: { challenge: "create-challenge", rp: { id: "example.test" } },
  expires_in: 300,
};
const ASSERTION: PasskeyCeremony = {
  ceremony: "ceremony-get",
  options: { challenge: "get-challenge", rpId: "example.test" },
  expires_in: 300,
};
const CREATED = { id: "credential-new", type: "public-key", response: { attestationObject: "AAAA" } };
const ASSERTED = { id: "credential-laptop", type: "public-key", response: { signature: "BBBB" } };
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

// The rare and destructive actions sit in menus: one for two-step
// verification itself, one per passkey, one for the authenticator app.
const SECTION_MENU = "More actions";
const TURN_OFF = "Turn off two-step verification";
const menuFor = (name: string) => `Actions for ${name}`;

async function openMenu(user: UserEvent, menu: string) {
  await user.click(await screen.findByRole("button", { name: menu }));
  await screen.findByRole("menu");
}

async function closeMenu(user: UserEvent) {
  await user.keyboard("{Escape}");
  await waitFor(() => expect(screen.queryByRole("menu")).not.toBeInTheDocument());
}

async function pick(user: UserEvent, menu: string, item: string) {
  await openMenu(user, menu);
  await user.click(screen.getByRole("menuitem", { name: item }));
}
const invalidCode = () => new ApiError("invalid code", 400, "Bad Request", { code: "invalid_code" });
const promptDismissed = () => Object.assign(new Error("dismissed"), { name: "NotAllowedError" });
const mediumDate = (value: string) =>
  new Intl.DateTimeFormat("en", { dateStyle: "medium" }).format(new Date(value));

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
    vi.mocked(api.removeTwoFactorTotp).mockResolvedValue(null);
    vi.mocked(api.removeTwoFactorPasskey).mockResolvedValue(null);
    vi.mocked(api.beginTwoFactorPasskeyRegistration).mockResolvedValue(CREATION);
    vi.mocked(api.finishTwoFactorPasskeyRegistration).mockResolvedValue({
      passkey: phone,
      recovery_codes: [],
    });
    vi.mocked(api.beginTwoFactorPasskeyVerification).mockResolvedValue(ASSERTION);
    vi.mocked(api.renameTwoFactorPasskey).mockImplementation(async (id, name) => ({ ...phone, id, name }));
    vi.mocked(passkeysUsable).mockReturnValue(false);
    vi.mocked(createPasskey).mockReset().mockResolvedValue(CREATED);
    vi.mocked(getPasskey).mockReset().mockResolvedValue(ASSERTED);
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
      expect(api.setupTwoFactorTotp).toHaveBeenCalledWith({ emailCode: "123456" });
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
      expect(screen.getByText("On")).toBeInTheDocument();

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

      // The section says it is on; the authenticator app says since when.
      expect(await screen.findByText("On")).toBeInTheDocument();
      expect(screen.getByText(`On since ${mediumDate(on.totp_enabled_at!)}`)).toBeInTheDocument();
      expect(screen.queryByText("Passkeys")).not.toBeInTheDocument();
      // The authenticator app is the only method, so it cannot be removed.
      expect(
        screen.queryByRole("button", { name: menuFor("Authenticator app") }),
      ).not.toBeInTheDocument();
      expect(screen.getByText("8 unused")).toBeInTheDocument();
      expect(screen.getByRole("button", { name: SECTION_MENU })).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Regenerate" })).toBeInTheDocument();
      expect(screen.queryByText(/Running low/)).not.toBeInTheDocument();
    });

    it.each([2, 1, 0])("nudges to regenerate with %i recovery codes left", async (remaining) => {
      vi.mocked(api.getTwoFactorStatus).mockResolvedValue({ ...on, recovery_codes_remaining: remaining });
      renderSection();

      expect(await screen.findByText(`${remaining} unused`)).toBeInTheDocument();
      expect(screen.getByRole("status")).toHaveTextContent("Running low. Regenerate to get a new set.");
    });

    it("says the authenticator app is on without a date when the server sent none it can read", async () => {
      vi.mocked(api.getTwoFactorStatus).mockResolvedValue({ ...on, totp_enabled_at: "not a date" });
      renderSection();

      // The section's own badge, and the authenticator app's line.
      expect(await screen.findAllByText("On")).toHaveLength(2);
      expect(screen.queryByText(/^On since/)).not.toBeInTheDocument();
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

      // Turning it off is the one thing in the section's menu.
      await openMenu(user, SECTION_MENU);
      expect(screen.getAllByRole("menuitem")).toHaveLength(1);
      await user.click(screen.getByRole("menuitem", { name: TURN_OFF }));
      expect(dialog().getByText("Turn off two-step verification")).toBeInTheDocument();
      expect(dialog().getByText("Signing in will no longer ask for a second step.")).toBeInTheDocument();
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

      await pick(user, SECTION_MENU, TURN_OFF);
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

  describe("passkeys", () => {
    const offWithPasskeys: TwoFactorStatus = { ...off, passkeys_available: true };
    const onAuthenticatorOnly: TwoFactorStatus = { ...on, passkeys_available: true };
    const onWithBoth: TwoFactorStatus = { ...on, passkeys_available: true, passkeys: [laptop, phone] };
    const onPasskeyOnly: TwoFactorStatus = {
      ...on,
      totp_enabled: false,
      totp_enabled_at: null,
      passkeys_available: true,
      passkeys: [laptop],
    };
    const passkeyProof = { method: "passkey", ceremony: "ceremony-get", credential: ASSERTED };

    beforeEach(() => {
      vi.mocked(passkeysUsable).mockReturnValue(true);
    });

    describe("rows", () => {
      it("offers a passkey and an authenticator app while it is off", async () => {
        vi.mocked(api.getTwoFactorStatus).mockResolvedValue(offWithPasskeys);
        renderSection();

        expect(await screen.findByRole("button", { name: "Add passkey" })).toBeInTheDocument();
        expect(screen.getByText("Passkey")).toBeInTheDocument();
        expect(
          screen.getByText("Sign in with your fingerprint, face or screen lock."),
        ).toBeInTheDocument();
        expect(screen.getByText("Authenticator app")).toBeInTheDocument();
        expect(screen.getByRole("button", { name: "Turn on" })).toBeInTheDocument();
        expect(screen.queryByText("Recovery codes")).not.toBeInTheDocument();
      });

      it("leaves passkeys out on a server that cannot use them", async () => {
        renderSection();

        expect(await screen.findByRole("button", { name: "Turn on" })).toBeInTheDocument();
        expect(screen.queryByText("Passkey")).not.toBeInTheDocument();
        expect(screen.queryByRole("button", { name: "Add passkey" })).not.toBeInTheDocument();
      });

      it("points to a browser where a passkey cannot be created", async () => {
        vi.mocked(passkeysUsable).mockReturnValue(false);
        vi.mocked(api.getTwoFactorStatus).mockResolvedValue(offWithPasskeys);
        renderSection();

        expect(
          await screen.findByText("To add a passkey, open settings in a browser that supports passkeys."),
        ).toBeInTheDocument();
        expect(screen.queryByRole("button", { name: "Add passkey" })).not.toBeInTheDocument();
        expect(screen.getByRole("button", { name: "Turn on" })).toBeInTheDocument();
      });

      it("lists each passkey with when it was added and last used", async () => {
        vi.mocked(api.getTwoFactorStatus).mockResolvedValue(onWithBoth);
        renderSection();

        expect(await screen.findByText("Work laptop")).toBeInTheDocument();
        expect(
          screen.getByText(
            `Added ${mediumDate(laptop.created_at)} · Last used ${mediumDate(laptop.last_used_at!)}`,
          ),
        ).toBeInTheDocument();
        expect(screen.getByText("Phone")).toBeInTheDocument();
        expect(
          screen.getByText(`Added ${mediumDate(phone.created_at)} · Not used yet`),
        ).toBeInTheDocument();
        // What adds or renews stays in sight; renaming and removing wait in
        // each method's menu.
        for (const name of [
          "Add passkey",
          menuFor("Work laptop"),
          menuFor("Phone"),
          menuFor("Authenticator app"),
          "Regenerate",
          SECTION_MENU,
        ]) {
          expect(screen.getByRole("button", { name })).toBeInTheDocument();
        }
        expect(screen.queryByRole("button", { name: "Remove" })).not.toBeInTheDocument();
        expect(screen.queryByRole("button", { name: "Turn off" })).not.toBeInTheDocument();

        const user = userEvent.setup();
        await openMenu(user, menuFor("Phone"));
        expect(screen.getAllByRole("menuitem").map((item) => item.textContent)).toEqual([
          "Rename",
          "Remove",
        ]);
        await closeMenu(user);
        await openMenu(user, menuFor("Authenticator app"));
        expect(screen.getAllByRole("menuitem").map((item) => item.textContent)).toEqual(["Remove"]);
      });

      it("offers a passkey to an account that only has an authenticator app", async () => {
        vi.mocked(api.getTwoFactorStatus).mockResolvedValue(onAuthenticatorOnly);
        renderSection();

        expect(await screen.findByRole("button", { name: "Add passkey" })).toBeInTheDocument();
        expect(screen.getByText("Passkeys")).toBeInTheDocument();
        // The only method stays until another one is added.
        expect(
          screen.queryByRole("button", { name: menuFor("Authenticator app") }),
        ).not.toBeInTheDocument();
      });

      it("keeps the only passkey and offers the authenticator app as a second method", async () => {
        vi.mocked(api.getTwoFactorStatus).mockResolvedValue(onPasskeyOnly);
        const user = userEvent.setup();
        renderSection();

        expect(await screen.findByText("Work laptop")).toBeInTheDocument();
        expect(screen.getByText("Not set up")).toBeInTheDocument();
        expect(screen.getByRole("button", { name: "Set up" })).toBeInTheDocument();
        expect(screen.getByText("On")).toBeInTheDocument();
        expect(screen.queryByText(/^On since/)).not.toBeInTheDocument();
        // It can be renamed, not removed.
        await openMenu(user, menuFor("Work laptop"));
        expect(screen.getAllByRole("menuitem").map((item) => item.textContent)).toEqual(["Rename"]);
      });

      it("does not count an authenticator app the server cannot check as a method", async () => {
        // Set up while the server had the key that seals its secret; the key
        // is gone, so its codes prove nothing here.
        vi.mocked(api.getTwoFactorStatus).mockResolvedValue({
          ...onPasskeyOnly,
          totp_available: false,
          totp_enabled: true,
          totp_enabled_at: on.totp_enabled_at,
        });
        const user = userEvent.setup();
        renderSection();

        // Still listed, saying why it is no use, and still removable.
        expect(
          await screen.findByText("Set up, but this server can't check its codes."),
        ).toBeInTheDocument();
        await openMenu(user, menuFor("Authenticator app"));
        expect(screen.getByRole("menuitem", { name: "Remove" })).toBeInTheDocument();
        await closeMenu(user);
        // The passkey is the only method that works, so it stays.
        expect(screen.getByText("Work laptop")).toBeInTheDocument();
        await openMenu(user, menuFor("Work laptop"));
        expect(screen.queryByRole("menuitem", { name: "Remove" })).not.toBeInTheDocument();
        await closeMenu(user);

        // A change is confirmed with the passkey or a recovery code, not a code
        // from the app.
        await pick(user, SECTION_MENU, TURN_OFF);
        expect(dialog().getByText("Confirm with your passkey to continue.")).toBeInTheDocument();
        expect(dialog().getByRole("button", { name: "Use a recovery code" })).toBeInTheDocument();
        expect(
          dialog().queryByRole("button", { name: "Use your authenticator app" }),
        ).not.toBeInTheDocument();
      });

      it("asks for a code where a passkey cannot be used", async () => {
        vi.mocked(passkeysUsable).mockReturnValue(false);
        vi.mocked(api.getTwoFactorStatus).mockResolvedValue(onWithBoth);
        const user = userEvent.setup();
        renderSection();

        expect(
          await screen.findByText("To add a passkey, open settings in a browser that supports passkeys."),
        ).toBeInTheDocument();
        expect(screen.queryByRole("button", { name: "Add passkey" })).not.toBeInTheDocument();

        await pick(user, SECTION_MENU, TURN_OFF);
        expect(dialog().getByLabelText("Authenticator code")).toBeInTheDocument();
        expect(dialog().queryByRole("button", { name: "Use a passkey" })).not.toBeInTheDocument();
      });
    });

    describe("adding one", () => {
      it("turns it on with a passkey: the emailed code, the browser's prompt, then recovery codes", async () => {
        vi.mocked(api.getTwoFactorStatus)
          .mockResolvedValueOnce(offWithPasskeys)
          .mockResolvedValue({ ...onPasskeyOnly, passkeys: [phone], recovery_codes_remaining: 10 });
        vi.mocked(api.finishTwoFactorPasskeyRegistration).mockResolvedValue({
          passkey: phone,
          recovery_codes: CODES,
        });
        const user = userEvent.setup();
        renderSection();

        await user.click(await screen.findByRole("button", { name: "Add passkey" }));
        await dialog().findByText("We sent a verification code to a@example.com. Enter it to continue.");
        expect(dialog().getByText("Add a passkey")).toBeInTheDocument();
        expect(api.sendTwoFactorEmailCode).toHaveBeenCalledTimes(1);
        expect(createPasskey).not.toHaveBeenCalled();

        await user.type(dialog().getByLabelText("Verification code"), "123456");
        await user.click(dialog().getByRole("button", { name: "Continue" }));

        expect(await dialog().findByText(CODES[0]!)).toBeInTheDocument();
        expect(api.beginTwoFactorPasskeyRegistration).toHaveBeenCalledWith({ emailCode: "123456" });
        expect(createPasskey).toHaveBeenCalledWith(CREATION.options);
        expect(api.finishTwoFactorPasskeyRegistration).toHaveBeenCalledWith({
          ceremony: "ceremony-create",
          credential: CREATED,
        });
        expect(dialog().getByText("Save your recovery codes")).toBeInTheDocument();

        // The section behind already shows the account as protected.
        expect(await screen.findByText("10 unused")).toBeInTheDocument();
        expect(screen.getByText("Phone")).toBeInTheDocument();

        // The codes hold the dialog open the way they do after an authenticator app.
        expect(screen.getByRole("dialog").querySelector("[data-close-button]")).toHaveAttribute(
          "data-close-button",
          "false",
        );
        await user.click(dialog().getByRole("button", { name: "dismiss" }));
        expect(dialog().getByText(CODES[0]!)).toBeInTheDocument();
        await user.click(dialog().getByRole("button", { name: "I've saved these codes" }));
        expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      });

      it("adds one to an account that has it on, after a second step, and names it", async () => {
        vi.mocked(api.getTwoFactorStatus).mockResolvedValue(onAuthenticatorOnly);
        const user = userEvent.setup();
        renderSection();

        await user.click(await screen.findByRole("button", { name: "Add passkey" }));
        // No emailed code: the account proves itself with what it has.
        expect(api.sendTwoFactorEmailCode).not.toHaveBeenCalled();
        await user.type(dialog().getByLabelText("Authenticator code"), "654321");
        await user.click(dialog().getByRole("button", { name: "Continue" }));

        expect(await dialog().findByText("Passkey added")).toBeInTheDocument();
        expect(api.beginTwoFactorPasskeyRegistration).toHaveBeenCalledWith({
          method: "totp",
          code: "654321",
        });
        expect(createPasskey).toHaveBeenCalledWith(CREATION.options);
        expect(api.finishTwoFactorPasskeyRegistration).toHaveBeenCalledWith({
          ceremony: "ceremony-create",
          credential: CREATED,
        });
        expect(dialog().queryByText("Save your recovery codes")).not.toBeInTheDocument();

        const name = dialog().getByLabelText("Passkey name");
        expect(name).toHaveValue("Phone");
        await user.clear(name);
        await user.type(name, "Personal phone");
        await user.click(dialog().getByRole("button", { name: "Done" }));

        await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
        expect(api.renameTwoFactorPasskey).toHaveBeenCalledWith("passkey-phone", "Personal phone");
      });

      it("keeps the name the passkey got when it is left alone", async () => {
        vi.mocked(api.getTwoFactorStatus).mockResolvedValue(onAuthenticatorOnly);
        const user = userEvent.setup();
        renderSection();

        await user.click(await screen.findByRole("button", { name: "Add passkey" }));
        await user.type(dialog().getByLabelText("Authenticator code"), "654321");
        await user.click(dialog().getByRole("button", { name: "Continue" }));
        await dialog().findByText("Passkey added");
        await user.click(dialog().getByRole("button", { name: "Done" }));

        expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
        expect(api.renameTwoFactorPasskey).not.toHaveBeenCalled();
      });

      it("asks the browser again with the same ceremony after its prompt was dismissed", async () => {
        vi.mocked(api.getTwoFactorStatus).mockResolvedValue(onAuthenticatorOnly);
        vi.mocked(createPasskey).mockRejectedValueOnce(promptDismissed());
        const user = userEvent.setup();
        renderSection();

        await user.click(await screen.findByRole("button", { name: "Add passkey" }));
        await user.type(dialog().getByLabelText("Authenticator code"), "654321");
        await user.click(dialog().getByRole("button", { name: "Continue" }));

        expect(
          await dialog().findByText("The passkey wasn't created. Try again when you're ready."),
        ).toBeInTheDocument();
        expect(api.finishTwoFactorPasskeyRegistration).not.toHaveBeenCalled();

        await user.click(dialog().getByRole("button", { name: "Try again" }));

        expect(await dialog().findByText("Passkey added")).toBeInTheDocument();
        expect(api.beginTwoFactorPasskeyRegistration).toHaveBeenCalledTimes(1);
        expect(createPasskey).toHaveBeenCalledTimes(2);
        expect(createPasskey).toHaveBeenLastCalledWith(CREATION.options);
      });

      it("shows one recovery code fewer once one starts a setup, even if the setup is abandoned", async () => {
        // The code is spent when the server accepts it, not when the passkey
        // is stored.
        vi.mocked(api.getTwoFactorStatus)
          .mockResolvedValueOnce(onAuthenticatorOnly)
          .mockResolvedValue({ ...onAuthenticatorOnly, recovery_codes_remaining: 7 });
        vi.mocked(createPasskey).mockRejectedValueOnce(promptDismissed());
        const user = userEvent.setup();
        renderSection();

        expect(await screen.findByText("8 unused")).toBeInTheDocument();
        await user.click(screen.getByRole("button", { name: "Add passkey" }));
        await user.click(dialog().getByRole("button", { name: "Use a recovery code" }));
        await user.type(dialog().getByLabelText("Recovery code"), "AAAA-BBBB-CCCC-0001");
        await user.click(dialog().getByRole("button", { name: "Continue" }));

        await dialog().findByText("The passkey wasn't created. Try again when you're ready.");
        expect(api.beginTwoFactorPasskeyRegistration).toHaveBeenCalledWith({
          method: "recovery_code",
          code: "AAAA-BBBB-CCCC-0001",
        });
        // Walk away without creating the passkey.
        await user.click(dialog().getByRole("button", { name: "dismiss" }));

        expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
        expect(api.finishTwoFactorPasskeyRegistration).not.toHaveBeenCalled();
        expect(await screen.findByText("7 unused")).toBeInTheDocument();
      });

      it("stops when this device already holds a passkey for the account", async () => {
        vi.mocked(api.getTwoFactorStatus).mockResolvedValue(onAuthenticatorOnly);
        vi.mocked(createPasskey).mockRejectedValueOnce(
          Object.assign(new Error("exists"), { name: "InvalidStateError" }),
        );
        const user = userEvent.setup();
        renderSection();

        await user.click(await screen.findByRole("button", { name: "Add passkey" }));
        await user.type(dialog().getByLabelText("Authenticator code"), "654321");
        await user.click(dialog().getByRole("button", { name: "Continue" }));

        expect(await dialog().findByRole("alert")).toHaveTextContent(
          "This passkey is already on your account.",
        );
        expect(dialog().queryByRole("button", { name: "Try again" })).not.toBeInTheDocument();
        expect(api.finishTwoFactorPasskeyRegistration).not.toHaveBeenCalled();
        await user.click(dialog().getByRole("button", { name: "Close" }));
        expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      });

      it("starts over with a new second step when the ceremony ran out", async () => {
        vi.mocked(api.getTwoFactorStatus).mockResolvedValue(onAuthenticatorOnly);
        vi.mocked(api.finishTwoFactorPasskeyRegistration).mockRejectedValueOnce(
          new ApiError("setup expired", 400, "Bad Request", { code: "two_factor_setup_expired" }),
        );
        const user = userEvent.setup();
        renderSection();

        await user.click(await screen.findByRole("button", { name: "Add passkey" }));
        await user.type(dialog().getByLabelText("Authenticator code"), "654321");
        await user.click(dialog().getByRole("button", { name: "Continue" }));

        expect(await dialog().findByRole("alert")).toHaveTextContent("Setup timed out. Start again.");
        const code = await dialog().findByLabelText("Authenticator code");
        expect(code).toHaveValue("");
        expect(code).toBeEnabled();
        expect(dialog().queryByText("Passkey added")).not.toBeInTheDocument();
      });

      it("starts over instead of offering a retry once the browser outlasted the ceremony", async () => {
        vi.mocked(api.getTwoFactorStatus).mockResolvedValue(onAuthenticatorOnly);
        // The browser's prompt stays open until the test closes it.
        let closePrompt: (reason: unknown) => void = () => {};
        vi.mocked(createPasskey).mockImplementationOnce(
          () => new Promise((_, reject) => (closePrompt = reject)),
        );
        const user = userEvent.setup();
        renderSection();

        await user.click(await screen.findByRole("button", { name: "Add passkey" }));
        await user.type(dialog().getByLabelText("Authenticator code"), "654321");
        await user.click(dialog().getByRole("button", { name: "Continue" }));
        expect(
          await dialog().findByText("Follow your browser's steps to create the passkey."),
        ).toBeInTheDocument();

        // It closes after the ceremony ran out. The clock is moved rather than
        // waited on: the ceremony lasts minutes.
        const afterTheCeremony = Date.now() + (CREATION.expires_in + 1) * 1000;
        const clock = vi.spyOn(Date, "now").mockReturnValue(afterTheCeremony);
        try {
          await act(async () => {
            closePrompt(promptDismissed());
          });
        } finally {
          clock.mockRestore();
        }

        expect(await dialog().findByRole("alert")).toHaveTextContent("Setup timed out. Start again.");
        expect(await dialog().findByLabelText("Authenticator code")).toBeEnabled();
        expect(dialog().queryByRole("button", { name: "Try again" })).not.toBeInTheDocument();
        expect(createPasskey).toHaveBeenCalledTimes(1);
        expect(api.finishTwoFactorPasskeyRegistration).not.toHaveBeenCalled();
      });
    });

    describe("proving a change with one", () => {
      it("removes a passkey after the account's passkey confirms it", async () => {
        vi.mocked(api.getTwoFactorStatus).mockResolvedValue(onWithBoth);
        vi.mocked(api.removeTwoFactorPasskey).mockResolvedValue({ ...onWithBoth, passkeys: [laptop] });
        const user = userEvent.setup();
        renderSection();

        await pick(user, menuFor("Phone"), "Remove");
        expect(dialog().getByText("Remove passkey")).toBeInTheDocument();
        expect(dialog().getByText("Phone will stop working for sign-in.")).toBeInTheDocument();
        expect(dialog().getByText("Confirm with your passkey to continue.")).toBeInTheDocument();
        // Nothing prompts until the person asks for it.
        expect(getPasskey).not.toHaveBeenCalled();

        await user.click(dialog().getByRole("button", { name: "Remove" }));

        await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
        expect(api.beginTwoFactorPasskeyVerification).toHaveBeenCalledTimes(1);
        expect(getPasskey).toHaveBeenCalledWith(ASSERTION.options);
        expect(api.removeTwoFactorPasskey).toHaveBeenCalledWith("passkey-phone", passkeyProof);
        expect(toast.success).toHaveBeenCalledWith("Passkey removed");
        expect(screen.queryByText("Phone")).not.toBeInTheDocument();
        expect(screen.getByText("Work laptop")).toBeInTheDocument();
      });

      it("falls back to a code after the passkey prompt was dismissed", async () => {
        vi.mocked(api.getTwoFactorStatus).mockResolvedValue(onWithBoth);
        vi.mocked(getPasskey).mockRejectedValueOnce(promptDismissed());
        const user = userEvent.setup();
        renderSection();

        await pick(user, SECTION_MENU, TURN_OFF);
        await user.click(dialog().getByRole("button", { name: "Turn off" }));

        expect(await dialog().findByRole("alert")).toHaveTextContent(
          "The passkey prompt was closed. Try again.",
        );
        expect(api.disableTwoFactor).not.toHaveBeenCalled();

        await user.click(dialog().getByRole("button", { name: "Use your authenticator app" }));
        await user.type(dialog().getByLabelText("Authenticator code"), "654321");
        await user.click(dialog().getByRole("button", { name: "Turn off" }));

        await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
        expect(api.disableTwoFactor).toHaveBeenCalledWith({ method: "totp", code: "654321" });
      });

      it("asks for the passkey again, with a new ceremony, after the server turned it down", async () => {
        vi.mocked(api.getTwoFactorStatus).mockResolvedValue(onWithBoth);
        vi.mocked(api.removeTwoFactorTotp)
          .mockRejectedValueOnce(
            new ApiError("passkey failed", 400, "Bad Request", { code: "passkey_failed" }),
          )
          .mockResolvedValue({ ...onWithBoth, totp_enabled: false, totp_enabled_at: null });
        const user = userEvent.setup();
        renderSection();

        await pick(user, menuFor("Authenticator app"), "Remove");
        expect(
          dialog().getByText("Codes from your authenticator app will stop working for sign-in."),
        ).toBeInTheDocument();
        await user.click(dialog().getByRole("button", { name: "Remove" }));

        expect(await dialog().findByRole("alert")).toHaveTextContent(
          "That passkey didn't work. Try again.",
        );
        expect(toast.success).not.toHaveBeenCalled();

        await user.click(dialog().getByRole("button", { name: "Remove" }));

        await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
        expect(api.beginTwoFactorPasskeyVerification).toHaveBeenCalledTimes(2);
        expect(api.removeTwoFactorTotp).toHaveBeenLastCalledWith(passkeyProof);
        expect(toast.success).toHaveBeenCalledWith("Authenticator app removed");
        expect(await screen.findByText("Not set up")).toBeInTheDocument();
      });

      it("says why the last method cannot be removed", async () => {
        vi.mocked(api.getTwoFactorStatus).mockResolvedValue(onWithBoth);
        vi.mocked(api.removeTwoFactorPasskey).mockRejectedValueOnce(
          new ApiError("last method", 409, "Conflict", { code: "two_factor_last_method" }),
        );
        const user = userEvent.setup();
        renderSection();

        await pick(user, menuFor("Phone"), "Remove");
        await user.click(dialog().getByRole("button", { name: "Remove" }));

        expect(await dialog().findByRole("alert")).toHaveTextContent(
          "This is your only verification method. To stop using it, turn off two-step verification.",
        );
        expect(toast.success).not.toHaveBeenCalled();
      });

      it("sets up an authenticator app on an account that signs in with a passkey", async () => {
        vi.mocked(api.getTwoFactorStatus).mockResolvedValue(onPasskeyOnly);
        // Adding a method to an account that has it on comes with no new codes.
        vi.mocked(api.confirmTwoFactorTotp).mockResolvedValue([]);
        const user = userEvent.setup();
        renderSection();

        await user.click(await screen.findByRole("button", { name: "Set up" }));
        expect(dialog().getByText("Set up authenticator app")).toBeInTheDocument();
        expect(api.sendTwoFactorEmailCode).not.toHaveBeenCalled();
        await user.click(dialog().getByRole("button", { name: "Continue" }));

        expect(await dialog().findByTestId("qr-code")).toHaveAttribute("data-value", OTPAUTH_URL);
        expect(api.setupTwoFactorTotp).toHaveBeenCalledWith(passkeyProof);

        await user.type(dialog().getByLabelText("Authenticator code"), "654321");
        await user.click(dialog().getByRole("button", { name: "Set up" }));

        await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
        expect(api.confirmTwoFactorTotp).toHaveBeenCalledWith("654321");
        expect(toast.success).toHaveBeenCalledWith("Authenticator app added");
        expect(screen.queryByText("Save your recovery codes")).not.toBeInTheDocument();
      });
    });

    it("renames a passkey", async () => {
      vi.mocked(api.getTwoFactorStatus).mockResolvedValue(onWithBoth);
      const user = userEvent.setup();
      renderSection();

      await pick(user, menuFor("Work laptop"), "Rename");
      expect(dialog().getByText("Rename passkey")).toBeInTheDocument();
      const name = dialog().getByLabelText("Passkey name");
      expect(name).toHaveValue("Work laptop");
      expect(dialog().getByRole("button", { name: "Save" })).toBeDisabled();

      await user.clear(name);
      await user.type(name, "Office laptop");
      await user.click(dialog().getByRole("button", { name: "Save" }));

      await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
      expect(api.renameTwoFactorPasskey).toHaveBeenCalledWith("passkey-laptop", "Office laptop");
    });
  });
});
