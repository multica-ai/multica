import { act, fireEvent, render, screen } from "@testing-library/react";
import { Editor } from "@tiptap/core";
import StarterKit from "@tiptap/starter-kit";
import { TaskList } from "@tiptap/extension-list";
import { Markdown } from "@tiptap/markdown";
import { createRef } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { Issue } from "@multica/core/types";
import { useModalStore } from "@multica/core/modals";
import { PatchedListItem, PatchedOrderedList, PatchedTaskItem } from "./extensions/list-item";
import { TaskPrefixChipExtension } from "./extensions/task-prefix-chip";
import {
  createMarkedInstance,
  MARKDOWN_OPTIONS,
  MentionSchema,
  STARTER_KIT_OPTIONS,
} from "./schema";

vi.mock("./inline-create-issue-popover", () => ({
  InlineCreateIssuePopover: ({
    initialTitle,
    onCreated,
    onOpenFullForm,
  }: {
    initialTitle: string;
    onCreated: (issue: Issue) => void;
    onOpenFullForm: (draft: { title: string; status: string }) => void;
  }) => (
    <div data-testid="mock-inline-popover">
      <span>{initialTitle}</span>
      <button
        type="button"
        data-testid="mock-submit-inline"
        onClick={() =>
          onCreated({ id: "issue-inline", identifier: "MUL-50" } as unknown as Issue)
        }
      >
        Submit inline
      </button>
      <button
        type="button"
        data-testid="mock-open-full-form"
        onClick={() => onOpenFullForm({ title: initialTitle, status: "todo" })}
      >
        Open full form
      </button>
    </div>
  ),
}));

vi.mock("../i18n", async () => {
  const editor = (await import("../locales/en/editor.json")).default;
  return {
    useT: () => ({
      t: (selector: (r: typeof editor) => string) => selector(editor),
    }),
  };
});

import { DocInlineIssueCreate } from "./doc-inline-issue-create";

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

describe("DocInlineIssueCreate", () => {
  beforeEach(() => {
    useModalStore.getState().close();
  });

  it("consumes full-form on_created strictly once so Create another (keepOpen) never overwrites doc text", () => {
    const editor = createTestEditor("Finance needs invoice rules before Friday.");
    const containerRef = createRef<HTMLDivElement>();
    const triggerRef = { current: null as (() => void) | null };

    const phrase = "invoice rules";
    const full = editor.state.doc.textBetween(1, editor.state.doc.content.size - 1);
    const from = 1 + full.indexOf(phrase);
    const to = from + phrase.length;
    editor.commands.setTextSelection({ from, to });

    render(
      <div ref={containerRef}>
        <DocInlineIssueCreate
          editor={editor}
          containerRef={containerRef}
          sourceDoc={{ docId: "doc-1", docTitle: "Sprint 14" }}
          selectionTriggerRef={triggerRef}
        />
      </div>,
    );

    act(() => {
      triggerRef.current?.();
    });

    fireEvent.click(screen.getByTestId("mock-open-full-form"));

    const modalData = useModalStore.getState().data;
    const onCreated = modalData?.on_created as ((issue: Issue) => void) | undefined;
    expect(typeof onCreated).toBe("function");

    // 1st create replaces the selected phrase with MUL-10
    act(() => {
      onCreated!({ id: "issue-10", identifier: "MUL-10" } as unknown as Issue);
    });
    expect(editor.getMarkdown().trim()).toBe(
      "Finance needs [MUL-10](mention://issue/issue-10) before Friday.",
    );

    // 2nd create while keepOpen is checked must be a no-op (must NOT overwrite MUL-10 or prose)
    act(() => {
      onCreated!({ id: "issue-11", identifier: "MUL-11" } as unknown as Issue);
    });
    expect(editor.getMarkdown().trim()).toBe(
      "Finance needs [MUL-10](mention://issue/issue-10) before Friday.",
    );

    editor.destroy();
  });

  it("skips write-back if a collaborator deletes the tracked selection while the popover is open", () => {
    const editor = createTestEditor("First line.\n\nSecond target phrase here.\n\nThird line.");
    const containerRef = createRef<HTMLDivElement>();
    const triggerRef = { current: null as (() => void) | null };

    let targetFrom = -1;
    let targetTo = -1;
    editor.state.doc.descendants((node, pos) => {
      if (node.isText && node.text?.includes("Second target phrase")) {
        const idx = node.text.indexOf("Second target phrase");
        targetFrom = pos + idx;
        targetTo = targetFrom + "Second target phrase".length;
        return false;
      }
      return true;
    });
    expect(targetFrom).toBeGreaterThan(0);
    editor.commands.setTextSelection({ from: targetFrom, to: targetTo });

    render(
      <div ref={containerRef}>
        <DocInlineIssueCreate
          editor={editor}
          containerRef={containerRef}
          sourceDoc={{ docId: "doc-1", docTitle: "Sprint 14" }}
          selectionTriggerRef={triggerRef}
        />
      </div>,
    );

    act(() => {
      triggerRef.current?.();
    });

    // Simulate a remote collaborator deleting the entire second paragraph
    const $from = editor.state.doc.resolve(targetFrom);
    const paraStart = $from.before($from.depth);
    const paraEnd = $from.after($from.depth);
    act(() => {
      editor.view.dispatch(editor.state.tr.delete(paraStart, paraEnd));
    });

    const mdBeforeSubmit = editor.getMarkdown().trim();
    expect(mdBeforeSubmit).toBe("First line.\n\nThird line.");

    // Submitting now must NOT corrupt the remaining paragraphs
    fireEvent.click(screen.getByTestId("mock-submit-inline"));
    expect(editor.getMarkdown().trim()).toBe("First line.\n\nThird line.");

    editor.destroy();
  });
});
