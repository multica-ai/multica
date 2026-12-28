// @vitest-environment node
import { beforeEach, describe, expect, it } from "vitest";
import { resetAllRegisteredDrafts } from "../../drafts/cleanup-registry";
import type { AgentQuestionItem } from "../../types";
import { QUESTION_OTHER_OPTION, sanitizeQuestionDraft, useQuestionDraftStore } from "./question-draft-store";

const picked = { step: 0, drafts: { q: { selected: ["a"], other: "" } } };
const { setCard, clearCard } = useQuestionDraftStore.getState();
const keys = () => Object.keys(useQuestionDraftStore.getState().cards);

describe("question draft store", () => {
  beforeEach(() => resetAllRegisteredDrafts());

  it("keeps at most 100 cards and evicts the least recently edited", () => {
    for (let i = 0; i < 100; i++) setCard(`card-${i}`, picked);
    setCard("card-0", picked);
    setCard("card-100", picked);
    expect(keys()).toHaveLength(100);
    expect(keys()).toContain("card-0");
    expect(keys()).not.toContain("card-1");
  });

  it("drops a card with nothing left to restore, on clear, and on logout", () => {
    setCard("emptied", picked);
    setCard("emptied", { step: 0, drafts: { q: { selected: [], other: " " } } });
    setCard("cleared", picked);
    clearCard("cleared");
    expect(keys()).toEqual([]);

    setCard("kept", { step: 1, drafts: {} });
    expect(keys()).toEqual(["kept"]);
    setCard("note-only", { step: 0, drafts: {}, note: "extra context" });
    expect(keys()).toContain("note-only");
    setCard("note-only", { step: 0, drafts: {}, note: "   " });
    expect(keys()).not.toContain("note-only");
    resetAllRegisteredDrafts();
    expect(keys()).toEqual([]);
  });

  it("preserves a card-level supplemental note when sanitizing drafts", () => {
    const option = (id: string) => ({ id, label: id });
    const questions: AgentQuestionItem[] = [
      { id: "one", type: "single", title: "One", options: [option("a"), option("b")], allow_other: false },
    ];
    expect(
      sanitizeQuestionDraft({ step: 0, drafts: {}, note: "keep this note" }, questions),
    ).toEqual({ step: 0, drafts: {}, note: "keep this note" });
  });

  it("fits a stored draft to the current questions", () => {
    const option = (id: string) => ({ id, label: id });
    const questions: AgentQuestionItem[] = [
      { id: "one", type: "single", title: "One", options: [option("a"), option("b")], allow_other: false },
      { id: "many", type: "multiple", title: "Many", options: [option("a")], allow_other: true },
    ];
    expect(
      sanitizeQuestionDraft(
        {
          step: 7,
          drafts: {
            one: { selected: ["gone", "b", "a"], other: "not offered" },
            many: { selected: ["a", "a", QUESTION_OTHER_OPTION], other: "note" },
            removed: { selected: ["a"], other: "" },
          },
        },
        questions,
      ),
    ).toEqual({
      step: 1,
      drafts: {
        one: { selected: ["b"], other: "" },
        many: { selected: ["a", QUESTION_OTHER_OPTION], other: "note" },
      },
    });
  });
});
