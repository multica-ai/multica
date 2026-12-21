// @vitest-environment jsdom
import { afterEach, beforeAll, beforeEach, describe, expect, it } from "vitest";
import { useIssueDraftStore } from "./draft-store";
import { setCurrentWorkspace } from "../../platform/workspace-storage";
import { resetAllRegisteredDrafts } from "../../drafts/cleanup-registry";
import { clearWorkspaceStorage } from "../../platform/storage-cleanup";
import { defaultStorage } from "../../platform/storage";

const flush = () => new Promise((resolve) => queueMicrotask(() => resolve(null)));

beforeAll(() => {
  if (typeof globalThis.localStorage?.clear !== "function") {
    const values = new Map<string, string>();
    const storage: Storage = {
      get length() { return values.size; },
      clear: () => values.clear(),
      getItem: (k) => values.get(k) ?? null,
      key: (i) => Array.from(values.keys())[i] ?? null,
      removeItem: (k) => { values.delete(k); },
      setItem: (k, v) => { values.set(k, v); },
    };
    Object.defineProperty(globalThis, "localStorage", { configurable: true, value: storage });
    Object.defineProperty(window, "localStorage", { configurable: true, value: storage });
  }
});

const RESET_STATE = {
  draft: {
    title: "",
    description: "",
    status: "todo" as const,
    priority: "none" as const,
    startDate: null,
    dueDate: null,
    assigneeType: undefined,
    assigneeId: undefined,
    assigneePick: undefined,
    projectId: undefined,
    labelIds: [],
    propertyValues: {},
    attachments: [],
  },
  lastAssigneeType: undefined,
  lastAssigneeId: undefined,
  isolatedDraftBackup: undefined,
  batchContinuationBaseline: undefined,
};

describe("issue draft store — last assignee & reset", () => {
  beforeEach(() => {
    useIssueDraftStore.setState(RESET_STATE);
  });

  it("clearDraft prefills the next draft with the remembered assignee", () => {
    const { setDraft, setLastAssignee, clearDraft } = useIssueDraftStore.getState();

    setDraft({ title: "first", assigneeType: "member", assigneeId: "alice" });
    setLastAssignee("member", "alice");
    clearDraft();

    const { draft } = useIssueDraftStore.getState();
    expect(draft.title).toBe("");
    expect(draft.assigneeType).toBe("member");
    expect(draft.assigneeId).toBe("alice");
  });

  it("clearDraft resets status, project, attachments, and custom properties", () => {
    const { setDraft, clearDraft } = useIssueDraftStore.getState();
    setDraft({
      status: "done",
      projectId: "project-1",
      propertyValues: { "property-1": "option-1" },
      attachments: [
        {
          clientUploadId: "11111111-2222-3333-4444-555555555555",
          status: "uploaded",
          filename: "shot.png",
          size: 123,
          contentType: "image/png",
          attachment: {
            id: "11111111-2222-3333-4444-555555555555",
            workspace_id: "ws-1",
            issue_id: null,
            comment_id: null,
            chat_session_id: null,
            chat_message_id: null,
            uploader_type: "member",
            uploader_id: "alice",
            filename: "shot.png",
            url: "https://cdn.example.test/shot.png",
            download_url: "https://cdn.example.test/shot.png",
            markdown_url: "https://app.example.test/api/attachments/11111111-2222-3333-4444-555555555555/download",
            content_type: "image/png",
            size_bytes: 123,
            created_at: "2026-06-12T00:00:00Z",
          },
        },
      ],
    });
    clearDraft();

    const { draft } = useIssueDraftStore.getState();
    expect(draft.status).toBe("todo");
    expect(draft.projectId).toBeUndefined();
    expect(draft.propertyValues).toEqual({});
    expect(draft.attachments).toEqual([]);
  });

  it("persists todo for an untouched batch continuation but keeps an explicitly edited draft", async () => {
    setCurrentWorkspace("batch", "ws_batch");
    await flush();
    await flush();

    const storedStatus = () =>
      JSON.parse(localStorage.getItem("multica_issue_draft:batch") ?? "{}").state.draft.status;

    const store = useIssueDraftStore.getState();
    store.setDraft({ status: "in_progress", assigneeType: "member", assigneeId: "alice" });
    store.beginBatchContinuation();
    expect(storedStatus()).toBe("todo");

    useIssueDraftStore.getState().setDraft({ status: "done" });
    expect(storedStatus()).toBe("done");

    useIssueDraftStore.getState().setDraft({ title: "Unfinished next issue" });
    expect(storedStatus()).toBe("done");
    setCurrentWorkspace(null, null);
  });

  it("rehydrates an explicitly selected status that never got a title", async () => {
    setCurrentWorkspace("status-rehydrate", "ws_status");
    await flush();
    await flush();

    useIssueDraftStore.getState().setDraft({ status: "in_progress" });
    expect(
      JSON.parse(localStorage.getItem("multica_issue_draft:status-rehydrate") ?? "{}")
        .state.draft.status,
    ).toBe("in_progress");

    setCurrentWorkspace(null, null);
    await flush();
    setCurrentWorkspace("status-rehydrate", "ws_status");
    await flush();
    await flush();

    expect(useIssueDraftStore.getState().draft.status).toBe("in_progress");
    setCurrentWorkspace(null, null);
  });

  it("isolates a source-context create draft and restores the ordinary draft", () => {
    const store = useIssueDraftStore.getState();
    store.setDraft({ title: "ordinary draft" });
    const ordinary = useIssueDraftStore.getState().draft;

    store.beginIsolatedDraft();
    expect(useIssueDraftStore.getState().draft.title).toBe("");
    useIssueDraftStore.getState().setDraft({ title: "source-only draft" });
    expect(useIssueDraftStore.getState().draft.title).toBe("source-only draft");

    useIssueDraftStore.getState().endIsolatedDraft();
    expect(useIssueDraftStore.getState().draft).toEqual(ordinary);
    expect(useIssueDraftStore.getState().isolatedDraftBackup).toBeUndefined();
  });

  it("setLastAssignee(undefined) lets the user opt back out of a default", () => {
    const { setLastAssignee, clearDraft } = useIssueDraftStore.getState();

    setLastAssignee("member", "alice");
    clearDraft();
    expect(useIssueDraftStore.getState().draft.assigneeId).toBe("alice");

    setLastAssignee(undefined, undefined);
    clearDraft();
    expect(useIssueDraftStore.getState().draft.assigneeId).toBeUndefined();
    expect(useIssueDraftStore.getState().draft.assigneeType).toBeUndefined();
  });
});

describe("issue draft store — keep-open batch continuation", () => {
  beforeEach(() => {
    useIssueDraftStore.setState(RESET_STATE);
  });

  function beginContinuation() {
    const store = useIssueDraftStore.getState();
    store.setDraft({ status: "in_progress", assigneeType: "member", assigneeId: "alice" });
    store.beginBatchContinuation();
  }

  it("does not treat an untouched continuation's inherited fields as a draft", () => {
    beginContinuation();
    expect(useIssueDraftStore.getState().hasDraft()).toBe(false);
  });

  it.each([
    ["priority", (s: ReturnType<typeof useIssueDraftStore.getState>) => s.setDraft({ priority: "high" })],
    ["project", (s: ReturnType<typeof useIssueDraftStore.getState>) => s.setDraft({ projectId: "project-1" })],
    ["due date", (s: ReturnType<typeof useIssueDraftStore.getState>) => s.setDraft({ dueDate: "2026-10-01" })],
    ["start date", (s: ReturnType<typeof useIssueDraftStore.getState>) => s.setDraft({ startDate: "2026-10-01" })],
    ["labels", (s: ReturnType<typeof useIssueDraftStore.getState>) => s.setDraft({ labelIds: ["label-1"] })],
    ["status", (s: ReturnType<typeof useIssueDraftStore.getState>) => s.setDraft({ status: "done" })],
    ["assignee", (s: ReturnType<typeof useIssueDraftStore.getState>) => s.setDraft({ assigneeId: "bob" })],
    ["custom properties", (s: ReturnType<typeof useIssueDraftStore.getState>) => s.setDraft({ propertyValues: { "property-1": "option-1" } })],
    ["title", (s: ReturnType<typeof useIssueDraftStore.getState>) => s.setDraft({ title: "Next issue" })],
    ["description", (s: ReturnType<typeof useIssueDraftStore.getState>) => s.setDraft({ description: "Next body" })],
  ])("keeps a %s-only edit recoverable after a keep-open reset", (_field, edit) => {
    beginContinuation();
    expect(useIssueDraftStore.getState().hasDraft()).toBe(false);

    edit(useIssueDraftStore.getState());

    expect(useIssueDraftStore.getState().hasDraft()).toBe(true);
  });

  it("ends an untouched continuation by normalizing only its inherited status", () => {
    beginContinuation();
    useIssueDraftStore.getState().endBatchContinuation();

    const state = useIssueDraftStore.getState();
    expect(state.draft.status).toBe("todo");
    expect(state.draft.assigneeId).toBe("alice");
    expect(state.draft.priority).toBe("none");
    expect(state.batchContinuationBaseline).toBeUndefined();
  });

  it("keeps an edited continuation as it is, inherited status included", () => {
    beginContinuation();
    useIssueDraftStore.getState().setDraft({ priority: "high", description: "audit the flaky test" });

    useIssueDraftStore.getState().endBatchContinuation();

    const state = useIssueDraftStore.getState();
    expect(state.draft.priority).toBe("high");
    expect(state.draft.description).toBe("audit the flaky test");
    expect(state.draft.status).toBe("in_progress");
    expect(state.batchContinuationBaseline).toBeUndefined();
  });

  it("stops tracking a continuation once the draft is cleared", () => {
    beginContinuation();
    useIssueDraftStore.getState().clearDraft();
    expect(useIssueDraftStore.getState().batchContinuationBaseline).toBeUndefined();

    useIssueDraftStore.getState().setDraft({ status: "in_progress" });
    expect(useIssueDraftStore.getState().draft.status).toBe("in_progress");
    expect(useIssueDraftStore.getState().hasDraft()).toBe(false);
  });
});

describe("issue draft store — legacy rehydrate", () => {
  beforeEach(() => {
    localStorage.clear();
    setCurrentWorkspace(null, null);
  });

  afterEach(() => {
    setCurrentWorkspace(null, null);
  });

  it("migrates a pre-MUL-5181 flat draft cleanly", async () => {
    localStorage.setItem(
      "multica_issue_draft:acme",
      JSON.stringify({
        state: {
          draft: {
            title: "legacy",
            description: "body",
            status: "todo",
            priority: "high",
            projectId: "project-1",
            startDate: null,
            dueDate: "2026-08-01",
            labelIds: ["label-1"],
            propertyValues: { "property-1": "option-1" },
          },
        },
        version: 0,
      }),
    );

    setCurrentWorkspace("acme", "ws_a");
    await flush();
    await flush();

    const { draft } = useIssueDraftStore.getState();
    expect(draft.title).toBe("legacy");
    expect(draft.description).toBe("body");
    expect(draft.status).toBe("todo");
    expect(draft.labelIds).toEqual(["label-1"]);
    expect(draft.propertyValues).toEqual({ "property-1": "option-1" });
    expect(draft.projectId).toBe("project-1");
    expect(draft.priority).toBe("high");
    expect(draft.dueDate).toBe("2026-08-01");
    expect(draft.attachments).toEqual([]);
  });

  it("migrates a MUL-5181 dual-slot agent draft without losing prompt or actor", async () => {
    localStorage.setItem(
      "multica_issue_draft:beta",
      JSON.stringify({
        state: {
          draft: {
            shared: { projectId: "project-2", priority: "urgent" },
            manual: { title: "" },
            agent: { prompt: "keep my agent prompt", actorType: "squad", actorId: "squad-1" },
            activeMode: "agent",
          },
        },
        version: 0,
      }),
    );

    setCurrentWorkspace("beta", "ws_b");
    await flush();
    await flush();

    const { draft } = useIssueDraftStore.getState();
    expect(draft.projectId).toBe("project-2");
    expect(draft.priority).toBe("urgent");
    expect(draft.description).toBe("keep my agent prompt");
    expect(draft.assigneeType).toBe("squad");
    expect(draft.assigneeId).toBe("squad-1");
    expect(draft.title).toBe("");
    expect(draft.status).toBe("todo");
  });

  it("normalizes pre-L2 nested attachments and drops stale uploading placeholders", async () => {
    localStorage.setItem(
      "multica_issue_draft:gamma",
      JSON.stringify({
        state: {
          draft: {
            shared: {
              attachments: [
                {
                  id: "att-1",
                  filename: "old.png",
                  url: "https://cdn.example.test/old.png",
                  size_bytes: 7,
                  content_type: "image/png",
                },
                {
                  clientUploadId: "c-flight",
                  status: "uploading",
                  filename: "mid.png",
                  size: 9,
                },
              ],
            },
            manual: {},
            agent: {},
            activeMode: "manual",
          },
        },
        version: 0,
      }),
    );

    setCurrentWorkspace("gamma", "ws_c");
    await flush();
    await flush();

    const { attachments } = useIssueDraftStore.getState().draft;
    expect(attachments.map((u) => u.status)).toEqual(["uploaded"]);
    expect(attachments[0]?.filename).toBe("old.png");
  });
});

describe("issue draft store — hasDraft upload semantics & logout cleanup", () => {
  beforeEach(() => {
    localStorage.clear();
    setCurrentWorkspace(null, null);
    useIssueDraftStore.setState(RESET_STATE);
  });

  afterEach(() => {
    setCurrentWorkspace(null, null);
  });

  const placeholder = (status: "uploading" | "uploaded" | "failed" | "interrupted") =>
    ({
      clientUploadId: `c-${status}`,
      status,
      filename: "f.png",
      size: 1,
      ...(status === "uploaded"
        ? {
            attachment: {
              id: "att-1",
              filename: "f.png",
              url: "https://cdn.example.test/f.png",
            },
          }
        : {}),
    }) as never;

  it("counts uploaded and uploading entries as recoverable draft intent", () => {
    const { setDraft, hasDraft } = useIssueDraftStore.getState();
    setDraft({ attachments: [placeholder("uploading")] });
    expect(hasDraft()).toBe(true);
    setDraft({ attachments: [placeholder("uploaded")] });
    expect(hasDraft()).toBe(true);
  });

  it("ignores failed/interrupted remnants so they cannot pin the sidebar dot", () => {
    const { setDraft, hasDraft } = useIssueDraftStore.getState();
    setDraft({ attachments: [placeholder("failed"), placeholder("interrupted")] });
    expect(hasDraft()).toBe(false);
  });

  it("registered reset wipes the last-assignee preference and leaves no persisted key", async () => {
    setCurrentWorkspace("acme", "ws_a");
    await flush();
    await flush();

    const { setDraft, setLastAssignee } = useIssueDraftStore.getState();
    setDraft({ title: "secret wip", assigneeType: "member", assigneeId: "alice" });
    setLastAssignee("member", "alice");
    expect(localStorage.getItem("multica_issue_draft:acme")).not.toBeNull();

    resetAllRegisteredDrafts();
    clearWorkspaceStorage(defaultStorage, "acme");

    const state = useIssueDraftStore.getState();
    expect(state.lastAssigneeType).toBeUndefined();
    expect(state.lastAssigneeId).toBeUndefined();
    expect(state.draft.assigneeType).toBeUndefined();
    expect(state.draft.assigneeId).toBeUndefined();
    expect(localStorage.getItem("multica_issue_draft:acme")).toBeNull();
  });
});
