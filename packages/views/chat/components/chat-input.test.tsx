import { cloneElement, forwardRef, useEffect, useRef, useImperativeHandle } from "react";
import { afterEach, beforeEach, describe, it, expect, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render, screen, fireEvent, waitFor } from "@testing-library/react";
import { ApiError } from "@multica/core/api/errors";
import { docDetailOptions } from "@multica/core/docs";
import { I18nProvider } from "@multica/core/i18n/react";
import { useCommentComposerStore } from "@multica/core/issues/stores";
import {
  configureShortcutPlatform,
  createShortcutChord,
  useShortcutStore,
} from "@multica/core/shortcuts";
import type { UploadResult } from "@multica/core/hooks/use-file-upload";
import type { DraftUpload } from "@multica/core/drafts";
import enCommon from "../../locales/en/common.json";
import enChat from "../../locales/en/chat.json";
import enEditor from "../../locales/en/editor.json";
import enIssues from "../../locales/en/issues.json";

// Uploads flow through the module-level coordinator, which calls
// `api.uploadFile(file, ctx, signal)` (MUL-5181 L2). Tests drive uploads by
// mocking that call; it resolves a server Attachment row (makeUpload's extra
// link/markdownLink fields are ignored by the engine, which re-derives them).
const mockApiUploadFile = vi.hoisted(() => vi.fn());
const mockToastInfo = vi.hoisted(() => vi.fn());
const workspaceScope = vi.hoisted(() => ({ current: "ws-1" }));
vi.mock("@multica/core/platform", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/platform")>()),
  getCurrentWsId: () => workspaceScope.current,
}));
const voiceOptions = vi.hoisted(() => ({ last: null as { scope?: string; hidden?: boolean } | null }));

vi.mock("../../voice/use-composer-voice", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../voice/use-composer-voice")>();
  return {
    ...actual,
    useComposerVoice: (options: Parameters<typeof actual.useComposerVoice>[0]) => {
      voiceOptions.last = options;
      return actual.useComposerVoice(options);
    },
  };
});
vi.mock("sonner", () => ({
  toast: Object.assign(vi.fn(), { info: mockToastInfo, error: vi.fn(), success: vi.fn() }),
}));
// Observability for the write-back insert path: a settle whose mount died
// delivers into the live editor through this method.
const insertMarkdownSpy = vi.hoisted(() => vi.fn());

// The real handle mints an id when it inserts the placeholder and hands it to
// the uploader, which adopts it as the draft `clientUploadId`. Mocks must do
// the same or the two records drift apart only in tests.
let mockUploadIdSeq = 0;

vi.mock("@multica/core/api", () => ({
  api: { uploadFile: mockApiUploadFile },
}));

function makeUpload(overrides: Partial<UploadResult> & { id: string; link: string; filename: string }): UploadResult {
  return {
    workspace_id: "ws-1",
    issue_id: null,
    comment_id: null,
    chat_session_id: null,
    chat_message_id: null,
    uploader_type: "member",
    uploader_id: "user-1",
    url: overrides.link,
    download_url: overrides.link,
    markdown_url: overrides.link,
    content_type: "image/png",
    size_bytes: 1,
    created_at: new Date(0).toISOString(),
    // markdownLink defaults to the same value as `link` so legacy
    // tests assert the previous URL shape unless they pass an
    // explicit override. Real callers always set it to the stable
    // /api/attachments/<id>/download path via useFileUpload.
    markdownLink: overrides.link,
    ...overrides,
  };
}

const TEST_RESOURCES = { en: { common: enCommon, chat: enChat, editor: enEditor, issues: enIssues } };

// Track drop-zone callbacks so the test can simulate a real drop.
const dropHandlers = vi.hoisted(() => ({
  onDrop: null as null | ((files: File[]) => void),
}));
const editorProps = vi.hoisted(() => ({
  last: null as null | Record<string, unknown>,
}));
// Records imperative editor calls so tests can assert whether a commit
// scrubbed the editor (clearEditor) or left it intact (fire-and-forget).
const editorState = vi.hoisted(() => ({
  cleared: 0,
  blurred: 0,
  focused: 0,
  focusedAt: [] as (string | undefined)[],
  adopted: [] as string[],
}));

vi.mock("../../editor", async () => ({
  // Real submit gate (pure React) driven by the mock editor's
  // `hasActiveUploads` / `onUploadingChange`.
  ...(await vi.importActual<typeof import("../../editor/use-upload-gate")>(
    "../../editor/use-upload-gate",
  )),
  // Real await-then-render submit contract (pure React) — it only imports
  // types from ContentEditor / the upload gate, so it pulls in no Tiptap tree.
  ...(await vi.importActual<typeof import("../../editor/use-composer-submit")>(
    "../../editor/use-composer-submit",
  )),
  useFileDropZone: ({ onDrop }: { onDrop: (files: File[]) => void }) => {
    dropHandlers.onDrop = onDrop;
    return { isDragOver: false, dropZoneProps: { "data-testid": "drop-zone" } };
  },
  FileDropOverlay: () => null,
  ContentEditor: forwardRef(function MockContentEditor(
    props: {
      defaultValue?: string;
      value?: string;
      onUpdate?: (md: string) => void;
      placeholder?: string;
      onUploadFile?: (file: File, uploadId: string) => Promise<UploadResult | null>;
      onUploadingChange?: (uploading: boolean) => void;
      mentionMode?: string;
      mentionContextItems?: unknown[];
    },
    ref: React.Ref<unknown>,
  ) {
    const {
      defaultValue,
      value,
      onUpdate,
      placeholder,
      onUploadFile,
      onUploadingChange,
    } = props;
    editorProps.last = props as unknown as Record<string, unknown>;
    const valueRef = useRef<string>(value ?? defaultValue ?? "");
    const uploadingRef = useRef(0);
    useEffect(() => {
      if (value !== undefined) valueRef.current = value;
    }, [value]);
    useImperativeHandle(ref, () => ({
      getMarkdown: () => valueRef.current,
      clearContent: () => {
        editorState.cleared += 1;
        valueRef.current = "";
      },
      blur: () => {
        editorState.blurred += 1;
      },
      focus: (position?: string) => {
        editorState.focused += 1;
        editorState.focusedAt.push(position);
      },
      uploadFile: async (file: File) => {
        uploadingRef.current += 1;
        // Mirror the real editor: the pending node lands before the await, and
        // the host learns about it through onUploadingChange, not by polling.
        if (uploadingRef.current === 1) onUploadingChange?.(true);
        try {
          const result = await onUploadFile?.(file, `mock-upload-${++mockUploadIdSeq}`);
          if (result) {
            // Mirror the real editor (uploadAndInsertFile in
            // packages/views/editor/extensions/file-upload.ts): the
            // markdown body captures `markdownLink` (the stable
            // /api/attachments/<id>/download URL) when the upload
            // returned one, falling back to `link` for the
            // no-workspace avatar branch. The chat input's
            // uploadMapRef must use the same value as its key —
            // pinning that contract is the regression below.
            const persistedURL = result.markdownLink || result.link;
            valueRef.current = `${valueRef.current}![](${persistedURL})`.trim();
            onUpdate?.(valueRef.current);
          }
        } finally {
          uploadingRef.current = Math.max(0, uploadingRef.current - 1);
          if (uploadingRef.current === 0) onUploadingChange?.(false);
        }
      },
      hasActiveUploads: () => uploadingRef.current > 0,
      // Placeholder rebuild contract: the real handle draws a card for an
      // upload the document is not showing and reports whether it landed.
      // Mocks track ids only — no document to draw into.
      insertUploadPlaceholder: () => true,
      settleUploadPlaceholder: () => false,
      insertMarkdownAtEnd: (md: string) => {
        insertMarkdownSpy(md);
        valueRef.current = `${valueRef.current}\n\n${md}`.trim();
        onUpdate?.(valueRef.current);
        return true;
      },
      // This mock emits onUpdate synchronously, so a pending debounced update
      // never exists and there is nothing to hand back. The real debounce (and
      // the draft-switch flush that depends on it) is covered against the real
      // ContentEditor in chat-input-draft-isolation.test.tsx.
      flushPendingUpdate: () => null,
      // Same file: the upload-pinned adopt path needs the real Guard 0, which
      // this mock has no concept of. Kept so the ref honours the full contract.
      adoptContent: (markdown: string) => {
        editorState.adopted.push(markdown);
        valueRef.current = markdown;
      },
    }));
    return (
      <textarea
        data-testid="editor"
        defaultValue={value ?? defaultValue}
        placeholder={placeholder}
        onChange={(e) => {
          valueRef.current = e.target.value;
          onUpdate?.(e.target.value);
        }}
      />
    );
  }),
}));

vi.mock("../../projects/components/project-picker", () => ({
  ProjectPicker: ({
    projectId,
    onUpdate,
    triggerRender,
    disabled,
  }: {
    projectId: string;
    onUpdate: (updates: { project_id: string | null }) => void;
    triggerRender: React.ReactElement<{
      onClick?: () => void;
      children?: React.ReactNode;
      "data-project-picker-disabled"?: string;
    }>;
    disabled?: boolean;
  }) =>
    // Surface the `disabled` prop ChatInput passes so a test can assert the
    // shared picker (and thus its keyboard clear control) is locked mid-send.
    // The real keyboard-inertness of that control is covered against the real
    // ProjectPicker in project-picker.test.tsx.
    cloneElement(triggerRender, {
      onClick: () => onUpdate({ project_id: null }),
      children: projectId,
      "data-project-picker-disabled": disabled ? "true" : "false",
    }),
}));

// Mock chat store with an in-memory implementation that supports both
// (selector) calls and getState(). Draft attachments hold coordinator-owned
// DraftUpload entries (MUL-5181 L2).
vi.mock("@multica/core/chat", () => {
  const state = {
    activeSessionId: null as string | null,
    selectedAgentId: "agent-1",
    inputDrafts: {} as Record<string, string>,
    inputDraftAttachments: {} as Record<string, unknown[]>,
    setInputDraft: vi.fn(),
    appendToInputDraft: vi.fn(),
    setInputDraftAttachments: vi.fn(),
    addInputDraftAttachment: vi.fn(),
    addInputDraftUpload: vi.fn(),
    settleInputDraftUpload: vi.fn(),
    failInputDraftUpload: vi.fn(),
    removeInputDraftUpload: vi.fn(),
    clearInputDraft: vi.fn(),
  };
  const noRecentContexts: never[] = [];
  return {
    DRAFT_NEW_SESSION: "__draft_new__",
    useRecentContextStore: () => noRecentContexts,
    selectRecentContexts: () => () => noRecentContexts,
    useChatStore: Object.assign(
      (selector?: (s: typeof state) => unknown) =>
        selector ? selector(state) : state,
      { getState: () => state },
    ),
  };
});

import { ChatInput } from "./chat-input";
import { useChatContextItems } from "./use-chat-context-items";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { useChatStore } from "@multica/core/chat";
import { useCommentDraftStore } from "@multica/core/issues/stores";
import { composeAnnotatedReply } from "@multica/core/drafts/reply-annotation";

type ChatInputOnSend = React.ComponentProps<typeof ChatInput>["onSend"];
type ChatInputCommit = Parameters<ChatInputOnSend>[2];

beforeEach(() => {
  workspaceScope.current = "ws-1";
  dropHandlers.onDrop = null;
  editorProps.last = null;
  editorState.cleared = 0;
  editorState.blurred = 0;
  editorState.focused = 0;
  editorState.focusedAt = [];
  editorState.adopted = [];
  const state = useChatStore.getState() as unknown as {
    activeSessionId: string | null;
    selectedAgentId: string;
    inputDrafts: Record<string, string>;
    setInputDraft: ReturnType<typeof vi.fn>;
    appendToInputDraft: ReturnType<typeof vi.fn>;
    clearInputDraft: ReturnType<typeof vi.fn>;
    inputDraftAttachments: Record<string, DraftUpload[]>;
    setInputDraftAttachments: ReturnType<typeof vi.fn>;
    addInputDraftAttachment: ReturnType<typeof vi.fn>;
    addInputDraftUpload: ReturnType<typeof vi.fn>;
    settleInputDraftUpload: ReturnType<typeof vi.fn>;
    failInputDraftUpload: ReturnType<typeof vi.fn>;
    removeInputDraftUpload: ReturnType<typeof vi.fn>;
  };
  state.activeSessionId = null;
  state.selectedAgentId = "agent-1";
  state.inputDrafts = {};
  state.inputDraftAttachments = {};
  state.setInputDraft.mockClear();
  state.setInputDraft.mockImplementation((key: string, value: string) => {
    state.inputDrafts[key] = value;
  });
  state.appendToInputDraft.mockClear();
  // Mirrors the real store: trailing whitespace trimmed before the separator.
  state.appendToInputDraft.mockImplementation((key: string, markdown: string) => {
    const existing = state.inputDrafts[key] ?? "";
    state.inputDrafts[key] = existing.trim()
      ? `${existing.replace(/\s+$/, "")}\n\n${markdown}`
      : markdown;
  });
  state.setInputDraftAttachments.mockClear();
  state.setInputDraftAttachments.mockImplementation((key: string, uploads: DraftUpload[]) => {
    if (uploads.length > 0) state.inputDraftAttachments[key] = uploads;
    else delete state.inputDraftAttachments[key];
  });
  state.addInputDraftAttachment.mockClear();
  state.addInputDraftAttachment.mockImplementation((key: string, attachment: UploadResult) => {
    const existing = state.inputDraftAttachments[key] ?? [];
    state.inputDraftAttachments[key] = [
      ...existing,
      {
        clientUploadId: attachment.id,
        status: "uploaded",
        filename: attachment.filename,
        size: attachment.size_bytes,
        attachment,
      } as DraftUpload,
    ];
  });
  state.addInputDraftUpload.mockClear();
  state.addInputDraftUpload.mockImplementation((key: string, upload: DraftUpload) => {
    const existing = state.inputDraftAttachments[key] ?? [];
    if (existing.some((u) => u.clientUploadId === upload.clientUploadId)) return;
    state.inputDraftAttachments[key] = [...existing, upload];
  });
  state.settleInputDraftUpload.mockClear();
  state.settleInputDraftUpload.mockImplementation(
    (key: string, clientUploadId: string, attachment: UploadResult) => {
      const existing = state.inputDraftAttachments[key] ?? [];
      state.inputDraftAttachments[key] = existing.map((u) =>
        u.clientUploadId === clientUploadId
          ? ({
              clientUploadId,
              status: "uploaded",
              filename: attachment.filename,
              size: attachment.size_bytes,
              attachment,
            } as DraftUpload)
          : u,
      );
    },
  );
  state.failInputDraftUpload.mockClear();
  state.failInputDraftUpload.mockImplementation(
    (key: string, clientUploadId: string, error?: string) => {
      const existing = state.inputDraftAttachments[key] ?? [];
      state.inputDraftAttachments[key] = existing.map((u) =>
        u.clientUploadId === clientUploadId
          ? ({ ...u, status: "failed", error } as DraftUpload)
          : u,
      );
    },
  );
  state.removeInputDraftUpload.mockClear();
  state.removeInputDraftUpload.mockImplementation((key: string, clientUploadId: string) => {
    const remaining = (state.inputDraftAttachments[key] ?? []).filter(
      (u) => u.clientUploadId !== clientUploadId,
    );
    if (remaining.length > 0) state.inputDraftAttachments[key] = remaining;
    else delete state.inputDraftAttachments[key];
  });
  state.clearInputDraft.mockClear();
  state.clearInputDraft.mockImplementation((key: string) => {
    delete state.inputDrafts[key];
    delete state.inputDraftAttachments[key];
  });
  mockApiUploadFile.mockReset();
  mockToastInfo.mockClear();
  useCommentComposerStore.setState({ runningAgentReply: "steer" });
  mockApiUploadFile.mockImplementation(async () =>
    makeUpload({ id: "att-1", link: "https://cdn.example/att-1.png", filename: "img.png" }),
  );
  insertMarkdownSpy.mockReset();
});

function renderInput(props: Partial<React.ComponentProps<typeof ChatInput>> = {}) {
  const onSend = props.onSend ?? vi.fn();
  const view = render(
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      <ChatInput onSend={onSend} uploadEnabled agentName="Multica" {...props} />
    </I18nProvider>,
  );
  return { onSend, ...view };
}

function element(props: Partial<React.ComponentProps<typeof ChatInput>>) {
  return (
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      <ChatInput onSend={vi.fn()} uploadEnabled agentName="Multica" {...props} />
    </I18nProvider>
  );
}

it("exposes the editor area and the add menu separately from submit", () => {
  const { container } = renderInput();
  const composer = container.querySelector('[data-mc="chat-input"]')!;
  const add = composer.querySelector<HTMLButtonElement>('[data-mc="chat-add"]');
  expect(add).toHaveAttribute("aria-haspopup", "menu");
  const editor = composer.querySelector('[data-mc="chat-input-editor"]');
  expect(editor).toBeInTheDocument();
  expect(editor).not.toContainElement(add);
});

it("keeps the `/` menu off while handing the caller's skills to the `$` picker", () => {
  const skills = [{ id: "s1", name: "review-patch", description: "" }];
  renderInput({ slashSkills: skills });
  expect(editorProps.last?.enableSlashCommands).toBeUndefined();
  expect(editorProps.last?.slashCommandMode).toBeUndefined();
  expect(editorProps.last?.disableSkills).toBe(false);
  expect(editorProps.last?.skillPickerMode).toBe("execute");
  expect(editorProps.last?.slashSkills).toBe(skills);
});

it("disables both `/` and `$` pickers when the caller passes no skills (Agent Builder)", () => {
  renderInput({ draftKeyOverride: "agent-builder:builder-session" });
  expect(editorProps.last?.enableSlashCommands).toBeUndefined();
  expect(editorProps.last?.slashCommandMode).toBeUndefined();
  expect(editorProps.last?.disableSkills).toBe(true);
});

describe("ChatInput annotations", () => {
  const key = "chat:session-1" as const;
  const annotation = {
    id: "ann-1", sourceCommentId: "msg-1", sourceActorName: "Multica",
    quote: "Use the cache.", note: "Why not the DB?", start: 0, prefix: "", suffix: "",
  };
  const slot = { draftKey: key, composer: undefined, editAnnotation: () => true };
  function lastButton() {
    const buttons = screen.getAllByRole("button");
    return buttons[buttons.length - 1]!;
  }

  beforeEach(() => {
    (useChatStore.getState() as unknown as { activeSessionId: string | null }).activeSessionId = "session-1";
    useCommentDraftStore.setState({ drafts: {} });
    useCommentDraftStore.getState().addAnnotation(key, annotation);
  });

  it("sends saved annotations on their own, then drops the sent ones", async () => {
    const onSend = vi.fn<ChatInputOnSend>((_content, _ids, commitInput) => {
      commitInput();
      return true;
    });
    renderInput({ onSend, annotations: slot });

    expect(screen.getByRole("button", { name: "1 annotation" })).toBeInTheDocument();
    await waitFor(() => expect(lastButton()).not.toBeDisabled());
    fireEvent.click(lastButton());

    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    expect(onSend.mock.calls[0]![0]).toBe(composeAnnotatedReply("", [annotation]));
    expect(useCommentDraftStore.getState().getAnnotations(key)).toEqual([]);
    expect(screen.queryByRole("button", { name: "1 annotation" })).not.toBeInTheDocument();
  });

  it("quotes annotations ahead of the typed text and keeps them when the send is rejected", async () => {
    const onSend = vi.fn<ChatInputOnSend>(() => false);
    renderInput({ onSend, annotations: slot });

    fireEvent.change(screen.getByTestId("editor"), { target: { value: "Also check retries" } });
    fireEvent.click(lastButton());

    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    const sent = onSend.mock.calls[0]![0];
    expect(sent).toBe(composeAnnotatedReply("Also check retries", [annotation]));
    expect(sent.startsWith("> Use the cache")).toBe(true);
    expect(useCommentDraftStore.getState().getAnnotations(key)).toHaveLength(1);
  });

  it("restores full text and annotations on rejected send under optimisticClear without duplicating quotes", async () => {
    let attempt = 0;
    const onSend = vi.fn<ChatInputOnSend>(() => {
      attempt += 1;
      return attempt > 1;
    });
    renderInput({ onSend, annotations: slot, optimisticClear: true });

    fireEvent.change(screen.getByTestId("editor"), { target: { value: "Also check retries" } });
    fireEvent.click(lastButton());

    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    // Full snapshot restored cleanly: raw draft text + structured annotation.
    await waitFor(() =>
      expect(useCommentDraftStore.getState().getAnnotations(key)).toHaveLength(1),
    );
    expect(useChatStore.getState().inputDrafts["session-1"]).toBe("Also check retries");
    expect(editorState.adopted).toContain("Also check retries");

    // Retrying sends the exact composed annotated reply once without doubling quotes.
    fireEvent.click(lastButton());
    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(2));
    expect(onSend.mock.calls[1]![0]).toBe(
      composeAnnotatedReply("Also check retries", [annotation]),
    );
  });

  it("restores annotation-only draft under optimisticClear without flattening quote into editor text", async () => {
    const onSend = vi.fn<ChatInputOnSend>(() => false);
    renderInput({ onSend, annotations: slot, optimisticClear: true });

    await waitFor(() => expect(lastButton()).not.toBeDisabled());
    fireEvent.click(lastButton());

    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    await waitFor(() =>
      expect(useCommentDraftStore.getState().getAnnotations(key)).toHaveLength(1),
    );
    expect(useChatStore.getState().inputDrafts["session-1"] ?? "").toBe("");
    expect(editorState.adopted).toEqual([]);
  });

  it("protects a newly typed draft when an optimisticClear send with annotations rejects", async () => {
    let rejectSend!: (accepted: boolean) => void;
    const onSend = vi.fn<ChatInputOnSend>(
      () => new Promise<boolean>((resolve) => { rejectSend = resolve; }),
    );
    renderInput({ onSend, annotations: slot, optimisticClear: true });

    fireEvent.change(screen.getByTestId("editor"), { target: { value: "Old message" } });
    fireEvent.click(lastButton());
    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    expect(useChatStore.getState().inputDrafts["session-1"]).toBeUndefined();

    // User immediately begins typing a brand-new draft before the failed send settles.
    fireEvent.change(screen.getByTestId("editor"), { target: { value: "Fresh draft" } });

    await act(async () => {
      rejectSend(false);
    });

    expect(useChatStore.getState().inputDrafts["session-1"]).toBe("Fresh draft");
    expect(useCommentDraftStore.getState().getAnnotations(key)).toEqual([]);
    expect(editorState.adopted).toEqual([]);
  });

  it("restores draft on Stop before server dispatch, and skips local rollback when owner suppresses it", async () => {
    // Case 1: Stop clicked while send has not reached server (no suppressLocalRollback).
    useCommentDraftStore.setState({ drafts: {} });
    let resolveFirst!: (accepted: boolean) => void;
    const onSendFirst = vi.fn<ChatInputOnSend>(
      () => new Promise<boolean>((resolve) => { resolveFirst = resolve; }),
    );
    const onStop = vi.fn();
    const firstRender = renderInput({
      onSend: onSendFirst,
      onStop,
      canStopSubmitting: false,
      optimisticClear: true,
    });

    fireEvent.change(screen.getByTestId("editor"), { target: { value: "Unsent first turn" } });
    fireEvent.click(lastButton());
    await waitFor(() => expect(onSendFirst).toHaveBeenCalledTimes(1));
    expect(useChatStore.getState().inputDrafts["session-1"]).toBeUndefined();

    // Once the send is in flight, controller enables canStopSubmitting so Stop is clickable.
    firstRender.rerender(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <ChatInput
          onSend={onSendFirst}
          onStop={onStop}
          canStopSubmitting
          optimisticClear
        />
      </I18nProvider>,
    );

    // Click Stop button while in-flight -> resolves false without suppressLocalRollback.
    fireEvent.click(screen.getByRole("button", { name: enChat.input.stop_tooltip }));
    expect(onStop).toHaveBeenCalledTimes(1);

    await act(async () => {
      resolveFirst(false);
    });
    await waitFor(() =>
      expect(useChatStore.getState().inputDrafts["session-1"]).toBe("Unsent first turn"),
    );
    expect(editorState.adopted).toContain("Unsent first turn");
    firstRender.unmount();

    // Case 2: Server cancel/restore owns rollback (suppressLocalRollback: true) — same for Stop button and Esc.
    editorState.adopted.length = 0;
    let resolveSecond!: (accepted: boolean) => void;
    const onSendSecond = vi.fn<ChatInputOnSend>(
      (_content, _ids, commitInput) =>
        new Promise<boolean>((resolve) => {
          resolveSecond = (accepted) => {
            commitInput({ suppressLocalRollback: true });
            resolve(accepted);
          };
        }),
    );
    renderInput({
      onSend: onSendSecond,
      onStop,
      canStopSubmitting: false,
      optimisticClear: true,
    });

    fireEvent.change(screen.getByTestId("editor"), { target: { value: "Server owned stop" } });
    fireEvent.click(lastButton());
    await waitFor(() => expect(onSendSecond).toHaveBeenCalledTimes(1));
    expect(useChatStore.getState().inputDrafts["session-1"]).toBeUndefined();

    await act(async () => {
      resolveSecond(false);
    });
    expect(useChatStore.getState().inputDrafts["session-1"]).toBeUndefined();
    expect(editorState.adopted).toEqual([]);
  });

  it("leaves sends untouched without an annotation slot", async () => {
    const onSend = vi.fn<ChatInputOnSend>(() => true);
    renderInput({ onSend });

    fireEvent.change(screen.getByTestId("editor"), { target: { value: "plain" } });
    fireEvent.click(lastButton());

    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    expect(onSend.mock.calls[0]![0]).toBe("plain");
    expect(useCommentDraftStore.getState().getAnnotations(key)).toHaveLength(1);
  });
});

// MUL-4864: an uncreated chat has ONE draft per workspace. `selectedAgentId`
// picks where the first send goes; it does not own the draft. Switching agent
// mid-compose must therefore change nothing the user can see.
describe("ChatInput new-chat draft identity", () => {
  function switchAgentTo(agentId: string, rerender: (ui: React.ReactElement) => void) {
    const state = useChatStore.getState() as unknown as { selectedAgentId: string };
    state.selectedAgentId = agentId;
    // The mock store is not reactive; a real store switch re-renders the tree.
    rerender(element({ agentName: agentId }));
  }

  it("writes to the single new-chat slot regardless of the selected agent", () => {
    const { rerender } = render(element({ agentName: "agent-1" }));

    fireEvent.change(screen.getByTestId("editor"), { target: { value: "half a thought" } });
    switchAgentTo("agent-2", rerender);
    fireEvent.change(screen.getByTestId("editor"), { target: { value: "half a thought, finished" } });

    const state = useChatStore.getState() as unknown as { inputDrafts: Record<string, string> };
    // One slot, not one per agent — the hidden multi-draft state is gone.
    expect(Object.keys(state.inputDrafts)).toEqual(["__draft_new__"]);
    expect(state.inputDrafts["__draft_new__"]).toBe("half a thought, finished");
  });

  it("keeps the live editor instance across an agent switch", () => {
    const { rerender } = render(element({ agentName: "agent-1" }));
    const before = screen.getByTestId("editor");

    switchAgentTo("agent-2", rerender);

    // Identity, not just content: a remount would silently drop whatever the
    // 100ms draft debounce had not yet persisted — the last thing typed.
    expect(screen.getByTestId("editor")).toBe(before);
  });

  it("keeps text the draft debounce has not persisted yet across an agent switch", () => {
    const { rerender } = render(element({ agentName: "agent-1" }));
    // The uncontrolled textarea models the live editor document: text lives in
    // the instance, and only a remount can lose it.
    const editor = screen.getByTestId("editor") as HTMLTextAreaElement;
    fireEvent.change(editor, { target: { value: "unsaved words" } });

    switchAgentTo("agent-2", rerender);

    expect((screen.getByTestId("editor") as HTMLTextAreaElement).value).toBe("unsaved words");
  });

  it("keeps staged attachments across an agent switch", async () => {
    mockApiUploadFile.mockImplementation(async () =>
      makeUpload({ id: "att-kept", link: "/api/attachments/att-kept/download", filename: "a.png" }),
    );
    const { rerender } = render(element({ agentName: "agent-1" }));

    await act(async () => {
      dropHandlers.onDrop?.([new File(["x"], "a.png", { type: "image/png" })]);
      await Promise.resolve();
    });
    switchAgentTo("agent-2", rerender);

    const state = useChatStore.getState() as unknown as {
      inputDraftAttachments: Record<string, DraftUpload[]>;
    };
    // Body and attachments share one attribution rule, so the files follow the
    // text across the switch instead of stranding in the old agent's slot.
    expect(
      state.inputDraftAttachments["__draft_new__"]?.map((u) =>
        u.status === "uploaded" ? u.attachment.id : u.status,
      ),
    ).toEqual(["att-kept"]);
    expect(Object.keys(state.inputDraftAttachments)).toEqual(["__draft_new__"]);
  });

  it("still gives each created session its own draft slot", () => {
    const state = useChatStore.getState() as unknown as {
      activeSessionId: string | null;
      inputDrafts: Record<string, string>;
    };
    state.activeSessionId = "session-a";
    const { rerender } = render(element({ agentName: "agent-1" }));
    fireEvent.change(screen.getByTestId("editor"), { target: { value: "for A" } });

    state.activeSessionId = "session-b";
    rerender(element({ agentName: "agent-1" }));
    fireEvent.change(screen.getByTestId("editor"), { target: { value: "for B" } });

    // Real sessions stay isolated — unifying the NEW-chat draft must not bleed
    // one conversation's context into another.
    expect(state.inputDrafts).toEqual({ "session-a": "for A", "session-b": "for B" });
  });
});

// The editor is shared across sessions and agents, so voice input is scoped to
// what the composer is writing to: changing it cancels dictation in flight.
describe("ChatInput voice scope", () => {
  const state = () =>
    useChatStore.getState() as unknown as { activeSessionId: string | null; selectedAgentId: string };

  it("changes when the conversation or the agent changes", () => {
    state().activeSessionId = "session-a";
    const { rerender } = render(element({}));
    expect(voiceOptions.last?.scope).toBe("session-a:agent-1");

    state().activeSessionId = "session-b";
    rerender(element({}));
    expect(voiceOptions.last?.scope).toBe("session-b:agent-1");

    state().activeSessionId = null;
    rerender(element({}));
    expect(voiceOptions.last?.scope).toBe("__draft_new__:agent-1");

    state().selectedAgentId = "agent-2";
    rerender(element({}));
    expect(voiceOptions.last?.scope).toBe("__draft_new__:agent-2");
  });

  it("uses an embedded surface's own draft key", () => {
    render(element({ draftKeyOverride: "builder:agent-9" }));
    expect(voiceOptions.last?.scope).toBe("builder:agent-9");
  });

  it("passes hidden through so a closed window stops listening", () => {
    const { rerender } = render(element({}));
    expect(voiceOptions.last?.hidden).toBe(false);
    rerender(element({ hidden: true }));
    expect(voiceOptions.last?.hidden).toBe(true);
  });
});

describe("ChatInput focusRequest", () => {
  it("focuses the editor when focusRequest becomes a non-zero value (new chat)", () => {
    const { rerender } = render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <ChatInput onSend={vi.fn()} agentName="Multica" focusRequest={0} />
      </I18nProvider>,
    );
    // The inert initial value must not steal focus (e.g. a plain deep-link open).
    expect(editorState.focused).toBe(0);

    // Starting a new chat bumps the nonce — the compose box grabs focus.
    rerender(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <ChatInput onSend={vi.fn()} agentName="Multica" focusRequest={1} />
      </I18nProvider>,
    );
    expect(editorState.focused).toBe(1);

    // Each subsequent new chat re-focuses.
    rerender(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <ChatInput onSend={vi.fn()} agentName="Multica" focusRequest={2} />
      </I18nProvider>,
    );
    expect(editorState.focused).toBe(2);
  });

  it("does not focus on mount when focusRequest is undefined or 0", () => {
    renderInput();
    expect(editorState.focused).toBe(0);
  });

  it("reports each handled request, including one it mounts with", () => {
    // The Chat page mounts its composer in the same commit as a switch on a
    // narrow screen; that request still lands, and is reported so the page can
    // stop passing it to a later composer.
    const onFocusRequestApplied = vi.fn();
    const { rerender } = renderInput({ focusRequest: 3, onFocusRequestApplied });
    expect(editorState.focused).toBe(1);
    expect(onFocusRequestApplied).toHaveBeenLastCalledWith(3);

    rerender(element({ focusRequest: 0, onFocusRequestApplied }));
    expect(editorState.focused).toBe(1);
    expect(onFocusRequestApplied).toHaveBeenCalledTimes(1);
  });
});

describe("ChatInput conversation starter send", () => {
  it("sends the chosen prompt immediately from an empty draft", async () => {
    const onSend = vi.fn().mockResolvedValue(false);
    const onConversationStarterApplied = vi.fn();
    const { rerender } = renderInput({ onSend });

    rerender(
      element({
        onSend,
        conversationStarterRequest: {
          id: 1,
          content: "Review the release pull request.",
        },
        onConversationStarterApplied,
      }),
    );

    expect(useChatStore.getState().setInputDraft).toHaveBeenLastCalledWith(
      "__draft_new__",
      "Review the release pull request.",
    );
    expect(editorState.adopted).toEqual(["Review the release pull request."]);
    expect(onConversationStarterApplied).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    expect(onSend).toHaveBeenCalledWith(
      "Review the release pull request.",
      undefined,
      expect.any(Function),
      [],
      { queue: false, preserveOrder: true },
    );
  });

  it("preserves an existing draft and explains why the starter was not sent", async () => {
    const onSend = vi.fn().mockResolvedValue(true);
    const { rerender } = renderInput({ onSend });
    fireEvent.change(screen.getByTestId("editor"), {
      target: { value: "unfinished local text" },
    });
    rerender(element({ onSend, conversationStarterRequest: { id: 1, content: "Deploy the release." } }));

    await act(async () => {});
    expect(onSend).not.toHaveBeenCalled();
    expect(editorState.adopted).toEqual([]);
    expect(useChatStore.getState().inputDrafts["__draft_new__"]).toBe("unfinished local text");
    expect(mockToastInfo).toHaveBeenCalledWith("Send or clear your draft before using a starter.");
  });

  it("preserves staged attachments even when the draft text is empty", async () => {
    const attachment = makeUpload({ id: "att-1", link: "https://cdn.example/att-1.png", filename: "image.png" });
    const staged = { clientUploadId: "upload-1", status: "uploaded", filename: "image.png", size: 1, attachment } as DraftUpload;
    useChatStore.getState().setInputDraftAttachments("__draft_new__", [staged]);
    const { onSend } = renderInput({ conversationStarterRequest: { id: 1, content: "Deploy the release." } });

    await act(async () => {});
    expect(onSend).not.toHaveBeenCalled();
    expect(useChatStore.getState().inputDraftAttachments["__draft_new__"]).toEqual([staged]);
    expect(mockToastInfo).toHaveBeenCalledWith("Send or clear your draft before using a starter.");
  });

  it("sends each request only once across rerenders", async () => {
    const onSend = vi.fn().mockResolvedValue(false);
    const request = {
      id: 1,
      content: "Review the release pull request.",
    };
    const { rerender } = renderInput({ onSend, conversationStarterRequest: request });

    rerender(element({ onSend, conversationStarterRequest: request }));

    expect(editorState.adopted).toEqual([request.content]);
    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
  });

  it("keeps a rejected starter in the draft for manual retry", async () => {
    const onSend = vi.fn().mockResolvedValueOnce(false).mockResolvedValueOnce(true);
    const request = { id: 1, content: "Review the release pull request." };
    renderInput({ onSend, conversationStarterRequest: request });

    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    const sendButton = screen.getByRole("button", { name: "Send" });
    await waitFor(() => expect(sendButton).toBeEnabled());
    expect(useChatStore.getState().inputDrafts["__draft_new__"]).toBe(request.content);
    expect(editorState.cleared).toBe(0);

    fireEvent.click(sendButton);
    await waitFor(() => expect(editorState.cleared).toBe(1));
    expect(onSend).toHaveBeenCalledTimes(2);
    expect(useChatStore.getState().inputDrafts["__draft_new__"]).toBeUndefined();
  });

  it("ignores another starter while a send is pending", async () => {
    let finishSend!: (accepted: boolean) => void;
    const onSend = vi.fn(() => new Promise<boolean>((resolve) => { finishSend = resolve; }));
    const first = { id: 1, content: "Review the release pull request." };
    const second = { id: 2, content: "Deploy the release." };
    const { rerender } = renderInput({ onSend, conversationStarterRequest: first });

    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    rerender(element({ onSend, conversationStarterRequest: second }));
    expect(editorState.adopted).toEqual([first.content]);
    expect(useChatStore.getState().inputDrafts["__draft_new__"]).toBe(first.content);

    await act(async () => finishSend(true));
    expect(onSend).toHaveBeenCalledTimes(1);
    expect(editorState.cleared).toBe(1);
  });

  it.each([
    { disabled: true },
    { noAgent: true },
    { isRunning: true, allowSubmitWhileRunning: false },
  ])("does not replace a draft or defer a send when unavailable: %j", async (guard) => {
    const onSend = vi.fn().mockResolvedValue(true);
    const request = { id: 1, content: "Deploy the release." };
    useChatStore.getState().setInputDraft("__draft_new__", "unfinished local text");
    const { rerender } = renderInput({ onSend, conversationStarterRequest: request, ...guard });

    expect(onSend).not.toHaveBeenCalled();
    expect(editorState.adopted).toEqual([]);
    expect(useChatStore.getState().inputDrafts["__draft_new__"]).toBe("unfinished local text");
    rerender(element({ onSend, conversationStarterRequest: request }));
    await act(async () => {});
    expect(onSend).not.toHaveBeenCalled();
  });

  it("does not defer a starter until an active upload finishes", async () => {
    let finishUpload!: (result: UploadResult) => void;
    mockApiUploadFile.mockImplementationOnce(() => new Promise<UploadResult>((resolve) => {
      finishUpload = resolve;
    }));
    const onSend = vi.fn().mockResolvedValue(true);
    const { rerender } = renderInput({ onSend });
    act(() => dropHandlers.onDrop?.([new File(["x"], "image.png", { type: "image/png" })]));
    const request = { id: 1, content: "Deploy the release." };
    rerender(element({ onSend, conversationStarterRequest: request }));

    expect(onSend).not.toHaveBeenCalled();
    expect(editorState.adopted).toEqual([]);
    expect(mockToastInfo).toHaveBeenCalledWith("Wait for uploads to finish before using a starter.");
    await act(async () => finishUpload(makeUpload({
      id: "att-1", link: "https://cdn.example/att-1.png", filename: "image.png",
    })));
    expect(onSend).not.toHaveBeenCalled();
    expect(useChatStore.getState().inputDrafts["__draft_new__"]).toContain("att-1.png");
  });
});

describe("ChatInput @ context wiring", () => {
  it("configures chat @ with current/recent issue/project context", () => {
    const contextItems = [
      { id: "issue-1", label: "MUL-1", type: "issue" as const, group: "current" as const },
    ];

    renderInput({ contextItems });

    expect(editorProps.last?.mentionMode).toBe("context");
    expect(editorProps.last?.mentionContextItems).toBe(contextItems);
  });
});

describe("ChatInput page context", () => {
  const page = {
    id: "issue-1", label: "MUL-1", description: "Fix [the] cache", type: "issue" as const, group: "current" as const,
  };
  const sendButton = () => screen.getByRole("button", { name: /^Send/ });
  const pageChip = () => document.querySelector('[data-slot="chat-page-context"]');

  beforeEach(() => {
    (useChatStore.getState() as unknown as { activeSessionId: string | null }).activeSessionId = "session-1";
  });

  it("hides the button when there is no page context", () => {
    renderInput({ pageContext: null });
    expect(screen.queryByRole("button", { name: "Add this page as context" })).not.toBeInTheDocument();
  });

  it.each(["button", "Tab"])("sends the document attached via %s as a doc mention", async (trigger) => {
    const onSend = vi.fn<ChatInputOnSend>(() => true);
    renderInput({ onSend, pageContext: { id: "doc-1", type: "doc", label: "Release notes", group: "current" } });

    const editor = screen.getByTestId("editor");
    if (trigger === "Tab") fireEvent.keyDown(editor, { key: "Tab" });
    else fireEvent.click(screen.getByRole("button", { name: "Add this page as context" }));
    expect(pageChip()).toHaveTextContent("Release notes");
    fireEvent.change(editor, { target: { value: "Summarize this" } });
    fireEvent.click(sendButton());

    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    expect(onSend.mock.calls[0]![0]).toBe("[Release notes](mention://doc/doc-1)\n\nSummarize this");
  });

  it("sends an attached private document without its title", async () => {
    const onSend = vi.fn<ChatInputOnSend>(() => true);
    renderInput({ onSend, pageContext: { id: "doc-1", type: "doc", label: "Salary review", group: "current", privateDoc: true } });

    fireEvent.click(screen.getByRole("button", { name: "Add this page as context" }));
    expect(pageChip()).toHaveTextContent("Salary review");
    fireEvent.change(screen.getByTestId("editor"), { target: { value: "Summarize this" } });
    fireEvent.click(sendButton());

    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    expect(onSend.mock.calls[0]![0]).toBe("[Private doc](mention://doc/doc-1)\n\nSummarize this");
  });

  describe("with the open document read from the cache", () => {
    const { queryKey } = docDetailOptions("ws", "doc-1");
    const openDoc = { id: "doc-1", title: "Release notes", visibility: "workspace" };
    const navigation: NavigationAdapter = {
      push: vi.fn(), replace: vi.fn(), back: vi.fn(),
      pathname: "/ws/docs/doc-1", searchParams: new URLSearchParams(), hash: "",
      getShareableUrl: (path) => path,
    };

    function DocComposer({ onSend }: { onSend: ChatInputOnSend }) {
      const pageContext = useChatContextItems("ws", false).find((item) => item.group === "current") ?? null;
      return <ChatInput onSend={onSend} uploadEnabled agentName="Multica" pageContext={pageContext} />;
    }

    function renderDocComposer() {
      const client = new QueryClient();
      client.setQueryData<unknown>(queryKey, openDoc);
      const onSend = vi.fn<ChatInputOnSend>(() => true);
      render(
        <QueryClientProvider client={client}>
          <NavigationProvider value={navigation}>
            <I18nProvider locale="en" resources={TEST_RESOURCES}>
              <DocComposer onSend={onSend} />
            </I18nProvider>
          </NavigationProvider>
        </QueryClientProvider>,
      );
      fireEvent.click(screen.getByRole("button", { name: "Add this page as context" }));
      expect(pageChip()).toHaveTextContent("Release notes");
      const refresh = (queryFn: () => Promise<unknown>) =>
        act(async () => {
          await client.fetchQuery<unknown>({ queryKey, queryFn, retry: false }).catch(() => undefined);
          // Observers hear about the result on the next macrotask.
          await new Promise((resolve) => setTimeout(resolve, 0));
        });
      return { onSend, refresh };
    }

    it("still sends the attached document after a refresh fails and recovers", async () => {
      const { onSend, refresh } = renderDocComposer();
      await refresh(() => Promise.reject(new ApiError("unavailable", 503, "Service Unavailable")));
      expect(pageChip()).toHaveTextContent("Release notes");
      await refresh(() => Promise.resolve(openDoc));

      fireEvent.change(screen.getByTestId("editor"), { target: { value: "Summarize this" } });
      fireEvent.click(sendButton());
      await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
      expect(onSend.mock.calls[0]![0]).toBe("[Release notes](mention://doc/doc-1)\n\nSummarize this");
    });

    it("drops the attached document once a refresh answers 404", async () => {
      const { refresh } = renderDocComposer();
      await refresh(() => Promise.reject(new ApiError("not found", 404, "Not Found")));
      await waitFor(() => expect(pageChip()).toBeNull());
      expect(screen.queryByRole("button", { name: "Add this page as context" })).not.toBeInTheDocument();
    });
  });

  it("Tab in the editor attaches the page and sends it ahead of the message, once", async () => {
    const onSend = vi.fn<ChatInputOnSend>((_content, _ids, commitInput) => {
      commitInput();
      return true;
    });
    renderInput({ onSend, pageContext: page });
    const editor = screen.getByTestId("editor");

    expect(fireEvent.keyDown(editor, { key: "Tab" })).toBe(false);
    expect(pageChip()).toHaveTextContent("MUL-1Fix [the] cache");
    expect(screen.getByRole("button", { name: "Add this page as context" })).toHaveAttribute("aria-pressed", "true");

    fireEvent.change(editor, { target: { value: "why is this slow?" } });
    fireEvent.click(sendButton());
    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    expect(onSend.mock.calls[0]![0]).toBe("[MUL-1](mention://issue/issue-1)\n\nwhy is this slow?");
    expect(pageChip()).toBeNull();
  });

  // The chip clears in the same commit that scrubs the editor, not once the
  // owner's promise settles: the owner commits before its own follow-up work.
  it("drops the page when the owner commits, while the send is still pending", async () => {
    let finishSend!: (accepted: boolean) => void;
    const onSend = vi.fn<ChatInputOnSend>((_content, _ids, commitInput) => {
      commitInput();
      return new Promise<boolean>((resolve) => { finishSend = resolve; });
    });
    renderInput({ onSend, pageContext: page });
    fireEvent.keyDown(screen.getByTestId("editor"), { key: "Tab" });
    fireEvent.change(screen.getByTestId("editor"), { target: { value: "why is this slow?" } });

    fireEvent.click(sendButton());
    expect(onSend).toHaveBeenCalledTimes(1);
    expect(pageChip()).toBeNull();

    await act(async () => finishSend(true));
    expect(pageChip()).toBeNull();
  });

  // Stop before the task starts: the owner commits, cancels, restores the sent
  // text (mention included) and reports false. A chip left behind would put the
  // page in front of that restored text a second time.
  it("keeps the page off after a committed send the owner then cancels", async () => {
    const onSend = vi.fn<ChatInputOnSend>(async (_content, _ids, commitInput) => {
      commitInput();
      return false;
    });
    renderInput({ onSend, pageContext: page });
    fireEvent.keyDown(screen.getByTestId("editor"), { key: "Tab" });
    fireEvent.change(screen.getByTestId("editor"), { target: { value: "why is this slow?" } });

    await act(async () => fireEvent.click(sendButton()));
    expect(onSend).toHaveBeenCalledTimes(1);
    expect(pageChip()).toBeNull();
  });

  it("keeps the page for a retry when the owner rejects without committing", async () => {
    const onSend = vi.fn<ChatInputOnSend>(async () => false);
    renderInput({ onSend, pageContext: page });
    fireEvent.keyDown(screen.getByTestId("editor"), { key: "Tab" });
    fireEvent.change(screen.getByTestId("editor"), { target: { value: "why is this slow?" } });

    await act(async () => fireEvent.click(sendButton()));
    expect(onSend).toHaveBeenCalledTimes(1);
    expect(pageChip()).toHaveTextContent("MUL-1");
  });

  it("leaves Tab alone when the editor already used it, or it came from outside the editor", () => {
    renderInput({ pageContext: page });
    const editor = screen.getByTestId("editor");

    editor.addEventListener("keydown", (event) => event.preventDefault(), { once: true });
    fireEvent.keyDown(editor, { key: "Tab" });
    fireEvent.keyDown(editor, { key: "Tab", shiftKey: true });
    expect(fireEvent.keyDown(screen.getByRole("button", { name: "Add this page as context" }), { key: "Tab" })).toBe(true);
    expect(pageChip()).toBeNull();
  });

  it("toggles from the button and drops the page when the page changes", () => {
    const { rerender } = renderInput({ pageContext: page });

    fireEvent.click(screen.getByRole("button", { name: "Add this page as context" }));
    expect(pageChip()).not.toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Remove page context" }));
    expect(pageChip()).toBeNull();

    fireEvent.keyDown(screen.getByTestId("editor"), { key: "Tab" });
    rerender(element({ pageContext: { ...page, id: "issue-2", label: "MUL-2" } }));
    expect(pageChip()).toBeNull();
  });

  it.each([
    ["another page", { ...page, id: "issue-2", label: "MUL-2" }],
    ["a page with no context", null],
  ])("does not send the page after leaving it for %s and coming back", async (_, away) => {
    const onSend = vi.fn<ChatInputOnSend>(() => true);
    const { rerender } = renderInput({ onSend, pageContext: page });
    fireEvent.keyDown(screen.getByTestId("editor"), { key: "Tab" });
    expect(pageChip()).not.toBeNull();

    rerender(element({ onSend, pageContext: away }));
    rerender(element({ onSend, pageContext: page }));
    expect(pageChip()).toBeNull();
    expect(screen.getByRole("button", { name: "Add this page as context" })).toHaveAttribute("aria-pressed", "false");

    fireEvent.change(screen.getByTestId("editor"), { target: { value: "A new question" } });
    fireEvent.click(sendButton());
    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    expect(onSend.mock.calls[0]![0]).toBe("A new question");
  });
});

describe("ChatInput project context", () => {
  type ChatProject = NonNullable<
    React.ComponentProps<typeof ChatInput>["projects"]
  >[number];
  const sampleProject: ChatProject = {
    id: "project-alpha",
    workspace_id: "ws-1",
    title: "Project Alpha",
    description: null,
    icon: "📘",
    status: "planned",
    priority: "none",
    lead_type: null,
    lead_id: null,
    start_date: null,
    due_date: null,
    created_at: new Date(0).toISOString(),
    updated_at: new Date(0).toISOString(),
    issue_count: 0,
    done_count: 0,
    resource_count: 0,
  };

  it("warns next to the chip when the agent's daemon cannot apply the project description", () => {
    renderInput({
      projects: [sampleProject],
      projectId: "project-alpha",
      onProjectChange: vi.fn(),
      projectContextUnsupported: true,
    });

    expect(
      screen.getByText(
        "Project description won't apply — this agent's daemon needs an upgrade",
      ),
    ).toBeInTheDocument();
    // Soft gate: the warning must not lock the control.
    expect(
      screen.getByRole("button", { name: "Change project context" }),
    ).not.toBeDisabled();
  });

  it("shows no daemon warning when support is current or unknown", () => {
    renderInput({
      projects: [sampleProject],
      projectId: "project-alpha",
      onProjectChange: vi.fn(),
    });

    expect(
      screen.queryByText(
        "Project description won't apply — this agent's daemon needs an upgrade",
      ),
    ).not.toBeInTheDocument();
  });

  it("renders the selected project chip and forwards context changes", () => {
    const onProjectChange = vi.fn();
    renderInput({
      projects: [sampleProject],
      projectId: "project-alpha",
      onProjectChange,
    });

    fireEvent.click(screen.getByRole("button", { name: "Change project context" }));

    expect(onProjectChange).toHaveBeenCalledWith(null);
  });

  it("allows removing project context while the agent is running", () => {
    const onProjectChange = vi.fn();
    renderInput({
      projects: [sampleProject],
      projectId: "project-alpha",
      onProjectChange,
      isRunning: true,
    });

    const projectControl = screen.getByRole("button", {
      name: "Change project context",
    });
    expect(projectControl).not.toBeDisabled();
    fireEvent.click(projectControl);
    expect(onProjectChange).toHaveBeenCalledWith(null);
  });

  it("offers a single Send action while replying and restores Stop after sending", async () => {
    const onSend = vi.fn<ChatInputOnSend>(async () => true);
    const onStop = vi.fn();
    renderInput({ isRunning: true, allowSubmitWhileRunning: true, canSteerWhileRunning: true, onSend, onStop });

    expect(screen.getByRole("button", { name: "Stop" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Queue message" })).not.toBeInTheDocument();

    fireEvent.change(screen.getByTestId("editor"), {
      target: { value: "follow-up" },
    });

    expect(screen.queryByRole("button", { name: "Stop" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Steer" })).not.toBeDisabled();
    expect(screen.queryByRole("button", { name: "Queue message" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Steer" }));

    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    expect(onSend).toHaveBeenCalledWith("follow-up", undefined, expect.any(Function), [], { queue: false, preserveOrder: true });
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Stop" })).toBeInTheDocument();
    });
    expect(screen.queryByRole("button", { name: "Queue message" })).not.toBeInTheDocument();
  });

  it("sends guidance by default during a confirmed steerable reply without forcing the queue", async () => {
    const onSend = vi.fn<ChatInputOnSend>(async () => true);
    renderInput({ isRunning: true, allowSubmitWhileRunning: true, canSteerWhileRunning: true, onSend });
    fireEvent.change(screen.getByTestId("editor"), { target: { value: "use the new location" } });
    fireEvent.click(screen.getByRole("button", { name: "Steer" }));
    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    expect(onSend).toHaveBeenCalledWith("use the new location", undefined, expect.any(Function), [], { queue: false, preserveOrder: true });
  });

  it("keeps the queue preference when the running turn has not reached the composer yet", async () => {
    useCommentComposerStore.setState({ runningAgentReply: "after_run" });
    const onSend = vi.fn<ChatInputOnSend>(async () => true);
    renderInput({ onSend });

    fireEvent.change(screen.getByTestId("editor"), { target: { value: "rapid follow-up" } });
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(onSend).toHaveBeenCalledWith("rapid follow-up", undefined, expect.any(Function), [], { queue: true, preserveOrder: false }),
    );
  });

  it.each(["steer", "after_run"] as const)("locks %s to Queue until steering is confirmed", async (mode) => {
    useCommentComposerStore.setState({ runningAgentReply: mode });
    const onSend = vi.fn<ChatInputOnSend>(async () => true);
    const props = { isRunning: true, allowSubmitWhileRunning: true, canSteerWhileRunning: undefined, onSend };
    const { rerender } = renderInput(props);

    fireEvent.change(screen.getByTestId("editor"), { target: { value: "second rapid message" } });
    expect(editorProps.last?.onAlternateSubmit).toBeUndefined();
    fireEvent.contextMenu(screen.getByRole("button", { name: "Queue message" }));
    expect(screen.queryByRole("menuitem")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Queue message" }));
    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    expect(onSend).toHaveBeenLastCalledWith(
      "second rapid message",
      undefined,
      expect.any(Function),
      [],
      { queue: true, preserveOrder: mode === "steer" },
    );

    // Once steering capability is confirmed, the user's default applies and
    // the other mode becomes reachable.
    rerender(element({ ...props, canSteerWhileRunning: true }));
    fireEvent.change(screen.getByTestId("editor"), { target: { value: "next" } });
    expect(screen.getByRole("button", { name: mode === "steer" ? "Steer" : "Queue message" })).toBeInTheDocument();
    expect(editorProps.last?.onAlternateSubmit).toBeTypeOf("function");
  });

  it("labels the single send action with the effective mode", () => {
    const props = { isRunning: true, allowSubmitWhileRunning: true, canSteerWhileRunning: true };
    const { rerender } = renderInput(props);
    expect(screen.queryByRole("radiogroup")).not.toBeInTheDocument();
    expect(screen.queryByRole("status")).not.toBeInTheDocument();

    fireEvent.change(screen.getByTestId("editor"), { target: { value: "follow-up" } });
    expect(screen.getByRole("button", { name: "Steer" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Queue message" })).not.toBeInTheDocument();

    rerender(element({ ...props, canSteerWhileRunning: false }));
    expect(screen.queryByRole("radiogroup")).not.toBeInTheDocument();
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Queue message" })).toBeInTheDocument();
  });

  it("queues one message from the send button's context menu, then returns to steering", async () => {
    const onSend = vi.fn<ChatInputOnSend>(async () => true);
    renderInput({ isRunning: true, allowSubmitWhileRunning: true, canSteerWhileRunning: true, onSend });

    // Nothing to send yet: the slot is Stop and has no menu.
    fireEvent.contextMenu(screen.getByRole("button", { name: "Stop" }));
    expect(screen.queryByRole("menuitem")).not.toBeInTheDocument();

    const editor = screen.getByTestId("editor");
    fireEvent.change(editor, { target: { value: "after you finish, update the docs" } });
    fireEvent.contextMenu(screen.getByRole("button", { name: "Steer" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: /Start after this run/ }));

    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    expect(onSend).toHaveBeenLastCalledWith(
      "after you finish, update the docs",
      undefined,
      expect.any(Function),
      [],
      { queue: true, preserveOrder: false },
    );
    expect(useCommentComposerStore.getState().runningAgentReply).toBe("steer");

    fireEvent.change(editor, { target: { value: "also check the tests" } });
    fireEvent.click(screen.getByRole("button", { name: "Steer" }));
    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(2));
    expect(onSend).toHaveBeenLastCalledWith("also check the tests", undefined, expect.any(Function), [], { queue: false, preserveOrder: true });
  });

  it("follows the startup batch after confirmation but allows a one-shot steer", async () => {
    const onSend = vi.fn<ChatInputOnSend>(async () => true);
    const props = { isRunning: true, allowSubmitWhileRunning: true, canSteerWhileRunning: true, onSend };
    const { rerender } = renderInput({ ...props, hasOrderedFollowUps: true });
    const editor = screen.getByTestId("editor");
    fireEvent.change(editor, { target: { value: "keep order" } });
    const send = screen.getByRole("button", { name: "Queue message" });
    expect(send).toHaveTextContent("Queue");
    fireEvent.click(send);
    await waitFor(() => expect(onSend.mock.calls[0]?.[4]).toEqual({ queue: true, preserveOrder: true }));

    fireEvent.change(editor, { target: { value: "urgent" } });
    const onAlternateSubmit = editorProps.last?.onAlternateSubmit as (() => void) | undefined;
    await act(async () => { onAlternateSubmit?.(); });
    expect(onSend.mock.calls[1]?.[4]).toEqual({ queue: false, preserveOrder: false });
    fireEvent.change(editor, { target: { value: "continue" } });
    expect(screen.getByRole("button", { name: "Queue message" })).toHaveTextContent("Queue");
    rerender(element(props));
    expect(screen.getByRole("button", { name: "Steer" })).toHaveTextContent("Steer");
  });

  it("opens the same menu on a touch long-press of Send", async () => {
    renderInput({ isRunning: true, allowSubmitWhileRunning: true, canSteerWhileRunning: true });

    fireEvent.change(screen.getByTestId("editor"), { target: { value: "queue this from a tablet" } });
    const send = screen.getByRole("button", { name: "Steer" });
    fireEvent.touchStart(send, { touches: [{ clientX: 10, clientY: 10 }] });
    expect(await screen.findByRole("menuitem", { name: /Start after this run/ }, { timeout: 2000 })).toBeInTheDocument();
    fireEvent.touchEnd(send);
  });

  it("honors the runningAgentReply preference and steers one message from the context menu", async () => {
    useCommentComposerStore.setState({ runningAgentReply: "after_run" });
    const onSend = vi.fn<ChatInputOnSend>(async () => true);
    renderInput({ isRunning: true, allowSubmitWhileRunning: true, canSteerWhileRunning: true, onSend });

    const editor = screen.getByTestId("editor");
    fireEvent.change(editor, { target: { value: "queued by default" } });
    fireEvent.click(screen.getByRole("button", { name: "Queue message" }));
    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    expect(onSend).toHaveBeenLastCalledWith(
      "queued by default",
      undefined,
      expect.any(Function),
      [],
      { queue: true, preserveOrder: false },
    );

    fireEvent.change(editor, { target: { value: "urgent correction" } });
    fireEvent.contextMenu(screen.getByRole("button", { name: "Queue message" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: /Add to current run/ }));
    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(2));
    expect(onSend).toHaveBeenLastCalledWith(
      "urgent correction",
      undefined,
      expect.any(Function),
      [],
      { queue: false, preserveOrder: false },
    );
    expect(useCommentComposerStore.getState().runningAgentReply).toBe("after_run");
    fireEvent.change(editor, { target: { value: "next one queues again" } });
    expect(screen.getByRole("button", { name: "Queue message" })).toBeInTheDocument();
  });

  describe("alternate send preview", () => {
    const running = { isRunning: true, allowSubmitWhileRunning: true, canSteerWhileRunning: true };

    afterEach(() => {
      configureShortcutPlatform(null);
      act(() => useShortcutStore.getState().resetShortcut("send"));
    });

    it("previews Queue only while Option and Command are held, and clears on blur", () => {
      configureShortcutPlatform("macos");
      renderInput(running);
      const editor = screen.getByTestId("editor");
      fireEvent.change(editor, { target: { value: "follow-up" } });
      const send = screen.getByRole("button", { name: "Steer" });
      fireEvent.keyDown(editor, { key: "Alt", altKey: true });
      expect(send).toHaveTextContent("Steer");
      fireEvent.keyDown(editor, { key: "Meta", altKey: true, metaKey: true });
      expect(send).toHaveTextContent("Queue");
      expect(send).toHaveAccessibleName("Queue message");
      fireEvent.keyUp(editor, { key: "Alt", metaKey: true });
      expect(send).toHaveTextContent("Steer");
      fireEvent.keyDown(editor, { key: "Alt", altKey: true, metaKey: true });
      expect(send).toHaveTextContent("Queue");
      fireEvent.blur(window);
      expect(send).toHaveAccessibleName("Steer");
    });

    it("clicks the previewed action without changing the default", async () => {
      configureShortcutPlatform("windows");
      useCommentComposerStore.setState({ runningAgentReply: "after_run" });
      const onSend = vi.fn();
      renderInput({ ...running, onSend });
      fireEvent.change(screen.getByTestId("editor"), { target: { value: "follow-up" } });
      fireEvent.keyDown(window, { key: "Alt", ctrlKey: true, altKey: true });
      fireEvent.click(screen.getByRole("button", { name: "Steer" }));
      await waitFor(() => expect(onSend.mock.calls[0]?.[4]).toEqual({ queue: false, preserveOrder: false }));
      expect(useCommentComposerStore.getState().runningAgentReply).toBe("after_run");
    });

    it("follows plain Enter bindings and never overrides a forced queue", () => {
      useShortcutStore.getState().setShortcut("send", createShortcutChord("Enter"));
      const { rerender } = renderInput(running);
      fireEvent.change(screen.getByTestId("editor"), { target: { value: "follow-up" } });
      fireEvent.keyDown(window, { key: "Alt", altKey: true });
      expect(screen.getByRole("button", { name: "Queue message" })).toHaveTextContent("Queue");
      rerender(element({ ...running, canSteerWhileRunning: false }));
      expect(screen.getByRole("button", { name: "Queue message" })).toHaveTextContent("Queue");
    });
  });

  it("sends the opposite mode via onAlternateSubmit without mutating the preference", async () => {
    const onSend = vi.fn<ChatInputOnSend>(async () => true);
    renderInput({ isRunning: true, allowSubmitWhileRunning: true, canSteerWhileRunning: true, onSend });

    fireEvent.change(screen.getByTestId("editor"), { target: { value: "one-shot queue via shortcut" } });
    const onAlternateSubmit = editorProps.last?.onAlternateSubmit as (() => void) | undefined;
    expect(onAlternateSubmit).toBeTypeOf("function");

    await act(async () => {
      onAlternateSubmit?.();
    });
    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    expect(onSend).toHaveBeenLastCalledWith(
      "one-shot queue via shortcut",
      undefined,
      expect.any(Function),
      [],
      { queue: true, preserveOrder: false },
    );
    expect(useCommentComposerStore.getState().runningAgentReply).toBe("steer");
  });

  it("queues a draft with a selected skill and restores steering when it is removed", async () => {
    const onSend = vi.fn<ChatInputOnSend>(async () => true);
    const props = { isRunning: true, allowSubmitWhileRunning: true, canSteerWhileRunning: true, onSend };
    const { rerender } = renderInput(props);
    const editor = screen.getByTestId("editor");
    const content = "[/release-notes](slash://skill/550e8400-e29b-41d4-a716-446655440000) Write release notes";

    fireEvent.change(editor, { target: { value: content } });
    fireEvent.contextMenu(screen.getByRole("button", { name: "Queue message" }));
    expect(screen.queryByRole("menuitem")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Queue message" }));
    await waitFor(() =>
      expect(onSend).toHaveBeenCalledWith(content, undefined, expect.any(Function), [], { queue: true, preserveOrder: false }),
    );

    fireEvent.change(editor, { target: { value: "Write release notes" } });
    rerender(element(props));
    expect(screen.getByRole("button", { name: "Steer" })).toBeInTheDocument();
  });

  it("keeps steering when a skill link is only inside a blockquote or inline code", () => {
    const props = { isRunning: true, allowSubmitWhileRunning: true, canSteerWhileRunning: true };
    renderInput(props);
    const editor = screen.getByTestId("editor");

    fireEvent.change(editor, {
      target: { value: "> [$release-notes](slash://skill/550e8400-e29b-41d4-a716-446655440000)\n\nPlease ignore the quote" },
    });
    expect(screen.getByRole("button", { name: "Steer" })).toBeInTheDocument();

    fireEvent.change(editor, {
      target: { value: "Mentioned `[$release-notes](slash://skill/550e8400-e29b-41d4-a716-446655440000)` in code" },
    });
    expect(screen.getByRole("button", { name: "Steer" })).toBeInTheDocument();
  });

  it("keeps Stop available while content is uploading", async () => {
    let resolveUpload!: (value: UploadResult) => void;
    mockApiUploadFile.mockImplementation(
      () => new Promise<UploadResult>((resolve) => (resolveUpload = resolve)),
    );
    const onStop = vi.fn();
    renderInput({ isRunning: true, allowSubmitWhileRunning: true, canSteerWhileRunning: true, onStop });

    fireEvent.change(screen.getByTestId("editor"), {
      target: { value: "follow-up with attachment" },
    });
    expect(screen.getByRole("button", { name: "Steer" })).not.toBeDisabled();

    await act(async () => {
      dropHandlers.onDrop?.([
        new File(["x"], "slow.png", { type: "image/png" }),
      ]);
      await Promise.resolve();
    });

    const stopButton = await screen.findByRole("button", { name: "Stop" });
    expect(screen.queryByRole("button", { name: "Queue message" })).not.toBeInTheDocument();
    fireEvent.click(stopButton);
    expect(onStop).toHaveBeenCalledTimes(1);

    await act(async () => {
      resolveUpload(
        makeUpload({
          id: "att-slow-stop",
          link: "/api/attachments/att-slow-stop/download",
          filename: "slow.png",
        }),
      );
      await Promise.resolve();
    });

    expect(await screen.findByRole("button", { name: "Steer" })).not.toBeDisabled();
  });

  // Attachment binding is independent of the chosen reply mode.
  it.each([
    { mode: "steer", running: true, button: "Steer", queue: false },
    { mode: "after_run", running: false, button: "Send", queue: true },
    { mode: "after_run", running: true, button: "Queue message", queue: true },
  ] as const)("sends attachments with $mode when running=$running", async ({ mode, running, button, queue }) => {
    useCommentComposerStore.setState({ runningAgentReply: mode });
    const onSend = vi.fn<ChatInputOnSend>(async () => true);
    renderInput({ isRunning: running, allowSubmitWhileRunning: running, canSteerWhileRunning: running, onSend });

    await act(async () => {
      dropHandlers.onDrop?.([new File(["x"], "run.png", { type: "image/png" })]);
      await Promise.resolve();
    });
    await screen.findByRole("button", { name: button });
    fireEvent.change(screen.getByTestId("editor"), {
      target: { value: "check ![shot](/api/attachments/att-1/download)" },
    });
    fireEvent.click(screen.getByRole("button", { name: button }));
    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    const [content, ids, , , options] = onSend.mock.calls[0]!;
    expect(options?.queue).toBe(queue);
    expect(ids).toEqual(["att-1"]);
    expect(String(content)).toContain("/api/attachments/att-1/download");
  });

  it("shows only Stop while an older server is running", () => {
    renderInput({ isRunning: true, onStop: vi.fn() });

    expect(screen.getByRole("button", { name: "Stop" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Queue message" })).not.toBeInTheDocument();
  });

  it("locks the project control while a send is in flight so a mid-send switch cannot retarget the session", async () => {
    // A brand-new chat creates its session row lazily during send, bound to
    // the project selected at click time. If the user could switch project
    // while that create is in flight, the session would be created against the
    // old project while the UI already shows the new one — the agent would
    // then receive a project/repo context the user no longer intends
    // (MUL-5150). The control must stay locked for the whole send, not only
    // once the agent is running.
    let resolveSend: (accepted: boolean) => void;
    const sendPromise = new Promise<boolean>((res) => {
      resolveSend = res;
    });
    const onSend = vi.fn<ChatInputOnSend>(() => sendPromise);
    const onProjectChange = vi.fn();
    renderInput({
      projects: [sampleProject],
      projectId: "project-alpha",
      onProjectChange,
      onSend,
    });

    // Interactive before send starts.
    expect(
      screen.getByRole("button", { name: "Change project context" }),
    ).not.toBeDisabled();

    fireEvent.change(screen.getByTestId("editor"), {
      target: { value: "slow network" },
    });
    let sendBtn: HTMLElement;
    await waitFor(() => {
      const buttons = screen.getAllByRole("button");
      sendBtn = buttons[buttons.length - 1]!;
      expect(sendBtn).not.toBeDisabled();
    });
    fireEvent.click(sendBtn!);

    // Send pending → project control locked; a click cannot fire a change.
    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: "Change project context" }),
      ).toBeDisabled(),
    );
    // ChatInput also propagates the lock to the shared ProjectPicker so its
    // internal clear button (a keyboard-reachable path the wrapper's
    // pointer-events-none does not cover) is disabled too. The clear control's
    // keyboard-inertness itself is covered against the real ProjectPicker in
    // project-picker.test.tsx.
    expect(
      screen.getByRole("button", { name: "Change project context" }),
    ).toHaveAttribute("data-project-picker-disabled", "true");
    fireEvent.click(screen.getByRole("button", { name: "Change project context" }));
    expect(onProjectChange).not.toHaveBeenCalled();

    // Resolve the pending send so the promise doesn't dangle past the test.
    await act(async () => {
      resolveSend!(true);
      await sendPromise;
    });
  });
});

describe("ChatInput attachment wiring", () => {
  it("routes dropped files through the coordinator upload", async () => {
    renderInput();
    expect(dropHandlers.onDrop).not.toBeNull();
    const file = new File(["x"], "drop.png", { type: "image/png" });
    await act(async () => {
      dropHandlers.onDrop?.([file]);
      // Microtask: the mock editor awaits onUploadFile before mutating its value.
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(mockApiUploadFile).toHaveBeenCalledTimes(1);
    expect(mockApiUploadFile.mock.calls[0]?.[0]).toBe(file);
  });

  it("passes attachment_ids to onSend for uploads still referenced in the content", async () => {
    const onSend = vi.fn();
    mockApiUploadFile.mockImplementation(async () =>
      makeUpload({ id: "att-42", link: "https://cdn.example/att-42.png", filename: "x.png" }),
    );
    renderInput({ onSend });

    // Simulate the drop → editor.uploadFile → onUploadFile happy path. The
    // mock editor appends the markdown link into its value and calls
    // onUpdate so the input flips out of the empty state.
    const file = new File(["x"], "drop.png", { type: "image/png" });
    await act(async () => {
      dropHandlers.onDrop?.([file]);
      await Promise.resolve();
      await Promise.resolve();
    });

    // Wait for the submit button to become enabled (onUpdate has fired and
    // React has re-rendered). SubmitButton has no aria-label, so we pick
    // the last action button on the bar (ChatAddMenu "+" is on the left,
    // SubmitButton is last).
    let sendButton: HTMLElement;
    await waitFor(() => {
      const buttons = screen.getAllByRole("button");
      sendButton = buttons[buttons.length - 1]!;
      expect(sendButton).not.toBeDisabled();
    });
    fireEvent.click(sendButton!);

    expect(onSend).toHaveBeenCalledTimes(1);
    const [, ids] = onSend.mock.calls[0]!;
    expect(ids).toEqual(["att-42"]);
    // The placeholder was staged in the LOADED draft slot at pick time and
    // settled into the uploaded entry the send just bound.
    expect(useChatStore.getState().addInputDraftUpload).toHaveBeenCalledWith(
      "__draft_new__",
      expect.objectContaining({ status: "uploading", filename: "drop.png" }),
    );
  });

  it("binds attachment_ids when the upload's markdownLink differs from its link (MUL-3130 regression)", async () => {
    // Pin: real LocalStorage uploads return `link` =
    // /uploads/<key>?exp&sig (short-lived) and `markdownLink` =
    // /api/attachments/<id>/download (stable). The editor persists
    // `markdownLink` into the markdown body, so chat-input's upload
    // map MUST key on `markdownLink` too — keying on `link` would
    // leave content.includes(url) false at send time and silently
    // drop the attachment binding. This is exactly the blocker
    // GPT-Boy raised in PR #3937 review.
    const onSend = vi.fn();
    const SHORT_LIVED_LINK = "/uploads/workspaces/ws-1/foo.png?exp=42&sig=stale";
    const STABLE_MARKDOWN_LINK = "/api/attachments/att-99/download";
    mockApiUploadFile.mockImplementation(async () =>
      makeUpload({
        id: "att-99",
        link: SHORT_LIVED_LINK,
        // The engine derives markdownLink from the row's markdown_url.
        markdown_url: STABLE_MARKDOWN_LINK,
        markdownLink: STABLE_MARKDOWN_LINK,
        filename: "foo.png",
      }),
    );
    renderInput({ onSend });

    const file = new File(["x"], "foo.png", { type: "image/png" });
    await act(async () => {
      dropHandlers.onDrop?.([file]);
      await Promise.resolve();
      await Promise.resolve();
    });

    let sendButton: HTMLElement;
    await waitFor(() => {
      const buttons = screen.getAllByRole("button");
      sendButton = buttons[buttons.length - 1]!;
      expect(sendButton).not.toBeDisabled();
    });
    fireEvent.click(sendButton!);

    expect(onSend).toHaveBeenCalledTimes(1);
    const [content, ids] = onSend.mock.calls[0]!;
    // The markdown body carries the stable URL — the short-lived
    // signed `?exp&sig` link must never make it into the message body.
    expect(content).toContain(STABLE_MARKDOWN_LINK);
    expect(content).not.toContain("?exp=");
    expect(content).not.toContain("?sig=");
    // And the attachment id is bound, even though `result.link` no
    // longer matches the URL the editor actually persisted.
    expect(ids).toEqual(["att-99"]);
  });

  it("disables send while an upload is in flight, re-enables after it resolves", async () => {
    let resolveUpload: (v: UploadResult) => void;
    const uploadPromise = new Promise<UploadResult>((res) => {
      resolveUpload = res;
    });
    const onSend = vi.fn();
    mockApiUploadFile.mockImplementation(() => uploadPromise);
    renderInput({ onSend });

    // Give the editor some text so isEmpty=false — this isolates the
    // disabled state to the pending-upload condition (otherwise both
    // checks would fire and the test couldn't tell them apart).
    fireEvent.change(screen.getByTestId("editor"), { target: { value: "preview text" } });

    const file = new File(["x"], "slow.png", { type: "image/png" });
    await act(async () => {
      dropHandlers.onDrop?.([file]);
      await Promise.resolve();
    });

    // While the upload is pending the SubmitButton must be disabled.
    // Bypassing this would send the message with the attachment id
    // missing from the body. It is aria-disabled rather than natively
    // disabled so its "uploading" tooltip stays reachable.
    await waitFor(() => {
      const buttons = screen.getAllByRole("button");
      const sendButton = buttons[buttons.length - 1]!;
      expect(sendButton).toHaveAttribute("aria-disabled", "true");
      expect(sendButton).toHaveAttribute("aria-busy", "true");
    });
    {
      const buttons = screen.getAllByRole("button");
      fireEvent.click(buttons[buttons.length - 1]!);
    }
    expect(onSend).not.toHaveBeenCalled();

    await act(async () => {
      resolveUpload!(makeUpload({ id: "att-slow", link: "https://cdn.example/att-slow.png", filename: "slow.png" }));
      await Promise.resolve();
    });

    let sendButton: HTMLElement;
    await waitFor(() => {
      const buttons = screen.getAllByRole("button");
      sendButton = buttons[buttons.length - 1]!;
      expect(sendButton).not.toBeDisabled();
    });
    fireEvent.click(sendButton!);
    expect(onSend).toHaveBeenCalledTimes(1);
    const [, ids] = onSend.mock.calls[0]!;
    expect(ids).toEqual(["att-slow"]);
  });

  it("delivers a dead mount's settle into the editor still HOLDING that draft, not the selected one", async () => {
    const state = useChatStore.getState() as unknown as {
      activeSessionId: string | null;
      inputDrafts: Record<string, string>;
      inputDraftAttachments: Record<string, DraftUpload[]>;
    };

    // Mount #1 composes to session-a and starts an upload that outlives it.
    state.activeSessionId = "session-a";
    let resolveA!: (v: UploadResult) => void;
    mockApiUploadFile.mockImplementationOnce(
      () => new Promise<UploadResult>((r) => (resolveA = r)),
    );
    const first = render(element({}));
    await act(async () => {
      dropHandlers.onDrop?.([new File(["x"], "a.png", { type: "image/png" })]);
      await Promise.resolve();
    });
    first.unmount();

    // Mount #2 also loads session-a, then gets PINNED to it by its own upload
    // while the user switches selection to session-b: loaded=A, selected=B.
    let resolveB!: (v: UploadResult) => void;
    mockApiUploadFile.mockImplementationOnce(
      () => new Promise<UploadResult>((r) => (resolveB = r)),
    );
    const second = render(element({}));
    await act(async () => {
      dropHandlers.onDrop?.([new File(["y"], "b.png", { type: "image/png" })]);
      await Promise.resolve();
    });
    state.activeSessionId = "session-b";
    second.rerender(element({}));

    // Mount #1's upload settles. Its target draft is session-a — which mount
    // #2's editor is HOLDING (not showing as selected). The registry must be
    // keyed by the LOADED draft, so the insert reaches that document; keying
    // by selection would misroute or drop it.
    await act(async () => {
      resolveA(
        makeUpload({
          id: "att-pinned",
          link: "/api/attachments/att-pinned/download",
          filename: "a.png",
        }),
      );
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(insertMarkdownSpy).toHaveBeenCalledWith(
      expect.stringContaining("/api/attachments/att-pinned/download"),
    );
    expect(state.inputDrafts["session-a"] ?? "").toContain(
      "/api/attachments/att-pinned/download",
    );
    // The selected-but-not-loaded draft must not receive the link.
    expect(state.inputDrafts["session-b"] ?? "").not.toContain("att-pinned");

    await act(async () => {
      resolveB(makeUpload({ id: "att-b", link: "/api/attachments/att-b/download", filename: "b.png" }));
      await Promise.resolve();
    });
  });

  it("text typed while a chat send is in flight survives the success", async () => {
    const state = useChatStore.getState() as unknown as {
      inputDrafts: Record<string, string>;
    };
    let resolveSend!: (v: boolean) => void;
    const onSend = vi.fn(
      (
        _content: string,
        _ids: string[] | undefined,
        _commit: (o?: { extraDraftKeys?: string[]; clearEditor?: boolean }) => void,
      ) => new Promise<boolean>((r) => { resolveSend = r; }),
    );
    renderInput({ onSend: onSend as never });

    const editor = screen.getByTestId("editor");
    fireEvent.change(editor, { target: { value: "draft A" } });
    const buttons = screen.getAllByRole("button");
    fireEvent.click(buttons[buttons.length - 1]!);
    await waitFor(() => expect(onSend).toHaveBeenCalled());

    // The editor stays interactive during the send; the debounced commit files
    // the newer text under the same slot mid-flight.
    fireEvent.change(editor, { target: { value: "draft B typed during send" } });

    await act(async () => {
      resolveSend(true);
      await Promise.resolve();
    });

    // Success may only clear what it sent — the newer draft survives, and the
    // editor was not scrubbed over it.
    expect(state.inputDrafts["__draft_new__"]).toBe("draft B typed during send");
    expect(editorState.cleared).toBe(0);
  });

  it("keeps an in-flight placeholder while the user keeps typing", () => {
    // commitDraft prunes uploaded rows the body no longer references; a
    // placeholder has no body reference yet, so a keystroke must never prune
    // it — that would drop the chip and strand the settle on the guard.
    const state = useChatStore.getState() as unknown as {
      inputDraftAttachments: Record<string, DraftUpload[]>;
    };
    state.inputDraftAttachments["__draft_new__"] = [
      { clientUploadId: "c-flight", status: "uploading", filename: "up.png", size: 1 },
    ];
    renderInput();

    fireEvent.change(screen.getByTestId("editor"), { target: { value: "still typing" } });

    expect(state.inputDraftAttachments["__draft_new__"]).toHaveLength(1);
    expect(state.inputDraftAttachments["__draft_new__"]?.[0]).toMatchObject({
      status: "uploading",
      clientUploadId: "c-flight",
    });
  });

  it("does not render the file upload button when uploads are disabled", () => {
    renderInput({ uploadEnabled: false });
    // The ChatAddMenu "+" (which hosts file upload) only mounts when upload
    // wiring is present — without it the chat input falls back to "submit +
    // extras" only. Probe by counting buttons: with no upload, only the
    // submit button is in the action row.
    const buttons = screen.getAllByRole("button");
    // The agent picker may render zero buttons
    // in this test (no leftAdornment passed). So a single button = submit.
    expect(buttons.length).toBe(1);
  });
});

describe("ChatInput async send", () => {
  it("restores a cancelled empty run draft into the editor", async () => {
    const onRestoreDraftApplied = vi.fn();
    renderInput({
      restoreDraftRequest: {
        id: "msg-restored",
        content: "bring this back",
      },
      onRestoreDraftApplied,
    });

    await waitFor(() => {
      expect(useChatStore.getState().setInputDraft).toHaveBeenCalledWith(
        "__draft_new__",
        "bring this back",
      );
      expect(editorProps.last?.value).toBe("bring this back");
      // The single terminal transition — the owner may now delete the server row.
      expect(onRestoreDraftApplied).toHaveBeenCalledTimes(1);
    });
  });

  // A restore the composer cannot apply yet must NOT be reported as done: the
  // owner keeps it pending (and the durable row un-consumed) and this composer
  // stays willing to take it. Marking it terminal here was the bug — the restore
  // was never re-offered for the rest of the component\'s life.
  it("waits — does not report — while an existing draft blocks the restore", async () => {
    const state = useChatStore.getState() as unknown as {
      inputDrafts: Record<string, string>;
      setInputDraft: ReturnType<typeof vi.fn>;
    };
    state.inputDrafts["__draft_new__"] = "already typing";
    const onRestoreDraftApplied = vi.fn();

    const { rerender } = render(
      element({
        restoreDraftRequest: { id: "msg-restored", content: "bring this back" },
        onRestoreDraftApplied,
      }),
    );

    await waitFor(() => {
      expect(editorProps.last?.value).toBe("already typing");
    });
    expect(onRestoreDraftApplied).not.toHaveBeenCalled();
    expect(state.setInputDraft).not.toHaveBeenCalledWith(
      "__draft_new__",
      "bring this back",
    );

    // The user sends/clears what they were typing: the same restore, still
    // pending, now lands.
    state.inputDrafts["__draft_new__"] = "";
    rerender(
      element({
        restoreDraftRequest: { id: "msg-restored", content: "bring this back" },
        onRestoreDraftApplied,
      }),
    );

    await waitFor(() => {
      expect(state.setInputDraft).toHaveBeenCalledWith(
        "__draft_new__",
        "bring this back",
      );
      expect(onRestoreDraftApplied).toHaveBeenCalledTimes(1);
    });
  });

  it("holds the restore when the draft has staged attachments but no text", async () => {
    const state = useChatStore.getState() as unknown as {
      inputDraftAttachments: Record<string, { id: string }[]>;
      setInputDraft: ReturnType<typeof vi.fn>;
      setInputDraftAttachments: ReturnType<typeof vi.fn>;
    };
    state.inputDraftAttachments["__draft_new__"] = [{ id: "att-staged" }];
    const onRestoreDraftApplied = vi.fn();

    renderInput({
      restoreDraftRequest: {
        id: "msg-restored",
        content: "bring this back",
      },
      onRestoreDraftApplied,
    });

    await waitFor(() => {
      expect(editorProps.last).toBeTruthy();
    });
    expect(onRestoreDraftApplied).not.toHaveBeenCalled();
    // The staged attachment list must never be replaced by the restore.
    expect(state.setInputDraftAttachments).not.toHaveBeenCalled();
    expect(state.setInputDraft).not.toHaveBeenCalledWith(
      "__draft_new__",
      "bring this back",
    );
  });

  it("keeps the draft while send is pending until the owner commits the handoff", async () => {
    let resolveSend: (accepted: boolean) => void;
    const sendPromise = new Promise<boolean>((res) => {
      resolveSend = res;
    });
    const onSend = vi.fn<ChatInputOnSend>(() => sendPromise);
    renderInput({ onSend });

    fireEvent.change(screen.getByTestId("editor"), { target: { value: "slow network" } });

    let sendButton: HTMLElement;
    await waitFor(() => {
      const buttons = screen.getAllByRole("button");
      sendButton = buttons[buttons.length - 1]!;
      expect(sendButton).not.toBeDisabled();
    });

    fireEvent.click(sendButton!);

    expect(onSend).toHaveBeenCalledWith(
      "slow network",
      undefined,
      expect.any(Function),
      [],
      { queue: false, preserveOrder: true },
    );
    expect(useChatStore.getState().clearInputDraft).not.toHaveBeenCalled();
    await waitFor(() => expect(sendButton!).toBeDisabled());

    const commitInput = onSend.mock.calls[0]![2] as ChatInputCommit;
    act(() => {
      commitInput({ extraDraftKeys: ["session-1"] });
    });

    expect(useChatStore.getState().clearInputDraft).toHaveBeenCalledWith("__draft_new__");
    expect(useChatStore.getState().clearInputDraft).toHaveBeenCalledWith("session-1");

    await act(async () => {
      resolveSend!(true);
      await sendPromise;
    });

    expect(useChatStore.getState().clearInputDraft).toHaveBeenCalledTimes(2);
  });

  it.each([false, true])(
    "keeps an identical draft in another workspace after send (owner commits: %s)",
    async (ownerCommits) => {
      let accept!: (value: boolean) => void;
      const pending = new Promise<boolean>((resolve) => { accept = resolve; });
      const onSend = vi.fn<ChatInputOnSend>(() => pending);
      renderInput({ onSend });
      fireEvent.change(screen.getByTestId("editor"), { target: { value: "same draft" } });
      const send = screen.getByRole("button", { name: "Send" });
      await waitFor(() => expect(send).not.toBeDisabled());
      fireEvent.click(send);
      await waitFor(() => expect(onSend).toHaveBeenCalled());

      // Equal contents and draft keys do not imply the same owner.
      workspaceScope.current = "ws-2";
      useChatStore.getState().inputDrafts = { __draft_new__: "same draft" };
      await act(async () => {
        if (ownerCommits) onSend.mock.calls[0]![2]({ extraDraftKeys: ["source-session"] });
        accept(true);
        await pending;
      });

      expect(useChatStore.getState().clearInputDraft).not.toHaveBeenCalled();
      expect(editorState.cleared).toBe(0);
    },
  );

  it("keeps the draft when send is rejected by the owner", async () => {
    const onSend = vi.fn(async () => false);
    renderInput({ onSend });

    fireEvent.change(screen.getByTestId("editor"), { target: { value: "retry me" } });

    let sendButton: HTMLElement;
    await waitFor(() => {
      const buttons = screen.getAllByRole("button");
      sendButton = buttons[buttons.length - 1]!;
      expect(sendButton).not.toBeDisabled();
    });

    await act(async () => {
      fireEvent.click(sendButton!);
      await Promise.resolve();
    });

    expect(onSend).toHaveBeenCalledWith("retry me", undefined, expect.any(Function), [], { queue: false, preserveOrder: true });
    expect(useChatStore.getState().clearInputDraft).not.toHaveBeenCalled();
  });

  it("sends attachment ids restored from persisted draft attachments", async () => {
    const state = useChatStore.getState() as unknown as {
      inputDrafts: Record<string, string>;
      inputDraftAttachments: Record<string, DraftUpload[]>;
    };
    const attachment = makeUpload({
      id: "att-persisted",
      link: "/api/attachments/att-persisted/download",
      filename: "persisted.png",
    });
    state.inputDrafts["__draft_new__"] = "see ![](/api/attachments/att-persisted/download)";
    // Persisted drafts hold DraftUpload entries (the real store normalizes
    // legacy bare rows into this shape on load).
    state.inputDraftAttachments["__draft_new__"] = [
      {
        clientUploadId: "att-persisted",
        status: "uploaded",
        filename: attachment.filename,
        size: attachment.size_bytes,
        attachment,
      },
    ];

    const onSend = vi.fn<ChatInputOnSend>((_content, _ids, commitInput) => {
      commitInput();
      return true;
    });
    renderInput({ onSend });

    let sendButton: HTMLElement;
    await waitFor(() => {
      const buttons = screen.getAllByRole("button");
      sendButton = buttons[buttons.length - 1]!;
      expect(sendButton).not.toBeDisabled();
    });

    fireEvent.click(sendButton!);

    expect(onSend).toHaveBeenCalledWith(
      "see ![](/api/attachments/att-persisted/download)",
      ["att-persisted"],
      expect.any(Function),
      [attachment],
      { queue: false, preserveOrder: true },
    );
  });
});

// A failed fire-and-forget send must restore into the session it was sent
// FROM, never into whatever session the user navigated to in the meantime.
// The send affordance must not hang off `isEmpty` alone. ChatInput does not
// remount on a session switch and ContentEditor's synchronized value uses
// emitUpdate:false, so a draft that arrives from the store — a restore parked
// by useChatDraftRestore, or any draft typed in another session — never moves
// `isEmpty`. Pinning the button to it left the user staring at their own text
// with Send greyed out.
describe("ChatInput send affordance", () => {
  function sendButton() {
    const buttons = screen.getAllByRole("button");
    return buttons[buttons.length - 1]!;
  }

  it("enables Send for a draft that arrived from the store, not from typing", async () => {
    const state = useChatStore.getState() as unknown as {
      activeSessionId: string | null;
      inputDrafts: Record<string, string>;
    };
    // Mount on an EMPTY session: isEmpty initializes to true. The bug needs this
    // instance to survive the session switch — ChatInput is never remounted for
    // one, so isEmpty keeps the value it took here.
    state.activeSessionId = "session-a";
    state.inputDrafts = { "session-b": "the text that failed to send" };

    const { rerender } = render(element({}));
    expect(sendButton()).toBeDisabled();

    // Switch to the session holding the parked draft. The editor adopts it via
    // the value sync (emitUpdate:false → no onUpdate → isEmpty untouched).
    state.activeSessionId = "session-b";
    rerender(element({}));

    await waitFor(() => expect(sendButton()).not.toBeDisabled());
  });

  it("stays disabled when neither the editor nor the draft slot has content", async () => {
    const state = useChatStore.getState() as unknown as {
      activeSessionId: string | null;
      inputDrafts: Record<string, string>;
    };
    state.activeSessionId = "session-b";
    state.inputDrafts = {};

    renderInput();

    await waitFor(() => expect(sendButton()).toBeDisabled());
  });

  // The neighbouring path a naive "reset isEmpty on draftKey change" fix would
  // have broken: the first upload in a brand-new chat lazily creates the session,
  // flipping draftKey from the per-agent slot to the session id mid-compose. The
  // editor keeps the typed text; the new draft slot is empty. Send must stay live.
  it("keeps Send enabled when a lazy session create flips the draft key under a typed editor", async () => {
    const state = useChatStore.getState() as unknown as {
      activeSessionId: string | null;
      inputDrafts: Record<string, string>;
    };
    state.activeSessionId = null;
    state.inputDrafts = {};

    const { rerender } = render(element({}));
    fireEvent.change(screen.getByTestId("editor"), { target: { value: "typed before the session existed" } });
    await waitFor(() => expect(sendButton()).not.toBeDisabled());

    // ensureSession lands: draftKey flips to a slot the draft was never written to.
    state.activeSessionId = "session-new";
    rerender(element({}));

    expect(sendButton()).not.toBeDisabled();
  });
});

describe("ChatInput session-aware restore", () => {
  it("holds a session-scoped restore until the user returns to the source session", async () => {
    const state = useChatStore.getState() as unknown as {
      activeSessionId: string | null;
      setInputDraft: ReturnType<typeof vi.fn>;
    };
    // User is viewing session-b; the failed send belongs to session-a.
    state.activeSessionId = "session-b";
    const onRestoreDraftApplied = vi.fn();
    const props = {
      restoreDraftRequest: { id: "r1", content: "from A", sessionId: "session-a" },
      onRestoreDraftApplied,
    };
    const { rerender } = render(element(props));

    // Pending — must NOT dump A's content into session-b.
    expect(onRestoreDraftApplied).not.toHaveBeenCalled();
    expect(state.setInputDraft).not.toHaveBeenCalledWith("session-b", "from A");

    // User navigates back to the source session → the pending restore fires.
    state.activeSessionId = "session-a";
    rerender(element(props));

    await waitFor(() => {
      expect(state.setInputDraft).toHaveBeenCalledWith("session-a", "from A");
      expect(onRestoreDraftApplied).toHaveBeenCalledTimes(1);
    });
  });

  it("consumes a session-scoped restore when already on that session", async () => {
    const state = useChatStore.getState() as unknown as {
      activeSessionId: string | null;
      setInputDraft: ReturnType<typeof vi.fn>;
    };
    state.activeSessionId = "session-a";
    const onRestoreDraftApplied = vi.fn();
    render(
      element({
        restoreDraftRequest: { id: "r2", content: "hi A", sessionId: "session-a" },
        onRestoreDraftApplied,
      }),
    );

    await waitFor(() => {
      expect(state.setInputDraft).toHaveBeenCalledWith("session-a", "hi A");
      expect(onRestoreDraftApplied).toHaveBeenCalledTimes(1);
    });
  });
});

// commitInput is the handoff: the owner (ChatWindow) decides WHEN and HOW to
// clear the input. clearEditor:false is the fire-and-forget case — the user
// navigated away, so the shared editor now shows another session's draft and
// must not be scrubbed, but the SENT draft's data is still cleared.
describe("ChatInput commit handoff", () => {
  async function typeAndSend(onSend: ChatInputOnSend) {
    renderInput({ onSend });
    fireEvent.change(screen.getByTestId("editor"), { target: { value: "msg" } });
    let sendButton: HTMLElement;
    await waitFor(() => {
      const buttons = screen.getAllByRole("button");
      sendButton = buttons[buttons.length - 1]!;
      expect(sendButton).not.toBeDisabled();
    });
    fireEvent.click(sendButton!);
    await waitFor(() => expect(onSend).toHaveBeenCalled());
  }

  it("scrubs the editor and clears the draft on a normal commit", async () => {
    const onSend = vi.fn<ChatInputOnSend>((_content, _ids, commitInput) => {
      commitInput();
      return true;
    });
    await typeAndSend(onSend);

    expect(editorState.cleared).toBeGreaterThan(0);
    expect(useChatStore.getState().clearInputDraft).toHaveBeenCalledWith("__draft_new__");
    // Chat is a conversation: the caret returns to the box for the next turn
    // rather than being dropped (MUL-5181 follow-up).
    await waitFor(() => expect(editorState.focused).toBeGreaterThan(0));
    expect(editorState.blurred).toBe(0);
  });

  it("leaves the editor intact on a fire-and-forget commit but still clears the sent draft", async () => {
    const onSend = vi.fn<ChatInputOnSend>((_content, _ids, commitInput) => {
      commitInput({ clearEditor: false });
      return true;
    });
    await typeAndSend(onSend);

    // Editor untouched — it now shows the session the user navigated to.
    expect(editorState.cleared).toBe(0);
    expect(editorState.blurred).toBe(0);
    // ...but the sent session's persisted draft is cleared regardless.
    expect(useChatStore.getState().clearInputDraft).toHaveBeenCalledWith("__draft_new__");
    // And the caret must NOT be pulled into an editor that is showing someone
    // else's draft: refocus is bound to having actually scrubbed the document.
    await new Promise((resolve) => requestAnimationFrame(() => resolve(null)));
    expect(editorState.focused).toBe(0);
  });
});

// Send and Stop must retain composer focus so Android's keyboard stays open.
describe("ChatInput send keeps composer focus", () => {
  async function readySendButton() {
    fireEvent.change(screen.getByTestId("editor"), { target: { value: "msg" } });
    let sendButton!: HTMLElement;
    await waitFor(() => {
      const buttons = screen.getAllByRole("button");
      sendButton = buttons[buttons.length - 1]!;
      expect(sendButton).not.toBeDisabled();
    });
    return sendButton;
  }

  it("cancels the send button's pointer-down so focus never leaves the editor", async () => {
    renderInput();
    const sendButton = await readySendButton();

    // fireEvent returns false when a handler called preventDefault().
    expect(fireEvent.pointerDown(sendButton)).toBe(false);
  });

  it("cancels the send button's compatibility mouse-down on Android", async () => {
    renderInput();
    const sendButton = await readySendButton();

    expect(fireEvent.mouseDown(sendButton)).toBe(false);
  });

  it("still submits on tap — cancelling pointer-down suppresses focus, not activation", async () => {
    const onSend = vi.fn<ChatInputOnSend>((_content, _ids, commitInput) => {
      commitInput();
      return true;
    });
    renderInput({ onSend });
    const sendButton = await readySendButton();

    fireEvent.pointerDown(sendButton);
    fireEvent.click(sendButton);

    await waitFor(() => expect(onSend).toHaveBeenCalled());
    expect(onSend.mock.calls[0]![0]).toBe("msg");
  });

  it("cancels the stop button's pointer-down too — the slot must not flip behaviour mid-run", () => {
    renderInput({ isRunning: true, onStop: vi.fn() });

    expect(fireEvent.pointerDown(screen.getByRole("button", { name: "Stop" }))).toBe(false);
  });

  it("cancels the stop button's compatibility mouse-down on Android", () => {
    renderInput({ isRunning: true, onStop: vi.fn() });

    expect(fireEvent.mouseDown(screen.getByRole("button", { name: "Stop" }))).toBe(false);
  });

  it("still stops on tap", () => {
    const onStop = vi.fn();
    renderInput({ isRunning: true, onStop });

    const stopButton = screen.getByRole("button", { name: "Stop" });
    fireEvent.pointerDown(stopButton);
    fireEvent.click(stopButton);

    expect(onStop).toHaveBeenCalledTimes(1);
  });
});

// MUL-6380: the composer's placeholder is the only text on screen once the input
// is disabled, so it has to name the right reason. `agentAccessRevoked` wins over
// `noAgent` because both are true in the reported case — the workspace's only
// agent is the one this user may no longer run — and "create an agent" would then
// send them to build a second agent they do not need.
describe("ChatInput revoked-access placeholder", () => {
  it("names the revoked permission rather than the archived-session reason", () => {
    renderInput({ disabled: true, agentAccessRevoked: true });

    expect(editorProps.last?.placeholder).toBe(
      "You no longer have permission to run this agent",
    );
  });

  it("wins over noAgent when the revoked agent is the only one in the workspace", () => {
    renderInput({ disabled: true, agentAccessRevoked: true, noAgent: true });

    expect(editorProps.last?.placeholder).toBe(
      "You no longer have permission to run this agent",
    );
  });

  it("leaves the normal placeholder alone when access is intact", () => {
    renderInput({ agentName: "Multica" });

    expect(editorProps.last?.placeholder).toBe("Message Multica...");
  });
});

// A natively disabled send button takes no hover or focus, so the reason it is
// blocked would never reach its tooltip; the blocked composer keeps it
// aria-disabled and names the same reason as the placeholder.
describe("ChatInput send disabled reason", () => {
  function sendButton() {
    const buttons = screen.getAllByRole("button");
    return buttons[buttons.length - 1]!;
  }

  it("keeps the send button reachable and describes why it is blocked", () => {
    const onSend = vi.fn();
    renderInput({ disabled: true, agentArchived: true, onSend });

    const button = sendButton();
    expect(button).toHaveAttribute("aria-disabled", "true");
    expect(button).not.toBeDisabled();
    fireEvent.click(button);
    expect(onSend).not.toHaveBeenCalled();
  });

  it("stays natively disabled when the composer is only empty", () => {
    renderInput({ agentName: "Multica" });

    expect(sendButton()).toBeDisabled();
    expect(sendButton()).not.toHaveAttribute("aria-disabled");
  });

  it("keeps the editor free of aria-disabled ancestors when only sending is blocked, while locking noAgent", () => {
    const { container, rerender } = renderInput({ disabled: true, agentArchived: true });
    const surface = container.querySelector('[data-slot="chat-input-surface"]');
    expect(screen.getByTestId("editor").closest('[aria-disabled="true"]')).toBeNull();
    expect(surface?.className).toContain("bg-muted/40");
    expect(surface?.className).not.toContain("pointer-events-none");
    expect(sendButton()).toHaveAttribute("aria-disabled", "true");

    rerender(element({ noAgent: true }));
    expect(screen.getByTestId("editor").closest('[aria-disabled="true"]')).not.toBeNull();
  });
});

describe("ChatInput draft insert request", () => {
  const request = { id: 1, content: "Help me implement this approach" };

  beforeEach(() => {
    insertMarkdownSpy.mockClear();
  });

  it("puts the text into an empty draft and focuses its end without sending", async () => {
    const onDraftInsertApplied = vi.fn();
    const { onSend } = renderInput({ draftInsertRequest: request, onDraftInsertApplied });

    await act(async () => {});
    expect(editorState.adopted).toEqual([request.content]);
    expect(useChatStore.getState().inputDrafts["__draft_new__"]).toBe(request.content);
    expect(editorState.focusedAt).toContain("end");
    expect(onDraftInsertApplied).toHaveBeenCalledTimes(1);
    expect(onSend).not.toHaveBeenCalled();
  });

  it("appends to an existing draft instead of replacing it", async () => {
    const onSend = vi.fn();
    const { rerender } = renderInput({ onSend });
    fireEvent.change(screen.getByTestId("editor"), {
      target: { value: "unfinished local text" },
    });
    rerender(element({ onSend, draftInsertRequest: request }));

    await act(async () => {});
    expect(editorState.adopted).toEqual([]);
    expect(insertMarkdownSpy).toHaveBeenCalledWith(request.content);
    expect(useChatStore.getState().inputDrafts["__draft_new__"]).toBe(
      `unfinished local text\n\n${request.content}`,
    );
    expect(editorState.focusedAt).toContain("end");
    expect(onSend).not.toHaveBeenCalled();
  });

  it("applies each request only once across rerenders", async () => {
    const onDraftInsertApplied = vi.fn();
    const { rerender } = renderInput({ draftInsertRequest: request, onDraftInsertApplied });
    rerender(element({ draftInsertRequest: request, onDraftInsertApplied }));

    await act(async () => {});
    expect(editorState.adopted).toEqual([request.content]);
    expect(insertMarkdownSpy).not.toHaveBeenCalled();
    expect(onDraftInsertApplied).toHaveBeenCalledTimes(1);
  });
});

describe("ChatInput session-scoped attachment uploads (MUL-12470)", () => {
  it("forwards chatSessionId on the very first project-chat draft upload", async () => {
    renderInput({
      draftKeyOverride: "project-workbench:proj-1",
      editorKeyOverride: "project-workbench:proj-1",
      chatSessionId: "proj-session-1",
    });

    const file = new File(["secret"], "draft.txt", { type: "text/plain" });
    await act(async () => {
      dropHandlers.onDrop?.([file]);
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(mockApiUploadFile).toHaveBeenCalledTimes(1);
    expect(mockApiUploadFile).toHaveBeenCalledWith(
      file,
      expect.objectContaining({ chatSessionId: "proj-session-1" }),
      expect.any(AbortSignal),
    );
  });

  it("picks up chatSessionId after a project lead initializes while draftKeyOverride stays stable", async () => {
    const { rerender } = renderInput({
      draftKeyOverride: "project-workbench:proj-2",
      editorKeyOverride: "project-workbench:proj-2",
      chatSessionId: null,
    });

    rerender(
      element({
        draftKeyOverride: "project-workbench:proj-2",
        editorKeyOverride: "project-workbench:proj-2",
        chatSessionId: "proj-session-2",
      }),
    );

    const file = new File(["after-lead"], "draft2.txt", { type: "text/plain" });
    await act(async () => {
      dropHandlers.onDrop?.([file]);
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(mockApiUploadFile).toHaveBeenCalledWith(
      file,
      expect.objectContaining({ chatSessionId: "proj-session-2" }),
      expect.any(AbortSignal),
    );
  });

  it("omits chatSessionId on a brand-new unsent ordinary chat and includes it on an existing session", async () => {
    const store = useChatStore.getState() as unknown as { activeSessionId: string | null };
    store.activeSessionId = null;
    const { rerender } = renderInput({ chatSessionId: null });

    const newFile = new File(["hello"], "new-chat.txt", { type: "text/plain" });
    await act(async () => {
      dropHandlers.onDrop?.([newFile]);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(mockApiUploadFile).toHaveBeenLastCalledWith(
      newFile,
      expect.objectContaining({ chatSessionId: undefined }),
      expect.any(AbortSignal),
    );

    store.activeSessionId = "ordinary-session-1";
    rerender(element({ chatSessionId: "ordinary-session-1" }));

    const existingFile = new File(["world"], "existing-chat.txt", { type: "text/plain" });
    await act(async () => {
      dropHandlers.onDrop?.([existingFile]);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(mockApiUploadFile).toHaveBeenLastCalledWith(
      existingFile,
      expect.objectContaining({ chatSessionId: "ordinary-session-1" }),
      expect.any(AbortSignal),
    );
  });

  it("matches placeholder and disabled Send reason to the banner when a member cannot bind a runtime or a project is archived", async () => {
    const { rerender } = renderInput({
      disabled: true,
      agentRuntimeRequired: true,
      canEditAgent: false,
    });
    const expectedNoPerm =
      "Ask the agent owner or a workspace admin to bind a runtime";
    expect(editorProps.last?.placeholder).toBe(expectedNoPerm);
    const buttons = screen.getAllByRole("button");
    const sendButton = buttons[buttons.length - 1]!;
    expect(sendButton).toHaveAttribute("aria-disabled", "true");
    act(() => sendButton.focus());
    expect(await screen.findByText(expectedNoPerm)).toBeInTheDocument();

    rerender(
      element({
        disabled: true,
        agentRuntimeRequired: true,
        canEditAgent: true,
      }),
    );
    expect(editorProps.last?.placeholder).toBe("Bind a runtime to continue");

    rerender(
      element({
        disabled: true,
        projectArchived: true,
      }),
    );
    expect(editorProps.last?.placeholder).toBe("This project is archived");

    rerender(
      element({
        disabled: true,
        agentRuntimeRequired: false,
      }),
    );
    expect(editorProps.last?.placeholder).toBe("This chat is archived");
    act(() => sendButton.blur());
    act(() => sendButton.focus());
    expect(await screen.findByText("This chat is archived")).toBeInTheDocument();
  });

  it("keeps sending disabled without showing archived or permission copy while role is unknown", () => {
    const { rerender } = renderInput({
      disabled: true,
      permissionPending: true,
      agentName: "Lambda",
    });
    fireEvent.change(screen.getByTestId("editor"), { target: { value: "unsent draft" } });
    expect(editorProps.last?.placeholder).toBe("Message Lambda...");
    const buttons = screen.getAllByRole("button");
    const sendButton = buttons[buttons.length - 1]!;
    expect(sendButton).toBeDisabled();
    act(() => sendButton.focus());
    expect(screen.queryByText("This chat is archived")).toBeNull();
    expect(screen.queryByText(/no longer have permission/i)).toBeNull();

    rerender(
      element({
        disabled: true,
        agentRuntimeRequired: true,
        canEditAgent: null,
        permissionPending: true,
        agentName: "Lambda",
      }),
    );
    expect(editorProps.last?.placeholder).toBe("Message Lambda...");
    expect(sendButton).toBeDisabled();
    act(() => sendButton.blur());
    act(() => sendButton.focus());
    expect(screen.queryByText("Bind a runtime to continue")).toBeNull();
    expect(
      screen.queryByText("Ask the agent owner or a workspace admin to bind a runtime"),
    ).toBeNull();
  });
});
