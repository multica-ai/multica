"use client";

import type { ReactNode, Ref } from "react";
import { use, useCallback, useEffect, useImperativeHandle, useLayoutEffect, useMemo, useRef, useState } from "react";
import { AnimatePresence, motion } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { ArrowUp, ListEnd, Scan, TriangleAlert, X } from "@multica/ui/icons";
import { IconButton } from "@multica/ui/components/common/icon-button";
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuShortcut,
  ContextMenuTrigger,
} from "@multica/ui/components/ui/context-menu";
import { toast } from "sonner";
import { copyText } from "@multica/ui/lib/clipboard";
import { cn } from "@multica/ui/lib/utils";
import {
  ContentEditor,
  type ContentEditorRef,
  useFileDropZone,
  FileDropOverlay,
  useUploadGate,
  useComposerSubmit,
} from "../../editor";
import { PASTE_AS_FILE_THRESHOLD } from "../../editor/paste-as-file";
import {
  useCoordinatedUploads,
  type UploadDraftBinding,
} from "../../editor/use-coordinated-uploads";
import { SubmitButton } from "@multica/ui/components/common/submit-button";
import { ChatAddMenu } from "./chat-add-menu";
import { CHAT_COLUMN, CHAT_GUTTER } from "./chat-column";
import { useChatStore, DRAFT_NEW_SESSION } from "@multica/core/chat";
import { getCurrentWsId } from "@multica/core/platform";
import { attachmentToDraftUpload, type DraftUpload } from "@multica/core/drafts";
import { createLogger } from "@multica/core/logger";
import { hasActiveSkillRef } from "@multica/core/markdown";
import { shortcutModifiersMatchEvent, useShortcut, type ShortcutChord } from "@multica/core/shortcuts";
import { ShortcutKeycaps } from "../../common/shortcut-keycaps";
import type { MentionItem } from "../../editor/extensions/mention-suggestion";
import { escapeMarkdownLabel } from "../../editor/utils/escape-markdown-label";
import type { AgentSkillRef, Attachment, ChatQuotedMessage, ChatSendOptions, Project } from "@multica/core/types";
import { ProjectPicker } from "../../projects/components/project-picker";
import { ClearablePillButton } from "../../common/pill-button";
import { StorageLimitNotice } from "../../billing/storage-limit-notice";
import { useT } from "../../i18n";
import {
  useComposerVoice,
  VoiceErrorRow,
  VoiceHud,
  VoiceMicButton,
  VoiceSetupDialog,
  VoiceStrip,
  type ComposerVoice,
} from "../../voice";
import { alternateSubmitShortcut } from "../../editor/extensions/submit-shortcut";
import { useCommentDraftStore, useCommentComposerStore, type RunningAgentReply } from "@multica/core/issues/stores";
import { composeAnnotatedReply, EMPTY_REPLY_ANNOTATIONS, hasReplyIntent } from "@multica/core/drafts/reply-annotation";
import { ReplyAnnotations } from "../../issues/components/reply-annotations";
import type { ChatAnnotations } from "./use-chat-annotations";
import { ChatQuoteContext, QuoteBar } from "./chat-quote";
import { CollapsibleSlot } from "./collapsible-slot";

const logger = createLogger("chat.ui");
const EMPTY_UPLOADS: DraftUpload[] = [];
/** Editor identity for the chat composer — see the editorKey note below. */
const CHAT_COMPOSER_EDITOR_KEY = "chat-composer";

function useAlternateSendHeld(shortcut: ShortcutChord | null) {
  const [held, setHeld] = useState(false);
  useEffect(() => {
    if (!shortcut) return;
    const update = (event: KeyboardEvent) => setHeld(shortcutModifiersMatchEvent(shortcut, event));
    const reset = () => setHeld(false);
    window.addEventListener("keydown", update, true);
    window.addEventListener("keyup", update, true);
    window.addEventListener("blur", reset);
    return () => {
      window.removeEventListener("keydown", update, true);
      window.removeEventListener("keyup", update, true);
      window.removeEventListener("blur", reset);
      reset();
    };
  }, [shortcut]);
  return held && !!shortcut;
}

function attachmentReferenceUrls(attachment: Attachment): string[] {
  const withUploadFields = attachment as Attachment & {
    markdownLink?: string;
    link?: string;
  };
  return [
    withUploadFields.markdownLink,
    attachment.markdown_url,
    attachment.download_url,
    attachment.url,
    withUploadFields.link,
    attachment.id ? `/api/attachments/${attachment.id}/download` : "",
  ].filter((url): url is string => !!url);
}

function isAttachmentReferenced(content: string, attachment: Attachment): boolean {
  return attachmentReferenceUrls(attachment).some((url) => content.includes(url));
}

export interface ChatInputHandle {
  /** Include local edits still inside the editor debounce before starting a queue edit. */
  hasDraft: () => boolean;
  /** Focus the composer editor directly. */
  focus: () => void;
  /** Reply to a message: replaces the draft's quote, keeps its text, takes focus. */
  quote: (message: ChatQuotedMessage) => void;
  /** Focus the composer and insert typed or pasted text (used by type/paste-anywhere). */
  focusAndInsertText: (text: string) => void;
  /** Upload dropped or pasted files directly into the composer. */
  uploadFiles: (files: File[]) => void;
  /** True when `node` lives inside the composer card DOM subtree. */
  containsNode: (node: Node) => boolean;
}

const STOP_CLICK_GUARD_MS = 500;

interface ChatInputProps {
  ref?: Ref<ChatInputHandle>;
  /** Shown once if typing or uploading delays an explicit queue edit. */
  restoreDeferredMessage?: string;
  onSend: (
    content: string,
    attachmentIds: string[] | undefined,
    commitInput: (options?: {
      extraDraftKeys?: string[];
      clearEditor?: boolean;
      suppressLocalRollback?: boolean;
    }) => void,
    draftAttachments: Attachment[],
    options?: ChatSendOptions,
  ) => void | boolean | Promise<void | boolean>;
  restoreDraftRequest?: {
    id: string;
    content: string;
    attachments?: Attachment[];
    quotedMessage?: ChatQuotedMessage;
    /**
     * Draft slot this restore targets. When set, the restore only fires while
     * the user is viewing that session — a fire-and-forget send that later
     * fails restores into the session it was sent from, not whatever the user
     * navigated to. Omit to restore into the current draft (legacy behavior).
     */
    sessionId?: string;
  } | null;
  /** One-click send requested by a conversation-starter button. ChatInput
   * adopts the prompt only when there is no draft in progress, then uses the
   * regular submit path for pending state, single-flight and failure recovery. */
  conversationStarterRequest?: {
    id: number;
    content: string;
  } | null;
  /** Consumes the request even when the composer cannot send right now. */
  onConversationStarterApplied?: () => void;
  /** Text to put into the draft for editing, never sent. An empty draft takes
   * it as is; an existing draft keeps its content and gets it appended. */
  draftInsertRequest?: {
    id: number;
    content: string;
  } | null;
  /** Consumes the request even when the composer cannot take it right now. */
  onDraftInsertApplied?: () => void;
  /**
   * Fired when — and only when — the restore's content/attachments were written
   * into the draft. A restore the composer cannot apply yet (the user has work
   * in progress) is NOT reported: it stays pending and lands as soon as the
   * draft is clear. Owners holding a durable server-side restore (#5219) can
   * therefore treat this as the single terminal transition and consume the row.
   */
  onRestoreDraftApplied?: () => void;
  /** True when uploads are available for this composer (an agent is selected).
   *  The transport itself is the coordinated-upload engine (MUL-5181 L2) —
   *  the owner only says whether the affordance exists. When false,
   *  paste/drag/button still type into the editor but no upload fires. */
  uploadEnabled?: boolean;
  onStop?: () => void;
  isRunning?: boolean;
  /** True while the first turn's send request is awaiting its server task id
   *  and can be stopped immediately before the response returns. */
  canStopSubmitting?: boolean;
  /** Enabled only after the server explicitly advertises follow-up queues. */
  allowSubmitWhileRunning?: boolean;
  /** Server-confirmed permission and capability for this exact running turn. */
  canSteerWhileRunning?: boolean;
  hasOrderedFollowUps?: boolean;
  disabled?: boolean;
  /** True when the user has no agent available — disables the editor and
   *  surfaces a distinct placeholder. Kept separate from `disabled` so
   *  archived-session copy stays untouched. */
  noAgent?: boolean;
  /** Replaces the "create an agent" placeholder shown with `noAgent`. */
  noAgentPlaceholder?: string;
  /** True when `disabled` is because the bound agent was archived (retired),
   *  as opposed to the session itself being archived — swaps the placeholder
   *  copy so the read-only reason reads accurately. */
  agentArchived?: boolean;
  /** True when `disabled` is because the owning project is archived (read-only),
   *  so placeholder and disabled Send reason name the project instead of the chat. */
  projectArchived?: boolean;
  /** True when `disabled` is because the caller may no longer INVOKE the bound
   *  agent (flipped to personal, ownership moved, dropped from the allow-list).
   *  Distinct from `noAgent`: an agent IS bound and its transcript is readable,
   *  the caller just cannot run it (MUL-6380). Takes precedence over `noAgent`
   *  in the placeholder — when the only agent in the workspace is the revoked
   *  one, both are true and "create an agent" would be the wrong instruction. */
  agentAccessRevoked?: boolean;
  agentRuntimeRequired?: boolean;
  /** Whether the caller can edit the active agent (bind a runtime).
   *  `null` while the caller's workspace role is unknown (loading or failed). Defaults to true. */
  canEditAgent?: boolean | null;
  /** True while the caller's workspace role is still unknown (loading or failed):
   *  keeps sending blocked without showing an archived or permission-denied message. */
  permissionPending?: boolean;
  /** Name of the currently selected agent, used in the placeholder. */
  agentName?: string;
  /** Optional custom placeholder used while the composer is active/enabled. */
  placeholderOverride?: string;
  /** Target agent's enabled skills pinned first in the `$` picker. Omitted
   *  for composers that are not talking to a workspace agent (Agent Builder),
   *  which then have no `$` skill picker. */
  slashSkills?: AgentSkillRef[];
  /** Rendered at the bottom-left of the input bar — typically the agent picker. */
  leftAdornment?: ReactNode;
  /** Current page and recent entries for chat @ suggestions. */
  contextItems?: MentionItem[];
  /** The issue, project, or doc behind the composer. When set, the
   *  composer offers to send it with the next message (Tab, or the button). */
  pageContext?: MentionItem | null;
  /** Optional project context for the draft or current chat session. */
  projects?: Project[];
  projectId?: string | null;
  onProjectChange?: (projectId: string | null) => void;
  isProjectUpdating?: boolean;
  /** True when the active agent's daemon is too old to inject the project
   *  description into the run brief. Soft signal: selection stays enabled,
   *  the composer only surfaces a warning next to the chip and in the
   *  project submenu. */
  projectContextUnsupported?: boolean;
  /** Monotonic nonce bumped by the owner whenever the compose box should grab
   *  keyboard focus — on a new chat, or once a switch to a chat has landed
   *  with its draft loaded (`useComposerFocusRequest`), so the user can type
   *  right away. 0 (the initial value) is inert, so a plain deep-link open
   *  never steals focus; only an explicit bump does. */
  focusRequest?: number;
  /** Called with `focusRequest` once it has been handled. An owner that
   *  outlives this composer passes 0 afterwards so a remounted composer
   *  doesn't replay it. */
  onFocusRequestApplied?: (request: number) => void;
  /** Reports the draft the editor holds (`null` once unmounted). It lags the
   *  selected chat while an in-flight upload pins the previous draft. */
  onDraftLoaded?: (draftKey: string | null) => void;
  /**
   * Optional storage/identity isolation for embedded chat surfaces that use
   * the shared composer without participating in the global chat selection
   * store (for example Agent Builder).
   */
  draftKeyOverride?: string;
  editorKeyOverride?: string;
  /**
   * Server chat session ID to bind uploaded draft attachments to at upload
   * time (`POST /api/upload-file` `chat_session_id`). Keeps project-chat
   * drafts scoped to the owner's private session before send and after removal.
   */
  chatSessionId?: string | null;
  /** Mounted but not shown (the closed floating window): voice input is off. */
  hidden?: boolean;
  /** Saved quotes from this session's replies, sent ahead of the typed text. */
  annotations?: Pick<ChatAnnotations, "draftKey" | "composer" | "editAnnotation">;
  /**
   * Clear the editor at 0ms when submitting (before the server acks) so the
   * user can keep typing without draft concatenation, with non-clobbering
   * rollback if the send fails. Enabled by ChatConversationBody.
   */
  optimisticClear?: boolean;
  /** Prior user prompts in this session (oldest → newest) for ArrowUp/ArrowDown recall. */
  promptHistory?: readonly string[];
  /** Scroll the message list directly on composer PageUp/PageDown when the editor cannot scroll further. */
  onPageScroll?: (direction: "up" | "down") => boolean;
}

const PAGE_CONTEXT_SHORTCUT = {
  key: "Tab",
  modifiers: { primary: false, control: false, meta: false, alt: false, shift: false },
} satisfies ShortcutChord;

export function ChatInput({
  ref,
  onSend,
  restoreDraftRequest,
  restoreDeferredMessage,
  conversationStarterRequest,
  onConversationStarterApplied,
  draftInsertRequest,
  onDraftInsertApplied,
  onRestoreDraftApplied,
  uploadEnabled: uploadAllowed,
  onStop,
  isRunning,
  canStopSubmitting,
  allowSubmitWhileRunning,
  canSteerWhileRunning,
  hasOrderedFollowUps,
  disabled,
  noAgent,
  noAgentPlaceholder,
  agentArchived,
  projectArchived,
  agentAccessRevoked,
  agentRuntimeRequired,
  canEditAgent = true,
  permissionPending = false,
  agentName,
  placeholderOverride,
  slashSkills,
  leftAdornment,
  contextItems,
  pageContext,
  projects = [],
  projectId,
  onProjectChange,
  isProjectUpdating,
  projectContextUnsupported,
  focusRequest,
  onFocusRequestApplied,
  onDraftLoaded,
  draftKeyOverride,
  editorKeyOverride,
  chatSessionId,
  hidden = false,
  annotations: annotationSlot,
  optimisticClear = false,
  promptHistory,
  onPageScroll,
}: ChatInputProps) {
  const { t } = useT("chat");
  const { t: tEditor } = useT("editor");
  const { t: tIssues } = useT("issues");
  const sendShortcut = useShortcut("send");
  const altSendShortcut = useMemo(() => alternateSubmitShortcut(sendShortcut), [sendShortcut]);
  const defaultRunReply = useCommentComposerStore((s) => s.runningAgentReply);
  // A capability update must not let a later ordinary message jump ahead.
  // The alternate action still offers an explicit steer once supported.
  const queueByDefault = defaultRunReply === "after_run" || !!hasOrderedFollowUps;
  // One-shot mode for the submit in flight: set by Alt+Send or the send
  // button's context menu, consumed by the next `onSubmit`, never persisted.
  const submitModeOverrideRef = useRef<RunningAgentReply | null>(null);
  const editorRef = useRef<ContentEditorRef>(null);
  const editorAreaRef = useRef<HTMLDivElement>(null);

  const composerRef = useRef<HTMLDivElement>(null);
  const activeSessionId = useChatStore((s) => s.activeSessionId);
  const selectedAgentId = useChatStore((s) => s.selectedAgentId);
  // Two keys with deliberately different concerns:
  //
  // `draftKey` — zustand storage key. Scopes the in-progress draft per session
  // so different sessions don't bleed text into each other. An uncreated chat
  // uses ONE slot per workspace, deliberately NOT keyed by agent: the composer
  // is "the chat I have not created yet", and `selectedAgentId` only decides
  // where the first send goes (MUL-4864). This is a STORAGE key, not a React
  // identity.
  //
  // `editorKey` — React `key` on the ContentEditor, i.e. editor identity. It is
  // constant for the chat composer, because nothing about switching what you
  // are composing to should throw away the instance you are typing in:
  //   - Agent switch: same draft slot now, so a remount would only serve to
  //     drop the last <100ms of typing the draft debounce has not persisted.
  //   - Placeholder: ContentEditor's placeholder-sync effect refreshes it live,
  //     so it never needed a remount.
  //   - Draft restore (a cancelled run, a failed send): writes into
  //     `inputDraft`, and the editor's synchronized-value effect pushes it into
  //     the live instance. There is no second copy to drift or resurface.
  //   - Session switch / lazy create: sending from a brand-new chat flips
  //     `activeSessionId` from null → uuid while an upload's blob preview may
  //     still be in the document. A session-keyed editor would unmount right
  //     then, dropping the image node before file-upload.ts could swap in the
  //     CDN URL — the user would watch the image flash on and vanish. Stable
  //     identity is what makes first-upload-creates-session behave like every
  //     later upload.
  // Embedded surfaces (Agent Builder) still pass `editorKeyOverride` to isolate
  // their own composer.
  const draftKey = draftKeyOverride ?? activeSessionId ?? DRAFT_NEW_SESSION;
  const resolvedChatSessionId =
    chatSessionId !== undefined
      ? chatSessionId || undefined
      : draftKeyOverride
        ? undefined
        : activeSessionId || undefined;
  // Select a primitive — empty-string fallback keeps referential stability.
  const inputDraft = useChatStore((s) => s.inputDrafts[draftKey] ?? "");
  const storeUploads = useChatStore(
    (s) => s.inputDraftAttachments[draftKey] ?? EMPTY_UPLOADS,
  );
  const setInputDraft = useChatStore((s) => s.setInputDraft);
  const setInputDraftAttachments = useChatStore((s) => s.setInputDraftAttachments);
  const clearInputDraft = useChatStore((s) => s.clearInputDraft);
  const setInputDraftQuote = useChatStore((s) => s.setInputDraftQuote);
  const canQuote = Boolean(use(ChatQuoteContext)?.onQuote);
  const draftQuote = useChatStore((s) => (canQuote ? s.inputDraftQuotes[draftKey] : undefined));
  const [isEmpty, setIsEmpty] = useState(!inputDraft.trim());
  // `isEmpty` tracks the LIVE editor, which the persisted draft lags by a
  // debounce, so the send affordance cannot be derived from `inputDraft` alone.
  // But `isEmpty` is never re-derived when the composer switches draft slots
  // either: ChatInput does not remount on a session switch, and ContentEditor's
  // synchronized-value effect pushes the incoming draft in with `emitUpdate: false`, so
  // no onUpdate fires. Read BOTH signals — a draft `isEmpty` has not seen yet (a
  // restored or parked one, or any persisted draft the user typed in another
  // session) still enables the button. A false enable costs nothing: handleSend
  // reads the live editor and bails when it is empty.
  const annotationDraftKey = annotationSlot?.draftKey;
  const annotations = useCommentDraftStore((s) =>
    annotationDraftKey ? s.getAnnotations(annotationDraftKey) : EMPTY_REPLY_ANNOTATIONS);
  // Saved annotations always carry a note, so they are sendable on their own.
  const hasNothingToSend = isEmpty && !inputDraft.trim() && annotations.length === 0;
  const appliedRestoreIdRef = useRef<string | null>(null);
  const notifiedRestoreIdRef = useRef<string | null>(null);
  const appliedConversationStarterIdRef = useRef<number | null>(null);
  const appliedDraftInsertIdRef = useRef<number | null>(null);
  const editorKey = editorKeyOverride ?? CHAT_COMPOSER_EDITOR_KEY;

  // Leaving the page drops what was attached to it, so coming back later
  // starts without it.
  const pageContextKey = pageContext ? `${pageContext.type}:${pageContext.id}` : null;
  const [attachedPageKey, setAttachedPageKey] = useState<string | null>(null);
  const [shownPageKey, setShownPageKey] = useState(pageContextKey);
  if (shownPageKey !== pageContextKey) {
    setShownPageKey(pageContextKey);
    setAttachedPageKey(null);
  }
  const attachedPage = pageContext && attachedPageKey === pageContextKey ? pageContext : null;
  const togglePageContext = () =>
    setAttachedPageKey((current) => (current === pageContextKey ? null : pageContextKey));

  // The draft whose document the editor instance is currently HOLDING.
  //
  // Normally identical to `draftKey`. The two diverge only while an in-flight
  // upload pins the instance to the source document: ContentEditor's Guard 0
  // refuses to `setContent` over an `uploading` node, because wiping that node
  // strands the upload's finalize and the file silently disappears. Until the
  // upload settles the composer still shows — and still edits — the source
  // draft, so every byte the instance produces belongs to THIS key, not to
  // wherever the user has since navigated.
  //
  // `draftKey` answers "what is selected"; this answers "what is loaded". Every
  // write the editor drives must use the latter.
  const editorDraftKeyRef = useRef(draftKey);
  const editorChatSessionIdRef = useRef(resolvedChatSessionId);
  const uploadPlaceholdersRef = useRef(new Map<string, {
    seen: Set<string>;
    present: Set<string>;
  }>());

  // Pending placeholders do not serialize into markdown. Only an id actually
  // shown and then removed from this document establishes deletion. Defer the
  // store prune until settlement or leaving the draft so undo can restore it.
  const pruneDeletedPendingUploads = useCallback((key: string) => {
    const placeholders = uploadPlaceholdersRef.current.get(key);
    if (!placeholders) return;
    const { seen, present } = placeholders;
    const uploads = useChatStore.getState().inputDraftAttachments[key] ?? EMPTY_UPLOADS;
    for (const upload of uploads) {
      if (
        upload.status === "uploading" &&
        seen.has(upload.clientUploadId) &&
        !present.has(upload.clientUploadId)
      ) {
        useChatStore.getState().removeInputDraftUpload(key, upload.clientUploadId);
      }
    }
  }, []);

  useLayoutEffect(() => {
    const placeholders = uploadPlaceholdersRef.current;
    return () => {
      for (const key of placeholders.keys()) {
        pruneDeletedPendingUploads(key);
      }
    };
  }, [pruneDeletedPendingUploads]);

  // Write a document into a draft slot: text, plus a prune of the attachments
  // its body no longer references (deleting an image's markdown drops the
  // staged upload with it). Shared by the live `onUpdate` and the draft-switch
  // flush below, so a document can never be filed under one rule by one path
  // and a different rule by the other. Attachments are read live for `key`
  // rather than passed in — during a divergence the rendered `draftAttachments`
  // belongs to the selected draft, not the loaded one.
  const commitDraft = useCallback(
    (key: string, markdown: string) => {
      setInputDraft(key, markdown);
      const uploads =
        useChatStore.getState().inputDraftAttachments[key] ?? EMPTY_UPLOADS;
      if (uploads.length === 0) return;
      // Prune only COMPLETED uploads the body no longer references — deleting
      // an image's markdown drops the staged upload with it. Placeholders
      // (uploading / failed / interrupted) have no body reference yet. Pending
      // deletions are reconciled from the live document when leaving the draft.
      const referenced = uploads.filter(
        (u) => u.status !== "uploaded" || isAttachmentReferenced(markdown, u.attachment),
      );
      if (referenced.length !== uploads.length) {
        setInputDraftAttachments(key, referenced);
      }
    },
    [setInputDraft, setInputDraftAttachments],
  );
  // Submit gate. `uploading` disables the SubmitButton the instant an upload
  // starts; `isBlocked()` is re-read inside handleSend for the paths that skip
  // the button entirely (Mod+Enter mid-paste, drag-drop racing the keyboard).
  // Both read the editor document, which is the actual upload queue — this
  // used to be a local in-flight counter that a manual delete of the pending
  // image would leave stuck (MUL-4808).
  const uploadGate = useUploadGate(editorRef);

  // Reactive mirror of `editorDraftKeyRef` for the live-editor registry: a
  // write-back may insert into this editor only while its DOCUMENT belongs to
  // the settling draft, and a ref advance alone re-runs no effect. Updated by
  // the adopt layout effect below, alongside the ref.
  const [loadedDraftKey, setLoadedDraftKey] = useState(draftKey);

  // Store-backed accessors for one draft slot, buildable for ANY key: the
  // engine snapshots `resolveUploadTarget()` at pick time so an upload lands
  // in — and settles against — the draft the editor was HOLDING, even if the
  // user has since switched sessions.
  const makeUploadBinding = useCallback((key: string): UploadDraftBinding => ({
    registryKey: `chat:${key}`,
    getUploads: () => useChatStore.getState().inputDraftAttachments[key] ?? EMPTY_UPLOADS,
    addUpload: (u) => useChatStore.getState().addInputDraftUpload(key, u),
    settleUpload: (id, att) => useChatStore.getState().settleInputDraftUpload(key, id, att),
    failUpload: (id, err) => useChatStore.getState().failInputDraftUpload(key, id, err),
    removeUpload: (id) => useChatStore.getState().removeInputDraftUpload(key, id),
    getBody: () => useChatStore.getState().inputDrafts[key] ?? "",
    appendToBody: (md) => useChatStore.getState().appendToInputDraft(key, md),
  }), []);
  const uploadBinding = useMemo(
    () => makeUploadBinding(draftKey),
    [makeUploadBinding, draftKey],
  );
  // Coordinator-owned uploads (MUL-5181 L2): survive window close, abort on
  // logout, are dropped after a reload. `gate` widens the editor gate
  // with the draft's placeholders so a REOPENED composer over a still-running
  // upload cannot send past it.
  const {
    uploads: draftUploads,
    attachments: draftAttachments,
    handleUpload,
    gate,
    storageRefusal,
    dismissStorageRefusal,
  } = useCoordinatedUploads(
    uploadBinding,
    storeUploads,
    { chatSessionId: resolvedChatSessionId },
    uploadGate,
    editorRef,
    {
      resolveUploadTarget: () => makeUploadBinding(editorDraftKeyRef.current),
      resolveUploadContext: () => ({ chatSessionId: editorChatSessionIdRef.current }),
      liveRegistryKey: `chat:${loadedDraftKey}`,
      isUploadPlaceholderDeleted: (id) => {
        const placeholders = uploadPlaceholdersRef.current.get(editorDraftKeyRef.current);
        return placeholders?.seen.has(id) === true && !placeholders.present.has(id);
      },
    },
  );

  // Move the editor from the draft it holds to the draft that is selected.
  //
  // Two hazards make this more than "let the value sync handle it":
  //
  // 1. Unflushed keystrokes. `onUpdate` is debounced, and by the time a
  //    debounce armed under draft A fires, `onUpdate` resolves to the latest
  //    render's closure — it would file A's document under B. Flushing takes
  //    those bytes back and commits them to the key they were typed in.
  // 2. An in-flight upload. Guard 0 pins the document (see editorDraftKeyRef),
  //    so the switch cannot happen yet at all: we leave BOTH the document and
  //    its writes on the source key and retry when the gate clears
  //    (`uploadGate.uploading` is a dep). Blocking navigation instead would be
  //    a worse trade — the user waits on a network round-trip to change tabs.
  //
  // Case 2 also has to force the adopt afterwards: ContentEditor's sync effect
  // CONSUMED the value change while Guard 0 was up (lastSyncedValueRef
  // advances before the guard), so it will never re-run for that value and the
  // target draft would never load on its own.
  //
  // useLayoutEffect, not useEffect, for two ordering reasons: passive effects
  // run child-first, so a passive flush here would land AFTER ContentEditor's
  // sync effect had already skipped on a dirty editor; and a layout effect is
  // part of the commit, so no pending debounce timer can fire ahead of it.
  const deferredAdoptRef = useRef(false);
  // Whether a focus request has landed in the loaded draft (see below).
  const draftFocusedRef = useRef(false);
  useLayoutEffect(() => {
    const loadedKey = editorDraftKeyRef.current;
    if (loadedKey === draftKey) {
      // Keep the upload session id in sync when the draft key stays stable
      // while its backing session initializes (e.g. picking a Project Lead).
      editorChatSessionIdRef.current = resolvedChatSessionId;
      return;
    }
    if (editorRef.current?.hasActiveUploads() === true) {
      // Pinned. Stay bound to the source draft until the upload settles.
      deferredAdoptRef.current = true;
      logger.debug("input.draft switch deferred by in-flight upload", {
        from: loadedKey,
        to: draftKey,
      });
      return;
    }
    const pending = editorRef.current?.flushPendingUpdate() ?? null;
    if (pending !== null) {
      logger.debug("input.draft flush on key change", { from: loadedKey, to: draftKey });
      commitDraft(loadedKey, pending);
    }
    pruneDeletedPendingUploads(loadedKey);
    uploadPlaceholdersRef.current.delete(loadedKey);
    editorDraftKeyRef.current = draftKey;
    editorChatSessionIdRef.current = resolvedChatSessionId;
    draftFocusedRef.current = false;
    setLoadedDraftKey(draftKey);
    const incoming = useChatStore.getState().inputDrafts[draftKey] ?? "";
    if (!deferredAdoptRef.current) {
      if (loadedKey !== DRAFT_NEW_SESSION) {
        setIsEmpty(!incoming.trim());
      }
      return;
    }
    deferredAdoptRef.current = false;
    logger.debug("input.draft adopting after upload settled", { key: draftKey });
    editorRef.current?.adoptContent(incoming);
    setIsEmpty(!incoming.trim());
  }, [draftKey, resolvedChatSessionId, uploadGate.uploading, commitDraft, pruneDeletedPendingUploads]);

  // Grab keyboard focus when the owner bumps `focusRequest` (a new chat was
  // started, or a switch to a chat landed) so the user can type immediately.
  // The editor's `focus()` latches through to `onCreate` when it isn't mounted
  // yet, so this works even on the first render of a freshly-mounted compose
  // box. `0` is inert on purpose. Handled requests are reported back so the
  // owner can stop passing them to a later composer.
  //
  // Loading a draft keeps the previous draft's caret offset, so the first focus
  // after each load goes to the end. Later ones (the window reopening on the
  // same chat) leave the caret where the person left it.
  useEffect(() => {
    if (!focusRequest) return;
    editorRef.current?.focus(draftFocusedRef.current ? undefined : "end");
    draftFocusedRef.current = true;
    onFocusRequestApplied?.(focusRequest);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- once per request
  }, [focusRequest]);

  useEffect(() => {
    if (!onDraftLoaded) return;
    onDraftLoaded(loadedDraftKey);
    return () => onDraftLoaded(null);
  }, [loadedDraftKey, onDraftLoaded]);

  // Flush into the subscribed draft before waiting. Reading the live editor
  // alone can miss the next change if a character is typed and erased inside
  // one debounce interval (the persisted value would remain empty).
  const hasDraft = useCallback(() => {
    if (editorDraftKeyRef.current !== draftKey) return true;
    const pending = editorRef.current?.flushPendingUpdate?.();
    if (pending != null) {
      commitDraft(draftKey, pending);
      setIsEmpty(!pending.trim());
    }
    const drafts = useChatStore.getState();
    const hasAnnotations = Boolean(
      annotationDraftKey &&
        useCommentDraftStore.getState().getAnnotations(annotationDraftKey).length > 0,
    );
    return !!(
      drafts.inputDrafts[draftKey]?.trim() ||
      drafts.inputDraftAttachments[draftKey]?.length ||
      (canQuote && drafts.inputDraftQuotes[draftKey]) ||
      hasAnnotations ||
      editorRef.current?.hasActiveUploads?.()
    );
  }, [annotationDraftKey, canQuote, commitDraft, draftKey]);
  const stopGuardUntilRef = useRef(0);
  const [historyIndex, setHistoryIndex] = useState<number | null>(null);
  const historySavedDraftRef = useRef("");
  useEffect(() => {
    setHistoryIndex(null);
    historySavedDraftRef.current = "";
  }, [draftKey]);

  const handleStopWithGuard = useCallback(() => {
    stopGuardUntilRef.current = Date.now() + STOP_CLICK_GUARD_MS;
    onStop?.();
  }, [onStop]);

  useImperativeHandle(ref, () => ({
    // A focus change can commit DOM text before the editor processes its
    // mutation. Only the preflight may veto on this non-reactive signal.
    hasDraft: () => hasDraft() ||
      !!editorAreaRef.current?.querySelector('[contenteditable="true"]')?.textContent?.trim(),
    focus: () => {
      editorRef.current?.focus("end");
    },
    quote: (message) => {
      setInputDraftQuote(draftKey, message);
      editorRef.current?.focus("end");
    },
    focusAndInsertText: (text: string) => {
      editorRef.current?.focus("end");
      if (!text) return;
      const inserted = editorRef.current?.insertText(text);
      if (inserted) {
        setIsEmpty(false);
        return;
      }
      // Fallback if the editor had not finished mounting yet.
      const current = useChatStore.getState().inputDrafts[editorDraftKeyRef.current] ?? "";
      const next = `${current}${text}`;
      commitDraft(editorDraftKeyRef.current, next);
      editorRef.current?.adoptContent(next);
      setIsEmpty(!next.trim());
    },
    uploadFiles: (files: File[]) => {
      for (const file of files) {
        editorRef.current?.uploadFile(file);
      }
    },
    containsNode: (node: Node) => Boolean(composerRef.current?.contains(node)),
  }), [commitDraft, draftKey, hasDraft, setInputDraftQuote]);

  useEffect(() => {
    if (!restoreDraftRequest) {
      appliedRestoreIdRef.current = null;
      notifiedRestoreIdRef.current = null;
      return;
    }
    if (appliedRestoreIdRef.current === restoreDraftRequest.id) return;
    // Session-scoped restore: if this draft belongs to a specific session,
    // wait until the user is actually viewing it. A fire-and-forget send that
    // failed after the user navigated away must not dump its content into the
    // session they're now looking at — the request stays pending until they
    // return to the source session (draftKey then matches).
    if (restoreDraftRequest.sessionId && restoreDraftRequest.sessionId !== draftKey) {
      return;
    }
    // A draft with text, staged attachments, saved selection annotations, or
    // unflushed live typing is user work in progress — never overwrite or mix
    // it with a restore (the attachment write below replaces the whole staged
    // list). This is a WAIT, not a decision: the request stays pending and
    // this effect re-runs on every draft change, so the restore lands as soon
    // as the user sends or clears what they were composing. Marking it done
    // here would strand it for the rest of this composer's life.
    if (
      inputDraft.trim() ||
      draftUploads.length > 0 ||
      annotations.length > 0 ||
      draftQuote ||
      loadedDraftKey !== draftKey ||
      uploadGate.uploading ||
      hasDraft()
    ) {
      if (restoreDeferredMessage && notifiedRestoreIdRef.current !== restoreDraftRequest.id) {
        notifiedRestoreIdRef.current = restoreDraftRequest.id;
        toast.info(restoreDeferredMessage);
      }
      logger.debug("input.restore waiting: draft has content", {
        draftKey,
        restoreId: restoreDraftRequest.id,
      });
      return;
    }
    appliedRestoreIdRef.current = restoreDraftRequest.id;
    setInputDraft(draftKey, restoreDraftRequest.content);
    // Restores carry completed server rows — stage them as uploaded entries.
    setInputDraftAttachments(
      draftKey,
      (restoreDraftRequest.attachments ?? []).map(attachmentToDraftUpload),
    );
    if (restoreDraftRequest.quotedMessage) {
      setInputDraftQuote(draftKey, restoreDraftRequest.quotedMessage);
    }
    setIsEmpty(!restoreDraftRequest.content.trim());
    onRestoreDraftApplied?.();
  }, [
    draftKey,
    inputDraft,
    draftUploads,
    annotations.length,
    draftQuote,
    loadedDraftKey,
    uploadGate.uploading,
    hasDraft,
    restoreDeferredMessage,
    onRestoreDraftApplied,
    restoreDraftRequest,
    setInputDraft,
    setInputDraftAttachments,
    setInputDraftQuote,
  ]);

  // Drop zone wraps the rounded card so a drop anywhere on the input
  // surface routes the file through the editor's upload extension (same
  // handler as the in-editor paste path).
  const { isDragOver, dropZoneProps } = useFileDropZone({
    onDrop: (files) => files.forEach((f) => editorRef.current?.uploadFile(f)),
  });

  // The unified await-then-render send contract (MUL-5181). `useComposerSubmit`
  // owns the six-step pessimistic submit — empty-guard, synchronous single-flight
  // (a ref, so a double Mod+Enter in one tick cannot slip past a render-behind
  // state boolean and double-send), the submit-time upload re-check, and the
  // `submitting` lock/spinner. The chat-specific work — the loaded-draft guard,
  // attachment-id resolution, and the owner-driven `commitInput` handoff — stays
  // here in `onSubmit`, which receives the already-normalized content.
  // Set by `commitInput` when it actually scrubbed the visible document; read
  // back by `afterAccepted` a moment later to decide whether the caret may
  // return. Reset at the top of every submit so a rejected send cannot leave a
  // stale `true` behind for the next one.
  const editorScrubbedRef = useRef(false);

  const { submitting, submit } = useComposerSubmit({
    editorRef,
    uploadGate: gate,
    containerRef: composerRef,
    // Chat keeps the caret in the box after a send (the next turn is typed in
    // the same place), except when the commit left the editor alone — see
    // `editorScrubbedRef`.
    afterAccepted: () => (editorScrubbedRef.current ? "refocus" : "none"),
    normalize: (raw) => {
      const current = annotationDraftKey
        ? useCommentDraftStore.getState().getAnnotations(annotationDraftKey)
        : EMPTY_REPLY_ANNOTATIONS;
      return hasReplyIntent(raw, current) ? composeAnnotatedReply(raw, current) : "";
    },
    onSubmit: async (content: string): Promise<boolean> => {
      const forcedMode = submitModeOverrideRef.current;
      submitModeOverrideRef.current = null;
      editorScrubbedRef.current = false;
      // Same tick as `normalize`, so this is exactly what `content` quotes.
      const annotationKeyAtSend = annotationDraftKey;
      const sentAnnotationsSnapshot = annotationKeyAtSend
        ? [...useCommentDraftStore.getState().getAnnotations(annotationKeyAtSend)]
        : [];
      const sentAnnotationIds = sentAnnotationsSnapshot.map((a) => a.id);
      if (Date.now() < stopGuardUntilRef.current) {
        return false;
      }
      // These states disable the SubmitButton, but Mod+Enter bypasses it — so a
      // read-only or busy composer must still refuse the keyboard path.
      if (disabled || noAgent || (isRunning && !allowSubmitWhileRunning)) {
        logger.debug("input.send skipped", {
          disabled,
          noAgent,
          runningWithoutQueueSupport: !!isRunning && !allowSubmitWhileRunning,
        });
        return false;
      }
      // The editor is still holding a DIFFERENT draft's document than the one
      // selected — an upload pinned it and the adopt below has not run yet. The
      // upload gate (re-checked inside useComposerSubmit) covers most of that
      // window, but not the sliver between the upload's final dispatch (node
      // gone) and the re-render that adopts: React flushes that state update on a
      // scheduler task, so a submit can land first. Sending here would post the
      // source draft's text into the selected session and then clear the wrong
      // draft.
      if (editorDraftKeyRef.current !== draftKey) {
        logger.debug("input.send skipped: composer still holds another draft", {
          loaded: editorDraftKeyRef.current,
          selected: draftKey,
        });
        return false;
      }
      // Only send attachment IDs for uploads still present in the content.
      // Edits / deletions that remove the markdown URL also drop the binding.
      const activeIds: string[] = [];
      for (const attachment of draftAttachments) {
        if (isAttachmentReferenced(content, attachment)) activeIds.push(attachment.id);
      }
      const uniqueActiveIds = Array.from(new Set(activeIds));
      // Capture draft key BEFORE onSend — creating a new session mutates
      // activeSessionId synchronously, so reading it after onSend would point
      // at the new session and leave the old draft orphaned.
      const keyAtSend = draftKey;
      const workspaceIdAtSend = getCurrentWsId();
      // Stale-submit guard (MUL-5181 P0): snapshot the sent draft's persisted
      // value, flushing the editor's pending debounce first so pre-submit
      // typing is inside the snapshot. A late success may only clear what it
      // actually sent — text typed DURING the send (or by a reopened composer
      // after this one unmounted) survives in both the editor and the store.
      const pendingFlush = editorRef.current?.flushPendingUpdate?.();
      if (pendingFlush != null) commitDraft(editorDraftKeyRef.current, pendingFlush);
      const draftValueAtSend = useChatStore.getState().inputDrafts[keyAtSend];
      const draftUploadsSnapshot = [
        ...(useChatStore.getState().inputDraftAttachments[keyAtSend] ?? EMPTY_UPLOADS),
      ];
      const quoteAtSend = canQuote
        ? useChatStore.getState().inputDraftQuotes[keyAtSend]
        : undefined;
      // Context is for the message it went with; the next one starts without.
      const pageKeyAtSend = attachedPage ? attachedPageKey : null;
      let committed = false;
      let optimisticallyCleared = false;
      let localRollbackSuppressed = false;
      const commitInput = (options?: {
        extraDraftKeys?: string[];
        clearEditor?: boolean;
        suppressLocalRollback?: boolean;
      }) => {
        if (options?.suppressLocalRollback) {
          localRollbackSuppressed = true;
        }
        if (committed) {
          // Even when already cleared optimistically at 0ms, still clear any
          // extraDraftKeys the server session resolution produced.
          if (getCurrentWsId() === workspaceIdAtSend) {
            for (const key of options?.extraDraftKeys ?? []) {
              if (key !== keyAtSend) clearInputDraft(key);
            }
          }
          return;
        }
        committed = true;
        // The success fallback below also calls commitInput. Draft keys can
        // match across workspaces even when the drafts have different owners.
        if (getCurrentWsId() !== workspaceIdAtSend) return;
        // `clearEditor === false` means the owner sent fire-and-forget while the
        // user had already navigated to another session. The editor instance is
        // shared across sessions, so it now shows (and the user may be typing
        // into) a DIFFERENT draft — clearing it or blurring would wipe that
        // visible input. Only scrub the editor when the user is still on the
        // session they sent from.
        // Flush typing still inside the debounce window before judging: it
        // belongs to the LOADED document and must count as a mid-flight edit.
        const lateMd = editorRef.current?.flushPendingUpdate?.();
        if (lateMd != null) commitDraft(editorDraftKeyRef.current, lateMd);
        const liveDraft = useChatStore.getState().inputDrafts[keyAtSend];
        const untouched = liveDraft === undefined || liveDraft === draftValueAtSend;
        if (options?.clearEditor !== false && untouched) {
          editorRef.current?.clearContent();
          // Scrubbed the document the user was looking at, so the caret belongs
          // back here: chat is a conversation and the next turn is typed in the
          // same box. `useComposerSubmit` reads this flag to decide, because the
          // other branches must NOT grab focus — a fire-and-forget send from
          // another session (`clearEditor: false`) leaves this shared editor
          // showing a DIFFERENT draft the user may be typing into.
          editorScrubbedRef.current = true;
          setIsEmpty(true);
          setHistoryIndex(null);
          historySavedDraftRef.current = "";
        }
        // The sent draft's data is cleared only when untouched — the message
        // is on its way, but a draft replaced since the snapshot is NEWER work
        // and must not resurface as collateral.
        if (untouched) clearInputDraft(keyAtSend);
        for (const key of options?.extraDraftKeys ?? []) {
          if (key !== keyAtSend) clearInputDraft(key);
        }
        // The quotes are in the sent message (and in any restore of it); only
        // annotations saved during the request stay for the next turn.
        if (annotationKeyAtSend) {
          const store = useCommentDraftStore.getState();
          for (const id of sentAnnotationIds) store.removeAnnotation(annotationKeyAtSend, id);
        }
        // The page is in the sent message too, and in any restore of it — a
        // cancel-before-task restore that kept the chip would send it twice.
        if (pageKeyAtSend) {
          setAttachedPageKey((current) => (current === pageKeyAtSend ? null : current));
        }
      };
      logger.info("input.send", {
        contentLength: content.length,
        draftKey: keyAtSend,
        attachmentCount: uniqueActiveIds.length,
      });
      // The page goes ahead of the message as a mention, which is how chat
      // already hands the agent an issue, project, or doc to read.
      const sent = attachedPage
        ? `[${escapeMarkdownLabel(attachedPage.privateDoc ? tEditor(($) => $.mention.private_doc) : attachedPage.label)}](mention://${attachedPage.type}/${attachedPage.id})\n\n${content}`
        : content;
      const sendArgs = [
        sent,
        uniqueActiveIds.length > 0 ? uniqueActiveIds : undefined,
        commitInput,
        draftAttachments.filter((attachment) => uniqueActiveIds.includes(attachment.id)),
      ] as const;
      // The server may already be running a turn while this composer still
      // looks idle. Queue opts out of steering even then. An idle session
      // still starts its first turn immediately.
      const skill = hasActiveSkillRef(content);
      const queue = (isRunning && (canSteerWhileRunning !== true || skill)) ||
        (forcedMode ? forcedMode === "after_run" : queueByDefault);

      // 0ms optimistic clear on real chat surfaces: clear composer before HTTP
      // RTT so typing a follow-up immediately never concatenates with the sent
      // message. If the send fails or is stopped before reaching the server,
      // roll back the complete snapshot (text + uploads + annotations + page
      // context) non-destructively without overwriting any newer draft.
      const handleRejectedSend = () => {
        if (
          !optimisticallyCleared ||
          localRollbackSuppressed ||
          getCurrentWsId() !== workspaceIdAtSend
        ) {
          return;
        }
        const sameDraftSlot = editorDraftKeyRef.current === keyAtSend;
        const pendingLive = editorRef.current?.flushPendingUpdate?.();
        if (pendingLive != null) commitDraft(editorDraftKeyRef.current, pendingLive);
        const liveStore = useChatStore.getState();
        const hasLiveText = Boolean(
          liveStore.inputDrafts[keyAtSend]?.trim() ||
            editorAreaRef.current?.querySelector('[contenteditable="true"]')?.textContent?.trim(),
        );
        const hasLiveUploads = Boolean(
          liveStore.inputDraftAttachments[keyAtSend]?.length ||
            editorRef.current?.hasActiveUploads?.(),
        );
        const hasLiveAnnotations = Boolean(
          annotationKeyAtSend &&
            useCommentDraftStore.getState().getAnnotations(annotationKeyAtSend).length > 0,
        );
        const composerStillEmpty =
          sameDraftSlot && !hasLiveText && !hasLiveUploads && !hasLiveAnnotations &&
          !(canQuote && liveStore.inputDraftQuotes[keyAtSend]);
        if (composerStillEmpty) {
          // When annotations were attached, `content` has already been composed
          // with markdown blockquotes — restore the raw editor draft plus the
          // structured ReplyAnnotations separately so retrying does not drop or
          // duplicate quotes.
          const restoredText =
            sentAnnotationsSnapshot.length > 0
              ? (draftValueAtSend ?? "")
              : (draftValueAtSend ?? content);
          if (restoredText) {
            setInputDraft(keyAtSend, restoredText);
            editorRef.current?.adoptContent(restoredText);
          }
          setIsEmpty(!restoredText.trim());
          if (draftUploadsSnapshot.length > 0) {
            setInputDraftAttachments(keyAtSend, draftUploadsSnapshot);
          }
          if (quoteAtSend) setInputDraftQuote(keyAtSend, quoteAtSend);
          if (annotationKeyAtSend && sentAnnotationsSnapshot.length > 0) {
            const commentDraftStore = useCommentDraftStore.getState();
            for (const annotation of sentAnnotationsSnapshot) {
              commentDraftStore.addAnnotation(annotationKeyAtSend, annotation);
            }
          }
          if (pageKeyAtSend) {
            setAttachedPageKey((current) => current ?? pageKeyAtSend);
          }
          editorRef.current?.focus("end");
        } else {
          toast.error(t(($) => $.input.send_failed_copy_hint), {
            action: {
              label: t(($) => $.message_list.copy_action),
              onClick: () => {
                void copyText(sent);
              },
            },
          });
        }
      };

      if (optimisticClear) {
        commitInput({ clearEditor: true });
        optimisticallyCleared = true;
        requestAnimationFrame(() => {
          editorRef.current?.focus();
        });
      }

      const sendPromise = Promise.resolve(
        onSend(...sendArgs, {
          queue: !!queue,
          preserveOrder: !forcedMode && defaultRunReply === "steer" && !skill,
          quotedMessage: quoteAtSend,
          keepReadingPosition: Boolean(quoteAtSend) || sentAnnotationIds.length > 0 || undefined,
        }),
      );

      // For rapid-fire follow-up Steer/Queue bursts while a run is already
      // active, release useComposerSubmit immediately after 0ms optimistic
      // clear so the user can type and fire the next follow-up without being
      // locked behind the previous HTTP RTT. Ordering on the wire is enforced
      // by useChatConversationCore's per-session FIFO send chain.
      if (optimisticClear && isRunning && allowSubmitWhileRunning) {
        void sendPromise.then(
          (accepted) => {
            if (accepted === false) handleRejectedSend();
            else if (!committed) commitInput();
          },
          () => {
            handleRejectedSend();
          },
        );
        return true;
      }

      const accepted = await sendPromise;
      // Owner rejected the send (or threw, which useComposerSubmit also treats
      // as a rejection): the draft was never committed, so it stays put for
      // retry. If we already cleared optimistically and this was NOT an
      // explicit user Stop (which restores via the authoritative cancel/durable
      // restore pipeline), roll back without ever overwriting newer text.
      if (accepted === false) {
        handleRejectedSend();
        return false;
      }
      if (!committed) commitInput();
      return true;
    },
  });

  // Consume each click once, including clicks while sending or uploading:
  // replaying later could send after the user switches session or agent.
  // Keep existing text and attachments intact. Flush first so the draft check
  // sees typing still in the debounce window. A rejected send keeps the
  // starter prompt in the draft for manual retry.
  useLayoutEffect(() => {
    if (!conversationStarterRequest) return;
    if (appliedConversationStarterIdRef.current === conversationStarterRequest.id) return;
    appliedConversationStarterIdRef.current = conversationStarterRequest.id;
    onConversationStarterApplied?.();
    if (
      submitting || disabled || noAgent ||
      (isRunning && !allowSubmitWhileRunning) ||
      editorDraftKeyRef.current !== draftKey
    ) return;
    if (gate.isBlocked()) {
      toast.info(t(($) => $.conversation_starters.uploading));
      return;
    }

    const pending = editorRef.current?.flushPendingUpdate();
    if (pending != null) commitDraft(draftKey, pending);
    const draft = useChatStore.getState();
    if (
      editorRef.current?.getMarkdown().trim() ||
      (draft.inputDrafts[draftKey] ?? "").trim() ||
      (draft.inputDraftAttachments[draftKey]?.length ?? 0) > 0
    ) {
      toast.info(t(($) => $.conversation_starters.draft_in_progress));
      return;
    }
    commitDraft(draftKey, conversationStarterRequest.content);
    editorRef.current?.adoptContent(conversationStarterRequest.content);
    setIsEmpty(!conversationStarterRequest.content.trim());
    void submit();
  }, [
    allowSubmitWhileRunning,
    commitDraft,
    conversationStarterRequest,
    disabled,
    draftKey,
    gate,
    isRunning,
    noAgent,
    onConversationStarterApplied,
    submit,
    submitting,
    t,
  ]);

  // Same once-per-click consumption as a starter, but nothing is sent. Text
  // already in the draft stays, including an upload still in flight: its
  // placeholder never reaches the markdown, so replacing the document would
  // drop it. Appending through the editor keeps it and commits via onUpdate.
  useLayoutEffect(() => {
    if (!draftInsertRequest) return;
    if (appliedDraftInsertIdRef.current === draftInsertRequest.id) return;
    appliedDraftInsertIdRef.current = draftInsertRequest.id;
    onDraftInsertApplied?.();
    if (disabled || noAgent || editorDraftKeyRef.current !== draftKey) return;

    const editor = editorRef.current;
    if (!editor) return;
    const pending = editor.flushPendingUpdate();
    if (pending != null) commitDraft(draftKey, pending);
    const draft = useChatStore.getState();
    const hasDraft =
      !!editor.getMarkdown().trim() ||
      !!(draft.inputDrafts[draftKey] ?? "").trim() ||
      (draft.inputDraftAttachments[draftKey]?.length ?? 0) > 0 ||
      editor.hasActiveUploads();
    const { content } = draftInsertRequest;
    if (!content.trim()) return;
    if (hasDraft) {
      if (!editor.insertMarkdownAtEnd(content)) return;
    } else {
      commitDraft(draftKey, content);
      editor.adoptContent(content);
    }
    setIsEmpty(false);
    editor.focus("end");
  }, [commitDraft, disabled, draftInsertRequest, draftKey, noAgent, onDraftInsertApplied]);

  const defaultPlaceholder = placeholderOverride
    ? placeholderOverride
    : agentName
      ? t(($) => $.input.placeholder_named, { name: agentName })
      : t(($) => $.input.placeholder_default);

  const placeholder = agentAccessRevoked
    ? t(($) => $.input.placeholder_access_revoked)
    : noAgent
    ? (noAgentPlaceholder ?? t(($) => $.input.placeholder_no_agent))
    : disabled
      ? agentArchived
        ? t(($) => $.input.placeholder_archived_agent)
        : projectArchived
          ? t(($) => $.input.placeholder_archived_project)
        : agentRuntimeRequired
          ? canEditAgent === true
            ? t(($) => $.input.placeholder_runtime_required)
            : canEditAgent === false
              ? t(($) => $.input.placeholder_runtime_required_no_permission)
              : defaultPlaceholder
        : permissionPending
          ? defaultPlaceholder
        : t(($) => $.input.placeholder_archived)
        : defaultPlaceholder;

  const hasBlockedReason =
    Boolean(agentAccessRevoked) ||
    Boolean(noAgent) ||
    (Boolean(disabled) &&
      (Boolean(agentArchived) ||
        Boolean(projectArchived) ||
        (agentRuntimeRequired
          ? canEditAgent !== null
          : !permissionPending)));

  const uploadEnabled = !!uploadAllowed && !disabled && !noAgent;
  // Lock only while the send request itself is creating/resolving the target
  // session. Once accepted, its project can still be detached while agent work
  // continues: changing session metadata does not cancel or move that task.
  const projectSelectionEnabled =
    !!onProjectChange &&
    !disabled &&
    !noAgent &&
    !submitting &&
    !isProjectUpdating;
  const selectedProject = projects.find((project) => project.id === projectId);
  const canSubmitNow = !disabled && !noAgent && (!isRunning || !!allowSubmitWhileRunning);
  const hasSkillRef = hasActiveSkillRef(inputDraft);
  const sendsWhileRunning =
    !!isRunning &&
    !!allowSubmitWhileRunning &&
    !disabled &&
    !noAgent;
  // Attachments ride the running turn (the server inlines their references);
  // only an active member skill capsule (outside quotes/code) needs its own turn.
  // Steering stays locked to Queue until the server explicitly confirms
  // `canSteerWhileRunning === true` for this turn.
  const canChooseRunMode = sendsWhileRunning && canSteerWhileRunning === true && !hasSkillRef;
  const primaryQueues = sendsWhileRunning && (!canChooseRunMode || queueByDefault);
  // Only the button previews the alternate action. The editor already routes
  // each shortcut to its own handler, independently of the preview.
  const alternateHeld = useAlternateSendHeld(canChooseRunMode && !hidden ? altSendShortcut : null);
  const buttonQueues = alternateHeld ? !primaryQueues : primaryQueues;
  const modeLabel = buttonQueues ? t(($) => $.input.queue) : t(($) => $.input.steer);
  const steerLabel = tIssues(($) => $.comment.recipient_steer);
  const afterRunLabel = tIssues(($) => $.comment.recipient_after_run);
  const alternateLabel = canChooseRunMode ? (primaryQueues ? steerLabel : afterRunLabel) : null;
  const forcedQueueReason = sendsWhileRunning && !canChooseRunMode
    ? hasSkillRef
      ? t(($) => $.input.run_mode_queue_reason_skill)
      : t(($) => $.input.run_mode_queue_reason_unsupported)
    : null;
  const submitAlternate = useCallback(() => {
    if (!canChooseRunMode) return;
    const mode: RunningAgentReply = primaryQueues ? "steer" : "after_run";
    submitModeOverrideRef.current = mode;
    void submit();
    // onSubmit consumes submitModeOverrideRef synchronously before any await;
    // clear it right here in case submit() returned early (empty/blocked) so
    // an unused override can never leak into a later normal submit.
    if (submitModeOverrideRef.current === mode) {
      submitModeOverrideRef.current = null;
    }
  }, [canChooseRunMode, primaryQueues, submit]);
  // The send button's context menu (right-click, Ctrl+click, touch long-press,
  // or the Menu key / Shift+F10 on the focused button) sends this one message
  // in the other mode.
  const sendButtonRef = useRef<HTMLDivElement>(null);
  const [sendMenuOpen, setSendMenuOpen] = useState(false);
  const canOfferAlternate = canChooseRunMode && !hasNothingToSend && !submitting && !gate.uploading;
  if (sendMenuOpen && !canOfferAlternate) setSendMenuOpen(false);
  const voice = useComposerVoice({
    insert: (text) => editorRef.current?.insertText(text) ?? false,
    submit: canSubmitNow ? () => void submit() : undefined,
    // The editor is shared across sessions and agents; a switch must not
    // carry a transcript (or its send) over to the new conversation.
    scope: draftKeyOverride ?? `${draftKey}:${selectedAgentId ?? ""}`,
    hidden,
    disabled: !!disabled || !!noAgent,
  });

  return (
    <>
    {annotationSlot?.composer?.render(canSubmitNow ? {
      submit, submitting, uploading: gate.uploading, restart: false,
      recipients: null, draftContent: inputDraft, annotations,
    } : undefined)}
    <div
      ref={composerRef}
      className={cn(
        // The composer grows with the draft up to half the surface it sits on
        // — a fixed 160px cap made long drafts unreadable in a five-line
        // porthole (MUL-5196). `max-h-[50%]` resolves against the chat
        // surface (floating window, chat tab, agent builder), all of which
        // give this wrapper a definite height, so the cap scales when the
        // user resizes or expands the window. The wrapper must be a flex
        // column for the card below to shrink into that cap instead of
        // spilling out of it.
        "flex max-h-[50%] min-h-0 flex-col pt-0 pb-3",
        CHAT_GUTTER,
        "relative z-10",
        // Outer wrapper carries the disabled cursor. Inner card sets
        // pointer-events-none, which suppresses hover (and therefore
        // any cursor of its own) — splitting the two layers lets hover
        // bubble back here so the browser actually reads cursor.
        noAgent && "cursor-not-allowed",
      )}
    >
      <div
        data-slot="chat-input-surface"
        data-mc="chat-input"
        {...(uploadEnabled ? dropZoneProps : {})}
        className={cn(
          // max-h-96 is the absolute ceiling on top of the wrapper's 50%: on a
          // tall surface half the height is more composer than anyone reads at
          // once, and it keeps the cap finite if a future host ever mounts the
          // composer without a definite height (percentage max-height would
          // then resolve to none).
          CHAT_COLUMN,
          "relative flex min-h-16 max-h-96 flex-col rounded-2xl border border-surface-border bg-surface shadow-surface transition-[border-color,box-shadow] duration-150 motion-reduce:transition-none focus-within:border-foreground/25",
          // Visual + interaction lock when there's no agent. We don't
          // toggle ContentEditor's editable mode (Tiptap can't switch
          // cleanly post-mount, and the prop has been removed); instead
          // we drop pointer events at the wrapper level so clicks miss
          // the editor entirely, and dim the surface so it reads as
          // "disabled" rather than "broken".
          noAgent && "pointer-events-none opacity-60",
          // Distinct muted surface when sending is disabled (archived chat/agent,
          // revoked access, unbound runtime) without blocking text selection so
          // users can still copy an unsent draft out of the composer.
          disabled && !noAgent && "bg-muted/40",
        )}
        aria-disabled={noAgent || undefined}
        ref={voice.rootRef}
        onFocusCapture={voice.onFocusCapture}
        onKeyDown={(event) => {
          if (event.defaultPrevented || event.nativeEvent.isComposing) return;
          const inEditor =
            event.target instanceof Node && Boolean(editorAreaRef.current?.contains(event.target));

          // PageUp / PageDown inside composer scrolls the conversation feed
          // directly when the editor itself has no vertical room left.
          if (
            inEditor &&
            (event.key === "PageUp" || event.key === "PageDown") &&
            !event.shiftKey && !event.altKey && !event.metaKey && !event.ctrlKey &&
            onPageScroll
          ) {
            const area = editorAreaRef.current;
            const direction = event.key === "PageUp" ? "up" : "down";
            const canEditorScroll =
              area &&
              area.scrollHeight > area.clientHeight + 2 &&
              (direction === "up"
                ? area.scrollTop > 1
                : area.scrollTop + area.clientHeight < area.scrollHeight - 1);
            if (!canEditorScroll && onPageScroll(direction)) {
              event.preventDefault();
              return;
            }
          }

          // ArrowUp / ArrowDown prompt history recall when composer is empty
          // or actively cycling history (without interfering with multi-line
          // editing or @ / $ pickers, which preventDefault before bubbling).
          if (
            inEditor &&
            (event.key === "ArrowUp" || event.key === "ArrowDown") &&
            !event.shiftKey && !event.altKey && !event.metaKey && !event.ctrlKey &&
            promptHistory &&
            promptHistory.length > 0 &&
            editorDraftKeyRef.current === draftKey
          ) {
            const currentMd = editorRef.current?.getMarkdown() ?? inputDraft;
            if (event.key === "ArrowUp") {
              if (historyIndex === null) {
                if (currentMd.trim().length === 0) {
                  event.preventDefault();
                  historySavedDraftRef.current = currentMd;
                  const nextIdx = promptHistory.length - 1;
                  const text = promptHistory[nextIdx]!;
                  setHistoryIndex(nextIdx);
                  commitDraft(draftKey, text);
                  editorRef.current?.adoptContent(text);
                  setIsEmpty(!text.trim());
                  editorRef.current?.focus("end");
                  return;
                }
              } else if (historyIndex > 0) {
                event.preventDefault();
                const nextIdx = historyIndex - 1;
                const text = promptHistory[nextIdx]!;
                setHistoryIndex(nextIdx);
                commitDraft(draftKey, text);
                editorRef.current?.adoptContent(text);
                setIsEmpty(!text.trim());
                editorRef.current?.focus("end");
                return;
              }
            } else if (event.key === "ArrowDown" && historyIndex !== null) {
              event.preventDefault();
              if (historyIndex < promptHistory.length - 1) {
                const nextIdx = historyIndex + 1;
                const text = promptHistory[nextIdx]!;
                setHistoryIndex(nextIdx);
                commitDraft(draftKey, text);
                editorRef.current?.adoptContent(text);
                setIsEmpty(!text.trim());
                editorRef.current?.focus("end");
              } else {
                const restored = historySavedDraftRef.current;
                setHistoryIndex(null);
                commitDraft(draftKey, restored);
                editorRef.current?.adoptContent(restored);
                setIsEmpty(!restored.trim());
                editorRef.current?.focus("end");
              }
              return;
            }
          }

          // Tab is the editor's when it wants it (list indent, the @ and $
          // pickers): those handle the key first and prevent its default.
          // Only an unclaimed Tab typed in the editor toggles the page.
          if (
            event.key !== "Tab" || event.shiftKey || event.altKey || event.metaKey || event.ctrlKey ||
            !pageContext || !inEditor
          ) return;
          event.preventDefault();
          togglePageContext();
        }}
      >
        <CollapsibleSlot slotKey="chat-quote-slot" visible={!!draftQuote}>
          {draftQuote && (
            <QuoteBar quoted={draftQuote} onClear={() => setInputDraftQuote(draftKey, null)} />
          )}
        </CollapsibleSlot>
        {annotationDraftKey && annotations.length > 0 && (
          <div className="px-3 pt-3">
            <ReplyAnnotations draftKey={annotationDraftKey} annotations={annotations} disabled={submitting}
              onEditAnnotation={(id) => annotationSlot.editAnnotation(id, true)} />
          </div>
        )}
        {attachedPage && (
          <div className="flex min-w-0 items-center px-3 pt-3">
            <span
              data-slot="chat-page-context"
              className="inline-flex h-6 min-w-0 max-w-full items-center gap-1.5 rounded-lg bg-surface-raised pr-1 pl-2 text-caption ring-1 ring-surface-border"
            >
              <Scan aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />
              {/* An issue's label is its short identifier; other pages show a title of any length. */}
              <span className={cn("font-medium text-foreground", attachedPage.type === "issue" ? "shrink-0" : "min-w-0 truncate")}>
                {attachedPage.label}
              </span>
              {attachedPage.type === "issue" && attachedPage.description && (
                <span className="min-w-0 truncate text-muted-foreground">{attachedPage.description}</span>
              )}
              <button
                type="button"
                onClick={() => setAttachedPageKey(null)}
                aria-label={t(($) => $.input.page_context_remove)}
                className="flex size-5 shrink-0 cursor-pointer items-center justify-center rounded-sm text-muted-foreground outline-none hover:bg-surface-hover hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
              >
                <X aria-hidden className="size-3" />
              </button>
            </span>
          </div>
        )}
        {selectedProject && (
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1 px-3 pt-3">
            <div
              className={cn(
                "inline-flex max-w-full",
                !projectSelectionEnabled && "pointer-events-none opacity-60",
              )}
            >
              <ProjectPicker
                projectId={selectedProject.id}
                onUpdate={(updates) => onProjectChange?.(updates.project_id ?? null)}
                disabled={!projectSelectionEnabled}
                triggerRender={
                  <ClearablePillButton
                    disabled={!projectSelectionEnabled}
                    aria-label={t(($) => $.input.change_project_context)}
                    title={t(($) => $.input.change_project_context)}
                    onClear={() => onProjectChange?.(null)}
                    clearLabel={t(($) => $.input.remove_project_context)}
                    className="border-surface-border bg-surface-raised font-medium text-foreground"
                  />
                }
              />
            </div>
            {projectContextUnsupported && (
              <span className="inline-flex min-w-0 items-center gap-1 text-caption text-warning">
                <TriangleAlert className="size-3 shrink-0" />
                {t(($) => $.input.project_context_unsupported)}
              </span>
            )}
          </div>
        )}
        {/* The padding sits on the editable surface (ContentEditor's
            className lands on ProseMirror), so a press in the padding is a
            press on the editor and focuses it natively instead of landing on
            the scroll container outside the editor. */}
        <div ref={editorAreaRef} data-mc="chat-input-editor" className="flex-1 min-h-0 overflow-y-auto">
          <ContentEditor
            // See the editorKey / draftKey split note above — editor identity
            // intentionally tracks neither the session nor the agent.
            key={editorKey}
            ref={editorRef}
            className="px-3 py-3"
            value={inputDraft}
            placeholder={placeholder}
            onUpdate={(md) => {
              // Explicit user typing immediately lifts the post-stop click guard.
              stopGuardUntilRef.current = 0;
              setIsEmpty(!md.trim());
              if (
                historyIndex !== null &&
                promptHistory &&
                md !== promptHistory[historyIndex]
              ) {
                setHistoryIndex(null);
              }
              // The LOADED key, not the selected one: while an upload pins the
              // document this fires for the source draft's body — including the
              // upload's own completion dispatch.
              commitDraft(editorDraftKeyRef.current, md);
            }}
            onSubmit={submit}
            onAlternateSubmit={canChooseRunMode ? submitAlternate : undefined}
            onUploadFile={uploadEnabled ? handleUpload : undefined}
            pasteAsFileThreshold={PASTE_AS_FILE_THRESHOLD}
            onUploadingChange={uploadGate.onUploadingChange}
            onUploadPlaceholdersChange={(uploadIds) => {
              const key = editorDraftKeyRef.current;
              const seen = uploadPlaceholdersRef.current.get(key)?.seen ?? new Set<string>();
              for (const id of uploadIds) seen.add(id);
              uploadPlaceholdersRef.current.set(key, { seen, present: new Set(uploadIds) });
            }}
            attachments={draftAttachments}
            debounceMs={100}
            mentionMode={contextItems ? "context" : "default"}
            mentionContextItems={contextItems}
            disableSkills={slashSkills === undefined}
            skillPickerMode="execute"
            slashSkills={slashSkills}
            // The bubble menu carries the only affordance that can strip
            // formatting — "Normal text" (setParagraph) plus the mark/list
            // toggles. Once a `# ` input rule or a Markdown/HTML paste turns a
            // line into a heading, chat has no other way to remove it, so
            // without the bubble menu formatting can be created but never
            // undone (MUL-5106).
            showBubbleMenu
          />
        </div>
        <VoiceHud voice={voice} />
        <VoiceSetupDialog voice={voice} />
        <VoiceErrorRow voice={voice} className="mx-2 mb-1" />
        {storageRefusal && (
          <StorageLimitNotice
            refusal={storageRefusal}
            onDismiss={dismissStorageRefusal}
            onRetry={(file) => editorRef.current?.uploadFile(file)}
            className="mx-2 mb-1"
          />
        )}
        <div className="relative flex items-center justify-between gap-1 px-2 pb-2 pt-0">
          <ChatInputVoiceOverlay voice={voice} />
          <div
            aria-hidden={voice.showStrip || undefined}
            inert={voice.showStrip}
            className={cn(
              "flex min-w-0 flex-1 items-center gap-1 overflow-hidden transition-opacity duration-150 motion-reduce:transition-none",
              voice.showStrip && "pointer-events-none opacity-0",
            )}
          >
            {(uploadEnabled || projectSelectionEnabled) && (
              <div className="shrink-0">
                <ChatAddMenu
                  onSelectFile={uploadEnabled
                    ? (file) => editorRef.current?.uploadFile(file)
                    : undefined}
                  projects={projects}
                  projectId={projectId}
                  onSelectProject={projectSelectionEnabled ? onProjectChange : undefined}
                  projectContextUnsupported={projectContextUnsupported}
                />
              </div>
            )}
            {leftAdornment && (
              <div className="flex min-w-12 max-w-max basis-12 grow shrink-0 items-center overflow-hidden">
                {leftAdornment}
              </div>
            )}
          </div>
          <div
            aria-hidden={voice.showStrip || undefined}
            inert={voice.showStrip}
            className={cn(
              "flex shrink-0 items-center gap-1 transition-opacity duration-150 motion-reduce:transition-none",
              voice.showStrip && "pointer-events-none opacity-0",
            )}
          >
            <VoiceMicButton voice={voice} />
            {pageContext && (
              <IconButton
                type="button"
                aria-pressed={!!attachedPage}
                onClick={togglePageContext}
                label={t(($) => $.input.page_context_add)}
                shortcut={<ShortcutKeycaps shortcut={PAGE_CONTEXT_SHORTCUT} decorative />}
                className="text-muted-foreground aria-pressed:bg-accent aria-pressed:text-foreground"
              >
                <Scan />
              </IconButton>
            )}
            <ContextMenu
              open={sendMenuOpen}
              onOpenChange={setSendMenuOpen}
              disabled={!canOfferAlternate}
            >
              <ContextMenuTrigger
                ref={sendButtonRef}
                render={<span />}
                data-slot="chat-send-button"
                className="inline-flex"
              >
                <SubmitButton
                  onClick={alternateHeld ? submitAlternate : submit}
                  disabled={hasNothingToSend || submitting || !!disabled || !!noAgent}
                  loading={submitting}
                  busy={gate.uploading}
                  sendLabel={sendsWhileRunning ? modeLabel : undefined}
                  sendIcon={buttonQueues ? <ListEnd /> : undefined}
                  // Queue-capable runs reuse this one action slot: an empty composer
                  // offers Stop, while live content swaps it to Send. Older
                  // servers cannot accept follow-ups, so they remain stop-only. An
                  // upload blocks submit, so it also falls back to Stop rather than
                  // removing chat's only cancellation path; the attachment node
                  // remains the visible upload-progress surface in the editor.
                  // While the first turn's send request is still awaiting its task
                  // id, `canStopSubmitting` keeps Stop clickable so the user can
                  // cancel before the server responds.
                  running={
                    (!!isRunning &&
                      (!allowSubmitWhileRunning || hasNothingToSend || gate.uploading)) ||
                    Boolean(canStopSubmitting && onStop)
                  }
                  onStop={onStop ? handleStopWithGuard : undefined}
                  // While blocked with a resolved reason, the placeholder copy is the reason.
                  disabledReason={gate.uploading
                    ? tEditor(($) => $.upload.in_progress)
                    : hasBlockedReason
                      ? placeholder
                      : undefined}
                  tooltip={(() => {
                    const label = sendsWhileRunning
                      ? (primaryQueues ? afterRunLabel : steerLabel)
                      : t(($) => $.input.send_tooltip);
                    if (!alternateLabel && !forcedQueueReason) {
                      return sendShortcut ? (
                        <>
                          {label}
                          <ShortcutKeycaps shortcut={sendShortcut} decorative />
                        </>
                      ) : label;
                    }
                    return (
                      <span className="flex max-w-64 flex-col gap-0.5">
                        <span className={cn("flex items-center justify-between gap-3", alternateHeld && "opacity-70")}>
                          <span>{label}</span>
                          {sendShortcut && <ShortcutKeycaps shortcut={sendShortcut} decorative />}
                        </span>
                        {alternateLabel && (
                          <span className={cn("flex items-center justify-between gap-3", !alternateHeld && "opacity-70")}>
                            <span>{alternateLabel}</span>
                            {altSendShortcut && <ShortcutKeycaps shortcut={altSendShortcut} decorative />}
                          </span>
                        )}
                        {forcedQueueReason && (
                          <span className="text-micro opacity-80">{forcedQueueReason}</span>
                        )}
                      </span>
                    );
                  })()}
                  ariaLabel={gate.uploading
                    ? tEditor(($) => $.upload.in_progress)
                    : buttonQueues
                      ? t(($) => $.input.queue_send_tooltip)
                      : sendsWhileRunning ? modeLabel : t(($) => $.input.send_tooltip)}
                  stopTooltip={t(($) => $.input.stop_tooltip)}
                  stopAriaLabel={t(($) => $.input.stop_tooltip)}
                />
              </ContextMenuTrigger>
              {canChooseRunMode && (
                <ContextMenuContent
                  anchor={sendButtonRef}
                  side="top"
                  align="end"
                  sideOffset={6}
                  alignOffset={0}
                  className="w-auto"
                  // The menu has no focusable trigger of its own: hand the
                  // caret back to the draft so typing continues right away.
                  finalFocus={() =>
                    editorAreaRef.current?.querySelector<HTMLElement>('[contenteditable="true"]') ?? true}
                >
                  <ContextMenuItem
                    onClick={() => {
                      setSendMenuOpen(false);
                      submitAlternate();
                    }}
                  >
                    {primaryQueues ? <ArrowUp /> : <ListEnd />}
                    {alternateLabel}
                    {altSendShortcut && (
                      <ContextMenuShortcut className="pl-4">
                        <ShortcutKeycaps shortcut={altSendShortcut} decorative />
                      </ContextMenuShortcut>
                    )}
                  </ContextMenuItem>
                </ContextMenuContent>
              )}
            </ContextMenu>
          </div>
        </div>
        {uploadEnabled && isDragOver && <FileDropOverlay />}
      </div>
    </div>
    </>
  );
}

function ChatInputVoiceOverlay({ voice }: { voice: ComposerVoice }) {
  const reduceMotion = useReducedMotion();
  return (
    <AnimatePresence initial={false}>
      {voice.showStrip && (
        <motion.div
          key="voice-strip"
          initial={reduceMotion ? false : { opacity: 0 }}
          animate={{
            opacity: 1,
            transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
          }}
          exit={{
            opacity: 0,
            transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
          }}
          className="absolute inset-x-1.5 inset-y-0 z-10 flex items-center pb-1.5 pt-0.5"
        >
          <VoiceStrip voice={voice} />
        </motion.div>
      )}
    </AnimatePresence>
  );
}
