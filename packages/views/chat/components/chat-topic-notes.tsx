"use client";

import { useEffect, useRef, useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Check, Circle, Plus, RotateCcw, X } from "@multica/ui/icons";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { Button } from "@multica/ui/components/ui/button";
import { cn } from "@multica/ui/lib/utils";
import { useAuthStore } from "@multica/core/auth";
import { chatTopicNoteOptions, editChatTopicNote } from "@multica/core/chat/topics";
import { isImeComposing } from "@multica/core/utils";
import type {
  ChatTopicLink,
  ChatTopicLinkKind,
  ChatTopicNoteBody,
} from "@multica/core/types";
import { RichContent } from "../../rich-content";
import { useLocale, useT } from "../../i18n";
import { useFormatTimeAgo } from "./use-format-time-ago";

type Addable = "decision" | "question" | "link";

const LIMITS = { status: 200, summary: 2000, item: 500 } as const;

const ISSUE_IDENTIFIER = /^[A-Za-z][A-Za-z0-9]*-\d+$/;
const PULL_REQUEST = /^(?:https?:\/\/[^/]+\/[^/]+\/[^/]+\/pull\/\d+|[\w.-]+\/[\w.-]+#\d+)$/;

/** The kind of a link the person typed or pasted. */
export function linkKindOf(ref: string): ChatTopicLinkKind {
  if (ref.startsWith("mention://issue/") || ISSUE_IDENTIFIER.test(ref)) return "issue";
  if (ref.startsWith("mention://doc/")) return "doc";
  if (PULL_REQUEST.test(ref)) return "pull_request";
  return "url";
}

/**
 * The structured note beside a topic: status line, summary, decisions, open
 * questions and links. Sections with nothing in them stay hidden; one "Add"
 * menu brings up decision, question or link. Every edit shows at once and is
 * saved in the background; if someone else changed the note first, the
 * latest version replaces the edit and a short notice says so. When the
 * topic's agent session last started fresh from this note, a marker says when.
 */
export function ChatTopicNotes({
  sessionId,
  topicId,
  restartedAt = null,
  readOnly = false,
}: {
  sessionId: string;
  topicId: string;
  /** The topic's `restarted_at`: when a turn last started fresh from the note. */
  restartedAt?: string | null;
  readOnly?: boolean;
}) {
  const { t } = useT("chat");
  const locale = useLocale();
  const qc = useQueryClient();
  const userId = useAuthStore((s) => s.user?.id ?? null);
  const { data: note } = useQuery(chatTopicNoteOptions(sessionId, topicId));
  const [notice, setNotice] = useState<"conflict" | null>(null);
  const [adding, setAdding] = useState<Addable | null>(null);

  useEffect(() => {
    setNotice(null);
    setAdding(null);
  }, [topicId]);

  const restartMarker = restartedAt ? <ChatTopicRestartMarker restartedAt={restartedAt} /> : null;
  if (!note) return restartMarker;

  const edit = (change: (body: ChatTopicNoteBody) => ChatTopicNoteBody) => {
    setNotice(null);
    void editChatTopicNote(qc, sessionId, topicId, change).then((result) => {
      if (result === "conflict") setNotice("conflict");
      else if (result === "failed") toast.error(t(($) => $.topics.notes.save_failed));
    });
  };

  const formatDate = (iso: string | null | undefined) => {
    const time = iso ? Date.parse(iso) : NaN;
    return Number.isNaN(time)
      ? ""
      : new Intl.DateTimeFormat(locale, { month: "short", day: "numeric" }).format(time);
  };

  const now = () => new Date().toISOString();
  const openQuestions = note.open_questions.filter((q) => !q.answered_at);
  const answered = note.open_questions.filter((q) => !!q.answered_at);
  const showDecisions = note.decisions.length > 0 || adding === "decision";
  const showQuestions = note.open_questions.length > 0 || adding === "question";
  const showLinks = note.links.length > 0 || adding === "link";

  const sameItem = <T extends { id: string }>(target: T, targetIndex: number) =>
    (item: T, index: number) => (target.id ? item.id === target.id : index === targetIndex);

  return (
    <div data-slot="chat-topic-notes" className="flex flex-col gap-3">
      {restartMarker}
      {notice === "conflict" && (
        <div
          role="status"
          className="flex items-start gap-2 rounded-md bg-warning/10 px-2 py-1.5 text-caption text-foreground ring-1 ring-warning/30"
        >
          <span className="min-w-0 flex-1">{t(($) => $.topics.notes.conflict)}</span>
          <IconButton
            label={t(($) => $.topics.notes.dismiss)}
            size="icon-xs"
            className="-my-0.5 shrink-0 text-muted-foreground"
            onClick={() => setNotice(null)}
          >
            <X aria-hidden />
          </IconButton>
        </div>
      )}

      <InlineField
        label={t(($) => $.topics.notes.status_label)}
        placeholder={t(($) => $.topics.notes.status_placeholder)}
        value={note.status}
        maxLength={LIMITS.status}
        readOnly={readOnly}
        onCommit={(status) => edit((body) => ({ ...body, status }))}
      />
      <InlineField
        multiline
        label={t(($) => $.topics.notes.summary_label)}
        placeholder={t(($) => $.topics.notes.summary_placeholder)}
        value={note.summary}
        maxLength={LIMITS.summary}
        readOnly={readOnly}
        onCommit={(summary) => edit((body) => ({ ...body, summary }))}
      />

      {showDecisions && (
        <NoteSection title={t(($) => $.topics.notes.decisions)}>
          {note.decisions.map((decision, index) => (
            <NoteItem
              key={decision.id || `new-${index}`}
              text={decision.text}
              meta={formatDate(decision.at)}
              removeLabel={readOnly ? undefined : t(($) => $.topics.notes.remove)}
              onRemove={() =>
                edit((body) => ({
                  ...body,
                  decisions: body.decisions.filter((d, i) => !sameItem(decision, index)(d, i)),
                }))
              }
            />
          ))}
          {adding === "decision" && (
            <AddInput
              label={t(($) => $.topics.notes.decision_placeholder)}
              onCancel={() => setAdding(null)}
              onSubmit={(text) => {
                setAdding(null);
                edit((body) => ({
                  ...body,
                  decisions: [
                    ...body.decisions,
                    { id: "", text, at: now(), by_type: "member", by_id: userId },
                  ],
                }));
              }}
            />
          )}
        </NoteSection>
      )}

      {showQuestions && (
        <NoteSection title={t(($) => $.topics.notes.open_questions)}>
          {openQuestions.map((question) => {
            const index = note.open_questions.indexOf(question);
            return (
              <QuestionItem
                key={question.id || `new-${index}`}
                text={question.text}
                meta={formatDate(question.asked_at)}
                answered={false}
                toggleLabel={readOnly ? undefined : t(($) => $.topics.notes.mark_answered)}
                onToggle={() =>
                  edit((body) => ({
                    ...body,
                    open_questions: body.open_questions.map((q, i) =>
                      sameItem(question, index)(q, i) ? { ...q, answered_at: now() } : q,
                    ),
                  }))
                }
              />
            );
          })}
          {adding === "question" && (
            <AddInput
              label={t(($) => $.topics.notes.question_placeholder)}
              onCancel={() => setAdding(null)}
              onSubmit={(text) => {
                setAdding(null);
                edit((body) => ({
                  ...body,
                  open_questions: [
                    ...body.open_questions,
                    { id: "", text, asked_at: now(), answered_at: null, answer: "", task_id: null },
                  ],
                }));
              }}
            />
          )}
          {answered.length > 0 && (
            <div className="mt-1 flex flex-col gap-1">
              <div className="text-caption text-muted-foreground">{t(($) => $.topics.notes.answered)}</div>
              {answered.map((question) => {
                const index = note.open_questions.indexOf(question);
                return (
                  <QuestionItem
                    key={question.id || `answered-${index}`}
                    text={question.text}
                    answer={question.answer}
                    meta={formatDate(question.answered_at)}
                    answered
                    toggleLabel={readOnly ? undefined : t(($) => $.topics.notes.mark_unanswered)}
                    onToggle={() =>
                      edit((body) => ({
                        ...body,
                        open_questions: body.open_questions.map((q, i) =>
                          sameItem(question, index)(q, i) ? { ...q, answered_at: null } : q,
                        ),
                      }))
                    }
                  />
                );
              })}
            </div>
          )}
        </NoteSection>
      )}

      {showLinks && (
        <NoteSection title={t(($) => $.topics.notes.links)}>
          <div className="flex flex-wrap gap-1">
            {note.links.map((link, index) => (
              <LinkChip
                key={link.id || `new-${index}`}
                link={link}
                removeLabel={readOnly ? undefined : t(($) => $.topics.notes.remove)}
                onRemove={() =>
                  edit((body) => ({
                    ...body,
                    links: body.links.filter((l, i) => !sameItem(link, index)(l, i)),
                  }))
                }
              />
            ))}
          </div>
          {adding === "link" && (
            <AddInput
              label={t(($) => $.topics.notes.link_placeholder)}
              onCancel={() => setAdding(null)}
              onSubmit={(ref) => {
                setAdding(null);
                edit((body) => ({
                  ...body,
                  links: [...body.links, { id: "", kind: linkKindOf(ref), ref, title: "" }],
                }));
              }}
            />
          )}
        </NoteSection>
      )}

      {!readOnly && (
        <DropdownMenu>
          <DropdownMenuTrigger
            render={
              <Button variant="ghost" size="xs" className="self-start text-muted-foreground" />
            }
          >
            <Plus aria-hidden />
            {t(($) => $.topics.notes.add)}
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start" className="w-auto">
            <DropdownMenuItem onClick={() => setAdding("decision")}>
              {t(($) => $.topics.notes.add_decision)}
            </DropdownMenuItem>
            <DropdownMenuItem onClick={() => setAdding("question")}>
              {t(($) => $.topics.notes.add_question)}
            </DropdownMenuItem>
            <DropdownMenuItem onClick={() => setAdding("link")}>
              {t(($) => $.topics.notes.add_link)}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      )}
    </div>
  );
}

/** One muted line: when the topic's agent session last started fresh from its note. */
function ChatTopicRestartMarker({ restartedAt }: { restartedAt: string }) {
  const { t } = useT("chat");
  const formatTimeAgo = useFormatTimeAgo();
  const text = t(($) => $.topics.restarted, { time: formatTimeAgo(restartedAt) });
  return (
    <div
      data-slot="chat-topic-restart-marker"
      className="flex min-w-0 items-center gap-1.5 text-caption text-muted-foreground"
    >
      <RotateCcw aria-hidden className="size-3 shrink-0" />
      <TruncatedTooltip content={text}>
        <span className="min-w-0 flex-1 truncate">{text}</span>
      </TruncatedTooltip>
    </div>
  );
}

function NoteSection({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="flex flex-col gap-1">
      <h3 className="text-caption font-medium text-muted-foreground">{title}</h3>
      {children}
    </section>
  );
}

/**
 * Click-to-edit text. Enter saves (Shift+Enter is a new line in the summary),
 * Escape puts the old text back. Hidden when read-only and empty.
 */
function InlineField({
  label,
  placeholder,
  value,
  maxLength,
  multiline = false,
  readOnly,
  onCommit,
}: {
  label: string;
  placeholder: string;
  value: string;
  maxLength: number;
  multiline?: boolean;
  readOnly: boolean;
  onCommit: (value: string) => void;
}) {
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState(value);
  const fieldRef = useRef<HTMLInputElement & HTMLTextAreaElement>(null);
  const buttonRef = useRef<HTMLButtonElement>(null);
  const doneRef = useRef(false);

  useEffect(() => {
    if (!editing) return;
    fieldRef.current?.focus();
    fieldRef.current?.select();
  }, [editing]);

  if (readOnly && !value) return null;
  if (readOnly) {
    return <p className="whitespace-pre-wrap break-words text-body">{value}</p>;
  }

  const finish = (commit: boolean) => {
    if (doneRef.current) return;
    doneRef.current = true;
    setEditing(false);
    const next = draft.trim();
    if (commit && next !== value) onCommit(next);
    window.requestAnimationFrame(() => buttonRef.current?.focus());
  };

  if (editing) {
    const shared = {
      ref: fieldRef,
      value: draft,
      maxLength,
      "aria-label": label,
      onChange: (e: React.ChangeEvent<HTMLInputElement & HTMLTextAreaElement>) =>
        setDraft(e.target.value),
      onBlur: () => finish(true),
      onKeyDown: (e: React.KeyboardEvent) => {
        if (isImeComposing(e)) return;
        if (e.key === "Enter" && !(multiline && e.shiftKey)) {
          e.preventDefault();
          finish(true);
        } else if (e.key === "Escape") {
          e.preventDefault();
          e.stopPropagation();
          finish(false);
        }
      },
      className:
        "w-full rounded-sm bg-background px-1.5 py-1 text-body outline-none ring-1 ring-border focus-visible:ring-brand",
    };
    return multiline ? <textarea rows={4} {...shared} /> : <input {...shared} />;
  }

  return (
    <button
      ref={buttonRef}
      type="button"
      aria-label={value ? `${label}: ${value}` : label}
      onClick={() => {
        doneRef.current = false;
        setDraft(value);
        setEditing(true);
      }}
      className={cn(
        "w-full whitespace-pre-wrap break-words rounded-sm px-1.5 py-1 text-left text-body outline-none transition-colors hover:bg-accent focus-visible:ring-1 focus-visible:ring-brand",
        !value && "text-muted-foreground",
      )}
    >
      {value || placeholder}
    </button>
  );
}

function AddInput({
  label,
  onSubmit,
  onCancel,
}: {
  label: string;
  onSubmit: (text: string) => void;
  onCancel: () => void;
}) {
  const [value, setValue] = useState("");
  return (
    <input
      autoFocus
      value={value}
      maxLength={LIMITS.item}
      aria-label={label}
      placeholder={label}
      onChange={(e) => setValue(e.target.value)}
      onBlur={() => {
        if (!value.trim()) onCancel();
      }}
      onKeyDown={(e) => {
        if (isImeComposing(e)) return;
        if (e.key === "Enter") {
          e.preventDefault();
          const text = value.trim();
          if (text) onSubmit(text);
          else onCancel();
        } else if (e.key === "Escape") {
          e.preventDefault();
          e.stopPropagation();
          onCancel();
        }
      }}
      className="w-full rounded-sm bg-background px-1.5 py-1 text-body outline-none ring-1 ring-border placeholder:text-muted-foreground focus-visible:ring-brand"
    />
  );
}

function NoteItem({
  text,
  meta,
  removeLabel,
  onRemove,
}: {
  text: string;
  meta: string;
  removeLabel?: string;
  onRemove: () => void;
}) {
  return (
    <div className="group/item flex min-w-0 items-start gap-1.5 text-body">
      <span aria-hidden className="mt-2 size-1 shrink-0 rounded-full bg-muted-foreground" />
      <span className="min-w-0 flex-1 break-words">
        {text}
        {meta && <span className="ml-1.5 text-caption text-muted-foreground">{meta}</span>}
      </span>
      {removeLabel && (
        <IconButton
          label={removeLabel}
          size="icon-xs"
          className="-my-0.5 shrink-0 text-muted-foreground opacity-0 group-hover/item:opacity-100 focus-visible:opacity-100"
          onClick={onRemove}
        >
          <X aria-hidden />
        </IconButton>
      )}
    </div>
  );
}

function QuestionItem({
  text,
  answer,
  meta,
  answered,
  toggleLabel,
  onToggle,
}: {
  text: string;
  answer?: string;
  meta: string;
  answered: boolean;
  toggleLabel?: string;
  onToggle: () => void;
}) {
  const Icon = answered ? Check : Circle;
  return (
    <div className={cn("flex min-w-0 items-start gap-1.5 text-body", answered && "text-muted-foreground")}>
      {toggleLabel ? (
        <button
          type="button"
          aria-label={`${toggleLabel}: ${text}`}
          aria-pressed={answered}
          onClick={onToggle}
          className="mt-0.5 flex size-4 shrink-0 items-center justify-center rounded-sm text-muted-foreground outline-none transition-colors hover:text-foreground focus-visible:ring-1 focus-visible:ring-brand"
        >
          <Icon aria-hidden className="size-3.5" />
        </button>
      ) : (
        <Icon aria-hidden className="mt-0.5 size-3.5 shrink-0 text-muted-foreground" />
      )}
      <span className="min-w-0 flex-1 break-words">
        {text}
        {answer && <span className="block text-caption">{answer}</span>}
        {meta && <span className="ml-1.5 text-caption text-muted-foreground">{meta}</span>}
      </span>
    </div>
  );
}

/**
 * A link as a chip. Issue, project and doc mention links render through the
 * same rich content as messages, so they show the existing mention chips.
 */
function LinkChip({
  link,
  removeLabel,
  onRemove,
}: {
  link: ChatTopicLink;
  removeLabel?: string;
  onRemove: () => void;
}) {
  const label = link.title || link.ref;
  const isMention = link.ref.startsWith("mention://");
  const isIdentifier = link.kind === "issue" && ISSUE_IDENTIFIER.test(link.ref);
  const isUrl = /^https?:\/\//i.test(link.ref);
  let body: ReactNode;
  if (isUrl) {
    // A plain anchor keeps an outside link the same size and color as the
    // other chips; the rich-content link style is for message bodies.
    body = (
      <a href={link.ref} target="_blank" rel="noopener noreferrer" className="min-w-0 truncate hover:underline">
        {label}
      </a>
    );
  } else if (isMention || isIdentifier) {
    const markdown = isMention ? `[${label.replace(/[[\]]/g, "")}](${link.ref})` : link.ref;
    body = <RichContent content={markdown} density="compact" phase="settled" className="min-w-0" />;
  } else {
    body = <span className="min-w-0 truncate">{label}</span>;
  }
  return (
    <span className="group/link inline-flex min-w-0 max-w-full items-center gap-0.5 rounded-md border border-surface-border px-1.5 py-0.5 text-caption">
      {body}
      {removeLabel && (
        <IconButton
          label={removeLabel}
          size="icon-xs"
          className="-my-1 -mr-1 shrink-0 text-muted-foreground opacity-0 group-hover/link:opacity-100 focus-visible:opacity-100"
          onClick={onRemove}
        >
          <X aria-hidden />
        </IconButton>
      )}
    </span>
  );
}
