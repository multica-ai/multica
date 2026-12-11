import { describe, expect, it, vi, beforeEach } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../locales/en/common.json";
import enSettings from "../locales/en/settings.json";
import { ConnectLarkAppDialog } from "./connect-lark-app-dialog";

const mockApi = vi.hoisted(() => ({
  getLarkAppDomains: vi.fn(),
  beginLarkAppRegister: vi.fn(),
  pollLarkAppRegister: vi.fn(),
  saveLarkManualApp: vi.fn(),
  beginLarkAppAuth: vi.fn(),
  pollLarkAppAuth: vi.fn(),
  getAppsOverview: vi.fn(),
}));

vi.mock("@multica/core/api", () => ({ api: mockApi }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: (_type: string, id: string) => id }),
}));
vi.mock("./use-viewer-apps-overview", () => ({
  useViewerAppsOverview: () => ({ agent_apps: [] }),
}));

function renderDialog(props?: Partial<React.ComponentProps<typeof ConnectLarkAppDialog>>) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { common: enCommon, settings: enSettings } }}>
        <ConnectLarkAppDialog
          open
          onOpenChange={vi.fn()}
          scope="personal"
          name="Feishu / Lark"
          {...props}
        />
      </I18nProvider>
    </QueryClientProvider>,
  );
}

describe("ConnectLarkAppDialog", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockApi.getAppsOverview.mockResolvedValue({
      catalog_mode: "all",
      can_manage: true,
      team: [],
      personal: [],
      agent_apps: [],
    });
    mockApi.getLarkAppDomains.mockResolvedValue({
      domains: [
        { key: "docs", recommended: true, scopes: ["docx:document"] },
        { key: "mail", recommended: false, scopes: ["mail:user_mailbox.message:readonly"] },
      ],
      existing_app: null,
    });
  });

  it("walks disclosure -> PersonalAgent QR registration", async () => {
    mockApi.beginLarkAppRegister.mockResolvedValue({
      session_token: "tok-reg",
      verification_url: "https://open.feishu.cn/page/cli?user_code=CODE1",
      user_code: "CODE1",
      expires_in: 600,
      interval: 5,
      brand: "feishu",
    });

    renderDialog();
    expect(screen.getByText("Feishu (China)")).toBeTruthy();
    expect(screen.getByText("Lark (Global)")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: /continue/i }));

    await waitFor(() => {
      expect(mockApi.beginLarkAppRegister).toHaveBeenCalledWith("personal", "feishu");
    });
    expect(await screen.findByText("Scan with Feishu / Lark to create the app")).toBeTruthy();
  });

  it("supports manual App ID / Secret entry and jumps straight to Device Flow auth", async () => {
    mockApi.saveLarkManualApp.mockResolvedValue({
      status: "ready",
      app_id: "cli_manual_1",
      brand: "lark",
    });
    mockApi.beginLarkAppAuth.mockResolvedValue({
      session_token: "tok-auth",
      verification_url: "https://accounts.larksuite.com/device?user_code=AUTH1",
      user_code: "AUTH1",
      expires_in: 240,
      interval: 5,
      brand: "lark",
      app_id: "cli_manual_1",
      scopes: ["offline_access", "docx:document"],
      domains: ["docs"],
    });

    renderDialog();
    fireEvent.click(screen.getByRole("tab", { name: "Lark (Global)", selected: false }));
    expect(screen.getByRole("tab", { name: "Lark (Global)", selected: true })).toBeVisible();
    const manual = screen.getByRole("button", { name: /Already have a custom app/i });
    fireEvent.click(manual);
    expect(manual).toHaveAttribute("aria-expanded", "true");
    fireEvent.click(screen.getByRole("button", { name: /continue/i }));
    expect(screen.getByRole("alert")).toHaveTextContent("Please enter both App ID and App Secret.");
    expect(mockApi.saveLarkManualApp).not.toHaveBeenCalled();
    fireEvent.change(screen.getByLabelText("App ID"), { target: { value: "cli_manual_1" } });
    fireEvent.change(screen.getByLabelText("App Secret"), { target: { value: "sec_manual_1" } });
    fireEvent.click(screen.getByRole("button", { name: /continue/i }));

    await waitFor(() => {
      expect(mockApi.saveLarkManualApp).toHaveBeenCalledWith("personal", "lark", "cli_manual_1", "sec_manual_1");
      expect(mockApi.beginLarkAppAuth).toHaveBeenCalled();
    });
    expect(await screen.findByText("Authorize Feishu / Lark permissions")).toBeTruthy();
  });

  it("jumps straight to Step 2b when initialStep='auth' with incremental scopes", async () => {
    mockApi.getLarkAppDomains.mockResolvedValue({
      domains: [
        { key: "docs", recommended: true, scopes: ["docx:document"] },
        { key: "mail", recommended: false, scopes: ["mail:user_mailbox.message:readonly"] },
      ],
      existing_app: {
        app_id: "cli_existing_1",
        brand: "feishu",
        status: "active",
        granted_domains: ["docs"],
      },
    });
    mockApi.beginLarkAppAuth.mockResolvedValue({
      session_token: "tok-auth-2",
      verification_url: "https://accounts.feishu.cn/device?user_code=AUTH2",
      user_code: "AUTH2",
      expires_in: 240,
      interval: 5,
      brand: "feishu",
      app_id: "cli_existing_1",
      scopes: ["offline_access", "docx:document", "mail:user_mailbox.message:readonly"],
      domains: ["docs", "mail"],
    });

    renderDialog({ initialStep: "auth", requestedScopes: ["mail:user_mailbox.message:readonly"] });

    await waitFor(() => {
      expect(mockApi.beginLarkAppAuth).toHaveBeenCalledWith("personal", {
        domains: ["docs"],
        scopes: ["mail:user_mailbox.message:readonly"],
        replaceScopes: undefined,
      });
    });
    expect(await screen.findByText(/extra scopes/i)).toBeTruthy();
  });

  it("sends replaceScopes=true when removing a domain in Manage domains", async () => {
    mockApi.getLarkAppDomains.mockResolvedValue({
      domains: [
        { key: "docs", recommended: true, scopes: ["docx:document"] },
        { key: "mail", recommended: false, scopes: ["mail:user_mailbox.message:readonly"] },
      ],
      existing_app: {
        app_id: "cli_existing_1",
        brand: "feishu",
        status: "active",
        granted_domains: ["docs", "mail"],
      },
    });
    mockApi.beginLarkAppAuth.mockResolvedValue({
      session_token: "tok-auth-3",
      verification_url: "https://accounts.feishu.cn/device?user_code=AUTH3",
      user_code: "AUTH3",
      expires_in: 240,
      interval: 5,
      brand: "feishu",
      app_id: "cli_existing_1",
    });

    renderDialog({ initialStep: "auth" });
    const link = { name: /Open confirmation page/i };
    expect(await screen.findByRole("link", link)).toHaveAttribute("href", expect.stringContaining("AUTH3"));
    mockApi.beginLarkAppAuth.mockClear();
    let finish!: () => void;
    const pending = new Promise<void>((resolve) => { finish = resolve; });
    mockApi.beginLarkAppAuth.mockImplementationOnce(async () => {
      await pending;
      return { session_token: "tok-auth-4", verification_url: "https://example.com/verify", app_id: "cli_existing_1" };
    });

    fireEvent.click(screen.getByRole("button", { name: "Mail", pressed: true }));
    expect(screen.getByRole("button", { name: "Mail", pressed: false })).toBeDisabled();
    expect(screen.queryByRole("link", link)).not.toBeInTheDocument();
    expect(screen.getByRole("status", { name: /Loading apps/ })).toBeVisible();
    finish();
    expect(await screen.findByRole("link", link)).toHaveAttribute("href", "https://example.com/verify");

    await waitFor(() => {
      expect(mockApi.beginLarkAppAuth).toHaveBeenCalledWith("personal", {
        domains: ["docs"],
        scopes: undefined,
        replaceScopes: true,
      });
    });
  });

  it("re-runs registration instead of skipping to auth when switching region with an existing app", async () => {
    mockApi.getLarkAppDomains.mockResolvedValue({
      domains: [
        { key: "docs", recommended: true, scopes: ["docx:document"] },
      ],
      existing_app: {
        app_id: "cli_feishu_existing",
        brand: "feishu",
        status: "active",
        granted_domains: ["docs"],
      },
    });
    mockApi.beginLarkAppRegister.mockResolvedValue({
      session_token: "tok-reg-lark",
      verification_url: "https://open.larksuite.com/page/cli?user_code=LARK1",
      user_code: "LARK1",
      expires_in: 600,
      interval: 5,
      brand: "lark",
    });

    renderDialog();
    await waitFor(() => {
      expect(mockApi.getLarkAppDomains).toHaveBeenCalled();
    });
    fireEvent.click(screen.getByText("Lark (Global)"));
    fireEvent.click(screen.getByRole("button", { name: /continue/i }));

    await waitFor(() => {
      expect(mockApi.beginLarkAppRegister).toHaveBeenCalledWith("personal", "lark");
    });
    expect(mockApi.beginLarkAppAuth).not.toHaveBeenCalled();
  });
});
