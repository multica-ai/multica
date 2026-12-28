"use client";

import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Check, CheckCircle2, ChevronRight, CircleSlash, CornerUpLeft, Loader2 } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Kbd } from "@multica/ui/components/ui/kbd";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { cn } from "@multica/ui/lib/utils";
import { ApiError } from "@multica/core/api";
import { issueKeys, issueTimelineOptions } from "@multica/core/issues/queries";
import { useAnswerCommentQuestion, useDismissCommentQuestion, usePendingQuestionRequest } from "@multica/core/issues/mutations";
import {
  QUESTION_OTHER_OPTION,
  questionDraftKey,
  sanitizeQuestionDraft,
  useQuestionDraftStore,
  type QuestionCardDraft,
  type QuestionItemDraft,
} from "@multica/core/issues/stores/question-draft-store";
import { useCommentDraftStore } from "@multica/core/issues/stores";
import { EMPTY_REPLY_ANNOTATIONS, trimQuoteBlankLines } from "@multica/core/drafts/reply-annotation";
import { isDeletedComment } from "@multica/core/issues/comment-deletion";
import { useActorName } from "@multica/core/workspace/hooks";
import type { AgentQuestion, AgentQuestionAnswerItem, AgentQuestionItem, TimelineEntry } from "@multica/core/types";
import { ActorAvatar } from "../../common/actor-avatar";
import { ReadonlyContent } from "../../editor";
import { PanelDisclosure } from "../../layout/panel-nav";
import { useT } from "../../i18n";
import { useRegisterOpenQuestionCard } from "../hooks/use-offscreen-open-question";
import { useQuestionAnnotations } from "./question-annotations";
import { ReplyAnnotations } from "./reply-annotations";
import { TelepathySensitiveReply } from "../../common/telepathy-card";
import { IssueTelepathyBody } from "./issue-telepathy";

// Agent questions (MUL-7067). An agent posts a question as an ordinary
// comment carrying a structured `question`; this card is how people answer
// it. Submitting posts the answer as the member's reply under the question,
// which starts the asking agent's next run. Any question may be left
// unanswered; the answer tells the agent which ones were (MUL-12056).
// Dismissing closes the card without an answer and starts nothing
// (MUL-11760). The comment's `content` stays a Markdown copy for every
// client that does not draw the card.

const OTHER = QUESTION_OTHER_OPTION;

/** Above this many questions a tab is only its number: a title would be cut to a letter or two. */
const MAX_TITLED_TABS = 4;

/** The question a comment carries, or null for a plain or deleted comment. */
export function commentQuestion(entry: TimelineEntry): AgentQuestion | null {
  if (isDeletedComment(entry)) return null;
  return entry.question?.questions?.length ? entry.question : null;
}

/** True for a question still waiting for its first answer or a dismissal. */
export function isOpenQuestion(entry: TimelineEntry): boolean {
  return entry.type === "comment" && !!commentQuestion(entry) && !entry.question_answered_at;
}

/** What a draft answers, or null while it answers nothing. Other counts once it has text. */
function toAnswer(question: AgentQuestionItem, draft: QuestionItemDraft | undefined): AgentQuestionAnswerItem | null {
  if (!draft) return null;
  const optionIds = draft.selected.filter((id) => id !== OTHER);
  const other = draft.selected.includes(OTHER) ? draft.other.trim() : "";
  if (optionIds.length === 0 && !other) return null;
  return { question_id: question.id, option_ids: optionIds, ...(other ? { other } : {}) };
}

/**
 * The Markdown prose a modern client renders for a comment. When the comment
 * carries built-in reply actions, `reply_actions_text` holds the agent's prose
 * without the appended fallback summary so we do not duplicate it above the
 * interactive buttons.
 */
export function commentVisibleText(entry: TimelineEntry): string {
  if (
    !isDeletedComment(entry) &&
    entry.reply_actions &&
    entry.reply_actions.length > 0 &&
    entry.reply_actions_text != null
  ) {
    return entry.reply_actions_text;
  }
  return entry.content ?? "";
}

/**
 * A comment body: the Telepathy card for a live run's message, a lock line for
 * a sensitive reply to one, the question card for an agent question, the
 * answer summary for an answer, and the Markdown content for everything else.
 */
export function CommentBodyContent({ issueId, entry }: { issueId: string; entry: TimelineEntry }) {
  if (entry.telepathy && !isDeletedComment(entry)) {
    return <IssueTelepathyBody issueId={issueId} entry={entry} telepathy={entry.telepathy} />;
  }
  if (entry.telepathy_reply?.sensitive && !isDeletedComment(entry)) return <TelepathySensitiveReply />;
  const question = commentQuestion(entry);
  if (question) return <AgentQuestionBody issueId={issueId} entry={entry} question={question} />;
  if (entry.question_answer && !isDeletedComment(entry)) return <AgentQuestionAnswerBody issueId={issueId} entry={entry} />;
  return <ReadonlyContent content={commentVisibleText(entry)} attachments={entry.attachments} />;
}

/**
 * The body of a question comment: the agent's text, then the card. Replaces
 * the Markdown copy in `content`.
 */
export function AgentQuestionBody({ issueId, entry, question }: { issueId: string; entry: TimelineEntry; question: AgentQuestion }) {
  const closed = Boolean(entry.question_dismissed || entry.question_answered_at);
  const draftKey = questionDraftKey(issueId, entry.id);
  const qc = useQueryClient();
  const request = usePendingQuestionRequest(entry.id);
  // Only watches for timeline updates; the issue page owns fetching.
  const { dataUpdatedAt } = useQuery({ ...issueTimelineOptions(issueId), enabled: false });
  // Fallback for a close no event reported. While an answer is being saved the
  // server can show the question closed and then reopen it because the agent
  // did not start. So trust "closed" only with no request pending and a settled
  // timeline, and look again each time the timeline updates.
  useEffect(() => {
    if (!closed || request) return;
    const timeline = qc.getQueryState(issueKeys.timeline(issueId));
    if (timeline?.isInvalidated || timeline?.fetchStatus !== "idle") return;
    useQuestionDraftStore.getState().clearCard(draftKey);
  }, [closed, request, dataUpdatedAt, qc, issueId, draftKey]);

  return (
    <>
      {question.text ? <ReadonlyContent content={question.text} attachments={entry.attachments} /> : null}
      {entry.question_dismissed
        ? <DismissedQuestion question={question} />
        : entry.question_answered_at
          ? <AnsweredQuestion issueId={issueId} entry={entry} question={question} />
          : <AgentQuestionCard key={draftKey} draftKey={draftKey} request={request} issueId={issueId} entry={entry} question={question} />}
    </>
  );
}

function AgentQuestionCard({ draftKey, request, issueId, entry, question }: { draftKey: string; request: "answer" | "dismiss" | null; issueId: string; entry: TimelineEntry; question: AgentQuestion }) {
  const { t } = useT("issues");
  const { getActorName } = useActorName();
  const registerCard = useRegisterOpenQuestionCard(entry.id);
  const agentName = entry.actor_name || getActorName(entry.actor_type, entry.actor_id);
  const answer = useAnswerCommentQuestion(issueId);
  const dismissal = useDismissCommentQuestion(issueId);
  const busy = request !== null;
  const choicesRef = useRef<HTMLDivElement>(null);
  const focusAfterStep = useRef(false);
  const otherRef = useRef<HTMLInputElement>(null);
  const noteRef = useRef<HTMLTextAreaElement>(null);

  const questions = question.questions;
  const stored = useQuestionDraftStore((s) => s.cards[draftKey]);
  const { step, drafts, note = "" } = useMemo(() => sanitizeQuestionDraft(stored, questions), [stored, questions]);
  const current = questions[Math.min(step, questions.length - 1)]!;
  const draft = drafts[current.id];
  const multi = questions.length > 1;
  const titledTabs = questions.length <= MAX_TITLED_TABS;
  const isLast = step >= questions.length - 1;
  const answers = questions.flatMap((q) => toAnswer(q, drafts[q.id]) ?? []);
  const isAnswered = (id: string) => answers.some((a) => a.question_id === id);
  const currentAnswered = isAnswered(current.id);
  const unanswered = questions.length - answers.length;
  const trimmedNote = note.trim();
  const held = useQuestionAnnotations(entry.id);
  const annotations = useCommentDraftStore((s) => held ? s.getAnnotations(held.draftKey) : EMPTY_REPLY_ANNOTATIONS);
  const canSubmit = answers.length > 0 || annotations.length > 0 || trimmedNote !== "";
  const choiceIds = useMemo(
    () => [...current.options.map((o) => o.id), ...(current.allow_other ? [OTHER] : [])],
    [current],
  );

  useLayoutEffect(() => {
    const el = noteRef.current;
    if (!el) return;
    el.style.height = "auto";
    if (el.scrollHeight > 0) {
      el.style.height = `${el.scrollHeight}px`;
    }
  }, [note]);

  const updateCard = (updater: (prev: QuestionCardDraft) => QuestionCardDraft) => {
    const { cards, setCard } = useQuestionDraftStore.getState();
    setCard(draftKey, updater(sanitizeQuestionDraft(cards[draftKey], questions)));
  };
  const clearDraft = () => useQuestionDraftStore.getState().clearCard(draftKey);

  const setStep = (nextStep: number) => {
    const clamped = Math.min(Math.max(0, nextStep), questions.length - 1);
    if (clamped === step) return;
    focusAfterStep.current = true;
    updateCard((prev) => ({ ...prev, step: clamped }));
  };

  // Next turns into Skip on an unanswered question. Move focus after navigation
  // so a second Enter cannot activate it. Restoring a draft stays quiet.
  useLayoutEffect(() => {
    if (!focusAfterStep.current) return;
    focusAfterStep.current = false;
    choicesRef.current?.focus();
  }, [step]);

  const toggle = (id: string) => {
    updateCard((prev) => {
      const cur = prev.drafts[current.id] ?? { selected: [], other: "" };
      const selected = current.type === "multiple"
        ? cur.selected.includes(id) ? cur.selected.filter((x) => x !== id) : [...cur.selected, id]
        // Choosing the same option again clears it: the question may stay unanswered.
        : cur.selected.includes(id) ? [] : [id];
      return { ...prev, drafts: { ...prev.drafts, [current.id]: { ...cur, selected } } };
    });
    if (id === OTHER) requestAnimationFrame(() => otherRef.current?.focus());
  };

  const submit = () => {
    // Read now: the click that submits may have just saved the note being written.
    const sent = held ? useCommentDraftStore.getState().getAnnotations(held.draftKey) : EMPTY_REPLY_ANNOTATIONS;
    if (!(canSubmit || sent.length > 0) || busy || held?.isReplying()) return;
    answer.mutateAsync({
      commentId: entry.id,
      answers,
      ...(sent.length > 0 ? { annotations: sent.map(({ quote, note }) => ({ quote: trimQuoteBlankLines(quote), note })) } : {}),
      ...(trimmedNote ? { note: trimmedNote } : {}),
    }).then(
      (result) => {
        clearDraft();
        // A server without annotation support saves the answer and ignores
        // them. Keep them then: the question is closed, so the reply box has them.
        if (held && result?.answer?.question_answer?.annotations?.length === sent.length) {
          for (const { id } of sent) useCommentDraftStore.getState().removeAnnotation(held.draftKey, id);
        }
        // Saved, but the agent did not start: a reply in the thread starts it.
        if (result?.agent_started === false) {
          toast.warning(t(($) => $.comment.question.saved_not_started, { name: agentName }));
        }
      },
      (err: unknown) => {
        if (closedFirst(err)) clearDraft();
        toast.error(answerErrorMessage(err, agentName, t));
      },
    );
  };

  const dismiss = () => {
    if (busy) return;
    dismissal.mutateAsync(entry.id).then(
      clearDraft,
      (err: unknown) => {
        if (closedFirst(err)) clearDraft();
        toast.error(dismissErrorMessage(err, agentName, t));
      },
    );
  };

  const dismissButton = (
    <TooltipHint label={t(($) => $.comment.question.dismiss_hint, { name: agentName })}>
      <Button
        size="xs"
        variant="ghost"
        onClick={dismiss}
        disabled={busy}
        data-testid="agent-question-dismiss"
        className="text-muted-foreground"
      >
        {multi ? t(($) => $.comment.question.dismiss_all) : t(($) => $.comment.question.dismiss)}
      </Button>
    </TooltipHint>
  );

  // The card shortcut only advances an answered question. Buttons keep native Enter.
  const advance = () => {
    if (!currentAnswered) return;
    if (isLast) submit();
    else setStep(step + 1);
  };

  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (busy || e.nativeEvent.isComposing) return;
    const target = e.target as HTMLElement;
    // Keys from the annotations popover arrive here through its portal.
    if (!e.currentTarget.contains(target)) return;
    // Buttons and tabs keep their own Enter: Back on Enter goes back.
    if (target.closest("button")) return;
    if (target.tagName === "TEXTAREA") {
      if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
        e.preventDefault();
        if (isLast || unanswered === 0) submit();
      }
      return;
    }
    const inInput = target.tagName === "INPUT";
    if (e.key === "Enter") {
      e.preventDefault();
      advance();
      return;
    }
    if (inInput || e.metaKey || e.ctrlKey || e.altKey) return;
    const n = Number(e.key);
    if (Number.isInteger(n) && n >= 1 && n <= choiceIds.length) {
      e.preventDefault();
      toggle(choiceIds[n - 1]!);
    }
  };

  return (
    <div
      ref={registerCard}
      data-testid="agent-question-card"
      data-open-question-id={entry.id}
      tabIndex={-1}
      onKeyDown={onKeyDown}
      className="mt-3 overflow-hidden rounded-lg border border-border bg-background outline-none"
    >
      {multi && (
        <div className="flex flex-wrap-reverse items-center gap-1 border-b border-border/60 px-2 py-1.5">
          <div role="tablist" className={cn("flex min-w-0 grow items-center gap-1", titledTabs ? "basis-48" : "flex-wrap")}>
            {questions.map((q, i) => {
              const done = isAnswered(q.id);
              return (
                <TooltipHint key={q.id} label={titledTabs ? null : q.title}>
                  <button
                    type="button"
                    role="tab"
                    aria-selected={i === step}
                    aria-label={titledTabs ? undefined : `${i + 1}. ${q.title}`}
                    onClick={() => setStep(i)}
                    className={cn(
                      "inline-flex h-6 items-center rounded-sm text-caption font-medium transition-colors",
                      titledTabs ? "min-w-0 gap-1.5 px-2" : "w-6 shrink-0 justify-center",
                      i === step ? "bg-muted text-foreground" : "text-muted-foreground hover:text-foreground",
                    )}
                  >
                    {done
                      ? <Check className="size-3 shrink-0 text-success" />
                      : <span className={cn("tabular-nums", titledTabs && "text-faint-foreground")}>{i + 1}</span>}
                    {titledTabs && <span className="truncate">{q.title}</span>}
                  </button>
                </TooltipHint>
              );
            })}
          </div>
          <div className="ml-auto flex shrink-0 items-center gap-1">
            <span className="pr-1 text-micro tabular-nums text-muted-foreground">
              {step + 1} / {questions.length}
            </span>
            {dismissButton}
          </div>
        </div>
      )}

      <div className="px-3 pt-3 pb-2">
        <div className="flex items-start gap-2">
          <div className="min-w-0 flex-1 text-body font-medium">{current.title}</div>
          {!multi && <div className="-mt-0.5 -mr-1">{dismissButton}</div>}
        </div>
        {(current.description || current.type === "multiple") && (
          <div className="mt-0.5 text-label text-muted-foreground">
            {current.description}
            {current.type === "multiple" && (
              <span>{current.description ? " " : ""}{t(($) => $.comment.question.multiple_hint)}</span>
            )}
          </div>
        )}
        <div
          ref={choicesRef}
          tabIndex={-1}
          className="-mx-1 mt-3 flex flex-col gap-0.5 rounded-md focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
          role={current.type === "single" ? "radiogroup" : "group"}
          aria-label={current.title}
        >
          {current.options.map((o, i) => (
            <OptionRow
              key={o.id}
              kind={current.type}
              index={i + 1}
              label={o.label}
              description={o.description}
              recommended={o.recommended}
              selected={draft?.selected.includes(o.id) ?? false}
              disabled={busy}
              onSelect={() => toggle(o.id)}
            />
          ))}
          {current.allow_other && (
            <OptionRow
              kind={current.type}
              index={current.options.length + 1}
              label={t(($) => $.comment.question.other)}
              selected={draft?.selected.includes(OTHER) ?? false}
              disabled={busy}
              onSelect={() => toggle(OTHER)}
            >
              {draft?.selected.includes(OTHER) && (
                <input
                  ref={otherRef}
                  value={draft.other}
                  disabled={busy}
                  maxLength={2000}
                  onClick={(e) => e.stopPropagation()}
                  onChange={(e) => {
                    const value = e.target.value;
                    updateCard((prev) => {
                      const cur = prev.drafts[current.id] ?? { selected: [OTHER], other: "" };
                      return { ...prev, drafts: { ...prev.drafts, [current.id]: { ...cur, other: value } } };
                    });
                  }}
                  placeholder={t(($) => $.comment.question.other_placeholder)}
                  aria-label={t(($) => $.comment.question.other_placeholder)}
                  className="mt-1.5 h-8 w-full rounded-md border border-input bg-background px-2.5 text-body outline-none placeholder:text-faint-foreground focus-visible:border-ring focus-visible:ring-1 focus-visible:ring-ring"
                />
              )}
            </OptionRow>
          )}
        </div>
      </div>

      <div className="peer border-t border-border/60 bg-muted/25 transition-colors focus-within:border-border focus-within:bg-background dark:bg-muted/15 dark:focus-within:bg-background">
        {held && annotations.length > 0 && <ReplyAnnotations className="px-3 pt-3" draftKey={held.draftKey}
          annotations={annotations} disabled={busy} onEditAnnotation={held.onEditAnnotation} />}
        <textarea
          ref={noteRef}
          rows={1}
          value={note}
          disabled={busy}
          maxLength={2000}
          data-testid="agent-question-note"
          onChange={(e) => {
            const value = e.target.value;
            updateCard((prev) => ({ ...prev, note: value }));
          }}
          placeholder={t(($) => $.comment.question.note_placeholder)}
          aria-label={t(($) => $.comment.question.note_label)}
          className="block max-h-28 w-full resize-none overflow-y-auto bg-transparent px-3 py-2 text-body leading-relaxed outline-none placeholder:text-faint-foreground disabled:cursor-default disabled:opacity-70"
        />
      </div>

      {/* On a phone the buttons move below the hint instead of squeezing it out. */}
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1.5 border-t border-border/60 px-3 py-2 transition-colors peer-focus-within:border-border">
        <span className="flex min-w-0 grow basis-40 items-center gap-1.5 text-caption text-muted-foreground">
          <ActorAvatar actorType={entry.actor_type} actorId={entry.actor_id} size="xs" />
          <span className="truncate">
            {canSubmit && unanswered > 0
              ? t(($) => $.comment.question.unanswered_hint, { count: unanswered, name: agentName })
              : t(($) => $.comment.question.continues, { name: agentName })}
          </span>
        </span>
        <div className="ml-auto flex flex-wrap items-center justify-end gap-1">
          {multi && step > 0 && (
            <Button size="sm" variant="ghost" onClick={() => setStep(step - 1)} disabled={busy}>
              {t(($) => $.comment.question.previous)}
            </Button>
          )}
          {!isLast && (
            <Button size="sm" variant="outline" onClick={() => setStep(step + 1)} disabled={busy} data-testid="agent-question-next">
              {/* Both labels hold the width, so choosing an option does not resize the button. */}
              <span className="grid justify-items-center">
                {[t(($) => $.comment.question.skip), t(($) => $.comment.question.next)].map((label, i) => {
                  const hidden = (i === 1) !== currentAnswered;
                  return (
                    <span key={i} aria-hidden={hidden || undefined} className={cn("col-start-1 row-start-1", hidden && "invisible")}>
                      {label}
                    </span>
                  );
                })}
              </span>
            </Button>
          )}
          {/* Before the last question this is the quiet way out for someone who
              has answered all they want to. It keeps its place while there is
              nothing to send, so appearing moves nothing, and it follows Next in
              the tab order, so Tab and Enter from the note still go to Next. */}
          <Button
            size="sm"
            variant={isLast ? "default" : "ghost"}
            onClick={submit}
            disabled={!canSubmit || busy}
            data-testid="agent-question-submit"
            className={cn(!isLast && "order-first", !isLast && !canSubmit && "invisible")}
          >
            {request === "answer" && <Loader2 className="animate-spin motion-reduce:animate-none" />}
            {t(($) => $.comment.question.submit)}
          </Button>
        </div>
      </div>
    </div>
  );
}

type IssuesT = ReturnType<typeof useT<"issues">>["t"];

function answerErrorMessage(err: unknown, agentName: string, t: IssuesT): string {
  if (err instanceof ApiError) {
    if (err.status === 403) return t(($) => $.comment.question.not_allowed, { name: agentName });
    if (err.status === 409) {
      const closed = closedFirst(err);
      if (closed) return closedMessage(closed, t);
      return t(($) => $.comment.question.agent_unavailable, { name: agentName });
    }
  }
  return t(($) => $.comment.question.submit_failed);
}

function dismissErrorMessage(err: unknown, agentName: string, t: IssuesT): string {
  if (err instanceof ApiError) {
    if (err.status === 403) return t(($) => $.comment.question.dismiss_not_allowed, { name: agentName });
    const closed = closedFirst(err);
    if (closed) return closedMessage(closed, t);
  }
  return t(($) => $.comment.question.dismiss_failed);
}

/**
 * How the question closed when a 409 says someone got there first: the body
 * carries the question as it now stands. Null when the 409 is about
 * something else.
 */
function closedFirst(err: unknown): "answered" | "dismissed" | null {
  if (!(err instanceof ApiError) || err.status !== 409) return null;
  const body = err.body;
  if (typeof body !== "object" || body === null || !("question" in body)) return null;
  const question = (body as { question?: { question_dismissed?: unknown } }).question;
  return question?.question_dismissed === true ? "dismissed" : "answered";
}

function closedMessage(closed: "answered" | "dismissed", t: IssuesT): string {
  return closed === "dismissed"
    ? t(($) => $.comment.question.already_dismissed)
    : t(($) => $.comment.question.already_answered);
}

function OptionRow(props: {
  kind: "single" | "multiple";
  index: number;
  label: string;
  description?: string;
  recommended?: boolean;
  selected: boolean;
  disabled: boolean;
  onSelect: () => void;
  children?: React.ReactNode;
}) {
  const { t } = useT("issues");
  const { kind, selected } = props;
  const toggle = () => {
    if (!props.disabled) props.onSelect();
  };
  return (
    <div
      role={kind === "single" ? "radio" : "checkbox"}
      aria-checked={selected}
      aria-disabled={props.disabled || undefined}
      tabIndex={0}
      onClick={(e) => {
        // The end of a drag that selected this option's text to quote it.
        const selection = window.getSelection();
        if (selection && !selection.isCollapsed && selection.getRangeAt(0).intersectsNode(e.currentTarget)) return;
        toggle();
      }}
      onKeyDown={(e) => {
        if (e.key === " " && (e.target as HTMLElement).tagName !== "INPUT") {
          e.preventDefault();
          toggle();
        }
      }}
      className={cn(
        "group/opt flex cursor-pointer items-start gap-2 rounded-md px-2 py-1.5 outline-none transition-colors focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring",
        selected ? "bg-brand/7 dark:bg-brand/12" : "hover:bg-muted",
        props.disabled && "cursor-default opacity-70",
      )}
    >
      <span
        aria-hidden
        className={cn(
          "mt-0.5 grid size-4 shrink-0 place-items-center border transition-colors",
          kind === "single" ? "rounded-full" : "rounded-xs",
          selected ? "border-brand bg-brand text-brand-foreground" : "border-input bg-background",
        )}
      >
        {selected && (kind === "single" ? <span className="size-1.5 rounded-full bg-brand-foreground" /> : <Check className="size-3" />)}
      </span>
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-1.5">
          <span className="text-body">{props.label}</span>
          {props.recommended && (
            <span className="rounded-xs bg-muted px-1 text-micro font-medium text-muted-foreground">
              {t(($) => $.comment.question.recommended)}
            </span>
          )}
        </div>
        {props.description && <div className="text-label text-muted-foreground">{props.description}</div>}
        {props.children}
      </div>
      {props.index <= 9 && (
        <Kbd className="mt-0.5 hidden opacity-0 transition-opacity group-hover/opt:opacity-100 sm:inline-flex">
          {props.index}
        </Kbd>
      )}
    </div>
  );
}

/** Labels of what an answer chose, in option order, then the written answer. */
function answerLabels(question: AgentQuestionItem, answer: AgentQuestionAnswerItem | undefined): string[] {
  if (!answer) return [];
  const labels = question.options.filter((o) => answer.option_ids.includes(o.id)).map((o) => o.label);
  if (answer.other) labels.push(answer.other);
  return labels;
}

function useTimelineEntry(issueId: string, id: string | null | undefined): TimelineEntry | undefined {
  const { data } = useQuery({
    ...issueTimelineOptions(issueId),
    select: (entries) => (id ? entries.find((e) => e.id === id) : undefined),
  });
  return data;
}

/**
 * A closed question collapses to one line that opens to a row per question.
 * The rows ease in and out, so the comments below move instead of jumping.
 */
function CollapsedQuestion({ testId, icon, summary, question, value, extraRows }: {
  testId: string;
  icon: ReactNode;
  summary: string;
  question: AgentQuestion;
  value: (q: AgentQuestionItem) => ReactNode;
  extraRows?: Array<{ label: string; value: string }>;
}) {
  const [open, setOpen] = useState(false);
  const contentId = useId();
  return (
    <div data-testid={testId} className="mt-3 rounded-lg border border-border/70 bg-muted/40">
      <button
        type="button"
        aria-expanded={open}
        aria-controls={open ? contentId : undefined}
        onClick={() => setOpen(!open)}
        className="flex w-full items-center gap-1.5 px-3 py-2 text-left text-label text-muted-foreground hover:text-foreground"
      >
        {icon}
        <span className="min-w-0 truncate">
          {summary}
          {" · "}
          {question.questions.map((q) => q.title).join(" · ")}
        </span>
        <ChevronRight className={cn("ml-auto size-3.5 shrink-0 transition-transform duration-150 ease-ui-out motion-reduce:transition-none", open && "rotate-90")} />
      </button>
      <PanelDisclosure open={open} id={contentId}>
        <dl className="space-y-2 border-t border-border/60 px-3 py-2">
          {question.questions.map((q) => (
            <div key={q.id} className="min-w-0 space-y-0.5">
              <dt className="text-label text-muted-foreground wrap-anywhere">{q.title}</dt>
              <dd className="text-label text-foreground wrap-anywhere">{value(q)}</dd>
            </div>
          ))}
          {extraRows?.map((row) => (
            <div key={row.label} className="min-w-0 space-y-0.5">
              <dt className="text-label text-muted-foreground wrap-anywhere">{row.label}</dt>
              <dd className="whitespace-pre-wrap text-label text-foreground wrap-anywhere">{row.value}</dd>
            </div>
          ))}
        </dl>
      </PanelDisclosure>
    </div>
  );
}

/**
 * A dismissed question opens, read-only, to each question's options, so the
 * discussion that follows can still refer to them.
 */
function DismissedQuestion({ question }: { question: AgentQuestion }) {
  const { t } = useT("issues");
  const separator = t(($) => $.comment.question.list_separator);
  return (
    <CollapsedQuestion
      testId="agent-question-dismissed"
      icon={<CircleSlash className="size-3.5 shrink-0" />}
      summary={t(($) => $.comment.question.dismissed)}
      question={question}
      value={(q) => q.options.map((o) => o.label).join(separator)}
    />
  );
}

/** An answered question opens to the answers. */
function AnsweredQuestion({ issueId, entry, question }: { issueId: string; entry: TimelineEntry; question: AgentQuestion }) {
  const { t } = useT("issues");
  const { getActorName } = useActorName();
  const answerEntry = useTimelineEntry(issueId, entry.question_answer_comment_id);
  const answers = answerEntry && !isDeletedComment(answerEntry) ? answerEntry.question_answer?.answers : undefined;
  const note = answerEntry && !isDeletedComment(answerEntry) ? answerEntry.question_answer?.note : undefined;
  const answeredBy = answerEntry ? answerEntry.actor_name || getActorName(answerEntry.actor_type, answerEntry.actor_id) : null;
  const separator = t(($) => $.comment.question.list_separator);
  return (
    <CollapsedQuestion
      testId="agent-question-answered"
      icon={<CheckCircle2 className="size-3.5 shrink-0 text-success" />}
      summary={answeredBy
        ? t(($) => $.comment.question.answered_by, { name: answeredBy })
        : t(($) => $.comment.question.answered)}
      question={question}
      value={(q) => {
        if (!answers) return "—";
        return answerLabels(q, answers.find((a) => a.question_id === q.id)).join(separator)
          || <span className="text-muted-foreground">{t(($) => $.comment.question.not_answered)}</span>;
      }}
      extraRows={note ? [{ label: t(($) => $.comment.question.note_label), value: note }] : undefined}
    />
  );
}

/**
 * The body of a member's answer: which question it answers and what was
 * chosen, in the reader's language. Falls back to the Markdown copy when the
 * question is not in this timeline.
 */
export function AgentQuestionAnswerBody({ issueId, entry }: { issueId: string; entry: TimelineEntry }) {
  const { t } = useT("issues");
  const { getActorName } = useActorName();
  const questionEntry = useTimelineEntry(issueId, entry.question_answer?.question_comment_id);
  const question = questionEntry ? questionEntry.question : undefined;
  if (!question?.questions?.length || !entry.question_answer) {
    return <ReadonlyContent content={entry.content ?? ""} attachments={entry.attachments} />;
  }
  const asker = questionEntry!.actor_name || getActorName(questionEntry!.actor_type, questionEntry!.actor_id);
  const answers = entry.question_answer.answers;
  return (
    <div data-testid="agent-question-answer">
      <div className="flex items-center gap-1.5 text-caption text-muted-foreground">
        <CornerUpLeft className="size-3" />
        {t(($) => $.comment.question.answered_question_of, { name: asker })}
      </div>
      <div className="mt-1 space-y-0.5">
        {question.questions.map((q) => (
          <div key={q.id}>
            {question.questions.length > 1 && <span className="text-muted-foreground">{q.title} · </span>}
            {answerLabels(q, answers.find((a) => a.question_id === q.id)).join(t(($) => $.comment.question.list_separator))
              || <span className="text-muted-foreground">{t(($) => $.comment.question.not_answered)}</span>}
          </div>
        ))}
      </div>
      {!!entry.question_answer.annotations?.length && (
        <div data-testid="agent-question-answer-annotations" className="mt-2 space-y-3 border-t border-border/60 pt-2">
          {entry.question_answer.annotations.map((a, i) => (
            <div key={i}>
              <blockquote className="whitespace-pre-wrap break-words border-l-2 border-border pl-2 text-muted-foreground">
                {trimQuoteBlankLines(a.quote)}
              </blockquote>
              <div className="mt-1"><ReadonlyContent content={a.note} /></div>
            </div>
          ))}
        </div>
      )}
      {entry.question_answer.note && (
        <div className="mt-2 border-t border-border/60 pt-2">
          <div className="text-caption text-muted-foreground">
            {t(($) => $.comment.question.note_label)}
          </div>
          <div className="mt-0.5 whitespace-pre-wrap text-body text-foreground">
            {entry.question_answer.note}
          </div>
        </div>
      )}
    </div>
  );
}
