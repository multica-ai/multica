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
import { getQuickCreateFailureTechnicalDetail } from "./inbox-display";

/**
 * The body of a failed quick-create. Users read the raw
 * runtime error as "the page is broken"; what they need to know is that no
 * issue was created, their text is kept, and they can submit it again. The raw
 * error stays one click away for whoever has to debug it.
 */
export function QuickCreateFailedNotice({ item }: { item: InboxItem }) {
  const { t } = useT("inbox");
  const technical = getQuickCreateFailureTechnicalDetail(item);

  return (
    <>
      <p className="mt-4 text-body leading-relaxed text-foreground">
        {t(($) => $.detail.quick_create_failed_body)}
      </p>
      {technical ? (
        <Collapsible className="mt-3" data-testid="quick-create-failed-technical">
          <CollapsibleTrigger className="group flex items-center gap-1 text-caption text-muted-foreground hover:text-foreground">
            <ChevronRight
              aria-hidden
              className="size-3.5 transition-transform group-aria-expanded:rotate-90"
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
 * dialog themselves.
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
          prompt: details.original_prompt ?? "",
          ...(details.agent_id ? { agent_id: details.agent_id } : {}),
        });
      }}
    >
      {t(($) => $.detail.resubmit)}
    </Button>
  );
}
