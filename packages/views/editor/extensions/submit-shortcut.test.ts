import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { Editor, Extension, type AnyExtension, type Content } from "@tiptap/core";
import { Plugin } from "@tiptap/pm/state";
import StarterKit from "@tiptap/starter-kit";
import { Markdown } from "@tiptap/markdown";
import {
  createShortcutChord,
  configureShortcutPlatform,
  useShortcutStore,
} from "@multica/core/shortcuts";
import { PatchedListItem } from "./list-item";
import {
  alternateSubmitShortcut,
  createSubmitShortcutExtension,
  shouldHandleAlternateSubmitShortcut,
  shouldHandleSubmitShortcut,
  shouldReplayNativeEnter,
} from "./submit-shortcut";

function event(
  key: string,
  modifiers: Partial<Pick<KeyboardEvent, "metaKey" | "ctrlKey" | "altKey" | "shiftKey" | "repeat">> = {},
): KeyboardEvent {
  return new KeyboardEvent("keydown", {
    key,
    bubbles: true,
    cancelable: true,
    ...modifiers,
  });
}

function press(editor: Editor, keyboardEvent: KeyboardEvent): boolean {
  let handled = false;
  editor.view.someProp("handleKeyDown", (handler) => {
    if (!handler(editor.view, keyboardEvent)) return false;
    handled = true;
    return true;
  });
  return handled;
}

function makeEditor(
  content: Content,
  onSubmit: () => void,
  extraExtensions: AnyExtension[] = [],
) {
  return new Editor({
    element: document.createElement("div"),
    content,
    extensions: [
      StarterKit.configure({ listItem: false }),
      PatchedListItem,
      Markdown,
      createSubmitShortcutExtension(() => {
        onSubmit();
        return true;
      }),
      ...extraExtensions,
    ],
  });
}

const editors: Editor[] = [];

beforeEach(() => {
  configureShortcutPlatform("windows");
});

afterEach(() => {
  editors.splice(0).forEach((editor) => editor.destroy());
  useShortcutStore.getState().resetAll();
  configureShortcutPlatform(null);
});

describe("submit shortcut matching", () => {
  it("handles the configured shortcut exactly", () => {
    const shortcut = createShortcutChord("Enter", { primary: true });
    expect(
      shouldHandleSubmitShortcut(event("Enter", { ctrlKey: true }), {
        configuredShortcut: shortcut,
        composing: false,
      }),
    ).toBe(true);
    expect(
      shouldHandleSubmitShortcut(
        event("Enter", { ctrlKey: true, shiftKey: true }),
        { configuredShortcut: shortcut, composing: false },
      ),
    ).toBe(false);
  });

  it("does not submit while an IME composition is active", () => {
    expect(
      shouldHandleSubmitShortcut(event("Enter"), {
        configuredShortcut: createShortcutChord("Enter"),
        composing: true,
      }),
    ).toBe(false);
  });

  it("does not submit on Safari's IME commit event or a repeated keydown", () => {
    const safariImeCommit = event("Enter", { metaKey: true });
    Object.defineProperty(safariImeCommit, "keyCode", { value: 229 });
    expect(
      shouldHandleSubmitShortcut(safariImeCommit, {
        configuredShortcut: createShortcutChord("Enter", { primary: true }),
        composing: false,
      }),
    ).toBe(false);

    expect(
      shouldHandleSubmitShortcut(
        event("Enter", { ctrlKey: true, repeat: true }),
        {
          configuredShortcut: createShortcutChord("Enter", { primary: true }),
          composing: false,
        },
      ),
    ).toBe(false);
  });

  it("computes and matches the Alt/Option alternate submit chord for both Enter and Mod+Enter", () => {
    const modEnter = createShortcutChord("Enter", { primary: true });
    expect(alternateSubmitShortcut(modEnter)).toEqual(
      createShortcutChord("Enter", { primary: true, alt: true }),
    );
    expect(
      shouldHandleAlternateSubmitShortcut(event("Enter", { ctrlKey: true, altKey: true }), {
        configuredShortcut: modEnter,
        composing: false,
      }),
    ).toBe(true);
    expect(
      shouldHandleAlternateSubmitShortcut(event("Enter", { ctrlKey: true }), {
        configuredShortcut: modEnter,
        composing: false,
      }),
    ).toBe(false);

    const plainEnter = createShortcutChord("Enter");
    expect(
      shouldHandleAlternateSubmitShortcut(event("Enter", { altKey: true }), {
        configuredShortcut: plainEnter,
        composing: false,
      }),
    ).toBe(true);
    expect(
      shouldHandleAlternateSubmitShortcut(event("Enter", { altKey: true, repeat: true }), {
        configuredShortcut: plainEnter,
        composing: false,
      }),
    ).toBe(false);
    expect(
      shouldHandleAlternateSubmitShortcut(event("Enter", { altKey: true }), {
        configuredShortcut: plainEnter,
        composing: true,
      }),
    ).toBe(false);
    expect(alternateSubmitShortcut(null)).toBeNull();
  });

  it("invokes onAlternateSubmit on Alt+send without firing primary onSubmit", () => {
    useShortcutStore.getState().setShortcut("send", createShortcutChord("Enter", { primary: true }));
    let primaryCount = 0;
    let alternateCount = 0;
    const editor = new Editor({
      element: document.createElement("div"),
      content: "hello",
      extensions: [
        StarterKit.configure({ listItem: false }),
        PatchedListItem,
        Markdown,
        createSubmitShortcutExtension(
          () => {
            primaryCount += 1;
            return true;
          },
          undefined,
          () => {
            alternateCount += 1;
            return true;
          },
        ),
      ],
    });
    editors.push(editor);

    expect(press(editor, event("Enter", { ctrlKey: true, altKey: true }))).toBe(true);
    expect(alternateCount).toBe(1);
    expect(primaryCount).toBe(0);

    expect(press(editor, event("Enter", { ctrlKey: true }))).toBe(true);
    expect(primaryCount).toBe(1);
    expect(alternateCount).toBe(1);
  });

  it("only remaps Shift+Enter when plain Enter is Send", () => {
    expect(
      shouldReplayNativeEnter(
        event("Enter", { shiftKey: true }),
        createShortcutChord("Enter"),
        false,
      ),
    ).toBe(true);
    expect(
      shouldReplayNativeEnter(
        event("Enter", { shiftKey: true }),
        createShortcutChord("Enter", { primary: true }),
        false,
      ),
    ).toBe(false);
  });
});

describe("Send = Enter editor behavior", () => {
  it("lets an open high-priority suggestion picker consume Enter first", () => {
    useShortcutStore.getState().setShortcut("send", createShortcutChord("Enter"));
    let submitCount = 0;
    let acceptCount = 0;
    const picker = Extension.create({
      name: "testSuggestionPicker",
      priority: 101,
      addProseMirrorPlugins() {
        return [new Plugin({
          props: {
            handleKeyDown: (_view, keyboardEvent) => {
              if (keyboardEvent.key !== "Enter") return false;
              acceptCount += 1;
              return true;
            },
          },
        })];
      },
    });
    const editor = makeEditor(
      "@al",
      () => { submitCount += 1; },
      [picker],
    );
    editors.push(editor);
    editor.commands.focus("end");

    expect(press(editor, event("Enter"))).toBe(true);
    expect(acceptCount).toBe(1);
    expect(submitCount).toBe(0);
  });

  it("submits on Enter and turns Shift+Enter into the old paragraph Enter", () => {
    useShortcutStore.getState().setShortcut("send", createShortcutChord("Enter"));
    let submitCount = 0;
    const editor = makeEditor("hello", () => { submitCount += 1; });
    editors.push(editor);
    editor.commands.focus("end");

    expect(press(editor, event("Enter"))).toBe(true);
    expect(submitCount).toBe(1);
    expect(editor.state.doc.childCount).toBe(1);

    expect(press(editor, event("Enter", { shiftKey: true }))).toBe(true);
    expect(submitCount).toBe(1);
    expect(editor.state.doc.childCount).toBe(2);
    let hasHardBreak = false;
    editor.state.doc.descendants((node) => {
      if (node.type.name === "hardBreak") hasHardBreak = true;
    });
    expect(hasHardBreak).toBe(false);
  });

  it("continues list items with Shift+Enter", () => {
    useShortcutStore.getState().setShortcut("send", createShortcutChord("Enter"));
    let submitCount = 0;
    const editor = makeEditor(
      {
        type: "doc",
        content: [{
          type: "bulletList",
          content: [{
            type: "listItem",
            content: [{ type: "paragraph", content: [{ type: "text", text: "one" }] }],
          }],
        }],
      },
      () => { submitCount += 1; },
    );
    editors.push(editor);
    editor.commands.focus("end");

    expect(press(editor, event("Enter", { shiftKey: true }))).toBe(true);
    expect(submitCount).toBe(0);
    expect(editor.state.doc.firstChild?.childCount).toBe(2);
  });

  it("inserts the original code-block newline with Shift+Enter", () => {
    useShortcutStore.getState().setShortcut("send", createShortcutChord("Enter"));
    let submitCount = 0;
    const editor = makeEditor(
      {
        type: "doc",
        content: [{
          type: "codeBlock",
          attrs: { language: null },
          content: [{ type: "text", text: "line" }],
        }],
      },
      () => { submitCount += 1; },
    );
    editors.push(editor);
    editor.commands.focus("end");

    expect(press(editor, event("Enter"))).toBe(true);
    expect(submitCount).toBe(1);
    expect(press(editor, event("Enter", { shiftKey: true }))).toBe(true);
    expect(editor.state.doc.firstChild?.textContent).toBe("line\n");
  });
});

describe("annotation Enter actions", () => {
  it.each(["windows", "macos"] as const)("keeps save and send fixed on %s despite an Enter send preference", (platform) => {
    configureShortcutPlatform(platform);
    useShortcutStore.getState().setShortcut("send", createShortcutChord("Enter"));
    let saved = 0;
    let sent = 0;
    const editor = new Editor({
      element: document.createElement("div"),
      content: "<p>A note</p>",
      extensions: [StarterKit, createSubmitShortcutExtension(() => { sent++; return true; }, () => () => { saved++; })],
    });
    editors.push(editor);
    expect(press(editor, event("Enter"))).toBe(true);
    expect(saved).toBe(1);
    expect(sent).toBe(0);
    press(editor, event("Enter", { shiftKey: true }));
    expect(saved).toBe(1);
    expect(sent).toBe(0);
    expect(press(editor, event("Enter", platform === "macos" ? { metaKey: true } : { ctrlKey: true }))).toBe(true);
    expect(sent).toBe(1);
    press(editor, event("Enter", { repeat: true }));
    const composing = new KeyboardEvent("keydown", { key: "Enter", isComposing: true });
    press(editor, composing);
    expect(saved).toBe(1);
    expect(sent).toBe(1);
  });
});
