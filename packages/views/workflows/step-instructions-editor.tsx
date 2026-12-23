"use client";

import {
  createContext,
  forwardRef,
  useContext,
  useEffect,
  useImperativeHandle,
  useMemo,
  useRef,
} from "react";
import { EditorContent, NodeViewWrapper, ReactNodeViewRenderer, useEditor, type NodeViewProps } from "@tiptap/react";
import { Node, type JSONContent } from "@tiptap/core";
import Placeholder from "@tiptap/extension-placeholder";
import StarterKit from "@tiptap/starter-kit";
import { PluginKey } from "@tiptap/pm/state";
import Suggestion from "@tiptap/suggestion";
import { useWorkspaceId } from "@multica/core/hooks";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { isImeComposing } from "@multica/core/utils";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { cn } from "@multica/ui/lib/utils";
import { isPickerAcceptKey, pickerNavigationDirection } from "../common/picker-keys";
import {
  createSuggestionPopupRender,
  usePointerHoverGuard,
  useScopedSelectionKey,
} from "../editor/extensions/suggestion-popup";
import { StatusIcon } from "../issues/components/status-icon";
import { useStatusLabel } from "../issues/utils/status-label";
import { useT } from "../i18n";
import "./step-instructions-editor.css";

/**
 * A step another step's instructions may reference, with what entering it
 * does ("QA Bot · runs right away"), so the author sees where a reference
 * hands the issue.
 */
export interface StepRefOption {
  key: string;
  effect: string;
}

/**
 * How instructions store a step reference: the status key, so the label
 * follows a rename. The server writes it into the agent's brief as the key
 * and name (MUL-11131).
 */
const STEP_REF = /\{\{status:([a-z0-9][a-z0-9_]{0,31})\}\}/g;

export function stepRefToken(key: string): string {
  return `{{status:${key}}}`;
}

/** The status keys a text references, in order. */
export function stepRefKeys(text: string): string[] {
  return Array.from(text.matchAll(STEP_REF), (m) => m[1]!);
}

function lineContent(line: string): JSONContent[] {
  const out: JSONContent[] = [];
  let at = 0;
  for (const match of line.matchAll(STEP_REF)) {
    if (match.index > at) out.push({ type: "text", text: line.slice(at, match.index) });
    out.push({ type: "stepRef", attrs: { id: match[1] } });
    at = match.index + match[0].length;
  }
  if (at < line.length) out.push({ type: "text", text: line.slice(at) });
  return out;
}

/** Instructions as a document: a paragraph per line, references as chips. */
function toDoc(text: string): JSONContent {
  return {
    type: "doc",
    content: text.split("\n").map((line) => {
      const content = lineContent(line);
      return content.length > 0 ? { type: "paragraph", content } : { type: "paragraph" };
    }),
  };
}

interface StepRefContextValue {
  options: StepRefOption[];
  /** Every status the workflow lists; a reference to any other is broken. */
  listed: ReadonlySet<string>;
  editable: boolean;
}

const StepRefContext = createContext<StepRefContextValue>({ options: [], listed: new Set(), editable: false });

function StepStatusIcon({ statusKey }: { statusKey: string }) {
  const wsId = useWorkspaceId();
  const catalog = useIssueStatuses(wsId);
  return (
    <StatusIcon
      status={statusKey}
      category={catalog.categoryOf(statusKey)}
      color={catalog.colorOf(statusKey)}
      icon={catalog.iconOf(statusKey)}
      className="size-3.5 shrink-0"
    />
  );
}

/**
 * A referenced step, read as its status. Clicking it swaps in another step;
 * a step the workflow no longer lists is marked so the sentence gets fixed.
 */
function StepRefChip({ node, updateAttributes }: NodeViewProps) {
  const { t } = useT("issues");
  const wsId = useWorkspaceId();
  const labelOf = useStatusLabel(wsId);
  const { options, listed, editable } = useContext(StepRefContext);
  const key = String(node.attrs.id ?? "");
  const label = labelOf(key) || key;
  const missing = !listed.has(key);
  const chip = (
    <span
      data-step-ref={key}
      data-missing={missing || undefined}
      className={cn(
        "inline-flex max-w-full items-center gap-1 rounded-md px-1.5 align-baseline text-body font-medium leading-6",
        missing ? "bg-destructive/10 text-destructive line-through decoration-destructive/60" : "bg-muted text-foreground",
        editable && "cursor-pointer hover:bg-accent",
      )}
    >
      <StepStatusIcon statusKey={key} />
      <span className="truncate">{label}</span>
    </span>
  );
  const body = missing ? (
    <TooltipHint label={t(($) => $.workflows.handoff.ref_missing, { status: label })}>{chip}</TooltipHint>
  ) : (
    chip
  );

  return (
    <NodeViewWrapper as="span" className="mx-0.5" contentEditable={false}>
      {editable ? (
        <DropdownMenu>
          <DropdownMenuTrigger
            render={
              <button
                type="button"
                aria-label={t(($) => $.workflows.handoff.ref_swap, { status: label })}
                className="rounded-md outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring"
              />
            }
          >
            {body}
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start" className="w-80">
            <DropdownMenuGroup>
              <DropdownMenuLabel>{t(($) => $.workflows.handoff.ref_options)}</DropdownMenuLabel>
              {options.map((option) => (
                <DropdownMenuItem key={option.key} onClick={() => updateAttributes({ id: option.key })}>
                  <StepStatusIcon statusKey={option.key} />
                  <span className="min-w-0 flex-1 truncate">{labelOf(option.key)}</span>
                  <span className="shrink-0 text-caption text-muted-foreground">{option.effect}</span>
                </DropdownMenuItem>
              ))}
            </DropdownMenuGroup>
          </DropdownMenuContent>
        </DropdownMenu>
      ) : (
        body
      )}
    </NodeViewWrapper>
  );
}

interface StepRefListProps {
  items: StepRefOption[];
  query?: string;
  command: (item: StepRefOption) => void;
}

interface StepRefListRef {
  onKeyDown: (props: { event: KeyboardEvent }) => boolean;
}

/** The "#" picker: the workflow's other steps with what entering each does. */
const StepRefList = forwardRef<StepRefListRef, StepRefListProps>(function StepRefList({ items, query = "", command }, ref) {
  const { t } = useT("issues");
  const wsId = useWorkspaceId();
  const labelOf = useStatusLabel(wsId);
  const [selectedKey, setSelectedKey] = useScopedSelectionKey(query);
  const handleRowMouseMove = usePointerHoverGuard();

  const selected = useMemo(() => {
    if (items.length === 0) return -1;
    if (selectedKey === null) return 0;
    const idx = items.findIndex((item) => item.key === selectedKey);
    return idx === -1 ? 0 : idx;
  }, [items, selectedKey]);

  useImperativeHandle(ref, () => ({
    onKeyDown: ({ event }) => {
      if (isImeComposing(event) || items.length === 0) return false;
      const direction = pickerNavigationDirection(event);
      if (direction !== null) {
        const delta = direction === "next" ? 1 : items.length - 1;
        const next = ((selected < 0 ? 0 : selected) + delta) % items.length;
        setSelectedKey(items[next]!.key);
        return true;
      }
      if (isPickerAcceptKey(event)) {
        const item = items[selected];
        if (item) command(item);
        return true;
      }
      return false;
    },
  }));

  if (items.length === 0) return null;
  return (
    <div
      data-mc="editor-menu"
      role="listbox"
      aria-label={t(($) => $.workflows.handoff.ref_options)}
      className="w-80 max-h-[min(300px,var(--suggestion-available-height,300px))] overflow-y-auto rounded-menu border bg-popover p-1 shadow-menu"
    >
      <p className="px-2 py-1.5 text-caption text-muted-foreground">{t(($) => $.workflows.handoff.ref_options)}</p>
      {items.map((item, index) => (
        <button
          key={item.key}
          type="button"
          role="option"
          aria-selected={index === selected}
          className={cn(
            "flex w-full items-center gap-2 rounded-menu-item px-2 py-1.5 text-left text-body transition-colors",
            index === selected ? "bg-accent" : "hover:bg-accent/50",
          )}
          onMouseMove={(event) => handleRowMouseMove(event, () => setSelectedKey(item.key))}
          onMouseDown={(event) => event.preventDefault()}
          onClick={() => command(item)}
        >
          <StepStatusIcon statusKey={item.key} />
          <span className="min-w-0 flex-1 truncate">{labelOf(item.key)}</span>
          <span className="shrink-0 text-caption text-muted-foreground">{item.effect}</span>
        </button>
      ))}
    </div>
  );
});

/**
 * A step's instructions with the steps they route to written in place
 * (MUL-11131): typing "#" or pressing "Reference a step" picks another step
 * of the workflow, which shows as its status. The value stays plain text with
 * `{{status:<key>}}` for each reference.
 */
export function StepInstructionsEditor({
  id,
  value,
  onChange,
  options,
  listed,
  readOnly,
  placeholder,
}: {
  id?: string;
  value: string;
  onChange: (value: string) => void;
  /** The steps a reference may name: the workflow's others. */
  options: StepRefOption[];
  listed: ReadonlySet<string>;
  readOnly: boolean;
  placeholder?: string;
}) {
  const { t } = useT("issues");
  const wsId = useWorkspaceId();
  const labelOf = useStatusLabel(wsId);
  const optionsRef = useRef(options);
  optionsRef.current = options;
  const labelRef = useRef(labelOf);
  labelRef.current = labelOf;
  const onChangeRef = useRef(onChange);
  onChangeRef.current = onChange;

  const extensions = useMemo(() => {
    const pluginKey = new PluginKey("stepRefSuggestion");
    const StepRef = Node.create({
      name: "stepRef",
      group: "inline",
      inline: true,
      atom: true,
      // A click opens the chip's step menu instead of selecting the node.
      selectable: false,
      addAttributes() {
        return { id: { default: null } };
      },
      parseHTML() {
        return [{ tag: "span[data-step-ref]", getAttrs: (el) => ({ id: el.getAttribute("data-step-ref") }) }];
      },
      renderHTML({ node }) {
        return ["span", { "data-step-ref": node.attrs.id }, stepRefToken(String(node.attrs.id))];
      },
      renderText({ node }) {
        return stepRefToken(String(node.attrs.id));
      },
      addNodeView() {
        return ReactNodeViewRenderer(StepRefChip, { as: "span" });
      },
      addProseMirrorPlugins() {
        return [
          Suggestion<StepRefOption>({
            editor: this.editor,
            char: "#",
            pluginKey,
            // Chinese prose puts no space before the reference: 交给#QA.
            allowedPrefixes: null,
            items: ({ query }) => {
              const q = query.trim().toLowerCase();
              return optionsRef.current.filter(
                (o) => !q || o.key.includes(q) || labelRef.current(o.key).toLowerCase().includes(q),
              );
            },
            command: ({ editor, range, props }) => {
              editor.chain().focus().insertContentAt(range, [{ type: "stepRef", attrs: { id: props.key } }]).run();
            },
            render: createSuggestionPopupRender<StepRefOption, StepRefOption, StepRefListRef, StepRefListProps>({
              pluginKey,
              component: StepRefList,
              placement: "bottom-start",
              getProps: (props) => ({ items: props.items, query: props.query, command: props.command }),
              onKeyDown: (ref, props) => ref?.onKeyDown(props) ?? false,
            }),
          }),
        ];
      },
    });
    return [
      // Plain lines and undo: instructions are text, not formatted prose.
      StarterKit.configure({
        blockquote: false,
        bold: false,
        bulletList: false,
        code: false,
        codeBlock: false,
        dropcursor: false,
        gapcursor: false,
        hardBreak: false,
        heading: false,
        horizontalRule: false,
        italic: false,
        listItem: false,
        listKeymap: false,
        link: false,
        orderedList: false,
        strike: false,
        underline: false,
        trailingNode: false,
      }),
      StepRef,
      Placeholder.configure({ placeholder: placeholder ?? "", showOnlyCurrent: false }),
    ];
    // The extensions read the latest options through refs.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const editor = useEditor({
    immediatelyRender: false,
    editable: !readOnly,
    content: toDoc(value),
    extensions,
    editorProps: {
      attributes: {
        ...(id ? { id } : {}),
        role: "textbox",
        "aria-multiline": "true",
        "aria-label": t(($) => $.workflows.handoff.instructions),
        class: "step-instructions-editor min-h-20 px-3 py-2.5 text-body leading-7 outline-none",
      },
    },
    onUpdate: ({ editor: ed }) => onChangeRef.current(ed.getText({ blockSeparator: "\n" })),
  });

  useEffect(() => {
    editor?.setEditable(!readOnly);
  }, [editor, readOnly]);
  // A value set from outside (a reset, another step) replaces the document.
  useEffect(() => {
    if (!editor || editor.getText({ blockSeparator: "\n" }) === value) return;
    editor.commands.setContent(toDoc(value), { emitUpdate: false });
  }, [editor, value]);

  const context = useMemo<StepRefContextValue>(
    () => ({ options, listed, editable: !readOnly }),
    [options, listed, readOnly],
  );

  return (
    <StepRefContext.Provider value={context}>
      <div
        className={cn(
          "rounded-input border border-input transition-colors dark:bg-input/30",
          !readOnly && "hover:border-ring/70 focus-within:border-ring focus-within:ring-3 focus-within:ring-ring/50",
        )}
      >
        <EditorContent editor={editor} />
        {!readOnly && (
          <div className="mx-3 flex items-center gap-2 border-t border-surface-border py-2 text-caption">
            <button
              type="button"
              disabled={options.length === 0}
              onClick={() => editor?.chain().focus().insertContent("#").run()}
              className="font-medium text-brand hover:underline disabled:pointer-events-none disabled:opacity-50"
            >
              {t(($) => $.workflows.handoff.ref_insert)}
            </button>
            <span className="text-muted-foreground">{t(($) => $.workflows.handoff.ref_insert_hint)}</span>
          </div>
        )}
      </div>
    </StepRefContext.Provider>
  );
}
