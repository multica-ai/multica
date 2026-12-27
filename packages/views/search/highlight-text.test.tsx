import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { HighlightText } from "./highlight-text";

const marks = (text: string, query: string) => {
  const { container } = render(<HighlightText text={text} query={query} />);
  expect(container.textContent).toBe(text);
  return Array.from(container.querySelectorAll("mark"), (mark) => mark.textContent);
};

describe("HighlightText diacritics", () => {
  it("marks accented text for a plain query", () => {
    expect(marks("Lỗi Đăng Nhập rồi", "dang nhap")).toEqual(["Đăng Nhập"]);
  });

  it("marks plain text for an accented query", () => {
    expect(marks("loi dang nhap", "đăng nhập")).toEqual(["dang nhap"]);
  });

  it("marks letters with strokes for a plain query", () => {
    expect(marks("Łódź Ørsted", "lodz orsted")).toEqual(["Łódź Ørsted"]);
  });

  it("keeps combining marks inside the highlight", () => {
    const word = "nhập".normalize("NFD");
    expect(marks(`${"ở".normalize("NFD")} ${word} x`, "nhap")).toEqual([word]);
  });
});
