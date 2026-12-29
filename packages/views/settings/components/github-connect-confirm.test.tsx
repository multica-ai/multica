import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { ApiError } from "@multica/core/api";
import { useGitHubConnectionStore } from "@multica/core/github";
import enCommon from "../../locales/en/common.json";
import enSettings from "../../locales/en/settings.json";

const bind = vi.hoisted(() => vi.fn());
const replace = vi.hoisted(() => vi.fn());
const toastError = vi.hoisted(() => vi.fn());
const search = vi.hoisted(() => ({ current: "" }));

vi.mock("@multica/core/api", async () => ({
  ...(await vi.importActual<typeof import("@multica/core/api")>("@multica/core/api")),
  api: { bindGitHubInstallation: bind },
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({
    pathname: "/acme/settings",
    searchParams: new URLSearchParams(search.current),
    replace,
  }),
}));
vi.mock("sonner", () => ({ toast: { error: toastError } }));

import { GitHubConnectConfirm } from "./github-connect-confirm";

const errors = enSettings.github.errors;
const connectName = enSettings.github.connect_confirm_action;

function grantToken(installations: { id: number; login: string }[], workspaceID = "ws-1") {
  const payload = { workspace_id: workspaceID, connection_id: "conn-1", installations };
  return `${btoa(JSON.stringify(payload))}.signature`;
}

function renderConfirm(token: string, props: { canManage?: boolean; onInstallNew?: () => void } = { canManage: true }) {
  search.current = `tab=code&github_grant=${encodeURIComponent(token)}`;
  const wrapper = ({ children }: { children: ReactNode }) => (
    <I18nProvider locale="en" resources={{ en: { common: enCommon, settings: enSettings } }}>
      <QueryClientProvider client={new QueryClient()}>{children}</QueryClientProvider>
    </I18nProvider>
  );
  const element = (canManage: boolean | undefined) => (
    <GitHubConnectConfirm
      workspace={{ id: "ws-1", name: "Acme" }}
      canManage={canManage}
      onInstallNew={props.onInstallNew ?? vi.fn()}
    />
  );
  const view = render(element(props.canManage), { wrapper });
  return { rerender: (canManage: boolean) => view.rerender(element(canManage)) };
}

describe("GitHubConnectConfirm", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    useGitHubConnectionStore.getState().reset();
  });

  it("connects only after a click and hands the installation to the repository picker", async () => {
    bind.mockResolvedValue({ id: "row-1", workspace_id: "ws-1" });
    const token = grantToken([{ id: 42, login: "acme-org" }]);
    renderConfirm(token);

    await screen.findByText("Connect GitHub account acme-org to Acme?");
    expect(replace).toHaveBeenCalledWith("/acme/settings?tab=code");
    expect(bind).not.toHaveBeenCalled();

    await userEvent.click(screen.getByRole("button", { name: connectName }));
    expect(bind).toHaveBeenCalledExactlyOnceWith("ws-1", { grant: token, installation_id: 42 });
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(useGitHubConnectionStore.getState().connection).toMatchObject({
      workspaceID: "ws-1",
      installationID: "row-1",
    });
  });

  it("requires a choice between several accounts", async () => {
    bind.mockResolvedValue(null);
    const token = grantToken([{ id: 1, login: "personal" }, { id: 2, login: "acme-org" }]);
    renderConfirm(token);

    const connect = await screen.findByRole("button", { name: connectName });
    expect(connect).toBeDisabled();
    await userEvent.click(screen.getByRole("radio", { name: "acme-org" }));
    await userEvent.click(connect);
    expect(bind).toHaveBeenCalledExactlyOnceWith("ws-1", { grant: token, installation_id: 2 });
  });

  it("can be cancelled or replaced by a new installation without connecting", async () => {
    const onInstallNew = vi.fn();
    renderConfirm(grantToken([{ id: 42, login: "acme-org" }]), { canManage: true, onInstallNew });
    await userEvent.click(await screen.findByRole("button", { name: enSettings.github.install_new }));
    expect(onInstallNew).toHaveBeenCalledOnce();
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(bind).not.toHaveBeenCalled();
  });

  it.each([
    [new ApiError("expired", 400, "Bad Request", { code: "github_grant_invalid" }), errors.invalid_state],
    [new ApiError("forbidden", 403, "Forbidden"), errors.admin_required],
    [new Error("network"), errors.persist_failed],
  ])("keeps the dialog open and explains a failure: %s", async (error, message) => {
    bind.mockRejectedValue(error);
    renderConfirm(grantToken([{ id: 42, login: "acme-org" }]));
    await userEvent.click(await screen.findByRole("button", { name: connectName }));
    expect(await screen.findByRole("alert")).toHaveTextContent(message);
    expect(useGitHubConnectionStore.getState().connection).toBeNull();
  });

  it("waits for permissions, then tells a member who can connect", () => {
    const view = renderConfirm(grantToken([{ id: 42, login: "acme-org" }]), {});
    expect(replace).not.toHaveBeenCalled();
    view.rerender(false);
    expect(toastError).toHaveBeenCalledExactlyOnceWith(errors.admin_required);
    expect(replace).toHaveBeenCalledWith("/acme/settings?tab=code");
    expect(screen.queryByRole("alertdialog")).toBeNull();
  });

  it.each([
    ["another workspace", grantToken([{ id: 42, login: "acme-org" }], "ws-2")],
    ["unreadable", "garbage"],
  ])("refuses a grant that is for %s", (_name, token) => {
    renderConfirm(token);
    expect(toastError).toHaveBeenCalledExactlyOnceWith(errors.invalid_state);
    expect(screen.queryByRole("alertdialog")).toBeNull();
  });
});
