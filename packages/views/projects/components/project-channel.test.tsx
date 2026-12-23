import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { api, ApiError } from "@multica/core/api";
import { I18nProvider } from "@multica/core/i18n/react";
import type { ChatWakeup, Project } from "@multica/core/types";
import { afterEach, describe, expect, it, vi } from "vitest";
import projects from "../../locales/en/projects.json";
import { ProjectChannel } from "./project-channel";

vi.mock("@multica/core/api", async (importOriginal) => ({
  ...await importOriginal<typeof import("@multica/core/api")>(),
  api: { getProjectChannel: vi.fn(), postProjectChannel: vi.fn(), listProjectChannelWakeups: vi.fn(), getProjectCheckin: vi.fn() },
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (select: (s: { user: { id: string } }) => unknown) => select({ user: { id: "member" } }),
}));
vi.mock("@multica/core/chat/queries", () => ({
  chatSessionsOptions: () => ({ queryKey: ["sessions"], queryFn: async () => [] }),
  channelWakeupsOptions: () => ({ queryKey: ["wakeups"], queryFn: () => api.listProjectChannelWakeups("p") }),
}));
vi.mock("@multica/core/workspace/queries", () => ({
  agentListOptions: () => ({
    queryKey: ["agents"],
    queryFn: async () => [{ id: "a", name: "Atlas" }, { id: "b", name: "Team Lead" }],
  }),
}));
vi.mock("../../layout/page-header", () => ({ CollapsedNavTrigger: () => null }));
vi.mock("../../chat/components/chat-conversation-body", () => ({ ChatConversationBody: () => null }));
vi.mock("../../chat/components/use-chat-conversation", () => ({ useChatConversation: vi.fn() }));
vi.mock("../../chat/floating-chat-visibility", () => ({ useSuppressChatFab: vi.fn() }));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));
vi.mock("../../rich-content", () => ({ RichContent: () => null }));
vi.mock("./project-workbench-lead-picker", () => ({ ProjectWorkbenchLeadPicker: ({ onSelect }: { onSelect: (id: string) => void }) => (
  <button onClick={() => onSelect("a")}>Assign Atlas</button>
) }));
vi.mock("./project-running-agents-pill", () => ({ ProjectRunningAgentsPill: () => null }));

const feed = { lead: "a", visibility: "workspace", can_call: true, messages: [] };
afterEach(() => vi.resetAllMocks());

async function setup(lead = "a") {
  const read = vi.mocked(api.getProjectChannel).mockResolvedValue({ ...feed, lead });
  const post = vi.mocked(api.postProjectChannel).mockResolvedValue(undefined);
  const client = new QueryClient();
  const assign = vi.fn();
  render(
    <QueryClientProvider client={client}>
      <I18nProvider locale="en" resources={{ en: { projects } }}>
        <ProjectChannel project={{ id: "p", title: "Project" } as Project} sessionId="" legacy={null} onSwapLeadAgent={assign} />
      </I18nProvider>
    </QueryClientProvider>,
  );
  if (lead) await screen.findByTitle(lead === "a" ? "Atlas" : "Team Lead");
  const input = await screen.findByRole("textbox");
  const send = screen.getByRole("button", { name: "Send" });
  const refresh = () => act(async () => {
    await client.invalidateQueries({ queryKey: ["project-channel"] });
  });
  return { read, post, refresh, input, send, assign };
}

describe("project channel", () => {
  it("keeps replies to a silent check-in reachable from the channel", async () => {
    const { read, refresh } = await setup();
    const root = {
      id: "topic", root: "topic", reply: null, author: "a", name: "Atlas", agent: true,
      body: "", excerpt: "", broadcast: false, request: null, executor: "Atlas", can_supplement: false,
      at: "2026-12-23T01:00:00Z", task: "checkin", status: "completed", steps: [], following: null, seen: null,
    };
    read.mockResolvedValue({ ...feed, messages: [
      root,
      { ...root, id: "follow", reply: root.id, author: "peer", name: "Lee", agent: false, body: "Any blockers?", task: null, status: "" },
    ] });
    await refresh();
    fireEvent.click(await screen.findByRole("button", { name: /1 reply/i }));
    expect(await screen.findByText("Any blockers?")).toBeVisible();
  });

  it("shows what a private lead owes to members who cannot call it", async () => {
    vi.mocked(api.listProjectChannelWakeups).mockResolvedValue([
      { id: "w", status: "active", kind: "at", title: "Ship", requester_id: "peer", requester_name: "Lee", expires_at: "2026-12-24T01:00:00Z" } as ChatWakeup,
    ]);
    const { read, refresh } = await setup("");
    expect(screen.queryByTestId("project-wakeup-trigger")).toBeNull();
    read.mockResolvedValue({ ...feed, lead: "hidden", can_call: false });
    await refresh();
    await waitFor(() => expect(screen.getByTestId("project-wakeup-trigger")).toHaveAccessibleName("1 follow-up"));
  });

  it("keeps the human draft when assigning the first lead without sending it", async () => {
    const { input, send, read, refresh, post, assign } = await setup("");
    fireEvent.change(input, { target: { value: "Bring the latest numbers" } });
    expect(send).toBeEnabled();
    fireEvent.click(screen.getByText("Assign Atlas"));
    expect(assign).toHaveBeenCalledWith("a");
    read.mockResolvedValue(feed);
    await refresh();
    await screen.findByTitle("Atlas");
    expect(screen.getByRole("textbox")).toHaveValue("Bring the latest numbers");
    expect(post).not.toHaveBeenCalled();
  });

  it.each([
    ["@Atlas帮我们核一下", "a"],
    ["@Atlas：按平台拆", "a"],
    ["请@Team Lead帮忙", "b"],
    ["@AtlasBot please", undefined],
    ["contact@Atlas.com", undefined],
  ] as const)("resolves the recipient of %s", async (body, lead) => {
    const { input, send, post } = await setup(lead);
    fireEvent.change(input, { target: { value: body } });
    fireEvent.click(send);
    await waitFor(() => expect(post).toHaveBeenCalledOnce());
    expect(post.mock.calls[0]?.[1]).toMatchObject({ body, lead });
  });

  it.each(["typed", "picked"])("blocks a stale %s lead after a swap", async (mode) => {
    const { input, send, read, refresh, post } = await setup();
    if (mode === "picked") fireEvent.click(screen.getByTitle("Atlas"));
    const value = mode === "picked" ? "Please check" : "@Atlas帮忙";
    fireEvent.change(input, { target: { value } });
    read.mockResolvedValue({ ...feed, lead: "b" });
    await refresh();
    await screen.findByText("Lead changed");
    expect(input).toHaveValue(value);
    fireEvent.change(input, { target: { value: value + "!" } });
    expect(send).toBeDisabled();
    fireEvent.click(send);
    expect(post).not.toHaveBeenCalled();
  });

  it("keeps the composer on a network failure but drops cached data on loss of access", async () => {
    const { input, read, refresh } = await setup();
    fireEvent.change(input, { target: { value: "draft" } });
    read.mockRejectedValueOnce(new Error("offline"));
    await refresh();
    expect(screen.getByRole("textbox")).toHaveValue("draft");
    read.mockRejectedValueOnce(new ApiError("Forbidden", 403, "Forbidden"));
    await refresh();
    await waitFor(() => expect(screen.queryByRole("textbox")).toBeNull());
    read.mockRejectedValueOnce(new Error("offline"));
    await refresh();
    expect(screen.queryByRole("textbox")).toBeNull();
  });
});
