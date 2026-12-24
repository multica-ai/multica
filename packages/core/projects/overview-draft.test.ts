// @vitest-environment node
import { QueryClient } from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { api, ApiError } from "../api";
import { projectKeys } from "./queries";
import type { Project } from "../types";
import { createOverviewDraft } from "./overview-draft";

vi.mock("../api", async (importOriginal) => ({
  ...await importOriginal<typeof import("../api")>(),
  api: { updateProject: vi.fn(), getProject: vi.fn() },
}));

function project(revision: number, description: string) {
  return { id: "p", description_revision: revision, description } as Project;
}

function setup() {
  const qc = new QueryClient();
  const key = projectKeys.detail("ws", "p");
  const initial = project(1, "base");
  qc.setQueryData(key, initial);
  return {
    ...createOverviewDraft(qc, "ws", "p"),
    initial,
    current: () => qc.getQueryData<Project>(key),
    push: (value: Project) => qc.setQueryData(key, value),
    update: vi.mocked(api.updateProject),
  };
}

afterEach(() => { vi.resetAllMocks(); });

describe("Project overview writer", () => {
  it("coalesces edits during a save and advances the revision before the next write", async () => {
    const { draft, initial, edit, update, current } = setup();
    let resolve!: (p: Project) => void;
    update.mockReturnValueOnce(new Promise<Project>((done) => { resolve = done; }))
      .mockResolvedValueOnce(project(3, "last"));
    edit("first", "base", initial);
    edit("second", "base", initial);
    edit("last", "base", initial);
    expect(update).toHaveBeenCalledTimes(1);
    expect(draft.getState()).toMatchObject({ status: "saving", text: "last" });
    resolve(project(2, "first"));
    await vi.waitFor(() => expect(draft.getState().status).toBe("idle"));
    expect(update).toHaveBeenCalledTimes(2);
    expect(update).toHaveBeenLastCalledWith("p", { description: "last", expected_description_revision: 2 });
    expect(current()).toEqual(project(3, "last"));
  });

  it("keeps my draft on a realtime edit while the editor is debouncing and supports discarding it", () => {
    const { draft, initial, edit, discard, update, push, current } = setup();
    push(project(2, "theirs"));
    edit("mine", "base", initial);
    expect(draft.getState()).toMatchObject({ status: "conflict", text: "mine" });
    edit("mine again", "base", initial);
    expect(update).not.toHaveBeenCalled();
    discard();
    expect(draft.getState()).toMatchObject({ status: "idle", text: null });
    expect(current()?.description).toBe("theirs");
  });

  it("never silently overwrites a newer revision on conflict or after another edit during comparison", async () => {
    const { draft, initial, edit, update, current, retry } = setup();
    update.mockRejectedValueOnce(new ApiError("stale", 409, "Conflict"))
      .mockRejectedValueOnce(new ApiError("stale again", 409, "Conflict"))
      .mockResolvedValueOnce(project(4, "mine"));
    vi.mocked(api.getProject).mockResolvedValueOnce(project(2, "theirs"))
      .mockResolvedValueOnce(project(3, "newer"));
    edit("mine", "base", initial);
    await vi.waitFor(() => expect(draft.getState().status).toBe("conflict"));
    expect(current()?.description).toBe("theirs");
    expect(update).toHaveBeenCalledTimes(1);
    await retry("mine", 2);
    expect(draft.getState()).toMatchObject({ status: "conflict", text: "mine" });
    expect(current()?.description).toBe("newer");
    await retry("mine", 3);
    expect(update.mock.calls.map(([, data]) => data.expected_description_revision)).toEqual([1, 2, 3]);
    expect(draft.getState()).toMatchObject({ status: "idle", acknowledged: 4 });
  });

  it("accepts debounced typing started during 'save mine' but still detects the next remote edit", async () => {
    const { draft, initial, edit, update, current, push, retry } = setup();
    push(project(2, "theirs"));
    edit("mine", "base", initial);
    expect(draft.getState().status).toBe("conflict");
    update.mockResolvedValueOnce(project(3, "mine + flushed"))
      .mockResolvedValueOnce(project(4, "mine + typing"));
    // Clicking Save flushes a pending change. A keystroke during that PUT
    // still has the comparison draft as its base when its debounce fires.
    await retry("mine + flushed", 2);
    edit("mine + typing", "mine", current()!);
    expect(update).toHaveBeenLastCalledWith("p", {
      description: "mine + typing", expected_description_revision: 3,
    });
    await vi.waitFor(() => expect(draft.getState().status).toBe("idle"));
    push(project(5, "another edit"));
    edit("still typing", "mine", current()!);
    expect(draft.getState()).toMatchObject({ text: "still typing", status: "conflict" });
    expect(update).toHaveBeenCalledTimes(2);
  });

  it("retains unsaved text after a network failure and retries with its original revision", async () => {
    const { draft, initial, edit, update, retry } = setup();
    update.mockRejectedValueOnce(new Error("offline")).mockResolvedValueOnce(project(2, "revised"));
    edit("mine", "base", initial);
    await vi.waitFor(() => expect(draft.getState().status).toBe("error"));
    edit("revised", "base", initial);
    expect(draft.getState().text).toBe("revised");
    expect(update).toHaveBeenCalledTimes(1);
    await retry("revised");
    expect(update).toHaveBeenLastCalledWith("p", { description: "revised", expected_description_revision: 1 });
  });

  describe("when a save gets no answer", () => {
    const lost = () => Promise.reject(new TypeError("No answer"));

    it("goes on from it once the server turns out to have it", async () => {
      const { draft, initial, edit, update, current } = setup();
      update.mockImplementationOnce(lost).mockResolvedValueOnce(project(3, "mine, longer"));
      vi.mocked(api.getProject).mockImplementationOnce(async () => {
        edit("mine, longer", "base", initial);
        return project(2, "mine");
      });
      edit("mine", "base", initial);
      await vi.waitFor(() => expect(draft.getState().status).toBe("idle"));
      expect(update).toHaveBeenLastCalledWith("p", { description: "mine, longer", expected_description_revision: 2 });
      expect(current()).toEqual(project(3, "mine, longer"));
    });

    it("has nothing left to send when that was the latest text", async () => {
      const { draft, initial, edit, update, current } = setup();
      update.mockImplementationOnce(lost);
      vi.mocked(api.getProject).mockResolvedValueOnce(project(2, "mine"));
      edit("mine", "base", initial);
      await vi.waitFor(() => expect(draft.getState()).toMatchObject({ status: "idle", acknowledged: 2 }));
      expect(update).toHaveBeenCalledTimes(1);
      expect(current()?.description).toBe("mine");
    });

    it("does not call it a conflict when it arrives before the retry", async () => {
      const { draft, initial, edit, update, retry } = setup();
      update.mockImplementationOnce(lost)
        .mockRejectedValueOnce(new ApiError("stale", 409, "Conflict"))
        .mockResolvedValueOnce(project(3, "mine, longer"));
      vi.mocked(api.getProject).mockResolvedValueOnce(project(1, "base")).mockResolvedValueOnce(project(2, "mine"));
      edit("mine", "base", initial);
      await vi.waitFor(() => expect(draft.getState().status).toBe("error"));
      edit("mine, longer", "base", initial);
      await retry("mine, longer");
      expect(update.mock.calls.map(([, data]) => data.expected_description_revision)).toEqual([1, 1, 2]);
      expect(draft.getState()).toMatchObject({ status: "idle", acknowledged: 3 });
    });

    it("still reports what someone else wrote", async () => {
      const { draft, initial, edit, update, retry } = setup();
      update.mockImplementationOnce(lost).mockRejectedValueOnce(new ApiError("stale", 409, "Conflict"));
      vi.mocked(api.getProject).mockResolvedValue(project(2, "theirs"));
      edit("mine", "base", initial);
      await vi.waitFor(() => expect(draft.getState().status).toBe("error"));
      await retry("mine");
      expect(draft.getState()).toMatchObject({ status: "conflict", text: "mine" });
    });
  });

  it("does not roll back a realtime update that overtook a successful response", async () => {
    const { draft, initial, edit, update, push, current } = setup();
    update.mockResolvedValueOnce(project(2, "mine"));
    edit("mine", "base", initial);
    push(project(3, "latest"));
    await vi.waitFor(() => expect(draft.getState().status).toBe("idle"));
    expect(current()).toEqual(project(3, "latest"));
  });
});
