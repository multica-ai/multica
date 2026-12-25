import { useRef, useState } from "react";
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { flushSync } from "react-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useSaveOnLeave } from "./use-save-on-leave";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

/** Saves on blur, the way the fields that use the hook do. */
function Field({ onSave }: { onSave: (value: string) => void }) {
  const ref = useRef<HTMLInputElement>(null);
  const [value, setValue] = useState("1");
  useSaveOnLeave(() => ref.current?.blur());
  return (
    <input
      ref={ref}
      aria-label="Field"
      value={value}
      onChange={(event) => setValue(event.target.value)}
      onBlur={() => onSave(value)}
    />
  );
}

function type(value: string) {
  const field = screen.getByRole("textbox", { name: "Field" });
  act(() => field.focus());
  fireEvent.change(field, { target: { value } });
  return field;
}

const leave = (event: Event) => act(() => { window.dispatchEvent(event); });

describe("useSaveOnLeave", () => {
  it.each(["beforeunload", "pagehide", "popstate"])("saves the field being edited on %s", (type_) => {
    const onSave = vi.fn();
    render(<Field onSave={onSave} />);
    type("2");
    leave(new Event(type_));
    expect(onSave).toHaveBeenCalledExactlyOnceWith("2");
  });

  it("saves before a router that was already listening takes the field away", () => {
    const onSave = vi.fn();
    let goBack = () => {};
    // The Next.js router listens on the window too, and may do so first.
    const router = () => flushSync(() => goBack());
    window.addEventListener("popstate", router);
    function Page() {
      const [left, setLeft] = useState(false);
      goBack = () => setLeft(true);
      return left ? null : <Field onSave={onSave} />;
    }
    render(<Page />);
    type("2");
    leave(new PopStateEvent("popstate"));
    window.removeEventListener("popstate", router);

    expect(screen.queryByRole("textbox")).toBeNull();
    expect(onSave).toHaveBeenCalledExactlyOnceWith("2");
  });

  describe("where the browser announces a navigation before it happens", () => {
    /** Going back, as `window.navigation` reports it ahead of `popstate`. */
    function announceBack(sameDocument: boolean) {
      const event = Object.assign(new Event("navigate"), {
        navigationType: "traverse",
        destination: { sameDocument },
      });
      act(() => { window.navigation.dispatchEvent(event); });
    }

    // Chromium calls the window's `popstate` listeners in the order they were
    // added, captured or not, and React takes the field away between two of
    // them. jsdom does not, so here the field is gone before `popstate`.
    it("saves before the field can be taken away", () => {
      vi.stubGlobal("navigation", new EventTarget());
      const onSave = vi.fn();
      const page = render(<Field onSave={onSave} />);
      type("2");
      announceBack(true);
      page.unmount();
      leave(new PopStateEvent("popstate"));
      expect(onSave).toHaveBeenCalledExactlyOnceWith("2");
    });

    it("waits for pagehide when the whole page is left", () => {
      vi.stubGlobal("navigation", new EventTarget());
      const onSave = vi.fn();
      render(<Field onSave={onSave} />);
      type("2");
      announceBack(false);
      expect(onSave).not.toHaveBeenCalled();
      leave(new Event("pagehide"));
      expect(onSave).toHaveBeenCalledExactlyOnceWith("2");
    });
  });

  it("does not save text an input method has not confirmed", () => {
    const onSave = vi.fn();
    render(<Field onSave={onSave} />);
    const field = type("2");
    fireEvent.compositionStart(field);
    fireEvent.change(field, { target: { value: "2ni" } });
    leave(new Event("pagehide"));
    expect(onSave).not.toHaveBeenCalled();

    fireEvent.change(field, { target: { value: "2你" } });
    fireEvent.compositionEnd(field);
    leave(new Event("pagehide"));
    expect(onSave).toHaveBeenCalledExactlyOnceWith("2你");
  });

  it("is not held up by a field removed in the middle of a composition", () => {
    const onSave = vi.fn();
    const other = render(<input aria-label="Other" />);
    render(<Field onSave={onSave} />);
    const removed = screen.getByRole("textbox", { name: "Other" });
    removed.focus();
    fireEvent.compositionStart(removed);
    other.unmount();

    type("2");
    leave(new Event("pagehide"));
    expect(onSave).toHaveBeenCalledExactlyOnceWith("2");
  });

  it("leaves a field that does not use it alone", () => {
    const onBlur = vi.fn();
    render(
      <>
        <Field onSave={vi.fn()} />
        <input aria-label="New folder" onBlur={onBlur} />
      </>,
    );
    screen.getByRole("textbox", { name: "New folder" }).focus();
    leave(new Event("pagehide"));
    leave(new PopStateEvent("popstate"));
    expect(onBlur).not.toHaveBeenCalled();
  });
});
