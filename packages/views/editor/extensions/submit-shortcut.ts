import { Extension } from "@tiptap/core";
import { Plugin } from "@tiptap/pm/state";
import {
  createShortcutChord,
  getShortcut,
  isPlainShortcut,
  shortcutMatchesEvent,
  type ShortcutChord,
} from "@multica/core/shortcuts";
import { isImeComposing } from "@multica/core/utils";

const PLAIN_ENTER_SHORTCUT = createShortcutChord("Enter");

export interface SubmitShortcutOptions {
  getEnterAction?: () => (() => void) | undefined;
  getSubmitOnEnter?: () => boolean;
  hasSubmit?: () => boolean;
}

export function shouldHandleSubmitShortcut(
  event: KeyboardEvent,
  options: {
    configuredShortcut: ShortcutChord | null;
    composing: boolean;
    submitOnEnter?: boolean;
  },
): boolean {
  if (event.repeat || options.composing || isImeComposing(event)) {
    return false;
  }
  if (
    options.submitOnEnter &&
    shortcutMatchesEvent(PLAIN_ENTER_SHORTCUT, event)
  ) {
    return true;
  }
  return shortcutMatchesEvent(options.configuredShortcut, event);
}

/**
 * When plain Enter becomes Send, Shift+Enter must inherit the old Enter
 * behavior instead of Tiptap's normal hard-break behavior. Replaying the
 * editor's Enter keymap preserves paragraphs, patched list exit/continuation,
 * code-block newlines, and open suggestion pickers.
 */
export function shouldReplayNativeEnter(
  event: KeyboardEvent,
  configuredShortcut: ShortcutChord | null,
  composing: boolean,
  submitOnEnter = false,
): boolean {
  return (
    !composing &&
    !isImeComposing(event) &&
    (submitOnEnter || isPlainShortcut(configuredShortcut, "Enter")) &&
    event.key === "Enter" &&
    event.shiftKey &&
    !event.metaKey &&
    !event.ctrlKey &&
    !event.altKey
  );
}

/**
 * Tiered-priority dynamic key handler. Suggestion and slash-command plugins
 * get first refusal, while submit still runs before the base editor keymap.
 */
export function createSubmitShortcutExtension(
  onSubmit: () => boolean,
  options?: SubmitShortcutOptions | (() => (() => void) | undefined),
) {
  const getEnterAction =
    typeof options === "function" ? options : options?.getEnterAction;
  const getSubmitOnEnter =
    typeof options === "function" ? undefined : options?.getSubmitOnEnter;
  const hasSubmit =
    typeof options === "function" ? undefined : options?.hasSubmit;

  return Extension.create({
    name: "submitShortcut",
    // Mention/slash extensions use 101, so open pickers get first refusal.
    // Default editor keymaps use 100; reverse extension order places this
    // late-added handler ahead of them while keeping picker priority intact.
    priority: 100,
    addProseMirrorPlugins() {
      const editor = this.editor;
      let replayingEnter = false;
      return [
        new Plugin({
          props: {
            handleKeyDown(view, event) {
              if (replayingEnter) return false;
              const enterAction = getEnterAction?.();
              if (enterAction) {
                if (event.repeat || view.composing || isImeComposing(event)) return false;
                if (event.key === "Enter" && !event.shiftKey && !event.metaKey && !event.ctrlKey && !event.altKey) {
                  enterAction();
                  return true;
                }
                return shouldHandleSubmitShortcut(event, {
                  configuredShortcut: createShortcutChord("Enter", { primary: true }),
                  composing: view.composing,
                }) ? onSubmit() : false;
              }

              // Ordinary editors without an onSubmit handler must not have
              // Enter or Shift+Enter intercepted.
              if (hasSubmit && !hasSubmit()) return false;

              const shortcut = getShortcut("send");
              const submitOnEnter = Boolean(getSubmitOnEnter?.());

              if (
                shouldReplayNativeEnter(
                  event,
                  shortcut,
                  view.composing,
                  submitOnEnter,
                )
              ) {
                replayingEnter = true;
                try {
                  return editor.commands.keyboardShortcut("Enter");
                } finally {
                  replayingEnter = false;
                }
              }

              if (
                !shouldHandleSubmitShortcut(event, {
                  configuredShortcut: shortcut,
                  composing: view.composing,
                  submitOnEnter,
                })
              ) {
                return false;
              }
              return onSubmit();
            },
          },
        }),
      ];
    },
  });
}
