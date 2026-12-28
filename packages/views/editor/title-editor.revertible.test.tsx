import { act, fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { TitleEditor } from "./title-editor";

vi.mock("../i18n", () => ({
  useT: () => ({ t: () => "" }),
}));

// Runs the real editor, whose blur and Escape paths are what is under test.
async function setup(props: Partial<Parameters<typeof TitleEditor>[0]> = {}) {
  const onBlur = vi.fn();
  const ui = (defaultValue: string) => <TitleEditor revertible placeholder="Title" onBlur={onBlur} {...props} defaultValue={defaultValue} />;
  const { rerender } = render(ui("Saved"));
  await screen.findByText("Saved");
  const field = document.querySelector<HTMLElement & { editor: { commands: { setContent: (text: string) => void } } }>(".title-editor")!;
  act(() => field.focus());
  return {
    field,
    onBlur,
    type: (text: string) => act(() => field.editor.commands.setContent(text)),
    receive: (title: string) => rerender(ui(title)),
  };
}

describe("TitleEditor on a saved title", () => {
  it("cancels the edit on Escape", async () => {
    const { field, type, onBlur } = await setup();
    type("Half typed");
    act(() => { fireEvent.keyDown(field, { key: "Escape" }); });
    act(() => field.blur());
    expect(field).toHaveTextContent("Saved");
    expect(onBlur).toHaveBeenLastCalledWith("Saved", "Saved");
  });

  it("shows the saved title in an emptied field, and puts it back on the way out", async () => {
    const { field, type, onBlur } = await setup();
    type("");
    expect(field.querySelector("p")).toHaveAttribute("data-placeholder", "Saved");
    act(() => field.blur());
    expect(field).toHaveTextContent("Saved");
    expect(onBlur).toHaveBeenLastCalledWith("Saved", "Saved");
  });

  it("names the title the text was typed over, not one that arrived since", async () => {
    const { field, type, receive, onBlur } = await setup();
    type("Mine");
    receive("Theirs");
    expect(field).toHaveTextContent("Mine");
    act(() => field.blur());
    expect(onBlur).toHaveBeenLastCalledWith("Mine", "Saved");
  });

  it("names a title that arrived before any typing, which the text was then typed over", async () => {
    const { field, type, receive, onBlur } = await setup();
    receive("Theirs");
    expect(field).toHaveTextContent("Theirs");
    type("Theirs, edited");
    act(() => field.blur());
    expect(onBlur).toHaveBeenLastCalledWith("Theirs, edited", "Theirs");
  });

  it("goes back to the newest title on Escape", async () => {
    const { field, type, receive } = await setup();
    type("Mine");
    receive("Theirs");
    act(() => { fireEvent.keyDown(field, { key: "Escape" }); });
    expect(field).toHaveTextContent("Theirs");
  });

  it("only finishes the edit on Escape where there is nothing to go back to", async () => {
    const { field, type, onBlur } = await setup({ revertible: false });
    type("");
    expect(field.querySelector("p")).toHaveAttribute("data-placeholder", "Title");
    type("Kept");
    act(() => { fireEvent.keyDown(field, { key: "Escape" }); });
    act(() => field.blur());
    expect(field).toHaveTextContent("Kept");
    expect(onBlur).toHaveBeenLastCalledWith("Kept", "Saved");
  });
});
