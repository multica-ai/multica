// @vitest-environment jsdom
import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClientProvider, type InfiniteData } from "@tanstack/react-query";
import type { Editor } from "@tiptap/core";
import { toast } from "sonner";
import { EMPTY_AGENT_DRAFT, decodeBuilderInput, encodeBuilderInput } from "@multica/core/agents";
import { ApiClient, ApiError, setApiInstance } from "@multica/core/api";
import { createAuthStore, registerAuthStore } from "@multica/core/auth";
import { createChatStore, registerChatStore, useChatStore } from "@multica/core/chat";
import { abortAll } from "@multica/core/drafts/upload-coordinator";
import { chatKeys } from "@multica/core/chat/queries";
import { createQueryClient } from "@multica/core/query-client";
import type { Attachment, ChatMessagesPage } from "@multica/core/types";
import { TooltipProvider } from "@multica/ui/components/ui/tooltip";
import enAgents from "../../locales/en/agents.json";
import enChat from "../../locales/en/chat.json";
import { renderWithI18n } from "../../test/i18n";
import { BuilderConversation } from "./builder-conversation";
import { useBuilderSession } from "./use-builder-session";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "studio" }));

// jsdom has no row measurements. Render the real bubbles and retry actions.
vi.mock("../../chat/components/chat-virtual-list", () => ({
  ChatVirtualList: ({ data, itemContent }: {
    data: { key: string }[];
    itemContent: (index: number, item: unknown) => React.ReactNode;
  }) => data.map((item, index) => <div key={item.key}>{itemContent(index, item)}</div>),
}));

const sessionId = "builder-session";
const draftKey = "agent-builder:" + sessionId;
const file: Attachment = {
  id: "11111111-2222-4333-8444-555555555555",
  filename: "workflow.png", content_type: "image/png", size_bytes: 68,
  workspace_id: "studio", uploader_type: "member", uploader_id: "author",
  chat_session_id: sessionId, chat_message_id: null, issue_id: null, comment_id: null,
  url: "/storage/workflow.png", download_url: "/private?signature=temporary",
  markdown_url: "/api/attachments/11111111-2222-4333-8444-555555555555/download",
  created_at: "2026-01-01T00:00:00Z",
};
const encode = (text: string) => encodeBuilderInput(text, EMPTY_AGENT_DRAFT, [], [], null, []);
const prompt = `![workflow](${file.markdown_url})\n\nUse this workflow`;
const accepted = { message_id: "message", task_id: "task", created_at: file.created_at };

function Conversation({ online }: { online: boolean }) {
  const [runtimeId, setRuntimeId] = useState("runtime-a");
  const builder = useBuilderSession({
    sessionId, encodeInput: encode, runtimeId, onRuntimeChanged: setRuntimeId,
  });
  const messages = builder.messages.map((m) => ({ ...m, content: decodeBuilderInput(m.content) }));
  return (
    <BuilderConversation
      sessionId={sessionId}
      runtimeOnline={online}
      messages={messages}
      loading={builder.messagesLoading}
      pendingTask={builder.pendingTask}
      onSend={builder.send}
      onStop={builder.stop}
      error={builder.error}
      restoreDraftRequest={builder.restoreDraftRequest}
      onRestoreDraftApplied={builder.handleRestoreDraftApplied}
    />
  );
}

let client: ApiClient;
beforeEach(() => {
  client = new ApiClient("");
  setApiInstance(client);
  registerAuthStore(createAuthStore({ api: client, storage: localStorage, cookieAuth: true }));
  registerChatStore(createChatStore({ storage: localStorage }));
  useChatStore.setState({ activeSessionId: "other-chat" });
  vi.spyOn(toast, "error");
  vi.spyOn(client, "listChatMessages").mockResolvedValue([]);
  vi.spyOn(client, "getPendingChatTask").mockResolvedValue({});
  vi.spyOn(client, "listChatDraftRestores").mockResolvedValue({ restores: [] });
  vi.spyOn(client, "uploadFile").mockResolvedValue(file);
  vi.spyOn(client, "sendChatMessage").mockResolvedValue(accepted);
  vi.stubGlobal("URL", class extends URL {
    static createObjectURL() { return "blob:workflow"; }
    static revokeObjectURL() {}
  });
});

afterEach(() => {
  cleanup();
  abortAll();
  localStorage.clear();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

async function mount(online = true) {
  const qc = createQueryClient();
  const { container } = renderWithI18n(
    <QueryClientProvider client={qc}>
      <TooltipProvider><Conversation online={online} /></TooltipProvider>
    </QueryClientProvider>,
  );
  const editor = await waitFor(() => {
    const element = container.querySelector<HTMLElement & { editor: Editor }>(".tiptap");
    expect(element).toBeTruthy();
    return element!;
  });
  const send = () => fireEvent.click(container.querySelector('[data-slot="chat-send-button"] button')!);
  const write = (text: string) => act(() => { editor.editor.commands.insertContent(text); });
  return { editor, send, write, container, qc };
}

describe("Builder chat attachments", () => {
  it("keeps uploads disabled without an online runtime", async () => {
    const { container, editor } = await mount(false);
    expect(container.querySelector('input[type="file"]')).toBeNull();
    fireEvent.paste(editor, { clipboardData: { files: [new File(["text"], "notes.txt")], getData: () => "" } });
    expect(client.uploadFile).not.toHaveBeenCalled();
  });

  it("sends a pasted image with this session's text and keeps both on failure", async () => {
    const { editor, send, write, qc } = await mount();
    vi.mocked(client.sendChatMessage).mockRejectedValueOnce(new Error("Try again"));
    const image = new File([Uint8Array.of(137, 80, 78, 71)], file.filename, { type: "image/png" });
    fireEvent.paste(editor, { clipboardData: { files: [image], getData: () => "" } });
    await waitFor(() => expect(client.uploadFile).toHaveBeenCalledTimes(1));
    expect(vi.mocked(client.uploadFile).mock.calls[0]?.[1]).toMatchObject({ chatSessionId: sessionId });
    await waitFor(() => expect(useChatStore.getState().inputDrafts[draftKey]).toContain(file.markdown_url));
    write("Use this workflow");
    send();
    send();
    await screen.findByRole("alert");
    expect(editor).toHaveTextContent("Use this workflow");
    await waitFor(() => expect(client.sendChatMessage).toHaveBeenCalledTimes(1));
    const [session, content, ids] = vi.mocked(client.sendChatMessage).mock.calls[0]!;
    expect(session).toBe(sessionId);
    expect(ids).toEqual([file.id]);
    expect(decodeBuilderInput(content)).toContain("Use this workflow");
    expect(content).not.toMatch(/signature|blob:|data:image/);
    expect(useChatStore.getState().inputDraftAttachments[draftKey]).toHaveLength(1);
    send();
    await waitFor(() => expect(client.sendChatMessage).toHaveBeenCalledTimes(2));
    expect(vi.mocked(client.sendChatMessage).mock.calls[1]?.slice(0, 3)).toEqual([session, content, ids]);
    await waitFor(() => expect(useChatStore.getState().inputDraftAttachments[draftKey]).toBeUndefined());
    expect(client.uploadFile).toHaveBeenCalledTimes(1);
    const page = qc.getQueryData<InfiniteData<ChatMessagesPage>>(chatKeys.messagesPage(sessionId));
    expect(page?.pages[0]?.messages[0]?.attachments).toMatchObject([{ id: file.id, markdown_url: file.markdown_url }]);
  });

  it("restores the decoded request and detached files from a deferred cancellation", async () => {
    vi.mocked(client.listChatDraftRestores).mockResolvedValue({ restores: [{
      id: "restore", chat_session_id: sessionId, content: encode(prompt), attachments: [file],
    }] });
    vi.spyOn(client, "consumeChatDraftRestore").mockResolvedValue(undefined);
    const { editor, send } = await mount();
    await waitFor(() => expect(editor).toHaveTextContent("Use this workflow"));
    expect(editor).not.toHaveTextContent("MULTICA_AGENT_BUILDER_INPUT");
    expect(client.consumeChatDraftRestore).toHaveBeenCalledWith(sessionId, "restore");
    send();
    await waitFor(() => expect(client.sendChatMessage).toHaveBeenCalledTimes(1));
    expect(vi.mocked(client.sendChatMessage).mock.calls[0]?.[2]).toEqual([file.id]);
    expect(client.uploadFile).not.toHaveBeenCalled();
  });

  const failedTurn = () => {
    const turn = { chat_session_id: sessionId, task_id: "failed", created_at: file.created_at };
    vi.mocked(client.listChatMessages).mockResolvedValue([
      { ...turn, id: "source", role: "user", content: encode(prompt), attachments: [file] },
      { ...turn, id: "failure", role: "assistant", content: "disconnected", failure_reason: "agent_error.provider_network" },
    ]);
  };

  it("resends a failed message by its ID and keeps the next draft", async () => {
    failedTurn();
    const next = { ...file, id: "later", markdown_url: "/api/attachments/later/download" };
    vi.mocked(client.uploadFile).mockResolvedValue(next);
    vi.mocked(client.sendChatMessage)
      .mockRejectedValueOnce(new Error("Unavailable"))
      .mockResolvedValue({ ...accepted, attachment_ids: ["copy"] });
    const { editor, write, container, qc } = await mount();
    fireEvent.change(container.querySelector('input[type="file"]')!, {
      target: { files: [new File(["later"], file.filename, { type: "image/png" })] },
    });
    await waitFor(() => expect(useChatStore.getState().inputDrafts[draftKey]).toContain(next.markdown_url));
    write("Next request");

    const retry = await screen.findByRole("button", { name: enChat.message_list.retry_action });
    fireEvent.click(retry);
    await screen.findByRole("alert");
    fireEvent.click(retry);
    await waitFor(() => expect(client.sendChatMessage).toHaveBeenCalledTimes(2));
    expect(client.sendChatMessage).toHaveBeenLastCalledWith(
      sessionId, encode(prompt), undefined, { resendMessageId: "source", expectedRuntimeId: "runtime-a" },
    );
    // The server makes the copy: the browser uploaded only the next draft's file.
    expect(client.uploadFile).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(qc.getQueryData<InfiniteData<ChatMessagesPage>>(chatKeys.messagesPage(sessionId))
      ?.pages[0]?.messages.find((m) => m.id === accepted.message_id)?.attachments).toEqual([file]));
    expect(toast.error).not.toHaveBeenCalled();
    expect(editor).toHaveTextContent("Next request");
    expect(useChatStore.getState().inputDraftAttachments[draftKey]).toMatchObject([
      { attachment: { id: next.id } },
    ]);
  });

  it("explains a resend refused because attachment storage is full", async () => {
    failedTurn();
    vi.mocked(client.sendChatMessage).mockRejectedValue(
      new ApiError("full", 403, "Forbidden", { code: "storage_limit_reached" }),
    );
    await mount();
    fireEvent.click(await screen.findByRole("button", { name: enChat.message_list.retry_action }));
    expect(await screen.findByRole("alert")).toHaveTextContent(enChat.input.storage_full_toast);
  });

  it("sends to the new runtime only after saying that it changed", async () => {
    failedTurn();
    vi.mocked(client.sendChatMessage)
      .mockRejectedValueOnce(new ApiError("switched", 409, "Conflict", {
        code: "chat_runtime_changed", runtime_id: "runtime-b",
      }))
      .mockResolvedValue({ ...accepted, attachment_ids: ["copy"] });
    await mount();
    const retry = await screen.findByRole("button", { name: enChat.message_list.retry_action });
    fireEvent.click(retry);
    expect(await screen.findByRole("alert"))
      .toHaveTextContent(enAgents.creation_studio.builder.runtime_changed);
    expect(client.sendChatMessage).toHaveBeenCalledTimes(1);
    fireEvent.click(retry);
    await waitFor(() => expect(client.sendChatMessage).toHaveBeenCalledTimes(2));
    expect(vi.mocked(client.sendChatMessage).mock.calls.map((call) => call[3]?.expectedRuntimeId))
      .toEqual(["runtime-a", "runtime-b"]);
  });

  it("says so when the server sent the text without the files", async () => {
    failedTurn();
    await mount();
    fireEvent.click(await screen.findByRole("button", { name: enChat.message_list.retry_action }));
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith(enChat.input.attachment_bind_failed_toast));
  });

  it("omits a picked file removed before sending text", async () => {
    const { editor, container, write, send } = await mount();
    fireEvent.change(container.querySelector('input[type="file"]')!, {
      target: { files: [new File(["sample"], file.filename, { type: "image/png" })] },
    });
    await waitFor(() => expect(useChatStore.getState().inputDrafts[draftKey]).toContain(file.markdown_url));
    act(() => { editor.editor.commands.selectAll(); });
    write("Just text");
    send();
    await waitFor(() => expect(client.sendChatMessage).toHaveBeenCalledTimes(1));
    const [, content, ids] = vi.mocked(client.sendChatMessage).mock.calls[0]!;
    expect(ids).toBeUndefined();
    expect(decodeBuilderInput(content)).toBe("Just text");
  });
});
