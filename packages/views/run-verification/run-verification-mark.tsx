"use client";

import { useQuery } from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import { useCurrentMember } from "@multica/core/permissions";
import { runVerificationOptions } from "@multica/core/run-verification";
import { Tooltip, TooltipContent, TooltipTrigger } from "@multica/ui/components/ui/tooltip";
import { ShieldCheck } from "@multica/ui/icons";
import { useT } from "../i18n";

/** Marks a runtime whose machine asks for two-step verification before runs start. */
export function RunVerificationMark({ runtimeId }: { runtimeId: string }) {
  const { t } = useT("runtimes");
  const wsId = useWorkspaceId();
  const { role } = useCurrentMember(wsId);
  const { data } = useQuery(runVerificationOptions(wsId, role !== null && role !== "guest"));
  if (!data?.machines.some((machine) => machine.runtime_id === runtimeId)) return null;
  const note = t(($) => $.run_verification.agent_note);
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <span role="img" aria-label={note} tabIndex={0} className="shrink-0 rounded-xs text-muted-foreground focus-visible:outline-2 focus-visible:outline-ring" />
        }
      >
        <ShieldCheck className="size-3.5" />
      </TooltipTrigger>
      <TooltipContent>{note}</TooltipContent>
    </Tooltip>
  );
}
