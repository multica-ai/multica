"use client";

import { createContext, useContext } from "react";
import type { CommentDraftKey } from "@multica/core/issues/stores";

/**
 * While a thread has an open question, its quotes go out with the answer
 * (MUL-12053): the newest open card shows the reply draft's annotations and
 * submits them. They stay in that one draft, so when the question closes any
 * other way they are the reply box's again.
 */
interface QuestionAnnotations {
  /** The question comment whose card holds the annotations. */
  questionId: string;
  draftKey: CommentDraftKey;
  onEditAnnotation: (id: string) => boolean;
  /** Whether the quote popup is already sending them as a reply. */
  isReplying: () => boolean;
}

const QuestionAnnotationsContext = createContext<QuestionAnnotations | null>(null);

export const QuestionAnnotationsProvider = QuestionAnnotationsContext.Provider;

/** The annotations a question card holds, or null when another card or the reply box has them. */
export function useQuestionAnnotations(questionId: string): QuestionAnnotations | null {
  const held = useContext(QuestionAnnotationsContext);
  return held?.questionId === questionId ? held : null;
}
