"use client";

import { Badge } from "@multica/ui/components/ui/badge";
import { cn } from "@multica/ui/lib/utils";
import type { TelepathyToolStep } from "@multica/core/telepathy";
import type { TelepathyKind } from "@multica/core/types";
import { useT } from "../i18n";
import { TelepathyIcon, telepathyTone } from "./telepathy-tone";

// Telepathy inside a run's step stream: a send or a wait the agent made with
// the daemon's tool or the CLI, or a marker line in its written text. They
// share the timeline card's accent and icon, so a message to the person never
// reads as one more tool call or as the agent's ordinary reply.

/** The kind badge: Question for an ask, FYI for a share. */
export function TelepathyKindBadge({ kind, className }: { kind: TelepathyKind; className?: string }) {
  const { t } = useT("issues");
  return (
    <Badge variant="secondary" className={cn("h-4 px-1.5 text-micro", telepathyTone.badge, className)}>
      {kind === "share" ? t(($) => $.telepathy.kind_share) : t(($) => $.telepathy.kind_ask)}
    </Badge>
  );
}

/**
 * The step's content: icon, "Telepathy · live run" (or "run ended"), the kind
 * and the message; a wait reads "Waiting for the reply". Layout is the
 * caller's: a chat row wraps it in a line, the transcript in its own row.
 */
export function TelepathyStepContent({
  step,
  live,
  waiting = false,
  className,
}: {
  step: TelepathyToolStep;
  /** The run is still going. */
  live: boolean;
  /** The agent is holding for the reply right now. */
  waiting?: boolean;
  className?: string;
}) {
  const { t } = useT("issues");
  const isWait = step.action === "wait";
  const showWaiting = isWait || (step.waits && waiting);
  return (
    <span
      data-testid="telepathy-step"
      data-telepathy-action={step.action}
      data-telepathy-kind={step.kind}
      className={cn("flex min-w-0 flex-1 items-center gap-1.5", className)}
    >
      <TelepathyIcon aria-hidden className={cn("size-3.5 shrink-0", telepathyTone.icon)} />
      <span className={cn("shrink-0 text-caption font-semibold", telepathyTone.text)}>
        {live ? t(($) => $.telepathy.header_live) : t(($) => $.telepathy.header_ended)}
      </span>
      {!isWait && <TelepathyKindBadge kind={step.kind} />}
      {step.message && (
        <span className="min-w-0 truncate text-caption text-foreground">{step.message}</span>
      )}
      {showWaiting && (
        <span className="shrink-0 text-caption text-muted-foreground">
          {step.message && <span aria-hidden>· </span>}
          {t(($) => $.telepathy.step_waiting)}
        </span>
      )}
    </span>
  );
}

/**
 * A marker line from the agent's written text, drawn as a compact chip in
 * place of the raw `⟪telepathy⟫` line.
 */
export function TelepathyMarkerChip({
  kind,
  message,
  className,
}: {
  kind: TelepathyKind;
  message: string;
  className?: string;
}) {
  const { t } = useT("issues");
  const label = kind === "share" ? t(($) => $.telepathy.marker_share) : t(($) => $.telepathy.marker_ask);
  return (
    <div
      role="note"
      aria-label={label}
      data-testid="telepathy-marker-chip"
      data-telepathy-kind={kind}
      className={cn(
        "my-1.5 flex w-fit max-w-full items-start gap-1.5 rounded-md border px-2 py-1",
        telepathyTone.border,
        telepathyTone.surface,
        className,
      )}
    >
      <TelepathyIcon aria-hidden className={cn("mt-0.5 size-3.5 shrink-0", telepathyTone.icon)} />
      <span className={cn("shrink-0 text-caption font-semibold", telepathyTone.text)}>
        {t(($) => $.telepathy.label)}
      </span>
      <TelepathyKindBadge kind={kind} className="mt-px" />
      <span className="min-w-0 text-caption whitespace-pre-wrap text-foreground wrap-anywhere">{message}</span>
    </div>
  );
}
