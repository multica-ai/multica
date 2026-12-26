import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { TimelineEntry } from "@multica/core/types";
import { resetAllRegisteredDrafts } from "@multica/core/drafts";
import { configStore } from "@multica/core/config";
import { setCurrentWorkspace } from "@multica/core/platform";
import { issueKeys } from "@multica/core/issues/queries";
import { ApiError } from "@multica/core/api";
import { renderWithI18n } from "../../test/i18n";

const mutateAsync = vi.fn();
let isPending = false;
const dismissAsync = vi.fn();

vi.mock("@multica/core/issues/mutations", () => ({
  useAnswerCommentQuestion: () => ({ mutateAsync }),
  useDismissCommentQuestion: () => ({ mutateAsync: dismissAsync }),
  usePendingQuestionRequest: () => (isPending ? "answer" : null),
}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "Elon" }),
}));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));
const toastWarning = vi.fn();
const toastError = vi.fn();
vi.mock("sonner", () => ({
  toast: { warning: (...args: unknown[]) => toastWarning(...args), error: (...args: unknown[]) => toastError(...args) },
}));
vi.mock("../../editor", () => ({
  ReadonlyContent: ({ content }: { content: string }) => <div data-testid="markdown">{content}</div>,
}));

import { CommentBodyContent } from "./agent-question-card";
import { OpenQuestionVisibilityProvider } from "../hooks/use-offscreen-open-question";
import { QuestionAnnotationsProvider } from "./question-annotations";
import { useCommentDraftStore } from "@multica/core/issues/stores";

const ISSUE = "issue-1";

function questionEntry(extra: Partial<TimelineEntry> = {}): TimelineEntry {
  return {
    type: "comment",
    id: "q-1",
    actor_type: "agent",
    actor_id: "agent-1",
    content: "markdown copy of the question",
    parent_id: "c-0",
    created_at: "2026-12-16T08:00:00Z",
    question: {
      text: "The filter decides how the export is built.",
      questions: [
        {
          id: "scope",
          type: "single",
          title: "Which orders should the export include?",
          options: [
            { id: "filtered", label: "Current filter", recommended: true },
            { id: "all", label: "All orders", description: "Built in the background" },
          ],
          allow_other: true,
        },
        {
          id: "fields",
          type: "multiple",
          title: "Which extra columns?",
          options: [
            { id: "items", label: "Items" },
            { id: "refund", label: "Refund status" },
          ],
          allow_other: false,
        },
      ],
    },
    ...extra,
  };
}

function render(entry: TimelineEntry, timeline: TimelineEntry[] = [entry], issueId = ISSUE) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryData(issueKeys.timeline(issueId), timeline);
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <CommentBodyContent issueId={issueId} entry={entry} />
    </QueryClientProvider>,
  );
}

describe("agent question card", () => {
  beforeEach(() => {
    setCurrentWorkspace("ws-a", "ws-id-a");
    resetAllRegisteredDrafts();
    configStore.getState().setQuestionDismissSupported(true);
    mutateAsync.mockReset();
    mutateAsync.mockResolvedValue({});
    dismissAsync.mockReset();
    dismissAsync.mockResolvedValue({});
    toastWarning.mockReset();
    toastError.mockReset();
    isPending = false;
  });

  afterEach(() => {
    resetAllRegisteredDrafts();
    configStore.getState().setQuestionDismissSupported(false);
    setCurrentWorkspace(null, null);
  });

  it("shows the agent's text and the card instead of the Markdown copy", () => {
    render(questionEntry());
    expect(screen.getByText("The filter decides how the export is built.")).toBeTruthy();
    expect(screen.queryByText("markdown copy of the question")).toBeNull();
    expect(screen.getAllByText("Which orders should the export include?").length).toBeGreaterThan(0);
    expect(screen.getByText("Recommended")).toBeTruthy();
  });

  it("walks every question and submits the whole card once", () => {
    render(questionEntry());
    const card = screen.getByTestId("agent-question-card");

    // Number keys pick options; Skip turns into Next once the step is answered.
    expect(screen.getByRole("button", { name: "Skip" })).toBeTruthy();
    fireEvent.keyDown(card, { key: "2" });
    expect(screen.getByRole("radio", { name: /All orders/ }).getAttribute("aria-checked")).toBe("true");
    expect(screen.queryByRole("button", { name: "Skip" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Next" }));

    expect(screen.getByText("Choose one or more.")).toBeTruthy();
    fireEvent.click(screen.getByRole("checkbox", { name: /Items/ }));
    fireEvent.click(screen.getByRole("checkbox", { name: /Refund status/ }));
    fireEvent.click(screen.getByRole("button", { name: "Submit answer" }));

    expect(mutateAsync).toHaveBeenCalledTimes(1);
    expect(mutateAsync).toHaveBeenCalledWith({
      commentId: "q-1",
      answers: [
        { question_id: "scope", option_ids: ["all"] },
        { question_id: "fields", option_ids: ["items", "refund"] },
      ],
    });
  });

  it("submits with a question skipped and says who decides it", () => {
    render(questionEntry());
    const submit = () => screen.getByRole("button", { name: "Submit answer" }) as HTMLButtonElement;

    // Enter does not skip a question by accident; the button does.
    fireEvent.keyDown(screen.getByTestId("agent-question-card"), { key: "Enter" });
    expect(screen.getByText("1 / 2")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Skip" }));

    // Nothing to send yet.
    expect(submit().disabled).toBe(true);
    expect(screen.getByText("Elon continues once you answer")).toBeTruthy();

    fireEvent.click(screen.getByRole("checkbox", { name: /Items/ }));
    expect(screen.getByText("1 unanswered, left to Elon")).toBeTruthy();
    fireEvent.click(submit());
    expect(mutateAsync).toHaveBeenCalledWith({
      commentId: "q-1",
      answers: [{ question_id: "fields", option_ids: ["items"] }],
    });
  });

  it("submits from any question once there is something to send", () => {
    render(questionEntry());
    const submit = () => screen.getByTestId("agent-question-submit") as HTMLButtonElement;

    // Out of sight and out of reach until then, but already holding its place.
    expect(submit().disabled).toBe(true);
    expect(submit()).toHaveClass("invisible");

    fireEvent.click(screen.getByRole("radio", { name: /Current filter/ }));
    expect(screen.getByText("1 / 2")).toBeTruthy();
    expect(submit()).not.toHaveClass("invisible");
    expect(screen.getByText("1 unanswered, left to Elon")).toBeTruthy();
    fireEvent.click(submit());
    expect(mutateAsync).toHaveBeenCalledWith({
      commentId: "q-1",
      answers: [{ question_id: "scope", option_ids: ["filtered"] }],
    });
  });

  it("goes to the next question, not to submit, with Tab and Enter from the note", async () => {
    const user = userEvent.setup();
    render(questionEntry());
    await user.click(screen.getByRole("radio", { name: /Current filter/ }));
    await user.type(screen.getByTestId("agent-question-note"), "Include refunds");
    await user.tab();
    expect(screen.getByRole("button", { name: "Next" })).toHaveFocus();
    await user.keyboard("{Enter}");
    expect(mutateAsync).not.toHaveBeenCalled();
    expect(screen.getByText("2 / 2")).toBeTruthy();
  });

  it("numbers the tabs of a long card and keeps each title as the tab's name", () => {
    const [scope] = questionEntry().question!.questions;
    const questions = Array.from({ length: 10 }, (_, i) => ({ ...scope!, id: `q${i + 1}`, title: `Topic ${i + 1}?` }));
    const long = render(questionEntry({ question: { questions } }));
    const tabs = screen.getAllByRole("tab");
    expect(tabs.map((tab) => tab.textContent)).toEqual(["1", "2", "3", "4", "5", "6", "7", "8", "9", "10"]);

    fireEvent.click(screen.getByRole("tab", { name: "10. Topic 10?" }));
    expect(screen.getByText("10 / 10")).toBeTruthy();
    expect(screen.getByRole("radiogroup", { name: "Topic 10?" })).toBeTruthy();
    long.unmount();

    render(questionEntry({ id: "q-2", question: { questions: questions.slice(0, 4) } }));
    expect(screen.getAllByRole("tab")[3]!.textContent).toBe("4Topic 4?");
  });

  it.each([2, 3])("keeps repeated Enter on the unanswered second question of %i", async (count) => {
    const user = userEvent.setup();
    const entry = questionEntry();
    const questions = entry.question!.questions;
    if (count === 3) questions.push({ ...questions[0]!, id: "format", title: "Export format?" });
    render(entry);

    await user.click(screen.getByRole("radio", { name: /Current filter/ }));
    screen.getByRole("button", { name: "Next" }).focus();
    await user.keyboard("{Enter}{Enter}{Enter}");
    expect(mutateAsync).not.toHaveBeenCalled();
    expect(screen.getByRole("group", { name: "Which extra columns?" })).toHaveFocus();

    // Explicitly focusing Skip or Submit still allows keyboard activation.
    if (count === 3) {
      screen.getByRole("button", { name: "Skip" }).focus();
      await user.keyboard("{Enter}{Enter}");
      expect(mutateAsync).not.toHaveBeenCalled();
      expect(screen.getByRole("radiogroup", { name: "Export format?" })).toHaveFocus();
    }
    screen.getByRole("button", { name: "Submit answer" }).focus();
    await user.keyboard("{Enter}");
    expect(mutateAsync).toHaveBeenCalledTimes(1);
    expect(mutateAsync).toHaveBeenCalledWith({
      commentId: "q-1",
      answers: [{ question_id: "scope", option_ids: ["filtered"] }],
    });
  });

  it("submits a single question with Tab and Enter from the note", async () => {
    const user = userEvent.setup();
    render(questionEntry({ question: { questions: [questionEntry().question!.questions[0]!] } }));
    await user.click(screen.getByRole("radio", { name: /All orders/ }));
    await user.type(screen.getByTestId("agent-question-note"), "Include refunds");
    await user.tab();
    expect(screen.getByRole("button", { name: "Submit answer" })).toHaveFocus();
    await user.keyboard("{Enter}");
    expect(dismissAsync).not.toHaveBeenCalled();
    expect(mutateAsync).toHaveBeenCalledWith({
      commentId: "q-1",
      answers: [{ question_id: "scope", option_ids: ["all"] }],
      note: "Include refunds",
    });
  });

  it("clears a single choice when it is chosen again", () => {
    render(questionEntry({ question: { questions: [questionEntry().question!.questions[0]!] } }));
    const option = () => screen.getByRole("radio", { name: /All orders/ });
    fireEvent.click(option());
    expect(option().getAttribute("aria-checked")).toBe("true");
    fireEvent.click(option());
    expect(option().getAttribute("aria-checked")).toBe("false");
    expect((screen.getByRole("button", { name: "Submit answer" }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("submits a note on its own", () => {
    render(questionEntry({ question: { questions: [questionEntry().question!.questions[0]!] } }));
    const note = screen.getByTestId("agent-question-note");
    fireEvent.change(note, { target: { value: "Go with what you recommend." } });
    fireEvent.keyDown(note, { key: "Enter", metaKey: true });
    expect(mutateAsync).toHaveBeenCalledWith({ commentId: "q-1", answers: [], note: "Go with what you recommend." });
  });

  it("keeps the other choices when Other is left blank", () => {
    const fields = { ...questionEntry().question!.questions[1]!, allow_other: true };
    render(questionEntry({ question: { questions: [fields] } }));
    fireEvent.click(screen.getByRole("checkbox", { name: /Items/ }));
    fireEvent.click(screen.getByRole("checkbox", { name: /Other/ }));
    fireEvent.click(screen.getByRole("button", { name: "Submit answer" }));
    expect(mutateAsync).toHaveBeenCalledWith({ commentId: "q-1", answers: [{ question_id: "fields", option_ids: ["items"] }] });
  });

  it("shows which questions were left unanswered, on the card and in the answer", () => {
    const question = questionEntry({ question_answered_at: "2026-12-16T08:01:00Z", question_answer_comment_id: "a-1" });
    const answer: TimelineEntry = {
      type: "comment",
      id: "a-1",
      actor_type: "member",
      actor_id: "user-1",
      actor_name: "Bohan",
      content: "Answered the question: ...",
      parent_id: "q-1",
      created_at: "2026-12-16T08:01:00Z",
      question_answer: { question_comment_id: "q-1", answers: [{ question_id: "scope", option_ids: ["filtered"] }] },
    };
    const card = render(question, [question, answer]);
    fireEvent.click(screen.getByRole("button", { name: /Answered by Bohan/ }));
    expect(screen.getAllByText("Not answered")).toHaveLength(1);
    card.unmount();

    render(answer, [question, answer]);
    expect(screen.getAllByText("Not answered")).toHaveLength(1);
  });

  it("leaves Enter on Back and the tabs to the buttons themselves", () => {
    render(questionEntry());
    const card = screen.getByTestId("agent-question-card");
    fireEvent.keyDown(card, { key: "1" });
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    fireEvent.click(screen.getByRole("checkbox", { name: /Items/ }));

    // Both questions are answered; Enter on Back or a tab must not submit.
    fireEvent.keyDown(screen.getByRole("button", { name: "Back" }), { key: "Enter" });
    fireEvent.keyDown(screen.getAllByRole("tab")[0]!, { key: "Enter" });
    expect(mutateAsync).not.toHaveBeenCalled();

    // Enter on the card itself still submits.
    fireEvent.keyDown(card, { key: "Enter" });
    expect(mutateAsync).toHaveBeenCalledTimes(1);
  });

  it("says so when the answer is saved but the agent did not start", async () => {
    mutateAsync.mockResolvedValue({ agent_started: false });
    render(questionEntry({ question: { questions: [questionEntry().question!.questions[0]!] } }));
    fireEvent.click(screen.getByRole("radio", { name: /All orders/ }));
    fireEvent.click(screen.getByRole("button", { name: "Submit answer" }));
    await vi.waitFor(() => expect(toastWarning).toHaveBeenCalledTimes(1));
    expect(String(toastWarning.mock.calls[0]![0])).toContain("Reply in the thread");
  });

  it("needs a written answer once Other is chosen", () => {
    render(questionEntry({
      question: { questions: [questionEntry().question!.questions[0]!] },
    }));
    fireEvent.click(screen.getByRole("radio", { name: /Other/ }));
    const submit = screen.getByRole("button", { name: "Submit answer" }) as HTMLButtonElement;
    expect(submit.disabled).toBe(true);
    fireEvent.change(screen.getByRole("textbox", { name: "Write your answer" }), { target: { value: " only paid orders " } });
    fireEvent.click(submit);
    expect(mutateAsync).toHaveBeenCalledWith({
      commentId: "q-1",
      answers: [{ question_id: "scope", option_ids: [], other: "only paid orders" }],
    });
  });

  it("collapses an answered question and shows what was chosen", () => {
    const answer: TimelineEntry = {
      type: "comment",
      id: "a-1",
      actor_type: "member",
      actor_id: "user-1",
      actor_name: "Bohan",
      content: "Answered the question: ...",
      parent_id: "q-1",
      created_at: "2026-12-16T08:01:00Z",
      question_answer: {
        question_comment_id: "q-1",
        answers: [
          { question_id: "scope", option_ids: ["filtered"] },
          { question_id: "fields", option_ids: ["refund"], other: undefined },
        ],
      },
    };
    const question = questionEntry({ question_answered_at: "2026-12-16T08:01:00Z", question_answer_comment_id: "a-1" });
    render(question, [question, answer]);
    expect(screen.queryByTestId("agent-question-card")).toBeNull();
    const toggle = screen.getByRole("button", { name: /Answered by Bohan/ });
    fireEvent.click(toggle);
    expect(screen.getByText("Current filter")).toBeTruthy();
    expect(screen.getByText("Refund status")).toBeTruthy();
  });

  it("renders an answer as a summary of the question it answers", () => {
    const question = questionEntry({ question_answered_at: "2026-12-16T08:01:00Z", question_answer_comment_id: "a-1" });
    const answer: TimelineEntry = {
      type: "comment",
      id: "a-1",
      actor_type: "member",
      actor_id: "user-1",
      content: "Answered the question: markdown",
      parent_id: "q-1",
      created_at: "2026-12-16T08:01:00Z",
      question_answer: { question_comment_id: "q-1", answers: [{ question_id: "scope", option_ids: ["filtered"] }, { question_id: "fields", option_ids: ["items"] }] },
    };
    render(answer, [question, answer]);
    expect(screen.getByText("Answered Elon's question")).toBeTruthy();
    expect(screen.queryByText("Answered the question: markdown")).toBeNull();
  });

  it("dismisses the whole card without answering", () => {
    render(questionEntry());
    fireEvent.click(screen.getByRole("button", { name: "Dismiss all" }));
    expect(dismissAsync).toHaveBeenCalledWith("q-1");
    expect(mutateAsync).not.toHaveBeenCalled();
  });

  it("offers to dismiss a card with a single question too", () => {
    render(questionEntry({ question: { questions: [questionEntry().question!.questions[0]!] } }));
    expect(screen.queryByRole("tablist")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Dismiss question" }));
    expect(dismissAsync).toHaveBeenCalledWith("q-1");
  });

  it("hides the ignore button when the server predates dismissal, and still takes answers", () => {
    configStore.getState().setQuestionDismissSupported(false);
    render(questionEntry());
    expect(screen.queryByRole("button", { name: "Dismiss all" })).toBeNull();
    fireEvent.click(screen.getByRole("radio", { name: /Current filter/ }));
    fireEvent.click(screen.getByRole("radio", { name: /All orders/ }));
    fireEvent.click(screen.getByTestId("agent-question-submit"));
    expect(dismissAsync).not.toHaveBeenCalled();
    expect(mutateAsync).toHaveBeenCalled();
  });

  it("hides the single-question ignore button too when dismissal is unsupported", () => {
    configStore.getState().setQuestionDismissSupported(false);
    render(questionEntry({ question: { questions: [questionEntry().question!.questions[0]!] } }));
    expect(screen.queryByRole("button", { name: "Dismiss question" })).toBeNull();
  });

  it("says who got there first when dismissing loses the race", async () => {
    dismissAsync.mockRejectedValue(new ApiError("closed", 409, "Conflict", { question: { question_dismissed: true } }));
    render(questionEntry());
    fireEvent.click(screen.getByRole("button", { name: "Dismiss all" }));
    await vi.waitFor(() => expect(toastError).toHaveBeenCalledWith("This question was already dismissed."));
  });

  it("collapses a dismissed question to what it asked and opens to its options", async () => {
    render(questionEntry({ question_answered_at: "2026-12-16T08:01:00Z", question_dismissed: true }));
    expect(screen.queryByTestId("agent-question-card")).toBeNull();
    const toggle = screen.getByRole("button", { name: "Dismissed · Which orders should the export include? · Which extra columns?" });
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    expect(screen.queryByText("Current filter, All orders")).toBeNull();

    fireEvent.click(toggle);
    expect(toggle.getAttribute("aria-expanded")).toBe("true");
    expect(screen.getByText("Current filter, All orders")).toBeTruthy();
    expect(screen.getByText("Items, Refund status")).toBeTruthy();
    // Read-only: nothing to pick or submit.
    expect(screen.queryByRole("radio")).toBeNull();
    expect(screen.queryByTestId("agent-question-submit")).toBeNull();

    // Closing eases the rows out, then unmounts them.
    fireEvent.click(toggle);
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    await vi.waitFor(() => expect(screen.queryByText("Current filter, All orders")).toBeNull());
  });

  it("falls back to the Markdown copy without a readable question", () => {
    render(questionEntry({ question: null }));
    expect(screen.getByTestId("markdown").textContent).toBe("markdown copy of the question");
    expect(screen.queryByTestId("agent-question-card")).toBeNull();
  });

  it("restores multi-step selections, Other text, and active step across unmount and remount", async () => {
    const entry = questionEntry();
    const first = render(entry);

    fireEvent.click(screen.getByRole("radio", { name: /Other/ }));
    fireEvent.change(screen.getByRole("textbox", { name: "Write your answer" }), {
      target: { value: " only paid orders " },
    });
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    fireEvent.click(screen.getByRole("checkbox", { name: /Refund status/ }));
    first.unmount();

    const second = render(entry);
    expect(screen.getByText("2 / 2")).toBeTruthy();
    expect(screen.getByRole("checkbox", { name: /Refund status/ }).getAttribute("aria-checked")).toBe("true");

    fireEvent.click(screen.getByRole("button", { name: "Back" }));
    expect(screen.getByRole("radio", { name: /Other/ }).getAttribute("aria-checked")).toBe("true");
    expect((screen.getByRole("textbox", { name: "Write your answer" }) as HTMLInputElement).value).toBe(
      " only paid orders ",
    );

    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    fireEvent.click(screen.getByRole("button", { name: "Submit answer" }));
    await vi.waitFor(() => expect(mutateAsync).toHaveBeenCalledTimes(1));
    expect(mutateAsync).toHaveBeenCalledWith({
      commentId: "q-1",
      answers: [
        { question_id: "scope", option_ids: [], other: "only paid orders" },
        { question_id: "fields", option_ids: ["refund"] },
      ],
    });
    second.unmount();

    // After successful submit, remounting starts clean at step 0.
    render(entry);
    expect(screen.getByText("1 / 2")).toBeTruthy();
    expect(screen.getByRole("radio", { name: /Other/ }).getAttribute("aria-checked")).toBe("false");
  });

  it("isolates drafts across commentId, issueId, and workspace switches (including mid-flight submit)", async () => {
    let resolveSubmit!: (value: unknown) => void;
    mutateAsync.mockImplementationOnce(
      () => new Promise((resolve) => { resolveSubmit = resolve; }),
    );

    const single = questionEntry({ id: "q-shared", question: { questions: [questionEntry().question!.questions[0]!] } });

    // Workspace A starts submitting a draft.
    const wsACard = render(single, [single], "issue-1");
    fireEvent.click(screen.getByRole("radio", { name: /All orders/ }));
    fireEvent.click(screen.getByRole("button", { name: "Submit answer" }));
    wsACard.unmount();

    // Different commentId and issueId in workspace A start clean.
    const otherComment = render(questionEntry({ id: "q-other" }), undefined, "issue-1");
    expect(screen.getByRole("radio", { name: /All orders/ }).getAttribute("aria-checked")).toBe("false");
    otherComment.unmount();

    const otherIssue = render(single, [single], "issue-2");
    expect(screen.getByRole("radio", { name: /All orders/ }).getAttribute("aria-checked")).toBe("false");
    otherIssue.unmount();

    // Switch to Workspace B and select a draft under the same issueId + commentId before Workspace A's submit settles.
    setCurrentWorkspace("ws-b", "ws-id-b");
    const wsBCard = render(single, [single], "issue-1");
    expect(screen.getByRole("radio", { name: /All orders/ }).getAttribute("aria-checked")).toBe("false");
    fireEvent.click(screen.getByRole("radio", { name: /Current filter/ }));
    wsBCard.unmount();

    // Workspace A's in-flight submit now resolves — must clear Workspace A without touching Workspace B.
    resolveSubmit({});
    await Promise.resolve();
    await Promise.resolve();

    const wsBRemount = render(single, [single], "issue-1");
    expect(screen.getByRole("radio", { name: /Current filter/ }).getAttribute("aria-checked")).toBe("true");
    wsBRemount.unmount();

    setCurrentWorkspace("ws-a", "ws-id-a");
    render(single, [single], "issue-1");
    expect(screen.getByRole("radio", { name: /All orders/ }).getAttribute("aria-checked")).toBe("false");
  });

  it("clears drafts on dismiss, 409 closed, and already-closed entries, but preserves them on transient errors", async () => {
    const single = questionEntry({ question: { questions: [questionEntry().question!.questions[0]!] } });

    // Transient 500 error preserves draft across remount.
    mutateAsync.mockRejectedValueOnce(new ApiError("boom", 500, "Internal Server Error"));
    const first = render(single);
    fireEvent.click(screen.getByRole("radio", { name: /All orders/ }));
    fireEvent.click(screen.getByRole("button", { name: "Submit answer" }));
    await vi.waitFor(() => expect(toastError).toHaveBeenCalledTimes(1));
    first.unmount();

    // 409 agent_unavailable (no `question` body) also preserves draft.
    mutateAsync.mockRejectedValueOnce(new ApiError("unavailable", 409, "Conflict", { error: "offline" }));
    const second = render(single);
    expect(screen.getByRole("radio", { name: /All orders/ }).getAttribute("aria-checked")).toBe("true");
    fireEvent.click(screen.getByRole("button", { name: "Submit answer" }));
    await vi.waitFor(() => expect(toastError).toHaveBeenCalledTimes(2));
    second.unmount();

    // 409 already answered (carries `question` body) clears draft.
    mutateAsync.mockRejectedValueOnce(
      new ApiError("closed", 409, "Conflict", { question: { question_dismissed: false } }),
    );
    const third = render(single);
    expect(screen.getByRole("radio", { name: /All orders/ }).getAttribute("aria-checked")).toBe("true");
    fireEvent.click(screen.getByRole("button", { name: "Submit answer" }));
    await vi.waitFor(() => expect(toastError).toHaveBeenCalledTimes(3));
    third.unmount();

    // Remount after 409 closed starts clean; successful dismiss also clears draft.
    const fourth = render(single);
    expect(screen.getByRole("radio", { name: /All orders/ }).getAttribute("aria-checked")).toBe("false");
    fireEvent.click(screen.getByRole("radio", { name: /All orders/ }));
    fireEvent.click(screen.getByRole("button", { name: "Dismiss question" }));
    await vi.waitFor(() => expect(dismissAsync).toHaveBeenCalledTimes(1));
    fourth.unmount();

    const fifth = render(single);
    expect(screen.getByRole("radio", { name: /All orders/ }).getAttribute("aria-checked")).toBe("false");
    // Seed draft, then render an already-closed entry to verify AgentQuestionBody clears it.
    fireEvent.click(screen.getByRole("radio", { name: /All orders/ }));
    fifth.unmount();

    const closed = render(questionEntry({ question_answered_at: "2026-12-16T08:01:00Z" }));
    closed.unmount();

    render(single);
    expect(screen.getByRole("radio", { name: /All orders/ }).getAttribute("aria-checked")).toBe("false");
  });

  it("clears cached drafts on logout via resetAllRegisteredDrafts", () => {
    const entry = questionEntry();
    const first = render(entry);
    fireEvent.click(screen.getByRole("radio", { name: /All orders/ }));
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    first.unmount();

    resetAllRegisteredDrafts();

    render(entry);
    expect(screen.getByText("1 / 2")).toBeTruthy();
    expect(screen.getByRole("radio", { name: /All orders/ }).getAttribute("aria-checked")).toBe("false");
  });

  it("submits an optional card-level note across steps, preserves it on remount, and protects typing from card shortcuts", async () => {
    const entry = questionEntry();
    const first = render(entry);

    const noteBox = screen.getByTestId("agent-question-note") as HTMLTextAreaElement;
    // Number keys and plain Enter inside the note box must not select options or submit/advance.
    fireEvent.keyDown(noteBox, { key: "1" });
    fireEvent.keyDown(noteBox, { key: "Enter" });
    expect(screen.getByRole("radio", { name: /Current filter/ }).getAttribute("aria-checked")).toBe("false");
    expect(mutateAsync).not.toHaveBeenCalled();

    fireEvent.change(noteBox, { target: { value: "  Keep legacy projects untouched.\nSkip mobile for now.  " } });
    fireEvent.click(screen.getByRole("radio", { name: /Current filter/ }));
    fireEvent.click(screen.getByRole("button", { name: "Next" }));

    // Note persists across step switches and unmount/remount.
    expect((screen.getByTestId("agent-question-note") as HTMLTextAreaElement).value).toBe(
      "  Keep legacy projects untouched.\nSkip mobile for now.  ",
    );
    first.unmount();

    const second = render(entry);
    const restoredNote = screen.getByTestId("agent-question-note") as HTMLTextAreaElement;
    expect(restoredNote.value).toBe("  Keep legacy projects untouched.\nSkip mobile for now.  ");

    // Cmd/Ctrl+Enter does not submit past a question that has not been reached.
    fireEvent.click(screen.getByRole("button", { name: "Back" }));
    fireEvent.keyDown(restoredNote, { key: "Enter", metaKey: true });
    expect(mutateAsync).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Next" }));

    // On the last question, Cmd/Ctrl+Enter inside the note submits everything atomically.
    fireEvent.click(screen.getByRole("checkbox", { name: /Items/ }));
    fireEvent.keyDown(restoredNote, { key: "Enter", ctrlKey: true });
    await vi.waitFor(() => expect(mutateAsync).toHaveBeenCalledTimes(1));
    expect(mutateAsync).toHaveBeenCalledWith({
      commentId: "q-1",
      answers: [
        { question_id: "scope", option_ids: ["filtered"] },
        { question_id: "fields", option_ids: ["items"] },
      ],
      note: "Keep legacy projects untouched.\nSkip mobile for now.",
    });
    second.unmount();

    // Draft note is cleared after successful submit.
    render(entry);
    expect((screen.getByTestId("agent-question-note") as HTMLTextAreaElement).value).toBe("");
  });

  it("renders a submitted card-level note in both the collapsed question card and the answer comment", () => {
    const question = questionEntry({ question_answered_at: "2026-12-16T08:01:00Z", question_answer_comment_id: "a-1" });
    const answer: TimelineEntry = {
      type: "comment",
      id: "a-1",
      actor_type: "member",
      actor_id: "user-1",
      actor_name: "Bohan",
      content: "Answered the question: ...",
      parent_id: "q-1",
      created_at: "2026-12-16T08:01:00Z",
      question_answer: {
        question_comment_id: "q-1",
        answers: [
          { question_id: "scope", option_ids: ["filtered"] },
          { question_id: "fields", option_ids: ["items"] },
        ],
        note: "Keep legacy projects untouched.\nSkip mobile for now.",
      },
    };

    const collapsedView = render(question, [question, answer]);
    fireEvent.click(screen.getByRole("button", { name: /Answered by Bohan/ }));
    expect(screen.getByText("Additional note")).toBeTruthy();
    expect(screen.getByText(/Keep legacy projects untouched/)).toBeTruthy();
    collapsedView.unmount();

    render(answer, [question, answer]);
    expect(screen.getByText("Additional note")).toBeTruthy();
    expect(screen.getByText(/Skip mobile for now/)).toBeTruthy();
  });

  describe("with the thread's annotations", () => {
    const draftKey = "reply:issue-1:c-0" as const;
    const annotationsOf = () => useCommentDraftStore.getState().getAnnotations(draftKey);
    const submit = () => screen.getByTestId<HTMLButtonElement>("agent-question-submit");
    const single = () => {
      const entry = questionEntry();
      return { ...entry, question: { questions: [entry.question!.questions[0]!] } };
    };
    function renderHeld(entry: TimelineEntry, questionId = entry.id) {
      const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      qc.setQueryData(issueKeys.timeline(ISSUE), [entry]);
      return renderWithI18n(
        <QueryClientProvider client={qc}>
          <QuestionAnnotationsProvider value={{ questionId, draftKey, onEditAnnotation: () => true, isReplying: () => false }}>
            <CommentBodyContent issueId={ISSUE} entry={entry} />
          </QuestionAnnotationsProvider>
        </QueryClientProvider>,
      );
    }

    beforeEach(() => {
      useCommentDraftStore.getState().addAnnotation(draftKey, {
        id: "a1", sourceCommentId: "plan", sourceActorName: "Elon", quote: "send an email\n\n", note: "Use the inbox", start: 0, prefix: "", suffix: "",
      });
    });

    it("submits them with the answer, alone if need be, and clears them once the server has them", async () => {
      const annotations = [{ quote: "send an email", note: "Use the inbox" }];
      mutateAsync.mockResolvedValue({ answer: { question_answer: { annotations } } });
      useCommentDraftStore.getState().setDraft(draftKey, "half a reply");
      renderHeld(single());
      expect(screen.getByRole("button", { name: "1 annotation" })).toBeTruthy();
      expect(submit().disabled).toBe(false);
      fireEvent.click(submit());

      expect(mutateAsync).toHaveBeenCalledWith({ commentId: "q-1", answers: [], annotations });
      await vi.waitFor(() => expect(annotationsOf()).toEqual([]));
      expect(useCommentDraftStore.getState().getDraft(draftKey)).toBe("half a reply");
    });

    it.each([
      ["the server ignored them", () => mutateAsync.mockResolvedValue({ answer: { question_answer: { answers: [] } } })],
      ["the answer failed", () => mutateAsync.mockRejectedValue(new Error("offline"))],
    ])("keeps them when %s", async (_, respond) => {
      respond();
      renderHeld(single());
      fireEvent.click(submit());
      await act(async () => {});
      expect(annotationsOf()).toHaveLength(1);
    });

    it("leaves them to the card that holds them", () => {
      renderHeld(single(), "q-2");
      expect(screen.queryByRole("button", { name: "1 annotation" })).toBeNull();
      expect(submit().disabled).toBe(true);
    });
  });

  it("does not choose an option when its text is selected", () => {
    render(questionEntry());
    const option = screen.getByRole("radio", { name: /All orders/ });
    window.getSelection()!.selectAllChildren(screen.getByText("Built in the background"));
    fireEvent.click(option);
    expect(option.getAttribute("aria-checked")).toBe("false");
    window.getSelection()!.removeAllRanges();
    fireEvent.click(option);
    expect(option.getAttribute("aria-checked")).toBe("true");
  });

  it("omits boundary lines from previously submitted quotes while keeping formatting", () => {
    const question = questionEntry({ question_answered_at: "2026-12-16T09:00:00Z", question_answer_comment_id: "a-1" });
    const answer: TimelineEntry = {
      type: "comment", id: "a-1", actor_type: "member", actor_id: "user-1", content: "copy", parent_id: "q-1", created_at: "2026-12-16T09:00:00Z",
      question_answer: { question_comment_id: "q-1", answers: [], annotations: [{ quote: "\n  send\n\nan email\n\n\n", note: "Use the **inbox**" }] },
    };
    render(answer, [question, answer]);
    const list = screen.getByTestId("agent-question-answer-annotations");
    expect(list.querySelector("blockquote")!.textContent).toBe("  send\n\nan email");
    expect(list.textContent).toContain("Use the **inbox**");
  });
});

describe("open question card visibility registration", () => {
  it("registers the open card DOM node with OpenQuestionVisibilityProvider and unregisters on unmount", () => {
    const register = vi.fn();
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const open = questionEntry({ id: "q-open" });
    qc.setQueryData(issueKeys.timeline(ISSUE), [open]);

    const { unmount } = renderWithI18n(
      <QueryClientProvider client={qc}>
        <OpenQuestionVisibilityProvider value={register}>
          <CommentBodyContent issueId={ISSUE} entry={open} />
        </OpenQuestionVisibilityProvider>
      </QueryClientProvider>,
    );

    const card = screen.getByTestId("agent-question-card");
    expect(card.getAttribute("data-open-question-id")).toBe("q-open");
    expect(register).toHaveBeenCalledWith("q-open", card);

    unmount();
    expect(register).toHaveBeenLastCalledWith("q-open", null);
  });
});
