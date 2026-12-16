import { render } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useImmersiveMode } from "./use-immersive-mode";

function Immersive({ enabled = true }: { enabled?: boolean }) {
  useImmersiveMode(enabled);
  return null;
}

describe("useImmersiveMode", () => {
  afterEach(() => {
    delete (window as unknown as { desktopAPI?: unknown }).desktopAPI;
  });

  it("stays immersive until the last nested overlay closes", () => {
    const setImmersiveMode = vi.fn();
    (window as unknown as { desktopAPI?: unknown }).desktopAPI = { setImmersiveMode };

    // The deliverables overview stays open under an attachment viewer.
    const overview = render(<Immersive />);
    const viewer = render(<Immersive />);
    expect(setImmersiveMode.mock.calls).toEqual([[true]]);

    viewer.unmount();
    expect(setImmersiveMode.mock.calls).toEqual([[true]]);

    overview.unmount();
    expect(setImmersiveMode.mock.calls).toEqual([[true], [false]]);
  });

  it("does nothing while disabled", () => {
    const setImmersiveMode = vi.fn();
    (window as unknown as { desktopAPI?: unknown }).desktopAPI = { setImmersiveMode };
    const { unmount } = render(<Immersive enabled={false} />);
    unmount();
    expect(setImmersiveMode).not.toHaveBeenCalled();
  });
});
