import {
  getShortcutPlatform,
  getShortcutRuntime,
  type ShortcutPlatform,
  type ShortcutRuntime,
} from "./platform";

export type ShortcutActionId =
  | "openSearch"
  | "createIssue"
  | "toggleSidebar"
  | "toggleRightSidebar"
  | "cyclePageWidth"
  | "toggleChat"
  | "newChat"
  | "previousChat"
  | "nextChat"
  | "previousTopic"
  | "nextTopic"
  | "findInIssue"
  | "archiveInboxItem"
  | "markDoneArchiveInboxItem"
  | "unsubscribeArchiveInboxItem"
  | "snoozeInboxItem"
  | "markInboxUnread"
  | "nextInboxItem"
  | "prevInboxItem"
  | "undoInboxAction"
  | "setIssueStatus"
  | "assignIssue"
  | "setIssuePriority"
  | "setIssueLabels"
  | "setIssueDueDate"
  | "moveIssueToProject"
  | "runIssueQuickAction"
  | "replyToIssue"
  | "copyIssueLink"
  | "copyIssueId"
  | "showShortcuts"
  | "send"
  | "voiceInput"
  | "goBack"
  | "goForward"
  | "goInbox"
  | "goChat"
  | "goMyIssues"
  | "goIssues"
  | "goProjects"
  | "goAutopilots"
  | "goAgents"
  | "goSquads"
  | "goUsage"
  | "goRuntimes"
  | "goSkills"
  | "goSettings";

export type ShortcutCategory = "general" | "issue" | "navigation";

export interface ShortcutModifiers {
  /** Command on macOS, Control on Windows/Linux. */
  primary: boolean;
  /** Literal Control, distinct from Command on macOS. */
  control: boolean;
  /** Literal Meta/Windows/Super, distinct from Control on Windows/Linux. */
  meta: boolean;
  alt: boolean;
  shift: boolean;
}

export interface ShortcutChord {
  /** Logical key (`KeyboardEvent.key`), not physical keyboard position. */
  key: string;
  modifiers: ShortcutModifiers;
  /**
   * The key pressed after this one, for a two-key sequence such as G then I.
   * Only navigation actions take sequences (see `isShortcutAllowedForAction`),
   * and a sequence never matches a single event: `GlobalShortcuts` follows it.
   */
  then?: ShortcutChord;
}

export interface ShortcutActionDefinition {
  id: ShortcutActionId;
  category: ShortcutCategory;
  defaultShortcut: ShortcutChord | null;
  /** Whether the global handler may run while focus is inside an editor/control. */
  allowInEditable: boolean;
  /**
   * Actions whose key this one takes over on its own surface only, so the two
   * may share a binding: Previous chat is Go back's key while focus is in a
   * chat, and Go back everywhere else.
   */
  sharesKeyWith?: readonly ShortcutActionId[];
  /**
   * The default where it differs by platform or runtime; `defaultShortcut`
   * is the default everywhere else. Read it through `getDefaultShortcut`.
   */
  platformDefault?: (platform: ShortcutPlatform, runtime: ShortcutRuntime) => ShortcutChord | null;
}

export function createShortcutChord(
  key: string,
  modifiers: Partial<ShortcutModifiers> = {},
): ShortcutChord {
  return {
    key,
    modifiers: {
      primary: false,
      control: false,
      meta: false,
      alt: false,
      shift: false,
      ...modifiers,
    },
  };
}

/** A plain key followed by another, such as G then I. */
export function createShortcutSequence(
  first: string,
  then: ShortcutChord,
): ShortcutChord {
  return { ...createShortcutChord(first), then };
}

const primary = (key: string) =>
  createShortcutChord(key, { primary: true });

// Previous / Next topic: Shift on the Previous / Next chat keys. Shift+[
// types "{" on US layouts, and that is the key the event carries. Browsers on
// macOS keep ⇧⌘[ / ⇧⌘] for switching their own tabs and never pass them to
// the page, so there Option takes Shift's place (⌥⌘[ / ⌥⌘]). Elsewhere, and
// in the desktop app, Shift it is.
const topicKey = (bracket: "[" | "]") => {
  const shifted = createShortcutChord(bracket === "[" ? "{" : "}", { primary: true, shift: true });
  return {
    defaultShortcut: shifted,
    platformDefault: (platform: ShortcutPlatform, runtime: ShortcutRuntime) =>
      platform === "macos" && runtime === "web"
        ? createShortcutChord(bracket, { primary: true, alt: true })
        : shifted,
  };
};

const go = (key: string) => createShortcutSequence("G", createShortcutChord(key));

export const SHORTCUT_ACTIONS: readonly ShortcutActionDefinition[] = [
  { id: "openSearch", category: "general", defaultShortcut: primary("K"), allowInEditable: true },
  { id: "createIssue", category: "general", defaultShortcut: createShortcutChord("C"), allowInEditable: false },
  { id: "toggleSidebar", category: "general", defaultShortcut: primary("B"), allowInEditable: false },
  {
    id: "toggleRightSidebar",
    category: "general",
    defaultShortcut: primary("/"),
    // `useRightSidebarShortcut` runs Command/Control chords inside editors too.
    // This stays false so saved plain-key bindings remain valid outside them.
    allowInEditable: false,
  },
  // Shift+W cycles page reading width (Standard -> Wide -> Full) across
  // reading surfaces without colliding with Cmd+W / Ctrl+W tab closing.
  {
    id: "cyclePageWidth",
    category: "general",
    defaultShortcut: createShortcutChord("W", { shift: true }),
    allowInEditable: false,
  },
  // Mod+J follows the "toggle a docked panel" convention, and is one of the few
  // letters this module's own policy leaves free on every platform and runtime:
  // it is neither app-owned (PRIMARY_RESERVED_VARIANTS) nor browser-owned
  // (BROWSER_ONLY_PRIMARY_RESERVED_KEYS). `allowInEditable` because the point of
  // the binding is reaching — and dismissing — chat without a mouse, which has
  // to keep working while the caret sits in the chat composer itself.
  { id: "toggleChat", category: "general", defaultShortcut: primary("J"), allowInEditable: true },
  // Ask Multica from the keyboard: Shift on the chat toggle, so the two chat
  // chords sit together. Shift+J is outside every reserved set, as is Mod+J.
  {
    id: "newChat",
    category: "general",
    defaultShortcut: createShortcutChord("J", { primary: true, shift: true }),
    allowInEditable: true,
  },
  // Back and Forward inside a chat: the chat above or below the open one in
  // the list. These are Go back / Go forward's keys, which stand down while
  // the caret is in an editor, so in the chat composer, where the caret sits
  // after every switch, the chord was free; outside a chat surface Go back
  // and Go forward keep it. `allowInEditable` so it works from the composer.
  {
    id: "previousChat",
    category: "general",
    defaultShortcut: primary("["),
    allowInEditable: true,
    sharesKeyWith: ["goBack"],
  },
  {
    id: "nextChat",
    category: "general",
    defaultShortcut: primary("]"),
    allowInEditable: true,
    sharesKeyWith: ["goForward"],
  },
  // The open chat's topics, in the rail's order: All messages, General, then
  // the open topics. Chat page only; see `topicKey` for the keys.
  { id: "previousTopic", category: "general", ...topicKey("["), allowInEditable: true },
  { id: "nextTopic", category: "general", ...topicKey("]"), allowInEditable: true },
  { id: "findInIssue", category: "general", defaultShortcut: primary("F"), allowInEditable: true },
  {
    id: "archiveInboxItem",
    category: "general",
    defaultShortcut: createShortcutChord("E"),
    allowInEditable: false,
  },
  {
    id: "markDoneArchiveInboxItem",
    category: "general",
    defaultShortcut: createShortcutChord("D"),
    allowInEditable: false,
  },
  // Shift on archive: "archive, and stop telling me about this issue".
  {
    id: "unsubscribeArchiveInboxItem",
    category: "general",
    defaultShortcut: createShortcutChord("E", { shift: true }),
    allowInEditable: false,
  },
  {
    id: "snoozeInboxItem",
    category: "general",
    defaultShortcut: createShortcutChord("H"),
    allowInEditable: false,
  },
  {
    id: "markInboxUnread",
    category: "general",
    defaultShortcut: createShortcutChord("U"),
    allowInEditable: false,
  },
  {
    id: "nextInboxItem",
    category: "general",
    defaultShortcut: createShortcutChord("J"),
    allowInEditable: false,
  },
  {
    id: "prevInboxItem",
    category: "general",
    defaultShortcut: createShortcutChord("K"),
    allowInEditable: false,
  },
  {
    id: "undoInboxAction",
    category: "general",
    defaultShortcut: createShortcutChord("Z"),
    allowInEditable: false,
  },
  // Issue verbs act on the issue in front of the user: a peek, a list
  // selection, or the open issue (Inbox detail or issue page). The letters
  // follow Linear, including ⇧P for project (P is priority) and ⇧D for due date.
  { id: "setIssueStatus", category: "issue", defaultShortcut: createShortcutChord("S"), allowInEditable: false },
  { id: "assignIssue", category: "issue", defaultShortcut: createShortcutChord("A"), allowInEditable: false },
  { id: "setIssuePriority", category: "issue", defaultShortcut: createShortcutChord("P"), allowInEditable: false },
  { id: "setIssueLabels", category: "issue", defaultShortcut: createShortcutChord("L"), allowInEditable: false },
  {
    id: "setIssueDueDate",
    category: "issue",
    defaultShortcut: createShortcutChord("D", { shift: true }),
    allowInEditable: false,
  },
  {
    id: "moveIssueToProject",
    category: "issue",
    defaultShortcut: createShortcutChord("P", { shift: true }),
    allowInEditable: false,
  },
  { id: "runIssueQuickAction", category: "issue", defaultShortcut: createShortcutChord("Q"), allowInEditable: false },
  { id: "replyToIssue", category: "issue", defaultShortcut: createShortcutChord("R"), allowInEditable: false },
  // ⇧L pairs with L (labels) just like ⇧P pairs with P (priority); ⌘. follows
  // Linear's Copy Issue ID binding and stays free across browsers and desktop.
  {
    id: "copyIssueLink",
    category: "issue",
    defaultShortcut: createShortcutChord("L", { shift: true }),
    allowInEditable: false,
  },
  {
    id: "copyIssueId",
    category: "issue",
    defaultShortcut: createShortcutChord(".", { primary: true }),
    allowInEditable: false,
  },
  // `?` is Shift+/ on most layouts, and arrives as "?" with Shift held.
  {
    id: "showShortcuts",
    category: "general",
    defaultShortcut: createShortcutChord("?", { shift: true }),
    allowInEditable: false,
  },
  { id: "send", category: "general", defaultShortcut: primary("Enter"), allowInEditable: true },
  // Voice input works where the caret is, so it must fire inside editors. It
  // is matched on keydown AND keyup (holding it is push-to-talk), so the voice
  // layer handles it rather than the global dispatcher. Unassigned by default:
  // users pick their own chord in Settings.
  {
    id: "voiceInput",
    category: "general",
    defaultShortcut: null,
    allowInEditable: true,
  },
  // Browser-style history navigation (Mod+[ / Mod+]). Neither bracket is
  // app-owned (PRIMARY_RESERVED_VARIANTS) nor browser-owned
  // (BROWSER_ONLY_PRIMARY_RESERVED_KEYS), so both are recordable on every
  // platform and runtime. `allowInEditable` is false so the chord never steps
  // away from the page while the caret sits in an input, textarea, or editor.
  { id: "goBack", category: "navigation", defaultShortcut: primary("["), allowInEditable: false },
  { id: "goForward", category: "navigation", defaultShortcut: primary("]"), allowInEditable: false },
  // G then a letter, as in Linear and GitHub. T is Issues (tasks): I is Inbox.
  { id: "goInbox", category: "navigation", defaultShortcut: go("I"), allowInEditable: false },
  { id: "goChat", category: "navigation", defaultShortcut: go("C"), allowInEditable: false },
  { id: "goMyIssues", category: "navigation", defaultShortcut: go("M"), allowInEditable: false },
  { id: "goIssues", category: "navigation", defaultShortcut: go("T"), allowInEditable: false },
  { id: "goProjects", category: "navigation", defaultShortcut: go("P"), allowInEditable: false },
  { id: "goAutopilots", category: "navigation", defaultShortcut: null, allowInEditable: false },
  { id: "goAgents", category: "navigation", defaultShortcut: go("A"), allowInEditable: false },
  { id: "goSquads", category: "navigation", defaultShortcut: null, allowInEditable: false },
  { id: "goUsage", category: "navigation", defaultShortcut: null, allowInEditable: false },
  { id: "goRuntimes", category: "navigation", defaultShortcut: null, allowInEditable: false },
  { id: "goSkills", category: "navigation", defaultShortcut: null, allowInEditable: false },
  { id: "goSettings", category: "navigation", defaultShortcut: null, allowInEditable: false },
] as const;

export const SHORTCUT_ACTION_BY_ID = Object.fromEntries(
  SHORTCUT_ACTIONS.map((action) => [action.id, action]),
) as Record<ShortcutActionId, ShortcutActionDefinition>;

/**
 * Whether two actions may hold the same binding because one of them takes the
 * key only on its own surface (see `sharesKeyWith`).
 */
export function shortcutActionsShareKey(left: ShortcutActionId, right: ShortcutActionId): boolean {
  return (
    !!SHORTCUT_ACTION_BY_ID[left].sharesKeyWith?.includes(right) ||
    !!SHORTCUT_ACTION_BY_ID[right].sharesKeyWith?.includes(left)
  );
}

/**
 * An action's default on `platform` and `runtime`: its `platformDefault` when
 * it has one, else `defaultShortcut`.
 */
export function getDefaultShortcut(
  actionId: ShortcutActionId,
  platform: ShortcutPlatform = getShortcutPlatform(),
  runtime: ShortcutRuntime = getShortcutRuntime(),
): ShortcutChord | null {
  const action = SHORTCUT_ACTION_BY_ID[actionId];
  return action.platformDefault ? action.platformDefault(platform, runtime) : action.defaultShortcut;
}

export type FixedShortcutConflictId =
  | "listMoveDown"
  | "listMoveUp"
  | "listSelect"
  | "listPeek"
  | "collectionSearch";

export type ShortcutConflictId = ShortcutActionId | FixedShortcutConflictId;

export interface FixedShortcutDefinition {
  id: FixedShortcutConflictId;
  shortcut: ShortcutChord;
  /** Actions that share this key on a non-overlapping surface (Inbox J/K). */
  exemptActions?: readonly ShortcutActionId[];
}

/**
 * Fixed list/cursor and collection-search shortcuts that cannot be shadowed by
 * a user-rebound action in Settings › Shortcuts.
 */
export const FIXED_CONFLICT_SHORTCUTS: readonly FixedShortcutDefinition[] = [
  { id: "listMoveDown", shortcut: createShortcutChord("J"), exemptActions: ["nextInboxItem"] },
  { id: "listMoveUp", shortcut: createShortcutChord("K"), exemptActions: ["prevInboxItem"] },
  { id: "listSelect", shortcut: createShortcutChord("X") },
  { id: "listPeek", shortcut: createShortcutChord("Space") },
  { id: "collectionSearch", shortcut: createShortcutChord("/") },
] as const;

const FIXED_CONFLICT_IDS = new Set<string>(FIXED_CONFLICT_SHORTCUTS.map((entry) => entry.id));

export function isFixedShortcutConflictId(id: ShortcutConflictId): id is FixedShortcutConflictId {
  return FIXED_CONFLICT_IDS.has(id);
}

const MODIFIER_KEYS = new Set([
  "Alt", "AltGraph", "CapsLock", "Control", "Fn", "FnLock", "Hyper",
  "Meta", "NumLock", "ScrollLock", "Shift", "Super", "Symbol", "SymbolLock",
]);
const NON_ACTIONABLE_KEYS = new Set(["Dead", "Process", "Unidentified"]);
const KEY_LABELS: Record<string, string> = {
  " ": "Space",
  // macOS types a non-breaking space for Option+Space.
  "\u00a0": "Space",
  ArrowUp: "Up",
  ArrowDown: "Down",
  ArrowLeft: "Left",
  ArrowRight: "Right",
  Esc: "Escape",
  "+": "Plus",
  "-": "Minus",
  "=": "Equals",
  "_": "Underscore",
};

const CODE_KEYS: Record<string, string> = {
  Space: "Space",
  Minus: "Minus",
  Equal: "Equals",
  BracketLeft: "[",
  BracketRight: "]",
  Backslash: "\\",
  Semicolon: ";",
  Quote: "'",
  Comma: ",",
  Period: ".",
  Slash: "/",
  Backquote: "`",
};

function keyFromCode(code: unknown): string | null {
  if (typeof code !== "string") return null;
  const match = /^(?:Key([A-Z])|Digit([0-9]))$/.exec(code);
  if (match) return match[1] ?? match[2] ?? null;
  return CODE_KEYS[code] ?? null;
}

// Option is a glyph modifier on macOS: ⌥G arrives as "©" and ⌥E as a dead
// key, even with Command held. Those chords are named by physical key instead.
function isComposedOptionKey(key: string): boolean {
  return key === "Dead" || (key.length === 1 && key.charCodeAt(0) > 0x7e);
}

function eventKey(
  event: KeyboardEvent,
  platform: ShortcutPlatform,
  physicalOption: boolean,
): string | null {
  // Synthetic events (e.g. Chrome autofill) may omit `key` entirely.
  if (typeof event.key !== "string") return null;
  if (MODIFIER_KEYS.has(event.key)) return null;
  if (
    physicalOption &&
    platform === "macos" &&
    event.altKey &&
    isComposedOptionKey(event.key)
  ) {
    return keyFromCode(event.code);
  }
  if (NON_ACTIONABLE_KEYS.has(event.key)) return null;
  const key = KEY_LABELS[event.key] ?? event.key;
  if (key.length === 1 && /[a-z]/i.test(key)) return key.toUpperCase();
  return key;
}

export function isShortcutChordActionable(shortcut: ShortcutChord): boolean {
  return shortcut.key.length > 0 &&
    !MODIFIER_KEYS.has(shortcut.key) &&
    !NON_ACTIONABLE_KEYS.has(shortcut.key);
}

/** Whether `key` is a modifier pressed on its own, on the way to a chord. */
export function isShortcutModifierKey(key: unknown): boolean {
  return typeof key === "string" && MODIFIER_KEYS.has(key);
}

function chordWithEventModifiers(
  key: string | null,
  event: KeyboardEvent,
  platform: ShortcutPlatform,
): ShortcutChord | null {
  const mac = platform === "macos";
  // Firefox on macOS reports Option as AltGraph; elsewhere AltGraph means the
  // key is typing a character, not forming a chord.
  if (!mac && event.getModifierState?.("AltGraph")) return null;
  if (!key) return null;
  return createShortcutChord(key, {
    primary: mac ? event.metaKey : event.ctrlKey,
    control: mac ? event.ctrlKey : false,
    meta: mac ? false : event.metaKey,
    alt: event.altKey,
    shift: event.shiftKey,
  });
}

/** Match the held modifiers before the action key is pressed. */
export function shortcutModifiersMatchEvent(
  shortcut: ShortcutChord,
  event: KeyboardEvent,
  platform: ShortcutPlatform = getShortcutPlatform(),
): boolean {
  return shortcutChordEquals(shortcut, chordWithEventModifiers(shortcut.key, event, platform));
}

/** Convert a key event into a platform-aware, structured chord. */
export function shortcutFromEvent(
  event: KeyboardEvent,
  platform: ShortcutPlatform = getShortcutPlatform(),
): ShortcutChord | null {
  return chordWithEventModifiers(eventKey(event, platform, true), event, platform);
}

export function shortcutChordEquals(
  left: ShortcutChord | null,
  right: ShortcutChord | null,
): boolean {
  if (left === null || right === null) return left === right;
  if (left.then || right.then) {
    if (!left.then || !right.then || !shortcutChordEquals(left.then, right.then)) return false;
  }
  return (
    left.key === right.key &&
    left.modifiers.primary === right.modifiers.primary &&
    left.modifiers.control === right.modifiers.control &&
    left.modifiers.meta === right.modifiers.meta &&
    left.modifiers.alt === right.modifiers.alt &&
    left.modifiers.shift === right.modifiers.shift
  );
}

/** The first key of a sequence, or the chord itself. */
export function shortcutFirstStep(shortcut: ShortcutChord): ShortcutChord {
  if (!shortcut.then) return shortcut;
  const { then: _then, ...first } = shortcut;
  return first;
}

/** Exact matcher: any additional modifier intentionally makes the event differ. */
export function shortcutMatchesEvent(
  shortcut: ShortcutChord | null,
  event: KeyboardEvent,
  platform: ShortcutPlatform = getShortcutPlatform(),
): boolean {
  // `null` means two different things at this boundary: an action without an
  // assigned shortcut, or an event that contains no actionable key (for
  // example pressing Command/Control/Shift by itself). Neither may execute an
  // action, even though `shortcutChordEquals(null, null)` is useful elsewhere
  // when comparing persisted values.
  if (!shortcut || shortcut.then) return false;
  const eventShortcut = shortcutFromEvent(event, platform);
  if (eventShortcut !== null && shortcutChordEquals(shortcut, eventShortcut)) {
    return true;
  }
  // Option chords recorded before they were named by physical key persisted
  // the composed symbol (⌘⌥G as "©") and must keep firing.
  const composedShortcut = chordWithEventModifiers(eventKey(event, platform, false), event, platform);
  return composedShortcut !== null && shortcutChordEquals(shortcut, composedShortcut);
}

export function isPlainShortcut(
  shortcut: ShortcutChord | null,
  key: string,
): boolean {
  return shortcutChordEquals(shortcut, createShortcutChord(key));
}

export function formatShortcut(
  shortcut: ShortcutChord | null,
  platform: ShortcutPlatform = getShortcutPlatform(),
): string {
  if (!shortcut) return "—";
  if (shortcut.then) {
    return `${formatShortcut(shortcutFirstStep(shortcut), platform)} ${formatShortcut(shortcut.then, platform)}`;
  }
  const { modifiers } = shortcut;
  const keyLabels: Record<string, string> = {
    Enter: platform === "macos" ? "↵" : "Enter",
    Backspace: platform === "macos" ? "⌫" : "Backspace",
    Delete: platform === "macos" ? "⌦" : "Delete",
    Escape: "Esc",
    Up: "↑",
    Down: "↓",
    Left: "←",
    Right: "→",
    Plus: "+",
    Minus: platform === "macos" ? "−" : "-",
    Equals: "=",
    Underscore: "_",
    Space: "Space",
  };
  // Shift+[ arrives as "{" on US layouts; with Shift shown, name the key.
  const shiftedBrackets: Record<string, string> = { "{": "[", "}": "]" };
  const key =
    keyLabels[shortcut.key] ??
    (modifiers.shift ? shiftedBrackets[shortcut.key] : undefined) ??
    shortcut.key;

  if (platform === "macos") {
    return [
      modifiers.control ? "⌃" : "",
      modifiers.alt ? "⌥" : "",
      modifiers.shift ? "⇧" : "",
      modifiers.primary ? "⌘" : "",
      modifiers.meta ? "Meta" : "",
      key,
    ].join("");
  }

  return [
    modifiers.primary ? "Ctrl" : null,
    modifiers.control ? "Control" : null,
    modifiers.meta ? (platform === "windows" ? "Win" : "Super") : null,
    modifiers.alt ? "Alt" : null,
    modifiers.shift ? "Shift" : null,
    key,
  ].filter(Boolean).join("+");
}

export function isEditableShortcutTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  return (
    target.isContentEditable ||
    target.tagName === "INPUT" ||
    target.tagName === "TEXTAREA" ||
    target.tagName === "SELECT" ||
    target.closest("[contenteditable='true']") !== null
  );
}

/**
 * A control recording a new shortcut (Settings › Shortcuts) marks itself with
 * `data-shortcut-recorder`: every key pressed there is the binding being
 * recorded, so no listener that runs before it may take one.
 */
export function isShortcutRecorderTarget(target: EventTarget | null): boolean {
  return target instanceof Element && target.closest("[data-shortcut-recorder]") !== null;
}

const PORTAL_LAYER_SELECTOR =
  '[role="menu"], [role="dialog"], [role="alertdialog"], [role="listbox"]';

/**
 * Whether an open popup (menu, dialog, listbox) owns the keyboard. Popups are
 * portaled to the body, so page-level listeners still see their keypresses;
 * the `data-base-ui-inert` marker catches modal layers even when focus never
 * left the page.
 */
export function isPortalLayerShortcutTarget(target: EventTarget | null): boolean {
  if (typeof document === "undefined") return false;
  if (document.querySelector("[data-base-ui-inert]") !== null) return true;
  return target instanceof Element && target.closest(PORTAL_LAYER_SELECTOR) !== null;
}

/**
 * Which modifier combinations on top of Command/Ctrl are taken for a key:
 * "any", or the exact extra modifiers ("" bare, "shift", "alt+shift", ...)
 * in the order produced by `extraModifiers`. Everything not listed stays
 * free, so ⌘⇧X is recordable even though ⌘X is Cut.
 */
type ReservedVariants = "any" | readonly string[];

const PRIMARY_RESERVED_VARIANTS: Record<string, ReservedVariants> = {
  // Window operations the app itself owns on every runtime: T opens a new tab
  // (Shift+T reopens the last closed tab), W closes the tab (Shift+W the
  // window), R/F5 is the reload guard, Q quits (Shift+Q logs out on macOS).
  T: "any", W: "any", R: "any", Q: "any",
  // Preferences: the desktop app opens Settings from the main process, and on
  // web the browser opens its own settings — neither leaves the chord free for
  // a product action.
  ",": "any",
  // Zoom accelerators: fixed app shortcuts on desktop, browser zoom on web.
  Equals: "any", Plus: "any", Minus: "any", Underscore: "any", "0": "any",
  // Browser-style direct tab selection: browsers own these on web and the
  // desktop main process owns them for product tabs (Shift+Cmd+3/4/5 are also
  // macOS screenshots). Keeping them reserved also sanitizes any conflicting
  // shortcut override persisted by an older app version.
  "1": "any", "2": "any", "3": "any", "4": "any", "5": "any",
  "6": "any", "7": "any", "8": "any", "9": "any",
  // Editing operations, plus the editing variants the OS and Electron's
  // default menu assign: Shift+V / Alt+Shift+V paste as plain text, Shift+Z
  // redoes. Browser DevTools chords are not listed — a page can claim them.
  A: [""],
  C: [""],
  V: ["", "shift", "alt+shift"],
  X: [""],
  Y: [""],
  Z: ["", "shift"],
};

const MACOS_PRIMARY_RESERVED_VARIANTS: Record<string, ReservedVariants> = {
  // Spotlight, input-source switching, emoji picker, app switcher.
  Space: "any", Tab: "any",
  // Hide / Hide Others and Minimize / Minimize All.
  H: ["", "alt"], M: ["", "alt"],
  // Control+Command+F toggles full screen.
  F: ["control"],
};

// Browsers on macOS switch to the previous / next tab on ⇧⌘[ / ⇧⌘] (the
// event carries "{" / "}" on US layouts) and don't pass them to the page.
// The desktop app has no such menu item, so it can use them.
const MACOS_BROWSER_PRIMARY_RESERVED_VARIANTS: Record<string, ReservedVariants> = {
  "[": ["shift"], "]": ["shift"], "{": ["shift"], "}": ["shift"],
};

// Toggle Developer Tools in Electron's default menu, whose accelerators fire
// even when the page handles the keydown. Browsers let a page claim the same
// chord, so these stay recordable on web.
const MACOS_DESKTOP_PRIMARY_RESERVED_VARIANTS: Record<string, ReservedVariants> = {
  I: ["alt"],
};

const OTHER_DESKTOP_PRIMARY_RESERVED_VARIANTS: Record<string, ReservedVariants> = {
  I: ["shift"],
};

function extraModifiers({ control, meta, alt, shift }: ShortcutModifiers): string {
  return [control && "control", meta && "meta", alt && "alt", shift && "shift"]
    .filter(Boolean)
    .join("+");
}

function isReservedIn(
  table: Record<string, ReservedVariants>,
  shortcut: ShortcutChord,
): boolean {
  if (!Object.prototype.hasOwnProperty.call(table, shortcut.key)) return false;
  const variants = table[shortcut.key];
  return variants === "any" || variants!.includes(extraModifiers(shortcut.modifiers));
}

// Accelerators owned by the browser UI around a tab: print, address bar,
// new window, bookmark, view source. A web page cannot reliably own them,
// but the Electron renderer receives the bare primary chords as plain
// keydowns — neither the desktop menu nor the desktop shell binds any of
// them — so exactly those are recordable on desktop (MUL-4457).
// Variants with extra modifiers stay reserved on both runtimes: several
// belong to the OS or window manager (Option+Cmd+D toggles the macOS Dock),
// which even the desktop app cannot own.
const BROWSER_ONLY_PRIMARY_RESERVED_KEYS = new Set([
  "P", "L", "N", "D", "U",
]);

/** Browser/window/OS accelerators the app cannot reliably own in `runtime`. */
export function isReservedShortcut(
  shortcut: ShortcutChord,
  platform: ShortcutPlatform = getShortcutPlatform(),
  runtime: ShortcutRuntime = getShortcutRuntime(),
): boolean {
  const { modifiers, key } = shortcut;
  if (key === "F5") return true;
  if (modifiers.primary) {
    if (isReservedIn(PRIMARY_RESERVED_VARIANTS, shortcut)) return true;
    if (BROWSER_ONLY_PRIMARY_RESERVED_KEYS.has(key)) {
      if (runtime !== "desktop" || extraModifiers(modifiers) !== "") return true;
    }
    const mac = platform === "macos";
    if (mac && isReservedIn(MACOS_PRIMARY_RESERVED_VARIANTS, shortcut)) return true;
    if (mac && runtime !== "desktop" && isReservedIn(MACOS_BROWSER_PRIMARY_RESERVED_VARIANTS, shortcut)) {
      return true;
    }
    if (runtime === "desktop") {
      const desktopVariants = mac
        ? MACOS_DESKTOP_PRIMARY_RESERVED_VARIANTS
        : OTHER_DESKTOP_PRIMARY_RESERVED_VARIANTS;
      if (isReservedIn(desktopVariants, shortcut)) return true;
    }
  }

  if (platform === "macos") {
    if (modifiers.control && ["Up", "Down", "Left", "Right"].includes(key)) return true;
  } else {
    // Windows/Super shortcuts are owned by the shell/window manager and often
    // never reach the browser. Reject all of them instead of pretending a
    // recorded binding will be dependable.
    if (modifiers.meta) return true;
    if (modifiers.alt && (key === "Tab" || key === "F4")) return true;
  }

  return false;
}

const PLAIN_GLOBAL_RESERVED_KEYS = new Set([
  "Enter", "Space", "Tab", "Escape", "Backspace", "Delete",
  "Up", "Down", "Left", "Right", "Home", "End", "PageUp", "PageDown",
]);

function hasShortcutModifier(shortcut: ShortcutChord): boolean {
  const { modifiers } = shortcut;
  return modifiers.primary || modifiers.control || modifiers.meta ||
    modifiers.alt || modifiers.shift;
}

function hasCommandModifier(shortcut: ShortcutChord): boolean {
  const { modifiers } = shortcut;
  return modifiers.primary || modifiers.control || modifiers.meta;
}

/**
 * Whether a chord can run while the caret is in a field: Command/Control chords
 * never type a character, while plain, Shift and Option/Alt ones may.
 */
export function isShortcutSafeInEditable(shortcut: ShortcutChord | null): boolean {
  return shortcut !== null && !shortcut.then && hasCommandModifier(shortcut);
}

/**
 * Product-level safety policy layered on top of OS/browser reservations.
 * Plain text keys are useful for non-editable navigation (for example `C`),
 * but an action allowed inside editors must not fire while the user types.
 * Send is the one deliberate exception: plain Enter is supported explicitly.
 */
export function isShortcutAllowedForAction(
  actionId: ShortcutActionId,
  shortcut: ShortcutChord,
  platform: ShortcutPlatform = getShortcutPlatform(),
  runtime: ShortcutRuntime = getShortcutRuntime(),
): boolean {
  if (shortcut.then) return isSequenceAllowedForAction(actionId, shortcut);
  if (!isShortcutChordActionable(shortcut)) return false;
  if (isReservedShortcut(shortcut, platform, runtime)) return false;
  // Tab is focus navigation (and Ctrl+Tab is browser tab navigation) on every
  // supported platform. It is never a dependable product-level binding.
  if (shortcut.key === "Tab") return false;
  const hasModifier = hasShortcutModifier(shortcut);
  const hasCommand = hasCommandModifier(shortcut);

  if (actionId === "send") {
    return shortcutChordEquals(shortcut, createShortcutChord("Enter")) ||
      shortcutChordEquals(
        shortcut,
        createShortcutChord("Enter", { primary: true }),
      );
  }
  // Held while talking, so Option/Alt chords are allowed too: they leave
  // typing alone as long as the key is not a printable character.
  if (actionId === "voiceInput") {
    return hasCommand || (shortcut.modifiers.alt && (shortcut.key === "Space" || shortcut.key.length > 1));
  }
  if (SHORTCUT_ACTION_BY_ID[actionId].allowInEditable) {
    return hasCommand;
  }
  return hasModifier || !PLAIN_GLOBAL_RESERVED_KEYS.has(shortcut.key);
}

/**
 * Whether `first` may start a sequence for `actionId`. A sequence starts with
 * a bare printable key (G) and goes on with another printable key, Shift
 * allowed. Both stay out of editors, so only actions that never run there may
 * take one, and among those only navigation, which `GlobalShortcuts` follows;
 * other actions are matched one event at a time.
 */
export function canStartShortcutSequence(actionId: ShortcutActionId, first: ShortcutChord): boolean {
  const action = SHORTCUT_ACTION_BY_ID[actionId];
  if (action.category !== "navigation" || action.allowInEditable) return false;
  return !first.then && isSequenceKey(first) && !hasShortcutModifier(first);
}

function isSequenceAllowedForAction(actionId: ShortcutActionId, shortcut: ShortcutChord): boolean {
  const then = shortcut.then!;
  return (
    canStartShortcutSequence(actionId, shortcutFirstStep(shortcut)) &&
    isSequenceKey(then) &&
    !then.then &&
    !hasCommandModifier(then) &&
    !then.modifiers.alt
  );
}

function isSequenceKey(shortcut: ShortcutChord): boolean {
  return isShortcutChordActionable(shortcut) && shortcut.key.length === 1 && shortcut.key !== " ";
}

/** One-time parser for v1 string preferences persisted before structured chords. */
export function parseLegacyShortcut(value: string): ShortcutChord | null {
  if (!value) return null;
  const parts = value.split("+");
  const key = parts.pop();
  if (!key) return null;
  const knownModifiers = new Set(["Mod", "Ctrl", "Meta", "Alt", "Shift"]);
  if (parts.some((part) => !knownModifiers.has(part))) return null;
  return createShortcutChord(key, {
    primary: parts.includes("Mod"),
    control: parts.includes("Ctrl"),
    meta: parts.includes("Meta"),
    alt: parts.includes("Alt"),
    shift: parts.includes("Shift"),
  });
}
