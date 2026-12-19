import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { render, screen } from "@testing-library/react";
import {
  configureShortcutPlatform,
  createShortcutChord,
  useShortcutStore,
} from "@multica/core/shortcuts";
import type { Editor } from "@tiptap/core";
import { TitleEditor } from "./title-editor";

// Every other editor test mocks `@tiptap/react`, which means nothing verifies
// that the submit-shortcut extension actually wins over the title keymap in a
// real ProseMirror instance — the one genuinely new interaction in MUL-4931.
// This file deliberately runs the real editor to pin that ordering down.

vi.mock("../i18n", () => ({
  useT: () => ({ t: () => "" }),
}));

function pressEnter(options: KeyboardEventInit = {}) {
  const target = document.querySelector(".title-editor") as HTMLElement;
  target.dispatchEvent(
    new KeyboardEvent("keydown", {
      key: "Enter",
      bubbles: true,
      cancelable: true,
      ...options,
    }),
  );
}

describe("TitleEditor send chord (real editor)", () => {
  beforeEach(() => {
    configureShortcutPlatform("macos");
    useShortcutStore.setState({ overrides: {} });
  });

  afterEach(() => {
    useShortcutStore.setState({ overrides: {} });
  });

  it("fires onSubmitShortcut on the default Cmd+Enter chord", async () => {
    const onSubmitShortcut = vi.fn();
    render(<TitleEditor defaultValue="A title" onSubmitShortcut={onSubmitShortcut} />);
    await screen.findByText("A title");

    pressEnter({ metaKey: true });

    expect(onSubmitShortcut).toHaveBeenCalledTimes(1);
  });

  it("leaves plain Enter to the keymap, so it never creates", async () => {
    const onSubmitShortcut = vi.fn();
    render(<TitleEditor defaultValue="A title" onSubmitShortcut={onSubmitShortcut} />);
    await screen.findByText("A title");

    pressEnter();

    expect(onSubmitShortcut).not.toHaveBeenCalled();
  });

  it("still refuses plain Enter when the user binds send to Enter", async () => {
    useShortcutStore.setState({ overrides: { send: createShortcutChord("Enter") } });
    const onSubmitShortcut = vi.fn();
    render(<TitleEditor defaultValue="A title" onSubmitShortcut={onSubmitShortcut} />);
    await screen.findByText("A title");

    pressEnter();

    // The single-line keymap owns Enter; inheriting a chat-shaped binding here
    // would create from a half-typed title.
    expect(onSubmitShortcut).not.toHaveBeenCalled();
  });

  it("does not fire the chord for hosts that only pass onSubmit", async () => {
    const onSubmit = vi.fn();
    render(<TitleEditor defaultValue="A title" onSubmit={onSubmit} />);
    await screen.findByText("A title");

    // create-project / autopilot-dialog rely on plain Enter submitting and must
    // not gain a second trigger from this change.
    pressEnter({ metaKey: true });
    expect(onSubmit).not.toHaveBeenCalled();

    pressEnter();
    expect(onSubmit).toHaveBeenCalledTimes(1);
  });
});

// #12001: the title editor registered no history, so Mod-z was swallowed by
// ProseMirror with nothing to undo. These run the real editor so the keymap,
// the history plugin, and the external-sync path are all exercised together.
describe("TitleEditor undo / redo (real editor)", () => {
  type DomWithEditor = HTMLElement & { editor: Editor };

  function getEditor(): Editor {
    return (document.querySelector(".title-editor") as DomWithEditor).editor;
  }

  // ProseMirror resolves `Mod` from navigator.platform — Meta on macOS, Ctrl
  // elsewhere (including jsdom) — so press whichever one it is listening for.
  const MOD: KeyboardEventInit = /Mac|iP(hone|[oa]d)/.test(navigator.platform)
    ? { metaKey: true }
    : { ctrlKey: true };

  function pressKey(key: string, options: KeyboardEventInit = {}) {
    const target = document.querySelector(".title-editor") as HTMLElement;
    target.dispatchEvent(
      new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true, ...options }),
    );
  }

  it("undoes a title edit on Mod-z and redoes it on Shift-Mod-z and Mod-y", async () => {
    render(<TitleEditor defaultValue="A title" />);
    await screen.findByText("A title");
    const editor = getEditor();

    editor.commands.insertContentAt(editor.state.doc.content.size - 1, " typo");
    expect(editor.getText()).toBe("A title typo");

    pressKey("z", MOD);
    expect(editor.getText()).toBe("A title");

    pressKey("z", { ...MOD, shiftKey: true });
    expect(editor.getText()).toBe("A title typo");

    pressKey("z", MOD);
    expect(editor.getText()).toBe("A title");

    pressKey("y", MOD);
    expect(editor.getText()).toBe("A title typo");
  });

  it("does not undo past the initial title", async () => {
    render(<TitleEditor defaultValue="A title" />);
    await screen.findByText("A title");

    pressKey("z", MOD);

    expect(getEditor().getText()).toBe("A title");
  });

  it("keeps an external title update out of the undo history", async () => {
    const { rerender } = render(<TitleEditor defaultValue="Old title" />);
    await screen.findByText("Old title");

    rerender(<TitleEditor defaultValue="Title from server" />);
    await screen.findByText("Title from server");

    // Undo must not roll the synced value back — the next blur would save the
    // stale title over the remote change.
    pressKey("z", MOD);

    expect(getEditor().getText()).toBe("Title from server");
  });
  it("adopts a remote title held back during an edit once the edit is undone", async () => {
    const onBlur = vi.fn();
    const { rerender } = render(<TitleEditor defaultValue="Old title" onBlur={onBlur} />);
    await screen.findByText("Old title");
    const editor = getEditor();

    editor.view.dom.dispatchEvent(new FocusEvent("focus"));
    expect(editor.isFocused).toBe(true);
    editor.commands.insertContentAt(editor.state.doc.content.size - 1, " draft");
    expect(editor.getText()).toBe("Old title draft");

    // A teammate renames it meanwhile; the editor keeps the user's draft.
    rerender(<TitleEditor defaultValue="Title from server" onBlur={onBlur} />);
    expect(editor.getText()).toBe("Old title draft");

    // Undoing the draft leaves nothing of the user's own — show the remote
    // title, so blur hands the host the current value and nothing is saved.
    pressKey("z", MOD);
    expect(editor.getText()).toBe("Title from server");

    // The draft cannot be redone on top of the adopted title either.
    pressKey("z", { ...MOD, shiftKey: true });
    expect(editor.getText()).toBe("Title from server");

    editor.view.dom.dispatchEvent(new FocusEvent("blur"));
    expect(onBlur).toHaveBeenLastCalledWith("Title from server");
  });
  it("counts a draft that matches the held-back remote title as synced", async () => {
    const onBlur = vi.fn();
    const { rerender } = render(<TitleEditor defaultValue="A" onBlur={onBlur} />);
    await screen.findByText("A");
    const editor = getEditor();

    editor.view.dom.dispatchEvent(new FocusEvent("focus"));
    editor.commands.insertContentAt(editor.state.doc.content.size - 1, "B");
    rerender(<TitleEditor defaultValue="C" onBlur={onBlur} />);
    expect(editor.getText()).toBe("AB");

    // The user's draft happens to land on the remote title...
    editor.commands.setContent("C");
    expect(editor.getText()).toBe("C");

    // ...so a second remote rename is not an edit to protect: show it, and
    // blur hands the host D instead of writing C back over it.
    rerender(<TitleEditor defaultValue="D" onBlur={onBlur} />);
    expect(editor.getText()).toBe("D");

    editor.view.dom.dispatchEvent(new FocusEvent("blur"));
    expect(onBlur).toHaveBeenLastCalledWith("D");
  });
});
