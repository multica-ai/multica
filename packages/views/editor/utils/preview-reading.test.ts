import { afterEach, describe, expect, it, vi } from "vitest";
import { readingKey, readPosition, savePosition } from "./preview-reading";

const key = readingKey("one", "a");
const position = { x: 5, y: 45, z: 2, tw: [0, 15] };

afterEach(() => {
  vi.restoreAllMocks();
  window.sessionStorage.clear();
});

describe("preview reading storage", () => {
  it("isolates workspaces and files and expires after twelve hours", () => {
    const now = vi.spyOn(Date, "now").mockReturnValue(100);
    savePosition(key, position);
    expect(readPosition(key)).toMatchObject(position);
    expect(readPosition(readingKey("two", "a"))).toBeNull();
    expect(readPosition(readingKey(null, "a"))).toBeNull();
    expect(readPosition(readingKey("one", "b"))).toBeNull();
    now.mockReturnValue(100 + 12 * 3600_000);
    expect(readPosition(key)).toBeNull();
  });

  it("rejects malformed records and clamps finite zoom", () => {
    const record = { v: 1, t: Date.now(), ...position };
    for (const change of [
      { v: 2 },
      { t: -1 },
      { x: null },
      { y: -1 },
      { z: "3" },
      { tw: [-1] },
      { tw: Array(9).fill(0) },
    ]) {
      window.sessionStorage.setItem(key, JSON.stringify({ ...record, ...change }));
      expect(readPosition(key)).toBeNull();
    }
    window.sessionStorage.setItem(key, JSON.stringify({ ...record, z: 10 }));
    expect(readPosition(key)?.z).toBe(3);
  });

  it("prunes only preview entries, oldest first", () => {
    const storage = window.sessionStorage;
    storage.setItem("unrelated", "keep");
    storage.setItem(key, "{");
    const now = vi.spyOn(Date, "now");
    for (let i = 0; i <= 50; i++) {
      now.mockReturnValue(i);
      savePosition(readingKey("one", String(i)), position);
    }
    expect(storage.length).toBe(51);
    expect(storage.getItem("unrelated")).toBe("keep");
    expect(storage.getItem(key)).toBeNull();
    expect(readPosition(readingKey("one", "0"))).toBeNull();
    expect(readPosition(readingKey("one", "1"))).toMatchObject(position);
  });

  it("tolerates quota and access errors", () => {
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("full");
    });
    savePosition(key, position);
    vi.spyOn(window, "sessionStorage", "get").mockImplementation(() => {
      throw new Error("disabled");
    });
    expect(readPosition(key)).toBeNull();
    savePosition(key, position);
  });
});
