"use client";

import { useEffect, useId, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { Check, CheckCircle2, ChevronRight, CircleSlash, CornerUpLeft, Loader2, X } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Kbd } from "@multica/ui/components/ui/kbd";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { cn } from "@multica/ui/lib/utils";
import { ApiError } from "@multica/core/api";
import { registerDraftCleanup } from "@multica/core/drafts";
import { getCurrentSlug, getCurrentWsId } from "@multica/core/platform";
import { issueTimelineOptions } from "@multica/core/issues/queries";
import { useAnswerCommentQuestion, useDismissCommentQuestion } from "@multica/core/issues/mutations";
import { isDeletedComment } from "@multica/core/issues/comment-deletion";
import { useActorName } from "@multica/core/workspace/hooks";
import type { AgentQuestion, AgentQuestionAnswerItem, AgentQuestionItem, TimelineEntry } from "@multica/core/types";
import { ActorAvatar } from "../../common/actor-avatar";
import { ReadonlyContent } from "../../editor";
import { PanelDisclosure } from "../../layout/panel-nav";
import { useT } from "../../i18n";
import { useRegisterOpenQuestionCard } from "../hooks/use-offscreen-open-question";

// Agent questions (MUL-7067). An agent posts a question as an ordinary
// comment carrying a structured `question`; this card is how people answer
// it. Submitting posts the answer as the member's reply under the question,
// which starts the asking agent's next run. Dismissing (the card's ×) closes
// it without an answer and starts nothing (MUL-11760). The comment's
// `content` stays a Markdown copy for every client that does not draw the
// card.

const OTHER = "__other__";
const MAX_CACHED_DRAFTS = 100;

interface Draft {
  selected: string[];
  other: string;
}

interface CardDraft {
  step: number;
  drafts: Record<string, Draft>;
}

// In-memory cache so in-progress selections, `Other` text, and the active step
// survive Virtuoso unmounts and issue/tab navigation within the session.
const cardDraftCache = new Map<string, CardDraft>();

registerDraftCleanup({
  storageKey: "multica_question_card_drafts",
  workspaceScoped: false,
  resetInMemory: () => cardDraftCache.clear(),
});

function draftCacheKey(issueId: string, commentId: string): string {
  return `${getCurrentWsId() ?? getCurrentSlug() ?? ""}:${issueId}:${commentId}`;
}

function hasMeaningfulDraft(card: CardDraft): boolean {
  if (card.step > 0) return true;
  return Object.values(card.drafts).some(
    (d) => d.selected.length > 0 || d.other.trim().length > 0,
  );
}

function saveCardDraft(key: string, card: CardDraft): void {
  if (!hasMeaningfulDraft(card)) {
    cardDraftCache.delete(key);
    return;
  }
  cardDraftCache.delete(key);
  cardDraftCache.set(key, card);
  while (cardDraftCache.size > MAX_CACHED_DRAFTS) {
    const oldest = cardDraftCache.keys().next().value;
    if (oldest !== undefined) cardDraftCache.delete(oldest);
  }
}

function sanitizeCardDraft(
  cached: CardDraft | undefined,
  questions: AgentQuestionItem[],
): CardDraft {
  if (!cached || questions.length === 0) return { step: 0, drafts: {} };
  const step = Math.min(Math.max(0, Math.floor(cached.step)), questions.length - 1);
  const drafts: Record<string, Draft> = {};
  for (const q of questions) {
    const raw = cached.drafts[q.id];
    if (!raw) continue;
    const valid = new Set(q.options.map((o) => o.id));
    if (q.allow_other) valid.add(OTHER);
    const selected: string[] = [];
    for (const id of raw.selected) {
      if (valid.has(id) && !selected.includes(id)) {
        selected.push(id);
        if (q.type === "single") break;
      }
    }
    const other = q.allow_other ? raw.other : "";
    if (selected.length > 0 || other.trim().length > 0) {
      drafts[q.id] = { selected, other };
    }
  }
  return { step, drafts };
}

/** The question a comment carries, or null for a plain or deleted comment. */
export function commentQuestion(entry: TimelineEntry): AgentQuestion | null {
  if (isDeletedComment(entry)) return null;
  return entry.question?.questions?.length ? entry.question : null;
}

/** True for a question still waiting for its first answer or a dismissal. */
export function isOpenQuestion(entry: TimelineEntry): boolean {
  return entry.type === "comment" && !!commentQuestion(entry) && !entry.question_answered_at;
}

function isDraftComplete(draft: Draft | undefined): boolean {
  if (!draft || draft.selected.length === 0) return false;
  return !draft.selected.includes(OTHER) || draft.other.trim() !== "";
}

function toAnswer(question: AgentQuestionItem, draft: Draft): AgentQuestionAnswerItem {
  const other = draft.selected.includes(OTHER) ? draft.other.trim() : "";
  return {
    question_id: question.id,
    option_ids: draft.selected.filter((id) => id !== OTHER),
    ...(other ? { other } : {}),
  };
}

/**
 * A comment body: the question card for an agent question, the answer summary
 * for an answer, and the Markdown content for everything else.
 */
export function CommentBodyContent({ issueId, entry }: { issueId: string; entry: TimelineEntry }) {
  const question = commentQuestion(entry);
  if (question) return <AgentQuestionBody issueId={issueId} entry={entry} question={question} />;
  if (entry.question_answer && !isDeletedComment(entry)) return <AgentQuestionAnswerBody issueId={issueId} entry={entry} />;
  return <ReadonlyContent content={entry.content ?? ""} attachments={entry.attachments} />;
}

/**
 * The body of a question comment: the agent's text, then the card. Replaces
 * the Markdown copy in `content`.
 */
export function AgentQuestionBody({ issueId, entry, question }: { issueId: string; entry: TimelineEntry; question: AgentQuestion }) {
  const closed = Boolean(entry.question_dismissed || entry.question_answered_at);
  const draftKey = draftCacheKey(issueId, entry.id);
  useEffect(() => {
    if (closed) cardDraftCache.delete(draftKey);
  }, [closed, draftKey]);

  return (
    <>
      {question.text ? <ReadonlyContent content={question.text} attachments={entry.attachments} /> : null}
      {entry.question_dismissed
        ? <DismissedQuestion question={question} />
        : entry.question_answered_at
          ? <AnsweredQuestion issueId={issueId} entry={entry} question={question} />
          : <AgentQuestionCard key={draftKey} draftKey={draftKey} issueId={issueId} entry={entry} question={question} />}
    </>
  );
}

function AgentQuestionCard({ draftKey, issueId, entry, question }: { draftKey: string; issueId: string; entry: TimelineEntry; question: AgentQuestion }) {
  const { t } = useT("issues");
  const { getActorName } = useActorName();
  const registerCard = useRegisterOpenQuestionCard(entry.id);
  const agentName = entry.actor_name || getActorName(entry.actor_type, entry.actor_id);
  const answer = useAnswerCommentQuestion(issueId);
  const dismissal = useDismissCommentQuestion(issueId);
  const busy = answer.isPending || dismissal.isPending;
  const [card, setCard] = useState<CardDraft>(() =>
    sanitizeCardDraft(cardDraftCache.get(draftKey), question.questions),
  );
  const cardRef = useRef(card);
  const otherRef = useRef<HTMLInputElement>(null);

  const { step, drafts } = card;
  const questions = question.questions;
  const current = questions[Math.min(step, questions.length - 1)]!;
  const draft = drafts[current.id];
  const multi = questions.length > 1;
  const isLast = step >= questions.length - 1;
  const allComplete = questions.every((q) => isDraftComplete(drafts[q.id]));
  const choiceIds = useMemo(
    () => [...current.options.map((o) => o.id), ...(current.allow_other ? [OTHER] : [])],
    [current],
  );

  const updateCard = (updater: (prev: CardDraft) => CardDraft) => {
    const next = updater(cardRef.current);
    cardRef.current = next;
    saveCardDraft(draftKey, next);
    setCard(next);
  };

  const setStep = (nextStep: number) => {
    const clamped = Math.min(Math.max(0, nextStep), questions.length - 1);
    updateCard((prev) => ({ ...prev, step: clamped }));
  };

  const toggle = (id: string) => {
    updateCard((prev) => {
      const cur = prev.drafts[current.id] ?? { selected: [], other: "" };
      const selected = current.type === "multiple"
        ? cur.selected.includes(id) ? cur.selected.filter((x) => x !== id) : [...cur.selected, id]
        : [id];
      return { ...prev, drafts: { ...prev.drafts, [current.id]: { ...cur, selected } } };
    });
    if (id === OTHER) requestAnimationFrame(() => otherRef.current?.focus());
  };

  const submit = () => {
    if (!allComplete || busy) return;
    const answers = questions.map((q) => toAnswer(q, drafts[q.id]!));
    const key = draftKey;
    answer.mutateAsync({ commentId: entry.id, answers }).then(
      (result) => {
        cardDraftCache.delete(key);
        // Saved, but the agent did not start: a reply in the thread starts it.
        if (result?.agent_started === false) {
          toast.warning(t(($) => $.comment.question.saved_not_started, { name: agentName }));
        }
      },
      (err: unknown) => {
        if (err instanceof ApiError && err.status === 409 && closedFirst(err)) {
          cardDraftCache.delete(key);
        }
        toast.error(answerErrorMessage(err, agentName, t));
      },
    );
  };

  const dismiss = () => {
    if (busy) return;
    const key = draftKey;
    dismissal.mutateAsync(entry.id).then(
      () => {
        cardDraftCache.delete(key);
      },
      (err: unknown) => {
        if (err instanceof ApiError && err.status === 409 && closedFirst(err)) {
          cardDraftCache.delete(key);
        }
        toast.error(dismissErrorMessage(err, agentName, t));
      },
    );
  };

  const dismissButton = (
    <TooltipHint label={t(($) => $.comment.question.dismiss_hint, { name: agentName })}>
      <Button
        size="icon-xs"
        variant="ghost"
        aria-label={t(($) => $.comment.question.dismiss)}
        onClick={dismiss}
        disabled={busy}
        data-testid="agent-question-dismiss"
        className="shrink-0 text-muted-foreground"
      >
        <X />
      </Button>
    </TooltipHint>
  );

  const advance = () => {
    if (!isDraftComplete(draft)) return;
    if (isLast) submit();
    else setStep(step + 1);
  };

  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (busy || e.nativeEvent.isComposing) return;
    const target = e.target as HTMLElement;
    // Buttons and tabs keep their own Enter: Back on Enter goes back.
    if (target.closest("button")) return;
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
      className="mt-2.5 overflow-hidden rounded-lg border border-border bg-background outline-none"
    >
      {multi && (
        <div className="flex items-center gap-1 border-b border-border/60 px-2 py-1.5" role="tablist">
          {questions.map((q, i) => {
            const done = isDraftComplete(drafts[q.id]);
            return (
              <button
                key={q.id}
                type="button"
                role="tab"
                aria-selected={i === step}
                onClick={() => setStep(i)}
                className={cn(
                  "inline-flex h-6 min-w-0 items-center gap-1.5 rounded-sm px-2 text-caption font-medium transition-colors",
                  i === step ? "bg-muted text-foreground" : "text-muted-foreground hover:text-foreground",
                )}
              >
                {done ? <Check className="size-3 shrink-0 text-success" /> : <span className="tabular-nums text-faint-foreground">{i + 1}</span>}
                <span className="truncate">{q.title}</span>
              </button>
            );
          })}
          <span className="ml-auto shrink-0 pr-1 text-micro tabular-nums text-muted-foreground">
            {step + 1} / {questions.length}
          </span>
          {dismissButton}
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
          className="-mx-1 mt-2.5 flex flex-col gap-0.5"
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

      <div className="flex items-center gap-2 border-t border-border/60 px-3 py-2">
        <span className="flex min-w-0 items-center gap-1.5 text-caption text-muted-foreground">
          <ActorAvatar actorType={entry.actor_type} actorId={entry.actor_id} size="xs" />
          <span className="truncate">{t(($) => $.comment.question.continues, { name: agentName })}</span>
        </span>
        <div className="ml-auto flex shrink-0 items-center gap-1">
          {multi && step > 0 && (
            <Button size="sm" variant="ghost" onClick={() => setStep(step - 1)} disabled={busy}>
              {t(($) => $.comment.question.previous)}
            </Button>
          )}
          {isLast ? (
            <Button size="sm" onClick={submit} disabled={!allComplete || busy} data-testid="agent-question-submit">
              {answer.isPending && <Loader2 className="animate-spin motion-reduce:animate-none" />}
              {t(($) => $.comment.question.submit)}
            </Button>
          ) : (
            <Button size="sm" variant="outline" onClick={advance} disabled={!isDraftComplete(draft)}>
              {t(($) => $.comment.question.next)}
            </Button>
          )}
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
    const closed = err.status === 409 ? closedFirst(err) : null;
    if (closed) return closedMessage(closed, t);
  }
  return t(($) => $.comment.question.dismiss_failed);
}

/**
 * How the question closed when a 409 says someone got there first: the body
 * carries the question as it now stands. Null when the 409 is about
 * something else.
 */
function closedFirst(err: ApiError): "answered" | "dismissed" | null {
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
      onClick={toggle}
      onKeyDown={(e) => {
        if (e.key === " " && (e.target as HTMLElement).tagName !== "INPUT") {
          e.preventDefault();
          toggle();
        }
      }}
      className={cn(
        "group/opt flex cursor-pointer items-start gap-2.5 rounded-md px-2 py-1.5 outline-none transition-colors focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring",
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
function CollapsedQuestion({ testId, icon, summary, question, value }: {
  testId: string;
  icon: ReactNode;
  summary: string;
  question: AgentQuestion;
  value: (q: AgentQuestionItem) => string;
}) {
  const [open, setOpen] = useState(false);
  const contentId = useId();
  return (
    <div data-testid={testId} className="mt-2.5 rounded-lg border border-border/70 bg-muted/40">
      <button
        type="button"
        aria-expanded={open}
        aria-controls={open ? contentId : undefined}
        onClick={() => setOpen(!open)}
        className="flex w-full items-center gap-1.5 px-3 py-2 text-left text-label text-muted-foreground hover:text-foreground"
      >
        {icon}
        <span className="truncate">
          {summary}
          {" · "}
          {question.questions.map((q) => q.title).join(" · ")}
        </span>
        <ChevronRight className={cn("ml-auto size-3.5 shrink-0 transition-transform duration-150 ease-ui-out motion-reduce:transition-none", open && "rotate-90")} />
      </button>
      <PanelDisclosure open={open} id={contentId}>
        <dl className="grid grid-cols-[minmax(0,auto)_minmax(0,1fr)] gap-x-3 gap-y-1 border-t border-border/60 px-3 py-2">
          {question.questions.map((q) => (
            <div key={q.id} className="contents">
              <dt className="text-label text-muted-foreground">{q.title}</dt>
              <dd className="text-label text-foreground">{value(q)}</dd>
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
      value={(q) => answerLabels(q, answers?.find((a) => a.question_id === q.id)).join(separator) || "—"}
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
            {answerLabels(q, answers.find((a) => a.question_id === q.id)).join(t(($) => $.comment.question.list_separator))}
          </div>
        ))}
      </div>
    </div>
  );
}
