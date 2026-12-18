import { Editor } from "@tiptap/core";
import StarterKit from "@tiptap/starter-kit";
import { TaskList } from "@tiptap/extension-list";
import { Markdown } from "@tiptap/markdown";
import { describe, expect, it } from "vitest";
import { PatchedListItem, PatchedOrderedList, PatchedTaskItem } from "./extensions/list-item";
import { TASK_PREFIX_CHIP_KEY, TaskPrefixChipExtension } from "./extensions/task-prefix-chip";
import {
  createMarkedInstance,
  MARKDOWN_OPTIONS,
  MentionSchema,
  STARTER_KIT_OPTIONS,
} from "./schema";
import {
  buildDocBacklinkMarkdown,
  extractSelectionContext,
  extractTaskItemPlainText,
  findLeadingIssueMention,
  insertIssuePrefixInTaskItem,
  isEligibleTaskItem,
  LONG_SELECTION_CHAR_THRESHOLD,
  MAX_INLINE_ISSUE_TITLE_LENGTH,
  replaceSelectionWithIssueMention,
  resolveTaskItemTarget,
} from "./inline-create-issue-utils";

function createTestEditor(markdown: string): Editor {
  return new Editor({
    extensions: [
      StarterKit.configure({ ...STARTER_KIT_OPTIONS, codeBlock: {} }),
      PatchedListItem,
      PatchedOrderedList,
      TaskList,
      PatchedTaskItem.configure({ nested: true }),
      MentionSchema,
      TaskPrefixChipExtension,
      Markdown.configure({ ...MARKDOWN_OPTIONS, marked: createMarkedInstance() }),
    ],
    content: markdown,
    contentType: "markdown",
  });
}

describe("inline-create-issue-utils", () => {
  it("extracts task item plain text excluding nested child task lists", () => {
    const editor = createTestEditor(
      "- [ ] Parent   task with **bold**\n  - [ ] Nested child task",
    );
    const parentPos = 1; // doc -> taskList(0) -> taskItem(1)
    const parentNode = editor.state.doc.nodeAt(parentPos);
    expect(parentNode?.type.name).toBe("taskItem");
    expect(extractTaskItemPlainText(parentNode!)).toBe("Parent task with bold");
    editor.destroy();
  });

  it("caps extracted task title at MAX_INLINE_ISSUE_TITLE_LENGTH", () => {
    const longText = "a".repeat(MAX_INLINE_ISSUE_TITLE_LENGTH + 40);
    const editor = createTestEditor(`- [ ] ${longText}`);
    const taskNode = editor.state.doc.nodeAt(1)!;
    expect(extractTaskItemPlainText(taskNode)).toHaveLength(MAX_INLINE_ISSUE_TITLE_LENGTH);
    editor.destroy();
  });

  it("evaluates task item eligibility for open, checked, empty, and already-linked rows", () => {
    const editor = createTestEditor(
      [
        "- [ ] Open task",
        "- [x] Checked task",
        "- [ ] [MUL-101](mention://issue/issue-1) - Already linked",
      ].join("\n"),
    );

    const taskList = editor.state.doc.firstChild!;
    expect(isEligibleTaskItem(taskList.child(0))).toBe(true);
    expect(isEligibleTaskItem(taskList.child(1))).toBe(false);
    expect(isEligibleTaskItem(taskList.child(2))).toBe(false);
    editor.destroy();
  });

  it("resolves the innermost taskItem for nested checklists", () => {
    const editor = createTestEditor(
      "- [ ] Parent item\n  - [ ] Child item",
    );
    // Find position inside "Child item"
    let childTextPos = -1;
    editor.state.doc.descendants((node, pos) => {
      if (node.isText && node.text?.includes("Child item")) {
        childTextPos = pos + 1;
        return false;
      }
      return true;
    });
    expect(childTextPos).toBeGreaterThan(0);

    const target = resolveTaskItemTarget(editor.state.doc, childTextPos);
    expect(target).not.toBeNull();
    expect(extractTaskItemPlainText(target!.node)).toBe("Child item");

    // Hovering right on the nested taskItem's boundary position also resolves
    // the child directly rather than walking up to its parent.
    const boundaryTarget = resolveTaskItemTarget(editor.state.doc, target!.pos);
    expect(boundaryTarget?.pos).toBe(target!.pos);
    expect(extractTaskItemPlainText(boundaryTarget!.node)).toBe("Child item");
    editor.destroy();
  });

  it("inserts an issue mention prefix before task text, guards duplicates, and supports undo", () => {
    const editor = createTestEditor("- [ ] Check **invoice** export fields");
    const ok = insertIssuePrefixInTaskItem(editor, 1, {
      id: "issue-42",
      identifier: "MUL-42",
    });
    expect(ok).toBe(true);

    const mdAfter = editor.getMarkdown().trim();
    expect(mdAfter).toBe("- [ ] [MUL-42](mention://issue/issue-42) - Check **invoice** export fields");

    // Second insert on the same already-linked task item is a no-op
    expect(
      insertIssuePrefixInTaskItem(editor, 1, {
        id: "issue-99",
        identifier: "MUL-99",
      }),
    ).toBe(false);

    // Undo restores the original task item cleanly
    editor.commands.undo();
    expect(editor.getMarkdown().trim()).toBe("- [ ] Check **invoice** export fields");
    editor.destroy();
  });

  it("replaces a text selection with an issue mention and restores on undo", () => {
    const editor = createTestEditor("Finance wants invoice export rules before Friday.");
    const text = "invoice export rules";
    const full = editor.state.doc.textBetween(1, editor.state.doc.content.size - 1);
    const startIdx = full.indexOf(text);
    expect(startIdx).toBeGreaterThan(0);
    const from = 1 + startIdx;
    const to = from + text.length;

    editor.commands.setTextSelection({ from, to });
    const ctx = extractSelectionContext(editor);
    expect(ctx).toEqual({
      from,
      to,
      rawText: text,
      title: text,
      isLong: false,
    });

    const ok = replaceSelectionWithIssueMention(editor, from, to, {
      id: "issue-77",
      identifier: "MUL-77",
    });
    expect(ok).toBe(true);
    expect(editor.getMarkdown().trim()).toBe(
      "Finance wants [MUL-77](mention://issue/issue-77) before Friday.",
    );

    editor.commands.undo();
    expect(editor.getMarkdown().trim()).toBe(
      "Finance wants invoice export rules before Friday.",
    );
    editor.destroy();
  });

  it("flags long or multi-paragraph selections and skips code blocks", () => {
    const longSentence = "x".repeat(LONG_SELECTION_CHAR_THRESHOLD + 10);
    const editor = createTestEditor(`${longSentence}\n\n\`\`\`ts\nconst a = 1;\n\`\`\``);

    editor.commands.setTextSelection({ from: 1, to: 1 + longSentence.length });
    expect(extractSelectionContext(editor)?.isLong).toBe(true);

    // Move selection into code block
    let codePos = -1;
    editor.state.doc.descendants((node, pos) => {
      if (node.type.name === "codeBlock") {
        codePos = pos + 1;
        return false;
      }
      return true;
    });
    editor.commands.setTextSelection({ from: codePos, to: codePos + 5 });
    expect(extractSelectionContext(editor)).toBeNull();
    editor.destroy();
  });

  it("detects trailing content for key-only chip collapsing via TaskPrefixChipExtension", () => {
    const editor = createTestEditor(
      [
        "- [ ] [MUL-101](mention://issue/id-1) - Task with trailing text",
        "- [ ] [MUL-102](mention://issue/id-2)",
        "- [ ] Prefix text then [MUL-103](mention://issue/id-3)",
      ].join("\n"),
    );

    const taskList = editor.state.doc.firstChild!;
    let offset = 1;
    const row0Pos = offset;
    offset += taskList.child(0).nodeSize;
    const row1Pos = offset;
    offset += taskList.child(1).nodeSize;
    const row2Pos = offset;

    // Row 0: leading issue mention WITH trailing text -> collapses to key-only
    const leading0 = findLeadingIssueMention(taskList.child(0), row0Pos);
    expect(leading0?.hasTrailingContent).toBe(true);

    // Row 1: leading issue mention WITHOUT trailing text -> keeps full title
    const leading1 = findLeadingIssueMention(taskList.child(1), row1Pos);
    expect(leading1?.hasTrailingContent).toBe(false);

    // Row 2: issue mention is NOT leading -> null
    expect(findLeadingIssueMention(taskList.child(2), row2Pos)).toBeNull();

    // Verify ProseMirror plugin emitted decoration ONLY for row 0
    const decoSet = TASK_PREFIX_CHIP_KEY.getState(editor.state);
    expect(decoSet).toBeDefined();
    const found = decoSet!.find();
    expect(found).toHaveLength(1);
    expect(found[0]?.from).toBe(leading0!.pos);
    expect(editor.view.dom.querySelectorAll('[data-task-prefix-chip="true"]')).toHaveLength(1);
    editor.destroy();
  });

  it("builds doc backlink markdown escaping title brackets and quoting long text", () => {
    expect(
      buildDocBacklinkMarkdown({
        docId: "doc-1",
        docTitle: "Q4 [Launch] Plan",
        backlinkTemplate: "Created from doc {{doc}}.",
      }),
    ).toBe("Created from doc [Q4 \\[Launch\\] Plan](mention://doc/doc-1).");

    expect(
      buildDocBacklinkMarkdown({
        docId: "doc-1",
        docTitle: "Sprint 14",
        backlinkTemplate: "Created from doc {{doc}}.",
        quoteText: "Line 1\nLine 2",
      }),
    ).toBe("Created from doc [Sprint 14](mention://doc/doc-1).\n\n> Line 1\n> Line 2");
    expect(
      buildDocBacklinkMarkdown({
        docId: "doc-1",
        docTitle: "Q4 $& $$ Budget",
        backlinkTemplate: "Created from doc {{doc}}.",
      }),
    ).toBe("Created from doc [Q4 $& $$ Budget](mention://doc/doc-1).");
  });
});
