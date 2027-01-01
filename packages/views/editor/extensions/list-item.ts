import {
  type Editor,
  getRenderedAttributes,
  InputRule,
  type JSONContent,
  type MarkdownLexerConfiguration,
  type MarkdownToken,
  parseIndentedBlocks,
} from "@tiptap/core";
import { ListItem, ORDERED_LIST_MARKER_PATTERN, OrderedList, TaskItem, TaskList } from "@tiptap/extension-list";
import { sinkListItem as pmSinkListItem } from "@tiptap/pm/schema-list";
import { type Command, TextSelection } from "@tiptap/pm/state";
import type { Node as PMNode, NodeType } from "@tiptap/pm/model";

/**
 * Tab indent that also works for a multi-item selection whose first item is the
 * first child of its (sub)list.
 *
 * Stock `sinkListItem` (prosemirror-schema-list) bails — returns false without
 * dispatching — whenever `range.startIndex === 0`, because the first item has no
 * preceding sibling to nest under. That is correct for a collapsed cursor in the
 * first item, but it also kills the natural "select the whole list from the top
 * and press Tab" gesture: the command sees the first item at index 0 and does
 * nothing (MUL-3697).
 *
 * The structurally-correct behaviour in a nested-list model (matching Notion /
 * GitHub) is: keep the first selected item as an anchor and sink the rest under
 * it. We get that by re-running the *stock* command on a selection narrowed to
 * start inside the SECOND selected item (so its `startIndex` becomes 1) while
 * keeping the original `$to`. The narrowed selection is computed on a derived
 * state and never dispatched on its own, so the whole operation is a single
 * dispatch / single undo step.
 *
 * Shift-Tab / `liftListItem` has no equivalent limitation (it handles ranges and
 * the first-item case correctly), so only Tab needs this wrapper.
 */
function sinkListItemRange(itemType: NodeType): Command {
  return (state, dispatch) => {
    // Normal path — cursor or range not starting at the first item. This also
    // covers the genuine no-op for a collapsed cursor in the first item: stock
    // returns false and the fallback guards below also return false.
    if (pmSinkListItem(itemType)(state, dispatch)) return true;

    const { $from, $to } = state.selection;
    const range = $from.blockRange(
      $to,
      (node) => node.childCount > 0 && node.firstChild?.type === itemType,
    );
    // Clean false (no dispatch) when the fallback does not apply: no list range,
    // the range does not start at the first item, fewer than two items are
    // selected, or the item type does not match (C2).
    if (!range) return false;
    if (range.startIndex !== 0) return false;
    if (range.endIndex - range.startIndex < 2) return false;
    if (range.parent.child(range.startIndex).type !== itemType) return false;

    // Move $from into the second selected item, keep $to in the last selected
    // item (C1 — do not collapse onto the second item). +2 steps over the
    // <listItem> + <paragraph> open tokens into inline content; `between` snaps
    // to a valid text position if the item does not start with a paragraph.
    const secondItemStart =
      range.start + range.parent.child(range.startIndex).nodeSize + 2;
    const narrowed = state.apply(
      state.tr.setSelection(
        TextSelection.between(state.doc.resolve(secondItemStart), $to),
      ),
    );
    return pmSinkListItem(itemType)(narrowed, dispatch);
  };
}

/**
 * Shared list keymap with proper "double-Enter exits list" behaviour.
 *
 * Tiptap's stock `Enter: splitListItem` is incomplete. `splitListItem` itself
 * returns false (without dispatching) when the cursor sits in an empty
 * TOP-LEVEL list item, with a code comment saying "bail out and let next
 * command handle lifting" — but the stock keymap has no next command.
 * The empty Enter then falls through to ProseMirror's baseKeymap (`splitBlock`),
 * which just inserts another empty paragraph inside the list item, trapping
 * the user.
 *
 * Fix: chain `splitListItem` → `liftListItem` via `commands.first`. The lift
 * fallback only runs when `splitListItem` returns false (top-level empty
 * item), matching the universal editor behaviour where a second Enter on an
 * empty bullet exits the list as a plain paragraph. Non-empty and nested
 * empty items are unaffected because `splitListItem` handles them correctly
 * and returns true.
 *
 * Tab indents the item(s) — see `sinkListItemRange` for the multi-item
 * first-item handling. Shift-Tab dedents via the stock command.
 *
 * Whenever the caret is inside a list item, Tab is the list's indent control
 * and must be swallowed even when the structural indent is a no-op (first child
 * with nothing to nest under, or already at max depth). Otherwise the unhandled
 * Tab falls through to the browser and moves focus out of the editor to the
 * next control. Handle only the nearest list range containing the selection:
 * `isActive` also matches ancestor items, so a checkbox keymap would otherwise
 * swallow Tab or lift the parent checkbox while editing a nested bullet.
 */
function listItemKeymap(editor: Editor, name: string) {
  const ownsSelection = () => {
    const { $from, $to } = editor.state.selection;
    const range = $from.blockRange($to, (node) => {
      const itemName = node.firstChild?.type.name;
      return itemName === "listItem" || itemName === "taskItem";
    });
    return range?.parent.firstChild?.type.name === name;
  };

  return {
    Enter: () =>
      ownsSelection() &&
      editor.commands.first(({ commands }) => [
        () => commands.splitListItem(name),
        () => commands.liftListItem(name),
      ]),
    Tab: () => {
      if (!ownsSelection()) return false;
      const itemType = editor.schema.nodes[name];
      if (!itemType) return false;
      sinkListItemRange(itemType)(editor.state, (tr) =>
        editor.view.dispatch(tr),
      );
      return true;
    },
    "Shift-Tab": () => ownsSelection() && editor.commands.liftListItem(name),
  };
}

/**
 * Drops indentation that leaked into the start of a list item's paragraphs.
 * Children are written 3 spaces deep, but Tiptap's list tokenizers strip only
 * the marker's width (2 for `- `, and 2 for `8. ` as they skip the period), so
 * a paragraph after a nested list kept a space, and every save added another
 * until the paragraph turned into a code block. Leading spaces of a Markdown
 * paragraph are never content.
 */
function trimItemParagraphs<T>(item: T): T {
  if (!item || typeof item !== "object" || Array.isArray(item)) return item;
  const node = item as JSONContent;
  const content = node.content?.map((child) => {
    const first = child.content?.[0];
    if (child.type !== "paragraph" || first?.type !== "text" || !/^[ \t]/.test(first.text ?? "")) return child;
    const text = first.text!.replace(/^[ \t]+/, "");
    const rest = child.content!.slice(1);
    return { ...child, content: text ? [{ ...first, text }, ...rest] : rest };
  });
  return (content ? { ...node, content } : node) as T;
}

export const PatchedListItem = ListItem.extend({
  addKeyboardShortcuts() {
    return listItemKeymap(this.editor, this.name);
  },
  parseMarkdown: (token, helpers) => trimItemParagraphs(ListItem.config.parseMarkdown!(token, helpers)),
});

// The same item lines Tiptap's ordered list tokenizer accepts.
const ORDERED_ITEM_RE = new RegExp(`^(\\s*)(${ORDERED_LIST_MARKER_PATTERN})[.)]\\s+`);

/**
 * Lines up the fenced code blocks of ordered list items with the indentation
 * Tiptap's tokenizer strips. It strips one column less than the marker's width
 * (it skips the period) and then trims the item's first block, so the opening
 * fence lost the leftover space but the code lines kept it, and every save
 * pushed the code one column further right.
 *
 * Only fences that belong to the item itself are touched: after a nested
 * bullet the tokenizer hands the lines on with their relative indentation.
 */
function alignOrderedItemFences(lines: string[]): string[] {
  const aligned = [...lines];
  let stripped = 0; // Columns the tokenizer strips in the current item.
  let nested = false;
  let fence: { indent: number; close: RegExp } | null = null;
  for (const [index, line] of lines.entries()) {
    const item = ORDERED_ITEM_RE.exec(line);
    if (item) {
      stripped = item[1]!.length + item[2]!.length + 1;
      nested = false;
      fence = null;
      continue;
    }
    const indent = line.search(/\S/);
    // Unindented text after a blank line ends the list.
    if (indent === 0 && !lines[index - 1]?.trim()) break;
    if (nested || indent <= 0) continue;

    const text = line.slice(indent);
    let codeIndent: number;
    if (fence) {
      codeIndent = Math.min(indent, fence.indent);
      if (fence.close.test(text)) {
        codeIndent = indent;
        fence = null;
      }
    } else {
      const open = /^(`{3,}|~{3,})/.exec(text)?.[1];
      // Four columns past the item's content is indented code, not a fence.
      if (!open || indent > stripped + 4) {
        nested = /^[-+*]\s/.test(text);
        continue;
      }
      codeIndent = indent;
      fence = { indent, close: new RegExp(`^${open[0]}{${open.length},}\\s*$`) };
    }
    aligned[index] = " ".repeat(stripped) + line.slice(codeIndent);
  }
  return aligned;
}

const orderedListTokenizer = OrderedList.config.markdownTokenizer!;

/** Ordered lists build their items without ListItem's parser, so they get the
 *  same trim here. */
export const PatchedOrderedList = OrderedList.extend({
  markdownTokenizer: {
    ...orderedListTokenizer,
    tokenize(src, tokens, lexer) {
      const lines = src.split("\n");
      if (!ORDERED_ITEM_RE.test(lines[0]!)) return undefined;
      const token = orderedListTokenizer.tokenize(alignOrderedItemFences(lines).join("\n"), tokens, lexer);
      // The lexer advances by `raw`, which must match the original source.
      return token && { ...token, raw: lines.slice(0, token.raw!.split("\n").length).join("\n") };
    },
  },
  parseMarkdown: (token, helpers) => {
    const list = OrderedList.config.parseMarkdown!(token, helpers);
    if (!list || typeof list !== "object" || Array.isArray(list) || !list.content) return list;
    return { ...list, content: list.content.map((item) => trimItemParagraphs(item)) };
  },
});

const TASK_LIST_START_RE = /^\s*[-+*]\s+\[([ xX])\](?:[ \t]|(?=\r?\n|$))/;
const TASK_LIST_ITEM_RE = /^(\s*)([-+*])\s+\[([ xX])\](?:[ \t]+(.*))?$/;

/**
 * Patched TaskList — allows empty task items whose trailing space after `]`
 * was trimmed (e.g. `- [ ]` at EOF after `normalizeMarkdown().trim()`).
 * Stock `@tiptap/extension-list` requires `\s+` after `]`, turning `- [ ]`
 * into a bullet item with literal `[ ]` text on reload.
 */
export const PatchedTaskList = TaskList.extend({
  markdownTokenizer: {
    name: "taskList",
    level: "block",
    start(src: string) {
      const index = src.match(TASK_LIST_START_RE)?.index;
      return index !== undefined ? index : -1;
    },
    tokenize(src: string, _tokens: MarkdownToken[], lexer: MarkdownLexerConfiguration) {
      const parseTaskListContent = (content: string): MarkdownToken[] => {
        const nestedResult = parseIndentedBlocks(
          content,
          {
            itemPattern: TASK_LIST_ITEM_RE,
            extractItemData: (match) => ({
              indentLevel: match[1]!.length,
              mainContent: match[4] ?? "",
              checked: match[3]!.toLowerCase() === "x",
            }),
            createToken: (data, nestedTokens) => ({
              type: "taskItem",
              raw: "",
              mainContent: data.mainContent,
              indentLevel: data.indentLevel,
              checked: data.checked,
              text: data.mainContent,
              tokens: lexer.inlineTokens(data.mainContent),
              nestedTokens,
            }),
            customNestedParser: parseTaskListContent,
          },
          lexer,
        );
        if (nestedResult) {
          const taskListToken: MarkdownToken = {
            type: "taskList",
            raw: nestedResult.raw,
            items: nestedResult.items,
          };
          const remainder = content.slice(nestedResult.raw.length);
          if (remainder.trim()) {
            return [taskListToken, ...lexer.blockTokens(remainder)];
          }
          return [taskListToken];
        }
        return lexer.blockTokens(content);
      };

      const result = parseIndentedBlocks(
        src,
        {
          itemPattern: TASK_LIST_ITEM_RE,
          extractItemData: (match) => ({
            indentLevel: match[1]!.length,
            mainContent: match[4] ?? "",
            checked: match[3]!.toLowerCase() === "x",
          }),
          createToken: (data, nestedTokens) => ({
            type: "taskItem",
            raw: "",
            mainContent: data.mainContent,
            indentLevel: data.indentLevel,
            checked: data.checked,
            text: data.mainContent,
            tokens: lexer.inlineTokens(data.mainContent),
            nestedTokens,
          }),
          customNestedParser: parseTaskListContent,
        },
        lexer,
      );
      if (!result) return undefined;
      return {
        type: "taskList",
        raw: result.raw,
        items: result.items,
      };
    },
  },
});

function getTaskCheckboxLabel(
  node: PMNode,
  checked: boolean,
  a11y?: { checkboxLabel?: (node: PMNode, checked: boolean) => string },
): string {
  return (
    a11y?.checkboxLabel?.(node, checked) ||
    `Task item checkbox for ${node.textContent || "empty task item"}`
  );
}

/**
 * Patched TaskItem — same "double-Enter exits list" fix as PatchedListItem,
 * applied to checkbox task items so they behave identically to bullet/ordered
 * lists. `nested: true` lets a task item hold nested lists (so Tab indents into
 * a sub-task and nested markdown round-trips), matching GitHub / Notion.
 *
 * It also adds the GitHub-style `- [ ] ` typing flow. TaskItem's built-in input
 * rule only converts `[ ] ` / `[x] ` typed at the start of a PLAIN paragraph;
 * once a leading `- ` (or `1. `) has turned the line into a bullet/ordered
 * item, that rule no longer fires and `[ ]` stays as literal text. The extra
 * rule below catches the checkbox token when it is the entire content of a
 * freshly-typed list item and converts just that item into a task item —
 * sibling items in the same list are left untouched (lift then re-wrap).
 *
 * The custom NodeView replaces Tiptap's stock one to prevent selection jumps
 * and phantom text:
 *   1. `mousedown` `preventDefault()` lives on `<label>` (not only `<input>`),
 *      and `stopEvent` isolates pointer/change events inside `<label>`, so
 *      clicking anywhere in the checkbox column never moves DOM selection.
 *   2. `change` dispatches `setNodeMarkup` directly without `editor.commands.focus()`,
 *      so toggling a checkbox on an unfocused doc never yanks the caret to the
 *      top of the document, while an already-focused editor keeps its selection.
 *   3. `ignoreMutation` ignores chrome mutations outside `contentDOM` and
 *      selection landing inside `<label>`, so ProseMirror never re-parses the
 *      whole `<li>` and resets the caret.
 *   4. Drops the redundant visually-hidden `<span>` whose `textContent` was
 *      rewritten on every keystroke and polluted `.innerText` / comment anchor
 *      indexing (`<input aria-label>` already exposes the accessible name).
 */
export const PatchedTaskItem = TaskItem.extend({
  addKeyboardShortcuts() {
    return listItemKeymap(this.editor, this.name);
  },
  addNodeView() {
    return ({ node, HTMLAttributes, getPos, editor }) => {
      const listItem = document.createElement("li");
      const checkboxWrapper = document.createElement("label");
      const checkbox = document.createElement("input");
      const content = document.createElement("div");

      let lastChecked = Boolean(node.attrs.checked);
      let lastLabel = "";
      const updateA11Y = (currentNode: PMNode) => {
        if (editor.view?.composing) return;
        const label = getTaskCheckboxLabel(
          currentNode,
          Boolean(currentNode.attrs.checked),
          this.options.a11y,
        );
        if (label !== lastLabel) {
          lastLabel = label;
          checkbox.setAttribute("aria-label", label);
        }
      };

      updateA11Y(node);
      checkboxWrapper.contentEditable = "false";
      checkboxWrapper.setAttribute("contenteditable", "false");
      checkbox.type = "checkbox";
      checkboxWrapper.addEventListener("mousedown", (event) => {
        event.preventDefault();
      });
      checkbox.addEventListener("change", (event) => {
        const checked = (event.target as HTMLInputElement).checked;
        if (!editor.isEditable && !this.options.onReadOnlyChecked) {
          checkbox.checked = !checked;
          return;
        }
        if (editor.isEditable && typeof getPos === "function") {
          const position = getPos();
          if (typeof position !== "number") return;
          const { tr } = editor.state;
          const currentNode = tr.doc.nodeAt(position);
          if (!currentNode || currentNode.type !== this.type) return;
          tr.setNodeMarkup(position, undefined, {
            ...currentNode.attrs,
            checked,
          });
          editor.view.dispatch(tr);
          return;
        }
        if (!editor.isEditable && this.options.onReadOnlyChecked) {
          if (!this.options.onReadOnlyChecked(node, checked)) {
            checkbox.checked = !checked;
          }
        }
      });

      const staticAttrs = this.options.HTMLAttributes as Record<string, string>;
      Object.entries(staticAttrs).forEach(([key, value]) => {
        listItem.setAttribute(key, value);
      });
      listItem.dataset.checked = String(lastChecked);
      checkbox.checked = lastChecked;
      checkboxWrapper.append(checkbox);
      listItem.append(checkboxWrapper, content);
      Object.entries(HTMLAttributes).forEach(([key, value]) => {
        listItem.setAttribute(key, String(value));
      });

      const prevRenderedAttrs = new Map<string, string>(
        Object.entries(HTMLAttributes).map(([k, v]) => [k, String(v)]),
      );

      return {
        dom: listItem,
        contentDOM: content,
        stopEvent: (event: Event) => {
          if (!(event.target instanceof Node) || !checkboxWrapper.contains(event.target)) {
            return false;
          }
          // Let hover/drag-selection and block/file drag-drop events pass through.
          return (
            event.type !== "mousemove" &&
            event.type !== "dragenter" &&
            event.type !== "dragover" &&
            event.type !== "dragleave" &&
            event.type !== "drop"
          );
        },
        ignoreMutation: (mutation) => {
          if (mutation.type === "selection") {
            return checkboxWrapper.contains(mutation.target);
          }
          return !content.contains(mutation.target);
        },
        update: (updatedNode) => {
          if (updatedNode.type !== this.type) return false;
          const checked = Boolean(updatedNode.attrs.checked);
          if (checked !== lastChecked) {
            lastChecked = checked;
            listItem.dataset.checked = String(checked);
            checkbox.checked = checked;
          }
          updateA11Y(updatedNode);

          const extensionAttributes = editor.extensionManager.attributes;
          const newHTMLAttributes = getRenderedAttributes(
            updatedNode,
            extensionAttributes,
          );
          const newKeys = new Set(Object.keys(newHTMLAttributes));

          for (const key of prevRenderedAttrs.keys()) {
            if (!newKeys.has(key)) {
              if (key in staticAttrs) {
                listItem.setAttribute(key, staticAttrs[key]!);
              } else {
                listItem.removeAttribute(key);
              }
              prevRenderedAttrs.delete(key);
            }
          }
          for (const [key, value] of Object.entries(newHTMLAttributes)) {
            if (value === null || value === undefined) {
              if (key in staticAttrs) {
                if (prevRenderedAttrs.get(key) !== staticAttrs[key]) {
                  listItem.setAttribute(key, staticAttrs[key]!);
                  prevRenderedAttrs.set(key, staticAttrs[key]!);
                }
              } else {
                listItem.removeAttribute(key);
                prevRenderedAttrs.delete(key);
              }
            } else {
              const strValue = String(value);
              if (prevRenderedAttrs.get(key) !== strValue) {
                listItem.setAttribute(key, strValue);
                prevRenderedAttrs.set(key, strValue);
              }
            }
          }
          return true;
        },
      };
    };
  },
  addInputRules() {
    return [
      ...(this.parent?.() ?? []),
      new InputRule({
        find: /^\[([ xX])?\]\s$/,
        handler: ({ state, range, match, chain }) => {
          // Only when the checkbox token is the whole content of a list item.
          // Plain-paragraph typing is handled by the inherited rule above; the
          // anchored regex guarantees there is no other text before it. When
          // the guard fails the handler leaves the transaction untouched, so
          // the rule is a no-op and ProseMirror falls through.
          if (state.selection.$from.node(-1)?.type.name === "listItem") {
            const checked = (match[1] ?? "").toLowerCase() === "x";
            chain()
              .deleteRange(range)
              .liftListItem("listItem")
              .toggleList("taskList", "taskItem")
              .updateAttributes("taskItem", { checked })
              .run();
          }
        },
      }),
    ];
  },
}).configure({ nested: true });
