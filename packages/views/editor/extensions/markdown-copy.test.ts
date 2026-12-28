import { afterEach, describe, expect, it } from "vitest";
import { Editor } from "@tiptap/core";
import { NodeSelection, TextSelection } from "@tiptap/pm/state";
import { createEditorExtensions } from ".";

const editors: Editor[] = [];

afterEach(() => {
  for (const editor of editors.splice(0)) editor.destroy();
  document.body.innerHTML = "";
});

function mountEditor(markdown: string): Editor {
  const element = document.createElement("div");
  document.body.appendChild(element);
  const editor = new Editor({
    element,
    content: markdown,
    contentType: "markdown",
    extensions: createEditorExtensions({
      placeholder: "",
      disableMentions: true,
      enableSlashCommands: false,
      onUploadFileRef: { current: undefined },
    }),
  });
  editors.push(editor);
  return editor;
}

/** Selects from the start of `from` to the end of `to`, as a mouse drag would. */
function selectText(editor: Editor, from: string, to = from): void {
  let start = -1;
  let end = -1;
  editor.state.doc.descendants((node, pos) => {
    if (!node.isText || !node.text) return;
    const fromAt = node.text.indexOf(from);
    if (start < 0 && fromAt >= 0) start = pos + fromAt;
    const toAt = node.text.indexOf(to);
    if (toAt >= 0) end = pos + toAt + to.length;
  });
  if (start < 0 || end < 0) throw new Error(`Text not found: ${from} … ${to}`);
  editor.view.dispatch(
    editor.state.tr.setSelection(TextSelection.create(editor.state.doc, start, end)),
  );
}

function copiedText(editor: Editor): string {
  return editor.view.serializeForClipboard(editor.state.selection.content()).text;
}

const CODE = "```powershell\nwsl --shutdown\nwsl -l -v\n```";

describe("markdown copy", () => {
  it("copies part of a code block without its fences", () => {
    const editor = mountEditor(CODE);
    selectText(editor, "shutdown");
    expect(copiedText(editor)).toBe("shutdown");
  });

  it("copies every line selected inside a code block without its fences", () => {
    const editor = mountEditor(CODE);
    selectText(editor, "wsl --shutdown", "wsl -l -v");
    expect(copiedText(editor)).toBe("wsl --shutdown\nwsl -l -v");
  });

  it("copies the selected characters exactly, trailing newline included", () => {
    const editor = mountEditor(CODE);
    selectText(editor, "wsl --shutdown\n");
    expect(copiedText(editor)).toBe("wsl --shutdown\n");
  });

  it("copies code nested in a list or quote without the outer markers", () => {
    const list = mountEditor("- item\n\n  ```sh\n  echo one\n  echo two\n  ```");
    selectText(list, "echo two");
    expect(copiedText(list)).toBe("echo two");

    const quote = mountEditor("> ```sh\n> echo one\n> echo two\n> ```");
    selectText(quote, "echo two");
    expect(copiedText(quote)).toBe("echo two");
  });

  it("keeps the fences when the selection reaches outside the code block", () => {
    const editor = mountEditor(`Before\n\n${CODE}`);
    selectText(editor, "Before", "wsl --shutdown");
    expect(copiedText(editor)).toBe("Before\n\n```powershell\nwsl --shutdown\n```");
  });

  it("keeps the fences when the code block is selected as a whole", () => {
    const editor = mountEditor(CODE);
    editor.view.dispatch(
      editor.state.tr.setSelection(NodeSelection.create(editor.state.doc, 0)),
    );
    expect(copiedText(editor)).toBe(CODE);

    editor.commands.selectAll();
    expect(copiedText(editor)).toBe(CODE);
  });

  it("keeps Markdown for selections in other blocks", () => {
    const editor = mountEditor("## Title\n\nSome **bold** text");
    selectText(editor, "Title");
    expect(copiedText(editor)).toBe("## Title");
    selectText(editor, "bold");
    expect(copiedText(editor)).toBe("**bold**");
  });
});
