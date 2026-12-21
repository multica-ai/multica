"use client";

import { useId, useState, type RefObject } from "react";
import { useSetChatSessionTopicContextBudget } from "@multica/core/chat/mutations";
import type { ChatSession } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import {
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
} from "@multica/ui/components/ui/field";
import { Input } from "@multica/ui/components/ui/input";
import { Switch } from "@multica/ui/components/ui/switch";
import { useLocale, useT } from "../../i18n";

/** The server's budget when a chat has none of its own. */
export const DEFAULT_TOPIC_CONTEXT_BUDGET = 100_000;
const MAX_TOPIC_CONTEXT_BUDGET = 2_147_483_647;

/** The locale's digit-grouping separator, as in the formatted default. */
function groupSeparator(locale: string): string {
  return (
    new Intl.NumberFormat(locale).formatToParts(10_000).find((part) => part.type === "group")
      ?.value ?? ","
  );
}

/**
 * The typed budget as a whole number in range, or null when it is not one.
 * Spaces and the locale's own digit grouping are ignored, so the formatted
 * default reads back as it shows; a decimal separator is not.
 */
export function parseTopicContextBudget(text: string, locale = "en"): number | null {
  const separator = groupSeparator(locale);
  const digits = text.replace(/\s/g, "").split(separator).join("");
  if (!/^\d+$/.test(digits)) return null;
  const value = Number(digits);
  return value >= 1 && value <= MAX_TOPIC_CONTEXT_BUDGET ? value : null;
}

/**
 * Per-chat setting for how much history a topic's agent session may carry
 * before its next turn starts fresh from the topic's note. Mounted per open,
 * so the form starts from the chat's value as it stands now.
 */
export function ChatTopicContextDialog({
  open,
  onOpenChange,
  session,
  finalFocus,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  session: ChatSession;
  /** Where focus goes when the dialog closes: the menu trigger. */
  finalFocus?: RefObject<HTMLElement | null>;
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent finalFocus={finalFocus}>
        {open && <ChatTopicContextForm session={session} onDone={() => onOpenChange(false)} />}
      </DialogContent>
    </Dialog>
  );
}

function ChatTopicContextForm({
  session,
  onDone,
}: {
  session: ChatSession;
  onDone: () => void;
}) {
  const { t } = useT("chat");
  const locale = useLocale();
  const setBudget = useSetChatSessionTopicContextBudget();
  const switchId = useId();
  const inputId = useId();
  const helpId = useId();
  const errorId = useId();

  const current = session.topic_context_budget ?? null;
  const hasOwnValue = current !== null;
  const [restarts, setRestarts] = useState(current !== 0);
  const [text, setText] = useState(() =>
    new Intl.NumberFormat(locale).format(
      current && current > 0 ? current : DEFAULT_TOPIC_CONTEXT_BUDGET,
    ),
  );
  const [error, setError] = useState<string | null>(null);

  const parsed = parseTopicContextBudget(text, locale);
  const invalid = restarts && parsed === null;
  const saving = setBudget.isPending;

  const save = async (budget: number | null) => {
    setError(null);
    try {
      await setBudget.mutateAsync({ sessionId: session.id, budget });
      onDone();
    } catch (err) {
      setError(
        err instanceof Error && err.message
          ? err.message
          : t(($) => $.topics.context.save_failed),
      );
    }
  };

  const describedBy = [invalid ? `${inputId}-invalid` : helpId, error ? errorId : null]
    .filter(Boolean)
    .join(" ");

  return (
    <form
      noValidate
      className="contents"
      onSubmit={(event) => {
        event.preventDefault();
        if (saving || invalid) return;
        void save(restarts ? parsed : 0);
      }}
    >
      <DialogHeader>
        <DialogTitle>{t(($) => $.topics.context.title)}</DialogTitle>
      </DialogHeader>

      <FieldGroup className="gap-4">
        <Field orientation="horizontal">
          <FieldLabel htmlFor={switchId} className="flex-1 font-normal">
            {t(($) => $.topics.context.restart_label)}
          </FieldLabel>
          <Switch
            id={switchId}
            checked={restarts}
            onCheckedChange={(checked) => setRestarts(checked)}
            disabled={saving}
          />
        </Field>

        <Field data-disabled={!restarts || undefined}>
          <FieldLabel htmlFor={inputId}>{t(($) => $.topics.context.budget_label)}</FieldLabel>
          <Input
            id={inputId}
            inputMode="numeric"
            autoComplete="off"
            spellCheck={false}
            value={text}
            onChange={(event) => setText(event.target.value)}
            disabled={!restarts || saving}
            aria-invalid={invalid || undefined}
            aria-describedby={describedBy || undefined}
            className="tabular-nums"
          />
          {invalid ? (
            <FieldError id={`${inputId}-invalid`} className="text-caption">
              {t(($) => $.topics.context.invalid, {
                max: new Intl.NumberFormat(locale).format(MAX_TOPIC_CONTEXT_BUDGET),
              })}
            </FieldError>
          ) : (
            <FieldDescription id={helpId} className="text-caption">
              {t(($) => $.topics.context.help)}
            </FieldDescription>
          )}
        </Field>

        {error && (
          <FieldError id={errorId} className="text-caption">
            {error}
          </FieldError>
        )}
      </FieldGroup>

      <DialogFooter>
        {hasOwnValue && (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="sm:mr-auto"
            disabled={saving}
            onClick={() => void save(null)}
          >
            {t(($) => $.topics.context.use_default)}
          </Button>
        )}
        <Button type="button" variant="outline" size="sm" disabled={saving} onClick={onDone}>
          {t(($) => $.topics.context.cancel)}
        </Button>
        <Button type="submit" size="sm" disabled={saving || invalid}>
          {saving ? t(($) => $.topics.context.saving) : t(($) => $.topics.context.save)}
        </Button>
      </DialogFooter>
    </form>
  );
}
