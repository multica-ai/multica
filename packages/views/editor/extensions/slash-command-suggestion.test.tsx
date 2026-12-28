import { act, fireEvent, render } from "@testing-library/react";
import { createRef, type ReactNode } from "react";
import { beforeAll, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import enEditor from "../../locales/en/editor.json";

const TEST_RESOURCES = {
  en: { editor: enEditor },
};

function I18nWrapper({ children }: { children: ReactNode }) {
  return (
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      {children}
    </I18nProvider>
  );
}

beforeAll(() => {
  Element.prototype.scrollIntoView = vi.fn();
});

import {
  SlashCommandList,
  type SlashCommandListRef,
  type SlashCommandItem,
  buildBuiltinCommandItems,
  BUILTIN_COMMANDS,
  createBuiltinCommandSuggestion,
  QUICK_ACTION_ITEM_PREFIX,
} from "./slash-command-suggestion";

describe("SlashCommandList keyboard handling", () => {
  it("lets Enter and arrow keys fall through when there are no selectable items", () => {
    const ref = createRef<SlashCommandListRef>();

    render(
      <I18nWrapper>
        <SlashCommandList ref={ref} items={[]} query="" command={vi.fn()} />
      </I18nWrapper>,
    );

    expect(
      ref.current?.onKeyDown({
        event: new KeyboardEvent("keydown", { key: "Enter" }),
      }),
    ).toBe(false);
    expect(
      ref.current?.onKeyDown({
        event: new KeyboardEvent("keydown", { key: "Enter", metaKey: true }),
      }),
    ).toBe(false);
    expect(
      ref.current?.onKeyDown({
        event: new KeyboardEvent("keydown", { key: "ArrowUp" }),
      }),
    ).toBe(false);
    expect(
      ref.current?.onKeyDown({
        event: new KeyboardEvent("keydown", { key: "ArrowDown" }),
      }),
    ).toBe(false);
  });

  it("handles Enter and arrow keys when selectable items exist", () => {
    const ref = createRef<SlashCommandListRef>();
    const command = vi.fn();
    const selectableItems: SlashCommandItem[] = [
      { id: "s1", label: "deploy", description: "Ship changes" },
      { id: "s2", label: "review", description: "Review code" },
    ];

    render(
      <I18nWrapper>
        <SlashCommandList
          ref={ref}
          items={selectableItems}
          query=""
          command={command}
        />
      </I18nWrapper>,
    );

    expect(
      ref.current?.onKeyDown({
        event: new KeyboardEvent("keydown", { key: "ArrowUp" }),
      }),
    ).toBe(true);
    expect(
      ref.current?.onKeyDown({
        event: new KeyboardEvent("keydown", { key: "ArrowDown" }),
      }),
    ).toBe(true);
    expect(
      ref.current?.onKeyDown({
        event: new KeyboardEvent("keydown", { key: "Enter" }),
      }),
    ).toBe(true);
    expect(command).toHaveBeenCalledWith(selectableItems[0]);
  });

  // MUL-5495: same Ctrl aliases the command bar (cmdk) accepts, so the slash
  // picker navigates like every other list in the product.
  it("navigates with Ctrl+N/J and Ctrl+P/K, and leaves the bare letters alone", () => {
    const ref = createRef<SlashCommandListRef>();
    const command = vi.fn();
    const selectableItems: SlashCommandItem[] = [
      { id: "s1", label: "deploy", description: "Ship changes" },
      { id: "s2", label: "review", description: "Review code" },
      { id: "s3", label: "note", description: "Leave a note" },
    ];

    render(
      <I18nWrapper>
        <SlashCommandList
          ref={ref}
          items={selectableItems}
          query=""
          command={command}
        />
      </I18nWrapper>,
    );

    const highlightedLabel = () => {
      const buttons = Array.from(document.querySelectorAll<HTMLButtonElement>("button"));
      return buttons.find((b) => b.classList.contains("bg-accent"))?.textContent ?? "";
    };
    let handled: boolean | undefined;
    const press = (init: KeyboardEventInit) =>
      act(() => {
        handled = ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", init) });
      });

    press({ key: "n", ctrlKey: true });
    expect(handled).toBe(true);
    expect(highlightedLabel()).toContain("/review");

    press({ key: "j", ctrlKey: true });
    expect(highlightedLabel()).toContain("/note");

    press({ key: "p", ctrlKey: true });
    expect(highlightedLabel()).toContain("/review");

    press({ key: "k", ctrlKey: true });
    expect(highlightedLabel()).toContain("/deploy");

    // Bare letters stay query characters — "/note" must remain typeable.
    press({ key: "n" });
    expect(handled).toBe(false);
    expect(highlightedLabel()).toContain("/deploy");

    press({ key: "Enter" });
    expect(command).toHaveBeenCalledWith(selectableItems[0]);
  });

  // MUL-3685: plain Tab accepts the highlighted item like Enter; Shift+Tab and
  // modifier+Tab fall through so reverse focus / OS switching are preserved.
  it("accepts the highlighted item on plain Tab, ignoring Shift/modifier+Tab", () => {
    const ref = createRef<SlashCommandListRef>();
    const command = vi.fn();
    const selectableItems: SlashCommandItem[] = [
      { id: "s1", label: "deploy", description: "Ship changes" },
      { id: "s2", label: "review", description: "Review code" },
    ];

    render(
      <I18nWrapper>
        <SlashCommandList
          ref={ref}
          items={selectableItems}
          query=""
          command={command}
        />
      </I18nWrapper>,
    );

    const press = (init: KeyboardEventInit) =>
      ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", init) });

    expect(press({ key: "Tab", shiftKey: true })).toBe(false);
    expect(press({ key: "Tab", metaKey: true })).toBe(false);
    expect(command).not.toHaveBeenCalled();

    expect(press({ key: "Tab" })).toBe(true);
    expect(command).toHaveBeenCalledWith(selectableItems[0]);
  });

  it("lets Tab fall through when there are no selectable items, like Enter", () => {
    const ref = createRef<SlashCommandListRef>();

    render(
      <I18nWrapper>
        <SlashCommandList ref={ref} items={[]} query="" command={vi.fn()} />
      </I18nWrapper>,
    );

    expect(
      ref.current?.onKeyDown({
        event: new KeyboardEvent("keydown", { key: "Tab" }),
      }),
    ).toBe(false);
  });
});

describe("SlashCommandList empty states", () => {
  it("renders nothing on empty items so `/` in prose stays unobtrusive", () => {
    const { container } = render(
      <I18nWrapper>
        <SlashCommandList items={[]} query="6" command={vi.fn()} />
      </I18nWrapper>,
    );

    // No popup box on a non-matching `/` (e.g. typing a date like 6/8).
    expect(container).toBeEmptyDOMElement();
  });
});

describe("buildBuiltinCommandItems", () => {
  it("returns quick actions ahead of /note for an empty query", () => {
    const actions = [{ id: "qa-1", name: "Request changes", description: "Review this" }];

    expect(buildBuiltinCommandItems("", actions)).toEqual([
      { id: "quick-action:qa-1", label: "Request changes", description: "Review this" },
      BUILTIN_COMMANDS[0],
    ]);
  });

  it("filters quick actions and built-ins together", () => {
    expect(buildBuiltinCommandItems(
      "no",
      [
        { id: "qa-1", name: "notify", description: "Notify the team" },
        { id: "qa-2", name: "review", description: "Review this" },
      ],
    )).toEqual([
      { id: "quick-action:qa-1", label: "notify", description: "Notify the team" },
      BUILTIN_COMMANDS[0],
    ]);
  });

  it("reserves /note when quick actions exceed the shared item cap", () => {
    const actions = Array.from({ length: 25 }, (_, index) => ({
      id: `qa-${index}`,
      name: `notify-${index}`,
      description: "Send update",
    }));

    const result = buildBuiltinCommandItems("no", actions);
    expect(result).toHaveLength(20);
    expect(result.at(-1)?.id).toBe("note");
  });

  it("includes /note while the query is a prefix of the label", () => {
    expect(buildBuiltinCommandItems("no").map((c) => c.id)).toEqual(["note"]);
    expect(buildBuiltinCommandItems("NOTE").map((c) => c.id)).toEqual(["note"]);
  });

  it("matches the label as a prefix only — not the description", () => {
    // "agent" appears in the description but is not a label prefix.
    expect(buildBuiltinCommandItems("agent")).toEqual([]);
    // A non-prefix substring of the label does not match either.
    expect(buildBuiltinCommandItems("ote")).toEqual([]);
  });

  it("returns nothing for a query that matches no command", () => {
    expect(buildBuiltinCommandItems("zzz", [])).toEqual([]);
  });

  it("appends agent runtime commands as their own group and filters them", () => {
    const agentCommands = [
      { name: "review", description: "Review the diff" },
      { name: "compact" },
    ];

    expect(buildBuiltinCommandItems("", [], agentCommands, [])).toEqual([
      { id: "agent-command:review", label: "review", description: "Review the diff" },
      { id: "agent-command:compact", label: "compact", description: undefined },
    ]);
    // Substring filter, matching the quick-actions behavior.
    expect(
      buildBuiltinCommandItems("comp", [], agentCommands, []).map((c) => c.id),
    ).toEqual(["agent-command:compact"]);
    // Chat composers hide the issue-comment built-ins entirely.
    expect(buildBuiltinCommandItems("no", [], agentCommands, [])).toEqual([]);
  });

  it("caps agent commands together with the other groups", () => {
    const agentCommands = Array.from({ length: 25 }, (_, index) => ({
      name: `cmd-${index}`,
    }));

    const result = buildBuiltinCommandItems("cmd-", [], agentCommands, []);
    expect(result).toHaveLength(20);
    expect(result[0]?.id).toBe("agent-command:cmd-0");
  });
});

describe("SlashCommandList built-in command rendering", () => {
  it("renders the localized description for a built-in command", () => {
    const { getByText } = render(
      <I18nWrapper>
        <SlashCommandList
          items={buildBuiltinCommandItems("")}
          query=""
          command={vi.fn()}
        />
      </I18nWrapper>,
    );

    expect(getByText("/note")).toBeInTheDocument();
    expect(
      getByText("Add a note — won't trigger any agents"),
    ).toBeInTheDocument();
  });
});


describe("builtin `/` menu — cached quick action content", () => {
  const range = { from: 0, to: 7 };
  const item = { id: `${QUICK_ACTION_ITEM_PREFIX}qa-1`, label: "review" };

  function fakeEditor() {
    const chain = {
      focus: vi.fn(() => chain),
      command: vi.fn(() => chain),
      insertContentAt: vi.fn(() => chain),
      run: vi.fn(() => true),
    };
    return {
      chain,
      editor: {
        chain: () => chain,
        view: { state: { selection: { $to: { nodeAfter: null } } } },
      },
    };
  }

  it("replaces the command range synchronously and parses mention markdown", () => {
    const selection = window.getSelection()!;
    const collapse = vi.spyOn(selection, "collapseToEnd").mockImplementation(() => {});
    const { editor, chain } = fakeEditor();
    const content = "[@Reviewer](mention://agent/agent-id)\n\nReview this";
    const getQuickActionContent = vi.fn(() => content);
    const suggestion = createBuiltinCommandSuggestion({ getQuickActionContent });

    suggestion.command!({ editor, range, props: item } as never);

    expect(getQuickActionContent).toHaveBeenCalledWith("qa-1");
    expect(chain.insertContentAt).toHaveBeenCalledWith(range, content, { contentType: "markdown" });
    expect(chain.run).toHaveBeenCalledOnce();
    collapse.mockRestore();
  });

  it("leaves the command untouched when content is unavailable", () => {
    const { editor, chain } = fakeEditor();
    const suggestion = createBuiltinCommandSuggestion({ getQuickActionContent: () => "" });

    suggestion.command!({ editor, range, props: item } as never);

    expect(chain.insertContentAt).not.toHaveBeenCalled();
  });

  it("keeps /note as plain text", () => {
    const selection = window.getSelection()!;
    const collapse = vi.spyOn(selection, "collapseToEnd").mockImplementation(() => {});
    const { editor, chain } = fakeEditor();
    const suggestion = createBuiltinCommandSuggestion();

    suggestion.command!({ editor, range, props: { id: "note", label: "note" } } as never);

    expect(chain.insertContentAt).toHaveBeenCalledWith(range, [
      { type: "text", text: "/note " },
    ]);
    collapse.mockRestore();
  });
});

describe("SlashCommandList selection and hover guard", () => {
  it("resets selection to the first item when query changes and ignores stationary hover", () => {
    const list: SlashCommandItem[] = [
      { id: "s1", label: "deploy", description: "Ship changes" },
      { id: "s2", label: "review", description: "Review code" },
    ];
    const command = vi.fn();
    const ref = createRef<SlashCommandListRef>();

    const { container, rerender } = render(
      <I18nWrapper>
        <SlashCommandList ref={ref} items={list} query="" command={command} />
      </I18nWrapper>,
    );

    const selectedLabel = () =>
      Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
        (b) => b.dataset.selected === "true",
      )?.textContent ?? "";

    const secondBtn = container.querySelectorAll<HTMLButtonElement>("button")[1]!;
    fireEvent.mouseEnter(secondBtn, { clientX: 80, clientY: 90 });
    fireEvent.mouseMove(secondBtn, { clientX: 80, clientY: 90 });
    expect(selectedLabel()).toContain("/deploy");

    // Genuine pointer move selects /review.
    fireEvent.mouseMove(secondBtn, { clientX: 84, clientY: 90 });
    expect(selectedLabel()).toContain("/review");

    // Typing narrows the query and synchronously resets selection back to row 0.
    rerender(
      <I18nWrapper>
        <SlashCommandList ref={ref} items={list} query="d" command={command} />
      </I18nWrapper>,
    );
    expect(selectedLabel()).toContain("/deploy");
    act(() => {
      ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Enter" }) });
    });
    expect(command).toHaveBeenCalledWith(expect.objectContaining({ id: "s1", label: "deploy" }));
  });
});
