// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  clearPinyinCacheForTest,
  getPinyinComputeCountForTest,
  matchesPinyin,
  matchesPinyinForObject,
} from "./pinyin";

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

  it("reuses object-bound pinyin across >4,096 distinct Chinese items with zero recomputes on consecutive queries", () => {
    const docs = Array.from({ length: 5_000 }, (_, i) => ({
      id: `doc-${i}`,
      title: i === 4_999 ? `搜索性能设计文档 ${i}` : `工作区规范目录文档 ${i}`,
    }));

    const before = getPinyinComputeCountForTest();
    // First ASCII query prepares WeakMap entries once per object.
    const firstHits = docs.filter((d) => matchesPinyinForObject(d, d.title, "s"));
    expect(firstHits.some((d) => d.id === "doc-4999")).toBe(true);
    const afterFirst = getPinyinComputeCountForTest();
    expect(afterFirst - before).toBe(5_000);

    // Consecutive keystrokes do zero pinyin() recomputations despite >4,096 unique titles.
    for (const q of ["ss", "ssx", "ssxn"]) {
      const hits = docs.filter((d) => matchesPinyinForObject(d, d.title, q));
      expect(hits.map((d) => d.id)).toEqual(["doc-4999"]);
    }
    expect(getPinyinComputeCountForTest()).toBe(afterFirst);

    // Mutating a title invalidates that single object's WeakMap entry cleanly.
    docs[4_999]!.title = "全新索引架构";
    expect(matchesPinyinForObject(docs[4_999]!, docs[4_999]!.title, "qxsy")).toBe(true);
    expect(getPinyinComputeCountForTest()).toBe(afterFirst + 1);
  });
});
