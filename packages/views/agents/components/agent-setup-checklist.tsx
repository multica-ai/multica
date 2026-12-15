"use client";

import { motion } from "motion/react";
import { CheckCircle2, Circle } from "@multica/ui/icons";
import { useReducedMotion } from "@multica/core/appearance";
import { buttonVariants } from "@multica/ui/components/ui/button";
import { NumberFlow } from "@multica/ui/components/ui/number-flow";
import { ProgressRing } from "@multica/ui/components/ui/progress-ring";
import { UI_SPRING_SNAPPY } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { AppLink } from "../../navigation";

export type AgentSetupStepId = "runtime" | "agent" | "issue";

export interface AgentSetupStep {
  id: AgentSetupStepId;
  done: boolean;
  /** The first step not yet done; the one the user should do now. */
  current: boolean;
}

/** An agent needs a runtime to run on, then an issue to work on. */
export function agentSetupSteps({
  hasRuntime,
  hasAgent,
  hasAssignedIssue,
}: {
  hasRuntime: boolean;
  hasAgent: boolean;
  hasAssignedIssue: boolean;
}): AgentSetupStep[] {
  const done: Record<AgentSetupStepId, boolean> = {
    runtime: hasRuntime,
    agent: hasAgent,
    issue: hasAssignedIssue,
  };
  const order: AgentSetupStepId[] = ["runtime", "agent", "issue"];
  const current = order.find((id) => !done[id]);
  return order.map((id) => ({ id, done: done[id], current: id === current }));
}

export function AgentSetupChecklist({
  hasRuntime,
  runtimesHref,
}: {
  hasRuntime: boolean;
  runtimesHref: string;
}) {
  const { t } = useT("agents");
  const reduceMotion = useReducedMotion();
  const steps = agentSetupSteps({ hasRuntime, hasAgent: false, hasAssignedIssue: false });
  const doneCount = steps.filter((step) => step.done).length;
  const label: Record<AgentSetupStepId, string> = {
    runtime: t(($) => $.empty.setup.runtime),
    agent: t(($) => $.empty.setup.agent),
    issue: t(($) => $.empty.setup.issue),
  };

  return (
    <div
      data-slot="agent-setup-checklist"
      className="mt-2 w-full max-w-sm overflow-hidden rounded-lg border bg-card text-left"
    >
      <div className="flex items-center justify-between gap-2 border-b bg-muted/30 px-3 py-2 text-caption text-muted-foreground">
        <span className="inline-flex items-center gap-2 font-medium text-foreground">
          <ProgressRing
            done={doneCount}
            total={steps.length}
            size={14}
            strokeWidth={1.75}
            completeClassName="text-success"
            activeClassName="text-primary"
          />
          {t(($) => $.empty.setup.label)}
        </span>
        <NumberFlow
          value={doneCount}
          suffix={`/${steps.length}`}
          format={{ maximumFractionDigits: 0 }}
          aria-label={`${doneCount}/${steps.length}`}
          className="tabular-nums"
        />
      </div>
      <ol aria-label={t(($) => $.empty.setup.label)} className="divide-y">
        {steps.map((step) => (
          <li key={step.id} className="flex min-h-11 items-center gap-2.5 px-3 py-2 text-label">
            {step.done ? (
              <motion.span
                key="done"
                initial={reduceMotion ? false : { scale: 0.6, opacity: 0 }}
                animate={{ scale: 1, opacity: 1 }}
                transition={reduceMotion ? { duration: 0 } : UI_SPRING_SNAPPY}
                className="inline-flex shrink-0"
              >
                <CheckCircle2 aria-hidden="true" className="size-4 text-success" />
              </motion.span>
            ) : (
              <Circle aria-hidden="true" className="size-4 shrink-0 text-faint-foreground" />
            )}
            <span
              className={cn(
                "min-w-0 flex-1 transition-colors duration-150 ease-ui-out motion-reduce:transition-none",
                step.done ? "text-muted-foreground line-through" : "text-foreground",
                step.current && "font-medium",
              )}
            >
              {label[step.id]}
              {step.done ? <span className="sr-only">{t(($) => $.empty.setup.done)}</span> : null}
            </span>
            {step.id === "runtime" && !step.done ? (
              <AppLink
                href={runtimesHref}
                className={buttonVariants({ variant: "ghost", size: "xs" })}
              >
                {t(($) => $.empty.setup.connect_runtime)}
              </AppLink>
            ) : null}
          </li>
        ))}
      </ol>
    </div>
  );
}
