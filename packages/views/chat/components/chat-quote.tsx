"use client";

import {
  createContext,
  use,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
  type RefObject,
} from "react";
import { toast } from "sonner";
import type { ChatMessage, ChatQuotedMessage } from "@multica/core/types";
import { CornerUpLeft, X } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@multica/ui/components/ui/tooltip";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { COMMENT_HIGHLIGHT_DURATION_MS } from "../../issues/components/comment-highlight";
import { descriptionPreview } from "../../issues/components/description-preview";
import { loadOlderUntil, type ChatAnnotations, type ChatAnnotationPagesSource } from "./use-chat-annotations";
import type { ChatInputHandle } from "./chat-input";

interface ChatQuoteValue {
  agentName: string | undefined;
  /** Quote a message in the composer. Absent while the chat cannot take a message. */
  onQuote?: (message: ChatMessage) => void;
  onJump: (messageId: string) => void;
  /** The message a quote line just jumped to, while its row is outlined. */
  highlightedId: string | null;
}

/** Null where quoting does not exist: the flag is off, or an embedded chat. */
export const ChatQuoteContext = createContext<ChatQuoteValue | null>(null);

const REVEAL_RETRY_FRAMES = 30;

/** Quoting for one conversation: fill the composer, and jump back to an original. */
export function useChatQuote({
  enabled,
  canQuote,
  sessionId,
  agentName,
  messagePages,
  revealRef,
  inputRef,
}: {
  enabled: boolean;
  canQuote: boolean;
  sessionId: string | null;
  agentName: string | undefined;
  messagePages: ChatAnnotationPagesSource | null | undefined;
  revealRef: ChatAnnotations["revealSourceRef"];
  inputRef: RefObject<ChatInputHandle | null>;
}): ChatQuoteValue | null {
  const { t } = useT("chat");
  const [highlightedId, setHighlightedId] = useState<string | null>(null);
  const sourceRef = useRef(messagePages);
  sourceRef.current = messagePages;
  // Bumped by every jump and chat switch, so a slow page load cannot move
  // the reader after they went somewhere else.
  const attemptRef = useRef(0);
  useEffect(
    () => () => {
      attemptRef.current += 1;
    },
    [sessionId],
  );
  useEffect(() => {
    if (!highlightedId) return;
    const timer = setTimeout(() => setHighlightedId(null), COMMENT_HIGHLIGHT_DURATION_MS);
    return () => clearTimeout(timer);
  }, [highlightedId]);

  const onQuote = useCallback(
    (message: ChatMessage) =>
      inputRef.current?.quote({
        id: message.id,
        role: message.role,
        content: message.content,
        attachment_name: message.attachments?.[0]?.filename,
      }),
    [inputRef],
  );
  const onJump = useCallback(
    async (messageId: string) => {
      const attempt = ++attemptRef.current;
      if (revealRef.current?.(messageId)) {
        setHighlightedId(messageId);
        return;
      }
      const source = sourceRef.current;
      const found = source ? await loadOlderUntil(source, messageId) : false;
      // The row can mount a few frames after its page arrives.
      for (let frame = 0; found && frame < REVEAL_RETRY_FRAMES; frame += 1) {
        if (attempt !== attemptRef.current) return;
        if (revealRef.current?.(messageId)) {
          setHighlightedId(messageId);
          return;
        }
        await new Promise(requestAnimationFrame);
      }
      if (attempt === attemptRef.current) toast.error(t(($) => $.quote.unavailable));
    },
    [revealRef, t],
  );

  return useMemo(
    () =>
      enabled
        ? {
            agentName,
            onQuote: canQuote && sessionId ? onQuote : undefined,
            onJump: (messageId) => void onJump(messageId),
            highlightedId,
          }
        : null,
    [agentName, canQuote, enabled, highlightedId, onJump, onQuote, sessionId],
  );
}

/** A delivered message with something in it. Failures and notices are not replies. */
function isQuotable(message: ChatMessage): boolean {
  return (
    !message.id.startsWith("optimistic:") &&
    !message.failure_reason &&
    message.message_kind !== "project_notice" &&
    Boolean(message.content.trim() || message.attachments?.length)
  );
}

export function QuoteReplyButton({ message, className }: { message: ChatMessage; className?: string }) {
  const { t } = useT("chat");
  const onQuote = use(ChatQuoteContext)?.onQuote;
  if (!onQuote || !isQuotable(message)) return null;
  const label = t(($) => $.quote.reply);
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            className={cn("text-faint-foreground hover:text-foreground", className)}
            aria-label={label}
            onClick={() => onQuote(message)}
          />
        }
      >
        <CornerUpLeft className="size-3" />
      </TooltipTrigger>
      <TooltipContent side="top">{label}</TooltipContent>
    </Tooltip>
  );
}

function useQuoteLabel(quoted: ChatQuotedMessage): ReactNode {
  const { t } = useT("chat");
  const agentName = use(ChatQuoteContext)?.agentName;
  if (quoted.unavailable) return t(($) => $.quote.unavailable);
  const name = quoted.role === "user" ? t(($) => $.quote.you) : agentName;
  const excerpt = descriptionPreview(quoted.content ?? "") || quoted.attachment_name;
  return (
    <>
      {name && <span className="font-medium">{name}</span>}
      {name && excerpt && " · "}
      {excerpt}
    </>
  );
}

/** The one line above a sent message naming the message it replies to. */
export function QuotedMessageLine({ quoted }: { quoted: ChatQuotedMessage | undefined }) {
  const onJump = use(ChatQuoteContext)?.onJump;
  return onJump && quoted ? <QuotedLine quoted={quoted} onJump={onJump} /> : null;
}

function QuotedLine({ quoted, onJump }: { quoted: ChatQuotedMessage; onJump: (id: string) => void }) {
  const label = useQuoteLabel(quoted);
  const className = "block max-w-full truncate border-l-2 pl-2 text-left text-caption text-muted-foreground";
  if (quoted.unavailable) {
    return <span data-slot="quoted-message" className={className}>{label}</span>;
  }
  return (
    <button
      type="button"
      data-slot="quoted-message"
      className={cn(className, "transition-colors duration-150 hover:text-foreground motion-reduce:transition-none")}
      onClick={() => onJump(quoted.id)}
    >
      {label}
    </button>
  );
}

/** The bar above the composer naming the message the draft replies to. */
export function QuoteBar({ quoted, onClear }: { quoted: ChatQuotedMessage; onClear: () => void }) {
  const { t } = useT("chat");
  const label = useQuoteLabel(quoted);
  return (
    <div className="px-3 pt-3">
      <div
        data-slot="chat-quote-bar"
        className="flex min-w-0 items-center gap-1 border-l-2 border-brand pl-2 text-caption text-muted-foreground"
      >
        <span className="min-w-0 flex-1 truncate">{label}</span>
        <Button
          type="button"
          variant="ghost"
          size="icon-xs"
          aria-label={t(($) => $.quote.clear)}
          onClick={onClear}
        >
          <X />
        </Button>
      </div>
    </div>
  );
}
