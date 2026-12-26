import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { holdTimelinePosition, LANDING_POSITION_HOLD_MS } from "./hold-timeline-position";

const VIEWPORT = 500;
const frame = () => new Promise((resolve) => requestAnimationFrame(resolve));

let resized: (() => void)[] = [];
let stop: () => void = () => {};
beforeEach(() => {
  resized = [];
  vi.stubGlobal("ResizeObserver", class {
    constructor(private readonly callback: () => void) { resized.push(callback); }
    observe() {}
    disconnect() { resized = resized.filter((callback) => callback !== this.callback); }
  });
});
afterEach(() => { stop(); vi.useRealTimers(); vi.unstubAllGlobals(); document.body.innerHTML = ""; });

/**
 * A scroller holding a description of `above` px and Virtuoso's box, list and
 * rows. The box keeps `boxHeight` until the test changes it, as Virtuoso's does
 * until it has measured, and it alone decides how far the page scrolls.
 */
function page({ above = 0, reserved, rows, boxHeight = 100_000, scrollTop }: {
  above?: number; reserved: number; rows: number[]; boxHeight?: number; scrollTop: number;
}) {
  const container = document.createElement("div");
  const timeline = document.createElement("div");
  const box = document.createElement("div");
  box.setAttribute("data-virtuoso-scroller", "");
  box.style.height = `${boxHeight}px`;
  const list = document.createElement("div");
  list.setAttribute("data-testid", "virtuoso-item-list");
  container.append(timeline);
  timeline.append(box);
  box.append(list);
  document.body.append(container);

  const geometry = { above, reserved, rows: [...rows] };
  let top = scrollTop;
  const height = () => Math.max(parseFloat(box.style.height), parseFloat(box.style.minHeight) || 0);
  Object.defineProperty(container, "clientHeight", { value: VIEWPORT });
  Object.defineProperty(container, "scrollTop", {
    get: () => top,
    set: (value: number) => { top = Math.min(Math.max(0, value), geometry.above + height() - VIEWPORT); },
  });
  Object.defineProperty(box, "offsetHeight", { get: height });
  container.getBoundingClientRect = () => new DOMRect(0, 0, 400, VIEWPORT);
  list.getBoundingClientRect = () => new DOMRect(0, geometry.above - top, 400, height());
  const render = () => {
    while (list.children.length < geometry.rows.length) {
      const row = document.createElement("div");
      row.setAttribute("data-item-index", "0");
      row.getBoundingClientRect = () => {
        const index = [...list.children].indexOf(row);
        const offset = geometry.rows.slice(0, index).reduce((sum, h) => sum + h, 0);
        return new DOMRect(0, geometry.above + geometry.reserved + offset - top, 400, geometry.rows[index]!);
      };
      list.prepend(row);
    }
  };
  render();
  const target = list.lastElementChild as HTMLElement;
  target.id = "comment-target";
  return {
    container, timeline, box, geometry,
    targetTop: () => target.getBoundingClientRect().top,
    /** Mount a row above the rendered ones: `estimate` px were reserved for it. */
    mountAbove(estimate: number, actual: number) {
      geometry.reserved -= estimate;
      geometry.rows.unshift(actual);
      render();
    },
    scrollBy(delta: number) {
      container.scrollTop += delta;
      container.dispatchEvent(new Event("scroll"));
    },
  };
}

describe("holdTimelinePosition", () => {
  it.each([10, -20])("holds a short reply when an image in the preceding reply at %ipx loads", async (previousTop) => {
    const p = page({ reserved: 12_000, rows: [210 - previousTop, 80], scrollTop: 12_000 - previousTop });
    stop = holdTimelinePosition(p.container, p.timeline, "target");
    await frame();
    // The scroll event from our own correction must not release the reply.
    p.geometry.reserved += 5;
    await frame();
    p.scrollBy(0);
    await frame();
    p.geometry.rows[0]! += 576 - 200;
    for (const callback of resized) callback();
    expect(p.targetTop()).toBe(210);
  });

  it("follows the reader to the earlier reply once they scroll", async () => {
    const p = page({ reserved: 12_000, rows: [200, 80], scrollTop: 11_990 });
    stop = holdTimelinePosition(p.container, p.timeline, "target");
    p.scrollBy(-40);
    await frame();
    p.geometry.rows[0] = 576;
    await frame();
    expect(p.container.scrollTop).toBe(11_950);
  });

  it.each([
    ["taller", 3567, 6037],
    ["shorter", 3567, 900],
  ])("keeps the target in place when a row above it is %s than estimated", async (_, estimate, actual) => {
    const p = page({ reserved: 12_000, rows: [1500], scrollTop: 11_984 });
    stop = holdTimelinePosition(p.container, p.timeline);
    p.mountAbove(estimate, actual);
    expect(p.targetTop()).toBe(16 + actual - estimate);
    await frame();
    expect(p.targetTop()).toBe(16);
  });

  it("makes room when the target is near the end of a page still sized by estimates", async () => {
    const p = page({ reserved: 12_000, rows: [1500], boxHeight: 13_500, scrollTop: 11_984 });
    stop = holdTimelinePosition(p.container, p.timeline);
    p.mountAbove(3567, 6037);
    await frame();
    expect(p.targetTop()).toBe(16);
    p.box.style.height = `${13_500 + 6037 - 3567}px`; // measured
    await frame();
    expect(p.box.style.minHeight).toBe("");
    expect(p.targetTop()).toBe(16);
  });

  it("undoes a correction the list makes as well, and follows a mounted row that grows", async () => {
    const p = page({ reserved: 12_000, rows: [1500], scrollTop: 11_984 });
    stop = holdTimelinePosition(p.container, p.timeline);
    p.mountAbove(3567, 900);
    await frame();
    p.container.scrollTop += 900 - 3567;
    for (const callback of resized) callback();
    expect(p.targetTop()).toBe(16);
    p.geometry.rows[0] = 1028;
    for (const callback of resized) callback();
    expect(p.targetTop()).toBe(16);
  });

  it("follows the reader's scroll in the very frame a row mounts", async () => {
    const p = page({ reserved: 12_000, rows: [1500], scrollTop: 11_984 });
    stop = holdTimelinePosition(p.container, p.timeline);
    p.mountAbove(3567, 6037);
    p.scrollBy(-40);
    await frame();
    expect(p.targetTop()).toBe(56);
    p.scrollBy(-40);
    await frame();
    expect(p.targetTop()).toBe(96);
  });

  it("does not scroll while the reader is at the description", async () => {
    const p = page({ above: 300, reserved: 0, rows: [1500], scrollTop: 100 });
    stop = holdTimelinePosition(p.container, p.timeline);
    p.geometry.above = 700; // the description fills in
    await frame();
    expect(p.container.scrollTop).toBe(100);
  });

  it.each(["pointerdown", "keydown"])("lets go on %s, which may start a jump elsewhere", async (type) => {
    const p = page({ reserved: 12_000, rows: [1500], scrollTop: 11_984 });
    stop = holdTimelinePosition(p.container, p.timeline);
    document.dispatchEvent(new Event(type));
    p.container.scrollTop = 200;
    await frame();
    for (const callback of resized) callback();
    expect(p.container.scrollTop).toBe(200);
  });

  it("ends by itself", () => {
    vi.useFakeTimers();
    const p = page({ reserved: 12_000, rows: [1500], scrollTop: 11_984 });
    stop = holdTimelinePosition(p.container, p.timeline);
    expect(resized).toHaveLength(1);
    vi.advanceTimersByTime(LANDING_POSITION_HOLD_MS);
    expect(resized).toHaveLength(0);
  });
});
