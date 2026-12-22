import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import type { PageAnnotation } from "@shared/element-grab/grab-types";
import { AnnotationTray } from "./annotation-tray";

const events = vi.hoisted(() => ({ change: undefined as undefined | ((open: boolean, details: { reason: string; cancel: () => void }) => void) }));
vi.mock("@multica/views/i18n", () => ({ useT: () => ({ t: () => "Label" }) }));
vi.mock("@multica/ui/components/ui/popover", () => ({
  Popover: ({ children, onOpenChange }: { children: ReactNode; onOpenChange: typeof events.change }) => { events.change = onOpenChange; return <>{children}</>; },
  PopoverTrigger: ({ children }: { children: ReactNode }) => <button>{children}</button>,
  PopoverContent: ({ children }: { children: ReactNode }) => <div>{children}</div>,
}));
afterEach(cleanup);

it("shows only the final selector segment without changing the stored selector", () => {
  const selector = "body > div:nth-of-type(2) > button:nth-of-type(4)";
  const annotation = { id: "a", note: "Adjust spacing", payload: { target: { selector, tagName: "button" } } } as PageAnnotation;
  render(<AnnotationTray annotations={[annotation]} />);
  expect(screen.getByText("button:nth-of-type(4)")).toBeTruthy();
  expect(screen.queryByText(selector)).toBeNull();
  expect(annotation.payload.target.selector).toBe(selector);
});

it("pins editing against delayed hover/focus closes but allows outside dismissal", () => {
  const annotation = { id: "a", note: "Adjust spacing", payload: { target: { selector: "button", tagName: "button" } } } as PageAnnotation;
  render(<AnnotationTray annotations={[annotation]} />);
  fireEvent.click(screen.getByText("Adjust spacing"));
  for (const reason of ["trigger-hover", "focus-out"]) {
    const cancel = vi.fn();
    act(() => events.change!(false, { reason, cancel }));
    expect(cancel).toHaveBeenCalledOnce();
    expect(screen.getByRole("textbox")).toBeTruthy();
  }
  const cancel = vi.fn();
  fireEvent.click(screen.getByRole("textbox"));
  act(() => events.change!(false, { reason: "outside-press", cancel }));
  expect(cancel).not.toHaveBeenCalled();
  expect(screen.queryByRole("textbox")).toBeNull();
});
