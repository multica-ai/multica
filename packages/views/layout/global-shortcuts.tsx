"use client";

import { useEffect, useRef, useState } from "react";
import { AnimatePresence, motion } from "motion/react";
import { toast } from "sonner";
import { nextContentWidth, useAppearanceStore, useReducedMotion } from "@multica/core/appearance";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { useSidebar } from "@multica/ui/components/ui/sidebar";
import {
  findSavedShortcutAction,
  formatShortcut,
  getShortcut,
  isEditableShortcutTarget,
  isPlainShortcut,
  isPortalLayerShortcutTarget,
  isShortcutModifierKey,
  isShortcutRecorderTarget,
  shortcutChordEquals,
  shortcutFirstStep,
  shortcutMatchesEvent,
  SHORTCUT_ACTION_BY_ID,
  useShortcutStore,
  type ShortcutActionId,
  type ShortcutChord,
} from "@multica/core/shortcuts";
import { useChatStore } from "@multica/core/chat";
import { useSearchStore, useCommandBarContextStore } from "@multica/core/command-bar";
import { useModalStore } from "@multica/core/modals";
import { useV1LayoutOverride } from "@multica/core/navigation";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useIsGuest } from "@multica/core/permissions";
import { isImeComposing } from "@multica/core/utils";
import { useDropComposerFocusOnNavigation } from "../chat/components/use-chat-input-focus";
import { canUseFloatingChatSurface } from "../chat/floating-chat-visibility";
import { ShortcutKeycaps } from "../common/shortcut-keycaps";
import { handleWorkspaceUndoKeyDown } from "../common/workspace-undo";
import { timelineJumpFor } from "../issues/components/timeline-jump";
import { issueTargetFromContexts } from "../search/issue-target";
import { useAppShell } from "./app-shell-context";
import { openCreateIssueForPath } from "./global-actions";
import { useT } from "../i18n";
import { useNavigation } from "../navigation";

const GLOBAL_ACTIONS: readonly ShortcutActionId[] = [
  "openSearch",
  "createIssue",
  "toggleSidebar",
  "cyclePageWidth",
  "toggleChat",
  "newChat",
  "showShortcuts",
  "goBack",
  "goForward",
  "goInbox",
  "goChat",
  "goMyIssues",
  "goIssues",
  "goProjects",
  "goAutopilots",
  "goAgents",
  "goSquads",
  "goUsage",
  "goRuntimes",
  "goSkills",
  "goSettings",
  "jumpToIssueBottom",
];

/** The issue timeline jump, which claims its key only while a timeline is mounted. */
const ISSUE_JUMPS = new Set<ShortcutActionId>(["jumpToIssueBottom"]);

export function shouldIgnoreGlobalShortcutEvent(event: KeyboardEvent): boolean {
  return event.defaultPrevented || event.repeat || isImeComposing(event);
}

/**
 * What a guest (MUL-9420) cannot do from the keyboard: it has only the Work
 * pages (any other page sends it back to the Inbox) and edits no issue. Its
 * keys stay unclaimed, and the shortcut sheet leaves them out.
 */
const GUEST_UNAVAILABLE_ACTIONS = new Set<ShortcutActionId>([
  "createIssue",
  "markDoneArchiveInboxItem",
  "toggleChat",
  "newChat",
  "goChat",
  "goAutopilots",
  "goAgents",
  "goSquads",
  "goUsage",
  "goRuntimes",
  "goSkills",
  "setIssueStatus",
  "assignIssue",
  "setIssuePriority",
  "setIssueLabels",
  "setIssueDueDate",
  "moveIssueToProject",
  "runIssueQuickAction",
]);

export function isShortcutActionAvailable(actionId: ShortcutActionId, guest: boolean): boolean {
  return !guest || !GUEST_UNAVAILABLE_ACTIONS.has(actionId);
}

/** How long the first key of a sequence (G) waits for the second. */
export const SHORTCUT_SEQUENCE_TIMEOUT_MS = 1500;

/** Executes configurable product-level shortcuts inside the dashboard shell. */
export function GlobalShortcuts() {
  const { toggleSidebar } = useSidebar();
  const shell = useAppShell();
  const toggleNav = shell?.toggleNav ?? toggleSidebar;
  const { t: tSettings } = useT("settings");
  const navigation = useNavigation();
  const workspacePaths = useWorkspacePaths();
  const workspace = useCurrentWorkspace();
  const workspaceId = workspace?.id;
  const { v1LayoutEnabled } = useV1LayoutOverride(workspace);
  const v1Enabled = shell ? shell.v1Enabled : v1LayoutEnabled;
  const guest = useIsGuest(workspaceId);
  const reduceMotion = useReducedMotion();
  const [pendingFirst, setPendingFirst] = useState<ShortcutChord | null>(null);

  // Keep the latest render values in a ref so updating `pendingFirst` for the
  // G … HUD never tears down the window/document listeners or cancels an
  // active sequence (`useWorkspacePaths()` returns a fresh object each render).
  const depsRef = useRef({ guest, navigation, tSettings, toggleNav, v1Enabled, workspaceId, workspacePaths });
  depsRef.current = { guest, navigation, tSettings, toggleNav, v1Enabled, workspaceId, workspacePaths };

  // Here because every dashboard shell mounts this once, classic or 1.0, so
  // it sees every navigation.
  useDropComposerFocusOnNavigation();

  // Subscribe so changing a binding in Settings refreshes any rendered HUD.
  useShortcutStore((state) => state.overrides);

  useEffect(() => {
    const destinationsOf = () => {
      const { workspacePaths: p } = depsRef.current;
      const chatPath = p.chat();
      const destinations: Partial<Record<ShortcutActionId, string>> = {
        goInbox: p.inbox(),
        goChat: chatPath,
        goMyIssues: p.myIssues(),
        goIssues: p.issues(),
        goProjects: p.projects(),
        goAutopilots: p.autopilots(),
        goAgents: p.agents(),
        goSquads: p.squads(),
        goUsage: p.usage(),
        goRuntimes: p.runtimes(),
        goSkills: p.skills(),
        goSettings: p.settings(),
      };
      return { chatPath, destinations };
    };

    // Read at press time rather than subscribing: the preference only matters
    // the instant the chord fires, and the overlay is gone from the Chat tab.
    // An unavailable overlay must not claim the chord either — returning false
    // from the finder leaves the keypress its outside-the-app meaning instead of
    // swallowing it for an action that would visibly do nothing.
    const canUseFloatingChat = () =>
      canUseFloatingChatSurface(
        useChatStore.getState().floatingChatEnabled,
        depsRef.current.navigation.pathname,
        depsRef.current.workspacePaths.chat(),
      );

    // The jump for the timeline of the issue in front of the user, as R picks
    // the composer. Read at press time, and null without a timeline (a list
    // selection has none) so the key stays unclaimed and keeps its meaning.
    const issueJump = (actionId: ShortcutActionId) => {
      if (!ISSUE_JUMPS.has(actionId)) return null;
      const contexts = useCommandBarContextStore.getState().entries.map((entry) => entry.context);
      const target = issueTargetFromContexts(contexts);
      return target?.kind === "single" ? timelineJumpFor(target.issue.id) : null;
    };

    const run = (actionId: ShortcutActionId) => {
      if (ISSUE_JUMPS.has(actionId)) {
        issueJump(actionId)?.bottom();
        return;
      }
      const { navigation: nav, toggleNav: toggle, v1Enabled: isV1, workspacePaths: p } = depsRef.current;
      if (actionId === "openSearch") {
        useSearchStore.getState().toggle();
        return;
      }
      if (actionId === "toggleChat") {
        if (isV1) {
          nav.push(p.chat());
          return;
        }
        useChatStore.getState().toggle();
        return;
      }
      if (actionId === "newChat") {
        if (isV1) {
          useChatStore.getState().setActiveSession(null);
          nav.push(`${p.chat()}?new=1`);
          return;
        }
        // Like pressing Ask Multica: a second press closes the new chat it opened.
        const chat = useChatStore.getState();
        if (chat.isOpen && chat.activeSessionId === null) chat.setOpen(false);
        else chat.startNewChat();
        return;
      }
      if (actionId === "toggleSidebar") {
        toggle();
        return;
      }
      if (actionId === "cyclePageWidth") {
        const state = useAppearanceStore.getState();
        const next = nextContentWidth(state.contentWidth);
        state.set({ contentWidth: next });
        const { tSettings: ts } = depsRef.current;
        toast(
          ts(($) => $.appearance.content_width.switched_toast, {
            width: ts(($) => $.appearance.content_width[next]),
          }),
          { id: "content-width-toast" },
        );
        return;
      }
      if (actionId === "goBack") {
        nav.back();
        return;
      }
      if (actionId === "goForward") {
        // Optional on the adapter: an isolated window without a forward stack
        // leaves it undefined, in which case the chord is simply a no-op.
        nav.forward?.();
        return;
      }
      if (actionId === "createIssue") {
        if (useModalStore.getState().modal) return;
        openCreateIssueForPath(nav.pathname);
        return;
      }
      if (actionId === "showShortcuts") {
        if (useModalStore.getState().modal) return;
        useModalStore.getState().open("keyboard-shortcuts");
        return;
      }

      const { destinations } = destinationsOf();
      const destination = destinations[actionId];
      if (destination && destination !== nav.pathname) {
        nav.push(destination);
      }
    };

    const handleKeyDown = (event: KeyboardEvent) => {
      // Component/editor handlers run before this document-level listener.
      // Respect their preventDefault instead of double-triggering a product
      // action after the focused control already consumed the same chord.
      if (shouldIgnoreGlobalShortcutEvent(event)) return;

      const { guest: isGuest, workspaceId: currentWorkspaceId } = depsRef.current;

      // Non-editable Cmd+Z / Z workspace undo runs before general shortcuts
      // and yields to active Inbox undo toasts on plain Z.
      if (!isGuest && handleWorkspaceUndoKeyDown(event, currentWorkspaceId)) return;
      // Asked once per keypress, and only for a key some action answers.
      let saved: ShortcutActionId | null | undefined;
      const savedOwner = () => (saved === undefined ? (saved = findSavedShortcutAction(event)) : saved);
      const actionId = GLOBAL_ACTIONS.find((candidate) => {
        const action = SHORTCUT_ACTION_BY_ID[candidate];
        if (!action.allowInEditable && isEditableShortcutTarget(event.target)) {
          return false;
        }
        if (
          (candidate === "toggleChat" || candidate === "newChat") &&
          !depsRef.current.v1Enabled &&
          !canUseFloatingChat()
        ) {
          return false;
        }
        if (!isShortcutActionAvailable(candidate, isGuest)) return false;
        if (!shortcutMatchesEvent(getShortcut(candidate), event)) return false;
        // A binding the reader saved owns the key: a default this version added
        // on the same key must not take it from the action they chose. The key
        // then reaches that action's own listener, or keeps its meaning.
        const owner = savedOwner();
        if (owner !== null && owner !== candidate) return false;
        // Asked only once the chord matched, so an unrelated keypress never
        // reads the contexts. A dialog or portal layer keeps its keys, as it
        // does for the issue verbs (R, S, ...), and without a timeline for the
        // issue in front of the user the key stays unclaimed.
        if (ISSUE_JUMPS.has(candidate)) {
          if (isPortalLayerShortcutTarget(event.target) || useModalStore.getState().modal) return false;
          if (!issueJump(candidate)) return false;
        }
        return true;
      });
      if (!actionId) return;

      event.preventDefault();
      run(actionId);
    };

    // Sequences (G then I) are followed on the window, capturing: the second key
    // is often a page's own single-key shortcut (P is priority, C creates an
    // issue), and a pending sequence must take it before any of them.
    let pending: { first: ShortcutChord; timer: ReturnType<typeof setTimeout> } | null = null;
    const clearPending = () => {
      if (pending) clearTimeout(pending.timer);
      pending = null;
      setPendingFirst(null);
    };
    const sequences = () => {
      const isGuest = depsRef.current.guest;
      return GLOBAL_ACTIONS.flatMap((id) => {
        if (!isShortcutActionAvailable(id, isGuest)) return [];
        const shortcut = getShortcut(id);
        if (!shortcut?.then) return [];
        if (ISSUE_JUMPS.has(id) && !issueJump(id)) return [];
        return [{ id, first: shortcutFirstStep(shortcut), then: shortcut.then }];
      });
    };

    const handleSequenceKey = (event: KeyboardEvent) => {
      if (shouldIgnoreGlobalShortcutEvent(event) || isShortcutModifierKey(event.key)) return;
      // A field, a menu, a dialog or a shortcut being recorded owns its keys,
      // even when the pointer took focus there between the two keys.
      if (
        isShortcutRecorderTarget(event.target) ||
        isEditableShortcutTarget(event.target) ||
        isPortalLayerShortcutTarget(event.target) ||
        useModalStore.getState().modal
      ) {
        clearPending();
        return;
      }
      if (pending) {
        const { first } = pending;
        clearPending();
        const match = sequences().find(
          (sequence) => shortcutChordEquals(sequence.first, first) && shortcutMatchesEvent(sequence.then, event),
        );
        // Any other key ends the sequence and keeps its own meaning.
        if (!match) return;
        event.preventDefault();
        event.stopImmediatePropagation();
        run(match.id);
        return;
      }
      const first = sequences().find((sequence) => shortcutMatchesEvent(sequence.first, event))?.first;
      if (!first) return;
      // The focused attachment preview uses G for its overview. Yield at
      // capture time so its key handler can run, leaving G sequences elsewhere.
      if (
        isPlainShortcut(first, "G") &&
        event.target instanceof Element &&
        event.target.closest('[role="region"][aria-keyshortcuts~="G"]')
      ) return;
      event.preventDefault();
      event.stopImmediatePropagation();
      pending = { first, timer: setTimeout(clearPending, SHORTCUT_SEQUENCE_TIMEOUT_MS) };
      setPendingFirst(first);
    };

    window.addEventListener("keydown", handleSequenceKey, true);
    document.addEventListener("keydown", handleKeyDown);
    return () => {
      clearPending();
      window.removeEventListener("keydown", handleSequenceKey, true);
      document.removeEventListener("keydown", handleKeyDown);
    };
  }, []);

  const hudClassName =
    "pointer-events-none fixed right-4 bottom-11 z-50 inline-flex select-none items-center gap-1.5 rounded-full bg-surface-raised px-2.5 py-1.5 text-caption text-muted-foreground shadow-menu ring-1 ring-floating-border";

  if (reduceMotion) {
    return pendingFirst ? (
      <div
        role="status"
        aria-live="polite"
        aria-label={`${formatShortcut(pendingFirst)} …`}
        data-slot="shortcut-sequence-hud"
        className={hudClassName}
      >
        <ShortcutKeycaps shortcut={pendingFirst} size="sm" decorative />
        <span aria-hidden="true" className="leading-none text-muted-foreground">
          …
        </span>
      </div>
    ) : null;
  }

  return (
    <AnimatePresence>
      {pendingFirst && (
        <motion.div
          key="shortcut-sequence-hud"
          role="status"
          aria-live="polite"
          aria-label={`${formatShortcut(pendingFirst)} …`}
          data-slot="shortcut-sequence-hud"
          initial={{ opacity: 0, y: 4, scale: 0.96 }}
          animate={{
            opacity: 1,
            y: 0,
            scale: 1,
            transition: { duration: UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
          }}
          exit={{
            opacity: 0,
            y: 4,
            scale: 0.96,
            transition: { duration: UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
          }}
          className={hudClassName}
        >
          <ShortcutKeycaps shortcut={pendingFirst} size="sm" decorative />
          <span aria-hidden="true" className="leading-none text-muted-foreground">
            …
          </span>
        </motion.div>
      )}
    </AnimatePresence>
  );
}
