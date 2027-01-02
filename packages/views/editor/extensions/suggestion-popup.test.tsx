import { Extension, Editor } from "@tiptap/core";
import { EditorContent } from "@tiptap/react";
import StarterKit from "@tiptap/starter-kit";
import { Suggestion, type SuggestionProps } from "@tiptap/suggestion";
import { PluginKey } from "@tiptap/pm/state";
import { forwardRef, useImperativeHandle, useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { useAppearanceStore } from "@multica/core/appearance";
import { ContextMenu, ContextMenuContent, ContextMenuItem } from "@multica/ui/components/ui/context-menu";
import { contextMenuOriginRef } from "@multica/ui/lib/context-menu-origin";
import {
  createSuggestionPopupRender,
  usePointerHoverGuard,
  useScopedSelectionKey,
} from "./suggestion-popup";
import { isPickerAcceptKey } from "../../common/picker-keys";
import { PatchedListItem } from "./list-item";

interface TestItem {
  id: string;
  label: string;
}

interface TestListRef {
  onKeyDown: (props: { event: KeyboardEvent }) => boolean;
}

interface TestListProps {
  items: TestItem[];
  command: (item: TestItem) => void;
}

const TestSuggestionList = forwardRef<TestListRef, TestListProps>(
  function TestSuggestionList({ items, command }, ref) {
    useImperativeHandle(ref, () => ({
      onKeyDown: () => false,
    }));

    return (
      <div data-testid="suggestion-popup">
        {items.map((item) => (
          <button key={item.id} type="button" onClick={() => command(item)}>
            {item.label}
          </button>
        ))}
      </div>
    );
  },
);

let editor: Editor | null = null;

afterEach(() => {
  act(() => {
    editor?.destroy();
  });
  editor = null;
  document.body.innerHTML = "";
});

function makeEditor(char: "@" | "/", opts?: { bottomSheetBelowPx?: number }) {
  const pluginKey = new PluginKey(`test-${char}-suggestion`);
  const item = char === "@"
    ? { id: "u1", label: "Alice" }
    : { id: "s1", label: "ship" };

  const TestSuggestionExtension = Extension.create({
    name: `testSuggestion${char}`,
    addProseMirrorPlugins() {
      return [
        Suggestion<TestItem, TestItem>({
          editor: this.editor,
          char,
          pluginKey,
          items: () => [item],
          command: ({ editor: ed, range, props }) => {
            ed.commands.insertContentAt(range, `${char}${props.label}`);
          },
          render: createSuggestionPopupRender<TestItem, TestItem, TestListRef, TestListProps>({
            pluginKey,
            component: TestSuggestionList,
            getProps: (props: SuggestionProps<TestItem, TestItem>) => ({
              items: props.items,
              command: props.command,
            }),
            onKeyDown: (ref, props) => ref?.onKeyDown(props) ?? false,
            bottomSheetBelowPx: opts?.bottomSheetBelowPx,
          }),
        }),
      ];
    },
  });

  editor = new Editor({
    extensions: [StarterKit, TestSuggestionExtension],
    content: "",
  });
  render(<EditorContent editor={editor} />);
  return editor;
}

async function triggerSuggestion(ed: Editor, text: string) {
  await act(async () => {
    ed.commands.focus("end");
    ed.commands.insertContent(text);
  });
  await waitFor(() => {
    expect(screen.getByTestId("suggestion-popup")).toBeInTheDocument();
  });
}

async function expectPopupClosed() {
  await waitFor(() => {
    expect(screen.queryByTestId("suggestion-popup")).not.toBeInTheDocument();
  });
}

describe("createSuggestionPopupRender", () => {
  it("marks its portal with the editor surface owner", async () => {
    const ed = makeEditor("@");
    ed.view.dom.parentElement!.setAttribute("data-editor-overlay-owner", "selection-draft");
    await triggerSuggestion(ed, "@a");
    expect(screen.getByTestId("suggestion-popup").closest("[data-editor-overlay-owner]"))
      .toHaveAttribute("data-editor-overlay-owner", "selection-draft");
  });

  it.each(["@", "/"] as const)(
    "closes the %s popup through a real pluginKey on outside pointerdown",
    async (char) => {
      const ed = makeEditor(char);
      await triggerSuggestion(ed, `${char}a`);

      const outside = document.createElement("button");
      document.body.appendChild(outside);
      act(() => {
        fireEvent.pointerDown(outside);
      });

      await expectPopupClosed();
    },
  );

  it.each(["@", "/"] as const)(
    "closes the %s popup through a real pluginKey on outside focusin",
    async (char) => {
      const ed = makeEditor(char);
      await triggerSuggestion(ed, `${char}a`);

      const outside = document.createElement("input");
      document.body.appendChild(outside);
      act(() => {
        fireEvent.focusIn(outside);
      });

      await expectPopupClosed();
    },
  );

  it.each(["@", "/"] as const)(
    "closes the %s popup through a real pluginKey on window blur",
    async (char) => {
      const ed = makeEditor(char);
      await triggerSuggestion(ed, `${char}a`);

      act(() => {
        fireEvent.blur(window);
      });

      await expectPopupClosed();
    },
  );

  it.each(["@", "/"] as const)(
    "can reopen the %s popup after an explicit exit",
    async (char) => {
      const ed = makeEditor(char);
      await triggerSuggestion(ed, `${char}a`);

      const outside = document.createElement("button");
      document.body.appendChild(outside);
      fireEvent.pointerDown(outside);
      await expectPopupClosed();

      await act(async () => {
        ed.commands.insertContent(` ${char}b`);
      });

      await waitFor(() => {
        expect(screen.getByTestId("suggestion-popup")).toBeInTheDocument();
      });
    },
  );

  it("stays open while a context menu opened in the editor takes focus and runs an item", async () => {
    const ed = makeEditor("@");
    await triggerSuggestion(ed, "@a");
    const paste = vi.fn();
    function EditMenu() {
      const [open, setOpen] = useState(true);
      return (
        <ContextMenu open={open} onOpenChange={setOpen}>
          <ContextMenuContent ref={contextMenuOriginRef(ed.view.dom)}>
            <ContextMenuItem onClick={paste}>Paste</ContextMenuItem>
          </ContextMenuContent>
        </ContextMenu>
      );
    }
    render(<EditMenu />);

    const menu = await screen.findByRole("menu");
    await waitFor(() => expect(menu.contains(document.activeElement)).toBe(true));
    const item = screen.getByRole("menuitem", { name: "Paste" });
    fireEvent.pointerDown(item, { button: 0 });
    fireEvent.click(item);

    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
    expect(paste).toHaveBeenCalledTimes(1);
    expect(screen.getByTestId("suggestion-popup")).toBeInTheDocument();
  });

  it.each(["@", "/"] as const)(
    "keeps the %s popup open long enough for candidate row clicks to insert",
    async (char) => {
      const ed = makeEditor(char);
      await triggerSuggestion(ed, `${char}a`);

      const label = char === "@" ? "Alice" : "ship";
      const row = screen.getByRole("button", { name: label });
      act(() => {
        fireEvent.pointerDown(row);
        fireEvent.click(row);
      });

      await waitFor(() => {
        expect(ed.getText()).toContain(`${char}${label}`);
      });
    },
  );
});

// ---------------------------------------------------------------------------
// The bottom sheet anchors to the viewport and never runs the floating-ui
// `size` middleware, so the shell would keep its 420px fallback and overflow
// short viewports. Publish min(420, innerHeight - 24) (12px margin per side).
// ---------------------------------------------------------------------------

describe("bottom sheet viewport clamp", () => {
  const realInnerHeight = window.innerHeight;

  afterEach(() => {
    Object.defineProperty(window, "innerHeight", {
      configurable: true,
      value: realInnerHeight,
    });
  });

  function sheetPopup(): HTMLDivElement {
    const popup = [...document.body.children].find(
      (el): el is HTMLDivElement =>
        el instanceof HTMLDivElement && el.dataset.sheet === "true",
    );
    expect(popup).toBeDefined();
    return popup!;
  }

  it("clamps the sheet shell to innerHeight − 24 on short viewports", async () => {
    Object.defineProperty(window, "innerHeight", {
      configurable: true,
      value: 400,
    });
    const ed = makeEditor("@", { bottomSheetBelowPx: 768 });
    await triggerSuggestion(ed, "@a");

    expect(
      sheetPopup().style.getPropertyValue("--suggestion-available-height"),
    ).toBe("376px");
  });

  it("keeps the 420px design max on tall-enough viewports", async () => {
    Object.defineProperty(window, "innerHeight", {
      configurable: true,
      value: 900,
    });
    const ed = makeEditor("@", { bottomSheetBelowPx: 768 });
    await triggerSuggestion(ed, "@a");

    expect(
      sheetPopup().style.getPropertyValue("--suggestion-available-height"),
    ).toBe("420px");
  });
});

// ---------------------------------------------------------------------------
// Under default motion (no reduced-motion preference), onStart hides the popup
// wrapper (`opacity: 0; pointer-events: none`) until positioned. Stub WAAPI
// because jsdom lacks Element.prototype.animate, exercising the exact browser
// path at 375px, 767px, and 768px.
// ---------------------------------------------------------------------------

describe("bottom sheet visibility and 767/768px boundary under default motion", () => {
  const realClientWidth = Object.getOwnPropertyDescriptor(
    document.documentElement,
    "clientWidth",
  );
  const realAnimate = Object.getOwnPropertyDescriptor(
    HTMLElement.prototype,
    "animate",
  );
  const realMatchMedia = Object.getOwnPropertyDescriptor(window, "matchMedia");
  const realReduceMotion = useAppearanceStore.getState().reduceMotion;
  let animateSpy: ReturnType<typeof vi.fn>;

  function setClientWidth(width: number) {
    Object.defineProperty(document.documentElement, "clientWidth", {
      configurable: true,
      value: width,
    });
  }

  function popupWrapper(): HTMLDivElement {
    const popup = screen
      .getByTestId("suggestion-popup")
      .closest<HTMLDivElement>("[data-sheet]");
    expect(popup).toBeInstanceOf(HTMLDivElement);
    return popup!;
  }

  beforeEach(() => {
    useAppearanceStore.setState({ reduceMotion: false });
    Object.defineProperty(window, "matchMedia", {
      configurable: true,
      writable: true,
      value: vi.fn((query: string) => ({
        matches: false,
        media: query,
        onchange: null,
        addListener: vi.fn(),
        removeListener: vi.fn(),
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        dispatchEvent: vi.fn(),
      })),
    });
    animateSpy = vi.fn(() => {
      const anim = {
        onfinish: null as ((this: Animation, ev: AnimationPlaybackEvent) => unknown) | null,
        oncancel: null as ((this: Animation, ev: AnimationPlaybackEvent) => unknown) | null,
      };
      queueMicrotask(() => {
        anim.onfinish?.call(anim as unknown as Animation, {} as AnimationPlaybackEvent);
      });
      return anim as unknown as Animation;
    });
    Object.defineProperty(HTMLElement.prototype, "animate", {
      configurable: true,
      writable: true,
      value: animateSpy,
    });
  });

  afterEach(async () => {
    if (editor) {
      const active = editor;
      editor = null;
      act(() => {
        active.destroy();
      });
      await Promise.resolve();
    }
    if (realClientWidth) {
      Object.defineProperty(document.documentElement, "clientWidth", realClientWidth);
    }
    if (realAnimate) {
      Object.defineProperty(HTMLElement.prototype, "animate", realAnimate);
    } else {
      delete (HTMLElement.prototype as Partial<HTMLElement>).animate;
    }
    if (realMatchMedia) {
      Object.defineProperty(window, "matchMedia", realMatchMedia);
    } else {
      delete (window as Partial<Window>).matchMedia;
    }
    useAppearanceStore.setState({ reduceMotion: realReduceMotion });
  });

  it("reveals and allows clicking the bottom sheet at clientWidth = 767 with default motion", async () => {
    setClientWidth(767);
    const ed = makeEditor("@", { bottomSheetBelowPx: 768 });
    await triggerSuggestion(ed, "@");

    const popup = popupWrapper();
    expect(popup.dataset.sheet).toBe("true");
    expect(popup.dataset.side).toBe("top");
    expect(popup.style.opacity).toBe("");
    expect(popup.style.pointerEvents).toBe("");
    expect(animateSpy).toHaveBeenCalledTimes(1);

    // Updating the query while open must not replay the enter animation.
    await act(async () => {
      ed.commands.insertContent("a");
    });
    expect(animateSpy).toHaveBeenCalledTimes(1);

    const row = screen.getByRole("button", { name: "Alice" });
    act(() => {
      fireEvent.pointerDown(row);
      fireEvent.click(row);
    });
    await waitFor(() => {
      expect(ed.getText()).toContain("@Alice");
    });
  });

  it("renders a clickable bottom sheet at clientWidth = 375 with default motion", async () => {
    setClientWidth(375);
    const ed = makeEditor("@", { bottomSheetBelowPx: 768 });
    await triggerSuggestion(ed, "@");

    const popup = popupWrapper();
    expect(popup.dataset.sheet).toBe("true");
    expect(popup.style.bottom).toBe("12px");
    expect(popup.style.left).toBe("12px");
    expect(popup.style.right).toBe("12px");
    expect(popup.style.getPropertyValue("--mention-row-h")).toBe("56px");
    expect(popup.style.opacity).toBe("");
    expect(popup.style.pointerEvents).toBe("");

    const row = screen.getByRole("button", { name: "Alice" });
    act(() => {
      fireEvent.pointerDown(row);
      fireEvent.click(row);
    });
    await waitFor(() => {
      expect(ed.getText()).toContain("@Alice");
    });
  });

  it("keeps caret positioning and reveals at clientWidth = 768 with default motion", async () => {
    setClientWidth(768);
    const ed = makeEditor("@", { bottomSheetBelowPx: 768 });
    await triggerSuggestion(ed, "@");

    const popup = popupWrapper();
    await waitFor(() => {
      expect(popup.dataset.sheet).toBe("false");
      expect(popup.style.opacity).toBe("");
      expect(popup.style.pointerEvents).toBe("");
      expect(popup.style.bottom).toBe("");
      expect(popup.style.right).toBe("");
      expect(animateSpy).toHaveBeenCalledTimes(1);
    });

    const row = screen.getByRole("button", { name: "Alice" });
    act(() => {
      fireEvent.pointerDown(row);
      fireEvent.click(row);
    });
    await waitFor(() => {
      expect(ed.getText()).toContain("@Alice");
    });
  });

  it("keeps the 767px bottom sheet visible without animating under reduced motion", async () => {
    useAppearanceStore.setState({ reduceMotion: true });
    setClientWidth(767);
    const ed = makeEditor("@", { bottomSheetBelowPx: 768 });
    await triggerSuggestion(ed, "@");

    const popup = popupWrapper();
    expect(popup.dataset.sheet).toBe("true");
    expect(popup.style.opacity).toBe("");
    expect(popup.style.pointerEvents).toBe("");
    expect(animateSpy).not.toHaveBeenCalled();

    const row = screen.getByRole("button", { name: "Alice" });
    act(() => {
      fireEvent.pointerDown(row);
      fireEvent.click(row);
    });
    await waitFor(() => {
      expect(ed.getText()).toContain("@Alice");
    });
  });

  it("switches from bottom sheet to caret layout on resize from 767px to 768px", async () => {
    setClientWidth(767);
    const ed = makeEditor("@", { bottomSheetBelowPx: 768 });
    await triggerSuggestion(ed, "@");

    const popup = popupWrapper();
    expect(popup.dataset.sheet).toBe("true");
    expect(popup.style.opacity).toBe("");
    expect(popup.style.pointerEvents).toBe("");

    await act(async () => {
      setClientWidth(768);
      window.dispatchEvent(new Event("resize"));
    });

    await waitFor(() => {
      expect(popup.dataset.sheet).toBe("false");
      expect(popup.style.opacity).toBe("");
      expect(popup.style.pointerEvents).toBe("");
      expect(popup.style.bottom).toBe("");
      expect(popup.style.right).toBe("");
    });
  });
});

// ---------------------------------------------------------------------------
// Escape containment (MUL-5429): Escape while a picker is open must close ONLY
// the picker. ProseMirror calls preventDefault() for a handled key but never
// stops propagation, and Base UI's dismiss layer listens for Escape on
// `document` in the BUBBLE phase without consulting defaultPrevented — so
// without an explicit stopPropagation the same keypress also closed the host
// create-issue dialog and threw the draft away. The plain document listener
// below stands in for that dismiss layer.
// ---------------------------------------------------------------------------

describe("Escape containment while a picker is open", () => {
  function watchHostEscape() {
    const hostEscape = vi.fn();
    document.addEventListener("keydown", hostEscape);
    return {
      hostEscape,
      stop: () => document.removeEventListener("keydown", hostEscape),
    };
  }

  it.each(["@", "/"] as const)(
    "closes the %s popup on Escape without letting the key reach the host dialog",
    async (char) => {
      const ed = makeEditor(char);
      await triggerSuggestion(ed, `${char}a`);
      const { hostEscape, stop } = watchHostEscape();

      await act(async () => {
        fireEvent.keyDown(ed.view.dom, { key: "Escape" });
      });
      stop();

      await expectPopupClosed();
      expect(hostEscape).not.toHaveBeenCalled();
    },
  );

  it("still lets Escape reach the host when no picker is open", async () => {
    const ed = makeEditor("@");
    await act(async () => {
      ed.commands.focus("end");
    });
    const { hostEscape, stop } = watchHostEscape();

    await act(async () => {
      fireEvent.keyDown(ed.view.dom, { key: "Escape" });
    });
    stop();

    // With no picker open Escape is the host dialog's own close shortcut and
    // must keep working — the fix must not swallow Escape unconditionally.
    expect(hostEscape).toHaveBeenCalledTimes(1);
  });
});

// ---------------------------------------------------------------------------
// Plugin-order guard (MUL-3685): when a suggestion is open inside a list item,
// the suggestion layer's Tab handling must outrank PatchedListItem's
// Tab -> sinkListItem keymap. This replicates the real extension ordering and
// fires Tab through ProseMirror's actual handleKeyDown dispatch, so a future
// reorder that lets the list keymap win is caught here.
// ---------------------------------------------------------------------------

const AcceptOnTabList = forwardRef<TestListRef, TestListProps>(
  function AcceptOnTabList({ items, command }, ref) {
    useImperativeHandle(ref, () => ({
      // Mirror the real mention/slash lists: accept the highlighted row on the
      // shared accept keys (Enter / plain Tab), fall through otherwise.
      onKeyDown: ({ event }) => {
        if (isPickerAcceptKey(event)) {
          command(items[0]!);
          return true;
        }
        return false;
      },
    }));

    return (
      <div data-testid="suggestion-popup">
        {items.map((item) => (
          <button key={item.id} type="button" onClick={() => command(item)}>
            {item.label}
          </button>
        ))}
      </div>
    );
  },
);

function makeListEditor() {
  const pluginKey = new PluginKey("test-list-suggestion");
  const item: TestItem = { id: "u1", label: "Alice" };

  const TestListSuggestionExtension = Extension.create({
    name: "testListSuggestion",
    addProseMirrorPlugins() {
      return [
        Suggestion<TestItem, TestItem>({
          editor: this.editor,
          char: "@",
          pluginKey,
          items: () => [item],
          command: ({ editor: ed, range, props }) => {
            ed.commands.insertContentAt(range, `@${props.label}`);
          },
          render: createSuggestionPopupRender<TestItem, TestItem, TestListRef, TestListProps>({
            pluginKey,
            component: AcceptOnTabList,
            getProps: (props: SuggestionProps<TestItem, TestItem>) => ({
              items: props.items,
              command: props.command,
            }),
            onKeyDown: (ref, props) => ref?.onKeyDown(props) ?? false,
          }),
        }),
      ];
    },
  });

  editor = new Editor({
    // Mirror the real wiring (extensions/index.ts): StarterKit's stock list
    // item is disabled in favour of PatchedListItem, which binds
    // Tab -> sinkListItem / Shift-Tab -> liftListItem.
    extensions: [
      StarterKit.configure({ listItem: false }),
      PatchedListItem,
      TestListSuggestionExtension,
    ],
    content: "",
  });
  render(<EditorContent editor={editor} />);
  return editor;
}

// Build a two-item bullet list with the caret in the SECOND item. sinkListItem
// can only indent an item that has a PRECEDING sibling, so the cursor must be
// in item 2 for Tab -> sinkListItem to actually fire (Howard, MUL-3685 review):
// in the first item sink is a no-op, and the guard would pass even if the
// suggestion layer did nothing. Built from empty so `@` lands at the start of
// item 2's paragraph (a valid suggestion boundary) without HTML-parse quirks.
async function buildTwoItemList(ed: Editor) {
  await act(async () => {
    ed.commands.focus();
    ed.commands.toggleBulletList();
    ed.commands.insertContent("first");
    ed.commands.splitListItem("listItem");
  });
}

async function openPickerInSecondListItem(ed: Editor) {
  await buildTwoItemList(ed);
  await triggerSuggestion(ed, "@a");
}

describe("suggestion Tab priority over the list-item keymap", () => {
  it("sanity: a bare Tab in the second list item DOES sink it (guard is sink-capable)", async () => {
    const ed = makeListEditor();
    await buildTwoItemList(ed);

    await act(async () => {
      fireEvent.keyDown(ed.view.dom, { key: "Tab" });
    });

    // No picker open: PatchedListItem's Tab -> sinkListItem nests item 2 under
    // item 1, producing a second <ul>. This proves the doc/selection actually
    // lets sinkListItem fire, so the accept-wins assertion below is meaningful
    // rather than passing because sink was a no-op.
    expect(ed.getHTML().match(/<ul/g)?.length ?? 0).toBe(2);
  });

  it("accepts the highlighted row on Tab even when Tab would otherwise sink the item", async () => {
    const ed = makeListEditor();
    await openPickerInSecondListItem(ed);

    await act(async () => {
      fireEvent.keyDown(ed.view.dom, { key: "Tab" });
    });

    // Accept won over PatchedListItem's Tab -> sinkListItem: the mention text
    // was inserted and item 2 was NOT nested (still a single <ul>).
    await waitFor(() => {
      expect(ed.getText()).toContain("@Alice");
    });
    expect(ed.getHTML().match(/<ul/g)?.length ?? 0).toBe(1);
  });

  it("does not accept on Shift+Tab inside a list item — reverse nav is preserved", async () => {
    const ed = makeListEditor();
    await openPickerInSecondListItem(ed);

    await act(async () => {
      fireEvent.keyDown(ed.view.dom, { key: "Tab", shiftKey: true });
    });

    // Shift+Tab is not an accept key, so the suggestion never committed.
    expect(ed.getText()).not.toContain("@Alice");
  });
});

describe("useScopedSelectionKey and usePointerHoverGuard", () => {
  it("reuses state without re-rendering when moving repeatedly inside the same row", () => {
    let renders = 0;

    function DemoList({ query }: { query: string }) {
      renders += 1;
      const [selectedKey, setSelectedKey] = useScopedSelectionKey(query);
      const handleRowMouseMove = usePointerHoverGuard();
      const activeKey = selectedKey ?? "a";
      return (
        <div>
          {(["a", "b"] as const).map((id) => (
            <button
              key={id}
              type="button"
              data-selected={activeKey === id || undefined}
              onMouseMove={(event) => handleRowMouseMove(event, () => setSelectedKey(id))}
            >
              {id}
            </button>
          ))}
        </div>
      );
    }

    render(<DemoList query="q" />);
    const btnB = screen.getByRole("button", { name: "b" });
    expect(renders).toBe(1);

    // Move pointer into row "b" from outside: triggers exactly one selection re-render.
    fireEvent.mouseMove(document, { clientX: 10, clientY: 10 });
    fireEvent.mouseMove(btnB, { clientX: 20, clientY: 10 });
    expect(btnB).toHaveAttribute("data-selected", "true");
    expect(renders).toBe(2);

    // 19 subsequent mouse moves inside the already-selected row "b" must cause 0 re-renders.
    for (let x = 21; x < 40; x += 1) {
      fireEvent.mouseMove(btnB, { clientX: x, clientY: 10 });
    }
    expect(renders).toBe(2);
  });
});
