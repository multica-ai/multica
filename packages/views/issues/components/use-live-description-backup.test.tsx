import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as Y from "yjs";
import type { DocCollabState } from "../../docs/components/use-doc-collab";
import { useLiveDescriptionBackup } from "./use-live-description-backup";

vi.mock("../../docs/components/use-doc-collab", () => ({
  sharedMarkdown: (document: Y.Doc) => document.getText("t").toString(),
}));

type Live = Extract<DocCollabState, { mode: "live" }>;

function setup() {
  const document = new Y.Doc();
  const session = { unsentEdits: false };
  const collaboration = { document };
  const hasUnsentEdits = () => session.unsentEdits;
  const keep = vi.fn();
  const discard = vi.fn();
  const live = (unsent: boolean) => ({ mode: "live", collaboration, unsent, hasUnsentEdits }) as unknown as Live;
  const hook = renderHook(({ state }) => useLiveDescriptionBackup(state, "Saved", { keep, discard }, (text) => (text.includes("two") ? ["file-2"] : [])), {
    initialProps: { state: live(false) as Live | null },
  });
  const type = (text: string) => {
    session.unsentEdits = true;
    act(() => document.getText("t").insert(document.getText("t").length, text));
  };
  return { ...hook, session, keep, discard, live, type };
}

beforeEach(() => vi.useFakeTimers());
afterEach(() => vi.useRealTimers());

describe("useLiveDescriptionBackup", () => {
  it("copies what is typed without a connection, and drops the copy once it is sent", () => {
    const { rerender, session, keep, discard, live, type } = setup();
    type("One");
    expect(keep).not.toHaveBeenCalled();
    rerender({ state: live(true) });
    expect(keep).toHaveBeenLastCalledWith({ text: "One", base: "Saved", attachmentIds: [] });

    type(" two");
    act(() => vi.advanceTimersByTime(500));
    expect(keep).toHaveBeenLastCalledWith({ text: "One two", base: "Saved", attachmentIds: ["file-2"] });

    session.unsentEdits = false;
    rerender({ state: live(false) });
    expect(discard).toHaveBeenCalledOnce();
  });

  it("leaves text from a failed save alone while the live session has nothing of its own", () => {
    const { rerender, discard, live } = setup();
    rerender({ state: live(false) });
    expect(discard).not.toHaveBeenCalled();
  });

  it("copies the last edits when the page goes before the next copy", () => {
    const { rerender, unmount, keep, live, type } = setup();
    type("One");
    rerender({ state: live(true) });
    type(" two");
    unmount();
    expect(keep).toHaveBeenLastCalledWith({ text: "One two", base: "Saved", attachmentIds: ["file-2"] });
  });

  it("copies unsent edits when the page closes, even while connected", () => {
    const { keep, type } = setup();
    window.dispatchEvent(new Event("pagehide"));
    expect(keep).not.toHaveBeenCalled();
    type("One");
    window.dispatchEvent(new Event("pagehide"));
    expect(keep).toHaveBeenLastCalledWith({ text: "One", base: "Saved", attachmentIds: [] });
  });
});
