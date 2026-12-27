import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";

vi.mock("../i18n", async () => {
  const editor = (await import("../locales/en/editor.json")).default;
  return {
    useT: () => ({ t: (select: (bundle: typeof editor) => string) => select(editor) }),
  };
});

vi.mock("./code-block-static", () => ({
  CodeBlockStatic: ({ body }: { body: string }) => <pre>{body}</pre>,
}));

const { copyTextMock } = vi.hoisted(() => ({ copyTextMock: vi.fn() }));
vi.mock("@multica/ui/lib/clipboard", () => ({ copyText: copyTextMock }));

import { DynamicBlock } from "./dynamic-block";

afterEach(() => vi.restoreAllMocks());

function renderBlock(bodyHeight?: number) {
  return render(
    <DynamicBlock
      kind="html"
      bodyHeight={bodyHeight}
      title="Latency"
      source="<p>chart</p>"
      preview={() => <div data-testid="content">chart</div>}
    />,
  );
}

describe("DynamicBlock", () => {
  it("collapses HTML taller than 720px behind Show all", () => {
    const { container } = renderBlock(900);

    const body = container.querySelector<HTMLElement>("[data-collapsed]");
    expect(body).not.toBeNull();
    expect(body!.style.maxHeight).toBe("672px");

    fireEvent.click(screen.getByRole("button", { name: "Show all" }));
    expect(container.querySelector("[data-collapsed]")).toBeNull();
    expect(screen.queryByRole("button", { name: "Show all" })).toBeNull();
  });

  it("keeps the measured 480px fallback for oversized diagrams", () => {
    vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockReturnValue(600);
    const { container } = render(
      <DynamicBlock kind="mermaid" source="graph TD" preview={() => <div>chart</div>} />,
    );
    expect(container.querySelector<HTMLElement>("[data-collapsed]")?.style.maxHeight).toBe("480px");
    fireEvent.click(screen.getByRole("button", { name: "Show all" }));
    expect(container.querySelector("[data-collapsed]")).toBeNull();
  });

  it("leaves content that fits alone", () => {
    const { container } = renderBlock(300);
    expect(container.querySelector("[data-collapsed]")).toBeNull();
    expect(screen.queryByRole("button", { name: "Show all" })).toBeNull();
  });

  it("copies the fence source", async () => {
    copyTextMock.mockResolvedValue(true);
    renderBlock();
    fireEvent.click(screen.getByRole("button", { name: "Copy source" }));
    await waitFor(() => expect(copyTextMock).toHaveBeenCalledWith("<p>chart</p>"));
  });

  it("reveals the actions on hover, but keeps them up in the source view and after a copy", async () => {
    copyTextMock.mockResolvedValue(true);
    const { container } = renderBlock();
    const actions = container.querySelector<HTMLElement>("[data-dynamic-block-actions]")!;
    const hiddenUntilHover = "[@media(hover:hover)]:opacity-0";

    // The title always shows; only the actions wait for hover or focus.
    expect(actions.textContent).not.toContain("Latency");
    expect(screen.queryByText("HTML")).toBeNull();
    expect(actions.className).toContain(hiddenUntilHover);
    expect(actions.className).toContain("group-hover/dynamic-block:opacity-100");
    expect(actions.className).toContain("group-focus-within/dynamic-block:opacity-100");

    // Preview is the way back from the source view, so it cannot hide.
    fireEvent.click(screen.getByRole("button", { name: "Source" }));
    await waitFor(() => expect(actions.className).not.toContain(hiddenUntilHover));
    expect(screen.getByRole("button", { name: "Preview" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Preview" }));
    await waitFor(() => expect(actions.className).toContain(hiddenUntilHover));

    // The copy confirmation stays readable after the pointer leaves.
    fireEvent.click(screen.getByRole("button", { name: "Copy source" }));
    await waitFor(() => expect(actions.className).not.toContain(hiddenUntilHover));
  });

  it("hides placeholder kind labels on untitled previews while keeping actions in the dedicated header row", () => {
    const onReload = vi.fn();
    const { container } = render(
      <DynamicBlock
        kind="html"
        source="<p>chart</p>"
        onReload={onReload}
        preview={() => <div data-testid="content">chart</div>}
      />,
    );

    const header = container.querySelector<HTMLElement>("[data-dynamic-block-header]");
    const preview = container.querySelector<HTMLElement>("[data-dynamic-block-preview]");
    const actions = container.querySelector<HTMLElement>("[data-dynamic-block-actions]");
    expect(header).not.toBeNull();
    expect(header?.contains(actions)).toBe(true);
    expect(preview?.contains(actions)).toBe(false);
    expect(screen.queryByText("HTML")).toBeNull();
    expect(screen.getByRole("button", { name: "Reload" })).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Source" }));
    expect(screen.getByText("HTML")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Preview" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Reload" })).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Preview" }));
    expect(screen.queryByText("HTML")).toBeNull();
    expect(screen.getByRole("button", { name: "Reload" })).toBeTruthy();
  });

  it.each([
    { label: "titled", title: "Latency" },
    { label: "untitled", title: undefined },
  ])("keeps focus on the view toggle button across Source and Preview round-trips ($label)", ({ title }) => {
    render(
      <DynamicBlock
        kind="html"
        title={title}
        source="<p>chart</p>"
        preview={() => <div data-testid="content">chart</div>}
      />,
    );

    const toggle = screen.getByRole("button", { name: "Source" });
    toggle.focus();
    expect(document.activeElement).toBe(toggle);

    fireEvent.click(toggle);
    expect(screen.getByRole("button", { name: "Preview" })).toBe(toggle);
    expect(document.activeElement).toBe(toggle);

    fireEvent.click(toggle);
    expect(screen.getByRole("button", { name: "Source" })).toBe(toggle);
    expect(document.activeElement).toBe(toggle);
  });

  it("has no fullscreen button unless the kind offers one", () => {
    renderBlock();
    expect(screen.queryByRole("button", { name: "Fullscreen" })).toBeNull();
  });

  // Regression: a reported bodyHeight must decide the collapse in the same
  // render it arrives. The clamp used to come from a measure-after-paint
  // observer, so a tall document painted unclamped for a frame and then
  // folded back — the height shock virtualized timelines render as flicker.
  it("decides the collapse from a reported bodyHeight in the same render", () => {
    const { container } = render(
      <DynamicBlock
        kind="html"
        title="Latency"
        source="<p>chart</p>"
        bodyHeight={3000}
        preview={({ collapsed }) => (
          <div data-testid="content" style={{ height: collapsed ? 672 : 3000 }}>
            chart
          </div>
        )}
      />,
    );

    const body = container.querySelector<HTMLElement>("[data-collapsed]");
    expect(body).not.toBeNull();
    expect(body!.style.maxHeight).toBe("672px");
    // The preview laid out at the clamp, not at the full height.
    expect(screen.getByTestId("content").style.height).toBe("672px");
  });

  // Regression: enlarging must not lift the inline clamp. The enlarged dialog
  // is fixed-position and fills itself, but the in-place footprint has to keep
  // holding the clamp — dropping the clip for the enlargement re-expanded the
  // timeline for as long as the dialog was open, the same height shock this
  // frame exists to prevent.
  it("keeps the inline clamp while fullscreen", () => {
    const { container } = render(
      <DynamicBlock
        kind="html"
        title="Latency"
        source="<p>chart</p>"
        fullscreen
        bodyHeight={3000}
        preview={({ collapsed }) => (
          <div data-testid="content" style={{ height: collapsed ? 672 : 3000 }}>
            chart
          </div>
        )}
      />,
    );

    const body = container.querySelector<HTMLElement>("[data-collapsed]");
    expect(body).not.toBeNull();
    expect(body!.style.maxHeight).toBe("672px");
    // The in-place footprint stays at the clamp, never at the full height.
    expect(screen.getByTestId("content").style.height).toBe("672px");
    expect(screen.getByRole("button", { name: "Show all" })).toBeTruthy();
  });

  it("shows a quiet generating skeleton without mounting the preview while generating, and lets readers peek at source", async () => {
    const previewSpy = vi.fn(() => <div data-testid="content">rendered</div>);
    const { container, rerender } = render(
      <DynamicBlock
        kind="html"
        title="Weekly trend"
        source="<div>streaming..."
        generating
        onFullscreen={vi.fn()}
        onReload={vi.fn()}
        preview={previewSpy}
      />,
    );

    const frame = container.querySelector<HTMLElement>('[data-dynamic-block="html"]');
    expect(frame).not.toBeNull();
    expect(frame?.hasAttribute("data-dynamic-block-generating")).toBe(true);
    expect(screen.getByText("Weekly trend")).toBeTruthy();
    expect(frame?.textContent).toContain("Generating HTML preview...");
    // Preview renderer must not run and raw source must stay hidden by default.
    expect(previewSpy).not.toHaveBeenCalled();
    expect(container.textContent).not.toContain("streaming...");

    // Preview/Source toggle stays visible; reload, fullscreen and copy wait until ready.
    const actions = container.querySelector<HTMLElement>("[data-dynamic-block-actions]")!;
    expect(actions.className).not.toContain("[@media(hover:hover)]:opacity-0");
    expect(screen.queryByRole("button", { name: "Fullscreen" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Copy source" })).toBeNull();

    // Opt-in source peek shows the streaming source and offers one-click copy.
    copyTextMock.mockResolvedValue(true);
    fireEvent.click(screen.getByRole("button", { name: "Source" }));
    await waitFor(() => expect(container.textContent).toContain("streaming..."));
    fireEvent.click(screen.getByRole("button", { name: "Copy source" }));
    await waitFor(() => expect(copyTextMock).toHaveBeenCalledWith("<div>streaming..."));
    fireEvent.click(screen.getByRole("button", { name: "Preview" }));

    // Transitioning out of generating upgrades the exact same frame in place.
    rerender(
      <DynamicBlock
        kind="html"
        title="Weekly trend"
        source="<div>done</div>"
        generating={false}
        onFullscreen={vi.fn()}
        onReload={vi.fn()}
        preview={previewSpy}
      />,
    );

    expect(container.querySelector('[data-dynamic-block="html"]')).toBe(frame);
    expect(frame?.hasAttribute("data-dynamic-block-generating")).toBe(false);
    expect(previewSpy).toHaveBeenCalled();
    expect(screen.getByTestId("content")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Fullscreen" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Copy source" })).toBeTruthy();
  });

  it("hides copy in Source view while generating with an empty body", async () => {
    render(
      <DynamicBlock
        kind="html"
        title="Empty"
        source=""
        generating
        preview={() => null}
      />,
    );
    fireEvent.click(screen.getByRole("button", { name: "Source" }));
    await waitFor(() => {
      expect(screen.queryByRole("button", { name: "Copy source" })).toBeNull();
    });
  });
});
