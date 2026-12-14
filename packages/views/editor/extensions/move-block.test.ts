import { afterEach, describe, expect, it } from "vitest";
import { Editor } from "@tiptap/core";
import { createEditorExtensions } from "./index";
import { moveBlock } from "./move-block";

let editors: Editor[] = [];

function createTestEditor(markdown: string) {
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
  editor.commands.setContent(markdown, { contentType: "markdown" });
  editors.push(editor);
  return editor;
}

afterEach(() => {
  for (const editor of editors) editor.destroy();
  editors = [];
  document.body.innerHTML = "";
});

describe("moveBlock (keyboard block reordering)", () => {
  it("moves top-level blocks up and down while preserving caret position", () => {
    const editor = createTestEditor("Alpha\n\nBeta\n\nGamma");
    // Find "Beta" text offset
    const betaIndex = editor.state.doc.textBetween(0, editor.state.doc.content.size, "\n").indexOf("Beta");
    expect(betaIndex).toBeGreaterThan(0);

    // Place caret inside "Beta" after "Be"
    let betaPos = 0;
    editor.state.doc.descendants((node, pos) => {
      if (node.isText && node.text === "Beta") {
        betaPos = pos + 2;
        return false;
      }
      return true;
    });
    editor.commands.setTextSelection(betaPos);

    expect(moveBlock(editor, -1)).toBe(true);
    expect(editor.getMarkdown().trim()).toBe("Beta\n\nAlpha\n\nGamma");
    // Caret should still sit right after "Be" in "Beta"
    expect(editor.state.doc.textBetween(editor.state.selection.from - 2, editor.state.selection.from + 2)).toBe("Beta");

    // Boundary no-op at the top
    expect(moveBlock(editor, -1)).toBe(true);
    expect(editor.getMarkdown().trim()).toBe("Beta\n\nAlpha\n\nGamma");

    // Move back down twice
    expect(moveBlock(editor, 1)).toBe(true);
    expect(moveBlock(editor, 1)).toBe(true);
    expect(editor.getMarkdown().trim()).toBe("Alpha\n\nGamma\n\nBeta");
  });

  it("moves individual list items within their list without breaking sibling items", () => {
    const editor = createTestEditor("- First\n- Second\n- Third");
    let secondPos = 0;
    editor.state.doc.descendants((node, pos) => {
      if (node.isText && node.text === "Second") {
        secondPos = pos + 1;
        return false;
      }
      return true;
    });
    editor.commands.setTextSelection(secondPos);

    expect(moveBlock(editor, -1)).toBe(true);
    expect(editor.getMarkdown().trim()).toBe("- Second\n- First\n- Third");

    expect(moveBlock(editor, 1)).toBe(true);
    expect(editor.getMarkdown().trim()).toBe("- First\n- Second\n- Third");
  });

  it("moves callout blocks cleanly as a unit", () => {
    const editor = createTestEditor("Intro\n\n> [!NOTE]\n> Important note\n\nOutro");
    let notePos = 0;
    editor.state.doc.descendants((node, pos) => {
      if (node.isText && node.text === "Important note") {
        notePos = pos + 1;
        return false;
      }
      return true;
    });
    editor.commands.setTextSelection(notePos);

    expect(moveBlock(editor, -1)).toBe(true);
    expect(editor.getMarkdown().trim()).toBe("> [!NOTE]\n> Important note\n\nIntro\n\nOutro");
  });
});
