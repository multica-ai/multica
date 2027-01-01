import { useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { Agent, DingTalkScanSession } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { api, ApiError } from "@multica/core/api";
import {
  AgentChannelsSection,
  AgentChannelLinks,
} from "../../agents/components/agent-channels-section";
import { ChannelsTab } from "./channels-tab";
import { ChannelConnectDialog } from "./channel-connect-dialog";

const state = vi.hoisted(() => ({
  role: "admin",
  member: true,
  search: "tab=channels",
  replace: vi.fn(),
  open: vi.fn(),
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({
    role: state.role,
    userId: "user-1",
    member: state.member ? { role: state.role } : null,
  }),
}));
vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({ id: "ws-1", name: "Acme" }),
  useWorkspacePaths: () => ({
    agentDetail: (id: string) => `/acme/agents/${id}`,
  }),
}));
vi.mock("../../navigation/context", async (original) => ({
  ...(await original<typeof import("../../navigation/context")>()),
  useNavigation: () => ({
    pathname: "/acme/settings",
    searchParams: new URLSearchParams(state.search),
    replace: state.replace,
    push: vi.fn(),
  }),
}));
vi.mock("../../platform", () => ({ openExternal: state.open }));
vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: ({ actorId }: { actorId: string }) => (
    <span data-testid={`avatar-${actorId}`} />
  ),
}));
vi.mock("@multica/core/api", async (original) => ({
  ...(await original<typeof import("@multica/core/api")>()),
  api: Object.fromEntries(
    [
      "listLarkInstallations",
      "listSlackInstallations",
      "listDingTalkInstallations",
      "listWecomInstallations",
      "listTelegramInstallations",
      "listWeixinInstallations",
      "beginWeixinLogin",
      "pollWeixinLogin",
      "cancelWeixinLogin",
      "registerSlackBYO",
      "registerDingTalkBYO",
      "beginDingTalkScan",
      "pollDingTalkScan",
      "cancelDingTalkScan",
      "registerWecomBYO",
      "registerTelegramBot",
      "deleteLarkInstallation",
      "deleteSlackInstallation",
      "deleteDingTalkInstallation",
      "deleteWecomInstallation",
      "deleteTelegramInstallation",
      "deleteWeixinInstallation",
      "listAgentDingTalkGroups",
      "listAgents",
      "beginLarkInstall",
      "getLarkInstallStatus",
      "beginWecomInstall",
      "getWecomInstallStatus",
    ].map((name) => [name, vi.fn()]),
  ),
}));

const agent = {
  id: "agent-1",
  name: "Mika",
  owner_id: "user-1",
  archived_at: null,
} as Agent;
const otherAgent = {
  ...agent,
  id: "agent-2",
  name: "Support",
  owner_id: "user-2",
};
const active = {
  id: "i1",
  workspace_id: "ws-1",
  agent_id: agent.id,
  status: "active",
};
const listing = (installations: unknown[] = []) => ({
  configured: true,
  install_supported: true,
  installations,
});

function show(ui: React.ReactElement) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  });
  return {
    ...renderWithI18n(
      <QueryClientProvider client={qc}>{ui}</QueryClientProvider>,
    ),
    qc,
  };
}

beforeEach(() => {
  vi.clearAllMocks();
  state.role = "admin";
  state.member = true;
  state.search = "tab=channels";
  for (const name of [
    "listLarkInstallations",
    "listSlackInstallations",
    "listDingTalkInstallations",
    "listWecomInstallations",
    "listTelegramInstallations",
    "listWeixinInstallations",
  ] as const) {
    vi.mocked(api[name]).mockResolvedValue(listing() as never);
  }
  vi.mocked(api.listAgents).mockResolvedValue([agent, otherAgent]);
  vi.mocked(api.listAgentDingTalkGroups).mockResolvedValue({
    groups: [],
    group_discovery_supported: false,
  });
  vi.mocked(api.beginLarkInstall).mockResolvedValue({
    session_id: "s1",
    qr_code_url: "https://accounts.feishu.cn/example",
    expires_in_seconds: 300,
    poll_interval_seconds: 2,
  });
});

describe("agent messaging channels", () => {
  it.each([
    ["feishu", "open.feishu.cn", "Manage in Feishu"],
    ["lark", "open.larksuite.com", "Manage in Lark"],
    [undefined, "open.feishu.cn", "Manage in Feishu"],
  ])(
    "keeps management and troubleshooting available for an existing %s bot",
    async (region, host, label) => {
      vi.mocked(api.listLarkInstallations).mockResolvedValue({
        ...listing([{ ...active, app_id: "cli_a&b", region }]),
        install_supported: false,
      } as never);
      show(<AgentChannelsSection agent={agent} />);
      fireEvent.click(
        await screen.findByRole("button", { name: "Manage Lark" }),
      );
      fireEvent.click(await screen.findByRole("menuitem", { name: label }));
      expect(state.open).toHaveBeenCalledWith(`https://${host}/app/cli_a%26b`);
      fireEvent.click(screen.getByRole("button", { name: "Manage Lark" }));
      fireEvent.click(
        await screen.findByRole("menuitem", { name: "Troubleshooting" }),
      );
      expect(state.open).toHaveBeenCalledWith(
        "https://multica.ai/docs/lark-bot-integration",
      );
    },
  );

  it("shows actionable DingTalk permission help instead of a healthy status", async () => {
    vi.mocked(api.listDingTalkInstallations).mockResolvedValue(
      listing([active]) as never,
    );
    vi.mocked(api.listAgentDingTalkGroups).mockResolvedValue({
      groups: [],
      group_discovery_supported: true,
      bot_identities: {
        i1: {
          installation_id: "i1",
          agent_id: agent.id,
          bot_name: "",
          bot_identity_issue: "missing_qyapi_chat_manage",
        },
      },
    });
    show(<AgentChannelsSection agent={agent} />);
    expect(await screen.findByText("qyapi_chat_manage")).toBeInTheDocument();
    expect(screen.getByText("Identity unavailable")).toBeInTheDocument();
    expect(screen.getByText(/then @mention the bot again/)).toBeInTheDocument();
    expect(screen.queryByText("Connected", { exact: true })).toBeNull();
  });

  it("keeps recovery controls hidden for members who cannot manage the bot", async () => {
    state.role = "member";
    vi.mocked(api.listLarkInstallations).mockResolvedValue(
      listing([
        { ...active, agent_id: otherAgent.id, app_id: "cli_readonly" },
      ]) as never,
    );
    vi.mocked(api.listDingTalkInstallations).mockResolvedValue(
      listing([{ ...active, id: "d1", agent_id: otherAgent.id }]) as never,
    );
    vi.mocked(api.listAgentDingTalkGroups).mockResolvedValue({
      groups: [],
      group_discovery_supported: true,
      bot_identities: {
        d1: {
          installation_id: "d1",
          agent_id: otherAgent.id,
          bot_name: "",
          bot_identity_issue: "missing_qyapi_chat_manage",
        },
      },
    });
    show(<AgentChannelsSection agent={otherAgent} />);
    expect(await screen.findByText("Identity unavailable")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Manage Lark" })).toBeNull();
    expect(screen.queryByText("qyapi_chat_manage")).toBeNull();
  });
  it("offers a single Add action and an empty state when no channel is connected", async () => {
    show(<AgentChannelsSection agent={agent} />);
    expect(
      await screen.findByText("No messaging channels connected"),
    ).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Add" })).toHaveLength(1);
    expect(
      screen.queryByRole("button", { name: "Add messaging channel" }),
    ).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Add" }));
    expect(await screen.findByRole("dialog")).toBeInTheDocument();
  });

  it("does not claim no channels are connected while a platform failed to load", async () => {
    vi.mocked(api.listTelegramInstallations).mockRejectedValue(
      new Error("offline"),
    );
    show(<AgentChannelsSection agent={agent} />);
    expect(await screen.findByRole("alert")).toHaveTextContent("Telegram");
    expect(screen.queryByText("No messaging channels connected")).toBeNull();
    expect(screen.getAllByRole("button", { name: "Add" })).toHaveLength(1);
  });

  it("does not offer management to someone without workspace membership", async () => {
    state.member = false;
    const { container } = show(<AgentChannelsSection agent={agent} />);
    expect(
      screen.queryByRole("button", { name: "Add" }),
    ).toBeNull();
    expect(container).toBeEmptyDOMElement();
    expect(api.listLarkInstallations).not.toHaveBeenCalled();
  });
  it("hides the empty section from a member who cannot manage the agent", async () => {
    state.role = "member";
    const { container } = show(<AgentChannelsSection agent={otherAgent} />);
    await waitFor(() =>
      expect(api.listTelegramInstallations).toHaveBeenCalled(),
    );
    expect(container).toBeEmptyDOMElement();
  });

  it("gives an agent owner Feishu, Slack, DingTalk and WeChat, with admin-only platforms labelled", async () => {
    state.role = "member";
    show(<AgentChannelsSection agent={agent} />);
    fireEvent.click(await screen.findByRole("button", { name: "Add" }));
    const dialog = await screen.findByRole("dialog");
    expect(
      within(dialog).getByRole("button", { name: /^Feishu$/ }),
    ).toBeEnabled();
    expect(
      within(dialog).getByRole("button", { name: /^Slack$/ }),
    ).toBeEnabled();
    expect(
      within(dialog).getByRole("button", { name: /^DingTalk$/ }),
    ).toBeEnabled();
    expect(
      within(dialog).getByRole("button", { name: /^WeChat$/ }),
    ).toBeEnabled();
    expect(
      within(dialog).getByRole("button", { name: /Telegram Ask an admin/ }),
    ).toBeDisabled();
    expect(
      within(dialog).getByRole("button", { name: /WeCom Ask an admin/ }),
    ).toBeDisabled();
  });

  it("hides unconfigured platforms from members", async () => {
    state.role = "member";
    vi.mocked(api.listSlackInstallations).mockResolvedValue({
      configured: false,
      installations: [],
    });
    show(
      <ChannelConnectDialog
        agents={[agent]}
        initialAgent={agent}
        open
        onOpenChange={vi.fn()}
      />,
    );
    await screen.findByRole("button", { name: /^DingTalk$/ });
    expect(screen.queryByRole("button", { name: /Slack/ })).toBeNull();
  });

  it("shows connected channels and a chat link to a read-only member", async () => {
    state.role = "member";
    vi.mocked(api.listTelegramInstallations).mockResolvedValue(
      listing([{ ...active, bot_username: "mika_bot" }]) as never,
    );
    show(
      <>
        <AgentChannelLinks agent={otherAgent} />
        <AgentChannelsSection agent={otherAgent} />
        <AgentChannelsSection agent={agent} />
        <AgentChannelLinks agent={agent} />
      </>,
    );
    fireEvent.click(
      await screen.findByRole("button", { name: "Find me on Telegram" }),
    );
    expect(state.open).toHaveBeenCalledWith("https://t.me/mika_bot");
    expect(
      screen.queryByRole("button", { name: "Manage Telegram" }),
    ).toBeNull();
  });

  it("updates Lark from waiting to connected when inbound evidence arrives", async () => {
    vi.mocked(api.listLarkInstallations).mockResolvedValue(
      listing([{ ...active, app_id: "cli_mika" }]) as never,
    );
    const { qc } = show(<AgentChannelsSection agent={agent} />);
    expect(
      await screen.findByText("Waiting for first message"),
    ).toBeInTheDocument();
    qc.setQueryData(
      ["lark", "ws-1", "installations"],
      listing([
        {
          ...active,
          app_id: "cli_mika",
          first_message_received_at: "2026-11-10T00:00:00Z",
        },
      ]),
    );
    await waitFor(() =>
      expect(screen.queryByText("Waiting for first message")).toBeNull(),
    );
    expect(screen.getByText("Connected")).toBeInTheDocument();
  });

  it("does not display revoked connections or another agent's connection", async () => {
    vi.mocked(api.listTelegramInstallations).mockResolvedValue(
      listing([
        { ...active, status: "Revoked" },
        { ...active, id: "i2", agent_id: "agent-2" },
      ]) as never,
    );
    show(<AgentChannelsSection agent={agent} />);
    await screen.findByText("No messaging channels connected");
    expect(screen.queryByText("Telegram")).toBeNull();
  });

  it.each(["lark", "slack", "dingtalk", "wecom", "telegram", "weixin"] as const)(
    "confirms %s disconnect and preserves the connection on failure",
    async (channel) => {
      if (channel === "weixin" || channel === "slack") state.role = "member";
      const methods = {
        lark: ["listLarkInstallations", "deleteLarkInstallation"],
        slack: ["listSlackInstallations", "deleteSlackInstallation"],
        dingtalk: ["listDingTalkInstallations", "deleteDingTalkInstallation"],
        wecom: ["listWecomInstallations", "deleteWecomInstallation"],
        telegram: ["listTelegramInstallations", "deleteTelegramInstallation"],
        weixin: ["listWeixinInstallations", "deleteWeixinInstallation"],
      } as const;
      const [list, remove] = methods[channel];
      vi.mocked(api[list]).mockResolvedValue(listing([active]) as never);
      vi.mocked(api[remove])
        .mockRejectedValueOnce(new Error("Disconnect failed"))
        .mockResolvedValueOnce(undefined);
      show(<AgentChannelsSection agent={agent} />);
      fireEvent.click(await screen.findByRole("button", { name: /^Manage / }));
      fireEvent.click(
        await screen.findByRole("menuitem", { name: "Disconnect" }),
      );
      const dialog = await screen.findByRole("alertdialog");
      expect(api[remove]).not.toHaveBeenCalled();
      fireEvent.click(
        within(dialog).getByRole("button", { name: "Disconnect" }),
      );
      await waitFor(() =>
        expect(api[remove]).toHaveBeenCalledWith("ws-1", "i1"),
      );
      await waitFor(() =>
        expect(
          within(dialog).getByRole("button", { name: "Disconnect" }),
        ).toBeEnabled(),
      );
      expect(dialog).toBeInTheDocument();
      fireEvent.click(
        within(dialog).getByRole("button", { name: "Disconnect" }),
      );
      await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    },
  );
});

const platformName = {
  slack: "Slack",
  dingtalk: "DingTalk",
  wecom: "WeCom",
  telegram: "Telegram",
} as const;

describe("shared connection dialog", () => {
  it("hides pending and disabled WeCom from admins without hiding other unconfigured channels", async () => {
    const disabled = { configured: false, install_supported: false, installations: [] };
    vi.mocked(api.listWecomInstallations).mockResolvedValue(disabled);
    vi.mocked(api.listSlackInstallations).mockResolvedValue(disabled);
    show(
      <ChannelConnectDialog
        agents={[agent]}
        initialAgent={agent}
        open
        onOpenChange={vi.fn()}
      />,
    );
    expect(screen.queryByText("WeCom")).toBeNull();
    await waitFor(() => expect(screen.getByRole("button", { name: "DingTalk" })).toBeEnabled());
    expect(screen.queryByText("WeCom")).toBeNull();
    expect(screen.getByRole("button", { name: /Slack/ })).toBeDisabled();
  });

  it("shows the WeChat QR to the agent owner and cancels it on close", async () => {
    state.role = "member";
    const login = {
      id: "login-1",
      status: "wait",
      qr_code_url: "https://weixin.qq.com/test-qr",
      expires_at: new Date(Date.now() + 300_000).toISOString(),
    };
    vi.mocked(api.beginWeixinLogin).mockResolvedValue(login);
    vi.mocked(api.pollWeixinLogin).mockResolvedValue(login);
    vi.mocked(api.cancelWeixinLogin).mockResolvedValue(undefined);
    function Harness() {
      const [open, setOpen] = useState(true);
      return (
        <ChannelConnectDialog
          agents={[agent]}
          initialAgent={agent}
          initialChannel="weixin"
          open={open}
          onOpenChange={setOpen}
        />
      );
    }
    show(<Harness />);
    const platform = await screen.findByRole("button", { name: "WeChat" });
    await waitFor(() => expect(platform).toBeEnabled());
    fireEvent.click(platform);
    const qr = await screen.findByTitle("WeChat connection QR code");
    expect(api.beginWeixinLogin).toHaveBeenCalledWith("ws-1", agent.id);
    expect(screen.queryByRole("button", { name: "Connect WeChat" })).toBeNull();
    const guide = screen.getByRole("button", { name: "Setup guide" });
    expect(
      qr.compareDocumentPosition(guide) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    fireEvent.click(guide);
    expect(state.open).toHaveBeenCalledWith(
      "https://multica.ai/docs/weixin-bot-integration",
    );
    // The footer's Close; the header's icon button shares the name.
    fireEvent.click(screen.getAllByRole("button", { name: "Close" })[0]!);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(api.cancelWeixinLogin).toHaveBeenCalledWith("ws-1", login.id);
  });

  it("offers only Feishu for new connections while international Lark is disabled", async () => {
    show(
      <ChannelConnectDialog
        agents={[agent]}
        initialAgent={agent}
        initialChannel="lark"
        open
        onOpenChange={vi.fn()}
      />,
    );
    const feishu = await screen.findByRole("button", { name: "Feishu" });
    await waitFor(() => expect(feishu).toBeEnabled());
    expect(screen.queryByRole("button", { name: "Lark" })).toBeNull();
    expect(
      screen.queryByRole("option", { name: "Lark (International)" }),
    ).toBeNull();
    fireEvent.click(feishu);
    await waitFor(() =>
      expect(api.beginLarkInstall).toHaveBeenCalledWith(
        "ws-1",
        "agent-1",
        "feishu",
      ),
    );
  });

  it("offers the WeCom QR flow only when the server supports it", async () => {
    vi.mocked(api.listWecomInstallations).mockResolvedValue({
      configured: true,
      install_supported: true,
      scan_install_supported: true,
      installations: [],
    });
    vi.mocked(api.beginWecomInstall).mockResolvedValue({
      session_id: "wecom-session",
      status: "creating",
      poll_interval_seconds: 1,
    });
    show(
      <ChannelConnectDialog
        agents={[agent]}
        initialAgent={agent}
        initialChannel="wecom"
        open
        onOpenChange={vi.fn()}
      />,
    );
    expect(screen.queryByLabelText("Connection method")).toBeNull();
    const wecom = await screen.findByRole("button", { name: "WeCom" });
    await waitFor(() => expect(wecom).toBeEnabled());
    fireEvent.click(wecom);
    await screen.findByTestId("wecom-scan-starting");
    expect(screen.getByLabelText("Connection method")).toHaveValue("scan");
    expect(api.beginWecomInstall).toHaveBeenCalledWith(
      "ws-1",
      "agent-1",
      expect.any(String),
    );
    fireEvent.change(screen.getByLabelText("Connection method"), {
      target: { value: "credentials" },
    });
    expect(screen.queryByTestId("wecom-scan-starting")).toBeNull();
    expect(screen.getByLabelText("Bot ID")).toBeInTheDocument();
    expect(api.registerWecomBYO).not.toHaveBeenCalled();
  });

  it("does not expose a scan option on legacy or unconfigured DingTalk servers", async () => {
    vi.mocked(api.listDingTalkInstallations).mockResolvedValue(listing() as never);
    show(<ChannelConnectDialog agents={[agent]} initialAgent={agent} initialChannel="dingtalk" open onOpenChange={vi.fn()} />);
    const dingtalk = await screen.findByRole("button", { name: "DingTalk" });
    await waitFor(() => expect(dingtalk).toBeEnabled());
    fireEvent.click(dingtalk);
    expect(screen.getByLabelText("AppKey (Client ID)")).toBeInTheDocument();
    expect(screen.queryByLabelText("Connection method")).not.toBeInTheDocument();
    expect(api.beginDingTalkScan).not.toHaveBeenCalled();
  });

  it("keeps the credential form as default, then starts and cancels opt-in DingTalk QR setup", async () => {
    vi.mocked(api.listDingTalkInstallations).mockResolvedValue({
      ...listing(),
      installations: [],
      scan_install_supported: true,
    });
    vi.mocked(api.beginDingTalkScan).mockResolvedValue({
      session_id: "first-scan",
      qr_code_url: "https://open-dev.dingtalk.com/openapp/registration/openClaw?code=test",
      expires_in_seconds: 7200,
      poll_interval_seconds: 2,
    });
    vi.mocked(api.pollDingTalkScan).mockResolvedValue({ status: "pending" });
    vi.mocked(api.cancelDingTalkScan).mockResolvedValue(undefined);
    show(
      <ChannelConnectDialog
        agents={[agent]}
        initialAgent={agent}
        initialChannel="dingtalk"
        open
        onOpenChange={vi.fn()}
      />,
    );
    const dingtalk = await screen.findByRole("button", { name: "DingTalk" });
    await waitFor(() => expect(dingtalk).toBeEnabled());
    fireEvent.click(dingtalk);
    expect(screen.getByLabelText("AppKey (Client ID)")).toBeInTheDocument();
    expect(api.beginDingTalkScan).not.toHaveBeenCalled();
    fireEvent.change(screen.getByLabelText("Connection method"), {
      target: { value: "scan" },
    });
    await screen.findByText("Scan with the DingTalk app and authorize the robot.");
    expect(screen.getByLabelText("Connection method")).toHaveValue("scan");
    expect(api.beginDingTalkScan).toHaveBeenCalledOnce();
    expect(api.beginDingTalkScan).toHaveBeenCalledWith("ws-1", agent.id);
    fireEvent.change(screen.getByLabelText("Connection method"), {
      target: { value: "credentials" },
    });
    expect(screen.getByLabelText("AppKey (Client ID)")).toBeInTheDocument();
    expect(
      screen.queryByText("Scan with the DingTalk app and authorize the robot."),
    ).not.toBeInTheDocument();
    expect(api.registerDingTalkBYO).not.toHaveBeenCalled();
    await waitFor(() => expect(api.cancelDingTalkScan).toHaveBeenCalledWith("ws-1", agent.id, "first-scan"));
  });

  it("cancels a QR begin that resolves after switching to manual credentials", async () => {
    vi.mocked(api.listDingTalkInstallations).mockResolvedValue({
      ...listing(), installations: [], scan_install_supported: true,
    });
    let resolveBegin!: (session: DingTalkScanSession) => void;
    vi.mocked(api.beginDingTalkScan).mockReturnValueOnce(new Promise((resolve) => { resolveBegin = resolve; }));
    vi.mocked(api.cancelDingTalkScan).mockResolvedValue(undefined);
    show(<ChannelConnectDialog agents={[agent]} initialAgent={agent} initialChannel="dingtalk" open onOpenChange={vi.fn()} />);
    const dingtalk = await screen.findByRole("button", {name:"DingTalk"});
    await waitFor(() => expect(dingtalk).toBeEnabled());
    fireEvent.click(dingtalk);
    fireEvent.change(screen.getByLabelText("Connection method"), {target:{value:"scan"}});
    await waitFor(() => expect(api.beginDingTalkScan).toHaveBeenCalledOnce());
    fireEvent.change(screen.getByLabelText("Connection method"), {target:{value:"credentials"}});
    resolveBegin({session_id:"late-scan", qr_code_url:"https://open-dev.dingtalk.com/example", expires_in_seconds:600, poll_interval_seconds:2});
    await waitFor(() => expect(api.cancelDingTalkScan).toHaveBeenCalledWith("ws-1",agent.id,"late-scan"));
    expect(api.pollDingTalkScan).not.toHaveBeenCalled();
    expect(screen.getByLabelText("AppKey (Client ID)")).toBeInTheDocument();
  });

  it("renews an expired DingTalk code and closes once the agent is connected", async () => {
    vi.mocked(api.listDingTalkInstallations).mockResolvedValue({
      ...listing(),
      installations: [],
      scan_install_supported: true,
    });
    const session = {
      session_id: "expired-scan",
      qr_code_url: "https://open-dev.dingtalk.com/openapp/registration/openClaw?code=test",
      expires_in_seconds: 7200,
      poll_interval_seconds: 2,
    };
    vi.mocked(api.beginDingTalkScan)
      .mockResolvedValueOnce(session)
      .mockResolvedValueOnce({ ...session, session_id: "fresh-scan" });
    vi.mocked(api.pollDingTalkScan)
      .mockResolvedValueOnce({ status: "expired" })
      .mockResolvedValueOnce({ status: "connected" });
    const close = vi.fn();
    show(
      <ChannelConnectDialog
        agents={[agent]}
        initialAgent={agent}
        initialChannel="dingtalk"
        open
        onOpenChange={close}
      />,
    );
    const dingtalk = await screen.findByRole("button", { name: "DingTalk" });
    await waitFor(() => expect(dingtalk).toBeEnabled());
    fireEvent.click(dingtalk);
    vi.mocked(api.cancelDingTalkScan).mockResolvedValue(undefined);
    fireEvent.change(screen.getByLabelText("Connection method"), {
      target: { value: "scan" },
    });
    await screen.findByText("This QR code has expired.");
    expect(close).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Get a new code" }));
    await waitFor(() => expect(close).toHaveBeenCalledExactlyOnceWith(false));
    expect(api.pollDingTalkScan).toHaveBeenLastCalledWith(
      "ws-1",
      agent.id,
      "fresh-scan",
      expect.any(AbortSignal),
    );
  });

  it("starts the connection as soon as a platform is clicked", async () => {
    show(
      <ChannelConnectDialog
        agents={[agent]}
        initialAgent={agent}
        open
        onOpenChange={vi.fn()}
      />,
    );
    expect(screen.queryByRole("button", { name: "Continue" })).toBeNull();
    const telegram = await screen.findByRole("button", { name: "Telegram" });
    await waitFor(() => expect(telegram).toBeEnabled());
    fireEvent.click(telegram);
    expect(screen.getByLabelText("Bot token")).toBeInTheDocument();
    expect(screen.getByText("Connect Mika to Telegram.")).toBeInTheDocument();
  });

  it.each([
    [
      "slack",
      "registerSlackBYO",
      ["Bot token (xoxb-)", "App-level token (xapp-)"],
      { bot_token: "first", app_token: "second" },
    ],
    [
      "dingtalk",
      "registerDingTalkBYO",
      ["AppKey (Client ID)", "AppSecret (Client Secret)"],
      { client_id: "first", client_secret: "second" },
    ],
    [
      "wecom",
      "registerWecomBYO",
      ["Bot ID", "Long-connection secret"],
      { bot_id: "first", secret: "second", bot_name: undefined },
    ],
    ["telegram", "registerTelegramBot", ["Bot token"], { bot_token: "first" }],
  ] as const)(
    "submits %s through the existing API and closes after success",
    async (channel, method, labels, payload) => {
      if (channel === "slack" || channel === "dingtalk") state.role = "member";
      const close = vi.fn();
      vi.mocked(api[method]).mockResolvedValue(active as never);
      show(
        <ChannelConnectDialog
          agents={[agent]}
          initialAgent={agent}
          initialChannel={channel}
          open
          onOpenChange={close}
        />,
      );
      const row = await screen.findByRole("button", {
        name: new RegExp(`^${platformName[channel]}$`),
      });
      await waitFor(() => expect(row).toBeEnabled());
      fireEvent.click(row);
      labels.forEach((label, index) =>
        fireEvent.change(screen.getByLabelText(label), {
          target: { value: index === 0 ? " first " : " second " },
        }),
      );
      expect(screen.getByLabelText(labels.at(-1)!)).toHaveAttribute(
        "type",
        "password",
      );
      fireEvent.click(screen.getByRole("button", { name: "Connect" }));
      await waitFor(() =>
        expect(api[method]).toHaveBeenCalledWith("ws-1", "agent-1", payload),
      );
      await waitFor(() => expect(close).toHaveBeenCalledWith(false));
    },
  );

  it("keeps inputs and localized WeCom errors after rejected credentials", async () => {
    vi.mocked(api.registerWecomBYO).mockRejectedValue(
      new ApiError("English server detail", 400, "Bad Request", {
        code: "wecom_credentials_rejected",
      }),
    );
    show(
      <ChannelConnectDialog
        agents={[agent]}
        initialAgent={agent}
        initialChannel="wecom"
        open
        onOpenChange={vi.fn()}
      />,
    );
    const wecom = await screen.findByRole("button", { name: "WeCom" });
    await waitFor(() => expect(wecom).toBeEnabled());
    fireEvent.click(wecom);
    fireEvent.change(screen.getByLabelText("Bot ID"), {
      target: { value: "bot" },
    });
    fireEvent.change(screen.getByLabelText("Long-connection secret"), {
      target: { value: "secret" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Connect" }));
    expect(await screen.findByRole("alert")).not.toHaveTextContent(
      "English server detail",
    );
    expect(screen.getByLabelText("Long-connection secret")).toHaveValue(
      "secret",
    );
  });

  it("requires an agent selection when opened from the overview", async () => {
    show(
      <ChannelConnectDialog
        agents={[agent, otherAgent]}
        initialChannel="telegram"
        open
        onOpenChange={vi.fn()}
      />,
    );
    const telegram = await screen.findByRole("button", { name: "Telegram" });
    expect(telegram).toBeDisabled();
    fireEvent.change(screen.getByLabelText("Agent"), {
      target: { value: "agent-2" },
    });
    await waitFor(() => expect(telegram).toBeEnabled());
    fireEvent.click(telegram);
    expect(screen.getByLabelText("Bot token")).toBeInTheDocument();
  });
});

describe("workspace overview", () => {
  it("does not show WeCom while loading or when disabled, even for owners", async () => {
    state.role = "owner";
    vi.mocked(api.listWecomInstallations).mockResolvedValue({
      configured: false,
      installations: [],
    });
    show(<ChannelsTab />);
    expect(screen.queryByText("WeCom")).toBeNull();
    await waitFor(() => expect(screen.getAllByRole("button", { name: "Connect" })).toHaveLength(5));
    expect(screen.queryByText("WeCom")).toBeNull();
  });

  it("keeps active WeCom bots reachable when new connections are disabled", async () => {
    vi.mocked(api.listWecomInstallations).mockResolvedValue({
      configured: false,
      installations: [{ ...active, bot_id: "bot", installer_user_id: "user-1" }],
    });
    show(<ChannelsTab />);
    expect(await screen.findByRole("link", { name: "Mika" })).toBeInTheDocument();
    expect(screen.getByText("WeCom")).toBeInTheDocument();
  });

  it("lets admins disconnect an installation whose agent was deleted", async () => {
    vi.mocked(api.listTelegramInstallations).mockResolvedValue(
      listing([{ ...active, agent_id: "deleted-agent" }]) as never,
    );
    vi.mocked(api.deleteTelegramInstallation).mockResolvedValue(undefined);
    show(<ChannelsTab />);
    expect(await screen.findByText("Agent unavailable")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Disconnect" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(api.deleteTelegramInstallation).not.toHaveBeenCalled();
    fireEvent.click(within(dialog).getByRole("button", { name: "Disconnect" }));
    await waitFor(() =>
      expect(api.deleteTelegramInstallation).toHaveBeenCalledWith("ws-1", "i1"),
    );
  });

  it("links each connected agent to their channels, and redirects old detail links", async () => {
    state.search = "tab=channels&integration=slack";
    vi.mocked(api.listSlackInstallations).mockResolvedValue(
      listing([active]) as never,
    );
    show(<ChannelsTab />);
    expect(await screen.findByRole("link", { name: "Mika" })).toHaveAttribute(
      "href",
      "/acme/agents/agent-1?view=channels",
    );
    expect(state.replace).toHaveBeenCalledWith("/acme/settings?tab=channels");
    expect(screen.queryByText("Who can connect")).toBeNull();
    expect(screen.getAllByText("Agent owner or workspace admin")).toHaveLength(4);
    expect(screen.getAllByText("Workspace admins only")).toHaveLength(2);
    expect(screen.getAllByRole("button", { name: "Connect" })).toHaveLength(6);
    for (const channel of ["lark", "slack", "dingtalk", "wecom", "telegram", "weixin"]) {
      expect(
        document.querySelector(`[data-settings-anchor="${channel}"]`),
      ).not.toBeNull();
    }
  });

  it.each(["listTelegramInstallations", "listWecomInstallations"] as const)(
    "allows retry when %s fails",
    async (method) => {
      vi.mocked(api[method]).mockRejectedValueOnce(new Error("offline"));
      show(<ChannelsTab />);
      expect(await screen.findByRole("alert")).toHaveTextContent(
        "Status unavailable",
      );
      fireEvent.click(screen.getByRole("button", { name: "Scan again" }));
      await waitFor(() => expect(api[method]).toHaveBeenCalledTimes(2));
      await waitFor(() => expect(screen.getAllByRole("button", { name: "Connect" })).toHaveLength(6));
    },
  );

  it("keeps channel status labels single-line and decoupled from the channel subtitle", async () => {
    vi.mocked(api.listTelegramInstallations).mockResolvedValue({
      configured: false,
      installations: [],
    });
    show(<ChannelsTab />);
    const telegramRow = document.querySelector('[data-settings-anchor="telegram"]');
    expect(telegramRow).not.toBeNull();
    const status = await within(telegramRow as HTMLElement).findByText("Connection unavailable");
    expect(status).toHaveClass("whitespace-nowrap");
  });
});
