import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { FieldSaveOnLeave } from "./field-save-on-leave";

afterEach(cleanup);

it.each([
  ["input", "closes or reloads", "pagehide"],
  ["textarea", "closes or reloads", "pagehide"],
  ["input", "goes back inside the app", "popstate"],
  ["textarea", "goes back inside the app", "popstate"],
] as const)("lets a focused %s save when the page %s", (Tag, _, event) => {
  const onSave = vi.fn();
  render(
    <>
      <FieldSaveOnLeave />
      <Tag aria-label="Field" defaultValue="1" onBlur={(e) => onSave(e.currentTarget.value)} />
    </>,
  );
  const field = screen.getByRole("textbox", { name: "Field" });
  field.focus();
  fireEvent.change(field, { target: { value: "2" } });

  window.dispatchEvent(new Event(event));
  expect(onSave).toHaveBeenCalledExactlyOnceWith("2");
});

it("leaves other focused elements alone", () => {
  const onBlur = vi.fn();
  render(
    <>
      <FieldSaveOnLeave />
      <button type="button" onBlur={onBlur}>Open</button>
    </>,
  );
  screen.getByRole("button", { name: "Open" }).focus();

  window.dispatchEvent(new Event("pagehide"));
  expect(onBlur).not.toHaveBeenCalled();
});
