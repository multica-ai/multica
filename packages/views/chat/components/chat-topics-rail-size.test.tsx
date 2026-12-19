import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const panel = {
  collapse: vi.fn(),
  expand: vi.fn(),
  getSize: vi.fn(() => ({ asPercentage: 0, inPixels: 0 })),
  isCollapsed: vi.fn(() => true),
  resize: vi.fn(),
};
let savedLayout: Record<string, number> | undefined;

vi.mock("react-resizable-panels", async (importOriginal) => ({
  ...(await importOriginal<typeof import("react-resizable-panels")>()),
  usePanelRef: () => ({ current: panel }),
  useDefaultLayout: () => ({ defaultLayout: savedLayout, onLayoutChanged: vi.fn() }),
}));
vi.mock("@multica/ui/hooks/use-mobile", () => ({ useIsMobile: () => false }));

import { useChatTopicsRail } from "./chat-topics-rail";

describe("useChatTopicsRail size", () => {
  beforeEach(() => {
    vi.spyOn(window, "requestAnimationFrame").mockImplementation((cb) => {
      cb(0);
      return 0;
    });
    savedLayout = undefined;
    panel.isCollapsed.mockReturnValue(true);
  });
  afterEach(() => {
    vi.restoreAllMocks();
    Object.values(panel).forEach((fn) => fn.mockClear());
  });

  it("opens at the default width the first time, then keeps the restored size", () => {
    const { result } = renderHook(() => useChatTopicsRail({ openOnMount: false }));
    act(() => result.current.setOpen(true));
    expect(panel.expand).toHaveBeenCalledTimes(1);
    expect(panel.resize).toHaveBeenCalledWith(320);

    panel.isCollapsed.mockReturnValue(false);
    act(() => result.current.setOpen(false));
    panel.isCollapsed.mockReturnValue(true);
    act(() => result.current.setOpen(true));
    expect(panel.expand).toHaveBeenCalledTimes(2);
    expect(panel.resize).toHaveBeenCalledTimes(1);
  });

  it("restores a saved width instead of the default", () => {
    savedLayout = { content: 75, sidebar: 25 };
    const { result } = renderHook(() => useChatTopicsRail({ openOnMount: false }));
    act(() => result.current.setOpen(true));
    expect(panel.expand).toHaveBeenCalledTimes(1);
    expect(panel.resize).not.toHaveBeenCalled();
  });
});
