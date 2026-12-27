"use client";

import { Check, Workflow } from "@multica/ui/icons";
import { useWorkspaceId } from "@multica/core/hooks";
import { useIssueWorkflows } from "@multica/core/issue-workflows";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { PillButton } from "../common/pill-button";
import { useT } from "../i18n";

/**
 * The workflow a new project starts on (MUL-7420); null is Default. The choice
 * stays visible even before the workspace has more than Default.
 */
export function WorkflowPill({
  value,
  onChange,
  open,
  onOpenChange,
}: {
  value: string | null;
  onChange: (workflowId: string | null) => void;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
}) {
  const { t } = useT("issues");
  const wsId = useWorkspaceId();
  const { workflows } = useIssueWorkflows(wsId);
  const named = workflows.filter((w) => !w.is_default);
  const defaultName = workflows.find((w) => w.is_default)?.name ?? t(($) => $.workflows.default_name);
  const current = named.find((w) => w.id === value);
  const options = [{ id: null as string | null, name: defaultName, columns: workflows.find((w) => w.is_default)?.steps.length }, ...named.map((w) => ({ id: w.id as string | null, name: w.name, columns: w.steps.length }))];

  return (
    <DropdownMenu open={open} onOpenChange={onOpenChange}>
      <DropdownMenuTrigger
        render={
          <PillButton>
            <Workflow className="size-3" />
            <span className="max-w-[10rem] truncate">{current?.name ?? defaultName}</span>
          </PillButton>
        }
      />
      <DropdownMenuContent align="start" className="w-60">
        <DropdownMenuGroup>
          <DropdownMenuLabel>{t(($) => $.workflows.project.picker_title)}</DropdownMenuLabel>
          {options.map((option) => (
            <DropdownMenuItem key={option.id ?? "default"} onClick={() => onChange(option.id)}>
              <span className="min-w-0 flex-1">
                <span className="block truncate">{option.name}</span>
                {option.columns !== undefined && (
                  <span className="block text-caption text-muted-foreground">
                    {t(($) => $.workflows.settings.statuses, { count: option.columns })}
                  </span>
                )}
              </span>
              {option.id === (current?.id ?? null) && <Check className="size-3.5 shrink-0" />}
            </DropdownMenuItem>
          ))}
        </DropdownMenuGroup>
        <p className="border-t border-surface-border px-2 pb-1 pt-2 text-caption leading-5 text-muted-foreground">
          {t(($) => $.workflows.project.picker_more)}
        </p>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
