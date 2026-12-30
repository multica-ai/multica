// @vitest-environment node
import type { ReactElement } from "react";
import { Alert } from "react-native";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type {
  AgentQuestion,
  AgentQuestionAnswerItem,
  AgentQuestionItem,
  TimelineEntry,
} from "@multica/core/types";
import { ApiError } from "@/data/api";
import {
  AgentQuestionAnswerBody,
  AgentQuestionBody,
  QUESTION_OTHER_ID,
  buildQuestionAnswer,
  commentQuestion,
  isQuestionDraftComplete,
  questionAnswerLabels,
  resolveQuestionAnswerError,
  toQuestionAnswerItem,
} from "./agent-question-card";

const mocks = vi.hoisted(() => ({
  mutateAsync: vi.fn(),
  isPending: false,
  timeline: [] as TimelineEntry[],
}));

vi.mock("react-native", () => ({
  Alert: { alert: vi.fn() },
  Pressable: "Pressable",
  TextInput: "TextInput",
  View: "View",
}));
vi.mock("@expo/vector-icons", () => ({ Ionicons: "Ionicons" }));
vi.mock("@tanstack/react-query", () => ({
  useQuery: ({
    enabled,
    select,
  }: {
    enabled?: boolean;
    select?: (entries: TimelineEntry[]) => unknown;
  }) => ({
    data: enabled && select ? select(mocks.timeline) : undefined,
  }),
}));
vi.mock("@/components/ui/text", () => ({ Text: "Text" }));
vi.mock("@/lib/markdown", () => ({ Markdown: "Markdown" }));
vi.mock("@/data/api", () => ({
  ApiError: class ApiError extends Error {
    status: number;
    body: unknown;
    constructor(message: string, status: number, body?: unknown) {
      super(message);
      this.status = status;
      this.body = body;
    }
  },
}));
vi.mock("@/data/mutations/issues", () => ({
  useAnswerCommentQuestion: () => ({
    mutateAsync: mocks.mutateAsync,
    isPending: mocks.isPending,
  }),
}));
vi.mock("@/data/queries/issues", () => ({
  issueTimelineOptions: () => ({ queryKey: ["timeline"] }),
}));
vi.mock("@/data/use-actor-name", () => ({
  useActorLookup: () => ({
    getName: (_type: string, id: string) => (id === "agent-1" ? "Atlas" : "Member"),
  }),
}));
vi.mock("@/data/workspace-store", () => ({
  useWorkspaceStore: (selector: (s: { currentWorkspaceId: string }) => unknown) =>
    selector({ currentWorkspaceId: "ws-1" }),
}));
vi.mock("@/lib/use-color-scheme", () => ({
  useColorScheme: () => ({ colorScheme: "light" as const }),
}));
vi.mock("@/lib/theme", () => ({
  THEME: {
    light: {
      primary: "#111",
      primaryForeground: "#fff",
      mutedForeground: "#666",
    },
    dark: {
      primary: "#eee",
      primaryForeground: "#111",
      mutedForeground: "#aaa",
    },
  },
}));
vi.mock("@/lib/i18n", () => ({
  useT: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params ? `${key}:${JSON.stringify(params)}` : key,
  }),
}));

const sampleQuestionItem: AgentQuestionItem = {
  id: "q1",
  title: "Deploy strategy",
  description: "Choose rollout mode",
  type: "single",
  allow_other: true,
  options: [
    { id: "opt-a", label: "Canary", description: "10% traffic first" },
    { id: "opt-b", label: "Full", description: "100% immediately" },
  ],
};

const sampleQuestion: AgentQuestion = {
  text: "Please confirm rollout",
  questions: [sampleQuestionItem],
};

function questionEntry(overrides: Partial<TimelineEntry> = {}): TimelineEntry {
  return {
    type: "comment",
    id: "comment-q1",
    actor_type: "agent",
    actor_id: "agent-1",
    actor_name: "Atlas",
    created_at: "2026-12-25T10:00:00Z",
    content: "Please confirm rollout",
    question: sampleQuestion,
    ...overrides,
  };
}

describe("agent-question-card pure helpers", () => {
  it("commentQuestion returns structured question for active comments and null for deleted/plain ones", () => {
    expect(commentQuestion(questionEntry())).toEqual(sampleQuestion);
    expect(commentQuestion(questionEntry({ question: undefined }))).toBeNull();
    expect(
      commentQuestion(questionEntry({ question: { text: "empty", questions: [] } })),
    ).toBeNull();
    expect(
      commentQuestion(questionEntry({ deleted_at: "2026-12-25T10:05:00Z" })),
    ).toBeNull();
  });

  it("isQuestionDraftComplete validates option selection and non-empty Other text", () => {
    expect(isQuestionDraftComplete(undefined)).toBe(false);
    expect(isQuestionDraftComplete({ selected: [], other: "" })).toBe(false);
    expect(isQuestionDraftComplete({ selected: ["opt-a"], other: "" })).toBe(true);
    expect(isQuestionDraftComplete({ selected: [QUESTION_OTHER_ID], other: "   " })).toBe(false);
    expect(isQuestionDraftComplete({ selected: [QUESTION_OTHER_ID], other: "Blue/green" })).toBe(
      true,
    );
    expect(
      isQuestionDraftComplete({ selected: ["opt-a", QUESTION_OTHER_ID], other: "" }),
    ).toBe(false);
  });

  it("toQuestionAnswerItem strips synthetic __other__ id and trims custom text", () => {
    expect(
      toQuestionAnswerItem(sampleQuestionItem, {
        selected: ["opt-a", QUESTION_OTHER_ID],
        other: "  Stage first  ",
      }),
    ).toEqual({
      question_id: "q1",
      option_ids: ["opt-a"],
      other: "Stage first",
    });

    expect(
      toQuestionAnswerItem(sampleQuestionItem, {
        selected: ["opt-b"],
        other: "ignored because __other__ not selected",
      }),
    ).toEqual({
      question_id: "q1",
      option_ids: ["opt-b"],
    });
  });

  it("questionAnswerLabels formats chosen options in option order plus custom other text", () => {
    const answer: AgentQuestionAnswerItem = {
      question_id: "q1",
      option_ids: ["opt-b", "opt-a"],
      other: "Manual check",
    };
    expect(questionAnswerLabels(sampleQuestionItem, answer)).toEqual([
      "Canary",
      "Full",
      "Manual check",
    ]);
    expect(questionAnswerLabels(sampleQuestionItem, undefined)).toEqual([]);
  });

  it("resolveQuestionAnswerError maps 403, 409 already-answered, 409 agent-unavailable, and fallback", () => {
    const t = (key: string, params?: Record<string, unknown>) =>
      params ? `${key}:${params.name}` : key;
    expect(resolveQuestionAnswerError(new ApiError("Forbidden", 403), "Atlas", t)).toBe(
      "question.not_allowed:Atlas",
    );
    expect(
      resolveQuestionAnswerError(
        new ApiError("Conflict", 409, { question: { id: "c1" } }),
        "Atlas",
        t,
      ),
    ).toBe("question.already_answered");
    expect(
      resolveQuestionAnswerError(new ApiError("Conflict", 409, { error: "offline" }), "Atlas", t),
    ).toBe("question.agent_unavailable:Atlas");
    expect(
      resolveQuestionAnswerError(new ApiError("Conflict", 409, { question: { question_dismissed: true } }), "Atlas", t),
    ).toBe("question.dismissed");
    expect(resolveQuestionAnswerError(new Error("network"), "Atlas", t)).toBe(
      "question.submit_failed",
    );
  });
});

describe("AgentQuestionBody & AgentQuestionAnswerBody", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mocks.isPending = false;
    mocks.timeline = [];
    vi.mocked(Alert.alert).mockClear();
  });

  it("renders lead-in Markdown and switches between interactive card and answered summary", () => {
    const unanswered = AgentQuestionBody({
      issueId: "issue-1",
      entry: questionEntry(),
      question: sampleQuestion,
    }) as ReactElement<{ children: ReactElement[] }>;

    expect(unanswered.props.children[0].type).toBe("Markdown");
    expect((unanswered.props.children[0].props as { content: string }).content).toBe(
      "Please confirm rollout",
    );
    expect(
      (unanswered.props.children[1].type as { name?: string }).name,
    ).toBe("InteractiveQuestionCard");

    const dismissed = AgentQuestionBody({
      issueId: "issue-1",
      entry: questionEntry({ question_dismissed: true }),
      question: sampleQuestion,
    }) as ReactElement<{ children: ReactElement[] }>;
    expect((dismissed.props.children[1].type as { name?: string }).name).toBe("AnsweredQuestionSummary");

    const answered = AgentQuestionBody({
      issueId: "issue-1",
      entry: questionEntry({
        question_answered_at: "2026-12-25T10:02:00Z",
        question_answer_comment_id: "comment-a1",
      }),
      question: sampleQuestion,
    }) as ReactElement<{ children: ReactElement[] }>;

    expect((answered.props.children[1].type as { name?: string }).name).toBe(
      "AnsweredQuestionSummary",
    );
  });

  it("keys InteractiveQuestionCard and AnsweredQuestionSummary by entry.id so FlashList recycling never leaks drafts across comments", () => {
    const first = AgentQuestionBody({
      issueId: "issue-1",
      entry: questionEntry({ id: "comment-A" }),
      question: sampleQuestion,
    }) as ReactElement<{ children: ReactElement[] }>;
    const second = AgentQuestionBody({
      issueId: "issue-1",
      entry: questionEntry({ id: "comment-B" }),
      question: sampleQuestion,
    }) as ReactElement<{ children: ReactElement[] }>;

    expect(first.props.children[1].key).toBe("comment-A");
    expect(second.props.children[1].key).toBe("comment-B");
    expect(first.props.children[1].key).not.toBe(second.props.children[1].key);
  });

  it("falls back to Markdown for AgentQuestionAnswerBody when parent question is missing", () => {
    const answerEntry: TimelineEntry = {
      type: "comment",
      id: "comment-a1",
      actor_type: "member",
      actor_id: "user-1",
      created_at: "2026-12-25T10:02:00Z",
      content: "Answered: Canary",
      parent_id: "comment-q1",
      question_answer: {
        question_comment_id: "comment-q1",
        answers: [{ question_id: "q1", option_ids: ["opt-a"] }],
      },
    };
    const fallbackTree = AgentQuestionAnswerBody({
      issueId: "issue-1",
      entry: answerEntry,
    }) as ReactElement<{ content: string }>;
    expect(fallbackTree.type).toBe("Markdown");
    expect(fallbackTree.props.content).toBe("Answered: Canary");

    // Once parent question is in the timeline cache, renders structured answer card
    mocks.timeline = [questionEntry(), answerEntry];
    const structuredTree = AgentQuestionAnswerBody({
      issueId: "issue-1",
      entry: answerEntry,
    }) as ReactElement<{ testID?: string }>;
    expect(structuredTree.props.testID).toBe("mobile-agent-question-answer");
  });
});

describe("partial question answers", () => {
  const first: AgentQuestionItem = {
    id: "color", title: "Color", type: "single", options: [{ id: "red", label: "Red" }], allow_other: true,
  };
  const questions = [first, { ...first, id: "size" }];
  it("omits skipped questions and trims notes", () => {
    expect(buildQuestionAnswer(questions, { color: { selected: ["red"], other: "" } }, "  Ready  "))
      .toEqual({ answers: [{ question_id: "color", option_ids: ["red"] }], note: "Ready" });
  });
  it("allows a note alone but rejects empty submissions and unfinished written choices", () => {
    expect(buildQuestionAnswer(questions, {}, "  ")).toBeNull();
    expect(buildQuestionAnswer(questions, {}, "OK")).toEqual({ answers: [], note: "OK" });
    expect(buildQuestionAnswer(questions, { size: { selected: [QUESTION_OTHER_ID], other: " " } }, "OK")).toBeNull();
  });
});
