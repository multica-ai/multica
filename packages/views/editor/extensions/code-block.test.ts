import { afterEach, describe, expect, it, vi } from "vitest";
import { Editor } from "@tiptap/core";
import type { DecorationSet } from "@tiptap/pm/view";
import { createEditorExtensions } from ".";
import { preprocessMarkdown } from "../utils/preprocess";
import StarterKit from "@tiptap/starter-kit";
import { Markdown } from "@tiptap/markdown";
import { codeLowlight } from "../syntax-highlight";
import { CodeBlockExtension } from "./code-block";
import {
  MARKDOWN_CHUNK_THRESHOLD,
  parseMarkdownChunked,
  type MarkdownManagerLike,
} from "../utils/parse-markdown-chunked";

const editors: Editor[] = [];

afterEach(() => {
  editors.forEach((editor) => editor.destroy());
  editors.length = 0;
  document.body.innerHTML = "";
});

function load(markdown: string): Editor {
  const element = document.createElement("div");
  document.body.appendChild(element);
  const processed = preprocessMarkdown(markdown, { cdnDomain: "" });
  const chunked = processed.length > MARKDOWN_CHUNK_THRESHOLD;
  const editor = new Editor({
    element,
    extensions: createEditorExtensions({ disableMentions: true }),
    content: chunked ? "" : processed,
    contentType: chunked ? undefined : "markdown",
  });
  if (chunked) {
    const manager = (editor.storage as { markdown: { manager: MarkdownManagerLike } })
      .markdown.manager;
    editor.commands.setContent(parseMarkdownChunked(manager, processed), {
      emitUpdate: false,
    });
  }
  editors.push(editor);
  return editor;
}

function codeTexts(markdown: string): string[] {
  const blocks: string[] = [];
  load(markdown).state.doc.descendants((node) => {
    if (node.type.name === "codeBlock") blocks.push(node.textContent);
  });
  return blocks;
}

function roundTrip(source: string, content: string, language: string | null) {
  const editor = load(source);
  expect(editor.state.doc.child(1).type.name).toBe("codeBlock");
  expect(editor.state.doc.child(1).textContent).toBe(content);
  expect(editor.state.doc.child(1).attrs.language).toBe(language);

  // Editing an unrelated paragraph saves every block in ContentEditor.
  editor.commands.setTextSelection(1);
  editor.commands.insertContent("Edited ");
  const beforeSave = editor.getJSON();
  const saved = editor.getMarkdown();
  const reloaded = load(saved);
  expect(reloaded.getJSON()).toEqual(beforeSave);
  expect(reloaded.getMarkdown()).toBe(saved);
  return saved;
}

describe("code block Markdown save and reload", () => {
  for (const length of [3, 4, 6]) {
    for (const language of ["", "markdown", "typescript", "unknown-language"]) {
      it(`preserves a ${length}-backtick line with language '${language}'`, () => {
        const inner = "`".repeat(length);
        const outer = "`".repeat(length + 1);
        const content = `before\n${inner}\n# still code\n\n<tag> & *literal*\nafter`;
        const source = `Intro\n\n${outer}${language}\n${content}\n${outer}\n\nOutro`;
        const saved = roundTrip(source, content, language || null);
        expect(saved).toContain(`${outer}${language}\n${content}\n${outer}`);
      });
    }
  }

  it.each([
    ["", ""],
    ["javascript", "console.log('hello');"],
    ["", "one `tick` and ``two``"],
    ["text", "first\n\nlast\n"],
  ])("keeps ordinary '%s' blocks unchanged (%j)", (language, content) => {
    const source = `Intro\n\n\`\`\`${language}\n${content}\n\`\`\`\n\nOutro`;
    expect(roundTrip(source, content, language || null)).toBe(`Edited ${source}`);
  });

  it("safely serializes tilde-fenced input containing backtick fences", () => {
    const content = "```js\nconst value = 1;\n```\ntail";
    roundTrip(`Intro\n\n~~~markdown\n${content}\n~~~\n\nOutro`, content, "markdown");
  });

  it("preserves nested fences in a blockquote", () => {
    const source = "Intro\n\n> `````markdown\n> before\n> ````\n> after\n> `````\n\nOutro";
    const editor = load(source);
    const saved = editor.getMarkdown();
    expect(load(saved).getJSON()).toEqual(editor.getJSON());
  });
});

describe("indented fences", () => {
  // CommonMark allows up to three spaces before a fence (#14437).
  it.each([
    ["one space", " "],
    ["two spaces", "  "],
    ["three spaces", "   "],
  ])("keeps a block indented by %s", (_name, indent) => {
    const source = `Intro\n\n${indent}\`\`\`js\n${indent}a\n${indent}  b\n${indent}\`\`\`\n\nOutro`;
    const saved = roundTrip(source, "a\n  b", "js");
    expect(saved).toBe("Edited Intro\n\n```js\na\n  b\n```\n\nOutro");
  });

  it("keeps a tilde-fenced block with an indented fence", () => {
    roundTrip("Intro\n\n  ~~~js\na\n  b\n  ~~~\n\nOutro", "a\n  b", "js");
  });

  it.each([
    ["a list item", "- item\n\n    ```\n    code\n    ```"],
    ["a blockquote", ">   ```\n>   code\n>   ```"],
  ])("keeps a block indented further inside %s", (_name, source) => {
    expect(codeTexts(source)).toEqual(["code"]);
  });
});

// Covers patches/@tiptap__extension-list@3.31.3.patch: keep these passing when
// upgrading Tiptap. Upstream strips the full marker width since 3.35, but still
// trims the indentation of an item's first block.
describe("code in ordered list items", () => {
  const content = "if x:\n    print(1)\n\nprint(2)";
  const block = (indent: number, fence = "```") =>
    [`${fence}py`, ...content.split("\n"), fence]
      .map((line) => (line ? " ".repeat(indent) + line : line))
      .join("\n");

  it.each([
    ["1.", `1. item\n\n${block(3)}`],
    ["1. with a wider indent", `1. item\n\n${block(4)}`],
    ["1. without a blank line", `1. item\n${block(3)}`],
    ["1. with tildes", `1. item\n\n${block(3, "~~~")}`],
    ["1. after another paragraph", `1. item\n\n   more\n\n${block(3)}`],
    ["10.", `10. item\n\n${block(4)}`],
    ["10. with a narrower indent", `10. item\n\n${block(3)}`],
    ["a.", `a. item\n\n${block(3)}`],
    ["viii.", `viii. item\n\n${block(6)}`],
    ["1. in a bullet", `- item\n  1. nested\n\n${block(5)}`],
    ["1. around a bullet", `1. item\n   - nested\n\n${block(5)}`],
  ])("keeps the code's own indentation across saves under %s", (_name, source) => {
    let markdown = source;
    for (let save = 0; save < 3; save += 1) {
      expect(codeTexts(markdown)).toEqual([content]);
      markdown = load(markdown).getMarkdown();
    }
  });

  it.each(["```", "~~~"])("keeps a literal %s line that is indented inside the code", (fence) => {
    const literal = `before\n    ${fence}\nafter`;
    let markdown = `1. demo\n\n   text\n\n   ${fence}md\n   before\n       ${fence}\n   after\n   ${fence}`;
    for (let save = 0; save < 3; save += 1) {
      expect(codeTexts(markdown)).toEqual([literal]);
      markdown = load(markdown).getMarkdown();
    }
  });

  it.each([
    ["a task list", "1. item\n   - [ ] nested\n   more", ["item", "nested", "more"]],
    ["a shallower list", "1. item\n\n   1. nested\n\n      more\n\n   - [ ] task\n\n     last", ["item", "nested", "more", "task", "last"]],
  ])("keeps the text after %s", (_name, source, texts) => {
    const found: string[] = [];
    load(source).state.doc.descendants((node) => {
      if (node.isTextblock && node.textContent) found.push(node.textContent.trim());
    });
    expect(found).toEqual(texts);
  });

  it("leaves the text after the list alone", () => {
    const editor = load("1. item\n\n   ```\n   code\n   ```\n\nafter\n\n  ```\n  last\n  ```");
    expect(editor.state.doc.child(1).textContent).toBe("after");
    expect(editor.state.doc.child(2).textContent).toBe("last");
  });
});

describe("fence info string beyond the language", () => {
  // The language is the info string's first word; the rest (a title, line
  // marks) is metadata the editor keeps and writes back unchanged (#10255).
  it.each([
    ['mermaid title="Request flow"', "mermaid", 'title="Request flow"'],
    ["ts title='client.ts' {1,3}", "ts", "title='client.ts' {1,3}"],
    ["html title=Report", "html", "title=Report"],
  ])("splits %j into language and metadata, and saves it verbatim", (info, language, meta) => {
    const content = "graph LR\n  A --> B";
    const source = `Intro\n\n\`\`\`${info}\n${content}\n\`\`\`\n\nOutro`;
    const saved = roundTrip(source, content, language);
    expect(load(source).state.doc.child(1).attrs.meta).toBe(meta);
    expect(saved).toBe(`Edited ${source}`);
  });

  it("has no metadata for a bare language", () => {
    const editor = load("Intro\n\n```ts\nconst a = 1;\n```\n\nOutro");
    expect(editor.state.doc.child(1).attrs.meta).toBeNull();
  });

  it("keeps the metadata through the HTML clipboard path", () => {
    const editor = load('Intro\n\n```mermaid title="Request flow"\ngraph LR\n```\n\nOutro');
    const html = editor.getHTML();
    const pasted = load("");
    pasted.commands.setContent(html);
    const block = pasted.state.doc.child(1);
    expect(block.attrs.language).toBe("mermaid");
    expect(block.attrs.meta).toBe('title="Request flow"');
  });
});

describe("production preprocessing and large-document loading", () => {
  it("keeps a URL literal after serialization grows the outer fence", () => {
    const content = "https://example.com\nconst ticks = '`````';";
    const source = `Intro\n\n\`\`\`javascript\n${content}\n\`\`\`\n\nOutro`;
    roundTrip(source, content, "javascript");
  });

  it("keeps URLs literal between nested fences on initial load", () => {
    const content = "```\nhttps://example.com\n```\nafter";
    const source = `Intro\n\n\`\`\`\`markdown\n${content}\n\`\`\`\`\n\nOutro`;
    roundTrip(source, content, "markdown");
  });

  it.each(["```", "~~~", "````javascript"])(
    "does not split a large code block at an inner %s line",
    (inner) => {
      const content = `${"x".repeat(4_100)}\n${inner}\n\n# still literal\n${"y".repeat(4_100)}`;
      const source = `Intro\n\n\`\`\`\`markdown\n${content}\n\`\`\`\`\n\nOutro`;
      expect(source.length).toBeGreaterThan(MARKDOWN_CHUNK_THRESHOLD);
      roundTrip(source, content, "markdown");
    },
  );
});

describe("large documents with code inside list items", () => {
  const filler = Array.from({ length: 60 }, (_, i) => `${i} ${"x".repeat(95)}`).join("\n\n");

  it.each([
    ["bullet", "- ", "bulletList"],
    ["ordered", "1. ", "orderedList"],
    ["two-digit ordered", "10. ", "orderedList"],
  ])("keeps every block of a long %s item in the list", (_name, marker, type) => {
    const indent = " ".repeat(marker.length);
    const code = (text: string) => `${indent}\`\`\`\n${indent}${text}\n${indent}\`\`\``;
    // The item's first line alone fills a chunk, so the blank line right
    // before its first code block is where the next cut would fall.
    const list = [`${marker}${"y".repeat(4_100)}`, code("one"), `${indent}between`, code("two")].join("\n\n");
    const source = `${list}\n\n${filler}`;
    expect(source.length).toBeGreaterThan(MARKDOWN_CHUNK_THRESHOLD);

    const { doc } = load(source).state;
    expect(doc.child(0).type.name).toBe(type);
    expect(doc.child(0).toJSON()).toEqual(load(list).state.doc.child(0).toJSON());
    expect(codeTexts(source)).toEqual(["one", "two"]);
    expect(codeTexts(load(load(source).getMarkdown()).getMarkdown())).toEqual(["one", "two"]);
    expect(doc.child(1).type.name).toBe("paragraph");
    expect(doc.child(1).textContent).toMatch(/^0 x/);
  });
});

describe("syntax highlighting", () => {
  const markdown = "Intro\n\n```ts\nconst a = 1;\n```\n\n```ts\nlet b = 2;\n```";
  const highlightPlugins = (editor: Editor) =>
    editor.state.plugins.filter((p) => /^(lowlight|codeHighlight)\$/.test((p as unknown as { key: string }).key));
  const highlighted = (editor: Editor) =>
    (highlightPlugins(editor)[0]!.getState(editor.state) as DecorationSet)
      .find()
      .filter((d) => (d as unknown as { type: { attrs: { class: string } } }).type.attrs.class === "hljs-keyword")
      .map((d) => editor.state.doc.textBetween(d.from, d.to));

  it("highlights each code block", () => {
    const editor = load(markdown);
    expect(highlighted(editor)).toEqual(["const", "let"]);
    expect(highlightPlugins(editor)).toHaveLength(1);
  });

  it("highlights again only the code block that changed", () => {
    const highlight = vi.fn(codeLowlight.highlight);
    const element = document.createElement("div");
    document.body.appendChild(element);
    const editor = new Editor({
      element,
      extensions: [StarterKit.configure({ codeBlock: false }), CodeBlockExtension.configure({ lowlight: { ...codeLowlight, highlight } }), Markdown],
      content: markdown,
      contentType: "markdown",
    });
    editors.push(editor);
    expect(highlight).toHaveBeenCalledTimes(2);
    editor.commands.insertContentAt(2, "x");
    expect(highlight).toHaveBeenCalledTimes(2);
    let second = 0;
    editor.state.doc.descendants((node, pos) => {
      if (node.type.name === "codeBlock") second = pos;
    });
    editor.commands.insertContentAt(second + 1, "var c;\n");
    expect(highlight).toHaveBeenCalledTimes(3);
    expect(highlighted(editor)).toEqual(["const", "var", "let"]);
  });
});
