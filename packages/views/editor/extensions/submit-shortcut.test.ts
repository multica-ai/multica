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
  createSubmitShortcutExtension,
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

  it("supports submitOnEnter for plain Enter while guarding IME composition", () => {
    const modEnter = createShortcutChord("Enter", { primary: true });

    expect(
      shouldHandleSubmitShortcut(event("Enter"), {
        configuredShortcut: modEnter,
        composing: false,
        submitOnEnter: true,
      }),
    ).toBe(true);

    expect(
      shouldHandleSubmitShortcut(event("Enter"), {
        configuredShortcut: null,
        composing: false,
        submitOnEnter: true,
      }),
    ).toBe(true);

    expect(
      shouldHandleSubmitShortcut(event("Enter", { ctrlKey: true }), {
        configuredShortcut: modEnter,
        composing: false,
        submitOnEnter: true,
      }),
    ).toBe(true);

    expect(
      shouldHandleSubmitShortcut(event("Enter", { shiftKey: true }), {
        configuredShortcut: modEnter,
        composing: false,
        submitOnEnter: true,
      }),
    ).toBe(false);

    // Chinese IME candidate confirmation must never trigger send:
    // 1) standard isComposing, 2) Safari keyCode 229, 3) ProseMirror view.composing
    expect(
      shouldHandleSubmitShortcut(
        new KeyboardEvent("keydown", { key: "Enter", isComposing: true }),
        {
          configuredShortcut: modEnter,
          composing: false,
          submitOnEnter: true,
        },
      ),
    ).toBe(false);

    const safariImeEnter = event("Enter");
    Object.defineProperty(safariImeEnter, "keyCode", { value: 229 });
    expect(
      shouldHandleSubmitShortcut(safariImeEnter, {
        configuredShortcut: modEnter,
        composing: false,
        submitOnEnter: true,
      }),
    ).toBe(false);

    expect(
      shouldHandleSubmitShortcut(event("Enter"), {
        configuredShortcut: modEnter,
        composing: true,
        submitOnEnter: true,
      }),
    ).toBe(false);

    expect(
      shouldHandleSubmitShortcut(event("Enter", { repeat: true }), {
        configuredShortcut: modEnter,
        composing: false,
        submitOnEnter: true,
      }),
    ).toBe(false);
  });

  it("only remaps Shift+Enter when plain Enter is Send or submitOnEnter is enabled", () => {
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
    expect(
      shouldReplayNativeEnter(
        event("Enter", { shiftKey: true }),
        createShortcutChord("Enter", { primary: true }),
        false,
        true,
      ),
    ).toBe(true);
    expect(
      shouldReplayNativeEnter(
        new KeyboardEvent("keydown", { key: "Enter", shiftKey: true, isComposing: true }),
        createShortcutChord("Enter", { primary: true }),
        false,
        true,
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

describe("submitOnEnter composer behavior", () => {
  function makeSendBoxEditor(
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
        createSubmitShortcutExtension(
          () => {
            onSubmit();
            return true;
          },
          {
            getSubmitOnEnter: () => true,
            hasSubmit: () => true,
          },
        ),
        ...extraExtensions,
      ],
    });
  }

  it("submits on Enter and inserts paragraphs on Shift+Enter with the default Mod+Enter send shortcut", () => {
    let submitCount = 0;
    const editor = makeSendBoxEditor("hello", () => { submitCount += 1; });
    editors.push(editor);
    editor.commands.focus("end");

    expect(press(editor, event("Enter"))).toBe(true);
    expect(submitCount).toBe(1);
    expect(editor.state.doc.childCount).toBe(1);

    expect(press(editor, event("Enter", { shiftKey: true }))).toBe(true);
    expect(submitCount).toBe(1);
    expect(editor.state.doc.childCount).toBe(2);

    // Default Mod+Enter remains supported alongside plain Enter.
    expect(press(editor, event("Enter", { ctrlKey: true }))).toBe(true);
    expect(submitCount).toBe(2);
  });

  it("ignores Chinese IME candidate confirmation Enter events", () => {
    let submitCount = 0;
    const editor = makeSendBoxEditor("nihao", () => { submitCount += 1; });
    editors.push(editor);
    editor.commands.focus("end");

    const composingEvent = new KeyboardEvent("keydown", {
      key: "Enter",
      bubbles: true,
      cancelable: true,
      isComposing: true,
    });
    press(editor, composingEvent);
    expect(submitCount).toBe(0);

    const safariImeCommit = event("Enter");
    Object.defineProperty(safariImeCommit, "keyCode", { value: 229 });
    press(editor, safariImeCommit);
    expect(submitCount).toBe(0);
  });

  it("lets an open high-priority suggestion picker consume Enter before submitting", () => {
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
    const editor = makeSendBoxEditor("@al", () => { submitCount += 1; }, [picker]);
    editors.push(editor);
    editor.commands.focus("end");

    expect(press(editor, event("Enter"))).toBe(true);
    expect(acceptCount).toBe(1);
    expect(submitCount).toBe(0);
  });

  it("does not intercept Enter or Shift+Enter in ordinary editors without onSubmit", () => {
    useShortcutStore.getState().setShortcut("send", createShortcutChord("Enter"));
    let submitCount = 0;
    const editor = new Editor({
      element: document.createElement("div"),
      content: "plain editor",
      extensions: [
        StarterKit.configure({ listItem: false }),
        PatchedListItem,
        Markdown,
        createSubmitShortcutExtension(
          () => {
            submitCount += 1;
            return true;
          },
          {
            getSubmitOnEnter: () => false,
            hasSubmit: () => false,
          },
        ),
      ],
    });
    editors.push(editor);
    editor.commands.focus("end");

    press(editor, event("Enter"));
    expect(submitCount).toBe(0);
    expect(editor.state.doc.childCount).toBe(2);

    press(editor, event("Enter", { shiftKey: true }));
    expect(submitCount).toBe(0);
    expect(editor.state.doc.childCount).toBe(2);
    let hasHardBreak = false;
    editor.state.doc.descendants((node) => {
      if (node.type.name === "hardBreak") hasHardBreak = true;
    });
    expect(hasHardBreak).toBe(true);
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
