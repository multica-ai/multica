import { afterEach, beforeEach, expect, it } from "vitest";
import { act, cleanup, render, waitFor } from "@testing-library/react";
import type { Editor } from "@tiptap/core";
import { QueryClientProvider } from "@tanstack/react-query";
import { ApiClient, setApiInstance } from "@multica/core/api";
import { createAuthStore, registerAuthStore } from "@multica/core/auth";
import { createChatStore, registerChatStore, useChatStore } from "@multica/core/chat";
import { I18nProvider } from "@multica/core/i18n/react";
import { createQueryClient } from "@multica/core/query-client";
import type { StorageAdapter } from "@multica/core/types";
import enCommon from "../../locales/en/common.json";
import enChat from "../../locales/en/chat.json";
import enEditor from "../../locales/en/editor.json";
import enIssues from "../../locales/en/issues.json";
import { ChatInput } from "./chat-input";

// Where typing lands after a focus request, through the real editor: a mocked
// one has no caret, so it can't tell the start of a draft from its end.

const resources = { en: { common: enCommon, chat: enChat, editor: enEditor, issues: enIssues } };

beforeEach(() => {
  const values = new Map<string, string>();
  const storage: StorageAdapter = {
    getItem: (key) => values.get(key) ?? null,
    setItem: (key, value) => { values.set(key, value); },
    removeItem: (key) => { values.delete(key); },
  };
  const client = new ApiClient("");
  setApiInstance(client);
  registerAuthStore(createAuthStore({ api: client, storage, cookieAuth: true }));
  registerChatStore(createChatStore({ storage }));
});

afterEach(cleanup);

async function mountComposer(drafts: { A: string; B: string }) {
  useChatStore.setState({ activeSessionId: "A", selectedAgentId: "agent", inputDrafts: drafts });
  const queryClient = createQueryClient();
  const ui = (focusRequest: number) => (
    <QueryClientProvider client={queryClient}>
      <I18nProvider locale="en" resources={resources}>
        <ChatInput agentName="Synthetic agent" onSend={() => false} focusRequest={focusRequest} />
      </I18nProvider>
    </QueryClientProvider>
  );
  const view = render(ui(0));
  await waitFor(() => expect(view.container.querySelector(".tiptap")).not.toBeNull());
  const element = view.container.querySelector<HTMLElement & { editor: Editor }>(".tiptap")!;
  const { editor } = element;
  return {
    element,
    editor,
    requestFocus: (request: number) => view.rerender(ui(request)),
    /** Insert at the caret, as a keystroke does. */
    type: (text: string) => act(() => { editor.view.dispatch(editor.state.tr.insertText(text)); }),
  };
}

it.each([
  ["an empty composer", ""],
  ["a shorter draft", "hey"],
])("types after the saved draft of a chat switched to from %s", async (_from, draftA) => {
  const composer = await mountComposer({ A: draftA, B: "saved draft" });
  act(() => { composer.editor.commands.focus("end"); });

  act(() => { useChatStore.getState().setActiveSession("B"); });
  await waitFor(() => expect(composer.element).toHaveTextContent("saved draft"));
  composer.requestFocus(1);

  composer.type("!");
  expect(composer.element.textContent).toBe("saved draft!");
});

it("types after the saved draft when the focus request comes with the switch", async () => {
  const composer = await mountComposer({ A: "hey", B: "saved draft" });
  composer.requestFocus(1);

  act(() => {
    useChatStore.getState().setActiveSession("B");
    composer.requestFocus(2);
  });
  await waitFor(() => expect(composer.element).toHaveTextContent("saved draft"));

  composer.type("!");
  expect(composer.element.textContent).toBe("saved draft!");
});

it("types after the saved draft on returning to it from a chat that took no focus", async () => {
  const composer = await mountComposer({ A: "saved draft", B: "" });
  composer.requestFocus(1);

  // An archived chat, Back or a link shows B without a focus request.
  act(() => { useChatStore.getState().setActiveSession("B"); });
  await waitFor(() => expect(composer.element.textContent).toBe(""));
  act(() => { useChatStore.getState().setActiveSession("A"); });
  await waitFor(() => expect(composer.element).toHaveTextContent("saved draft"));
  composer.requestFocus(2);

  composer.type("!");
  expect(composer.element.textContent).toBe("saved draft!");
});

it("keeps the caret where it was when the same draft is focused again", async () => {
  const composer = await mountComposer({ A: "saved draft", B: "" });
  composer.requestFocus(1);
  act(() => { composer.editor.commands.setTextSelection(6); });

  composer.requestFocus(2);

  composer.type("!");
  expect(composer.element.textContent).toBe("saved! draft");
});
