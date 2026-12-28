import { createContext, type RefObject } from "react";
import { Extension } from "@tiptap/core";

// An editor temporarily hosted by a viewer can dismiss it with the same
// fallback Escape binding. Editor menus still get the first chance to handle it.
export const EditorEscapeContext = createContext<RefObject<(() => void) | null> | null>(null);

/**
 * Escape → blur the editor. Without this, pressing ESC inside the
 * contenteditable does nothing (browsers don't blur contenteditables by
 * default), leaving users stuck in the editor with no keyboard escape hatch.
 */
export function createBlurShortcutExtension(onEscape?: RefObject<(() => void) | null> | null) {
  return Extension.create({
    name: "blurShortcut",
    addKeyboardShortcuts() {
      return {
        Escape: ({ editor }) => {
          if (onEscape?.current) onEscape.current();
          else editor.commands.blur();
          return true;
        },
      };
    },
  });
}
