import { describe, expect, it } from "vitest";
import {
  estimateCommentMetrics,
  looksLikeLongComment,
} from "./comment-body-metrics";

describe("looksLikeLongComment", () => {
  it("returns false for empty or short comments", () => {
    expect(looksLikeLongComment("")).toBe(false);
    expect(looksLikeLongComment("Looks good to me!")).toBe(false);
    expect(looksLikeLongComment("Line 1\nLine 2\nLine 3")).toBe(false);
  });

  it("returns true when character length exceeds 2400", () => {
    expect(looksLikeLongComment("a".repeat(2400))).toBe(false);
    expect(looksLikeLongComment("a".repeat(2401))).toBe(true);
  });

  it("returns true when line count exceeds 42", () => {
    expect(looksLikeLongComment(Array.from({ length: 42 }, (_, i) => `- item ${i}`).join("\n"))).toBe(false);
    expect(looksLikeLongComment(Array.from({ length: 44 }, (_, i) => `- item ${i}`).join("\n"))).toBe(true);
  });
});

describe("estimateCommentMetrics", () => {
  it("omits approx count when content has fewer than 200 units (e.g. image-heavy)", () => {
    const md = "![chart](https://example.com/chart.png)\n\nShort caption only.";
    const metrics = estimateCommentMetrics(md);
    expect(metrics.count).toBeGreaterThan(0);
    expect(metrics.roundedCount).toBe(0);
    expect(metrics.readingMinutes).toBe(1);
  });

  it("counts CJK characters and rounds to the nearest 100", () => {
    const md = "## 结论\n\n" + "测试内容分析报告".repeat(32); // 2 + 256 = 258 CJK chars
    const metrics = estimateCommentMetrics(md);
    expect(metrics.isCjkDominant).toBe(true);
    expect(metrics.count).toBe(258);
    expect(metrics.roundedCount).toBe(300);
    expect(metrics.readingMinutes).toBe(1);
  });

  it("counts Latin words, strips URLs/images/markdown syntax, and estimates reading time", () => {
    const md =
      "## Overview\n\n" +
      "[Link label](https://example.com/very/long/url/that/should/not/count) " +
      "![alt](https://example.com/a.png) " +
      Array.from({ length: 440 }, () => "word").join(" ");
    const metrics = estimateCommentMetrics(md);
    expect(metrics.isCjkDominant).toBe(false);
    expect(metrics.count).toBe(443); // Overview + Link + label + 440 words
    expect(metrics.roundedCount).toBe(400);
    expect(metrics.readingMinutes).toBe(2);
  });

  it("handles empty markdown cleanly", () => {
    expect(estimateCommentMetrics("   ")).toEqual({
      count: 0,
      roundedCount: 0,
      isCjkDominant: false,
      readingMinutes: 0,
    });
  });
});
