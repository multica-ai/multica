"use client";

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { SecondFactorCancelledError } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import { instructionChangeOptions, useDecideInstructionChange } from "@multica/core/run-verification";
import type { InboxItem, InstructionChange } from "@multica/core/types";
import { useActorName } from "@multica/core/workspace/hooks";
import { Button } from "@multica/ui/components/ui/button";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { cn } from "@multica/ui/lib/utils";
import { collapseDiffContext, diffTraceLines } from "../../common/task-transcript/trace-event-presenter";
import { useT } from "../../i18n";

/**
 * New instructions an agent run submitted for an agent on a machine that asks
 * for two-step verification (MUL-12583). They take effect once the viewer
 * confirms them here.
 */
export function InstructionChangeNotice({ item }: { item: InboxItem }) {
  const { t } = useT("inbox");
  const wsId = useWorkspaceId();
  const { getActorName } = useActorName();
  const id = item.details?.change_id ?? "";
  const { data: change, isError, isFetching, refetch } = useQuery(instructionChangeOptions(wsId, id));
  const decide = useDecideInstructionChange(wsId, id);

  if (decide.isSuccess) {
    const agent = getActorName("agent", item.details?.agent_id ?? "");
    return (
      <p role="status" className="mt-4 text-body text-foreground">
        {decide.variables === "confirm"
          ? t(($) => $.instruction_change.confirmed, { agent })
          : t(($) => $.instruction_change.rejected, { agent })}
      </p>
    );
  }
  if (change === null || !id) {
    return <p className="mt-4 text-pretty text-body text-foreground">{t(($) => $.instruction_change.gone)}</p>;
  }
  if (!change) {
    return isError ? (
      <div className="mt-4 flex items-center gap-3 text-body">
        <p role="alert">{t(($) => $.instruction_change.load_failed)}</p>
        <Button size="sm" variant="outline" disabled={isFetching} onClick={() => void refetch()}>
          {t(($) => $.list.retry)}
        </Button>
      </div>
    ) : (
      <div className="mt-4" aria-busy="true">
        <Skeleton className="h-5 w-80 max-w-full" />
        <Skeleton className="mt-4 h-32 w-full" />
      </div>
    );
  }

  const submitter = getActorName("agent", change.submitted_by_agent_id);
  const agent = change.agent_name;
  const failed = decide.isError && !(decide.error instanceof SecondFactorCancelledError);
  const answer = (decision: "confirm" | "reject") => {
    const busy = decide.isPending && decide.variables === decision;
    return (
      <Button
        size="sm"
        className="relative"
        variant={decision === "confirm" ? "default" : "outline"}
        disabled={decide.isPending}
        aria-busy={busy || undefined}
        onClick={() => decide.mutate(decision)}
      >
        {/* Over the label, so the button keeps its width. */}
        {busy && <Spinner className="absolute" />}
        <span className={cn(busy && "opacity-0")}>{t(($) => $.instruction_change[decision])}</span>
      </Button>
    );
  };
  return (
    <>
      <p className="mt-4 text-pretty text-body text-foreground">
        {change.submitted_by_agent_id === change.agent_id
          ? t(($) => $.instruction_change.asks_self, { agent })
          : t(($) => $.instruction_change.asks, { submitter, agent })}
      </p>
      {!change.outdated && (
        <p className="mt-1 text-pretty text-body text-muted-foreground">{t(($) => $.instruction_change.until)}</p>
      )}
      <InstructionDiff change={change} />
      {change.outdated ? (
        <p className="mt-4 text-pretty text-body text-foreground">
          {t(($) => $.instruction_change.outdated, { submitter })}
        </p>
      ) : failed ? (
        <p role="alert" className="mt-4 text-body text-destructive">
          {t(($) => $.instruction_change.failed)}
        </p>
      ) : null}
      <div className="mt-4 flex gap-2">
        {!change.outdated && answer("confirm")}
        {answer("reject")}
      </div>
    </>
  );
}

const toLines = (text: string) => (text === "" ? [] : text.split("\n"));

/** Characters that draw nothing or reorder text, except what whitespace and emoji use. */
const INVISIBLE = /(?![\t\r\u200c\u200d])[\p{Cc}\p{Cf}\u{e0100}-\u{e01ef}]/gu;

/**
 * An instruction line exactly as it would take effect: the viewer approves what
 * they read, so nothing is redacted or left out, and a character that would not
 * show is written as its code.
 */
export function visibleLine(text: string): string {
  return text.replace(INVISIBLE, (char) => `[U+${char.codePointAt(0)!.toString(16).toUpperCase().padStart(4, "0")}]`);
}

function InstructionDiff({ change }: { change: InstructionChange }) {
  const lines = useMemo(
    () => collapseDiffContext(diffTraceLines(toLines(change.before), toLines(change.after))),
    [change.before, change.after],
  );
  return (
    <div className="mt-4 overflow-hidden rounded-md border py-2 text-body leading-relaxed">
      {lines.map((line, index) => {
        const Line = line.kind === "add" ? "ins" : line.kind === "remove" ? "del" : "div";
        return (
          <div
            key={index}
            className={cn(
              "flex gap-2 px-3",
              line.kind === "add" && "bg-success/10",
              line.kind === "remove" && "bg-destructive/10",
              line.kind === "gap" && "select-none text-faint-foreground",
              line.kind === "context" && "text-muted-foreground",
            )}
          >
            <span
              aria-hidden
              className={cn(
                "w-3 shrink-0 select-none text-center",
                line.kind === "add" && "text-success",
                line.kind === "remove" && "text-destructive",
              )}
            >
              {line.kind === "add" ? "+" : line.kind === "remove" ? "−" : line.kind === "gap" ? "⋯" : ""}
            </span>
            <Line className="min-h-[1lh] min-w-0 flex-1 whitespace-pre-wrap break-words no-underline">
              {line.kind === "gap" ? null : visibleLine(line.text)}
            </Line>
          </div>
        );
      })}
    </div>
  );
}
