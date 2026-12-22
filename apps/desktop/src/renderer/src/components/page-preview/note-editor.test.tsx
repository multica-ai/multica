import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { NoteEditor } from "./note-editor";
vi.mock("@multica/views/i18n", () => ({ useT: () => ({ t: () => "Note" }) }));
afterEach(cleanup);
it("saves with Enter, keeps Shift+Enter and composition, and cancels with Escape", () => {
  const save = vi.fn(), cancel = vi.fn();
  render(<NoteEditor initialNote="" onSave={save} onCancel={cancel} />);
  const input = screen.getByRole("textbox");
  fireEvent.change(input, { target: { value: "Fix spacing" } });
  fireEvent.keyDown(input, { key: "Enter", shiftKey: true });
  expect(save).not.toHaveBeenCalled();
  fireEvent.keyDown(input, { key: "Enter", isComposing: true });
  expect(save).not.toHaveBeenCalled();
  fireEvent.keyDown(input, { key: "Enter" });
  expect(save).toHaveBeenCalledWith("Fix spacing");
  fireEvent.keyDown(input, { key: "Escape" });
  expect(cancel).toHaveBeenCalled();
});
