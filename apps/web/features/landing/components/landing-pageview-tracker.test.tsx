/**
 * @vitest-environment jsdom
 */
import { render } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { LandingPageviewTracker } from "./landing-pageview-tracker";

const captureEventMock = vi.fn();
let mockPathname = "/";

vi.mock("@multica/core/analytics", () => ({
  captureEvent: (...args: unknown[]) => captureEventMock(...args),
}));

vi.mock("next/navigation", () => ({
  usePathname: () => mockPathname,
}));

describe("LandingPageviewTracker", () => {
  beforeEach(() => {
    captureEventMock.mockClear();
    mockPathname = "/pricing";
    window.history.replaceState(
      {},
      "",
      "/pricing?utm_source=github&code=secret-oauth-code",
    );
    vi.spyOn(document, "referrer", "get").mockReturnValue(
      "https://github.com/multica-ai/multica?token=secret",
    );
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("emits a sanitized marketing $pageview keeping UTM params and dropping sensitive query params", () => {
    render(<LandingPageviewTracker locale="en" />);

    expect(captureEventMock).toHaveBeenCalledTimes(1);
    expect(captureEventMock).toHaveBeenCalledWith("$pageview", {
      $current_url: `${window.location.origin}/pricing?utm_source=github`,
      $pathname: "/pricing",
      $referrer: "https://github.com",
      page_group: "marketing",
      locale: "en",
    });
  });

  it("deduplicates re-renders on the same URL", () => {
    const { rerender } = render(<LandingPageviewTracker locale="en" />);
    rerender(<LandingPageviewTracker locale="en" />);
    expect(captureEventMock).toHaveBeenCalledTimes(1);
  });
});
