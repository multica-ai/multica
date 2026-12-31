// @vitest-environment jsdom
import { useEffect, useLayoutEffect, useMemo, useRef, type ReactNode } from "react";
import { describe, expect, it, vi } from "vitest";
import { act, render } from "@testing-library/react";
import { I18nProvider } from "@multica/core/i18n/react";
import type { DraftUpload } from "@multica/core/drafts";
import type { UploadResult } from "@multica/core/hooks/use-file-upload";
import type { Attachment } from "@multica/core/types";
import enCommon from "../locales/en/common.json";
import enEditor from "../locales/en/editor.json";
import { markPastedTextFile, PASTED_TEXT_FILENAME } from "./extensions/file-upload";
import type { ContentEditorRef } from "./content-editor";
import type { UploadGate } from "./use-upload-gate";
import {
  useCoordinatedUploads,
  __liveEditorRegistryKeysForTest,
  type UploadDraftBinding,
} from "./use-coordinated-uploads";

// The coordinator (MUL-5181 L2) is what actually performs the request; tests
// drive an upload's outcome by controlling THAT promise.
const mockApiUploadFile = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/api", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/api")>("@multica/core/api");
  return { ApiError: actual.ApiError, api: { uploadFile: mockApiUploadFile } };
});
const mockToastError = vi.hoisted(() => vi.fn());
vi.mock("sonner", () => ({ toast: { error: mockToastError, success: vi.fn() } }));

const TEST_RESOURCES = { en: { common: enCommon, editor: enEditor } };

const inertGate: UploadGate = {
  uploading: false,
  onUploadingChange: () => {},
  isBlocked: () => false,
};

function makeBinding(key: string): UploadDraftBinding {
  return {
    registryKey: key,
    getUploads: () => [],
    addUpload: () => {},
    settleUpload: () => {},
    failUpload: () => {},
    removeUpload: () => {},
    getBody: () => "",
    appendToBody: () => {},
  };
}

function HookHost({ registryKey }: { registryKey: string }) {
  const editorRef = useRef<ContentEditorRef | null>(null);
  const binding = useMemo(() => makeBinding(registryKey), [registryKey]);
  useCoordinatedUploads(binding, [], {}, inertGate, editorRef);
  return null;
}

/**
 * Captures the registry from a PARENT layout effect: layout effects run
 * child-first within a commit, so at capture time the hook's registration for
 * this commit must already be visible. A passive registration would not be —
 * it flushes a task later, which is exactly the settle window where a
 * write-back for the old key can insert into an editor already holding the
 * new draft's document (chat's pinned-switch adopts in layout).
 */
function CaptureAfterCommit({
  registryKey,
  capture,
  children,
}: {
  registryKey: string;
  capture: (keys: string[]) => void;
  children: ReactNode;
}) {
  useLayoutEffect(() => {
    capture(__liveEditorRegistryKeysForTest());
  }, [registryKey, capture]);
  return <>{children}</>;
}

function Probe({ registryKey, capture }: { registryKey: string; capture: (keys: string[]) => void }) {
  return (
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      <CaptureAfterCommit registryKey={registryKey} capture={capture}>
        <HookHost registryKey={registryKey} />
      </CaptureAfterCommit>
    </I18nProvider>
  );
}

describe("useCoordinatedUploads live-editor registry timing", () => {
  it("registers within the commit (layout), so a key switch is visible before any task runs", () => {
    const captures: string[][] = [];
    const capture = (keys: string[]) => captures.push(keys);

    const view = render(<Probe registryKey="probe:a" capture={capture} />);
    expect(captures.at(-1)).toContain("probe:a");

    view.rerender(<Probe registryKey="probe:b" capture={capture} />);

    // At the parent's layout effect of the SWITCH commit, the registry must
    // already point at the new key and no longer at the old one. A passive
    // registration fails both assertions here.
    expect(captures.at(-1)).toContain("probe:b");
    expect(captures.at(-1)).not.toContain("probe:a");

    view.unmount();
    expect(__liveEditorRegistryKeysForTest()).not.toContain("probe:b");
  });
});

/**
 * A store-backed binding, in memory. Real enough for the write-back paths,
 * which only ever go through these accessors — and, like the real ones, still
 * callable after the component that started the upload is gone.
 */
function makeRecordingBinding(key: string) {
  const state = { uploads: [] as DraftUpload[], body: "" };
  const binding: UploadDraftBinding = {
    registryKey: key,
    getUploads: () => state.uploads,
    addUpload: (upload) => {
      state.uploads = [...state.uploads, upload];
    },
    settleUpload: () => {},
    failUpload: () => {},
    removeUpload: (clientUploadId) => {
      state.uploads = state.uploads.filter((u) => u.clientUploadId !== clientUploadId);
    },
    getBody: () => state.body,
    appendToBody: (markdown) => {
      state.body = state.body ? `${state.body}\n\n${markdown}` : markdown;
    },
  };
  return { binding, state };
}

function UploadHost({
  binding,
  expose,
}: {
  binding: UploadDraftBinding;
  expose: (upload: (file: File) => Promise<UploadResult | null>) => void;
}) {
  const editorRef = useRef<ContentEditorRef | null>(null);
  const { handleUpload } = useCoordinatedUploads(binding, [], {}, inertGate, editorRef);
  useEffect(() => {
    expose(handleUpload);
  }, [handleUpload, expose]);
  return null;
}

/**
 * Paste-as-file recovery lives here, not in a composer test, because the hook
 * is the single responder for it: the upload outlives its mount, so no editor
 * can own the failure path. Chat and the issue comment editors opt into
 * paste-as-file (`pasteAsFileThreshold`), each at its own threshold, but the
 * recovery contract is the hook's regardless of which surface turns it on.
 */
describe("useCoordinatedUploads paste-as-file recovery", () => {
  it("puts a failed paste's source text back into the persisted body after the mount dies", async () => {
    const pastedText = "a long pasted wall of text that became an attachment";
    const { binding, state } = makeRecordingBinding("probe:paste");
    let upload!: (file: File) => Promise<UploadResult | null>;

    let rejectUpload!: (err: Error) => void;
    mockApiUploadFile.mockImplementationOnce(
      () =>
        new Promise<Attachment>((_resolve, reject) => {
          rejectUpload = reject;
        }),
    );

    const view = render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <UploadHost
          binding={binding}
          expose={(fn) => {
            upload = fn;
          }}
        />
      </I18nProvider>,
    );

    await act(async () => {
      void upload(
        markPastedTextFile(
          new File([pastedText], PASTED_TEXT_FILENAME, { type: "text/plain" }),
          pastedText,
        ),
      );
    });
    expect(state.uploads).toHaveLength(1);

    view.unmount();
    await act(async () => {
      rejectUpload(new Error("upload failed"));
      await Promise.resolve();
    });

    // A dropped file survives a failed upload on disk; this text does not exist
    // anywhere else — it was never written into the document — so the draft
    // must get it back rather than keep a chip standing in for content the
    // user can never recover.
    expect(state.body).toContain(pastedText);
    expect(state.uploads).toHaveLength(0);
  });
});

/**
 * A file the attachment storage limit refused (MUL-9489) is reported by the
 * composer's notice, not the generic failure toast, and the next upload that
 * goes through clears it.
 */
describe("useCoordinatedUploads storage limit", () => {
  function RefusalHost({
    binding,
    expose,
  }: {
    binding: UploadDraftBinding;
    expose: (api: ReturnType<typeof useCoordinatedUploads>) => void;
  }) {
    const editorRef = useRef<ContentEditorRef | null>(null);
    const uploads = useCoordinatedUploads(binding, [], {}, inertGate, editorRef);
    useEffect(() => {
      expose(uploads);
    });
    return null;
  }

  it("holds the refusal for the notice instead of toasting", async () => {
    const { ApiError } = await vi.importActual<typeof import("@multica/core/api")>("@multica/core/api");
    const { binding, state } = makeRecordingBinding("probe:storage");
    let latest!: ReturnType<typeof useCoordinatedUploads>;
    mockToastError.mockReset();
    mockApiUploadFile.mockRejectedValueOnce(
      new ApiError("full", 403, "Forbidden", {
        code: "storage_limit_reached",
        used_bytes: 1_000_000_000,
        limit_bytes: 1_000_000_000,
      }),
    );

    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <RefusalHost binding={binding} expose={(u) => { latest = u; }} />
      </I18nProvider>,
    );
    const refused = new File(["x"], "design-v3.fig");
    await act(async () => {
      await latest.handleUpload(refused);
    });

    // The refused file stays with the refusal so the notice can retry it.
    expect(latest.storageRefusal).toEqual({
      filename: "design-v3.fig",
      usedBytes: 1_000_000_000,
      limitBytes: 1_000_000_000,
      file: refused,
    });
    expect(mockToastError).not.toHaveBeenCalled();
    expect(state.uploads).toHaveLength(0);

    mockApiUploadFile.mockResolvedValueOnce({ id: "att-1", url: "https://cdn/x", filename: "ok.png" } as Attachment);
    await act(async () => {
      await latest.handleUpload(new File(["x"], "ok.png"));
    });
    expect(latest.storageRefusal).toBeNull();
  });

  it("still toasts every other failure", async () => {
    const { binding } = makeRecordingBinding("probe:other");
    let latest!: ReturnType<typeof useCoordinatedUploads>;
    mockToastError.mockReset();
    mockApiUploadFile.mockRejectedValueOnce(new Error("network down"));

    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <RefusalHost binding={binding} expose={(u) => { latest = u; }} />
      </I18nProvider>,
    );
    await act(async () => {
      await latest.handleUpload(new File(["x"], "a.png"));
    });
    expect(latest.storageRefusal).toBeNull();
    expect(mockToastError).toHaveBeenCalledTimes(1);
  });
});
