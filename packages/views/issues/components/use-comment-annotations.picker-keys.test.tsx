import { useState } from "react";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { Editor } from "@tiptap/core";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiClient, setApiInstance } from "@multica/core/api";
import { createAuthStore, registerAuthStore } from "@multica/core/auth";
import { issueKeys } from "@multica/core/issues/queries";
import { useCommentDraftStore } from "@multica/core/issues/stores";
import { setCurrentWorkspace } from "@multica/core/platform";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { armSuggestionTrigger } from "../../editor/extensions/suggestion-trigger-arming";
import { renderWithI18n } from "../../test/i18n";
import { useCommentAnnotations } from "./use-comment-annotations";

vi.mock("./issue-mention-card", () => ({
  IssueMentionCard: ({ issueId }: { issueId: string }) => <span>{issueId}</span>,
}));

/**
 * use-comment-annotations.test.tsx replaces ContentEditor with a textarea, so
 * it cannot see how the pickers, the submit shortcut and the popup's document
 * level Escape listener share one key press. This file mounts the real editor.
 */
const WS = "ws-annotation-picker";
const KEY = "reply:issue:root" as const;

function createClient() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  });
  client.setQueryData(workspaceKeys.skills(WS), [
    { id: "skill-1", workspace_id: WS, name: "release-notes", description: "", visibility: "workspace", created_by: "u", created_at: "2026-01-01T00:00:00Z", updated_at: "2026-01-01T00:00:00Z" },
  ]);
  client.setQueryData(issueKeys.list(WS), {
    byStatus: {
      unstarted: {
        total: 1,
        issues: [{ id: "iss-99", workspace_id: WS, number: 99, identifier: "MUL-99", title: "Synthetic issue", status: "todo", status_category: "unstarted", priority: "none", created_at: "2026-01-01T00:00:00Z", updated_at: "2026-01-01T00:00:00Z" }],
      },
    },
  });
  return client;
}

function Fixture() {
  const [client] = useState(createClient);
  return (
    <QueryClientProvider client={client}>
      <Card />
    </QueryClientProvider>
  );
}

function Card() {
  const annotation = useCommentAnnotations({
    issueId: "issue",
    draftKey: KEY,
    sources: [{ id: "root", name: "Author" }],
    enabled: true,
  });
  return (
    <div ref={annotation.cardRef} {...annotation.captureProps}>
      {annotation.popup}
      {annotation.composer?.render()}
      <div data-comment-content="root" tabIndex={0}>Selected text</div>
    </div>
  );
}

async function openNote() {
  const { container } = renderWithI18n(<Fixture />);
  const source = container.querySelector<HTMLElement>("[data-comment-content]")!;
  fireEvent.pointerDown(source, { pointerType: "mouse", button: 0 });
  const range = document.createRange();
  range.selectNodeContents(source);
  act(() => {
    window.getSelection()!.removeAllRanges();
    window.getSelection()!.addRange(range);
  });
  fireEvent.pointerUp(source);
  fireEvent.mouseUp(source, { button: 0 });
  fireEvent.click(await screen.findByRole("button", { name: "Add to reply" }));
  await waitFor(() => expect(document.querySelector(".tiptap")).not.toBeNull());
  return document.querySelector<HTMLElement & { editor: Editor }>(".tiptap")!;
}

async function typeWithPicker(note: HTMLElement & { editor: Editor }, char: string) {
  await act(async () => {
    note.editor.commands.focus("end");
    note.editor.view.dispatch(
      armSuggestionTrigger(note.editor.state.tr.insertText(`note ${char}`, 1), 6),
    );
  });
  await waitFor(() => expect(document.querySelector('[data-mc="editor-menu"]')).not.toBeNull());
  await waitFor(() => expect(note).toHaveFocus());
}

const savedNotes = () => useCommentDraftStore.getState().getAnnotations(KEY).map((a) => a.note);

beforeEach(() => {
  const values = new Map<string, string>();
  const api = new ApiClient("");
  // Nothing here reads the network; keep background queries pending.
  vi.stubGlobal("fetch", vi.fn(() => new Promise(() => {})));
  setApiInstance(api);
  registerAuthStore(createAuthStore({
    api,
    storage: {
      getItem: (key) => values.get(key) ?? null,
      setItem: (key, value) => { values.set(key, value); },
      removeItem: (key) => { values.delete(key); },
    },
    cookieAuth: true,
  }));
  setCurrentWorkspace("annotation-picker", WS);
  useCommentDraftStore.setState({ drafts: {} });
  Element.prototype.scrollIntoView = vi.fn();
  Object.defineProperty(document.documentElement, "clientWidth", { configurable: true, value: 1024 });
  Object.defineProperty(document.documentElement, "clientHeight", { configurable: true, value: 768 });
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(new DOMRect(10, 10, 600, 400));
  Range.prototype.getBoundingClientRect = vi.fn(() => new DOMRect(10, 10, 120, 20));
  Range.prototype.getClientRects = vi.fn(() => [] as unknown as DOMRectList);
});

afterEach(() => {
  setCurrentWorkspace(null, null);
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("annotation note with a suggestion picker open", () => {
  it.each([["$", "slashCommand"], ["#", "mention"]])(
    "%s: Enter inserts the highlighted item, and only the next Enter saves",
    async (char, nodeType) => {
      const note = await openNote();
      await typeWithPicker(note, char);

      await act(async () => { fireEvent.keyDown(note, { key: "Enter" }); });
      expect(savedNotes()).toEqual([]);
      expect(note).toBeInTheDocument();
      expect(note.editor.getJSON().content?.[0]?.content?.map((node) => node.type)).toContain(nodeType);

      await act(async () => { fireEvent.keyDown(note, { key: "Enter" }); });
      expect(savedNotes()).toHaveLength(1);
    },
  );

  it.each(["$", "#"])(
    "%s: the first Escape closes only the picker, then Enter saves the text as typed",
    async (char) => {
      const note = await openNote();
      await typeWithPicker(note, char);

      await act(async () => { fireEvent.keyDown(note, { key: "Escape" }); });
      expect(document.querySelector('[data-mc="editor-menu"]')).toBeNull();
      expect(note).toBeInTheDocument();
      expect(note).toHaveFocus();
      expect(note.editor.getText()).toBe(`note ${char}`);

      await act(async () => { fireEvent.keyDown(note, { key: "Enter" }); });
      expect(savedNotes()).toEqual([`note ${char}`]);
    },
  );
});
