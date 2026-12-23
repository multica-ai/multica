import { describe, expect, it, vi } from "vitest";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { Editor } from "@tiptap/core";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderWithI18n } from "../test/i18n";
import { NavigationProvider } from "../navigation/context";
import type { NavigationAdapter } from "../navigation/types";
import { ContentEditor } from "./content-editor";

function adapter(): NavigationAdapter {
  return {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (path) => `https://app.example${path}`,
  };
}

async function typeIntoEditor(editor: Editor, text: string) {
  await act(async () => {
    editor.commands.focus("end");
    for (const ch of text) {
      const { from, to } = editor.state.selection;
      const handled = editor.view.someProp("handleTextInput", (fn) =>
        fn(editor.view, from, to, ch, () => editor.state.tr.insertText(ch, from, to)),
      );
      if (!handled) editor.view.dispatch(editor.state.tr.insertText(ch, from, to));
    }
  });
}

// MUL-9751: Tiptap calls `setOptions` after any render whose options differ
// from the editor's, and that re-runs every plugin view — for a live doc, a
// diff of the whole document against the shared one. A host re-render that
// changes nothing must not reach it.
describe("ContentEditor options", () => {
  it("leaves the editor alone when the host re-renders with the same props", async () => {
    const queryClient = new QueryClient();
    const setOptions = vi.spyOn(Editor.prototype, "setOptions");
    const onReady = vi.fn();
    const ui = (className: string) => (
      <NavigationProvider value={adapter()}>
        <QueryClientProvider client={queryClient}>
          <ContentEditor
            defaultValue="Hello"
            className={className}
            showBubbleMenu={false}
            // A fresh callback each render, as hosts pass them.
            onReady={() => onReady()}
          />
        </QueryClientProvider>
      </NavigationProvider>
    );
    const { rerender } = renderWithI18n(ui("a"));
    await waitFor(() => expect(onReady).toHaveBeenCalled());
    setOptions.mockClear();

    rerender(ui("a"));
    rerender(ui("a"));
    expect(setOptions).not.toHaveBeenCalled();

    // A prop the editor does read still reaches it.
    rerender(ui("b"));
    expect(setOptions).toHaveBeenCalledTimes(1);
    setOptions.mockRestore();
  });

  // MUL-11756: Chat and Project Chat leave `/` disabled so typing `/` stays
  // plain text (never opening the document block menu) while `$` skills keep
  // working end-to-end.
  it("keeps `/` plain text while `$` skills work when slash commands are disabled", async () => {
    const queryClient = new QueryClient();
    const result = renderWithI18n(
      <NavigationProvider value={adapter()}>
        <QueryClientProvider client={queryClient}>
          <ContentEditor
            defaultValue=""
            showBubbleMenu={false}
            disableSkills={false}
            skillPickerMode="execute"
            slashSkills={[{ id: "skill-1", name: "review-patch", description: "Review patch" }]}
          />
        </QueryClientProvider>
      </NavigationProvider>,
    );

    const dom = await waitFor(() => {
      const el = result.container.querySelector<HTMLElement & { editor: Editor }>(".ProseMirror");
      expect(el?.editor).toBeDefined();
      return el!;
    });

    await typeIntoEditor(dom.editor, "/clear ");
    expect(document.querySelector("[data-kind='block']")).not.toBeInTheDocument();
    expect(document.querySelector("[data-kind='slash']")).not.toBeInTheDocument();
    expect(dom.editor.getText()).toBe("/clear ");

    await typeIntoEditor(dom.editor, "$rev");
    await waitFor(() => expect(screen.getByRole("button", { name: /\$review-patch/ })).toBeVisible());
    fireEvent.click(screen.getByRole("button", { name: /\$review-patch/ }));
    expect(dom.editor.getMarkdown()).toBe("/clear [/review-patch](slash://skill/skill-1) ");
  });

  // Fail closed when `enableSlashCommands` is passed without a valid mode
  // (the legacy `"skill"` `/` default was removed).
  it("opens no `/` menu when enableSlashCommands is set without slashCommandMode", async () => {
    const queryClient = new QueryClient();
    const result = renderWithI18n(
      <NavigationProvider value={adapter()}>
        <QueryClientProvider client={queryClient}>
          <ContentEditor
            defaultValue=""
            showBubbleMenu={false}
            enableSlashCommands
            slashSkills={[{ id: "skill-1", name: "review-patch", description: "Review patch" }]}
          />
        </QueryClientProvider>
      </NavigationProvider>,
    );

    const dom = await waitFor(() => {
      const el = result.container.querySelector<HTMLElement & { editor: Editor }>(".ProseMirror");
      expect(el?.editor).toBeDefined();
      return el!;
    });

    await typeIntoEditor(dom.editor, "/");
    expect(document.querySelector("[data-kind='block']")).not.toBeInTheDocument();
    expect(document.querySelector("[data-kind='slash']")).not.toBeInTheDocument();
    expect(dom.editor.getText()).toBe("/");
  });
});
