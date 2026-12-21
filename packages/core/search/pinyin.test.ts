// @vitest-environment node
import { describe, expect, it } from "vitest";
import { clearPinyinCacheForTest, matchesPinyin } from "./pinyin";

describe("matchesPinyin", () => {
  it("matches full pinyin, initials, partial prefixes, and hybrid forms", () => {
    clearPinyinCacheForTest();
    expect(matchesPinyin("李云龙", "liyunlong")).toBe(true);
    expect(matchesPinyin("李云龙", "lyl")).toBe(true);
    expect(matchesPinyin("李云龙", "liyu")).toBe(true);
    expect(matchesPinyin("李云龙", "liyl")).toBe(true);
    expect(matchesPinyin("吕布", "lvbu")).toBe(true);
    expect(matchesPinyin("张大彪", "z")).toBe(true);
  });

  it("matches multi-char pinyin from interior Chinese syllable boundaries", () => {
    expect(matchesPinyin("优化搜索性能", "sousuo")).toBe(true);
    expect(matchesPinyin("优化搜索性能", "ssxn")).toBe(true);
    expect(matchesPinyin("优化搜索性能", "yhss")).toBe(true);
    expect(matchesPinyin("本地搜索索引架构设计", "suoyin")).toBe(true);
    // 1-char query stays anchored to the beginning so long Chinese titles don't match every letter.
    expect(matchesPinyin("优化搜索性能", "s")).toBe(false);
    expect(matchesPinyin("优化搜索性能", "y")).toBe(true);
  });

  it("exits fast on non-ASCII / numeric queries and non-Chinese targets", () => {
    expect(matchesPinyin("优化搜索性能", "搜索")).toBe(false);
    expect(matchesPinyin("优化搜索性能", "11685")).toBe(false);
    expect(matchesPinyin("Search Engine", "search")).toBe(false);
    expect(matchesPinyin("李云龙", "")).toBe(true);
  });

  it("avoids exponential backtracking on repeated Chinese characters", () => {
    const longRepeated = "一一一一一一一一一一一一一一一一一一一一一一一一一一一一一一一一";
    const start = performance.now();
    expect(matchesPinyin(longRepeated, "yiyiyiyiyiyiyiyiyiyiyiyiyiyix")).toBe(false);
    expect(performance.now() - start).toBeLessThan(20);
  });
});
