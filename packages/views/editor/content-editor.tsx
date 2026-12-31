"use client";

/**
 * ContentEditor — the rich-text editor used wherever the user TYPES content.
 *
 * Architecture decisions (April 2026 refactor):
 *
 * 1. Use ReadonlyContent for static Markdown. An open workspace doc can
 *    pause input on its mounted editor: its unsaved draft, live binding,
 *    undo stack and text anchors all belong to that editing session.
 *
 * 2. ONE MARKDOWN PIPELINE via @tiptap/markdown. Content is loaded with
 *    `contentType: 'markdown'` and saved with `editor.getMarkdown()`.
 *    Previously we had a custom `markdownToHtml()` pipeline (Marked library)
 *    for loading and regex post-processing for saving — two asymmetric paths
 *    that caused roundtrip inconsistencies. The @tiptap/markdown extension
 *    (v3.21.0+) handles table cell <p> wrapping and custom mention tokenizers
 *    natively, eliminating the need for the HTML detour.
 *
 * 3. PREPROCESSING is minimal: only legacy mention shortcode migration and
 *    URL linkification (preprocessMarkdown). No HTML conversion.
 *
 * Tech: Tiptap v3 (ProseMirror wrapper), @tiptap/markdown for
 * bidirectional Markdown ↔ ProseMirror JSON conversion.
 */

import {
  forwardRef,
  use,
  useCallback,
  useEffect,
  useImperativeHandle,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type MouseEvent as ReactMouseEvent,
} from "react";
import { createPortal } from "react-dom";
import { useEditor, EditorContent, type Editor } from "@tiptap/react";
import type { EditorProps } from "@tiptap/pm/view";
import type { Node as PMNode } from "@tiptap/pm/model";
import { DocumentReadingMode } from "./document-reading-mode";
import { cn } from "@multica/ui/lib/utils";
import type { UploadResult } from "@multica/core/hooks/use-file-upload";
import { useWorkspaceSlug } from "@multica/core/paths";
import { useQueryClient } from "@tanstack/react-query";
import { issueIdentifierOptions } from "@multica/core/issues/queries";
import { workspaceListOptions } from "@multica/core/workspace/queries";
import { isIssueIdentifier } from "@multica/ui/markdown/issue-identifiers";
import type { AgentSkillRef, Attachment } from "@multica/core/types";
import {
  parseMarkdownChunked,
  MARKDOWN_CHUNK_THRESHOLD,
  type MarkdownManagerLike,
} from "./utils/parse-markdown-chunked";
import type { MentionItem } from "./extensions/mention-suggestion";
import type { IssueIdentifierResolver } from "./extensions/issue-identifier-autolink";
import type { BuiltinCommandSuggestionOptions } from "./extensions/slash-command-suggestion";
import { EditorEscapeContext } from "./extensions/blur-shortcut";
import { createEditorExtensions, type EditorCollaboration } from "./extensions";
import {
  uploadAndInsertFile,
  insertUploadPlaceholder,
  settleUploadNode,
} from "./extensions/file-upload";
import { configStore } from "@multica/core/config";
import { preprocessMarkdown } from "./utils/preprocess";
import { repairEmptyListItems } from "./utils/repair-list-items";
import { resolveClickIntent, useAppOrigin, useOptionalNavigation } from "../navigation";
import { openLink, isMentionHref } from "./utils/link-handler";
import { EditorBubbleMenu } from "./bubble-menu";
import { BlockHandle } from "./block-handle";
import { DocInlineIssueCreate, type DocIssueCreateConfig } from "./doc-inline-issue-create";
import { posFromAnchor, type TextAnchor } from "./text-anchor";
import { insertDictation } from "./utils/insert-dictation";
import { useLinkHover, LinkHoverCard } from "./link-hover-card";
import { useOpenAttachmentLink } from "./use-open-attachment-link";
import { AttachmentDownloadProvider } from "./attachment-download-context";
import "katex/dist/katex.min.css";
import "./styles/index.css";

// Helpers

/** Canonical comparison form for a markdown string: drop the blank lines a
 *  block leaves behind at either end, so both sides of a dirty check compare
 *  like-for-like.
 *
 *  This used to also strip `blob:` image lines with a regex, because an
 *  in-flight image serialised its process-local blob URL into the body. That
 *  is now impossible at the source: the image and fileCard `renderMarkdown`
 *  implementations emit nothing while `attrs.uploading` is set, so a
 *  placeholder never becomes text that has to be scrubbed back out.
 *
 *  Leading blank lines are trimmed too, not just trailing: a placeholder in
 *  the FIRST block leaves its blank line at the head of the document, and a
 *  draft that opens with an empty line is the same content as one that does
 *  not. (The old regex left one such newline behind for the same reason.) */
function normalizeMarkdown(md: string): string {
  return md.trim();
}

// Serializing is a pure function of the document, and ProseMirror documents
// are immutable, so each one is serialized at most once. A keystroke in a
// controlled host used to serialize the same document up to four times — in
// `onUpdate`, at the debounce fire, then twice while syncing the echoed
// `value` — each a full pass over the doc (MUL-10424).
const markdownByDoc = new WeakMap<PMNode, string>();

/** `normalizeMarkdown` applied to the editor's serialized content: the live
 *  document by default, or one it held earlier. */
function normalizeEditorMarkdown(
  editor: Editor,
  doc: PMNode = editor.state.doc,
): string {
  let md = markdownByDoc.get(doc);
  if (md === undefined) {
    // What `editor.getMarkdown()` does, for any of the editor's documents.
    md = normalizeMarkdown(editor.markdown!.serialize(doc.toJSON()));
    markdownByDoc.set(doc, md);
  }
  return md;
}

/** True when any node in the document is mid-upload (`attrs.uploading`). The
 *  `return !found` early-out matches the original inline scans verbatim: in
 *  ProseMirror it only stops descending into the matched node's subtree (not
 *  the whole walk), but once `found` flips true the boolean result is fixed. */
function hasUploadingNode(editor: Editor): boolean {
  let found = false;
  editor.state.doc.descendants((node) => {
    if (node.attrs.uploading) found = true;
    return !found;
  });
  return found;
}

/** Inside a NodeView's own controls, which handle their clicks. The editable
 *  content a NodeView hosts (a table's cells) is not: its links are the
 *  editor's, unless they sit in a NodeView of their own (a mention). */
function isInNodeViewChrome(target: HTMLElement): boolean {
  const wrapper = target.closest("[data-node-view-wrapper]");
  const content = target.closest("[data-node-view-content-react]");
  return wrapper !== null && !(content !== null && wrapper.contains(content));
}

// Types

interface ContentEditorBaseProps {
  ariaLabel?: string;
  /**
   * `baseMarkdown` is the last authoritative controlled value this editor
   * actually adopted before producing `markdown`. A dirty-editor realtime
   * guard may intentionally skip newer server content, so callers must not
   * substitute the latest prop value for this base.
   */
  onUpdate?: (markdown: string, baseMarkdown: string) => void;
  placeholder?: string;
  className?: string;
  debounceMs?: number;
  /** Keep IME candidate text local while editing a shared document. */
  deferUpdateDuringComposition?: boolean;
  onSubmit?: () => void;
  /** Optional Alt/Option + Send chord (e.g. one-shot reverse steer/queue send in chat). */
  onAlternateSubmit?: () => void;
  /** Fixed annotation keys: Enter saves, Shift+Enter breaks, Mod+Enter submits. */
  onEnter?: () => void;
  onBlur?: () => void;
  /**
   * Upload transport. `uploadId` is minted by the editor when it inserts the
   * placeholder node; a host backed by a draft store MUST adopt it as the
   * upload's `clientUploadId` so both records share one identity — that is
   * what lets a settle find its placeholder in a document a later mount
   * rebuilt. Hosts with no persistence may ignore it.
   */
  onUploadFile?: (file: File, uploadId: string) => Promise<UploadResult | null>;
  /**
   * Character count above which a plain-text paste is uploaded as a
   * `pasted-text.txt` attachment instead of being inserted as body text.
   * Requires `onUploadFile`; without an uploader the paste stays text.
   *
   * Opt-in ON PURPOSE, and today only chat passes it: a wall of pasted text
   * there is context handed to an agent for one turn, and reads better as an
   * attachment than as a body nobody scrolls. Every other editor keeps the
   * paste inline — in issue and project descriptions a long paste IS the
   * content, and in issue comments it is prose a human reader is expected to
   * see in the thread.
   */
  pasteAsFileThreshold?: number;
  /**
   * Fired whenever this editor's "any attachment still uploading" answer
   * flips. The document IS the upload queue — every path (paste, drop, the
   * upload button, the imperative `uploadFile`) inserts a node with
   * `attrs.uploading` before awaiting, and clears or removes it on settle —
   * so hosts can drive a submit gate off one source of truth instead of a
   * counter of their own that a manual node delete would desync.
   *
   * Pair it with the submit-time `hasActiveUploads()` second check: this
   * callback drives the rendered button state, and the ref read is what a
   * keyboard submit racing the last upload's settle must consult.
   *
   * Hosts that don't gate (the autosaved description editor) omit it and
   * pay nothing — the scan below is skipped entirely when it's absent.
   */
  onUploadingChange?: (uploading: boolean) => void;
  /** Live placeholder ids after a document edit, before the markdown debounce. */
  onUploadPlaceholdersChange?: (uploadIds: string[]) => void;
  /** Show the floating formatting toolbar on text selection. Defaults true. */
  showBubbleMenu?: boolean;
  /**
   * Where to render the formatting toolbar, `null` until that element mounts.
   * Defaults to inside the editor. Needed when the editor sits in a scroller
   * with `contain: layout` (`useScrollFade`), where the fixed toolbar would
   * count toward the scroll height.
   */
  bubbleMenuContainer?: HTMLElement | null;
  /** Additional non-editing action for the current text selection. */
  selectionAction?: { label: string; onSelect: () => boolean | void };
  /**
   * ID of the issue this editor belongs to. When set, the bubble menu exposes
   * a "Create sub-issue from selection" action that parents the new issue
   * under this ID and replaces the selection with a mention link.
   */
  currentIssueId?: string;
  /**
   * Docs surface: enables both the task-list row "+ Create issue" overlay and
   * the BubbleMenu "Create issue" action backed by the shared
   * InlineCreateIssuePopover. Descriptions link back to this doc.
   */
  docIssueCreate?: DocIssueCreateConfig;
  /**
   * When true, the `@` suggestion picker is disabled but the mention node
   * type remains in the schema, so existing mentions pasted in from other
   * Multica editors still render as the normal pill. Use for editors where
   * *creating* a new mention has no business meaning (e.g. agent system
   * prompts) but *preserving* an existing one still matters.
   */
  disableMentions?: boolean;
  /** Chat can surface current/recent issue/project suggestions. Other editors use default mention behavior. */
  mentionMode?: "default" | "context";
  mentionContextItems?: MentionItem[];
  /** Leave guests out of the @ list, for places guests cannot open (docs). */
  mentionHideGuests?: boolean;
  /** Leave squads out of the @ list, for places a squad cannot be asked (doc discussions). */
  mentionHideSquads?: boolean;
  /** Enable the `/` menu. Defaults false. Requires `slashCommandMode`. */
  enableSlashCommands?: boolean;
  /**
   * Which `/` menu to show when `enableSlashCommands` is true:
   * - `"command"` — Issue quick actions and built-ins such as `/note` (comments & replies).
   * - `"blocks"` — document block insertion (Docs, Issue & Project descriptions).
   */
  slashCommandMode?: "command" | "blocks";
  /** Disable the `$` skill picker (e.g. external feedback dialog). */
  disableSkills?: boolean;
  /** "execute" for Chat & Issue comments; "reference" elsewhere (descriptions, docs, autopilots). */
  skillPickerMode?: "execute" | "reference";
  /** Target agent's enabled skills pinned first in the `$` picker. */
  slashSkills?: AgentSkillRef[];
  /**
   * Show a hover handle beside each block: "+" opens the block menu on a new
   * line below, and the grip drags the block or opens turn-into, duplicate and
   * delete. For long-form documents; pair it with `slashCommandMode="blocks"`.
   */
  showBlockHandles?: boolean;
  /** Pause input while reading an open workspace doc, keeping its session. */
  documentReadingMode?: boolean;
  /**
   * Quick actions and Issue target-agent skills for the "command" `/` menu,
   * plus the resolver that turns a quick-action pick into draft text. Read
   * through functions so cached updates appear without remounting the editor.
   */
  quickActionMenu?: BuiltinCommandSuggestionOptions;
  /**
   * Attachments referenced by this content. The download buttons on file
   * cards and images inside the editor look up an attachment by `url` and
   * fetch a fresh CloudFront signature at click time, so a stale URL
   * persisted in markdown never opens. Pass `issue.attachments` /
   * `comment.attachments` etc.; omit when no attachment context is
   * available (NodeView buttons fall back to opening the raw URL).
   */
  attachments?: Attachment[];
  /** True while the caller's attachment inventory is still being fetched. */
  attachmentsLoading?: boolean;
  /**
   * Flush a pending debounced `onUpdate` when the editor unmounts or the page
   * closes instead of dropping it. Default false ON PURPOSE: most composers
   * clear their draft without first consuming the pending update (comment edit cancel,
   * feedback submit), and a flush there would hand the discarded content
   * right back to `onUpdate`, resurrecting the cleared draft. A host that must
   * order the write against its own cleanup (create-issue) calls
   * `flushPendingUpdate()` itself instead. Opt in only where closing
   * means "keep what the user last saw" — e.g. the issue-detail description
   * editor, whose 1500ms debounce would otherwise drop a paste made just
   * before the modal closes.
   */
  flushPendingOnUnmount?: boolean;
  /**
   * Called once when the Tiptap instance exists and its initial content is
   * set (creation is deferred past first paint by `immediatelyRender: false`).
   * Readonly-first hosts such as comment and reply composers use this as the
   * signal to swap their static shell for the live editor.
   */
  onReady?: () => void;
  /**
   * Edit a shared Yjs document with other people and agents. The document is
   * the source of truth: `value` / `defaultValue` are ignored, there is no
   * local history to adopt external content into, and `onUpdate` only reports
   * what the shared document now holds. The host remounts the editor (`key`)
   * to switch documents.
   */
  collaboration?: EditorCollaboration;
}

type ContentEditorValueProps =
  | {
      /** Initial markdown, read once when the editor mounts. */
      defaultValue?: string;
      value?: never;
    }
  | {
      /**
       * Externally synchronized markdown. Use only when changes from outside
       * this editor must replace its document (for example realtime server
       * updates or switching the document held by a stable editor instance).
       */
      value: string;
      defaultValue?: never;
    };

type ContentEditorProps = ContentEditorBaseProps & ContentEditorValueProps;

interface ContentEditorRef {
  getMarkdown: () => string;
  clearContent: () => void;
  /** Focus the editor; `"end"` also moves the caret past the last character. */
  focus: (position?: "end") => void;
  /**
   * Focus and place the caret at the document position under the given
   * viewport coordinates. Used by readonly-first hosts so the click that
   * summoned the editor lands the caret where the user clicked, matching
   * the always-mounted editor's behavior. Falls back to focusing the end
   * when no position resolves (click below the last line). Must be called
   * while the editor element is laid out (not display: none).
   */
  focusAtCoords: (coords: { x: number; y: number }) => void;
  /**
   * Focus and place the caret at the document position a text anchor
   * resolves to. Preferred over `focusAtCoords` for readonly-first hosts:
   * the anchor is a logical position ("block N, character M"), so it is
   * immune to layout differences between the readonly render and the
   * editor render — which is exactly where pixel coordinates drift on
   * long documents.
   */
  focusAtAnchor: (anchor: TextAnchor) => void;
  /** Collapse a non-empty editor selection to its end (hiding any selection toolbar). */
  collapseSelection: () => void;
  /** Drop focus from the editor. Used by `useComposerSubmit`'s
   *  `afterAccepted: "blur"` on surfaces where a send ends the turn, so the
   *  composer stops reading as "still writing". */
  blur: () => void;
  uploadFile: (file: File) => void;
  /** True when file uploads are still in progress. */
  hasActiveUploads: () => boolean;
  /**
   * Append a markdown fragment to the end of the document (parsed, not raw
   * text), firing the normal `onUpdate` pipeline. For the upload write-back
   * path (MUL-5181): an upload that outlived the mount that started it settles
   * while a NEW editor instance is showing the same draft — that editor never
   * owned the upload's promise, so this is how the finished attachment's link
   * lands in the visible document instead of only in the persisted draft.
   *
   * Returns whether the insert actually landed. The imperative handle exists
   * from the component's first commit, but the Tiptap instance is created in a
   * passive effect — in that window (and after destroy) this is a no-op and
   * returns false so the caller can fall back or retry instead of silently
   * losing the fragment.
   */
  insertMarkdownAtEnd: (markdown: string) => boolean;
  /**
   * Insert plain text where the user would type next — the caret, or the end
   * of the document when the editor has not been focused since it mounted —
   * with a space before it when two words of a spaced language would touch.
   * Fires the normal `onUpdate` pipeline. For voice input, whose text arrives
   * after focus has moved to the mic button. Returns false while the Tiptap
   * instance is not up.
   */
  insertText: (text: string) => boolean;
  /**
   * Draw a placeholder for an upload this document is not showing yet, and
   * report whether it landed.
   *
   * A composer that reopens over an upload a previous mount started has the
   * draft's record of it but no node — placeholders are never serialised, so
   * they die with the document that drew them. Without this the user faces a
   * composer that looks idle while a send gate quietly blocks on the upload.
   * Returns false when the Tiptap instance is not up yet (the handle exists
   * from first commit, the instance arrives a passive effect later), so the
   * caller can retry rather than assume.
   */
  insertUploadPlaceholder: (upload: {
    uploadId: string;
    filename: string;
    size?: number;
  }) => boolean;
  /**
   * Turn a placeholder into the finished attachment, in place. False when this
   * document holds no node for the id — the caller then falls back to
   * appending the link.
   */
  settleUploadPlaceholder: (uploadId: string, result: UploadResult) => boolean;
  /**
   * Cancel the pending debounced `onUpdate` and hand its markdown back to the
   * caller instead of firing it. Returns null when nothing is pending.
   *
   * For hosts that re-point ONE editor instance at a different destination
   * (chat swaps `draftKey` between sessions). A debounce armed under the old
   * destination would otherwise fire after the switch and, because `onUpdate`
   * always resolves to the latest render's closure, write the old document
   * into the NEW destination. Taking the markdown back lets the host commit it
   * where it was actually typed. Flushing also marks the editor clean, so the
   * dirty guard stops suppressing the incoming synchronized `value`.
   *
   * Distinct from `flushPendingOnUnmount`: this is for a LIVE editor changing
   * targets, so it reads the current document rather than a cached copy.
   */
  flushPendingUpdate: () => string | null;
  /**
   * Force `markdown` into the document, bypassing the synchronized `value`
   * guards.
   *
   * Those guards SKIP permanently rather than defer: `lastSyncedValueRef`
   * advances before they run, so a `value` they refuse is never
   * re-applied. That is correct for their usual case (the cache will send
   * another value), but not for a host that re-points ONE instance at a
   * different document and must land it exactly once — chat's draft switch,
   * where an in-flight upload makes Guard 0 refuse the swap.
   *
   * The caller owns the safety the guards normally provide: only call once the
   * reason for the block is gone (upload settled) and any pending edits have
   * been flushed, or this destroys them.
   */
  adoptContent: (markdown: string) => void;
}

// Component

const ContentEditor = forwardRef<ContentEditorRef, ContentEditorProps>(
  function ContentEditor(
    {
      defaultValue,
      ariaLabel,
      value,
      onUpdate,
      placeholder: placeholderText = "",
      className,
      debounceMs = 300,
      deferUpdateDuringComposition = false,
      onSubmit,
      onAlternateSubmit,
      onEnter,
      onBlur,
      onUploadFile,
      pasteAsFileThreshold,
      onUploadingChange,
      onUploadPlaceholdersChange,
      showBubbleMenu = true,
      bubbleMenuContainer,
      selectionAction,
      currentIssueId,
      docIssueCreate,
      disableMentions = false,
      mentionMode = "default",
      mentionContextItems,
      mentionHideGuests = false,
      mentionHideSquads = false,
      enableSlashCommands = false,
      slashCommandMode,
      disableSkills = false,
      skillPickerMode = "reference",
      slashSkills,
      showBlockHandles = false,
      documentReadingMode,
      quickActionMenu,
      attachments,
      attachmentsLoading = false,
      flushPendingOnUnmount = false,
      onReady,
      collaboration,
    },
    ref,
  ) {
    const debounceRef = useRef<ReturnType<typeof setTimeout>>(undefined);
    const flushPendingOnUnmountRef = useRef(flushPendingOnUnmount);
    const deferUpdateDuringCompositionRef = useRef(deferUpdateDuringComposition);
    // The document at `onUpdate` time, awaiting its debounce fire. The unmount
    // flush serializes this copy — it runs mid-teardown and can't assume the
    // editor instance is still readable. Holding the document rather than its
    // Markdown keeps a full serialization off every keystroke.
    const pendingFlushRef = useRef<{ editor: Editor; doc: PMNode } | null>(null);
    const pendingBaseRef = useRef<string | null>(null);
    const onUpdateRef = useRef(onUpdate);
    const onEscapeRef = use(EditorEscapeContext);
    const onSubmitRef = useRef(onSubmit);
    const onAlternateSubmitRef = useRef(onAlternateSubmit);
    const onEnterRef = useRef(onEnter);
    const onBlurRef = useRef(onBlur);
    const onReadyRef = useRef(onReady);
    const onUploadingChangeRef = useRef(onUploadingChange);
    const onUploadPlaceholdersChangeRef = useRef(onUploadPlaceholdersChange);
    const onUploadFileRef = useRef<
      ((file: File, uploadId: string) => Promise<UploadResult | null>) | undefined
    >(undefined);
    // Same reasoning as placeholderRef below: the extension array is built once
    // at mount, so the paste-as-file threshold is read through a ref to stay
    // live without remounting the editor.
    const pasteAsFileThresholdRef = useRef<number | undefined>(pasteAsFileThreshold);
    const mentionContextItemsRef = useRef<MentionItem[]>(mentionContextItems ?? []);
    // Kept in a ref for the same reason as mentionContextItems: the extension
    // set is built once at mount, so a directly-captured options object would
    // freeze whatever closures existed then and stop seeing new quick actions.
    const quickActionMenuRef = useRef<BuiltinCommandSuggestionOptions | undefined>(quickActionMenu);
    const slashSkillsRef = useRef<AgentSkillRef[]>(slashSkills ?? []);
    const quickActionMenuListeners = useRef(new Set<() => void>());
    const lastEmittedRef = useRef<string | null>(null);
    // `content` already consumes the initial synchronized value when Tiptap
    // mounts. Track later changes separately so the sync effect does not parse
    // the initial document twice when Markdown serialization canonicalizes it.
    const lastSyncedValueRef = useRef(value);
    // Authoritative Markdown behind the document the user is editing. Keep the
    // raw controlled value rather than the editor serialization: Tiptap may
    // omit invisible channel-media provenance comments while retaining the
    // visible image, and the server needs those comments in the merge base.
    const documentBaseRef = useRef(normalizeMarkdown(value ?? defaultValue ?? ""));
    // Live placeholder text. Passed into the Placeholder extension as a getter
    // (not a static string) so the plugin re-reads it on every decoration pass —
    // the sync effect below updates this ref and nudges a repaint. Tiptap
    // snapshots a *string* placeholder at mount, so a getter is what lets it
    // change without remounting the editor.
    const placeholderRef = useRef(placeholderText);

    // In-session record of attachments freshly uploaded through this editor.
    // Surfaces (like the quick-create modal) that don't have a server-supplied
    // `attachments` prop still need the AttachmentDownloadProvider to know
    // about images the user just pasted/dropped — without a record in scope,
    // Attachment.normalize() can't swap the persisted /api/attachments/<id>/
    // download URL to a freshly-loadable one, and the <img> renders broken in
    // any environment where the renderer's origin doesn't proxy /api to the
    // API host (MUL-3192, Desktop/Electron).
    const [sessionUploads, setSessionUploads] = useState<Attachment[]>([]);
    // Wrap the caller-supplied uploader so we can stash each successful result
    // in `sessionUploads`. The wrapper is rebuilt only when the underlying
    // `onUploadFile` identity changes, so the inner ref handed to Tiptap stays
    // stable across renders the way the original passthrough did.
    const wrappedOnUploadFile = useMemo(() => {
      if (!onUploadFile) return undefined;
      return async (file: File, uploadId: string): Promise<UploadResult | null> => {
        const result = await onUploadFile(file, uploadId);
        // Only track attachments that carry a persisted id — the no-workspace
        // avatar branch returns an id-less record that the resolver can't key
        // off of, and tracking it would just bloat memory without helping
        // anyone. See useFileUpload's `markdownLink` docstring for why.
        if (result?.id) {
          setSessionUploads((prev) =>
            // Deduplicate on id so a re-upload (or a paste-then-drop of the
            // same blob) doesn't create a parallel record.
            prev.some((a) => a.id === result.id) ? prev : [...prev, result],
          );
        }
        return result;
      };
    }, [onUploadFile]);

    // Merged list fed to AttachmentDownloadProvider. Caller-supplied attachments
    // (issue / comment editors that pre-load the full attachments[] from the
    // server) take precedence — we only append session uploads the caller
    // doesn't already have, so a parent re-render that includes the same record
    // doesn't end up with two copies.
    //
    // One exception on id collision: when the caller's copy has an EMPTY
    // `download_url` (the create-issue draft strips the short-lived signed URL
    // before persisting), backfill it from the session upload. The session copy
    // holds the this-response signed URL, so the just-pasted image first-paints
    // from it instead of taking an extra redirect hop through `markdown_url`.
    const providerAttachments = useMemo(() => {
      if (sessionUploads.length === 0) return attachments;
      const sessionById = new Map(sessionUploads.map((a) => [a.id, a]));
      const merged: Attachment[] = [];
      for (const a of attachments ?? []) {
        const session = a.id ? sessionById.get(a.id) : undefined;
        if (session) sessionById.delete(a.id);
        merged.push(
          session && !a.download_url
            ? { ...a, download_url: session.download_url }
            : a,
        );
      }
      merged.push(...sessionById.values());
      return merged;
    }, [attachments, sessionUploads]);

    // Current workspace slug kept in a ref so the click handler always sees the
    // latest value without recreating the editor. Used by openLink to prefix
    // legacy /issues/... style paths that lack a workspace slug.
    const workspaceSlug = useWorkspaceSlug();
    const workspaceSlugRef = useRef(workspaceSlug);
    workspaceSlugRef.current = workspaceSlug;

    // Same reasoning for this deployment's app origin: it tells openLink which
    // absolute URLs address this app and must route in-app instead of opening
    // the system browser.
    const appOrigin = useAppOrigin();
    const appOriginRef = useRef(appOrigin);
    appOriginRef.current = appOrigin;

    // A link to one of this deployment's attachments opens in the viewer
    // rather than as a raw storage URL in the browser. This component renders
    // the AttachmentDownloadProvider itself, so its records are passed in.
    const attachmentLink = useOpenAttachmentLink(providerAttachments);
    const openAttachmentLinkRef = useRef(attachmentLink.open);
    openAttachmentLinkRef.current = attachmentLink.open;
    // `openInNewTab` present means Desktop, which has no browser tab to give a
    // modified or middle click; on web those still open the link in one.
    const desktopTabs = !!useOptionalNavigation()?.openInNewTab;
    const desktopTabsRef = useRef(desktopTabs);
    desktopTabsRef.current = desktopTabs;

    // Keep refs in sync without recreating editor
    onUpdateRef.current = onUpdate;
    onSubmitRef.current = onSubmit;
    onAlternateSubmitRef.current = onAlternateSubmit;
    onEnterRef.current = onEnter;
    onBlurRef.current = onBlur;
    onReadyRef.current = onReady;
    onUploadingChangeRef.current = onUploadingChange;
    onUploadPlaceholdersChangeRef.current = onUploadPlaceholdersChange;
    onUploadFileRef.current = wrappedOnUploadFile;
    pasteAsFileThresholdRef.current = pasteAsFileThreshold;
    mentionContextItemsRef.current = mentionContextItems ?? [];
    quickActionMenuRef.current = quickActionMenu;
    slashSkillsRef.current = slashSkills ?? [];
    flushPendingOnUnmountRef.current = flushPendingOnUnmount;
    deferUpdateDuringCompositionRef.current = deferUpdateDuringComposition;

    const queryClient = useQueryClient();

    // Linear-style bare identifier autolink resolver. Fully lazy — it runs only
    // on user input, never on render, so it adds no query hook to this widely
    // used component. It reads the current workspace from the query cache (via
    // the slug ref) and returns null outside a workspace, for non-identifier
    // tokens, or when the prefix can't match this workspace, so no network call
    // happens for those; the exact-match filter enforces correctness.
    const resolveIssueIdentifierRef = useRef<IssueIdentifierResolver | undefined>(
      undefined,
    );
    resolveIssueIdentifierRef.current = async (identifier) => {
      if (!isIssueIdentifier(identifier)) return null;
      const slug = workspaceSlugRef.current;
      if (!slug) return null;
      const workspaces = await queryClient.fetchQuery(workspaceListOptions());
      const ws = workspaces.find((w) => w.slug === slug);
      if (!ws) return null;
      const prefix = ws.issue_prefix;
      if (
        prefix &&
        !identifier.toUpperCase().startsWith(`${prefix.toUpperCase()}-`)
      ) {
        return null;
      }
      const issue = await queryClient.fetchQuery(
        issueIdentifierOptions(ws.id, identifier),
      );
      return issue ? { id: issue.id, identifier: issue.identifier } : null;
    };

    // One-shot read: the editor preprocesses its initial document once, when
    // it is created. Unlike the readonly renderer it does not need to re-run
    // when the CDN config lands later — the user's own edits drive the
    // document from here on. Computed in a state initializer, not on every
    // render: preprocessing linkifies the whole text, which on a large doc
    // cost hundreds of milliseconds per keystroke in a controlled host
    // (MUL-10424).
    const [{ initialMarkdown, initialContent }] = useState(() => {
      const markdown = collaboration ? "" : (value ?? defaultValue ?? "");
      return {
        initialMarkdown: markdown,
        initialContent: markdown
          ? preprocessMarkdown(markdown, {
              cdnDomain: configStore.getState().cdnDomain,
            })
          : "",
      };
    });
    // With `immediatelyRender: false` the Tiptap instance is created after
    // mount, so an imperative `focus()` fired on the same tick (e.g. chat
    // auto-focusing a brand-new conversation) would hit a null editor and no-op.
    // Latch the intent here and honor it in `onCreate` once the editor exists.
    const focusOnReadyRef = useRef(false);
    // Whether the user has placed a caret in this instance; until then the
    // selection is the parser's default at the start of the document.
    const caretPlacedRef = useRef(false);
    // Large markdown is parsed in chunks to dodge marked's O(n²) tokenizer (see
    // parseMarkdownChunked). Small docs stay on the single-parse fast path.
    const mountChunked = initialContent.length > MARKDOWN_CHUNK_THRESHOLD;

    // Tiptap compares these to the editor's options after every render and,
    // when they differ, calls `setOptions`, which re-runs every plugin view.
    // The collaboration plugin answers that by diffing the whole document
    // against the shared one, so a fresh array or object on each render made
    // every host re-render cost a pass over the doc (MUL-9751). Extensions are
    // only read when the editor is created; editorProps follow their inputs.
    const [extensions] = useState(() =>
      createEditorExtensions({
        placeholder: () => placeholderRef.current,
        queryClient,
        onSubmitRef,
        onAlternateSubmitRef,
        onEscapeRef,
        onEnterRef,
        onUploadFileRef,
        pasteAsFileThresholdRef,
        disableMentions,
        mentionMode,
        getMentionContextItems: () => mentionContextItemsRef.current,
        mentionHideGuests,
        mentionHideSquads,
        enableSlashCommands,
        slashCommandMode,
        disableSkills,
        skillPickerMode,
        getSlashSkills: () => slashSkillsRef.current,
        quickActionMenu: {
          getQuickActions: () => quickActionMenuRef.current?.getQuickActions?.() ?? [],
          getSkills: (editor) => quickActionMenuRef.current?.getSkills?.(editor) ?? [],
          subscribeQuickActions: (refresh) => {
            quickActionMenuListeners.current.add(refresh);
            return () => { quickActionMenuListeners.current.delete(refresh); };
          },
          getQuickActionContent: (id: string) =>
            quickActionMenuRef.current?.getQuickActionContent?.(id) ?? "",
        },
        resolveIssueIdentifierRef,
        collaboration,
      }),
    );
    const editorProps = useMemo<EditorProps>(
      () => ({
        handleDOMEvents: {
          click(_view, event) {
            const target = event.target as HTMLElement;
            // Skip links inside NodeView wrappers — they handle their own clicks
            if (isInNodeViewChrome(target)) return false;

            const link = target.closest("a");
            const href = link?.getAttribute("href");
            if (!href || isMentionHref(href)) return false;

            event.preventDefault();
            const modified = event.metaKey || event.ctrlKey || event.shiftKey;
            if (
              (desktopTabsRef.current || !modified) &&
              openAttachmentLinkRef.current(href)
            ) {
              return true;
            }
            openLink(
              href,
              workspaceSlugRef.current,
              appOriginRef.current,
              resolveClickIntent(event),
            );
            return true;
          },
          // Middle click never produces a `click` event. Route it through the
          // same path as a cmd-click (background tab) — on desktop the native
          // window-open request dead-ends against the shell's deny handler.
          auxclick(_view, event) {
            if (event.button !== 1) return false;
            const target = event.target as HTMLElement;
            if (isInNodeViewChrome(target)) return false;
            const href = target.closest("a")?.getAttribute("href");
            if (!href || isMentionHref(href)) return false;
            event.preventDefault();
            if (desktopTabsRef.current && openAttachmentLinkRef.current(href)) return true;
            openLink(
              href,
              workspaceSlugRef.current,
              appOriginRef.current,
              "background-tab",
            );
            return true;
          },
        },
        attributes: {
          class: cn("flex-1 rich-text-editor text-body outline-none", className),
          "data-mc": "content",
          ...(documentReadingMode ? { spellcheck: "false", tabindex: "0" } : {}),
          ...(ariaLabel ? { role: "textbox", "aria-label": ariaLabel, "aria-multiline": "true" } : {}),
        },
      }),
      // The handlers read everything else through refs.
      [className, ariaLabel, documentReadingMode],
    );

    const editor = useEditor({
      immediatelyRender: false,
      // Explicit for clarity — the real perf win is useEditorState in BubbleMenu.
      shouldRerenderOnTransaction: false,
      onCreate: ({ editor: ed }) => {
        // For large docs we mount empty (below) and parse in chunks here, so the
        // O(n²) marked tokenizer never sees the whole document at once.
        if (mountChunked) {
          const manager = (
            ed.storage as { markdown?: { manager?: MarkdownManagerLike } }
          ).markdown?.manager;
          if (manager) {
            ed.commands.setContent(
              parseMarkdownChunked(manager, initialContent),
              { emitUpdate: false },
            );
          } else {
            ed.commands.setContent(initialContent, {
              emitUpdate: false,
              contentType: "markdown",
            });
          }
        }
        // A markdown draft ending in an empty list item (e.g. `"1. \n\n"` left
        // after typing `1.`) parses into a caretless, schema-invalid item;
        // repair it so the mounted editor has a real cursor in the list.
        repairEmptyListItems(ed);
        // The watermark only gates emitting and syncing `value`, which a
        // shared document does without; serializing it here was a pass over
        // the whole document on every open.
        if (!collaboration) lastEmittedRef.current = normalizeEditorMarkdown(ed);
        if (focusOnReadyRef.current) {
          focusOnReadyRef.current = false;
          ed.commands.focus("end");
        }
      },
      content: mountChunked ? "" : initialContent,
      contentType: mountChunked
        ? undefined
        : initialMarkdown
          ? "markdown"
          : undefined,
      extensions,
      onUpdate: ({ editor: ed }) => {
        if (onUploadPlaceholdersChangeRef.current) {
          const uploadIds: string[] = [];
          ed.state.doc.descendants((node) => {
            if (node.attrs.uploading && typeof node.attrs.uploadId === "string") {
              uploadIds.push(node.attrs.uploadId);
            }
          });
          onUploadPlaceholdersChangeRef.current(uploadIds);
        }
        if (!onUpdateRef.current) return;
        pendingBaseRef.current = documentBaseRef.current;
        if (flushPendingOnUnmountRef.current) {
          pendingFlushRef.current = { editor: ed, doc: ed.state.doc };
        }
        if (debounceRef.current) clearTimeout(debounceRef.current);
        debounceRef.current = setTimeout(function emit() {
          // Selecting a candidate can take longer than the autosave delay.
          // Keep the dirty guard and original base until the IME commits.
          if (deferUpdateDuringComposition && !ed.isDestroyed && ed.view.composing) {
            debounceRef.current = setTimeout(emit, Math.max(debounceMs, 100));
            return;
          }
          debounceRef.current = undefined;
          pendingFlushRef.current = null;
          const base = pendingBaseRef.current ?? documentBaseRef.current;
          pendingBaseRef.current = null;
          const md = normalizeEditorMarkdown(ed);
          if (md === lastEmittedRef.current) return;
          lastEmittedRef.current = md;
          onUpdateRef.current?.(md, base);
        }, debounceMs);
      },
      onFocus: () => {
        caretPlacedRef.current = true;
      },
      onBlur: () => {
        onBlurRef.current?.();
      },
      editorProps,
    });

    const [readingEditor, setReadingEditor] = useState<Editor | null>(null);
    useLayoutEffect(() => {
      if (!editor || documentReadingMode === undefined) return;
      if (documentReadingMode && editor.options.editable) {
        editor.setEditable(false, false);
        // Close any active suggestion without emitting an update or saving.
        editor.view.dispatch(editor.state.tr);
        setReadingEditor(editor);
      } else if (!documentReadingMode && readingEditor === editor) {
        editor.setEditable(true, false);
        setReadingEditor(null);
      }
    }, [editor, documentReadingMode, readingEditor]);

    // Catalog queries can settle after the last keystroke. Refresh the active
    // popup without changing the document, selection or editor instance.
    useEffect(() => {
      quickActionMenuListeners.current.forEach((refresh) => refresh());
    }, [quickActionMenu]);

    // Signal hosts that the deferred editor instance now exists. Fired from a
    // passive effect (not `onCreate`) so it runs after the commit in which
    // <EditorContent> attached the editor DOM — callers can measure/focus it.
    const readyFiredRef = useRef(false);
    useEffect(() => {
      if (!editor || readyFiredRef.current) return;
      readyFiredRef.current = true;
      onReadyRef.current?.();
    }, [editor]);

    // Publish upload-queue transitions to the host so it can gate submit.
    //
    // Deliberately NOT derived from `onUpdate`: that path is debounced and
    // drops emissions whose markdown matches the last one — and a FAILED
    // upload removes its placeholder to leave byte-identical markdown (the
    // blob URL was stripped from it all along), so the un-gate would never
    // fire. Transactions carry the attr flip regardless of what serializes.
    useEffect(() => {
      if (!editor || !onUploadingChange) return;
      // Publish the current answer UNCONDITIONALLY on subscribe, then only on
      // flips. The host's state outlives any one editor instance — comment
      // edit unmounts the editor on cancel and mounts a fresh one on re-entry,
      // and chat swaps the editor by `key` when the agent changes. An editor
      // torn down mid-upload takes its pending node with it, so a host left
      // holding `uploading: true` has nothing left to un-gate it: skipping
      // this first emission because the new instance also reads "not
      // uploading" is exactly how submit gets wedged shut for good.
      //
      // `last` is per-subscription rather than a ref for the same reason: flip
      // tracking must not survive the instance it describes.
      let last = hasUploadingNode(editor);
      onUploadingChangeRef.current?.(last);
      const check = () => {
        if (editor.isDestroyed) return;
        const uploading = hasUploadingNode(editor);
        if (uploading === last) return;
        last = uploading;
        onUploadingChangeRef.current?.(uploading);
      };
      editor.on("transaction", check);
      return () => {
        editor.off("transaction", check);
      };
      // `onUploadingChange` is read for presence only; the ref carries the
      // live callback, so a host passing an inline arrow doesn't rebind.
      // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [editor, !!onUploadingChange]);

    // Cleanup on unmount. A pending debounced update is DROPPED by default,
    // not flushed — see the `flushPendingOnUnmount` prop doc for why. When the
    // owner opted in, emit the markdown cached at `onUpdate` time so a long
    // debounce can't swallow the last edit when the surrounding modal closes.
    // Closing the window or reloading never unmounts, so `pagehide` flushes too.
    useEffect(() => {
      const flushPending = () => {
        if (!debounceRef.current) return;
        clearTimeout(debounceRef.current);
        debounceRef.current = undefined;
        if (!flushPendingOnUnmountRef.current) return;
        const flush = pendingFlushRef.current;
        const base = pendingBaseRef.current ?? documentBaseRef.current;
        pendingFlushRef.current = null;
        pendingBaseRef.current = null;
        if (flush === null) return;
        const pending = normalizeEditorMarkdown(flush.editor, flush.doc);
        if (pending === lastEmittedRef.current) return;
        lastEmittedRef.current = pending;
        onUpdateRef.current?.(pending, base);
      };
      const onPageHide = () => {
        if (!flushPendingOnUnmountRef.current) return;
        // Unconfirmed IME text stays local, as it does for the timer. The timer
        // is left armed in case the back/forward cache restores the page.
        const ed = pendingFlushRef.current?.editor;
        if (deferUpdateDuringCompositionRef.current && ed && !ed.isDestroyed && ed.view.composing) return;
        flushPending();
      };
      window.addEventListener("pagehide", onPageHide);
      return () => {
        window.removeEventListener("pagehide", onPageHide);
        flushPending();
      };
    }, []);

    // Replace the live document with external markdown. Shared by the
    // synchronized `value` effect below and the imperative `adoptContent`, so
    // both land content identically — chunked parse for large docs, no
    // onUpdate echo, caret preserved. Callers own the decision to apply;
    // the guards live in the effect, not here.
    const applyExternalContent = useCallback(
      (markdown: string) => {
        if (!editor || editor.isDestroyed) return;
        documentBaseRef.current = normalizeMarkdown(markdown);
        const before = normalizeEditorMarkdown(editor);

        // A controlled host commonly echoes the exact Markdown this editor
        // just emitted. Recognize that acknowledgment before preprocessing:
        // preprocessing a half-typed token can change its meaning (for
        // example `dev.de` used to become a link during a debounce pause).
        if (normalizeMarkdown(markdown) === before) return;

        const incoming = markdown
          ? preprocessMarkdown(markdown, {
              cdnDomain: configStore.getState().cdnDomain,
            })
          : "";
        const incomingNormalized = normalizeMarkdown(incoming);
        // Normalized-equal short-circuit. Avoids a no-op transaction when the
        // preprocessed input serializes to the document already on screen.
        if (incomingNormalized === before) return;

        // `emitUpdate: false`. Tiptap v3's setContent defaults to
        // `emitUpdate: true`; without this we would re-trigger onUpdate →
        // server save → self-write loop.
        const { from, to } = editor.state.selection;
        // Same chunked path on WS-driven re-parse of a large description.
        const manager =
          incoming.length > MARKDOWN_CHUNK_THRESHOLD
            ? (editor.storage as { markdown?: { manager?: MarkdownManagerLike } })
                .markdown?.manager
            : undefined;
        if (manager) {
          editor.commands.setContent(parseMarkdownChunked(manager, incoming), {
            emitUpdate: false,
          });
        } else {
          editor.commands.setContent(incoming, {
            emitUpdate: false,
            contentType: "markdown",
          });
        }

        // An empty list item in the incoming markdown parses into a caretless,
        // schema-invalid node; repair it and let it own the caret. Otherwise clamp
        // the prior selection to the new doc size so the caret doesn't snap to
        // position 0 after ProseMirror replaces the document.
        if (!repairEmptyListItems(editor, { from, to })) {
          const docSize = editor.state.doc.content.size;
          editor.commands.setTextSelection({
            from: Math.min(from, docSize),
            to: Math.min(to, docSize),
          });
        }

        lastEmittedRef.current = normalizeEditorMarkdown(editor);
      },
      [editor],
    );

    // Sync explicit external `value` changes into the editor. `defaultValue`
    // is deliberately mount-only, matching React's normal uncontrolled-input
    // contract; drafts therefore cannot feed their own debounced writes back
    // into the live editor.
    // Tiptap v3 `useEditor` reads `content` only at mount (ueberdosis/tiptap#5831);
    // without this effect, a WS-driven description update keeps the editor
    // showing stale content until the issue is closed and reopened.
    useEffect(() => {
      if (!editor || editor.isDestroyed || value === undefined || collaboration) return;

      const previousValue = lastSyncedValueRef.current;
      lastSyncedValueRef.current = value;

      // The initial value was already parsed through useEditor's
      // `content` option (or in onCreate for the chunked path). Comparing that
      // source Markdown to Tiptap's canonical serialization can differ even
      // when they represent the same document, and used to cause an immediate
      // second full parse. Only later prop changes belong to this sync effect.
      if (value === previousValue) return;

      // Guard 0: never clobber an in-flight upload. An external `value`
      // change can arrive mid-upload — e.g. chat lazy-creates a session on the
      // first file upload, which flips `activeSessionId` → the draft key →
      // `value`. If we `setContent` over a document that still holds an
      // `uploading` image/fileCard node, that node is wiped and the upload's
      // finalize can no longer find it (the file vanishes, leaving an empty
      // `!file[name]()`). Like the dirty guards below, an uploading node is
      // local state that an external sync must not overwrite.
      //
      // NOTE: this (like every guard here) SKIPS the sync permanently for this
      // value — `lastSyncedValueRef` has already advanced, so the effect will
      // not re-run for it. A host that must still land this content once the
      // block clears has to say so explicitly, via `adoptContent`.
      if (hasUploadingNode(editor)) return;

      const current = normalizeEditorMarkdown(editor);
      // "Dirty" = user has local edits not yet flushed through the debounced
      // `onUpdate`. `lastEmittedRef` is advanced only after a debounce fire,
      // so a divergence means the editor holds unsaved bytes.
      const isDirty =
        lastEmittedRef.current !== null && current !== lastEmittedRef.current;

      // Guard 1: focused AND dirty — protect bytes the user is actively
      // typing. Focused-but-clean falls through: applying setContent is safe
      // (no user input to lose) and necessary, because onBlur has no replay
      // mechanism and a focused clean editor would otherwise drop this sync
      // permanently.
      if (editor.isFocused && isDirty) return;

      // Guard 2: unfocused-but-dirty — blur happened but the debounce window
      // (debounceMs, 1500ms for description) hasn't flushed yet. The pending
      // onUpdate will reach the server and the cache will reconcile; skipping
      // here avoids overwriting unsaved local edits.
      if (isDirty) return;

      applyExternalContent(value);
    }, [value, editor, applyExternalContent, collaboration]);

    // Sync external `placeholder` changes into the mounted editor.
    // The Placeholder extension is configured with a getter over `placeholderRef`
    // (see createEditorExtensions above), which the plugin re-invokes every time
    // it recomputes its decorations. Update the ref, then dispatch an empty
    // transaction to force that recompute — the placeholder refreshes without a
    // remount. Without this, it stays frozen at its mount value: switching
    // between an archived and an active chat session under the same agent (no
    // editor remount) leaves the input stuck on "This session is archived" even
    // though it is usable.
    useEffect(() => {
      if (placeholderRef.current === placeholderText) return;
      placeholderRef.current = placeholderText;
      if (!editor || editor.isDestroyed) return;
      // `docChanged` is false on an empty transaction, so onUpdate never fires
      // and no self-write loop is triggered.
      editor.view.dispatch(editor.state.tr);
    }, [editor, placeholderText]);

    useImperativeHandle(ref, () => ({
      // Intentionally NOT routed through `normalizeMarkdown` — see the "stays
      // untrimmed" safety net in content-editor.test.tsx. It used to also pass
      // through `stripBlobUrls`; that wrapper is gone because an in-flight
      // placeholder no longer serialises at all, which is strictly stronger
      // than scrubbing it back out afterwards.
      getMarkdown: () => editor?.getMarkdown() ?? "",
      clearContent: () => {
        if (!editor) return;
        editor.commands.clearContent();
        // Clearing maps the selection across the replace, and an
        // `AllSelection` (a send right after Cmd+A) maps onto itself. A
        // composer that refocuses after sending would then paint it over the
        // emptied line as a lone selected space, so park the caret at the
        // start (0 clamps to the first text position).
        editor.commands.setTextSelection(0);
      },
      focus: (position?: "end") => {
        if (editor) editor.commands.focus(position);
        // Editor not mounted yet — defer the focus to `onCreate`.
        else focusOnReadyRef.current = true;
      },
      focusAtCoords: (coords: { x: number; y: number }) => {
        if (!editor) {
          // Editor not mounted yet — degrade to the latched plain focus.
          focusOnReadyRef.current = true;
          return;
        }
        const pos = editor.view.posAtCoords({ left: coords.x, top: coords.y });
        if (pos) editor.commands.focus(pos.pos);
        else editor.commands.focus("end");
      },
      focusAtAnchor: (anchor: TextAnchor) => {
        if (!editor) {
          // Editor not mounted yet — degrade to the latched plain focus.
          focusOnReadyRef.current = true;
          return;
        }
        editor.commands.focus(posFromAnchor(editor.state.doc, anchor));
      },
      blur: () => {
        editor?.commands.blur();
      },
      collapseSelection: () => {
        if (!editor || editor.isDestroyed || editor.state.selection.empty) return;
        editor.commands.setTextSelection(editor.state.selection.to);
      },
      uploadFile: (file: File) => {
        if (!editor || !onUploadFileRef.current) return;
        const endPos = editor.state.doc.content.size;
        uploadAndInsertFile(editor, file, onUploadFileRef.current, endPos);
      },
      hasActiveUploads: () => (editor ? hasUploadingNode(editor) : false),
      insertUploadPlaceholder: (upload) => {
        if (!editor || editor.isDestroyed) return false;
        return insertUploadPlaceholder(editor, upload);
      },
      settleUploadPlaceholder: (uploadId, result) => {
        if (!editor || editor.isDestroyed) return false;
        return settleUploadNode(editor, uploadId, result);
      },
      insertMarkdownAtEnd: (markdown: string) => {
        if (!editor || editor.isDestroyed) return false;
        editor.commands.insertContentAt(editor.state.doc.content.size, markdown, {
          contentType: "markdown",
        });
        return true;
      },
      insertText: (text: string) => {
        if (!editor || editor.isDestroyed) return false;
        insertDictation(editor, text, caretPlacedRef.current);
        return true;
      },
      flushPendingUpdate: () => {
        // No armed timer = nothing typed since the last emit. The editor is
        // already clean, so the host has nothing to re-route.
        if (!debounceRef.current) return null;
        clearTimeout(debounceRef.current);
        debounceRef.current = undefined;
        pendingFlushRef.current = null;
        pendingBaseRef.current = null;
        if (!editor || editor.isDestroyed) return null;
        // Read the live document: unlike the unmount flush, the instance is
        // still alive here, so this is the freshest possible copy.
        const md = normalizeEditorMarkdown(editor);
        if (md === lastEmittedRef.current) return null;
        // Advance the emit watermark so the editor reads as clean — the host
        // is taking responsibility for these bytes, and the dirty guard must
        // now let the incoming synchronized value through.
        lastEmittedRef.current = md;
        return md;
      },
      adoptContent: (markdown: string) => applyExternalContent(markdown),
    }));

    // Link hover card — disabled when BubbleMenu is active (has selection)
    const wrapperRef = useRef<HTMLDivElement>(null);
    const selectionCreateIssueRef = useRef<(() => void) | null>(null);
    const handleCreateIssueFromSelection = useCallback(() => {
      selectionCreateIssueRef.current?.();
    }, []);
    const hoverDisabled = !editor?.state.selection.empty;
    const hover = useLinkHover(wrapperRef, hoverDisabled);

    const handleContainerMouseDown = (event: ReactMouseEvent<HTMLDivElement>) => {
      if (!editor) return;

      const target = event.target as HTMLElement;
      // React events bubble through portals: a press inside an overlay (the
      // attachment viewer) is not a press on the editor's empty area.
      if (!event.currentTarget.contains(target)) return;
      if (target.closest(".ProseMirror")) return;
      if (target.closest("a, button, input, textarea, [role='button'], [data-node-view-wrapper]")) return;

      event.preventDefault();
      editor.commands.focus("end");
    };

    if (!editor) return null;

    const bubbleMenu = showBubbleMenu && !documentReadingMode && (
      <EditorBubbleMenu
        editor={editor}
        currentIssueId={currentIssueId}
        selectionAction={selectionAction}
        onCreateIssueFromSelection={docIssueCreate ? handleCreateIssueFromSelection : undefined}
      />
    );

    return (
      <AttachmentDownloadProvider attachments={providerAttachments} loading={attachmentsLoading}>
        <div
          ref={wrapperRef}
          className="relative flex min-w-0 flex-1 min-h-full flex-col"
          onMouseDown={documentReadingMode ? undefined : handleContainerMouseDown}
          onCopyCapture={documentReadingMode ? (event) => event.stopPropagation() : undefined}
          onDropCapture={documentReadingMode ? (event) => event.preventDefault() : undefined}
        >
          <DocumentReadingMode.Provider value={readingEditor !== null}>
            <EditorContent className="flex flex-1 flex-col" editor={editor} />
          </DocumentReadingMode.Provider>
          {showBlockHandles && !documentReadingMode && (
            <BlockHandle editor={editor} containerRef={wrapperRef} />
          )}
          {docIssueCreate && !documentReadingMode && editor && (
            <DocInlineIssueCreate
              editor={editor}
              containerRef={wrapperRef}
              sourceDoc={docIssueCreate}
              selectionTriggerRef={selectionCreateIssueRef}
            />
          )}
          {bubbleMenuContainer === undefined
            ? bubbleMenu
            : bubbleMenuContainer && createPortal(bubbleMenu, bubbleMenuContainer)}
          <LinkHoverCard {...hover} />
          {attachmentLink.modal}
        </div>
      </AttachmentDownloadProvider>
    );
  },
);

export { ContentEditor, type ContentEditorProps, type ContentEditorRef };
