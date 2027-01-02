import { createElement } from "react";
import { afterEach, describe, expect, it } from "vitest";
import { cleanup, render } from "@testing-library/react";
import {
  consumeRecordedReactConsoleErrors,
  matchFatalReactConsoleError,
} from "@multica/vitest-setup/react-console-guard";

afterEach(() => {
  cleanup();
});

describe("React console error guard", () => {
  it("matches fatal React key errors and ignores unrelated messages", () => {
    expect(
      matchFatalReactConsoleError([
        "Encountered two children with the same key, `%s`.",
        "user-1",
      ]),
    ).toContain("Encountered two children with the same key, `user-1`.");

    expect(
      matchFatalReactConsoleError([
        'Each child in a list should have a unique "key" prop.',
      ]),
    ).toContain('Each child in a list should have a unique "key" prop.');

    expect(matchFatalReactConsoleError(["Network request failed: 500"])).toBeNull();
  });

  it("captures React's real duplicate sibling key error during render", () => {
    render(
      createElement(
        "div",
        null,
        createElement("span", { key: "dup" }, "first"),
        createElement("span", { key: "dup" }, "second"),
      ),
    );

    const recorded = consumeRecordedReactConsoleErrors();
    expect(recorded).toHaveLength(1);
    expect(recorded[0]).toMatch(/Encountered two children with the same key/i);
  });

  it("captures React's real missing list key error during render", () => {
    const items = ["a", "b"].map((label) => createElement("li", null, label));
    render(createElement("ul", null, items));

    const recorded = consumeRecordedReactConsoleErrors();
    expect(recorded).toHaveLength(1);
    expect(recorded[0]).toMatch(/Each child in a list should have a unique "key" prop/i);
  });
});
