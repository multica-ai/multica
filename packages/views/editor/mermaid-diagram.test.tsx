import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";

vi.mock("../i18n", async () => {
  const editor = (await import("../locales/en/editor.json")).default;
  return {
    useT: () => ({ t: (select: (bundle: typeof editor) => string) => select(editor) }),
  };
});

vi.mock("./code-block-static", () => ({
  CodeBlockStatic: ({ body }: { body: string }) => (
    <pre data-testid="code-block-static">{body}</pre>
  ),
}));

const copyTextMock = vi.hoisted(() => vi.fn().mockResolvedValue(true));
vi.mock("@multica/ui/lib/clipboard", () => ({ copyText: copyTextMock }));

const mermaidRenderMock = vi.hoisted(() => vi.fn());
const mermaidInitializeMock = vi.hoisted(() => vi.fn());
vi.mock("mermaid", () => ({
  default: { initialize: mermaidInitializeMock, render: mermaidRenderMock },
}));

const MOCK_SVG = '<svg viewBox="0 0 1000 500"><g><text>mock diagram</text></g></svg>';

import { MermaidDiagram } from "./mermaid-diagram";

const CHART = "graph LR\n  A[Start] --> B[Done]";
const VIEWPORT = { width: 800, height: 400 };

// jsdom reports 0x0 for every rect; the canvas needs a real viewport to fit against.
function stubViewportSize() {
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue({
    bottom: VIEWPORT.height,
    height: VIEWPORT.height,
    left: 0,
    right: VIEWPORT.width,
    top: 0,
    width: VIEWPORT.width,
    x: 0,
    y: 0,
    toJSON: () => ({}),
  });
}

beforeEach(() => {
  stubViewportSize();
  // Full reset, not mockClear: `mock.calls` would otherwise carry over and make
  // a "re-render happened" waitFor pass instantly on a previous test's calls,
  // and an unconsumed *Once implementation would leak into the next test.
  mermaidRenderMock.mockReset();
  mermaidRenderMock.mockResolvedValue({ svg: MOCK_SVG });
  mermaidInitializeMock.mockClear();
  copyTextMock.mockClear();
  Object.defineProperty(HTMLCanvasElement.prototype, "getContext", {
    configurable: true,
    value: () => ({
      fillStyle: "#000",
      fillRect: vi.fn(),
      getImageData: () => ({ data: new Uint8ClampedArray([12, 34, 56, 255]) }),
    }),
  });
});

afterEach(() => {
  vi.restoreAllMocks();
  document.documentElement.className = "";
  document.documentElement.removeAttribute("style");
  document.body.removeAttribute("style");
});

function currentScale(): number {
  const element = document.querySelector<HTMLElement>(".zoom-canvas-content")!;
  return Number.parseFloat(/scale\(([\d.]+)\)/.exec(element.style.transform)![1]!);
}

async function openViewer() {
  const expand = await screen.findByRole("button", { name: "Open diagram viewer" });
  fireEvent.click(expand);
  await screen.findByRole("application");
}

/** jsdom has no layout; give the preview a column to fit against. */
function stubColumnWidth(width: number) {
  vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockReturnValue(width);
}

async function findFrame(): Promise<HTMLIFrameElement> {
  return waitFor(() => {
    const found = document.querySelector<HTMLIFrameElement>(".mermaid-diagram-frame");
    expect(found).not.toBeNull();
    return found!;
  });
}

async function findScroller(): Promise<HTMLElement> {
  return waitFor(() => {
    const found = document.querySelector<HTMLElement>(".mermaid-diagram-scroll");
    expect(found).not.toBeNull();
    return found!;
  });
}

/**
 * A press and release with no movement — the gesture that should open the viewer.
 *
 * Fires the trailing `click` too. jsdom does not synthesize it from pointer
 * events, but a real browser always does, and that click is exactly what used
 * to reopen the viewer at the end of a drag — so a gesture helper that omits it
 * cannot see the bug at all.
 */
function tap(element: HTMLElement, { x, y }: { x: number; y: number }) {
  fireEvent.pointerDown(element, { pointerId: 1, clientX: x, clientY: y });
  fireEvent.pointerUp(element, { pointerId: 1, clientX: x, clientY: y });
  fireEvent.click(element, { clientX: x, clientY: y });
}

/** A press, drag and release, in the event order a real browser produces. */
function drag(
  element: HTMLElement,
  from: { x: number; y: number },
  to: { x: number; y: number },
  { pointerType = "mouse", button = 0 }: { pointerType?: string; button?: number } = {},
) {
  const id = { pointerId: 1, pointerType, button };
  fireEvent.pointerDown(element, { ...id, clientX: from.x, clientY: from.y });
  fireEvent.pointerMove(element, { ...id, clientX: to.x, clientY: to.y });
  fireEvent.pointerUp(element, { ...id, clientX: to.x, clientY: to.y });
  fireEvent.click(element, { clientX: to.x, clientY: to.y });
}

async function expectViewerStaysClosed() {
  // The viewer mounts asynchronously through the Dialog's portal, so assert
  // after a flush — a synchronous check would pass even if it were opening.
  await waitFor(() => {
    expect(mermaidRenderMock).toHaveBeenCalled();
  });
  expect(screen.queryByRole("application")).toBeNull();
}

describe("MermaidDiagram theme colors", () => {
  const PALETTES = {
    dark: { muted: [42, 42, 45], foreground: [236, 236, 239] },
    light: { muted: [243, 243, 244], foreground: [37, 37, 40] },
  } as const;

  function luminance([red, green, blue]: readonly number[]): number {
    const [r, g, b] = [red!, green!, blue!].map((channel) => {
      const value = channel / 255;
      return value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4;
    });
    return 0.2126 * r! + 0.7152 * g! + 0.0722 * b!;
  }

  function contrast(a: readonly number[], b: readonly number[]): number {
    const [high, low] = [luminance(a), luminance(b)].sort((x, y) => y - x);
    return (high! + 0.05) / (low! + 0.05);
  }

  function renderInScheme(scheme: "dark" | "light", charts: string[]) {
    const palette = PALETTES[scheme];
    const context = {
      fillStyle: "",
      fillRect: vi.fn(),
      getImageData: () => ({
        // jsdom leaves var() unresolved, so the token name reaches the canvas.
        data: context.fillStyle === "var(--muted)" ? palette.muted : palette.foreground,
      }),
    };
    Object.defineProperty(HTMLCanvasElement.prototype, "getContext", {
      configurable: true,
      value: () => context,
    });
    render(
      <>
        {/* jsdom does not inherit color-scheme from the root. */}
        <style>{`.mermaid-diagram { color-scheme: ${scheme}; }`}</style>
        {charts.map((chart) => (
          <MermaidDiagram key={chart} chart={chart} />
        ))}
      </>,
    );
    return waitFor(() => {
      expect(document.querySelectorAll(".mermaid-diagram-frame")).toHaveLength(charts.length);
    });
  }

  function toRgb(color: string): number[] {
    if (color === "black") return [0, 0, 0];
    const probe = document.createElement("span");
    probe.style.color = color;
    const channels = probe.style.color.match(/[\d.]+/g)!.map(Number);
    expect(channels).toHaveLength(3);
    return channels;
  }

  // Runs what the component hands to Mermaid through Mermaid's own config merge
  // and theme code: the unreadable colors were ones Mermaid derived.
  it.each([
    ["dark", "no config", CHART],
    ["light", "no config", CHART],
    ["dark", "a config without colors", `---\nconfig:\n  theme: base\n  fontSize: 18\n---\n${CHART}`],
    ["dark", "a font directive", `%%{init: {"fontFamily": "serif"}}%%\n${CHART}`],
    ["dark", "a \"theme:\" label", `graph LR\n  A["theme: dark"] --> B`],
  ] as const)("keeps text readable in %s mode with %s", async (scheme, _name, chart) => {
    await renderInScheme(scheme, [chart]);

    const { default: mermaid } = await vi.importActual<typeof import("mermaid")>("mermaid");
    mermaid.initialize(mermaidInitializeMock.mock.lastCall![0]);
    await mermaid.parse(mermaidRenderMock.mock.lastCall![1]);
    const theme = mermaid.mermaidAPI.getConfig().themeVariables;

    const pairs: Record<string, [text: string, background: string]> = {
      "er odd row": [theme.nodeTextColor, theme.rowOdd],
      "er even row": [theme.nodeTextColor, theme.rowEven],
      "composite state": [theme.textColor, theme.compositeBackground],
      "xy chart": [theme.xyChart.titleColor, theme.xyChart.backgroundColor],
      "kanban card": [theme.textColor, theme.background],
      ...Object.fromEntries(
        Array.from({ length: 8 }, (_, index) => [
          `git branch label ${index}`,
          [theme[`gitBranchLabel${index}`], theme[`git${index}`]],
        ]),
      ),
    };
    for (const [name, [text, background]] of Object.entries(pairs)) {
      expect(contrast(toRgb(text), toRgb(background)), name).toBeGreaterThanOrEqual(4.5);
    }
  });

  it("hands Mermaid the chart as written, so its own settings survive", async () => {
    const chart = `%%{init: {"config": {"showSequenceNumbers": true}}}%%\nsequenceDiagram\n  A->>B: Hi`;
    await renderInScheme("dark", [chart]);
    // Nothing is added: Mermaid drops `config` when a chart has two directives.
    expect(mermaidRenderMock.mock.lastCall![1]).toBe(chart);
    expect(mermaidInitializeMock.mock.lastCall![0].themeVariables.darkMode).toBe(true);
  });

  it("keeps the dark palette out of charts with their own, on a shared page", async () => {
    const own = [
      `%%{init: {"theme": "default"}}%%\n${CHART}`,
      `%%{init: {'theme':'forest'}}%%\n${CHART}`,
      `---\nconfig:\n  theme: neutral\n---\n${CHART}`,
      `%%{init: {"themeVariables": {"textColor": "#000"}}}%%\n${CHART}`,
    ];
    const plain = [CHART, `${CHART}\n  B --> C`, `${CHART}\n  B --> D`];
    const drawnDark = new Map<string, boolean>();
    mermaidRenderMock.mockImplementation(async (_id: string, chart: string) => {
      // Mermaid reads the shared config while it draws, not when it is called.
      await new Promise((resolve) => setTimeout(resolve, 1));
      drawnDark.set(chart, "darkMode" in mermaidInitializeMock.mock.lastCall![0].themeVariables);
      return { svg: MOCK_SVG };
    });

    await renderInScheme("dark", [own[0]!, plain[0]!, own[1]!, own[2]!, plain[1]!, own[3]!, plain[2]!]);

    for (const chart of own) expect(drawnDark.get(chart), chart).toBe(false);
    for (const chart of plain) expect(drawnDark.get(chart), chart).toBe(true);
  });

  it("still draws the next diagram after one fails", async () => {
    mermaidRenderMock.mockRejectedValueOnce(new Error("Parse error"));
    render(
      <>
        <MermaidDiagram chart="graph LR\n  A[" />
        <MermaidDiagram chart={CHART} />
      </>,
    );
    await findFrame();
    expect(screen.getByText("Parse error")).toBeInTheDocument();
  });
});

describe("MermaidDiagram theme changes", () => {
  it(
    "keeps the viewer open and preserves zoom when the theme flips",
    async () => {
      render(<MermaidDiagram chart={CHART} />);
      await openViewer();

      fireEvent.click(screen.getByRole("button", { name: "Zoom in" }));
      const zoomed = currentScale();
      expect(zoomed).toBeGreaterThan(0.8);

      // Flip the theme the way the app does; the component observes documentElement
      // and re-renders the diagram with new theme colors.
      await act(async () => {
        document.documentElement.classList.add("dark");
        // Let the MutationObserver callback and the async re-render settle.
        await Promise.resolve();
      });

      await waitFor(() => {
        expect(mermaidRenderMock.mock.calls.length).toBeGreaterThan(1);
      });

      // The viewer previously unmounted here: the re-render cleared the rendered
      // document to null before the new one arrived, closing the dialog and
      // throwing away the user's zoom and position mid-read.
      expect(screen.getByRole("application")).toBeInTheDocument();
      expect(currentScale()).toBeCloseTo(zoomed, 5);
    },
    // Dialog portal setup and the MutationObserver callback can be starved while
    // the full views suite shares a saturated CI runner. Keep the larger budget
    // local to this integration-style test instead of weakening the suite default.
    15_000,
  );

  it("never blanks the diagram while the themed re-render is still in flight", async () => {
    render(<MermaidDiagram chart={CHART} />);
    await waitFor(() => {
      expect(document.querySelector(".mermaid-diagram-frame")).not.toBeNull();
    });

    // Hold the themed re-render open so the intermediate state is observable.
    // Without this the replacement lands in the same tick and a blanking bug
    // would slip through unseen.
    let releaseRender!: (value: { svg: string }) => void;
    mermaidRenderMock.mockImplementationOnce(
      () =>
        new Promise<{ svg: string }>((resolve) => {
          releaseRender = resolve;
        }),
    );

    await act(async () => {
      document.documentElement.classList.add("dark");
      await Promise.resolve();
    });
    await waitFor(() => {
      expect(mermaidRenderMock.mock.calls.length).toBeGreaterThan(1);
    });

    // Mid-flight: the previous diagram must still be on screen rather than
    // collapsing to the loading skeleton on every theme toggle.
    expect(document.querySelector(".mermaid-diagram-frame")).not.toBeNull();
    expect(screen.queryByText("Rendering diagram…")).toBeNull();

    await act(async () => {
      releaseRender({ svg: '<svg viewBox="0 0 1000 500"><text>themed</text></svg>' });
    });
    expect(document.querySelector(".mermaid-diagram-frame")).not.toBeNull();
  });

  it("does not re-render when a dialog's scroll lock rewrites the page style", async () => {
    render(<MermaidDiagram chart={CHART} />);
    await waitFor(() => {
      expect(mermaidRenderMock).toHaveBeenCalledTimes(1);
    });

    // What the Dialog's scroll lock writes on every open and close. Taken for a
    // theme switch, it re-rendered every diagram on the page as the viewer
    // closed, and that stall made the page flash (MUL-7760).
    await act(async () => {
      document.body.style.overflow = "hidden";
      await Promise.resolve();
    });
    await act(async () => {
      document.body.style.removeProperty("overflow");
      await Promise.resolve();
    });

    // A real theme switch still re-renders, and it is the only extra render:
    // any from the scroll lock would already have pushed the count past two.
    await act(async () => {
      document.documentElement.classList.add("dark");
      await Promise.resolve();
    });
    await waitFor(() => {
      expect(mermaidRenderMock).toHaveBeenCalledTimes(2);
    });
  });

  it("re-renders when a theme token is written straight into the root style", async () => {
    render(<MermaidDiagram chart={CHART} />);
    await waitFor(() => {
      expect(mermaidRenderMock).toHaveBeenCalledTimes(1);
    });

    await act(async () => {
      document.documentElement.style.setProperty("--muted", "rgb(1, 2, 3)");
      await Promise.resolve();
    });

    await waitFor(() => {
      expect(mermaidRenderMock).toHaveBeenCalledTimes(2);
    });
  });
});

describe("MermaidDiagram rendering config", () => {
  it("renders labels as SVG text, without which PNG export silently produces nothing", async () => {
    render(<MermaidDiagram chart={CHART} />);

    await waitFor(() => {
      expect(mermaidInitializeMock).toHaveBeenCalled();
    });

    // Verified in Chromium against the real Mermaid build: with Mermaid's
    // default (htmlLabels: true) the labels land in a <foreignObject>, which a
    // browser refuses to rasterize through <img> — it paints zero pixels and
    // taints the canvas, so toBlob throws and "Download PNG" does nothing at
    // all. Keep this false or export is broken.
    expect(mermaidInitializeMock).toHaveBeenCalledWith(
      expect.objectContaining({ htmlLabels: false }),
    );
    // The sandbox iframe is the isolation boundary; strict must stay strict.
    expect(mermaidInitializeMock).toHaveBeenCalledWith(
      expect.objectContaining({ securityLevel: "strict" }),
    );
  });
});

describe("MermaidDiagram inline presentation", () => {
  it("renders the diagram in an empty sandbox, fitted to the column", async () => {
    stubColumnWidth(800);
    render(<MermaidDiagram chart={CHART} />);

    expect(screen.getByLabelText("Mermaid diagram")).toBeInTheDocument();

    const frame = await findFrame();

    expect(frame.getAttribute("sandbox")).toBe("");
    // 1000x500 in an 800px column: the whole diagram, at 80%.
    expect(frame.style.width).toBe("800px");
    expect(frame.style.height).toBe("400px");
    expect(frame.title).toBe("Mermaid diagram");
    // The SVG fills the iframe, so resizing the iframe is what zooms it.
    expect(frame.srcdoc).toContain("width: 100%; height: 100%; max-width: none !important");
    expect(screen.getByText("80%")).toBeInTheDocument();
  });

  it("fits a tall diagram to the preview's height cap", async () => {
    mermaidRenderMock.mockResolvedValue({
      svg: '<svg viewBox="0 0 400 1792"><g><text>tall</text></g></svg>',
    });
    stubColumnWidth(800);
    render(<MermaidDiagram chart={CHART} />);

    const frame = await findFrame();

    // Capped at 448px tall, so the preview never grows past the frame's
    // collapse threshold and always shows the whole diagram.
    expect(frame.style.width).toBe("100px");
    expect(frame.style.height).toBe("448px");
  });

  it("fits a framed diagram and its zoom row inside the 480px collapse point", async () => {
    mermaidRenderMock.mockResolvedValue({
      svg: '<svg viewBox="0 0 400 1800"><g><text>tall</text></g></svg>',
    });
    stubColumnWidth(800);
    render(
      <MermaidDiagram
        chart={CHART}
        frame={{
          viewerOpen: false,
          onViewerOpenChange: vi.fn(),
          onErrorChange: vi.fn(),
          finalFocusRef: { current: null },
        }}
      />,
    );

    const frame = await findFrame();
    // 480px collapse cap minus 40px framed inset (12px top + 4px bottom + 2px gap + 22px zoom row).
    expect(frame.style.height).toBe("440px");
    expect(frame.parentElement?.style.maxHeight).toBe("440px");
  });

  it("never upscales a diagram that already fits", async () => {
    mermaidRenderMock.mockResolvedValue({
      svg: '<svg viewBox="0 0 300 120"><g><text>small</text></g></svg>',
    });
    stubColumnWidth(800);
    render(<MermaidDiagram chart={CHART} />);

    const frame = await findFrame();

    expect(frame.style.width).toBe("300px");
    expect(frame.style.height).toBe("120px");
    expect(screen.getByRole("button", { name: "Zoom out" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Fit to view" })).toBeDisabled();
  });

  it("zooms in and back out from the fit with the preview's buttons", async () => {
    stubColumnWidth(800);
    render(<MermaidDiagram chart={CHART} />);
    const frame = await findFrame();

    const zoomIn = screen.getByRole("button", { name: "Zoom in" });
    const zoomOut = screen.getByRole("button", { name: "Zoom out" });
    const fit = screen.getByRole("button", { name: "Fit to view" });
    const zoomBar = document.querySelector<HTMLElement>(".mermaid-diagram-zoom")!;
    expect(zoomBar.hasAttribute("data-zoomed")).toBe(false);
    expect(zoomOut).toBeDisabled();
    expect(fit).toBeDisabled();

    fireEvent.click(zoomIn);
    // 80% x 1.2 = 96%.
    expect(frame.style.width).toBe("960px");
    expect(screen.getByText("96%")).toBeInTheDocument();
    expect(zoomBar.hasAttribute("data-zoomed")).toBe(true);
    expect(zoomOut).toBeEnabled();
    expect(fit).toBeEnabled();

    // The next step would pass 100%, so it lands there exactly.
    fireEvent.click(zoomIn);
    expect(frame.style.width).toBe("1000px");
    expect(frame.style.height).toBe("500px");

    fireEvent.click(zoomOut);
    expect(frame.style.width).toBe("833px");

    // Stepping below the fit stops at the fit: it already shows everything.
    fireEvent.click(zoomOut);
    expect(frame.style.width).toBe("800px");
    expect(zoomBar.hasAttribute("data-zoomed")).toBe(false);
    expect(zoomOut).toBeDisabled();

    fireEvent.click(zoomIn);
    fireEvent.click(zoomIn);
    expect(zoomBar.hasAttribute("data-zoomed")).toBe(true);
    fireEvent.click(fit);
    expect(frame.style.width).toBe("800px");
    expect(zoomBar.hasAttribute("data-zoomed")).toBe(false);
    expect(fit).toBeDisabled();
  });

  it("does not open the viewer when a zoom button is pressed", async () => {
    stubColumnWidth(800);
    render(<MermaidDiagram chart={CHART} />);
    await findFrame();

    fireEvent.click(screen.getByRole("button", { name: "Zoom in" }));

    await expectViewerStaysClosed();
  });

  it("copies the source straight from the inline toolbar", async () => {
    render(<MermaidDiagram chart={CHART} />);

    fireEvent.click(await screen.findByRole("button", { name: "Copy diagram source" }));

    await waitFor(() => {
      expect(copyTextMock).toHaveBeenCalledWith(CHART);
    });
  });

  it("opens the viewer when the diagram itself is tapped, not just the button", async () => {
    render(<MermaidDiagram chart={CHART} />);
    const scroll = await findScroller();

    tap(scroll, { x: 100, y: 100 });

    expect(await screen.findByRole("application")).toBeInTheDocument();
  });
});

// Kim's acceptance (MUL-4908): a still click opens, a horizontal drag moves a
// wide diagram, and no gesture past the threshold may open the viewer on
// release. Before this, every attempt to drag a wide diagram ended in a click
// and the viewer opened on top of the user.
describe("MermaidDiagram inline tap vs drag", () => {
  async function setupScroller({ scrollable = true }: { scrollable?: boolean } = {}) {
    render(<MermaidDiagram chart={CHART} />);
    const scroll = await findScroller();
    // jsdom has no layout: scrollLeft would clamp to 0 and scrollWidth is
    // always 0, so back them with real values to observe the pan.
    let scrollLeft = 0;
    Object.defineProperty(scroll, "scrollLeft", {
      configurable: true,
      get: () => scrollLeft,
      set: (value: number) => {
        // Mirror the browser's clamping, which is what makes an unscrollable
        // diagram stay put while still counting as a drag.
        const max = scrollable ? 2000 : 0;
        scrollLeft = Math.min(Math.max(value, 0), max);
      },
    });
    return scroll;
  }

  it("opens the viewer on a still click", async () => {
    const scroll = await setupScroller();

    tap(scroll, { x: 100, y: 100 });

    expect(await screen.findByRole("application")).toBeInTheDocument();
  });

  it("still opens the viewer when a click jitters below the threshold", async () => {
    const scroll = await setupScroller();

    // ~3px of shake is a click with an unsteady hand, not a drag. The threshold
    // has to sit above this or trackpad users could never open the viewer.
    drag(scroll, { x: 100, y: 100 }, { x: 102, y: 102 });

    expect(await screen.findByRole("application")).toBeInTheDocument();
  });

  it("does not open the viewer after a horizontal drag", async () => {
    const scroll = await setupScroller();

    drag(scroll, { x: 300, y: 100 }, { x: 200, y: 100 });

    await expectViewerStaysClosed();
  });

  it("pans the scroll container while dragging horizontally", async () => {
    const scroll = await setupScroller();

    fireEvent.pointerDown(scroll, { pointerId: 1, clientX: 300, clientY: 100 });
    fireEvent.pointerMove(scroll, { pointerId: 1, clientX: 200, clientY: 100 });

    // Dragging left by 100px reveals 100px further right.
    expect(scroll.scrollLeft).toBe(100);

    fireEvent.pointerMove(scroll, { pointerId: 1, clientX: 260, clientY: 100 });
    // Tracks the pointer from the gesture's origin, not incrementally.
    expect(scroll.scrollLeft).toBe(40);
  });

  it("pans vertically too, for a zoomed-in diagram taller than the preview", async () => {
    const scroll = await setupScroller();
    let scrollTop = 0;
    Object.defineProperty(scroll, "scrollTop", {
      configurable: true,
      get: () => scrollTop,
      set: (value: number) => {
        scrollTop = Math.min(Math.max(value, 0), 2000);
      },
    });

    fireEvent.pointerDown(scroll, { pointerId: 1, clientX: 300, clientY: 300 });
    fireEvent.pointerMove(scroll, { pointerId: 1, clientX: 300, clientY: 180 });

    expect(scroll.scrollTop).toBe(120);
  });

  it("does not open the viewer after dragging a diagram that cannot scroll", async () => {
    // Nothing to pan, so the drag has no visible effect — releasing must still
    // not open the viewer, or the gesture reads as an accidental jump.
    const scroll = await setupScroller({ scrollable: false });

    drag(scroll, { x: 300, y: 100 }, { x: 200, y: 100 });

    expect(scroll.scrollLeft).toBe(0);
    await expectViewerStaysClosed();
  });

  it("does not open the viewer when the browser takes over the gesture", async () => {
    // Touch scrolling (horizontal pan or vertical page scroll) is handed to the
    // browser, which signals the takeover with pointercancel.
    const scroll = await setupScroller();

    fireEvent.pointerDown(scroll, { pointerId: 1, pointerType: "touch", clientX: 100, clientY: 300 });
    fireEvent.pointerCancel(scroll, { pointerId: 1, pointerType: "touch" });

    await expectViewerStaysClosed();
  });

  it("leaves touch panning to the browser instead of driving scrollLeft itself", async () => {
    // The container is `overflow-x: auto`, so touch already pans natively and
    // vertical drags belong to the page. Driving scrollLeft here as well would
    // move the diagram at double speed.
    const scroll = await setupScroller();

    fireEvent.pointerDown(scroll, { pointerId: 1, pointerType: "touch", clientX: 300, clientY: 100 });
    fireEvent.pointerMove(scroll, { pointerId: 1, pointerType: "touch", clientX: 200, clientY: 100 });

    expect(scroll.scrollLeft).toBe(0);
  });

  it("pans for a pen drag, which has no native drag-to-scroll either", async () => {
    // Only touch is left to the browser. Keying the pan on `=== "mouse"` would
    // silently leave pen users unable to pan at all.
    const scroll = await setupScroller();

    fireEvent.pointerDown(scroll, { pointerId: 1, pointerType: "pen", clientX: 300, clientY: 100 });
    fireEvent.pointerMove(scroll, { pointerId: 1, pointerType: "pen", clientX: 200, clientY: 100 });

    expect(scroll.scrollLeft).toBe(100);
  });

  it("ignores right-button drags", async () => {
    const scroll = await setupScroller();

    drag(scroll, { x: 300, y: 100 }, { x: 200, y: 100 }, { button: 2 });

    expect(scroll.scrollLeft).toBe(0);
    await expectViewerStaysClosed();
  });

  it("keeps the expand button opening the viewer regardless of the gesture rule", async () => {
    await setupScroller();

    fireEvent.click(screen.getByRole("button", { name: "Open diagram viewer" }));

    expect(await screen.findByRole("application")).toBeInTheDocument();
  });
});

describe("MermaidDiagram error state", () => {
  it("surfaces the parser message and a copy affordance alongside the source fallback", async () => {
    mermaidRenderMock.mockRejectedValueOnce(new Error("Parse error on line 3"));

    render(<MermaidDiagram chart={CHART} />);

    await waitFor(() => {
      expect(document.querySelector(".mermaid-diagram-error")).not.toBeNull();
    });
    // Without the parser message the fallback is an unexplained code block.
    expect(screen.getByText("Parse error on line 3")).toBeInTheDocument();
    expect(screen.getByText("Unable to render Mermaid diagram.")).toBeInTheDocument();
    expect(document.querySelector(".mermaid-diagram-error code")?.textContent).toBe(CHART);

    fireEvent.click(screen.getByRole("button", { name: "Copy diagram source" }));
    await waitFor(() => {
      expect(copyTextMock).toHaveBeenCalledWith(CHART);
    });
  });
});
