import { afterEach, describe, expect, it, vi } from "vitest";
import { render, screen, fireEvent } from "@testing-library/react";
import { Editor } from "@tiptap/core";
import { MarkdownManager } from "@tiptap/markdown";
import { createEditorExtensions } from "./index";
import { createDocumentCodec } from "../schema/codec";
import {
  createMarkdownSchemaExtensions,
  createMarkedInstance,
  MARKDOWN_OPTIONS,
} from "../schema";
import { parseMarkdownChunked } from "../utils/parse-markdown-chunked";
import { ReadonlyContent } from "../readonly-content";

vi.mock("@multica/core/config", () => ({
  useConfigStore: (selector: (state: { cdnDomain: string }) => unknown) =>
    selector({ cdnDomain: "" }),
  configStore: { getState: () => ({ cdnDomain: "" }) },
}));

vi.mock("../../issues/hooks", () => ({
  useResolveIssueIdentifier: () => null,
}));

vi.mock("../../navigation", () => ({
  useNavigation: () => ({ push: vi.fn(), openInNewTab: vi.fn() }),
  useOptionalNavigation: () => ({ push: vi.fn(), openInNewTab: vi.fn() }),
  resolveClickIntent: () => "push",
  useAppOrigin: () => null,
  AppLink: ({ href, children }: { href: string; children: React.ReactNode }) => (
    <a href={href}>{children}</a>
  ),
}));

vi.mock("@multica/core/paths", () => ({
  useWorkspaceSlug: () => "test",
}));

vi.mock("../../i18n", async () => {
  const editor = (await import("../../locales/en/editor.json")).default;
  return {
    useT: () => ({
      t: (select: (bundle: typeof editor) => string) => select(editor),
    }),
  };
});

let editors: Editor[] = [];

function createTestEditor(markdown = "") {
  const element = document.createElement("div");
  document.body.appendChild(element);
  const editor = new Editor({
    element,
    extensions: createEditorExtensions({
      placeholder: "",
      enableSlashCommands: false,
      onUploadFileRef: { current: undefined },
    }),
  });
  if (markdown) {
    editor.commands.setContent(markdown, { contentType: "markdown" });
  }
  editors.push(editor);
  return editor;
}

afterEach(() => {
  for (const editor of editors) editor.destroy();
  editors = [];
  document.body.innerHTML = "";
});

describe("Callout Markdown codec & behavior", () => {
  const codec = createDocumentCodec();

  it.each(["NOTE", "IMPORTANT", "TIP", "WARNING", "CAUTION"] as const)(
    "round-trips > [!%s] through codec, Y.Doc, and editor",
    (marker) => {
      const md = `> [!${marker}]\n> First line with **bold** and \`code\`.\n>\n> Second paragraph.`;
      expect(codec.ydocToMarkdown(codec.createYDoc(md))).toBe(md);

      const editor = createTestEditor(md);
      const callout = editor.getJSON().content?.find((n) => n.type === "callout");
      expect(callout?.attrs?.tone).toBe(marker.toLowerCase());
      expect(editor.getMarkdown().trim()).toBe(md);
    },
  );

  it("leaves regular blockquotes untouched", () => {
    const md = "> Plain quoted sentence.";
    const editor = createTestEditor(md);
    expect(editor.getJSON().content?.[0]?.type).toBe("blockquote");
    expect(editor.getMarkdown().trim()).toBe(md);
  });

  it("renders GFM alerts as soft-tinted callouts in ReadonlyContent and strips scripts", () => {
    const md = "> [!WARNING]\n> Careful with **migrations**.\n>\n> <script>alert(1)</script>";
    const { container } = render(<ReadonlyContent content={md} />);
    const callout = container.querySelector('[data-type="callout"]');
    expect(callout).not.toBeNull();
    expect(callout?.getAttribute("data-tone")).toBe("warning");
    expect(callout?.textContent).toContain("Careful with migrations.");
    expect(container.querySelector("script")).toBeNull();
  });

  it("keeps inline alert markers (> [!NOTE] text) as plain blockquotes in both editor and ReadonlyContent", () => {
    for (const md of ["> [!NOTE] inline text", "> [!NOTE]foo"]) {
      const editor = createTestEditor(md);
      expect(editor.getJSON().content?.[0]?.type).toBe("blockquote");

      const { container } = render(<ReadonlyContent content={md} />);
      expect(container.querySelector('[data-type="callout"]')).toBeNull();
      expect(container.querySelector("blockquote")).not.toBeNull();
    }
  });
});

describe("Toggle Markdown codec & behavior", () => {
  const codec = createDocumentCodec();

  it("round-trips <details>/<summary> with rich inner Markdown through Y.Doc and editor", () => {
    const md = [
      "<details>",
      "<summary>Migration checklist</summary>",
      "",
      "1. Backup database",
      "2. Run `make db-migrate`",
      "",
      "</details>",
    ].join("\n");

    expect(codec.ydocToMarkdown(codec.createYDoc(md))).toBe(md);

    const editor = createTestEditor(md);
    const toggle = editor.getJSON().content?.find((n) => n.type === "toggle");
    expect(toggle?.attrs?.defaultOpen).toBe(false);
    expect(editor.getMarkdown().trim()).toBe(md);
  });

  it("preserves explicit <details open> and supports nested toggles", () => {
    const md = [
      "<details open>",
      "<summary>Outer</summary>",
      "",
      "<details>",
      "<summary>Inner</summary>",
      "",
      "Nested body",
      "",
      "</details>",
      "",
      "</details>",
    ].join("\n");

    expect(codec.ydocToMarkdown(codec.createYDoc(md))).toBe(md);
  });

  it("does not split inside <details> during chunked markdown parsing", () => {
    const manager = new MarkdownManager({
      ...MARKDOWN_OPTIONS,
      marked: createMarkedInstance(),
      extensions: createMarkdownSchemaExtensions(),
    });
    const filler = "a".repeat(120);
    const md = [
      "<details>",
      "<summary>Long block</summary>",
      "",
      filler,
      "",
      filler,
      "",
      "</details>",
    ].join("\n");

    // Force tiny chunk size so blank lines inside `<details>` would split without tracking.
    const doc = parseMarkdownChunked(manager, md, 40);
    expect(doc.content?.length).toBe(1);
    expect(doc.content?.[0]?.type).toBe("toggle");
  });

  it("renders <details>/<summary> with frameless disclosure markup in ReadonlyContent", () => {
    const md = "<details>\n<summary>Inspect logs</summary>\n\nLine one\n\n</details>";
    const { container } = render(<ReadonlyContent content={md} />);
    const details = container.querySelector("details.toggle-readonly");
    expect(details).not.toBeNull();
    expect(details?.querySelector("summary.toggle-readonly-summary")?.textContent).toContain("Inspect logs");
    expect(details?.querySelector(".toggle-readonly-body")?.textContent).toContain("Line one");
  });

  it("inserts a toggle via command and unwraps cleanly on Backspace at summary start", () => {
    const editor = createTestEditor();
    editor.commands.insertToggle();
    editor.commands.insertContent("Summary title");
    expect(editor.getJSON().content?.[0]?.type).toBe("toggle");

    // Place caret at start of toggleSummary and dispatch Backspace shortcut.
    const summaryStart = 2;
    editor.commands.setTextSelection(summaryStart);
    fireEvent.keyDown(editor.view.dom, { key: "Backspace" });
    expect(editor.getJSON().content?.[0]?.type).toBe("paragraph");
    expect(editor.getText()).toContain("Summary title");
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("places caret inside toggleSummary and aligns open meta when inserted in non-empty paragraphs or nested containers", () => {
    // 1. Non-empty paragraph insertion
    const editor = createTestEditor("Intro text");
    editor.commands.focus("end");
    let openMeta: unknown = null;
    editor.on("transaction", ({ transaction }) => {
      const meta = transaction.getMeta("multica:toggleOpenPos");
      if (meta !== undefined) openMeta = meta;
    });
    editor.commands.insertToggle();

    expect(editor.state.selection.$from.parent.type.name).toBe("toggleSummary");
    let actualTogglePos: number | null = null;
    editor.state.doc.descendants((node, pos) => {
      if (node.type.name === "toggle") {
        actualTogglePos = pos;
        return false;
      }
      return true;
    });
    expect(actualTogglePos).not.toBeNull();
    expect(openMeta).toBe(actualTogglePos);

    // 2. Empty paragraph inside a callout should be replaced in place without stray empty paragraphs
    const nested = createTestEditor();
    nested.commands.setContent({
      type: "doc",
      content: [
        {
          type: "callout",
          attrs: { tone: "note" },
          content: [
            { type: "paragraph", content: [{ type: "text", text: "First line" }] },
            { type: "paragraph" },
          ],
        },
      ],
    });
    // Place caret inside the empty second paragraph inside the callout
    let emptyParaPos = 0;
    nested.state.doc.descendants((node, pos) => {
      if (emptyParaPos !== 0) return false;
      if (node.type.name === "paragraph" && node.content.size === 0) {
        emptyParaPos = pos + 1;
        return false;
      }
      return true;
    });
    nested.commands.setTextSelection(emptyParaPos);
    let nestedOpenMeta: unknown = null;
    nested.on("transaction", ({ transaction }) => {
      const meta = transaction.getMeta("multica:toggleOpenPos");
      if (meta !== undefined) nestedOpenMeta = meta;
    });
    nested.commands.insertToggle();

    const calloutChildren = nested.getJSON().content?.[0]?.content ?? [];
    expect(calloutChildren.map((n) => n.type)).toEqual(["paragraph", "toggle"]);
    expect(nested.state.selection.$from.parent.type.name).toBe("toggleSummary");
    let nestedTogglePos: number | null = null;
    nested.state.doc.descendants((node, pos) => {
      if (node.type.name === "toggle") {
        nestedTogglePos = pos;
        return false;
      }
      return true;
    });
    expect(nestedOpenMeta).toBe(nestedTogglePos);
  });
});
