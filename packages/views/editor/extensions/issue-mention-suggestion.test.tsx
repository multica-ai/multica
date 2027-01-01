import { createRef } from "react";
import { afterEach, describe, expect, it, onTestFinished, vi } from "vitest";
import { act, render, fireEvent } from "@testing-library/react";
import { QueryClient } from "@tanstack/react-query";
import { Editor, EditorContent, useEditor } from "@tiptap/react";
import { setApiInstance, type ApiClient } from "@multica/core/api";
import { issueKeys } from "@multica/core/issues/queries";
import { isLocalSearchReady, searchIssuesLite } from "@multica/core/search-index";
import { getShortcutPlatform } from "@multica/core/shortcuts";
import type { Issue, ListIssuesCache } from "@multica/core/types";
import { createEditorExtensions } from "./index";
import { IssueHashList, type IssueHashItem, type IssueHashListRef } from "./issue-mention-suggestion";
import { armSuggestionTrigger } from "./suggestion-trigger-arming";

vi.mock("@multica/core/platform", () => ({
  getCurrentWsId: () => "ws-1",
}));

vi.mock("../../issues/components/issue-mention-card", () => ({
  IssueMentionCard: ({ issueId }: { issueId: string }) => <span>{issueId}</span>,
}));

vi.mock("@multica/core/search-index", () => ({
  isLocalSearchReady: vi.fn().mockReturnValue(false),
  searchIssues: vi.fn().mockResolvedValue({ issues: [], total: 0 }),
  searchIssuesLite: vi.fn().mockResolvedValue({ issues: [] }),
  searchProjects: vi.fn().mockResolvedValue({ projects: [], total: 0 }),
  searchProjectsLite: vi.fn().mockResolvedValue({ projects: [] }),
}));

vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => ({
    colorOf: () => "#6366f1",
    iconOf: () => "circle",
  }),
}));

vi.mock("../../i18n", async () => {
  const editor = (await import("../../locales/en/editor.json")).default;
  return {
    useT: () => ({
      t: (select: (bundle: typeof editor) => string) => select(editor),
    }),
  };
});

function makeIssue(id: string, identifier: string, title: string): Issue {
  return {
    id,
    workspace_id: "ws-1",
    identifier,
    number: parseInt(identifier.split("-")[1] || "1", 10),
    title,
    description: null,
    status: "todo",
    status_category: "unstarted",
    priority: "medium",
    assignee_type: null,
    assignee_id: null,
    creator_type: "member",
    creator_id: "u-1",
    parent_issue_id: null,
    project_id: null,
    due_date: null,
    position: 0,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  } as Issue;
}

function typeIntoEditor(ed: Editor, text: string) {
  for (const ch of text) {
    const { from, to } = ed.state.selection;
    let handled = false;
    ed.view.someProp("handleTextInput", (fn) => {
      if (fn(ed.view, from, to, ch, () => ed.state.tr.insertText(ch, from, to))) {
        handled = true;
        return true;
      }
      return false;
    });
    if (!handled) {
      ed.view.dispatch(ed.state.tr.insertText(ch, from, to));
    }
  }
}

function TestHashEditor({
  qc,
  onReady,
}: {
  qc: QueryClient;
  onReady: (editor: Editor) => void;
}) {
  const editor = useEditor({
    extensions: createEditorExtensions({
      placeholder: "",
      queryClient: qc,
      enableSlashCommands: false,
      onUploadFileRef: { current: undefined },
    }),
    onCreate: ({ editor: created }) => onReady(created),
  });
  return <EditorContent editor={editor} />;
}

afterEach(() => {
  document.body.innerHTML = "";
});

describe("# issue quick mention", () => {
  async function mountEditor(
    seededIssues: Issue[] = [
      makeIssue("iss-1", "MUL-10790", "Fix button hover states"),
      makeIssue("iss-2", "MUL-10797", "Unified Notion writing UX"),
    ],
  ) {
    const qc = new QueryClient();
    const cache: ListIssuesCache = {
      byStatus: {
        unstarted: {
          issues: seededIssues,
          total: seededIssues.length,
        },
      },
    };
    qc.setQueryData(issueKeys.list("ws-1"), cache);

    let captured: Editor | null = null;
    render(
      <TestHashEditor
        qc={qc}
        onReady={(ed) => {
          captured = ed;
        }}
      />,
    );
    await vi.waitFor(() => {
      expect(captured).not.toBeNull();
    });
    return captured!;
  }

  it("opens issue picker on typed #, filters by identifier/title, and inserts issue mention", async () => {
    const ed = await mountEditor();
    typeIntoEditor(ed, "See #10797");

    await vi.waitFor(() => {
      const menu = document.querySelector('[data-kind="issue-hash-mention"]');
      expect(menu).not.toBeNull();
      expect(menu?.textContent).toContain("MUL-10797");
      expect(menu?.textContent).not.toContain("MUL-10790");
    });

    const option = document.querySelector(
      '[data-kind="issue-hash-mention"] [role="option"]',
    ) as HTMLButtonElement;
    fireEvent.click(option);

    expect(ed.getMarkdown().trim()).toBe("See [MUL-10797](mention://issue/iss-2)");
  });

  it("loads recent issues on the first # and shows them without another keystroke (MUL-12118)", async () => {
    let answer!: (value: unknown) => void;
    const listIssues = vi.fn(() => new Promise((resolve) => { answer = resolve; }));
    setApiInstance({ listIssues } as unknown as ApiClient);
    const qc = new QueryClient();
    onTestFinished(() => qc.clear());
    let ed: Editor | null = null;
    render(<TestHashEditor qc={qc} onReady={(created) => { ed = created; }} />);
    await vi.waitFor(() => expect(ed).not.toBeNull());
    expect(listIssues).not.toHaveBeenCalled();

    typeIntoEditor(ed!, "#");
    await vi.waitFor(() => expect(listIssues).toHaveBeenCalledOnce());
    await act(async () => {
      answer({ issues: [makeIssue("iss-1", "MUL-10790", "Fix button hover states")], total: 1 });
    });

    await vi.waitFor(() => {
      expect(document.querySelector('[data-kind="issue-hash-mention"]')?.textContent).toContain("MUL-10790");
    });
  });

  it("does not trigger on pasted #, mid-word #, or ## markdown headings", async () => {
    const ed = await mountEditor();

    // Pasted #10797 (not armed via handleTextInput)
    ed.commands.insertContent("Ref #10797");
    expect(document.querySelector('[data-kind="issue-hash-mention"]')).toBeNull();

    // Mid-word # (fails boundary check)
    ed.commands.setContent("foo");
    ed.commands.focus("end");
    typeIntoEditor(ed, "#");
    expect(document.querySelector('[data-kind="issue-hash-mention"]')).toBeNull();

    // Typing ## for heading 2 closes the picker immediately
    ed.commands.setContent("");
    ed.commands.focus("start");
    typeIntoEditor(ed, "#");
    await vi.waitFor(() => {
      expect(document.querySelector('[data-kind="issue-hash-mention"]')).not.toBeNull();
    });
    typeIntoEditor(ed, "#");
    await vi.waitFor(() => {
      expect(document.querySelector('[data-kind="issue-hash-mention"]')).toBeNull();
    });
  });

  it("does not trigger inside code blocks or inline code marks", async () => {
    const ed = await mountEditor();

    // Code block (e.g. Python/Bash comment `# todo`)
    ed.commands.setContent("```python\n\n```", { contentType: "markdown" });
    ed.commands.focus("start");
    typeIntoEditor(ed, "#todo");
    expect(document.querySelector('[data-kind="issue-hash-mention"]')).toBeNull();
    expect(ed.getMarkdown()).toContain("#todo");

    // Inline code mark
    ed.commands.setContent({
      type: "doc",
      content: [
        {
          type: "paragraph",
          content: [
            { type: "text", text: "flag ", marks: [{ type: "code" }] },
          ],
        },
      ],
    });
    ed.commands.focus("end");
    typeIntoEditor(ed, "#10797");
    expect(document.querySelector('[data-kind="issue-hash-mention"]')).toBeNull();
  });

  it("places ranked searchIssuesLite results ahead of cached list issues", async () => {
    vi.mocked(searchIssuesLite).mockResolvedValueOnce({
      issues: [
        makeIssue("iss-fresh", "MUL-10999", "Fresh search fix"),
      ],
    } as never);
    const ed = await mountEditor([
      makeIssue("iss-old", "MUL-10001", "Old cached search item"),
    ]);

    typeIntoEditor(ed, "#search");

    await vi.waitFor(() => {
      const options = Array.from(
        document.querySelectorAll('[data-kind="issue-hash-mention"] [role="option"]'),
      ).map((el) => el.textContent ?? "");
      expect(options[0]).toContain("MUL-10999");
      expect(options[1]).toContain("MUL-10001");
    });
  });

  it("resets selection on query change, preserves explicit pick across async arrival, and ignores stationary hover", async () => {
    vi.mocked(searchIssuesLite).mockClear();
    let resolveSearch!: (value: { issues: Issue[] }) => void;
    vi.mocked(searchIssuesLite).mockImplementationOnce(
      () => new Promise((resolve) => {
        resolveSearch = resolve;
      }) as never,
    );

    const items: IssueHashItem[] = [
      { id: "iss-1", identifier: "MUL-1", title: "Alpha bug", status: "todo" },
      { id: "iss-2", identifier: "MUL-2", title: "Alpha follow-up", status: "todo" },
    ];
    const command = vi.fn();
    const ref = createRef<IssueHashListRef>();

    const { rerender } = render(
      <IssueHashList ref={ref} items={items} query="alpha" command={command} />,
    );

    const selectedText = () =>
      Array.from(document.querySelectorAll<HTMLButtonElement>('[role="option"]')).find(
        (el) => el.getAttribute("aria-selected") === "true",
      )?.textContent ?? "";

    expect(selectedText()).toContain("MUL-1");

    // Stationary mouseEnter / initial mouseMove must not hijack default row 0.
    const secondOption = document.querySelectorAll<HTMLButtonElement>('[role="option"]')[1]!;
    fireEvent.mouseEnter(secondOption, { clientX: 120, clientY: 120 });
    fireEvent.mouseMove(secondOption, { clientX: 120, clientY: 120 });
    expect(selectedText()).toContain("MUL-1");

    // Explicit keyboard selection stays pinned to MUL-2 even when 10 remote results arrive and would push it past MAX_RESULTS.
    act(() => {
      ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "ArrowDown" }) });
    });
    expect(selectedText()).toContain("MUL-2");

    await vi.waitFor(() => {
      expect(searchIssuesLite).toHaveBeenCalled();
    });
    await act(async () => {
      resolveSearch({
        issues: Array.from({ length: 10 }, (_, idx) =>
          makeIssue(`iss-remote-${idx}`, `MUL-${500 + idx}`, `Alpha remote hit ${idx}`),
        ),
      });
    });
    expect(document.querySelectorAll('[role="option"]')).toHaveLength(10);
    expect(selectedText()).toContain("MUL-2");

    // Tab commits the preserved cached selection rather than the newly arrived top remote item.
    act(() => {
      ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Tab" }) });
    });
    expect(command).toHaveBeenCalledWith(expect.objectContaining({ id: "iss-2", identifier: "MUL-2" }));

    // Typing a new query synchronously resets selection back to the first row.
    rerender(
      <IssueHashList ref={ref} items={items} query="alpha b" command={command} />,
    );
    expect(selectedText()).toContain("MUL-1");
    command.mockClear();
    act(() => {
      ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Enter" }) });
    });
    expect(command).toHaveBeenCalledWith(expect.objectContaining({ id: "iss-1", identifier: "MUL-1" }));
  });

  it("queries immediately with zero debounce when local search index is ready", () => {
    vi.useFakeTimers();
    try {
      vi.mocked(isLocalSearchReady).mockReturnValue(true);
      vi.mocked(searchIssuesLite).mockClear();

      render(
        <IssueHashList items={[]} query="search" command={vi.fn()} />,
      );

      // Zero timers advanced — invoked immediately on mount.
      expect(searchIssuesLite).toHaveBeenCalledWith(
        expect.objectContaining({ q: "search", limit: 10, include_closed: true }),
      );
    } finally {
      vi.mocked(isLocalSearchReady).mockReturnValue(false);
      vi.useRealTimers();
    }
  });

  it("re-ranks exact MUL-12 ahead of stale MUL-120 and disables invalidated rows instead of disappearing (MUL-11685)", async () => {
    vi.mocked(isLocalSearchReady).mockReturnValue(true);
    vi.mocked(searchIssuesLite).mockReset();
    vi.mocked(searchIssuesLite)
      .mockResolvedValueOnce({
        issues: [
          makeIssue("iss-120", "MUL-120", "Search worker cleanup"),
          makeIssue("iss-12", "MUL-12", "Search cache"),
        ],
      } as never)
      // Pending response for MUL-12
      .mockImplementationOnce(() => new Promise(() => {}) as never)
      // Pending response for zero-intersection "Search re"
      .mockImplementationOnce(() => new Promise(() => {}) as never);

    const command = vi.fn();
    const ref = createRef<IssueHashListRef>();
    try {
      const { rerender } = render(
        <IssueHashList ref={ref} items={[]} query="MUL-1" command={command} />,
      );

      await vi.waitFor(() => {
        const opts = Array.from(document.querySelectorAll('[role="option"]')).map((el) => el.textContent ?? "");
        expect(opts[0]).toContain("MUL-120");
        expect(opts[1]).toContain("MUL-12");
      });

      // Narrowing to MUL-12 while pending puts exact MUL-12 at #0 and disables stale MUL-120.
      rerender(<IssueHashList ref={ref} items={[]} query="MUL-12" command={command} />);
      const mul12Opts = Array.from(document.querySelectorAll<HTMLButtonElement>('[role="option"]'));
      expect(mul12Opts[0]!.textContent).toContain("MUL-12");
      expect(mul12Opts[0]!.getAttribute("aria-disabled")).toBeNull();
      expect(mul12Opts[1]!.textContent).toContain("MUL-120");
      expect(mul12Opts[1]!.getAttribute("aria-disabled")).toBe("true");

      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Enter" }) });
      });
      expect(command).toHaveBeenCalledWith(expect.objectContaining({ id: "iss-12", identifier: "MUL-12" }));

      // Narrowing to zero-intersection "Search re" while pending keeps the popup mounted
      // with disabled stale rows instead of returning null and vanishing.
      command.mockClear();
      rerender(<IssueHashList ref={ref} items={[]} query="Search re" command={command} />);
      expect(document.querySelector('[data-kind="issue-hash-mention"]')).not.toBeNull();
      const staleOpts = Array.from(document.querySelectorAll<HTMLButtonElement>('[role="option"]'));
      expect(staleOpts.length).toBeGreaterThan(0);
      for (const opt of staleOpts) {
        expect(opt.getAttribute("aria-disabled")).toBe("true");
      }
      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Enter" }) });
      });
      expect(command).not.toHaveBeenCalled();
    } finally {
      vi.mocked(isLocalSearchReady).mockReturnValue(false);
    }
  });

  it("refuses to submit stale MUL-120 when MUL-12 is not yet loaded during in-flight refresh (MUL-11685)", async () => {
    vi.mocked(isLocalSearchReady).mockReturnValue(true);
    vi.mocked(searchIssuesLite).mockReset();
    vi.mocked(searchIssuesLite)
      .mockResolvedValueOnce({
        issues: [makeIssue("iss-120", "MUL-120", "Unrelated task")],
      } as never)
      .mockImplementationOnce(() => new Promise(() => {}) as never);

    const command = vi.fn();
    const ref = createRef<IssueHashListRef>();
    try {
      const { rerender } = render(
        <IssueHashList ref={ref} items={[]} query="MUL-1" command={command} />,
      );
      await vi.waitFor(() => {
        expect(document.querySelector('[role="option"]')?.textContent).toContain("MUL-120");
      });

      rerender(<IssueHashList ref={ref} items={[]} query="MUL-12" command={command} />);
      const opt = document.querySelector<HTMLButtonElement>('[role="option"]')!;
      expect(opt.getAttribute("aria-disabled")).toBe("true");
      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Enter" }) });
      });
      expect(command).not.toHaveBeenCalled();
    } finally {
      vi.mocked(isLocalSearchReady).mockReturnValue(false);
    }
  });

  it("blocks Enter on a cached prefix row MUL-120 while exact MUL-12 search is in flight, then commits MUL-12 once resolved (MUL-11685)", async () => {
    vi.mocked(isLocalSearchReady).mockReturnValue(true);
    vi.mocked(searchIssuesLite).mockReset();
    let resolveMul12!: (value: { issues: Issue[] }) => void;
    vi.mocked(searchIssuesLite)
      .mockResolvedValueOnce({
        issues: [makeIssue("iss-120", "MUL-120", "Prefix cached task")],
      } as never)
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            resolveMul12 = resolve;
          }) as never,
      );

    const cachedPrefix: IssueHashItem[] = [
      { id: "iss-120", identifier: "MUL-120", title: "Prefix cached task", status: "todo" },
    ];
    const command = vi.fn();
    const ref = createRef<IssueHashListRef>();
    try {
      const { rerender } = render(
        <IssueHashList ref={ref} items={cachedPrefix} query="MUL-1" command={command} />,
      );
      await vi.waitFor(() => {
        expect(document.querySelector('[role="option"]')?.textContent).toContain("MUL-120");
      });

      // Refine to exact MUL-12 while remote search is still pending: even though MUL-120
      // lives in the local list cache, it must NOT be submitted on Enter before MUL-12 resolves.
      rerender(<IssueHashList ref={ref} items={cachedPrefix} query="MUL-12" command={command} />);
      const pendingOpt = document.querySelector<HTMLButtonElement>('[role="option"]')!;
      expect(pendingOpt.textContent).toContain("MUL-120");
      expect(pendingOpt.getAttribute("aria-disabled")).toBe("true");
      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Enter" }) });
      });
      expect(command).not.toHaveBeenCalled();

      // Once MUL-12 arrives, it takes row 0 and Enter commits MUL-12.
      await act(async () => {
        resolveMul12({ issues: [makeIssue("iss-12", "MUL-12", "Exact target task")] });
      });
      const settledOpts = Array.from(document.querySelectorAll<HTMLButtonElement>('[role="option"]'));
      expect(settledOpts[0]!.textContent).toContain("MUL-12");
      expect(settledOpts[0]!.getAttribute("aria-disabled")).toBeNull();
      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Enter" }) });
      });
      expect(command).toHaveBeenCalledWith(expect.objectContaining({ id: "iss-12", identifier: "MUL-12" }));
    } finally {
      vi.mocked(isLocalSearchReady).mockReturnValue(false);
    }
  });

  it("accepts the highlighted issue on Enter before submitShortcut when onEnter saves", async () => {
    const qc = new QueryClient();
    qc.setQueryData<ListIssuesCache>(issueKeys.list("ws-1"), {
      byStatus: {
        unstarted: {
          issues: [makeIssue("iss-99", "MUL-99", "Priority regression")],
          total: 1,
        },
      },
    });

    const save = vi.fn();
    let editorRef: Editor | null = null;
    function Harness() {
      const editor = useEditor({
        extensions: createEditorExtensions({
          queryClient: qc,
          onEnterRef: { current: save },
          onUploadFileRef: { current: undefined },
        }),
        content: "<p></p>",
      });
      editorRef = editor;
      return <EditorContent editor={editor} />;
    }

    const { unmount } = render(<Harness />);
    try {
      await vi.waitFor(() => {
        expect(editorRef).not.toBeNull();
      });

      const editor = editorRef!;
      await act(async () => {
        editor.commands.focus("end");
        const tr = armSuggestionTrigger(editor.state.tr.insertText("#", 1), 1);
        editor.view.dispatch(tr);
      });

      await vi.waitFor(() => {
        expect(document.body.textContent).toContain("MUL-99");
      });

      await act(async () => {
        fireEvent.keyDown(editor.view.dom, { key: "Enter" });
      });

      expect(save).not.toHaveBeenCalled();
      let insertedLabel: string | null = null;
      editor.state.doc.descendants((node) => {
        if (node.type.name === "mention" && node.attrs.type === "issue") {
          insertedLabel = String(node.attrs.label ?? "");
        }
      });
      expect(insertedLabel).toBe("MUL-99");

      await act(async () => {
        fireEvent.keyDown(editor.view.dom, { key: "Enter" });
      });
      expect(save).toHaveBeenCalledTimes(1);
    } finally {
      unmount();
      qc.clear();
    }
  });

  describe("Mod+Enter with the picker open", () => {
    const modEnter = {
      key: "Enter",
      ...(getShortcutPlatform() === "macos" ? { metaKey: true } : { ctrlKey: true }),
    };

    async function mountWith(text: string) {
      const qc = new QueryClient();
      qc.setQueryData<ListIssuesCache>(issueKeys.list("ws-1"), {
        byStatus: {
          unstarted: { issues: [makeIssue("iss-99", "MUL-99", "Priority regression")], total: 1 },
        },
      });
      const sent: string[] = [];
      const editor = new Editor({
        extensions: createEditorExtensions({
          queryClient: qc,
          onSubmitRef: { current: () => sent.push(editor.getText()) },
          onUploadFileRef: { current: undefined },
        }),
        content: "<p></p>",
      });
      const view = render(<EditorContent editor={editor} />);
      await act(async () => {
        editor.commands.focus("end");
        editor.view.dispatch(
          armSuggestionTrigger(editor.state.tr.insertText(text, 1), 1 + text.indexOf("#")),
        );
      });
      return {
        editor,
        sent,
        press: (init: KeyboardEventInit) =>
          act(async () => {
            fireEvent.keyDown(editor.view.dom, init);
          }),
        cleanup: () => {
          view.unmount();
          editor.destroy();
          qc.clear();
          vi.mocked(isLocalSearchReady).mockReturnValue(false);
          vi.mocked(searchIssuesLite).mockReset().mockResolvedValue({ issues: [] } as never);
        },
      };
    }

    it("inserts the highlighted issue instead of sending", async () => {
      const { editor, sent, press, cleanup } = await mountWith("see #99");
      try {
        await vi.waitFor(() => expect(document.querySelector('[role="option"]')).not.toBeNull());
        await press(modEnter);
        expect(sent).toEqual([]);
        expect(editor.getJSON().content?.[0]?.content?.[1]).toMatchObject({
          type: "mention",
          attrs: { id: "iss-99", type: "issue" },
        });
      } finally {
        cleanup();
      }
    });

    it("sends the typed text once Escape closes the picker", async () => {
      const { sent, press, cleanup } = await mountWith("see #99");
      try {
        await vi.waitFor(() => expect(document.querySelector('[role="option"]')).not.toBeNull());
        await press({ key: "Escape" });
        expect(document.querySelector('[role="option"]')).toBeNull();
        await press(modEnter);
        expect(sent).toEqual(["see #99"]);
      } finally {
        cleanup();
      }
    });

    it("neither inserts nor sends while every row is disabled by an in-flight exact search", async () => {
      vi.mocked(isLocalSearchReady).mockReturnValue(true);
      vi.mocked(searchIssuesLite).mockReset().mockReturnValue(new Promise(() => {}) as never);
      const { editor, sent, press, cleanup } = await mountWith("see #9");
      try {
        await vi.waitFor(() =>
          expect(document.querySelector('[role="option"]')).toHaveAttribute("aria-disabled", "true"),
        );
        await press(modEnter);
        expect(sent).toEqual([]);
        expect(editor.getText()).toBe("see #9");
      } finally {
        cleanup();
      }
    });

    it("sends the typed text once the search comes back empty", async () => {
      let finishSearch!: (value: { issues: Issue[] }) => void;
      vi.mocked(isLocalSearchReady).mockReturnValue(true);
      vi.mocked(searchIssuesLite)
        .mockReset()
        .mockReturnValue(new Promise((resolve) => { finishSearch = resolve; }) as never);
      const { sent, press, cleanup } = await mountWith("see #12345");
      try {
        await vi.waitFor(() =>
          expect(searchIssuesLite).toHaveBeenCalledWith(expect.objectContaining({ q: "12345" })),
        );
        await act(async () => finishSearch({ issues: [] }));
        expect(document.querySelector('[role="option"]')).toBeNull();
        await press(modEnter);
        expect(sent).toEqual(["see #12345"]);
      } finally {
        cleanup();
      }
    });
  });
});
