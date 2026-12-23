import type { ComponentProps } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, waitFor } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import type { Editor } from "@tiptap/core";
import { ApiClient, setApiInstance } from "@multica/core/api";
import { createAuthStore, registerAuthStore } from "@multica/core/auth";
import { createChatStore, registerChatStore, useChatStore } from "@multica/core/chat";
import { I18nProvider } from "@multica/core/i18n/react";
import { issueKeys } from "@multica/core/issues/queries";
import { useCommentComposerStore } from "@multica/core/issues/stores";
import { setCurrentWorkspace } from "@multica/core/platform";
import { createQueryClient } from "@multica/core/query-client";
import { getShortcutPlatform } from "@multica/core/shortcuts";
import type { StorageAdapter } from "@multica/core/types";
import { armSuggestionTrigger } from "../../editor/extensions/suggestion-trigger-arming";
import { getTestResources } from "../../test/i18n";
import { ChatInput } from "./chat-input";

vi.mock("../../issues/components/issue-mention-card", () => ({
  IssueMentionCard: ({ issueId }: { issueId: string }) => <span>{issueId}</span>,
}));

/**
 * chat-input.test.tsx mocks ContentEditor, so it calls onAlternateSubmit
 * directly. This file presses the real keys to pin which of the picker and the
 * send shortcuts gets them while a reply is running.
 */
const WS = "ws-chat-picker";
const send = {
  key: "Enter",
  ...(getShortcutPlatform() === "macos" ? { metaKey: true } : { ctrlKey: true }),
};
const alternateSend = { ...send, altKey: true };

type ChatInputOnSend = ComponentProps<typeof ChatInput>["onSend"];

beforeEach(async () => {
  const values = new Map<string, string>();
  const storage: StorageAdapter = {
    getItem: (key) => values.get(key) ?? null,
    setItem: (key, value) => { values.set(key, value); },
    removeItem: (key) => { values.delete(key); },
  };
  const client = new ApiClient("");
  // Nothing here reads the network; keep background queries pending.
  vi.stubGlobal("fetch", vi.fn(() => new Promise(() => {})));
  setApiInstance(client);
  registerAuthStore(createAuthStore({ api: client, storage, cookieAuth: true }));
  registerChatStore(createChatStore({ storage }));
  // Selecting a workspace reloads the chat store in a microtask; choose the
  // session only after that, or the reload clears it.
  setCurrentWorkspace("chat-picker", WS);
  await Promise.resolve();
  useChatStore.setState({ activeSessionId: "session", selectedAgentId: "agent" });
  useCommentComposerStore.setState({ runningAgentReply: "steer" });
  Element.prototype.scrollIntoView = vi.fn();
});

afterEach(() => {
  cleanup();
  setCurrentWorkspace(null, null);
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

async function mountRunningChat() {
  const onSend = vi.fn<ChatInputOnSend>(async () => true);
  const queryClient = createQueryClient();
  queryClient.setQueryData(issueKeys.list(WS), {
    byStatus: {
      unstarted: {
        total: 1,
        issues: [{ id: "iss-99", workspace_id: WS, number: 99, identifier: "MUL-99", title: "Synthetic issue", status: "todo", status_category: "unstarted", priority: "none", created_at: "2026-01-01T00:00:00Z", updated_at: "2026-01-01T00:00:00Z" }],
      },
    },
  });
  const view = render(
    <QueryClientProvider client={queryClient}>
      <I18nProvider locale="en" resources={getTestResources()}>
        <ChatInput
          agentName="Synthetic agent"
          isRunning
          allowSubmitWhileRunning
          canSteerWhileRunning
          slashSkills={[{ id: "550e8400-e29b-41d4-a716-446655440000", name: "release-notes", description: "", enabled: true }]}
          onSend={onSend}
        />
      </I18nProvider>
    </QueryClientProvider>,
  );
  await waitFor(() => expect(view.container.querySelector(".tiptap")).not.toBeNull());
  const input = view.container.querySelector<HTMLElement & { editor: Editor }>(".tiptap")!;
  const press = (init: KeyboardEventInit) =>
    act(async () => { fireEvent.keyDown(input, init); });
  return { input, onSend, press, view };
}

async function typeWithPicker(input: HTMLElement & { editor: Editor }, char: string) {
  await act(async () => {
    input.editor.commands.focus("end");
    input.editor.view.dispatch(
      armSuggestionTrigger(input.editor.state.tr.insertText(`check ${char}`, 1), 7),
    );
  });
  await waitFor(() => expect(document.querySelector('[data-mc="editor-menu"]')).not.toBeNull());
}

describe("ChatInput alternate send with a suggestion picker open", () => {
  it("accepts the highlighted issue first, then sends it in the other mode", async () => {
    const { input, onSend, press } = await mountRunningChat();
    await typeWithPicker(input, "#");

    await press(alternateSend);
    expect(onSend).not.toHaveBeenCalled();
    expect(JSON.stringify(input.editor.getJSON())).toContain("iss-99");

    await press(alternateSend);
    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    expect(onSend.mock.calls[0]![0]).toContain("iss-99");
    expect(onSend.mock.calls[0]![4]).toMatchObject({ queue: true });
  });

  it("accepts the highlighted skill first, after which only the normal send works and it queues", async () => {
    const { input, onSend, press, view } = await mountRunningChat();
    await typeWithPicker(input, "$");
    // Let the typed text reach the draft first, as it does at normal typing speed.
    await waitFor(() => expect(useChatStore.getState().inputDrafts.session).toBe("check $"));

    await press(alternateSend);
    expect(onSend).not.toHaveBeenCalled();
    expect(JSON.stringify(input.editor.getJSON())).toContain("slashCommand");

    // Holding Option/Alt already previews Queue on the button, so release it and
    // wait for the debounced draft itself to carry the skill: that is what locks
    // the message to Queue.
    fireEvent.keyUp(input, { key: "Alt" });
    await waitFor(() =>
      expect(useChatStore.getState().inputDrafts.session).toContain("slash://skill/"),
    );
    expect(view.getByRole("button", { name: "Queue message" })).toBeInTheDocument();
    await press(alternateSend);
    expect(onSend).not.toHaveBeenCalled();

    await press(send);
    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    expect(onSend.mock.calls[0]![4]).toMatchObject({ queue: true });
  });
});
