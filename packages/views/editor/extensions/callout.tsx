"use client";

import { useState, type ComponentType } from "react";
import { NodeViewContent, NodeViewWrapper, ReactNodeViewRenderer } from "@tiptap/react";
import type { NodeViewProps } from "@tiptap/react";
import { TextSelection } from "@tiptap/pm/state";
import {
  AlertCircle,
  AlertTriangle,
  Info,
  Lightbulb,
  Megaphone,
} from "@multica/ui/icons";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import {
  CALLOUT_TONES,
  CalloutSchema,
  isCalloutTone,
  type CalloutTone,
} from "../schema/callout";

export const CALLOUT_TONE_ICONS: Record<
  CalloutTone,
  ComponentType<{ className?: string }>
> = {
  note: Info,
  important: Megaphone,
  tip: Lightbulb,
  warning: AlertTriangle,
  caution: AlertCircle,
};

declare module "@tiptap/core" {
  interface Commands<ReturnType> {
    callout: {
      setCallout: (attrs?: { tone?: CalloutTone }) => ReturnType;
      toggleCallout: (attrs?: { tone?: CalloutTone }) => ReturnType;
      unsetCallout: () => ReturnType;
    };
  }
}

function CalloutView({ node, editor, updateAttributes }: NodeViewProps) {
  const { t } = useT("editor");
  const [open, setOpen] = useState(false);
  const tone: CalloutTone = isCalloutTone(node.attrs.tone) ? node.attrs.tone : "note";
  const Icon = CALLOUT_TONE_ICONS[tone];

  return (
    <NodeViewWrapper
      className="callout-node"
      data-type="callout"
      data-tone={tone}
    >
      <div className="callout-icon-slot" contentEditable={false}>
        {editor.isEditable ? (
          <Popover open={open} onOpenChange={setOpen}>
            <PopoverTrigger
              render={
                <button
                  type="button"
                  className="callout-icon-button"
                  aria-label={t(($) => $.callout.change_tone)}
                  title={t(($) => $.callout.change_tone)}
                  onMouseDown={(event) => event.preventDefault()}
                />
              }
            >
              <Icon className="size-4" />
            </PopoverTrigger>
            <PopoverContent
              side="top"
              align="start"
              sideOffset={6}
              className="w-auto p-1"
            >
              <div
                role="listbox"
                aria-label={t(($) => $.callout.change_tone)}
                className="flex items-center gap-0.5"
              >
                {CALLOUT_TONES.map((itemTone) => {
                  const ToneIcon = CALLOUT_TONE_ICONS[itemTone];
                  const active = itemTone === tone;
                  return (
                    <button
                      key={itemTone}
                      type="button"
                      role="option"
                      aria-selected={active}
                      className={cn(
                        "callout-tone-option flex h-7 items-center gap-1.5 rounded-sm px-2 text-caption font-medium text-foreground transition-colors hover:bg-accent",
                        active && "bg-surface-selected",
                      )}
                      data-tone={itemTone}
                      onMouseDown={(event) => event.preventDefault()}
                      onClick={() => {
                        updateAttributes({ tone: itemTone });
                        setOpen(false);
                      }}
                    >
                      <ToneIcon className="callout-tone-option-icon size-3.5 shrink-0" />
                      <span>{t(($) => $.callout.tones[itemTone])}</span>
                    </button>
                  );
                })}
              </div>
            </PopoverContent>
          </Popover>
        ) : (
          <span className="callout-icon-static" aria-hidden="true">
            <Icon className="size-4" />
          </span>
        )}
      </div>
      <NodeViewContent className="callout-content" />
    </NodeViewWrapper>
  );
}

export const CalloutExtension = CalloutSchema.extend({
  addCommands() {
    return {
      setCallout:
        (attrs) =>
        ({ commands }) =>
          commands.wrapIn(this.name, { tone: attrs?.tone ?? "note" }),
      toggleCallout:
        (attrs) =>
        ({ commands }) =>
          commands.toggleWrap(this.name, { tone: attrs?.tone ?? "note" }),
      unsetCallout:
        () =>
        ({ commands }) =>
          commands.lift(this.name),
    };
  },

  addKeyboardShortcuts() {
    return {
      Backspace: () => {
        const { state } = this.editor;
        const { selection } = state;
        if (!selection.empty) return false;
        const { $from } = selection;
        if ($from.parentOffset !== 0) return false;
        // Caret at the start of the first block inside a callout → lift out.
        for (let depth = $from.depth - 1; depth >= 1; depth--) {
          if ($from.node(depth).type.name === this.name) {
            if ($from.index(depth) === 0 && $from.depth === depth + 1) {
              return this.editor.commands.lift(this.name);
            }
            return false;
          }
        }
        return false;
      },
      Enter: () => {
        const { state, view } = this.editor;
        const { selection } = state;
        if (!selection.empty) return false;
        const { $from } = selection;
        // Caret in an empty trailing paragraph at the end of a multi-block
        // callout → exit the callout cleanly onto a fresh paragraph below.
        if ($from.parent.type.name !== "paragraph" || $from.parent.content.size !== 0) {
          return false;
        }
        const parentDepth = $from.depth - 1;
        if (parentDepth < 1 || $from.node(parentDepth).type.name !== this.name) {
          return false;
        }
        const calloutNode = $from.node(parentDepth);
        if (calloutNode.childCount <= 1 || $from.index(parentDepth) !== calloutNode.childCount - 1) {
          return false;
        }
        const emptyStart = $from.before();
        const emptyEnd = $from.after();
        const afterCallout = $from.after(parentDepth);
        const paragraph = state.schema.nodes.paragraph?.create();
        if (!paragraph) return false;
        const tr = state.tr.delete(emptyStart, emptyEnd);
        const mappedAfter = tr.mapping.map(afterCallout);
        tr.insert(mappedAfter, paragraph);
        tr.setSelection(TextSelection.create(tr.doc, mappedAfter + 1));
        view.dispatch(tr.scrollIntoView());
        return true;
      },
    };
  },

  addNodeView() {
    return ReactNodeViewRenderer(CalloutView);
  },
});
