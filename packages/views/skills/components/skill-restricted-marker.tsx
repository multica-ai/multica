"use client";

import { Users } from "@multica/ui/icons";
import type { SkillSummary } from "@multica/core/types";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip";
import { useT } from "../../i18n";

/**
 * Marks a skill only specific members can view. Uses the "Specific members"
 * icon from the access control, not a lock: rows already use a lock for
 * skills the viewer can't edit.
 */
export function SkillRestrictedMarker({
  skill,
}: {
  skill: Pick<SkillSummary, "visibility">;
}) {
  const { t } = useT("skills");
  if (skill.visibility !== "members") return null;
  const label = t(($) => $.table.restricted_tooltip);
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <span role="img" aria-label={label} className="inline-flex shrink-0">
            <Users className="size-3 text-faint-foreground" aria-hidden="true" />
          </span>
        }
      />
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  );
}
