import { fireEvent, renderHook } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { useFollowPostedMessage } from "./use-follow-posted-message";

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

it("follows delayed growth after a send and releases the queued scroll on reader input or navigation", () => {
  vi.useFakeTimers();
  const container = document.createElement("div");
  const content = { current: document.createElement("div") };
  const pin = vi.fn();
  const observe = vi.fn();
  const disconnect = vi.fn();
  let resize: () => void = () => {};
  vi.stubGlobal("ResizeObserver", class {
    observe = observe;
    disconnect = disconnect;
    constructor(callback: () => void) { resize = callback; }
  });

  const { result, rerender } = renderHook(
    (id: string) => useFollowPostedMessage(container, content, pin, id),
    { initialProps: "issue-1" },
  );
  expect(observe).not.toHaveBeenCalled();
  result.current();
  expect(observe).toHaveBeenCalledWith(content.current);
  vi.advanceTimersToNextFrame();
  expect(pin).toHaveBeenCalledTimes(1);
  vi.advanceTimersByTime(5000);
  resize();
  vi.advanceTimersToNextFrame();
  expect(pin).toHaveBeenCalledTimes(2);

  resize();
  fireEvent.wheel(container, { deltaY: -100 });
  vi.advanceTimersToNextFrame();
  expect(disconnect).toHaveBeenCalledTimes(1);
  expect(pin).toHaveBeenCalledTimes(2);

  result.current();
  rerender("issue-2");
  vi.advanceTimersToNextFrame();
  expect(disconnect).toHaveBeenCalledTimes(2);
  expect(pin).toHaveBeenCalledTimes(2);
});
