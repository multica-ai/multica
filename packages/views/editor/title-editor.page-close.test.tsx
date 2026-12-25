import { act, fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { TitleEditor } from "./title-editor";

vi.mock("../i18n", () => ({
  useT: () => ({ t: () => "" }),
}));

// Runs the real editor: what matters is that leaving the page takes the same
// blur path a click elsewhere does.
describe("TitleEditor when the page closes", () => {
  it("hands the title over once if it is still being edited", async () => {
    const onBlur = vi.fn();
    render(<TitleEditor defaultValue="A title" onBlur={onBlur} />);
    await screen.findByText("A title");
    const field = document.querySelector(".title-editor") as HTMLElement;
    act(() => field.focus());
    expect(onBlur).not.toHaveBeenCalled();

    // A reload fires no blur of its own.
    act(() => {
      window.dispatchEvent(new Event("pagehide"));
    });
    expect(onBlur).toHaveBeenCalledTimes(1);
    expect(onBlur).toHaveBeenCalledWith("A title", "A title");

    // Closing a window does blur the page; that must not save a second time.
    act(() => field.blur());
    expect(onBlur).toHaveBeenCalledTimes(1);
  });

  it("hands the title over before the browser's back button takes it off the page", async () => {
    const onBlur = vi.fn();
    render(<TitleEditor defaultValue="A title" onBlur={onBlur} />);
    await screen.findByText("A title");
    act(() => (document.querySelector(".title-editor") as HTMLElement).focus());

    act(() => {
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    expect(onBlur).toHaveBeenCalledExactlyOnceWith("A title", "A title");
  });

  it("does not hand over text an input method has not confirmed", async () => {
    const onBlur = vi.fn();
    render(<TitleEditor defaultValue="A title" onBlur={onBlur} />);
    await screen.findByText("A title");
    const field = document.querySelector(".title-editor") as HTMLElement;
    act(() => field.focus());
    fireEvent.compositionStart(field);

    act(() => {
      window.dispatchEvent(new Event("pagehide"));
    });
    expect(onBlur).not.toHaveBeenCalled();
  });

  it("stays quiet if the title is not being edited", async () => {
    const onBlur = vi.fn();
    render(<TitleEditor defaultValue="A title" onBlur={onBlur} />);
    await screen.findByText("A title");

    window.dispatchEvent(new Event("pagehide"));

    expect(onBlur).not.toHaveBeenCalled();
  });
});
