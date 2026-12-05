// @vitest-environment node
import { describe, expect, it, vi } from "vitest";
import type { StorageAdapter } from "../types/storage";
import { readDocCommentsWidth, writeDocCommentsWidth, DOC_COMMENTS_DEFAULT_WIDTH } from "./comments-width";

function storage() {
  const entries = new Map<string, string>();
  const adapter: StorageAdapter = {
    getItem: (key) => entries.get(key) ?? null,
    setItem: (key, value) => { entries.set(key, value); },
    removeItem: (key) => { entries.delete(key); },
  };
  return { entries, adapter };
}

describe("comment width on this device", () => {
  it("remembers each user independently without a document or workspace key", () => {
    const { adapter } = storage();
    writeDocCommentsWidth("reader-a", 640, adapter);
    writeDocCommentsWidth("reader-b", 380, adapter);
    expect(readDocCommentsWidth("reader-a", adapter)).toBe(640);
    expect(readDocCommentsWidth("reader-b", adapter)).toBe(380);
    expect(readDocCommentsWidth("reader-c", adapter)).toBe(DOC_COMMENTS_DEFAULT_WIDTH);
  });

  it.each(["null", '"600"', "{}", "[]", "broken", "1e999", "359", "721"])(
    "uses the default for invalid saved data %s", (raw) => {
      const { entries, adapter } = storage();
      writeDocCommentsWidth("reader", 600, adapter);
      entries.set([...entries.keys()][0]!, raw);
      expect(readDocCommentsWidth("reader", adapter)).toBe(DOC_COMMENTS_DEFAULT_WIDTH);
      expect([...entries.values()]).toEqual([raw]);
    },
  );

  it("only stores finite, bounded pixel widths", () => {
    const { adapter } = storage();
    writeDocCommentsWidth("reader", 10000, adapter);
    expect(readDocCommentsWidth("reader", adapter)).toBe(720);
    writeDocCommentsWidth("reader", Number.NaN, adapter);
    expect(readDocCommentsWidth("reader", adapter)).toBe(720);
    writeDocCommentsWidth("reader", 0, adapter);
    expect(readDocCommentsWidth("reader", adapter)).toBe(360);
    writeDocCommentsWidth("reader", 500.8, adapter);
    expect(readDocCommentsWidth("reader", adapter)).toBe(501);
  });

  it("does not access storage for an unknown user", () => {
    const { adapter } = storage();
    const get = vi.spyOn(adapter, "getItem");
    const set = vi.spyOn(adapter, "setItem");
    expect(readDocCommentsWidth(null, adapter)).toBe(DOC_COMMENTS_DEFAULT_WIDTH);
    writeDocCommentsWidth(null, 600, adapter);
    expect(get).not.toHaveBeenCalled();
    expect(set).not.toHaveBeenCalled();
  });

  it("works during SSR and when storage access is refused", () => {
    expect(readDocCommentsWidth("reader")).toBe(DOC_COMMENTS_DEFAULT_WIDTH);
    expect(() => writeDocCommentsWidth("reader", 600)).not.toThrow();
    const adapter: StorageAdapter = {
      getItem: () => { throw new Error("storage denied"); },
      setItem: () => { throw new Error("storage full"); },
      removeItem: () => {},
    };
    expect(readDocCommentsWidth("reader", adapter)).toBe(DOC_COMMENTS_DEFAULT_WIDTH);
    expect(() => writeDocCommentsWidth("reader", 600, adapter)).not.toThrow();
  });
});
