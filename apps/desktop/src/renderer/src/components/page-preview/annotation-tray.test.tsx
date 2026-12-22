import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { PageAnnotation } from "@shared/element-grab/grab-types";
import { IssuePageAnnotations } from "./issue-page-annotations";
import { usePageAnnotations } from "@multica/views/platform";
import { useAnnotationStore } from "@/stores/annotation-store";

const mocks = vi.hoisted(() => ({ send: vi.fn(), upload: vi.fn(), issue: vi.fn(), success: vi.fn(), error: vi.fn() }));
vi.mock("@multica/views/i18n", () => ({ useT: () => ({ t: () => "Send notes" }) }));
vi.mock("@multica/core/api", () => ({ getApi: () => ({ uploadFile: mocks.upload }) }));
vi.mock("@multica/core/issues/mutations", () => ({ useCreateComment: (id: string) => {
  mocks.issue(id);
  return { mutateAsync: mocks.send };
} }));
vi.mock("sonner", () => ({ toast: { success: mocks.success, error: mocks.error } }));
vi.mock("@shared/element-grab/format-annotation", () => ({ formatAnnotationIssue: () => ({ description: "Captured note" }) }));

afterEach(() => { cleanup(); vi.resetAllMocks(); useAnnotationStore.setState({ annotations: [] }); });

const note = { id: "note", tabId: "tab:issue", payload: { target: { tagName: "button" } }, screenshot: null } as PageAnnotation;

describe("annotation comments", () => {
  function Composer() {
    const notes = usePageAnnotations("current-issue");
    return <div data-mc="comment-composer">{notes?.render(false)}<button onClick={async () => {
      try {
        const prepared = await notes!.prepare();
        await mocks.send(notes!.compose("Comment text"), prepared.attachments);
        prepared.accepted();
        mocks.success();
      } catch { mocks.error("Offline"); }
    }}>Send</button></div>;
  }
  it("sends to the current issue and completes cleanup after the tray unmounts", async () => {
    let finish!: () => void;
    mocks.send.mockImplementation(() => new Promise<void>((resolve) => { finish = resolve; }));
    useAnnotationStore.setState({ annotations: [note] });
    const view = render(<IssuePageAnnotations issueId="current-issue" annotationKey="tab:issue"><Composer /></IssuePageAnnotations>);
    expect(screen.queryByRole("textbox")).toBeNull();
    expect(screen.getByRole("button", { name: "Send notes" }).closest('[data-mc="comment-composer"]')).not.toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(mocks.send).toHaveBeenCalledWith("Comment text\n\nCaptured note", []));
    view.unmount();
    await act(async () => finish());
    expect(useAnnotationStore.getState().annotations).toEqual([]);
    expect(mocks.success).toHaveBeenCalled();
  });

  it("retains drafts after a comment failure", async () => {
    mocks.send.mockRejectedValue(new Error("Offline"));
    useAnnotationStore.setState({ annotations: [note] });
    render(<IssuePageAnnotations issueId="current-issue" annotationKey="tab:issue"><Composer /></IssuePageAnnotations>);
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(mocks.error).toHaveBeenCalledWith("Offline"));
    expect(useAnnotationStore.getState().annotations).toEqual([note]);
  });
});
