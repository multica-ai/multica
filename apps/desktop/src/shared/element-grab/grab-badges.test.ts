// @vitest-environment jsdom
import { afterEach, expect, it, vi } from "vitest";
import { GRAB_GUEST_SCRIPT, GRAB_REPORT_PREFIX } from "./grab-script";
import { parseGrabReport } from "./parse-grab-report";

afterEach(() => { vi.useRealTimers(); document.body.replaceChildren(); });
it("restores numbered badges, follows layout, reports edits, and tolerates missing selectors", () => {
  vi.useFakeTimers();
  const target = document.createElement("button"); target.id = "target"; document.body.appendChild(target);
  let top = 40;
  target.getBoundingClientRect = () => ({ top, left: 10, right: 100, bottom: top + 30, width: 90, height: 30 }) as DOMRect;
  window.eval(GRAB_GUEST_SCRIPT);
  const api = (window as unknown as { __multicaGrab: { setBadges: (notes: unknown[]) => void } }).__multicaGrab;
  api.setBadges([{ id: "a", number: 1, selector: "#target", note: "<img onerror=x>" }, { id: "b", number: 2, selector: "[invalid" }]);
  vi.advanceTimersByTime(20);
  const badge = document.querySelector('[data-annotation-id="a"]') as HTMLElement;
  expect(badge.textContent).toBe("1");
  expect(badge.querySelector("img")).toBeNull();
  expect(badge.style.top).toBe("30px");
  top = 80; window.dispatchEvent(new Event("resize")); vi.advanceTimersByTime(20);
  expect(badge.style.top).toBe("70px");
  const log = vi.spyOn(console, "log").mockImplementation(() => {});
  badge.click();
  expect(parseGrabReport(log.mock.calls[0][0])).toMatchObject({ type: "badge", id: "a" });
  log.mockRestore();
  target.remove(); window.dispatchEvent(new Event("scroll")); vi.advanceTimersByTime(300);
  expect(badge.style.display).toBe("none");
  api.setBadges([]);
  expect(document.querySelector('[data-annotation-id]')).toBeNull();
});
it("rejects forged badge coordinates and malformed IDs", () => {
  expect(parseGrabReport(GRAB_REPORT_PREFIX + JSON.stringify({ type: "badge", id: {}, x: 1, y: 1 }))).toBeNull();
  expect(parseGrabReport(GRAB_REPORT_PREFIX + JSON.stringify({ type: "badge", id: "a", x: null, y: 1 }))).toBeNull();
});
