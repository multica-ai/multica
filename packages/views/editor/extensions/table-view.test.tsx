import { afterEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { EditorContent, useEditor, type Editor } from "@tiptap/react";

const copyText = vi.hoisted(() => vi.fn(async () => true));
vi.mock("@multica/ui/lib/clipboard", () => ({ copyText }));

vi.mock("../../issues/hooks", () => ({
  useResolveIssueIdentifier: () => null,
}));

vi.mock("../../i18n", async () => {
  const editor: Record<string, Record<string, unknown>> = (await import("../../locales/en/editor.json")).default;
  const t = (select: (bundle: unknown) => unknown, values: Record<string, unknown> = {}) => {
    const path: string[] = [];
    const recorder: unknown = new Proxy({}, { get: (_, key: string) => (path.push(key), recorder) });
    select(recorder);
    const [section = "", key = ""] = path;
    const strings = editor[section] ?? {};
    const plural = values.count === 1 ? `${key}_one` : `${key}_other`;
    const template = String(strings[key] ?? strings[plural] ?? "");
    return template.replace(/\{\{(\w+)\}\}/g, (_, name: string) => String(values[name] ?? ""));
  };
  return { useT: () => ({ t }), useTimeAgo: () => "just now" };
});

vi.mock("@multica/core/api", () => ({
  api: { getAttachmentTextContent: vi.fn() },
  PreviewTooLargeError: class extends Error {},
  PreviewUnsupportedError: class extends Error {},
}));

vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({ issueDetail: (id: string) => `/acme/issues/${id}` }),
  useWorkspaceSlug: () => "acme",
}));

vi.mock("../../issues/components/issue-mention-card", () => ({
  IssueMentionCard: ({ issueId, fallbackLabel }: { issueId: string; fallbackLabel?: string }) => (
    <span>{fallbackLabel ?? issueId}</span>
  ),
}));

vi.mock("../../projects/components/project-mention-card", () => ({
  ProjectMentionCard: () => <span />,
}));

vi.mock("../link-hover-card", () => ({
  useLinkHover: () => ({}),
  LinkHoverCard: () => null,
}));

import { createEditorExtensions } from ".";
import { createDocumentCodec } from "../schema/codec";

const TABLE = [
  "| GitHub | Relation | Count |",
  "| --- | --- | --- |",
  "| harness switch | tracks it | 10 |",
  "| agent registry | see `code` | 9 |",
].join("\n");

let current: Editor | null = null;

function TestEditor({ content = TABLE }: { content?: string }) {
  const editor = useEditor({
    extensions: createEditorExtensions({
      placeholder: "",
      disableMentions: true,
      onUploadFileRef: { current: undefined },
    }),
    content,
    contentType: "markdown",
    immediatelyRender: true,
  });
  current = editor;
  return <EditorContent editor={editor} className="rich-text-editor" />;
}

async function renderEditor(content?: string, column = "Relation") {
  const view = render(<TestEditor content={content} />);
  const handle = await screen.findByRole("separator", { name: `Resize ${column} column` });
  const table = view.container.querySelector<HTMLTableElement>(".rich-table table");
  if (!table || !current) throw new Error("table not rendered");
  return { ...view, table, handle, editor: current };
}

// React reports a render error that no boundary catches on the window.
let stopCollecting: (() => void) | null = null;
function collectWindowErrors(): unknown[] {
  const errors: unknown[] = [];
  const onError = (event: ErrorEvent) => errors.push(event.error);
  window.addEventListener("error", onError);
  stopCollecting = () => window.removeEventListener("error", onError);
  return errors;
}

function textPosition(editor: Editor, text: string): number {
  let found = -1;
  editor.state.doc.descendants((node, pos) => {
    if (found < 0 && node.isText && node.text === text) found = pos + 1;
    return found < 0;
  });
  if (found < 0) throw new Error(`no text ${text}`);
  return found;
}

afterEach(() => {
  stopCollecting?.();
  stopCollecting = null;
  current?.destroy();
  current = null;
  window.localStorage.clear();
  copyText.mockClear();
});

describe("editor TableView", () => {
  it("counts the same Markdown toward the live limit in both editors for a wide table", async () => {
    const source = [
      "| Name | Relation |",
      "| --- | --- |",
      `| A | ${"x".repeat(1000)} |`,
      ...Array.from({ length: 65 }, () => "| B | short |"),
    ].join("\n");
    const { editor } = await renderEditor(source, "Name");
    const codec = createDocumentCodec();
    const live = codec.ydocToMarkdown(codec.createYDoc(source));
    expect(source.length).toBeLessThan(65_536);
    expect(live.length).toBeGreaterThan(65_536);
    expect(editor.getMarkdown().trim()).toBe(live);
  });

  it("puts ProseMirror's rows inside the shared table frame", async () => {
    const { table } = await renderEditor();
    expect(table.firstElementChild?.tagName).toBe("COLGROUP");
    expect(table.querySelector<HTMLTableSectionElement>(":scope > tbody")?.rows).toHaveLength(3);
    expect(table.rows[0]?.cells[1]?.tagName).toBe("TH");
  });

  it("resizes columns without editing the document, and keeps widths while typing", async () => {
    const { table, handle, editor } = await renderEditor();
    const before = editor.getMarkdown();

    fireEvent.keyDown(handle, { key: "ArrowRight", shiftKey: true });
    await waitFor(() => expect(table).toHaveAttribute("data-column-widths"));
    expect(table.querySelectorAll("colgroup col")).toHaveLength(3);
    expect(editor.getMarkdown()).toBe(before);

    // Typing changes the table's text, and with it the key its widths are
    // stored under; the widths stay.
    let cellPos = -1;
    editor.state.doc.descendants((node, pos) => {
      if (cellPos < 0 && node.type.name === "paragraph" && node.textContent === "tracks it") cellPos = pos + 1;
    });
    act(() => {
      editor.chain().insertContentAt(cellPos, "now ").run();
    });
    expect(editor.getMarkdown()).toContain("now tracks it");
    expect(table).toHaveAttribute("data-column-widths");
    expect(Object.keys(JSON.parse(window.localStorage.getItem("multica:rich-table-widths") ?? "{}"))).toHaveLength(1);
  });

  it("copies the table's Markdown", async () => {
    await renderEditor();
    await userEvent.click(screen.getByRole("button", { name: "Copy as Markdown" }));
    expect(copyText).toHaveBeenCalledWith(expect.stringContaining("| GitHub"));
    expect(copyText).toHaveBeenCalledWith(expect.stringContaining("`code`"));
  });

  it("inserts rows and columns beside the hovered target", async () => {
    const { table, editor } = await renderEditor();

    fireEvent.pointerMove(table.rows[1]!.cells[1]!, { bubbles: true });
    const rowActions = await screen.findByRole("button", { name: "Row actions 2" });
    await userEvent.click(rowActions);
    await userEvent.click(await screen.findByRole("menuitem", { name: "Insert row below" }));
    await waitFor(() => expect(table.rows).toHaveLength(4));
    expect(Array.from(table.rows, (row) => row.cells[0]?.textContent)).toEqual([
      "GitHub",
      "harness switch",
      "",
      "agent registry",
    ]);

    fireEvent.pointerMove(table.rows[0]!.cells[1]!, { bubbles: true });
    const columnActions = await screen.findByRole("button", { name: "Column actions 2" });
    await userEvent.click(columnActions);
    await userEvent.click(await screen.findByRole("menuitem", { name: "Insert column right" }));
    await waitFor(() => expect(table.rows[0]?.cells).toHaveLength(4));
    expect(Array.from(table.rows[0]!.cells, (cell) => cell.textContent)).toEqual([
      "GitHub",
      "Relation",
      "",
      "Count",
    ]);

    expect(editor.getMarkdown()).toContain("harness switch");
  });

  it("keeps the header row: nothing above it, and it cannot be deleted", async () => {
    const { table, editor } = await renderEditor();

    fireEvent.pointerMove(table.rows[0]!.cells[0]!, { bubbles: true });
    await userEvent.click(await screen.findByRole("button", { name: "Row actions 1" }));
    expect(await screen.findByRole("menuitem", { name: "Insert row above" })).toHaveAttribute("aria-disabled", "true");
    expect(screen.getByRole("menuitem", { name: "Delete row" })).toHaveAttribute("aria-disabled", "true");
    await userEvent.click(screen.getByRole("menuitem", { name: "Insert row below" }));

    await waitFor(() => expect(table.rows).toHaveLength(4));
    expect(Array.from(table.rows, (row) => row.cells[0]?.textContent)).toEqual([
      "GitHub",
      "",
      "harness switch",
      "agent registry",
    ]);
    expect(editor.getMarkdown().trimStart().split("\n")[0]).toMatch(/^\| GitHub\s+\| Relation/);
  });

  it("deletes the last row without a handle left on it", async () => {
    const errors = collectWindowErrors();
    const { table, editor } = await renderEditor();

    fireEvent.pointerMove(table.rows[2]!.cells[0]!, { bubbles: true });
    await userEvent.click(await screen.findByRole("button", { name: "Row actions 3" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Delete row" }));

    await waitFor(() => expect(table.rows).toHaveLength(2));
    expect(table.isConnected).toBe(true);
    expect(screen.queryByRole("button", { name: /^Row actions/ })).toBeNull();
    expect(editor.getMarkdown()).not.toContain("agent registry");
    expect(errors).toEqual([]);
  });

  it("acts on the chosen row after the document changes under its open menu", async () => {
    const { table, editor } = await renderEditor();

    fireEvent.pointerMove(table.rows[2]!.cells[0]!, { bubbles: true });
    await userEvent.click(await screen.findByRole("button", { name: "Row actions 3" }));
    const deleteRow = await screen.findByRole("menuitem", { name: "Delete row" });
    // A collaborator's paragraph above the table moves every position in it.
    act(() => {
      editor.commands.insertContentAt(0, "<p>intro</p>");
    });
    await userEvent.click(deleteRow);

    await waitFor(() => expect(table.rows).toHaveLength(2));
    expect(Array.from(table.rows, (row) => row.cells[0]?.textContent)).toEqual(["GitHub", "harness switch"]);
    expect(editor.getMarkdown()).toMatch(/^intro/);
  });

  it("does nothing when the chosen row is gone before the click", async () => {
    const errors = collectWindowErrors();
    const { table, editor } = await renderEditor();

    fireEvent.pointerMove(table.rows[2]!.cells[0]!, { bubbles: true });
    await userEvent.click(await screen.findByRole("button", { name: "Row actions 3" }));
    const insertBelow = await screen.findByRole("menuitem", { name: "Insert row below" });
    act(() => {
      editor.chain().setTextSelection(textPosition(editor, "agent registry")).deleteRow().run();
    });
    await waitFor(() => expect(table.rows).toHaveLength(2));
    fireEvent.click(insertBelow);

    expect(table.isConnected).toBe(true);
    expect(table.rows).toHaveLength(2);
    expect(errors).toEqual([]);
  });

  it("closes, without acting, when a remote change hands the chosen cell's DOM to another row", async () => {
    const errors = collectWindowErrors();
    const { table, editor } = await renderEditor();
    const chosen = table.rows[1]!.cells[0]!;

    fireEvent.pointerMove(chosen, { bubbles: true });
    await userEvent.click(await screen.findByRole("button", { name: "Row actions 2" }));
    const deleteRow = await screen.findByRole("menuitem", { name: "Delete row" });
    // A collaborator removes "harness switch" and edits "agent registry"; the
    // update replaces the whole document, as a Yjs binding does.
    act(() => {
      const { schema } = editor;
      const cell = (type: "tableHeader" | "tableCell", text: string) =>
        schema.nodes[type]!.create(null, schema.nodes.paragraph!.create(null, schema.text(text)));
      const row = (type: "tableHeader" | "tableCell", texts: string[]) =>
        schema.nodes.tableRow!.create(null, texts.map((text) => cell(type, text)));
      const next = schema.nodes.table!.create(null, [
        row("tableHeader", ["GitHub", "Relation", "Count"]),
        row("tableCell", ["agent registry v2", "see `code`", "9"]),
      ]);
      editor.view.dispatch(editor.state.tr.replaceWith(0, editor.state.doc.content.size, next));
    });
    expect(table.rows[1]?.cells[0]).toBe(chosen);
    fireEvent.click(deleteRow);

    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
    expect(Array.from(table.rows, (row) => row.cells[0]?.textContent)).toEqual(["GitHub", "agent registry v2"]);
    // The released frame targets other rows again.
    fireEvent.pointerMove(table.rows[0]!.cells[1]!, { bubbles: true });
    await userEvent.click(await screen.findByRole("button", { name: "Row actions 1" }));
    expect(await screen.findByRole("menuitem", { name: "Insert row below" })).toBeVisible();
    expect(errors).toEqual([]);
  });

  it("targets the column of a cell under a merged header", async () => {
    const { container, editor } = await renderEditor();
    act(() => {
      editor.commands.setContent(
        "<table><tr><th colspan=\"2\"><p>AB</p></th><th><p>C</p></th></tr>" +
          "<tr><td><p>a</p></td><td><p>b</p></td><td><p>c</p></td></tr></table>",
      );
    });
    const table = container.querySelector<HTMLTableElement>(".rich-table table")!;

    // The merged header spans two columns: deleting through it would take both.
    fireEvent.pointerMove(table.rows[0]!.cells[0]!, { bubbles: true });
    await userEvent.click(await screen.findByRole("button", { name: "Column actions 1" }));
    expect(await screen.findByRole("menuitem", { name: "Delete column" })).toHaveAttribute("aria-disabled", "true");
    await userEvent.click(document.body);
    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());

    fireEvent.pointerMove(table.rows[1]!.cells[2]!, { bubbles: true });
    await userEvent.click(await screen.findByRole("button", { name: "Column actions 3" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Delete column" }));

    await waitFor(() => expect(table.rows[1]?.cells).toHaveLength(2));
    expect(Array.from(table.rows, (row) => Array.from(row.cells, (cell) => cell.textContent))).toEqual([
      ["AB"],
      ["a", "b"],
    ]);
  });

  it("shows the handles for the caret's cell, and hides them from focus after blur", async () => {
    const { container, editor } = await renderEditor();

    act(() => {
      editor.view.focus();
      editor.commands.setTextSelection(textPosition(editor, "harness switch"));
    });
    expect(await screen.findByRole("button", { name: "Row actions 2" })).toBeVisible();
    expect(screen.getByRole("button", { name: "Column actions 1" })).toBeVisible();

    act(() => {
      editor.view.dom.blur();
    });
    await waitFor(() =>
      expect(container.querySelectorAll("[data-rich-table-chrome][inert]")).toHaveLength(2),
    );
  });

  it("reaches the handles from the keyboard and acts through them", async () => {
    const { table, editor } = await renderEditor();
    act(() => {
      editor.view.focus();
      editor.commands.setTextSelection(textPosition(editor, "harness switch"));
    });
    const rowActions = await screen.findByRole("button", { name: "Row actions 2" });

    await userEvent.keyboard("{Alt>}{F10}{/Alt}");
    expect(rowActions).toHaveFocus();
    await userEvent.tab();
    expect(screen.getByRole("button", { name: "Column actions 1" })).toHaveFocus();
    await userEvent.tab({ shift: true });
    expect(rowActions).toHaveFocus();

    await userEvent.keyboard("{Enter}");
    const insertBelow = await screen.findByRole("menuitem", { name: "Insert row below" });
    await userEvent.keyboard("{ArrowDown}");
    await waitFor(() => expect(insertBelow).toHaveFocus());
    await userEvent.keyboard("{Enter}");

    await waitFor(() => expect(table.rows).toHaveLength(4));
    expect(Array.from(table.rows, (row) => row.cells[0]?.textContent)).toEqual([
      "GitHub",
      "harness switch",
      "",
      "agent registry",
    ]);
  });

  it("acts on the caret's row from the keyboard while the pointer rests on another row", async () => {
    const { table, editor } = await renderEditor();
    act(() => {
      editor.view.focus();
      editor.commands.setTextSelection(textPosition(editor, "harness switch"));
    });
    fireEvent.pointerMove(table.rows[2]!.cells[0]!, { bubbles: true });
    await screen.findByRole("button", { name: "Row actions 3" });

    await userEvent.keyboard("{Alt>}{F10}{/Alt}");
    const rowActions = screen.getByRole("button", { name: "Row actions 2" });
    expect(rowActions).toHaveFocus();
    fireEvent.pointerMove(table.rows[2]!.cells[1]!, { bubbles: true });
    expect(rowActions).toHaveFocus();
    expect(rowActions).toHaveAccessibleName("Row actions 2");

    await userEvent.keyboard("{Enter}");
    const deleteRow = await screen.findByRole("menuitem", { name: "Delete row" });
    await userEvent.keyboard("{ArrowDown}{ArrowDown}");
    await waitFor(() => expect(deleteRow).toHaveFocus());
    await userEvent.keyboard("{Enter}");

    await waitFor(() => expect(table.rows).toHaveLength(2));
    expect(Array.from(table.rows, (row) => row.cells[0]?.textContent)).toEqual(["GitHub", "agent registry"]);
  });

  it("leaves Shift+F10 to the browser's context menu", async () => {
    const { editor } = await renderEditor();
    act(() => {
      editor.view.focus();
      editor.commands.setTextSelection(textPosition(editor, "harness switch"));
    });
    await screen.findByRole("button", { name: "Row actions 2" });

    const notPrevented = fireEvent.keyDown(editor.view.dom, { key: "F10", shiftKey: true });
    expect(notPrevented).toBe(true);
    expect(editor.view.dom).toHaveFocus();
  });

  it("follows the pointer again after a menu is closed with the pointer", async () => {
    const { table } = await renderEditor();

    fireEvent.pointerMove(table.rows[1]!.cells[0]!, { bubbles: true });
    await userEvent.click(await screen.findByRole("button", { name: "Row actions 2" }));
    await screen.findByRole("menu");
    await userEvent.click(document.body);
    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());

    fireEvent.pointerMove(table.rows[2]!.cells[0]!, { bubbles: true });
    expect(await screen.findByRole("button", { name: "Row actions 3" })).toBeVisible();
  });

  it("reaches the caret row's handles with Tab, after the table's toolbar and resize handles", async () => {
    const { table, editor } = await renderEditor();
    act(() => {
      editor.view.focus();
      editor.commands.setTextSelection(textPosition(editor, "agent registry"));
    });
    await screen.findByRole("button", { name: "Row actions 3" });
    // Leaving the cell for the table's toolbar, as Escape then Tab does.
    act(() => {
      screen.getByRole("button", { name: "Expand table" }).focus();
    });

    const stops: (string | null)[] = [];
    for (let i = 0; i < 6; i++) {
      await userEvent.tab();
      stops.push(document.activeElement?.getAttribute("aria-label") ?? null);
    }
    expect(stops).toEqual([
      "Copy as Markdown",
      "Resize GitHub column",
      "Resize Relation column",
      "Resize Count column",
      "Row actions 3",
      "Column actions 1",
    ]);

    await userEvent.tab({ shift: true });
    await userEvent.keyboard("{Enter}");
    const deleteRow = await screen.findByRole("menuitem", { name: "Delete row" });
    await userEvent.keyboard("{ArrowDown}{ArrowDown}");
    await waitFor(() => expect(deleteRow).toHaveFocus());
    await userEvent.keyboard("{Enter}");

    await waitFor(() => expect(table.rows).toHaveLength(2));
    expect(Array.from(table.rows, (row) => row.cells[0]?.textContent)).toEqual(["GitHub", "harness switch"]);
  });

  it("targets the first body row when Tab reaches a table the caret was never in", async () => {
    const { container } = await renderEditor();
    act(() => {
      screen.getByRole("button", { name: "Expand table" }).focus();
    });
    for (let i = 0; i < 5; i++) await userEvent.tab();

    expect(screen.getByRole("button", { name: "Row actions 2" })).toHaveFocus();
    await userEvent.tab();
    await userEvent.tab();
    // Tab moved past the table: the handles go hidden and out of the tab order.
    await waitFor(() =>
      expect(container.querySelectorAll("[data-rich-table-action][inert]")).toHaveLength(2),
    );
  });

  it("returns focus from a handle to the editor on Escape", async () => {
    const { editor } = await renderEditor();
    act(() => {
      editor.view.focus();
      editor.commands.setTextSelection(textPosition(editor, "harness switch"));
    });
    await screen.findByRole("button", { name: "Row actions 2" });
    await userEvent.keyboard("{Alt>}{F10}{/Alt}");
    await userEvent.keyboard("{Escape}");

    await waitFor(() => expect(editor.view.dom).toHaveFocus());
  });

  it("filters and exports mentions as they display", async () => {
    await renderEditor(
      [
        "| Owner | Issue |",
        "| --- | --- |",
        "| [@Alice](mention://member/u1) | [DEV-1](mention://issue/i1) |",
        "| [@Bob](mention://member/u2) | none |",
      ].join("\n"),
      "Owner",
    );
    await userEvent.click(screen.getByRole("button", { name: "Expand table" }));
    const dialog = await screen.findByRole("dialog");
    await userEvent.click(within(dialog).getByRole("button", { name: "Copy as CSV" }));
    expect(copyText).toHaveBeenCalledWith("Owner,Issue\n@Alice,DEV-1\n@Bob,none");

    await userEvent.type(within(dialog).getByRole("searchbox"), "Alice");
    expect(within(dialog).getAllByRole("row")).toHaveLength(2);
  });

  it("expands into the dialog with the cells rendered", async () => {
    await renderEditor();
    await userEvent.click(screen.getByRole("button", { name: "Expand table" }));
    const dialog = await screen.findByRole("dialog");
    expect(dialog.querySelector("code")?.textContent).toBe("code");
    expect(dialog).toHaveTextContent("harness switch");
  });
});
