"use client";

import { ChevronRight } from "@multica/ui/icons";
import { useModalStore } from "@multica/core/modals";
import type { InboxItem } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@multica/ui/components/ui/collapsible";
import { useT } from "../../i18n";
import {
  getQuickCreateFailureReason,
  getQuickCreateFailureTechnicalDetail,
} from "./inbox-display";

/**
 * The body of a failed quick-create. Users read the raw
 * runtime error as "the page is broken"; what they need to know is that no
 * issue was created, their text is kept, and they can submit it again. The raw
 * error stays one click away for whoever has to debug it.
 */
export function QuickCreateFailedNotice({ item }: { item: InboxItem }) {
  const { t } = useT("inbox");
  // A one-line reason (e.g. a duplicate issue) is what the user needs to
  // decide whether to submit again, so it is shown as is. Only long or
  // multi-line runtime output goes under "Technical details".
  const reason = getQuickCreateFailureReason(item);
  const technical = reason ? "" : getQuickCreateFailureTechnicalDetail(item);

  return (
    <>
      <p className="mt-4 text-body leading-relaxed text-foreground">
        {t(($) => $.detail.quick_create_failed_body)}
      </p>
      {reason ? (
        <p
          className="mt-2 break-words text-body text-muted-foreground"
          data-testid="quick-create-failed-reason"
        >
          {reason}
        </p>
      ) : null}
      {technical ? (
        <Collapsible className="mt-3" data-testid="quick-create-failed-technical">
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
 * Opens the agent create dialog with the failed prompt (and the agent it was
 * handed to) filled back in. Nothing is sent until the user submits the
 * dialog themselves. The draft is isolated so the resubmit neither overwrites
 * an unsent draft nor inherits its project, priority or due date.
 */
export function QuickCreateResubmitButton({ item }: { item: InboxItem }) {
  const { t } = useT("inbox");
  return (
    <Button
      size="sm"
      data-testid="quick-create-resubmit"
      onClick={() => {
        const details = item.details ?? {};
        useModalStore.getState().open("quick-create-issue", {
          isolated_draft: true,
          prompt: details.original_prompt ?? "",
          ...(details.agent_id ? { agent_id: details.agent_id } : {}),
        });
      }}
    >
      {t(($) => $.detail.resubmit)}
    </Button>
  );
}
