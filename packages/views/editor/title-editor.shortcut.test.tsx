import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { act, fireEvent, render, screen } from "@testing-library/react";
import type { Editor } from "@tiptap/core";
import {
  configureShortcutPlatform,
  createShortcutChord,
  useShortcutStore,
} from "@multica/core/shortcuts";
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

// #12001: with no history registered, ProseMirror swallowed Mod-z and nothing
// was undone.
describe("TitleEditor undo and redo (real editor)", () => {
  // ProseMirror reads `Mod` from navigator.platform, not from our shortcut store.
  const MOD: KeyboardEventInit = /Mac|iP(hone|[oa]d)/.test(navigator.platform)
    ? { metaKey: true }
    : { ctrlKey: true };

  it("undoes an edit, but not the title it started from, and redoes it", async () => {
    render(<TitleEditor defaultValue="A title" />);
    await screen.findByText("A title");
    const field = document.querySelector<HTMLElement & { editor: Editor }>(".title-editor")!;
    const press = (key: string, options: KeyboardEventInit = {}) =>
      act(() => { fireEvent.keyDown(field, { key, ...MOD, ...options }); });
    act(() => { field.editor.commands.insertContentAt(8, " typo"); });
    expect(field).toHaveTextContent("A title typo");

    press("z");
    expect(field).toHaveTextContent(/^A title$/);
    press("z");
    expect(field).toHaveTextContent(/^A title$/);

    press("z", { shiftKey: true });
    expect(field).toHaveTextContent("A title typo");
    press("z");
    press("y");
    expect(field).toHaveTextContent("A title typo");
  });
});
