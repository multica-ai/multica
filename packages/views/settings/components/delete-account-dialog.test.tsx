import type { ReactNode } from "react";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent, { type UserEvent } from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterAll, afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { toast } from "sonner";
import { api } from "@multica/core/api";
import { ApiError } from "@multica/core/api/client";
import { accountDeletionKeys } from "@multica/core/account-deletion";
import type { AccountDeletionPreflight } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { DeleteAccountDialog } from "./delete-account-dialog";

vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: {
    getAccountDeletionPreflight: vi.fn(),
    sendAccountDeletionCode: vi.fn(),
    deleteAccount: vi.fn(),
    listWorkspaces: vi.fn(),
    getBaseUrl: () => "https://api.example.test",
  },
}));

let reducedMotion = false;
vi.mock("@multica/core/appearance", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/appearance")>()),
  useReducedMotion: () => reducedMotion,
}));

// The signed-in account, in the auth store's callable-plus-getState shape.
const authState: { user: { id: string } | null } = { user: { id: "user-a" } };
vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign((selector: (s: typeof authState) => unknown) => selector(authState), {
    getState: () => authState,
  }),
}));

const logout = vi.fn();
vi.mock("../../auth", () => ({ useLogout: () => logout }));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

// The shared Dialog is a Base UI portal; the flow lives in its body.
vi.mock("@multica/ui/components/ui/dialog", () => ({
  Dialog: ({ children, open }: { children: ReactNode; open: boolean }) => (open ? <div>{children}</div> : null),
  DialogContent: ({ children }: { children: ReactNode }) => <div>{children}</div>,
  DialogHeader: ({ children }: { children: ReactNode }) => <div>{children}</div>,
  DialogTitle: ({ children }: { children: ReactNode }) => <h1>{children}</h1>,
  DialogDescription: ({ children }: { children: ReactNode }) => <p>{children}</p>,
  DialogFooter: ({ children }: { children: ReactNode }) => <div>{children}</div>,
}));

const solo = { id: "ws-1", name: "Solo Lab", slug: "solo", role: "owner", member_count: 1 };
const shared = { id: "ws-2", name: "Shared Team", slug: "shared", role: "member", member_count: 4 };
const orphaned = { id: "ws-3", name: "Left Alone", slug: "left-alone", role: "owner", member_count: 1 };

const preflight: AccountDeletionPreflight = {
  email: "a@example.com",
  can_delete: true,
  blockers: [],
  workspaces_to_delete: [solo],
  workspaces_to_leave: [shared],
};

const navigation: NavigationAdapter = {
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  pathname: "/solo/settings",
  searchParams: new URLSearchParams("tab=profile"),
  hash: "",
  getShareableUrl: (path) => path,
};

function renderDialog(onOpenChange = vi.fn()) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  const view = renderWithI18n(
    <QueryClientProvider client={qc}>
      <NavigationProvider value={navigation}>
        <DeleteAccountDialog open onOpenChange={onOpenChange} />
      </NavigationProvider>
    </QueryClientProvider>,
  );
  return { ...view, onOpenChange, qc };
}

function conflict(body: unknown) {
  return new ApiError("conflict", 409, "Conflict", body);
}

const submitButton = () => screen.getByRole("button", { name: "Permanently delete account" });

async function continueFromReview(user: UserEvent) {
  await waitFor(() => expect(screen.getByRole("button", { name: "Continue" })).toBeEnabled());
  await user.click(screen.getByRole("button", { name: "Continue" }));
  // The verify step fades in once the review has faded out.
  await screen.findByLabelText(/to confirm/);
}

async function confirmIdentity(user: UserEvent, typedEmail = "a@example.com") {
  await user.type(screen.getByLabelText(/to confirm/), typedEmail);
  await user.click(screen.getByRole("button", { name: "Send code" }));
  await screen.findByText("Code sent to a@example.com.");
  await user.type(screen.getByLabelText("Verification code"), "123456");
}

describe("DeleteAccountDialog", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    reducedMotion = false;
    authState.user = { id: "user-a" };
    vi.mocked(api.getAccountDeletionPreflight).mockResolvedValue(preflight);
    vi.mocked(api.sendAccountDeletionCode).mockResolvedValue(undefined);
    vi.mocked(api.deleteAccount).mockResolvedValue(undefined);
    vi.mocked(api.listWorkspaces).mockResolvedValue([]);
  });
  afterEach(() => vi.useRealTimers());
  // input-otp re-syncs its selection on 0, 10 and 50 ms timers after every
  // value or focus change and never clears them. Let the last test's timers
  // fire before the jsdom environment is torn down; otherwise they run without
  // a `window` and fail the run with an unhandled error.
  afterAll(() => new Promise<void>((resolve) => setTimeout(resolve, 100)));

  it("lists what goes and what stays, then deletes with the confirmed list and signs out", async () => {
    const user = userEvent.setup();
    renderDialog();

    expect(await screen.findByText("Solo Lab")).toBeInTheDocument();
    expect(screen.getByText("Deleted with your account")).toBeInTheDocument();
    expect(screen.getByText("Shared Team")).toBeInTheDocument();
    expect(screen.getByText('What you wrote there stays, but no longer shows your name as the author.')).toBeInTheDocument();
    expect(screen.getByText("You're signed out on every device.")).toBeInTheDocument();

    await continueFromReview(user);
    await confirmIdentity(user, " A@Example.com");
    expect(api.sendAccountDeletionCode).toHaveBeenCalledWith("A@Example.com");
    expect(screen.getByRole("button", { name: "Resend in 60s" })).toBeDisabled();

    await user.click(submitButton());

    await waitFor(() => expect(logout).toHaveBeenCalledTimes(1));
    expect(api.deleteAccount).toHaveBeenCalledWith({
      email: "A@Example.com",
      code: "123456",
      workspace_ids_to_delete: ["ws-1"],
    });
    expect(toast.success).toHaveBeenCalledWith("Your account has been deleted");
  });

  it("switches steps in the same frame with reduced motion", async () => {
    reducedMotion = true;
    const user = userEvent.setup();
    renderDialog();
    await waitFor(() => expect(screen.getByRole("button", { name: "Continue" })).toBeEnabled());

    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(screen.getByLabelText(/to confirm/)).toBeInTheDocument();
    expect(screen.queryByText("Solo Lab")).not.toBeInTheDocument();
  });

  it("asks for the account email before sending a code or deleting", async () => {
    const user = userEvent.setup();
    renderDialog();
    await continueFromReview(user);

    await user.type(screen.getByLabelText(/to confirm/), "someone@else.com");
    await user.type(screen.getByLabelText("Verification code"), "123456");

    expect(screen.getByRole("button", { name: "Send code" })).toBeDisabled();
    expect(submitButton()).toBeDisabled();

    await user.clear(screen.getByLabelText(/to confirm/));
    await user.type(screen.getByLabelText(/to confirm/), "a@example.com");
    expect(submitButton()).toBeEnabled();
    expect(api.deleteAccount).not.toHaveBeenCalled();
  });

  it("shows blockers with where to fix them, and does not continue", async () => {
    vi.mocked(api.getAccountDeletionPreflight).mockResolvedValue({
      ...preflight,
      can_delete: false,
      blockers: [
        { kind: "sole_owner", workspace: shared },
        { kind: "billing_payer", workspace: solo },
        { kind: "billing_check_failed", workspace: null },
        { kind: "from_a_newer_server", workspace: null },
      ],
    });
    const user = userEvent.setup();
    const { onOpenChange } = renderDialog();

    expect(
      await screen.findByText(
        "You're the only owner of Shared Team, and it has other members. Make another member an owner, or delete the workspace.",
      ),
    ).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Members" })).toHaveAttribute("href", "/shared/settings?tab=members");
    expect(screen.getByRole("link", { name: "Delete workspace" })).toHaveAttribute(
      "href",
      "/shared/settings?tab=workspace&section=delete",
    );
    expect(screen.getByRole("link", { name: "Billing" })).toHaveAttribute("href", "/solo/settings?tab=billing");
    expect(
      screen.getByText(
        "Couldn't check whether any of your workspace subscriptions still renews, and your account can't be deleted while one does. Cancel any that does in that workspace's Settings \u2192 Billing (one already set to cancel is fine), then check again. If the check keeps failing, email support@multica.ai.",
      ),
    ).toBeInTheDocument();
    expect(screen.getByText("Something is blocking the deletion. Try again later.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Continue" })).toBeDisabled();

    // Following a link leaves the dialog behind.
    await user.click(screen.getByRole("link", { name: "Members" }));
    expect(onOpenChange).toHaveBeenCalledWith(false);

    vi.mocked(api.getAccountDeletionPreflight).mockResolvedValue(preflight);
    await user.click(screen.getByRole("button", { name: "Check again" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "Continue" })).toBeEnabled());
  });

  it("returns to the review with the blockers the final request runs into", async () => {
    const blockers = [{ kind: "subscription_active", workspace: solo }];
    vi.mocked(api.deleteAccount).mockRejectedValue(conflict({ code: "account_deletion_blocked", blockers }));
    const user = userEvent.setup();
    renderDialog();
    await continueFromReview(user);
    await confirmIdentity(user);

    await user.click(submitButton());

    expect(
      await screen.findByText(
        "Solo Lab would be deleted with your account, but its subscription still renews. Cancel the subscription first.",
      ),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Continue" })).toBeDisabled();
    expect(logout).not.toHaveBeenCalled();
  });

  it("shows the new list when more workspaces would be deleted, and resubmits it with the same code", async () => {
    const changed = { ...preflight, workspaces_to_delete: [solo, orphaned] };
    vi.mocked(api.deleteAccount).mockRejectedValueOnce(
      conflict({ code: "account_deletion_changed", preflight: changed }),
    );
    const user = userEvent.setup();
    renderDialog();
    await continueFromReview(user);
    await confirmIdentity(user);

    await user.click(submitButton());

    expect(
      await screen.findByText(
        "The workspaces deleted with your account have changed. Review them and continue again.",
      ),
    ).toBeInTheDocument();
    expect(screen.getByText("Left Alone")).toBeInTheDocument();
    expect(logout).not.toHaveBeenCalled();

    await continueFromReview(user);
    expect(submitButton()).toBeEnabled();
    await user.click(submitButton());

    await waitFor(() => expect(logout).toHaveBeenCalledTimes(1));
    expect(api.deleteAccount).toHaveBeenLastCalledWith({
      email: "a@example.com",
      code: "123456",
      workspace_ids_to_delete: ["ws-1", "ws-3"],
    });
    expect(api.sendAccountDeletionCode).toHaveBeenCalledTimes(1);
  });

  it("keeps the dialog open on a wrong code and clears it for another try", async () => {
    vi.mocked(api.deleteAccount).mockRejectedValue(
      new ApiError("invalid or expired code", 400, "Bad Request", { code: "invalid_code" }),
    );
    const user = userEvent.setup();
    renderDialog();
    await continueFromReview(user);
    await confirmIdentity(user);

    await user.click(submitButton());

    expect(await screen.findByText("Invalid or expired code.")).toBeInTheDocument();
    expect(screen.getByLabelText("Verification code")).toHaveValue("");
    expect(submitButton()).toBeDisabled();
    expect(logout).not.toHaveBeenCalled();
  });

  it("says when to try again after too many wrong codes", async () => {
    vi.mocked(api.deleteAccount).mockRejectedValue(
      new ApiError("too many failed attempts", 429, "Too Many Requests", { error: "too many" }, 15 * 60_000),
    );
    const user = userEvent.setup();
    renderDialog();
    await continueFromReview(user);
    await confirmIdentity(user);

    await user.click(submitButton());

    expect(await screen.findByText(/^Too many wrong codes\. Try again after .+\.$/)).toBeInTheDocument();
  });

  it("waits out a code requested too soon", async () => {
    vi.mocked(api.sendAccountDeletionCode).mockRejectedValue(
      new ApiError("please wait", 429, "Too Many Requests", { error: "please wait" }),
    );
    const user = userEvent.setup();
    renderDialog();
    await continueFromReview(user);

    await user.type(screen.getByLabelText(/to confirm/), "a@example.com");
    await user.click(screen.getByRole("button", { name: "Send code" }));

    expect(
      await screen.findByText("A code was sent less than a minute ago. Wait before requesting another."),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Resend in 60s" })).toBeDisabled();
  });

  it("leaves an account that signed in after the request alone", async () => {
    let finish!: () => void;
    vi.mocked(api.deleteAccount).mockImplementation(() => new Promise<void>((resolve) => (finish = resolve)));
    const user = userEvent.setup();
    const { unmount } = renderDialog();
    await continueFromReview(user);
    await confirmIdentity(user);
    await user.click(submitButton());
    await waitFor(() => expect(api.deleteAccount).toHaveBeenCalled());

    // The first account's session ends elsewhere and another account signs in.
    unmount();
    authState.user = { id: "user-b" };
    await act(async () => finish());

    expect(logout).not.toHaveBeenCalled();
    expect(toast.success).not.toHaveBeenCalled();
  });

  it("finishes signing out when another request already ended the session", async () => {
    let finish!: () => void;
    vi.mocked(api.deleteAccount).mockImplementation(() => new Promise<void>((resolve) => (finish = resolve)));
    const user = userEvent.setup();
    renderDialog();
    await continueFromReview(user);
    await confirmIdentity(user);
    await user.click(submitButton());
    await waitFor(() => expect(api.deleteAccount).toHaveBeenCalled());

    // A request refused with 401 ended the session before this answer came.
    authState.user = null;
    await act(async () => finish());

    expect(logout).toHaveBeenCalledTimes(1);
    expect(toast.success).toHaveBeenCalledWith("Your account has been deleted");
  });

  it("confirms only the list that was on screen, however fast Continue is pressed again", async () => {
    const user = userEvent.setup();
    const { qc } = renderDialog();
    await waitFor(() => expect(screen.getByRole("button", { name: "Continue" })).toBeEnabled());

    fireEvent.click(screen.getByRole("button", { name: "Continue" }));
    // While the review fades out, a re-read brings a longer list it never showed.
    act(() => {
      qc.setQueryData(accountDeletionKeys.preflight("user-a"), {
        ...preflight,
        workspaces_to_delete: [solo, orphaned],
      });
    });
    const again = screen.getByRole("button", { name: "Continue" });
    expect(again).toBeDisabled();
    fireEvent.click(again);

    await screen.findByLabelText(/to confirm/);
    await confirmIdentity(user);
    await user.click(submitButton());

    await waitFor(() => expect(logout).toHaveBeenCalled());
    expect(api.deleteAccount).toHaveBeenCalledWith({
      email: "a@example.com",
      code: "123456",
      workspace_ids_to_delete: ["ws-1"],
    });
  });

  it("keeps Continue off when the new list cannot be read after a change", async () => {
    vi.mocked(api.deleteAccount).mockRejectedValue(conflict({ code: "account_deletion_changed" }));
    const user = userEvent.setup();
    renderDialog();
    await continueFromReview(user);
    await confirmIdentity(user);
    vi.mocked(api.getAccountDeletionPreflight).mockRejectedValue(new Error("offline"));

    await user.click(submitButton());

    expect(await screen.findByText("Couldn't check whether your account can be deleted.")).toBeInTheDocument();
    expect(screen.queryByText("Solo Lab")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Continue" })).toBeDisabled();
  });

  it("sends the payer of a workspace they cannot open to support, with its ID", async () => {
    vi.mocked(api.getAccountDeletionPreflight).mockResolvedValue({
      ...preflight,
      can_delete: false,
      blockers: [
        // Gone: the server knows only its ID.
        { kind: "billing_payer", workspace: { id: "ws-gone", name: "", slug: "", role: "", member_count: 0 } },
        // Left: it still has a name and slug, but they are not a member.
        { kind: "billing_payer", workspace: { id: "ws-left", name: "Old Team", slug: "old-team", role: "", member_count: 0 } },
      ],
    });
    renderDialog();

    const texts = await screen.findAllByText(
      "You pay for the subscription of a workspace you can't open anymore. Email support@multica.ai with its ID to cancel the subscription.",
    );
    expect(texts).toHaveLength(2);
    expect(screen.getByText("ws-gone")).toBeInTheDocument();
    expect(screen.getByText("ws-left")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Billing" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Continue" })).toBeDisabled();
  });

  it("still signs out when the dialog is gone before the server answers", async () => {
    let finish!: () => void;
    vi.mocked(api.deleteAccount).mockImplementation(() => new Promise<void>((resolve) => (finish = resolve)));
    const user = userEvent.setup();
    const { unmount } = renderDialog();
    await continueFromReview(user);
    await confirmIdentity(user);

    await user.click(submitButton());
    await waitFor(() => expect(api.deleteAccount).toHaveBeenCalled());
    expect(screen.getByRole("button", { name: "Deleting..." })).toBeDisabled();
    unmount();

    await act(async () => finish());

    expect(logout).toHaveBeenCalledTimes(1);
    expect(toast.success).toHaveBeenCalledWith("Your account has been deleted");
  });
});
