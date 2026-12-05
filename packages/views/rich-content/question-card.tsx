"use client";

import { useId, useState, type FormEvent } from "react";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import {
  formatQuestionAnswers,
  MAX_OTHER_ANSWER_LENGTH,
  OTHER_ANSWER,
  type QuestionDraft,
  type QuestionRound,
} from "@multica/core/markdown/question-round";
import { useT } from "../i18n";
import { sendingQuestionReplies } from "./question-rounds";

type Answer = { selected: string[]; other: string };
const emptyAnswer: Answer = { selected: [], other: "" };

export function QuestionCard({
  round,
  sourceId,
  status,
  initialDraft,
  saveDraft,
  send,
}: {
  round: QuestionRound;
  sourceId: string;
  status: "open" | "answered" | "superseded";
  initialDraft?: QuestionDraft;
  saveDraft: (draft: QuestionDraft) => void;
  send?: (content: string) => Promise<string | boolean>;
}) {
  const { t } = useT("editor");
  const formId = useId();
  const [draft, setDraft] = useState<QuestionDraft>(() => initialDraft ?? new Map());
  const [submitting, setSubmitting] = useState(false);
  const [sent, setSent] = useState(false);
  const [error, setError] = useState<"incomplete" | "too_long" | "send_failed">();
  const [invalid, setInvalid] = useState<string[]>([]);
  const answered = status === "answered" || sent;
  const disabled = answered || status === "superseded" || !send || submitting;

  function update(questionId: string, answer: Answer) {
    const next = new Map(draft).set(questionId, answer);
    setDraft(next);
    saveDraft(next);
    setInvalid((ids) => ids.filter((id) => id !== questionId));
    setError(undefined);
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!send || disabled || sendingQuestionReplies.has(sourceId)) return;

    const { content, incomplete, tooLong } = formatQuestionAnswers(round, sourceId, draft);
    if (incomplete.length > 0 || tooLong) {
      setInvalid(incomplete);
      setError(incomplete.length > 0 ? "incomplete" : "too_long");
      return;
    }

    sendingQuestionReplies.add(sourceId);
    setSubmitting(true);
    setError(undefined);
    try {
      if (await send(content)) setSent(true);
      else setError("send_failed");
    } catch {
      setError("send_failed");
    } finally {
      sendingQuestionReplies.delete(sourceId);
      setSubmitting(false);
    }
  }

  return (
    <form
      aria-labelledby={formId}
      aria-busy={submitting}
      className="my-3 min-w-0 rounded-xl border border-border bg-background"
      onSubmit={(event) => void submit(event)}
    >
      <div id={formId} className="px-4 py-3 text-body font-semibold">
        {t(($) => $.question_round.title)}
      </div>
      {round.questions.map((question, index) => {
        const answer = draft.get(question.id) ?? emptyAnswer;
        const multiple = question.mode === "multiple";
        const otherLabel = t(($) => $.question_round.other);
        const showOther = answer.selected.includes(OTHER_ANSWER);
        return (
          <div key={question.id} className="border-t border-border px-4 py-3">
            <fieldset disabled={disabled} aria-invalid={invalid.includes(question.id)} className="min-w-0 space-y-2">
              <legend className="max-w-full text-body font-medium [overflow-wrap:anywhere]">
                {index + 1}. {question.prompt}
              </legend>
              {question.recommendation && (
                <div className="text-label text-muted-foreground [overflow-wrap:anywhere]">
                  {t(($) => $.question_round.recommendation, { answer: question.recommendation })}
                </div>
              )}
              {[...question.options, { id: OTHER_ANSWER, label: otherLabel }].map(({ id, label }) => (
                <label key={id} className="flex w-fit gap-2.5 text-body has-[:enabled]:cursor-pointer [overflow-wrap:anywhere]">
                  <input
                    type={multiple ? "checkbox" : "radio"}
                    name={`${formId}-${question.id}`}
                    checked={answer.selected.includes(id)}
                    className="mt-0.5 size-4 shrink-0 accent-brand"
                    onChange={(event) => update(question.id, {
                      other: answer.other,
                      selected: multiple
                        ? event.currentTarget.checked
                          ? [...answer.selected, id]
                          : answer.selected.filter((choice) => choice !== id)
                        : [id],
                    })}
                  />
                  <span>{label}</span>
                </label>
              ))}
              <div
                className="grid grid-rows-[0fr] opacity-0 transition-[grid-template-rows,opacity] duration-150 ease-[cubic-bezier(0.23,1,0.32,1)] data-[open=true]:grid-rows-[1fr] data-[open=true]:opacity-100 motion-reduce:transition-none"
                data-open={showOther}
                aria-hidden={!showOther}
                inert={!showOther}
              >
                <div className="min-h-0 overflow-hidden">
                  <div className="px-0.5 py-1">
                    <Input
                      aria-label={`${question.prompt} · ${otherLabel}`}
                      placeholder={otherLabel}
                      value={answer.other}
                      maxLength={MAX_OTHER_ANSWER_LENGTH}
                      onChange={(event) => update(question.id, { ...answer, other: event.target.value })}
                    />
                  </div>
                </div>
              </div>
            </fieldset>
          </div>
        );
      })}
      {round.decided.length > 0 && (
        <div className="space-y-3 border-t border-border px-4 py-3">
          <div className="text-label font-semibold">{t(($) => $.question_round.decided)}</div>
          {round.decided.map((item) => (
            <dl key={item.id} className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 text-label [overflow-wrap:anywhere]">
              <dt className="text-muted-foreground">{t(($) => $.question_round.question)}</dt>
              <dd>{item.prompt}</dd>
              <dt className="text-muted-foreground">{t(($) => $.question_round.decided_answer)}</dt>
              <dd>{item.answer}</dd>
            </dl>
          ))}
        </div>
      )}
      {round.questions.length > 0 && (
        <div className="flex flex-wrap items-center gap-2 border-t border-border px-4 py-3">
          {answered || status === "superseded" ? (
            <span role="status" className="text-label text-muted-foreground">
              {answered ? t(($) => $.question_round.answered) : t(($) => $.question_round.superseded)}
            </span>
          ) : (
            <Button type="submit" size="sm" disabled={disabled}>
              {submitting ? t(($) => $.question_round.sending) : t(($) => $.question_round.send)}
            </Button>
          )}
          {error && !answered && status === "open" && (
            <span role="alert" className="text-label text-destructive">
              {error === "incomplete"
                ? t(($) => $.question_round.incomplete)
                : error === "too_long"
                  ? t(($) => $.question_round.too_long)
                  : t(($) => $.question_round.send_failed)}
            </span>
          )}
        </div>
      )}
    </form>
  );
}
