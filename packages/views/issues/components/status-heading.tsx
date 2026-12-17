import type { IssueStatus } from "@multica/core/types";
import { CirclePause } from "@multica/ui/icons";
import { StatusIcon } from "./status-icon";
import { useWorkspaceId } from "@multica/core/hooks";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { NumberFlow } from "@multica/ui/components/ui/number-flow";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip";
import { useT } from "../../i18n";
import { useStatusLabel } from "../utils/status-label";

export function StatusHeading({
  status,
  count,
}: {
  status: IssueStatus;
  count: number;
}) {
  const { t } = useT("issues");
  const wsId = useWorkspaceId();
  const labelOf = useStatusLabel(wsId);
  const { categoryOf, colorOf, iconOf, isParked } = useIssueStatuses(wsId);
  const parked = isParked(status);
  return (
    <div className="flex items-center gap-2">
      <span className="inline-flex items-center gap-1.5 text-caption font-semibold">
        <StatusIcon category={categoryOf(status)} color={colorOf(status)} icon={iconOf(status)} status={status} className="h-3 w-3" />
        {labelOf(status)}
        {parked && (
          <Tooltip>
            <TooltipTrigger
              render={
                <span className="inline-flex items-center text-muted-foreground/75" aria-label={t(($) => $.parked_status.heading_tooltip)}>
                  <CirclePause className="size-3" aria-hidden="true" />
                </span>
              }
            />
            <TooltipContent className="max-w-64">{t(($) => $.parked_status.heading_tooltip)}</TooltipContent>
          </Tooltip>
        )}
      </span>
      <NumberFlow value={count} format={{ maximumFractionDigits: 0 }} className="text-caption text-muted-foreground" />
    </div>
  );
}
