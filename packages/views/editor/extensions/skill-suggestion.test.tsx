import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { createRef, type ReactNode } from "react";
import { beforeAll, describe, expect, it, vi } from "vitest";
import { Editor } from "@tiptap/core";
import { EditorContent } from "@tiptap/react";
import { createShortcutChord, getShortcutPlatform, useShortcutStore } from "@multica/core/shortcuts";
import { createEditorExtensions } from "./index";
import StarterKit from "@tiptap/starter-kit";
import { QueryClient } from "@tanstack/react-query";
import { setCurrentWorkspace } from "@multica/core/platform";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { I18nProvider } from "@multica/core/i18n/react";
import enEditor from "../../locales/en/editor.json";
import {
  buildSkillPickerItems,
  createSkillSuggestionExtension,
  isDollarBoundary,
  SkillPickerList,
  type SkillPickerListRef,
} from "./skill-suggestion";
import {
  armSuggestionTrigger,
  SuggestionTriggerArmingExtension,
} from "./suggestion-trigger-arming";

const listSkillsMock = vi.fn();
vi.mock("@multica/core/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/api")>();
  return {
    ...actual,
    api: new Proxy(actual.api, {
      get(target, prop, receiver) {
        if (prop === "listSkills") return listSkillsMock;
        return Reflect.get(target, prop, receiver);
      },
    }),
  };
});

beforeAll(() => {
  Element.prototype.scrollIntoView = vi.fn();
});

function I18nWrapper({ children }: { children: ReactNode }) {
  return (
    <I18nProvider locale="en" resources={{ en: { editor: enEditor } }}>
      {children}
    </I18nProvider>
  );
}

describe("buildSkillPickerItems", () => {
  // As the agent list names an agent's skills: no description.
  const targetSkills = [
    { id: "s1", name: "pr-review", enabled: true },
    { id: "s2", name: "disabled-skill", enabled: false },
    { id: "s3", name: "restricted-skill", enabled: true, restricted: true },
  ];

  const workspaceSkills = [
    { id: "s1", name: "pr-review", description: "Code review workflow" },
    { id: "s4", name: "ui-design-mocks", description: "Interactive UI prototypes" },
    { id: "s5", name: "发布检查", description: "发版前生产安全核验" },
  ];

  it("groups target-agent enabled skills first and deduplicates workspace ephemeral skills", () => {
    const items = buildSkillPickerItems(targetSkills, workspaceSkills, "");
    expect(items.map((i) => `${i.group}:${i.id}`)).toEqual([
      "agent:s1",
      "workspace:s4",
      "workspace:s5",
    ]);
  });

  it("describes an agent's skill from the workspace skills, and matches on that description", () => {
    const [agentSkill] = buildSkillPickerItems(targetSkills, workspaceSkills, "");
    expect(agentSkill).toMatchObject({
      id: "s1",
      group: "agent",
      description: "Code review workflow",
    });
    expect(
      buildSkillPickerItems(targetSkills, workspaceSkills, "workflow").map((i) => `${i.group}:${i.id}`),
    ).toEqual(["agent:s1"]);
  });

  it("offers an agent's skill by name alone until the workspace skills have loaded", () => {
    expect(buildSkillPickerItems(targetSkills, [], "")).toEqual([
      { id: "s1", label: "pr-review", description: "", group: "agent" },
    ]);
  });

  it("supports substring, description, and Chinese pinyin matching across both groups", () => {
    expect(buildSkillPickerItems(targetSkills, workspaceSkills, "mock").map((i) => i.id)).toEqual(["s4"]);
    expect(buildSkillPickerItems(targetSkills, workspaceSkills, "fbjc").map((i) => i.id)).toEqual(["s5"]);
    expect(buildSkillPickerItems(targetSkills, workspaceSkills, "prototype").map((i) => i.id)).toEqual(["s4"]);
  });
});

describe("SkillPickerList modes", () => {
  const items = [
    {
      id: "s4",
      label: "ui-design-mocks",
      description: "Interactive UI prototypes",
      group: "workspace" as const,
    },
  ];

  it("labels unbound workspace skills as mounted for this turn in execute mode", () => {
    render(
      <I18nWrapper>
        <SkillPickerList items={items} query="" command={vi.fn()} mode="execute" />
      </I18nWrapper>,
    );
    expect(screen.getByText(enEditor.skill_picker.group_workspace)).toBeInTheDocument();
    expect(screen.getByRole("button").querySelector(".icon-book-open-text")).toBeInTheDocument();
  });

  it("labels unbound workspace skills as reference only in reference mode", () => {
    render(
      <I18nWrapper>
        <SkillPickerList items={items} query="" command={vi.fn()} mode="reference" />
      </I18nWrapper>,
    );
    expect(screen.getByText(enEditor.skill_picker.group_workspace_reference)).toBeInTheDocument();
  });

  it("resets selection on query change and ignores stationary hover", () => {
    const multiItems = [
      { id: "s1", label: "pr-review", description: "Review", group: "agent" as const },
      { id: "s4", label: "ui-design-mocks", description: "Mocks", group: "workspace" as const },
    ];
    const command = vi.fn();
    const ref = createRef<SkillPickerListRef>();
    const { container, rerender } = render(
      <I18nWrapper>
        <SkillPickerList ref={ref} items={multiItems} query="" command={command} mode="execute" />
      </I18nWrapper>,
    );

    const selectedText = () =>
      Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
        (b) => b.dataset.selected === "true",
      )?.textContent ?? "";

    const secondBtn = container.querySelectorAll<HTMLButtonElement>("button")[1]!;
    fireEvent.mouseEnter(secondBtn, { clientX: 60, clientY: 60 });
    fireEvent.mouseMove(secondBtn, { clientX: 60, clientY: 60 });
    expect(selectedText()).toContain("$pr-review");

    fireEvent.mouseMove(secondBtn, { clientX: 65, clientY: 60 });
    expect(selectedText()).toContain("$ui-design-mocks");

    rerender(
      <I18nWrapper>
        <SkillPickerList ref={ref} items={multiItems} query="pr" command={command} mode="execute" />
      </I18nWrapper>,
    );
    expect(selectedText()).toContain("$pr-review");
    act(() => {
      ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Enter" }) });
    });
    expect(command).toHaveBeenCalledWith(expect.objectContaining({ id: "s1", label: "pr-review" }));
  });
});

describe("skill suggestion guards", () => {
  it("never triggers inside a code block or inline code mark", () => {
    const codeBlockEditor = new Editor({
      extensions: [StarterKit],
      content: "<pre><code>$s</code></pre>",
    });
    expect(isDollarBoundary(codeBlockEditor.state.doc, 1)).toBe(false);
    codeBlockEditor.destroy();

    const inlineCodeEditor = new Editor({
      extensions: [StarterKit],
      content: "<p><code>$s</code></p>",
    });
    expect(isDollarBoundary(inlineCodeEditor.state.doc, 1)).toBe(false);
    inlineCodeEditor.destroy();

    // Leading edge of an inline code span right after plain text ("Run " + `$s`):
    // `$pos.marks()` reflects "Run " (plain), while `$pos.nodeAfter` carries `code`.
    const midLineInlineCode = new Editor({
      extensions: [StarterKit],
      content: "<p>Run <code>$s</code></p>",
    });
    expect(isDollarBoundary(midLineInlineCode.state.doc, 5)).toBe(false);
    midLineInlineCode.destroy();

    const plainEditor = new Editor({
      extensions: [StarterKit],
      content: "<p>run $s</p>",
    });
    expect(isDollarBoundary(plainEditor.state.doc, 5)).toBe(true);
    plainEditor.destroy();
  });

  it("evaluates shouldShow against transaction.doc without throwing at end of document", () => {
    const editor = new Editor({
      extensions: [
        StarterKit,
        SuggestionTriggerArmingExtension,
        createSkillSuggestionExtension({
          getTargetSkills: () => [
            { id: "s1", name: "skill-demo", description: "demo", enabled: true },
          ],
        }),
      ],
      content: "<p>hello</p>",
    });

    // Append a new paragraph with "$" whose start position exceeds the prior doc size.
    const triggerFrom = editor.state.doc.content.size + 1;
    const tr = armSuggestionTrigger(
      editor.state.tr.insert(
        editor.state.doc.content.size,
        editor.state.schema.nodes.paragraph!.create(null, editor.state.schema.text("$")),
      ),
      triggerFrom,
    );
    expect(() => editor.view.dispatch(tr)).not.toThrow();
    editor.destroy();
  });

  it("does not recursively refetch workspace skills on 429 failure and recovers on retry", async () => {
    setCurrentWorkspace("ws-retry-slug", "ws-skill-retry-test");
    // Use an active retry policy (mirroring app defaults) to verify that
    // failure updates never recursively re-trigger prefetchQuery.
    const queryClient = new QueryClient({
      defaultOptions: {
        queries: {
          retry: 1,
          retryDelay: 5,
        },
      },
    });
    const err429 = Object.assign(new Error("Too Many Requests"), { status: 429 });
    listSkillsMock.mockReset();
    listSkillsMock
      // Initial attempt + 1 QueryClient retry both fail with 429:
      .mockRejectedValueOnce(err429)
      .mockRejectedValueOnce(err429)
      // Next open recovers:
      .mockResolvedValueOnce([
        {
          id: "s-recovered",
          workspace_id: "ws-skill-retry-test",
          name: "recovered-skill",
          description: "Loaded after recovery",
          visibility: "workspace",
          created_by: "u-1",
          created_at: "2026-01-01T00:00:00Z",
          updated_at: "2026-01-01T00:00:00Z",
        },
      ]);

    const mount = document.createElement("div");
    document.body.appendChild(mount);

    const editor = new Editor({
      element: mount,
      extensions: [
        StarterKit,
        SuggestionTriggerArmingExtension,
        createSkillSuggestionExtension({
          queryClient,
          mode: "execute",
          getTargetSkills: () => [],
        }),
      ],
      content: "<p></p>",
    });

    try {
      // First open with cold cache: triggers ONE prefetchQuery (1 initial + 1 configured retry = 2 calls).
      const tr1 = armSuggestionTrigger(editor.state.tr.insertText("$", 1), 1);
      editor.view.dispatch(tr1);

      await waitFor(() => {
        expect(listSkillsMock).toHaveBeenCalledTimes(2);
      });
      // Wait past multiple retry cycles to confirm ZERO recursive refetches occur.
      await new Promise((r) => setTimeout(r, 40));
      expect(listSkillsMock).toHaveBeenCalledTimes(2);

      // Close the suggestion by deleting `$`, then re-open `$` after API recovers.
      editor.view.dispatch(editor.state.tr.delete(1, 2));
      const tr2 = armSuggestionTrigger(editor.state.tr.insertText("$", 1), 1);
      editor.view.dispatch(tr2);

      await waitFor(() => {
        expect(listSkillsMock).toHaveBeenCalledTimes(3);
      });
      await waitFor(() => {
        const cached = queryClient.getQueryData<Array<{ name: string }>>(
          workspaceKeys.skills("ws-skill-retry-test"),
        );
        expect(cached?.map((s) => s.name)).toEqual(["recovered-skill"]);
      });
      expect(listSkillsMock).toHaveBeenCalledTimes(3);
    } finally {
      editor.destroy();
      mount.remove();
      queryClient.clear();
      listSkillsMock.mockReset();
      setCurrentWorkspace(null, null);
    }
  });

  it("accepts the highlighted skill on Enter before submitShortcut when onEnter saves (annotation composer)", async () => {
    setCurrentWorkspace("ws-enter-slug", "ws-skill-enter-test");
    const queryClient = new QueryClient();
    queryClient.setQueryData(workspaceKeys.skills("ws-skill-enter-test"), [
      {
        id: "skill-1",
        workspace_id: "ws-skill-enter-test",
        name: "pr-review",
        description: "Code review workflow",
        visibility: "workspace",
        created_by: "u-1",
        created_at: "2026-01-01T00:00:00Z",
        updated_at: "2026-01-01T00:00:00Z",
      },
    ]);

    const save = vi.fn();
    const editor = new Editor({
      extensions: createEditorExtensions({
        queryClient,
        onEnterRef: { current: save },
        onUploadFileRef: { current: undefined },
      }),
      content: "<p></p>",
    });
    const { unmount } = render(
      <I18nWrapper>
        <EditorContent editor={editor} />
      </I18nWrapper>,
    );

    try {
      await act(async () => {
        editor.commands.focus("end");
        const tr = armSuggestionTrigger(editor.state.tr.insertText("$", 1), 1);
        editor.view.dispatch(tr);
      });

      await waitFor(() => {
        expect(screen.getByRole("button", { name: /pr-review/ })).toBeInTheDocument();
      });

      // Plain Enter while the picker has a highlighted skill must insert the skill, not save "$".
      await act(async () => {
        fireEvent.keyDown(editor.view.dom, { key: "Enter" });
      });

      expect(save).not.toHaveBeenCalled();
      let insertedLabel: string | null = null;
      editor.state.doc.descendants((node) => {
        if (node.type.name === "slashCommand") {
          insertedLabel = String(node.attrs.label ?? "");
        }
      });
      expect(insertedLabel).toBe("pr-review");

      // Once the picker is closed, plain Enter saves normally.
      await act(async () => {
        fireEvent.keyDown(editor.view.dom, { key: "Enter" });
      });
      expect(save).toHaveBeenCalledTimes(1);
    } finally {
      unmount();
      editor.destroy();
      queryClient.clear();
      setCurrentWorkspace(null, null);
    }
  });

  it("accepts the highlighted skill on Enter before submitShortcut when Send is bound to Enter", async () => {
    setCurrentWorkspace("ws-send-enter-slug", "ws-skill-send-enter-test");
    const prevSend = useShortcutStore.getState().overrides.send;
    useShortcutStore.getState().setShortcut("send", createShortcutChord("Enter"));

    const queryClient = new QueryClient();
    queryClient.setQueryData(workspaceKeys.skills("ws-skill-send-enter-test"), [
      {
        id: "skill-2",
        workspace_id: "ws-skill-send-enter-test",
        name: "deploy-check",
        description: "Pre-deploy check",
        visibility: "workspace",
        created_by: "u-1",
        created_at: "2026-01-01T00:00:00Z",
        updated_at: "2026-01-01T00:00:00Z",
      },
    ]);

    const submit = vi.fn();
    const editor = new Editor({
      extensions: createEditorExtensions({
        queryClient,
        onSubmitRef: { current: submit },
        onUploadFileRef: { current: undefined },
      }),
      content: "<p></p>",
    });
    const { unmount } = render(
      <I18nWrapper>
        <EditorContent editor={editor} />
      </I18nWrapper>,
    );

    try {
      await act(async () => {
        editor.commands.focus("end");
        const tr = armSuggestionTrigger(editor.state.tr.insertText("$", 1), 1);
        editor.view.dispatch(tr);
      });

      await waitFor(() => {
        expect(screen.getByRole("button", { name: /deploy-check/ })).toBeInTheDocument();
      });

      await act(async () => {
        fireEvent.keyDown(editor.view.dom, { key: "Enter" });
      });

      expect(submit).not.toHaveBeenCalled();
      let insertedLabel: string | null = null;
      editor.state.doc.descendants((node) => {
        if (node.type.name === "slashCommand") {
          insertedLabel = String(node.attrs.label ?? "");
        }
      });
      expect(insertedLabel).toBe("deploy-check");

      await act(async () => {
        fireEvent.keyDown(editor.view.dom, { key: "Enter" });
      });
      expect(submit).toHaveBeenCalledTimes(1);
    } finally {
      if (prevSend) {
        useShortcutStore.getState().setShortcut("send", prevSend);
      } else {
        useShortcutStore.getState().resetShortcut("send");
      }
      unmount();
      editor.destroy();
      queryClient.clear();
      setCurrentWorkspace(null, null);
    }
  });

  it("accepts the highlighted skill on Mod+Enter, and sends the typed text once Escape closes the picker", async () => {
    setCurrentWorkspace("ws-mod-enter-slug", "ws-skill-mod-enter-test");
    const queryClient = new QueryClient();
    queryClient.setQueryData(workspaceKeys.skills("ws-skill-mod-enter-test"), [
      {
        id: "skill-3",
        workspace_id: "ws-skill-mod-enter-test",
        name: "release-notes",
        description: "Draft release notes",
        visibility: "workspace",
        created_by: "u-1",
        created_at: "2026-01-01T00:00:00Z",
        updated_at: "2026-01-01T00:00:00Z",
      },
    ]);
    const modEnter = {
      key: "Enter",
      ...(getShortcutPlatform() === "macos" ? { metaKey: true } : { ctrlKey: true }),
    };

    const sent: string[] = [];
    const editor = new Editor({
      extensions: createEditorExtensions({
        queryClient,
        onSubmitRef: { current: () => sent.push(editor.getText()) },
        onUploadFileRef: { current: undefined },
      }),
      content: "<p></p>",
    });
    const { unmount } = render(
      <I18nWrapper>
        <EditorContent editor={editor} />
      </I18nWrapper>,
    );
    const typeTrigger = () =>
      act(async () => {
        editor.commands.setContent("<p></p>");
        editor.commands.focus("end");
        editor.view.dispatch(armSuggestionTrigger(editor.state.tr.insertText("use $rel", 1), 5));
      });
    const press = (init: KeyboardEventInit) =>
      act(async () => {
        fireEvent.keyDown(editor.view.dom, init);
      });

    try {
      await typeTrigger();
      await screen.findByRole("button", { name: /release-notes/ });
      await press(modEnter);
      expect(sent).toEqual([]);
      expect(editor.getJSON().content?.[0]?.content?.map((node) => node.type)).toContain(
        "slashCommand",
      );

      await typeTrigger();
      await screen.findByRole("button", { name: /release-notes/ });
      await press({ key: "Escape" });
      expect(screen.queryByRole("button", { name: /release-notes/ })).not.toBeInTheDocument();
      await press(modEnter);
      expect(sent).toEqual(["use $rel"]);
    } finally {
      unmount();
      editor.destroy();
      queryClient.clear();
      setCurrentWorkspace(null, null);
    }
  });
});
