import type { IssueStatus } from "@multica/core/types";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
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
  variant = "default",
}: {
  status: IssueStatus;
  count: number;
  variant?: "default" | "list";
}) {
  const { t } = useT("issues");
  const wsId = useWorkspaceId();
  const labelOf = useStatusLabel(wsId);
  const { categoryOf, colorOf, iconOf, isParked } = useIssueStatuses(wsId);
  const label = labelOf(status);
  const parked = isParked(status);
  const isList = variant === "list";
  const text = <span className="truncate">{label}</span>;
  return (
    <div className={`flex min-w-0 items-center ${isList ? "gap-2" : "gap-1.5"}`}>
      <span
        className={
          isList
            ? "inline-flex min-w-0 items-center gap-2 text-label font-medium text-foreground"
            : "inline-flex min-w-0 items-center gap-1.5 text-caption font-semibold"
        }
      >
        <StatusIcon
          category={categoryOf(status)}
          color={colorOf(status)}
          icon={iconOf(status)}
          status={status}
          className={isList ? "size-3.5 shrink-0" : "h-3 w-3"}
        />
        {isList ? text : (
          <TruncatedTooltip content={label} focusable>{text}</TruncatedTooltip>
        )}
        {parked && (
          <Tooltip>
            <TooltipTrigger
              render={
                <span className="inline-flex shrink-0 items-center text-faint-foreground" aria-label={t(($) => $.parked_status.heading_tooltip)}>
                  <CirclePause className="size-3" aria-hidden="true" />
                </span>
              }
            />
            <TooltipContent className="max-w-64">{t(($) => $.parked_status.heading_tooltip)}</TooltipContent>
          </Tooltip>
        )}
      </span>
      <NumberFlow value={count} format={{ maximumFractionDigits: 0 }} className="shrink-0 text-caption tabular-nums text-muted-foreground" />
    </div>
  );
}
