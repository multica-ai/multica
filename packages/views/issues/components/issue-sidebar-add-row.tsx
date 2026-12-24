"use client";

import { Fragment, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { Bell, GitPullRequest, Network, Plus, Server, type IconComponent } from "@multica/ui/icons";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { issuePullRequestsOptions } from "@multica/core/github";
import { issueDetailOptions, issueDuplicatesOptions, issueEnvironmentsOptions } from "@multica/core/issues/queries";
import { issueWakeupsOptions } from "@multica/core/issues";
import { useCurrentWorkspace } from "@multica/core/paths";
import { useIssueSidebarSectionsStore } from "@multica/core/issues/stores";
import type { Issue } from "@multica/core/types";
import { useT } from "../../i18n";
import { issueRelations } from "../utils/relations";
import { IssueRelationTypeItems } from "./issue-blockers";

/** Sections that hide while empty and are offered from the add menu instead. */
export type IssueSidebarAddable = "wakeups" | "relations" | "pull_requests" | "environments";

const ADDABLE_ORDER: readonly IssueSidebarAddable[] = ["wakeups", "relations", "pull_requests", "environments"];

const ADDABLE_ICON: Record<IssueSidebarAddable, IconComponent> = {
  wakeups: Bell,
  relations: Network,
  pull_requests: GitPullRequest,
  environments: Server,
};

/**
 * The empty sections this reader could start on this issue. Each one shares
 * its section's query, so the answer matches what the section would render.
 */
export function useIssueSidebarAddables({
  issueId,
  closed,
  enabled,
  pullRequestsAvailable,
}: {
  issueId: string;
  closed: boolean;
  /** False for readers who cannot add anything, such as guests. */
  enabled: boolean;
  /** The workspace shows pull requests in the sidebar at all. */
  pullRequestsAvailable: boolean;
}): IssueSidebarAddable[] {
  const workspace = useCurrentWorkspace();
  const wsId = workspace?.id ?? "";
  const hidden = useIssueSidebarSectionsStore((s) => s.hidden);
  const wakeups = useQuery({ ...issueWakeupsOptions(wsId, issueId), enabled: enabled && !!wsId });
  const prs = useQuery({ ...issuePullRequestsOptions(issueId), enabled: enabled && pullRequestsAvailable });
  const environments = useQuery({ ...issueEnvironmentsOptions(wsId, issueId), enabled: enabled && !!wsId });
  const issue = useQuery({ ...issueDetailOptions(wsId, issueId), enabled: enabled && !!wsId });
  const duplicates = useQuery({ ...issueDuplicatesOptions(wsId, issueId), enabled: enabled && !!wsId });
  if (!enabled) return [];

  const env = environments.data;
  const can: Record<IssueSidebarAddable, boolean> = {
    wakeups: !closed && wakeups.isSuccess && wakeups.data.length === 0,
    // Offered while the Relations section has nothing to list and so hides.
    relations:
      issue.isSuccess &&
      issue.data.blocked_by !== undefined &&
      duplicates.isSuccess &&
      issueRelations(issue.data, duplicates.data.duplicates).empty,
    // Members can paste public external GitHub PR URLs even before connecting
    // a repository, GitHub App, or self-hosted VCS (#8111).
    pull_requests:
      pullRequestsAvailable && prs.isSuccess && !!prs.data.auto_complete && prs.data.pull_requests.length === 0,
    // Only a run that declared environments leaves something to start here.
    environments:
      environments.isSuccess &&
      !!env &&
      env.environments.length === 0 &&
      (env.pending_starts ?? []).length === 0 &&
      (env.failed_starts ?? []).length === 0 &&
      (env.configs ?? []).some((config) => config.environments.length > 0),
  };
  return ADDABLE_ORDER.filter((id) => can[id] && !hidden.includes(id));
}

export interface IssueSidebarAddProperty {
  id: string;
  label: string;
  icon: ReactNode;
}

/**
 * The one place in the sidebar that adds something the issue does not have
 * yet: a property, an empty section, or a custom property. A row that ends
 * the Properties grid, gone once there is nothing left to add.
 */
export function IssueSidebarAddRow({
  issue,
  properties,
  sections,
  customProperties,
  onAddProperty,
  onAddSection,
  onAddCustomProperty,
}: {
  issue: Issue;
  properties: readonly IssueSidebarAddProperty[];
  sections: readonly IssueSidebarAddable[];
  customProperties: readonly IssueSidebarAddProperty[];
  onAddProperty: (id: string) => void;
  onAddSection: (section: IssueSidebarAddable) => void;
  onAddCustomProperty: (id: string) => void;
}) {
  const { t } = useT("issues");
  const propertyItems = (items: readonly IssueSidebarAddProperty[], onAdd: (id: string) => void) =>
    items.map((item) => (
      <DropdownMenuItem key={item.id} className="[&_svg]:text-muted-foreground" onClick={() => onAdd(item.id)}>
        {item.icon}
        <TruncatedTooltip content={item.label}>
          <span className="line-clamp-2 min-w-0 break-words [overflow-wrap:anywhere]">{item.label}</span>
        </TruncatedTooltip>
      </DropdownMenuItem>
    ));
  const groups = [
    { id: "properties", label: t(($) => $.detail.section_properties), items: propertyItems(properties, onAddProperty) },
    {
      id: "linked",
      label: t(($) => $.detail.add.linked),
      items: sections.map((id) => {
        const Icon = ADDABLE_ICON[id];
        const name = t(($) => $.detail.add[id]);
        // Relations have no form of their own: they open the relation types,
        // the same items as the Relations section's "+".
        return id === "relations" ? (
          <DropdownMenuSub key={id}>
            <DropdownMenuSubTrigger>
              <Icon className="text-muted-foreground" />
              {name}
            </DropdownMenuSubTrigger>
            <DropdownMenuSubContent className="w-64">
              <IssueRelationTypeItems issue={issue} />
            </DropdownMenuSubContent>
          </DropdownMenuSub>
        ) : (
          <DropdownMenuItem key={id} onClick={() => onAddSection(id)}>
            <Icon className="text-muted-foreground" />
            {name}
          </DropdownMenuItem>
        );
      }),
    },
    { id: "custom", label: t(($) => $.detail.add.custom), items: propertyItems(customProperties, onAddCustomProperty) },
  ].filter((group) => group.items.length > 0);
  if (groups.length === 0) return null;
  return (
    <div data-testid="issue-sidebar-add-row" className="col-span-2">
      <DropdownMenu>
        <DropdownMenuTrigger className="-mx-2 flex h-8 items-center gap-2 rounded-md px-2 text-label text-muted-foreground transition-colors hover:bg-accent/50 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring data-popup-open:bg-accent/50 data-popup-open:text-foreground">
          <Plus aria-hidden="true" className="size-3.5 shrink-0" />
          {t(($) => $.detail.add.action)}
        </DropdownMenuTrigger>
        {/* 388px is the sidebar's 420px resize limit minus its padding. */}
        <DropdownMenuContent align="start" className="w-max min-w-52 max-w-[min(388px,var(--available-width))]">
          {groups.map((group, index) => (
            <Fragment key={group.id}>
              {index > 0 && <DropdownMenuSeparator />}
              <DropdownMenuGroup>
                <DropdownMenuLabel>{group.label}</DropdownMenuLabel>
                {group.items}
              </DropdownMenuGroup>
            </Fragment>
          ))}
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  );
}
