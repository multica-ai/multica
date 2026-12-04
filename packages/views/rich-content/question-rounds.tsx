"use client";

import { createContext, useMemo, useRef } from "react";
import {
  parseQuestionRound,
  QUESTION_FENCE,
  questionAnswerHeader,
  type QuestionDraft,
  type QuestionRound,
} from "@multica/core/markdown/question-round";
import { rendersAsPlainText } from "./markdown-limit";
import { computeClosedFences } from "./streaming-fence";

type RoundMessage = {
  id: string;
  content: string;
  /** New rounds from the same author supersede earlier rounds in this conversation. */
  roundAuthor?: string;
  /** Undefined for agent/system messages, null for chat, source id for issue replies. */
  replyTo?: string | null;
};

type RoundSource = {
  id: string;
  body: string;
  round: QuestionRound;
  status: "open" | "answered" | "superseded";
};

export function indexQuestionRounds(messages: Iterable<RoundMessage>, isIssue = false) {
  const rounds = new Map<string, RoundSource>();
  const latestByAuthor = new Map<string, RoundSource>();
  const replies = new Set<string>();

  for (const { id, content, roundAuthor, replyTo } of messages) {
    if (replyTo !== undefined && content.startsWith("Multica question answers ·")) {
      replies.add(`${replyTo ?? ""}:${content.split("\n", 1)[0]}`);
    }
    if (!roundAuthor || !content.includes(QUESTION_FENCE) || rendersAsPlainText(content)) continue;

    const bodies = [...computeClosedFences(content).values()].flatMap(
      ({ questionBody }) => questionBody === undefined ? [] : [questionBody],
    );
    // ponytail: one round per message keeps both reply routing and replacement unambiguous.
    const body = bodies.length === 1 ? bodies[0] : undefined;
    if (body === undefined) continue;
    const round = parseQuestionRound(body);
    if (!round) continue;

    const previous = latestByAuthor.get(roundAuthor);
    if (previous) previous.status = "superseded";
    const source: RoundSource = { id, body, round, status: "open" };
    rounds.set(id, source);
    latestByAuthor.set(roundAuthor, source);
  }

  for (const source of rounds.values()) {
    const header = questionAnswerHeader(source.round.id, source.id);
    if (replies.has(`${isIssue ? source.id : ""}:${header}`)) source.status = "answered";
  }
  return rounds;
}

export type SendQuestionAnswers = (sourceId: string, roundId: string, content: string) => Promise<string | boolean>;

type QuestionScope = {
  rounds: ReadonlyMap<string, RoundSource>;
  drafts: Map<string, { body: string; draft: QuestionDraft }>;
  accepted: Set<string>;
  send?: SendQuestionAnswers;
};

export const QuestionScopeContext = createContext<QuestionScope | undefined>(undefined);
export const QuestionSourceContext = createContext<string | undefined>(undefined);

// The issue window and floating chat can coexist with another view of the same
// conversation. Claim before awaiting so both views share the in-flight guard.
export const sendingQuestionReplies = new Set<string>();

export function useQuestionScope(
  rounds: ReadonlyMap<string, RoundSource>,
  send?: SendQuestionAnswers,
): QuestionScope {
  const { current: drafts } = useRef<QuestionScope["drafts"]>(new Map());
  const { current: accepted } = useRef<QuestionScope["accepted"]>(new Set());
  return useMemo(() => ({ rounds, drafts, accepted, send }), [rounds, drafts, accepted, send]);
}
