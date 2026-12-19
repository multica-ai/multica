"use client";

import { toast } from "sonner";
import { ChevronRight } from "@multica/ui/icons";
import type { InboxItem } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@multica/ui/components/ui/collapsible";
import { useT } from "../../i18n";
import { resubmitQuickCreate } from "./quick-create-recovery";
import {
  getQuickCreateFailureReason,
  getQuickCreateFailureTechnicalDetail,
} from "./inbox-display";

function QuickCreateOutcomeNotice({
  item,
  bodyText,
  testIdPrefix,
}: {
  item: InboxItem;
  bodyText: string;
  testIdPrefix: string;
}) {
  const { t } = useT("inbox");
  // A one-line reason (e.g. a duplicate issue) is what the user needs to
  // decide whether to submit again, so it is shown as is. Only long or
  // multi-line runtime output goes under "Technical details".
  const reason = getQuickCreateFailureReason(item);
  const technical = reason ? "" : getQuickCreateFailureTechnicalDetail(item);

  return (
    <>
      <p className="mt-4 text-body leading-relaxed text-foreground">
        {bodyText}
      </p>
      {reason ? (
        <p
          className="mt-2 break-words text-body text-muted-foreground"
          data-testid={`${testIdPrefix}-reason`}
        >
          {reason}
        </p>
      ) : null}
      {technical ? (
        <Collapsible className="mt-3" data-testid={`${testIdPrefix}-technical`}>
          <CollapsibleTrigger className="group inline-flex cursor-pointer items-center gap-1 rounded-sm text-caption text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring">
            <ChevronRight
              aria-hidden
              className="size-3.5 shrink-0 transition-transform duration-[180ms] ease-ui-out group-aria-expanded:rotate-90 motion-reduce:transition-none"
            />
            {t(($) => $.detail.technical_details)}
          </CollapsibleTrigger>
          <CollapsibleContent>
            <pre className="mt-2 max-h-64 overflow-auto whitespace-pre-wrap break-words rounded-md border bg-muted/40 p-3 font-mono text-caption text-muted-foreground">
              {technical}
            </pre>
          </CollapsibleContent>
        </Collapsible>
      ) : null}
    </>
  );
}

/**
 * The body of a failed quick-create. Users read the raw
 * runtime error as "the page is broken"; what they need to know is that no
 * issue was created, their text is kept, and they can submit it again. The raw
 * error stays one click away for whoever has to debug it.
 */
export function QuickCreateFailedNotice({ item }: { item: InboxItem }) {
  const { t } = useT("inbox");
  return (
    <QuickCreateOutcomeNotice
      item={item}
      bodyText={t(($) => $.detail.quick_create_failed_body)}
      testIdPrefix="quick-create-failed"
    />
  );
}

/**
 * The body of a cancelled quick-create. Reassures the user that no issue was
 * created, their text is preserved below, and optional server cancellation
 * errors stay inspectable without pretending a user cancel failed.
 */
export function QuickCreateCancelledNotice({ item }: { item: InboxItem }) {
  const { t } = useT("inbox");
  return (
    <QuickCreateOutcomeNotice
      item={item}
      bodyText={t(($) => $.detail.quick_create_cancelled_body)}
      testIdPrefix="quick-create-cancelled"
    />
  );
}

type InboxDetails = Record<string, unknown>;

function detailString(details: InboxDetails, key: string): string | undefined {
  const value = details[key];
  return typeof value === "string" && value !== "" ? value : undefined;
}

function detailStringArray(details: InboxDetails, key: string): string[] {
  const value = details[key];
  return Array.isArray(value)
    ? value.filter((v): v is string => typeof v === "string" && v !== "")
    : [];
}

/**
 * The fields of the original Quick Create request that the failure notice
 * carries besides the prompt and agent (#12639). Notices written before the
 * server stored them simply have none, and recover as before.
 */
export function quickCreateRecoveryFields(details: InboxDetails): Record<string, unknown> {
  const fields: Record<string, unknown> = {};
  for (const key of ["project_id", "parent_issue_id", "priority", "due_date"]) {
    const value = detailString(details, key);
    if (value !== undefined) fields[key] = value;
  }
  return fields;
}

/** The attachment ids of the original request, if the notice carries them. */
export function quickCreateRecoveryAttachmentIds(details: InboxDetails): string[] {
  return detailStringArray(details, "attachment_ids");
}

/**
 * The actor the original request was handed to. A squad request is enqueued
 * against the squad's leader agent, so `agent_id` is that leader; restoring
 * the squad keeps the request a squad request.
 */
export function quickCreateRecoveryActor(details: InboxDetails):
  | { kind: "squad"; id: string }
  | { kind: "agent"; id: string }
  | null {
  const squad = detailString(details, "squad_id");
  if (squad) return { kind: "squad", id: squad };
  const agent = detailString(details, "agent_id");
  return agent ? { kind: "agent", id: agent } : null;
}

/**
 * Opens the agent create dialog with the failed prompt (and the agent it was
 * handed to) filled back in. Nothing is sent until the user submits the
 * dialog themselves. The draft is isolated so the resubmit neither overwrites
 * an unsent draft nor inherits its project, priority or due date.
 *
 * The original project, parent issue, squad, priority and due date are filled
 * back in too when the notice carries them (#12639).
 */
export function QuickCreateResubmitButton({ item }: { item: InboxItem }) {
  const { t } = useT("inbox");
  return (
    <Button
      size="sm"
      data-testid="quick-create-resubmit"
      onClick={() => {
        resubmitQuickCreate(item, () => toast.error(t(($) => $.errors.quick_create_recovery_failed)));
      }}
    >
      {t(($) => $.detail.resubmit)}
    </Button>
  );
}
