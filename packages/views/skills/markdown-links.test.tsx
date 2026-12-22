// @vitest-environment jsdom

import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { toast } from "sonner";
import { RichContent } from "../rich-content";
import { renderWithI18n } from "../test/i18n";
import { resolveSkillMarkdownLink, SkillMarkdownLinkProvider } from "./markdown-links";

vi.mock("sonner", () => ({ toast: { error: vi.fn(), success: vi.fn() } }));
const copyText = vi.hoisted(() => vi.fn(async (_text: string) => true));
vi.mock("@multica/ui/lib/clipboard", () => ({ copyText }));

const files = new Map([
  ["SKILL.md", "# Main"],
  ["references/current.md", "# Current"],
  ["references/guide.md", "# Guide"],
]);

function renderMarkdown(
  content: string,
  onOpen = vi.fn(),
  currentPath = "SKILL.md",
  onSameFileAnchor?: (anchor: string) => void,
) {
  return renderWithI18n(
    <QueryClientProvider client={new QueryClient()}>
      <SkillMarkdownLinkProvider
        currentPath={currentPath}
        fileMap={files}
        onOpen={onOpen}
        onSameFileAnchor={onSameFileAnchor}
      >
        <div className="overflow-y-auto" style={{ overflowY: "auto" }}>
          <RichContent content={content} />
        </div>
      </SkillMarkdownLinkProvider>
    </QueryClientProvider>,
  );
}

beforeEach(() => vi.clearAllMocks());

describe("resolveSkillMarkdownLink", () => {
  it.each([
    ["references/guide.md", "SKILL.md", { path: "references/guide.md", anchor: undefined }],
    ["./guide.md", "references/current.md", { path: "references/guide.md", anchor: undefined }],
    ["../skill.md", "references/current.md", { path: "SKILL.md", anchor: undefined }],
    ["guide.md#落盘为项目工程规范", "references/current.md", { path: "references/guide.md", anchor: "落盘为项目工程规范" }],
    ["#Deep%20dive", "references/current.md", { path: "references/current.md", anchor: "Deep dive" }],
    ["../../SKILL.md", "references/current.md", "out-of-bounds"],
    ["references/%2F.md", "SKILL.md", "invalid"],
    ["references/%5C.md", "SKILL.md", "invalid"],
    ["references/%00.md", "SKILL.md", "invalid"],
    ["references/%GG.md", "SKILL.md", "invalid"],
    ["guide.md?raw=1", "SKILL.md", "invalid"],
    ["references/", "SKILL.md", "invalid"],
    ["https://example.com/a.md", "SKILL.md", null],
    ["mailto:docs@example.com", "SKILL.md", null],
    ["/acme/issues", "SKILL.md", null],
    ["?q=1", "SKILL.md", null],
    ["", "SKILL.md", null],
  ])("resolves %s from %s", (href, currentPath, expected) => {
    expect(resolveSkillMarkdownLink(href, currentPath)).toEqual(expected);
  });
});

describe("Skill Markdown links", () => {
  it("opens a package file without exposing a navigable URL", () => {
    const onOpen = vi.fn();
    renderMarkdown("[Guide](references/guide.md#中文-标题)", onOpen);
    const link = screen.getByRole("link", { name: "Guide" });
    expect(link).not.toHaveAttribute("href");
    fireEvent.click(link, { ctrlKey: true });
    expect(onOpen).not.toHaveBeenCalled();
    fireEvent.click(link);
    fireEvent.keyDown(link, { key: "Enter" });
    expect(onOpen).toHaveBeenCalledTimes(2);
    expect(onOpen).toHaveBeenCalledWith("references/guide.md", "中文-标题");
  });

  it("expands same-page anchors but opens explicit main-file links", () => {
    const onOpen = vi.fn();
    const onSameFileAnchor = vi.fn();
    renderMarkdown("[Read](SKILL.md)\n\n[Details](#中文-标题)\n\n# 中文 标题", onOpen, "SKILL.md", onSameFileAnchor);
    fireEvent.click(screen.getByRole("link", { name: "Read" }));
    expect(onOpen).toHaveBeenCalledWith("SKILL.md", undefined);
    const scroller = document.querySelector<HTMLElement>(".overflow-y-auto")!;
    const target = screen.getByRole("heading", { name: "中文 标题" });
    scroller.getBoundingClientRect = () => ({ top: 20 }) as DOMRect;
    target.getBoundingClientRect = () => ({ top: 120 }) as DOMRect;
    const scrollTo = vi.fn();
    Object.assign(scroller, { scrollTo });
    const link = screen.getByRole("link", { name: "Details" });
    fireEvent.click(link);
    scroller.scrollTop = 0;
    fireEvent.click(link);
    expect(target).toHaveAttribute("data-heading-slug", "中文-标题");
    expect(target).not.toHaveAttribute("id");
    expect(scrollTo).toHaveBeenCalledTimes(2);
    expect(scrollTo).toHaveBeenLastCalledWith({ top: 100, behavior: "auto" });
    expect(onSameFileAnchor).toHaveBeenCalledTimes(2);
    expect(onOpen).toHaveBeenCalledTimes(1);
  });

  it("opens the collapsed blocks around a heading before measuring it", () => {
    renderMarkdown(
      "[Options](#options)\n\n<details><summary>Outer</summary>\n\n<details><summary>Inner</summary>\n\n## Options\n\n</details>\n\n</details>\n\n<details><summary>Other</summary>\n\ntext\n\n</details>",
    );
    const scroller = document.querySelector<HTMLElement>(".overflow-y-auto")!;
    const target = document.querySelector<HTMLElement>('[data-heading-slug="options"]')!;
    const blocks = [...document.querySelectorAll("details")];
    expect(blocks.map((block) => block.open)).toEqual([false, false, false]);
    scroller.getBoundingClientRect = () => ({ top: 20 }) as DOMRect;
    target.getBoundingClientRect = () => ({ top: blocks[0]!.open && blocks[1]!.open ? 220 : 0 }) as DOMRect;
    const scrollTo = vi.fn();
    Object.assign(scroller, { scrollTo });
    fireEvent.click(screen.getByRole("link", { name: "Options" }));
    expect(blocks.map((block) => block.open)).toEqual([true, true, false]);
    expect(scrollTo).toHaveBeenCalledWith({ top: 200, behavior: "auto" });
  });

  it("shows, copies and opens the authored target from the hover card", async () => {
    const onOpen = vi.fn();
    const windowOpen = vi.spyOn(window, "open").mockReturnValue(null);
    renderMarkdown("[Guide](references/guide.md#options)", onOpen);
    fireEvent.mouseOver(screen.getByRole("link", { name: "Guide" }));
    const target = await screen.findByTitle("references/guide.md#options");
    const card = within(target.closest<HTMLElement>(".link-hover-card")!);
    fireEvent.click(card.getByLabelText("Copy link"));
    await waitFor(() => expect(copyText).toHaveBeenCalledWith("references/guide.md#options"));
    fireEvent.click(card.getByLabelText("Open link"));
    expect(onOpen).toHaveBeenCalledWith("references/guide.md", "options");
    expect(windowOpen).not.toHaveBeenCalled();
    await waitFor(() => expect(screen.queryByTitle("references/guide.md#options")).toBeNull());
    windowOpen.mockRestore();
  });

  it("keeps the target of a missing file copyable", async () => {
    const onOpen = vi.fn();
    renderMarkdown("[Missing](references/missing.md)", onOpen);
    fireEvent.mouseOver(screen.getByRole("link", { name: "Missing" }));
    const target = await screen.findByTitle("references/missing.md");
    const card = within(target.closest<HTMLElement>(".link-hover-card")!);
    fireEvent.click(card.getByLabelText("Open link"));
    expect(toast.error).toHaveBeenCalledTimes(1);
    expect(onOpen).not.toHaveBeenCalled();
  });

  it("reports missing and out-of-bounds files without navigation", () => {
    const onOpen = vi.fn();
    renderMarkdown("[Missing](missing.md)\n\n[Outside](../../SKILL.md)", onOpen, "references/current.md");
    fireEvent.click(screen.getByRole("link", { name: "Missing" }));
    fireEvent.click(screen.getByRole("link", { name: "Outside" }));
    expect(toast.error).toHaveBeenCalledTimes(2);
    expect(onOpen).not.toHaveBeenCalled();
  });
});
