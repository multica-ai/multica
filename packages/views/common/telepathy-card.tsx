"use client";

import { useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { ArrowUp, CheckCircle2, Hourglass, Loader2, Lock } from "@multica/ui/icons";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { cn } from "@multica/ui/lib/utils";
import { isTelepathyShare, type TelepathyLiveness } from "@multica/core/telepathy";
import { isImeComposing } from "@multica/core/utils";
import type { Telepathy, TelepathyDelivery } from "@multica/core/types";
import { useT } from "../i18n";
import { TelepathyIcon, telepathyTone } from "./telepathy-tone";

// Telepathy: a running agent's message to the person it works for, sent
// without ending its turn. The card shows the message where it was sent (an
// issue thread or a chat) and carries its own reply box; the server routes a
// reply to the waiting agent, into the live run, or into a new run.
//
// Every card carries Telepathy's own accent (see telepathy-tone): a tinted
// header band naming it "Telepathy · live run" or "Telepathy · run ended", so
// it never reads as an ordinary comment or reply. An ask wants something from
// the person, so while it is open the card's border takes the warning tone,
// strongest while the agent holds for the reply. A share is FYI: it stays
// calm, and its reply box opens only on Reply.

export interface TelepathyCardProps {
  telepathy: Telepathy;
  agentName: string;
  /** The agent's avatar, drawn by the surface. */
  avatar?: ReactNode;
  /** The agent's message, rendered the way the surface renders Markdown. */
  children: ReactNode;
  /** Whether the run is still live, derived from the run state the page holds. */
  liveness: TelepathyLiveness;
  /** Who answered, once someone has. */
  answeredByName?: string | null;
  /** False for readers who cannot reply (signed out, guests). */
  canReply: boolean;
  /** Sends the reply. Resolves true once the server accepted it. */
  onSend: (content: string, sensitive: boolean) => Promise<boolean>;
  className?: string;
}

type IssuesT = ReturnType<typeof useT<"issues">>["t"];

function deliveryLabel(t: IssuesT, delivery: TelepathyDelivery | undefined): string | null {
  switch (delivery) {
    case "wait":
      return t(($) => $.telepathy.delivery_wait);
    case "run":
      return t(($) => $.telepathy.delivery_run);
    case "follow_up":
      return t(($) => $.telepathy.delivery_follow_up);
    default:
      return null;
  }
}

const inputClassName =
  "w-full min-w-0 rounded-input border border-input bg-background px-2.5 text-title-sm outline-none transition-colors placeholder:text-muted-foreground hover:border-ring/70 focus-visible:border-ring focus-visible:ring-1 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50 md:text-body dark:bg-input/30";

export function TelepathyCard({
  telepathy,
  agentName,
  avatar,
  children,
  liveness,
  answeredByName,
  canReply,
  onSend,
  className,
}: TelepathyCardProps) {
  const { t } = useT("issues");
  const answered = telepathy.status === "answered";
  const share = isTelepathyShare(telepathy);
  const openAsk = !share && !answered;
  const waitingAsk = openAsk && liveness.waiting;
  const [expanded, setExpanded] = useState(false);
  const [value, setValue] = useState("");
  // A share never asks for a sensitive reply.
  const [sensitive, setSensitive] = useState(!share && telepathy.sensitive_reply);
  const [sending, setSending] = useState(false);
  const textareaRef = useRef<HTMLTextAreaElement>(null);
  const secretRef = useRef<HTMLInputElement>(null);
  // An open ask keeps its box open; a share or an answered ask opens it on Reply.
  const showBox = canReply && (openAsk || expanded);
  const canSend = value.trim() !== "" && !sending;

  const focusInput = () => {
    requestAnimationFrame(() => (sensitive ? secretRef : textareaRef).current?.focus());
  };

  const send = () => {
    if (!canSend) return;
    // A secret goes as typed; ordinary text loses stray outer whitespace.
    const content = sensitive ? value : value.trim();
    setSending(true);
    void onSend(content, sensitive).catch(() => false).then((ok) => {
      setSending(false);
      if (!ok) return;
      setValue("");
      setExpanded(false);
    });
  };

  const onKeyDown = (e: KeyboardEvent<HTMLTextAreaElement | HTMLInputElement>) => {
    if (isImeComposing(e)) return;
    if (e.key !== "Enter" || e.shiftKey) return;
    e.preventDefault();
    send();
  };

  const placeholder = sensitive
    ? t(($) => $.telepathy.sensitive_placeholder)
    : t(($) => $.telepathy.reply_placeholder, { name: agentName });
  const delivered = answered ? deliveryLabel(t, telepathy.reply?.delivery) : null;
  const groupLabel = share
    ? liveness.live
      ? t(($) => $.telepathy.group_share_live, { name: agentName })
      : t(($) => $.telepathy.group_share_ended, { name: agentName })
    : liveness.live
      ? t(($) => $.telepathy.group_ask_live, { name: agentName })
      : t(($) => $.telepathy.group_ask_ended, { name: agentName });

  return (
    <div
      role="group"
      aria-label={groupLabel}
      data-testid="telepathy-card"
      data-telepathy-id={telepathy.id}
      data-telepathy-status={telepathy.status}
      data-telepathy-live={liveness.live ? "true" : "false"}
      data-telepathy-kind={share ? "share" : "ask"}
      className={cn(
        "overflow-hidden rounded-lg border",
        waitingAsk
          ? "border-warning/60 bg-warning/5"
          : openAsk
            ? "border-warning/40 bg-background"
            : cn(telepathyTone.border, "bg-background"),
        className,
      )}
    >
      <div
        data-testid="telepathy-card-header"
        className={cn(
          "flex min-w-0 items-center gap-1.5 border-b px-3 py-1.5 text-caption text-muted-foreground",
          telepathyTone.band,
          telepathyTone.border,
        )}
      >
        <TelepathyIcon aria-hidden className={cn("size-3.5 shrink-0", telepathyTone.icon)} />
        <span className={cn("shrink-0 font-semibold", telepathyTone.text)}>
          {liveness.live ? t(($) => $.telepathy.header_live) : t(($) => $.telepathy.header_ended)}
        </span>
        <Badge
          data-testid="telepathy-kind"
          variant="secondary"
          className={cn("ml-0.5", openAsk ? "bg-warning/15 text-foreground" : telepathyTone.badge)}
        >
          {share ? t(($) => $.telepathy.kind_share) : t(($) => $.telepathy.kind_ask)}
        </Badge>
        {avatar ? <span className="ml-1 inline-flex shrink-0">{avatar}</span> : null}
        <span className={cn("truncate", !avatar && "ml-1")}>{t(($) => $.telepathy.from, { name: agentName })}</span>
      </div>

      <div className="px-3 pt-2 pb-3 text-body">{children}</div>

      <div
        data-testid="telepathy-state"
        aria-live="polite"
        className="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5 border-t border-border/60 px-3 py-2 text-caption text-muted-foreground"
      >
        {answered && (
          <>
            <CheckCircle2 aria-hidden className="size-3.5 shrink-0 text-success" />
            <span>
              {answeredByName
                ? t(($) => $.telepathy.answered_by, { name: answeredByName })
                : t(($) => $.telepathy.answered)}
            </span>
            {delivered && (
              <>
                <span aria-hidden>·</span>
                <span>{delivered}</span>
              </>
            )}
          </>
        )}
        {(!answered || showBox) && (
          <>
            {answered && <span aria-hidden className="basis-full" />}
            {liveness.live ? (
              <>
                <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-success" />
                <span>{t(($) => $.telepathy.live)}</span>
                {liveness.waiting && (
                  <>
                    <span aria-hidden>·</span>
                    {waitingAsk ? (
                      <span data-testid="telepathy-waiting" className="inline-flex items-center gap-1 font-semibold text-foreground">
                        <Hourglass aria-hidden className="size-3.5 shrink-0 text-warning" />
                        {t(($) => $.telepathy.waiting)}
                      </span>
                    ) : (
                      <span data-testid="telepathy-waiting" className="font-medium text-foreground">
                        {t(($) => $.telepathy.waiting)}
                      </span>
                    )}
                  </>
                )}
              </>
            ) : (
              <span>{t(($) => $.telepathy.ended)}</span>
            )}
          </>
        )}
        {canReply && !openAsk && !expanded && (
          <Button
            size="xs"
            variant="ghost"
            className="ml-auto max-md:h-9"
            data-testid="telepathy-reply-open"
            onClick={() => {
              setExpanded(true);
              focusInput();
            }}
          >
            {t(($) => $.telepathy.reply)}
          </Button>
        )}
      </div>

      {showBox && (
        <div className="flex items-end gap-1.5 border-t border-border/60 px-3 py-2">
          {!share && (
            <button
              type="button"
              data-testid="telepathy-sensitive-toggle"
              aria-pressed={sensitive}
              title={t(($) => $.telepathy.sensitive_hint)}
              disabled={sending}
              onClick={() => {
                setSensitive(!sensitive);
                focusInput();
              }}
              className={cn(
                "inline-flex h-11 shrink-0 items-center gap-1 rounded-button-sm px-2 text-label font-medium outline-none transition-colors focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring disabled:opacity-50 md:h-8",
                sensitive
                  ? cn(telepathyTone.band, "text-foreground")
                  : "text-muted-foreground hover:bg-muted hover:text-foreground",
              )}
            >
              <Lock aria-hidden className="size-3.5" />
              <span className="max-sm:sr-only">{t(($) => $.telepathy.sensitive)}</span>
            </button>
          )}
          {sensitive ? (
            <input
              ref={secretRef}
              data-testid="telepathy-reply-input"
              type="password"
              value={value}
              disabled={sending}
              onChange={(e) => setValue(e.target.value)}
              onKeyDown={onKeyDown}
              placeholder={placeholder}
              aria-label={placeholder}
              autoComplete="off"
              autoCorrect="off"
              autoCapitalize="off"
              spellCheck={false}
              inputMode="text"
              enterKeyHint="send"
              className={cn(inputClassName, "h-11 md:h-8")}
            />
          ) : (
            <textarea
              ref={textareaRef}
              data-testid="telepathy-reply-input"
              rows={1}
              value={value}
              disabled={sending}
              onChange={(e) => setValue(e.target.value)}
              onKeyDown={onKeyDown}
              placeholder={placeholder}
              aria-label={placeholder}
              inputMode="text"
              enterKeyHint="send"
              className={cn(inputClassName, "field-sizing-content max-h-40 min-h-11 resize-none py-3 md:min-h-8 md:py-1.5")}
            />
          )}
          <Button
            size="icon"
            data-testid="telepathy-send"
            aria-label={t(($) => $.telepathy.send)}
            disabled={!canSend}
            onClick={send}
            className="size-11 md:size-8"
          >
            {sending ? <Loader2 className="animate-spin motion-reduce:animate-none" /> : <ArrowUp />}
          </Button>
        </div>
      )}
    </div>
  );
}

/** A person's sensitive reply: its stored text is a placeholder, so say what it was. */
export function TelepathySensitiveReply({ className }: { className?: string }) {
  const { t } = useT("issues");
  return (
    <span data-testid="telepathy-sensitive-reply" className={cn("inline-flex items-center gap-1.5 text-muted-foreground", className)}>
      <Lock aria-hidden className="size-3.5 shrink-0" />
      {t(($) => $.telepathy.sensitive_reply_sent)}
    </span>
  );
}
