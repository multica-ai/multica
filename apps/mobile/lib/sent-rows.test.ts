import { describe, expect, it } from "vitest";
import { keepRowKey, rowKey } from "./row-keys";
import { newlySent } from "./sent-rows";

describe("newlySent", () => {
  it("picks the row this device has just sent", () => {
    expect(newlySent(new Set(["a"]), ["a", "optimistic-1"])).toBe(
      "optimistic-1",
    );
  });

  it("ignores rows from others and rows already seen", () => {
    expect(newlySent(new Set(["optimistic-1"]), ["optimistic-1", "b"])).toBe(
      null,
    );
  });
});

describe("rowKey", () => {
  it("keeps the local key once the row is saved", () => {
    keepRowKey("saved", "optimistic-2");
    keepRowKey("renamed", "saved");
    expect(rowKey("saved")).toBe("optimistic-2");
    expect(rowKey("renamed")).toBe("optimistic-2");
    expect(rowKey("other")).toBe("other");
  });
});
