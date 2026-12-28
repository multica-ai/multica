import type { ReactNode } from "react";
import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { DEFAULT_APPEARANCE, useAppearanceStore } from "@multica/core/appearance";
import type { ComposerVoice } from "./use-composer-voice";
import { VoiceHud } from "./voice-ui";

type HudPhase = "requesting" | "recording" | "transcribing";

// jsdom has no layout, so the scale correction itself cannot be observed:
// record the `layout` each motion element asks for instead.
vi.mock("motion/react", async (importOriginal) => ({
  ...(await importOriginal<typeof import("motion/react")>()),
  AnimatePresence: ({ children }: { children: ReactNode }) => children,
  motion: {
    div: ({ children, className, role, layout }: { children: ReactNode; className?: string; role?: string; layout?: boolean | string }) => (
      <div className={className} role={role} data-layout={String(layout)}>
        {children}
      </div>
    ),
  },
}));

function hud(phase: HudPhase): ComposerVoice {
  return {
    id: "composer",
    available: true,
    session: { targetId: "composer", phase, mode: "hud", error: null, canRetry: false },
    busyElsewhere: false,
    showStrip: false,
    showHud: true,
    holding: true,
    showSetup: false,
    canSubmit: false,
    onFocusCapture: () => {},
    rootRef: () => {},
  };
}

afterEach(() => {
  cleanup();
  useAppearanceStore.setState({ ...DEFAULT_APPEARANCE });
});

describe("VoiceHud", () => {
  // MUL-10871: the pill animates its width change (recording -> transcribing
  // when a hold is released or cancelled) with a scale transform. Content that
  // is not a layout child is stretched along with it.
  it.each<HudPhase>(["requesting", "recording", "transcribing"])(
    "keeps the %s content a layout child of the resizing pill",
    (phase) => {
      render(<VoiceHud voice={hud(phase)} />);
      const pill = screen.getByRole("status");
      expect(pill).toHaveAttribute("data-layout", "true");
      expect(pill.firstElementChild).toHaveAttribute("data-layout", "position");
    },
  );

  it("drops layout animation under reduced motion", () => {
    useAppearanceStore.setState({ ...DEFAULT_APPEARANCE, reduceMotion: true });
    render(<VoiceHud voice={hud("transcribing")} />);
    const pill = screen.getByRole("status");
    expect(pill).toHaveAttribute("data-layout", "false");
    expect(pill.firstElementChild).toHaveAttribute("data-layout", "false");
  });
});
