// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import type { PageAnnotation } from "@shared/element-grab/grab-types";
import { useAnnotationStore } from "./annotation-store";
const mocks = vi.hoisted(() => ({ upload: vi.fn(), remove: vi.fn() }));
vi.mock("@multica/core/api", () => ({ getApi: () => ({ uploadFile: mocks.upload, deleteAttachment: mocks.remove }) }));
afterEach(() => { useAnnotationStore.setState({ annotations: [] }); vi.resetAllMocks(); });
const note = (id: string) => ({ id, tabId: "issue:one", screenshot: { id: `attachment-${id}`, issue_id: null, comment_id: null } }) as PageAnnotation;
describe("annotation attachment ownership", () => {
  it("removes drafts immediately and ignores failed attachment cleanup", async () => {
    mocks.remove.mockRejectedValue(new Error("404"));
    useAnnotationStore.setState({ annotations: [note("one"), note("two")] });
    useAnnotationStore.getState().remove("one");
    expect(useAnnotationStore.getState().annotations.map((a) => a.id)).toEqual(["two"]);
    expect(mocks.remove).toHaveBeenCalledWith("attachment-one", undefined);
    await Promise.resolve();
  });
  it("cleans discarded drafts but never accepted comment attachments", () => {
    mocks.remove.mockResolvedValue(undefined);
    useAnnotationStore.setState({ annotations: [note("one"), note("two")] });
    useAnnotationStore.getState().removeMany(["one"]);
    expect(mocks.remove).not.toHaveBeenCalled();
    useAnnotationStore.getState().removeTab("issue:one");
    expect(mocks.remove).toHaveBeenCalledTimes(1);
    expect(mocks.remove).toHaveBeenCalledWith("attachment-two", undefined);
  });
  it("does not delete missing or already bound attachments", () => {
    const bound = note("bound"); bound.screenshot!.comment_id = "comment";
    useAnnotationStore.setState({ annotations: [bound, { ...note("empty"), screenshot: null }] });
    useAnnotationStore.getState().removeTab("issue:one");
    expect(mocks.remove).not.toHaveBeenCalled();
  });
  it("cleans uploads completing after their note was removed, without persisting bytes", async () => {
    let finish!: (value: unknown) => void;
    mocks.upload.mockImplementation(() => new Promise((resolve) => { finish = resolve; }));
    mocks.remove.mockResolvedValue(undefined);
    const added = useAnnotationStore.getState().add({ tabId: "issue:one", payload: {} as PageAnnotation["payload"],
      screenshot: { mimeType: "image/png", dataUrl: "data:image/png;base64,YQ==", width: 1, height: 1 } })!;
    expect(JSON.stringify(useAnnotationStore.getState().annotations)).not.toContain("base64");
    expect(mocks.upload.mock.calls[0]).toHaveLength(1);
    useAnnotationStore.getState().remove(added.id);
    finish({ id: "late", issue_id: null, comment_id: null });
    await vi.waitFor(() => expect(mocks.remove).toHaveBeenCalledWith("late", undefined));
  });
  it("retains failed captures for retry and strips temporary download URLs", async () => {
    mocks.upload.mockRejectedValueOnce(new Error("offline"));
    const added = useAnnotationStore.getState().add({ tabId: "issue:retry", payload: {} as PageAnnotation["payload"],
      screenshot: { mimeType: "image/png", dataUrl: "data:image/png;base64,YQ==", width: 1, height: 1 } })!;
    await vi.waitFor(() => expect(useAnnotationStore.getState().annotations[0].screenshotStatus).toBe("failed"));
    mocks.upload.mockResolvedValueOnce({ id: "retried", download_url: "https://temporary.example/signed" });
    await useAnnotationStore.getState().retry(added.id);
    expect(mocks.upload).toHaveBeenCalledTimes(2);
    expect(useAnnotationStore.getState().annotations[0].screenshot?.id).toBe("retried");
    expect(JSON.stringify(useAnnotationStore.getState().annotations)).not.toContain("temporary.example");
    expect(useAnnotationStore.getState().annotations[0].screenshotStatus).toBeUndefined();
  });
});
