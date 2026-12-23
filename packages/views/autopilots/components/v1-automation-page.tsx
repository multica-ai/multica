"use client";

import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Plus } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { autopilotListOptions } from "@multica/core/autopilots/queries";
import { useAutopilotsViewStore } from "@multica/core/autopilots/stores";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { useT } from "../../i18n";
import { useMetadataGrouping } from "../../common/metadata-filter";
import { CollectionDisplayMenu } from "../../layout/collection-list";
import { CollectionResetButton } from "../../layout/collection-page";
import { PageHeader } from "../../layout/page-header";
import { V1AutomationTabs } from "../../layout/v1-section-tabs";
import { useNavigation } from "../../navigation";
import { AutomationDefaultRules } from "./automation-default-rules";
import { WorkspaceQuietHoursPopover } from "./automation-silence-sheet";
import { AutopilotFilterMenu, countActiveFilterDimensions } from "./autopilot-list-toolbar";
import { countFollowupFilters, DEFAULT_FOLLOWUP_FILTERS, type FollowupFilters } from "./followup-filters";
import { useAutopilotCreate } from "./use-autopilot-create";
import { FollowupFilterMenu, V1Followups } from "./v1-followups";
import { V1Routines } from "./v1-routines";
import { isWakeupsTab, wakeupsHref } from "./wakeups-tab";

/**
 * Multica 1.0's Automation page: Routines and Follow-ups under one header. The
 * header belongs to the page, not to a tab, so switching never moves it.
 */
export function V1AutomationPage() {
  const { t } = useT("autopilots");
  const { t: tLayout } = useT("layout");
  const { searchParams, push } = useNavigation();
  const paths = useWorkspacePaths();
  const onFollowups = isWakeupsTab(searchParams);
  const { openCreate, dialog } = useAutopilotCreate();
  const [rulesOpen, setRulesOpen] = useState(false);
  const [followupFilters, setFollowupFilters] = useState<FollowupFilters>(DEFAULT_FOLLOWUP_FILTERS);
  const newRoutine = t(($) => $.automation.routines.new_routine);
  return (
    <div className="relative flex min-h-0 flex-1 flex-col">
      {/* Labels give way to the header's own width; the sidebar and long languages both take from it. */}
      <PageHeader className="@container/header">
        <h1 className="sr-only">{tLayout(($) => $.v1.automation)}</h1>
        <div className="flex min-w-0 items-center gap-1 @min-[560px]/header:shrink-0">
          <V1AutomationTabs />
          {onFollowups ? (
            <>
              <FollowupFilterMenu filters={followupFilters} onChange={setFollowupFilters} />
              {countFollowupFilters(followupFilters) > 0 && (
                <CollectionResetButton onClick={() => setFollowupFilters(DEFAULT_FOLLOWUP_FILTERS)} />
              )}
            </>
          ) : (
            <RoutineFilters />
          )}
        </div>
        <div className="ml-auto flex shrink-0 items-center gap-1 @min-[560px]/header:min-w-0 @min-[560px]/header:shrink">
          {!onFollowups && <RoutineDisplayMenu />}
          <WorkspaceQuietHoursPopover />
          <AutomationDefaultRules
            open={rulesOpen}
            onOpenChange={setRulesOpen}
            onShowCustomized={() => {
              setRulesOpen(false);
              // Issues that turned the rule off are not waiting, so list every state.
              setFollowupFilters({ ...DEFAULT_FOLLOWUP_FILTERS, scope: "all", source: "system" });
              if (!onFollowups) push(wakeupsHref(paths.autopilots()));
            }}
          />
          {!onFollowups && (
            <Button
              type="button"
              size="sm"
              className="ml-1 h-7 shrink-0"
              aria-label={newRoutine}
              onClick={() => openCreate()}
            >
              <Plus aria-hidden="true" />
              <span className="hidden @min-[560px]/header:inline">{newRoutine}</span>
            </Button>
          )}
        </div>
      </PageHeader>
      {onFollowups ? (
        <V1Followups
          filters={followupFilters}
          onFiltersChange={setFollowupFilters}
          onOpenRules={() => setRulesOpen(true)}
        />
      ) : (
        <V1Routines onCreate={openCreate} />
      )}
      {dialog}
    </div>
  );
}

/** Offers grouping only; it stays away until a routine has metadata. */
function RoutineDisplayMenu() {
  const wsId = useWorkspaceId();
  const { data: autopilots } = useQuery({ ...autopilotListOptions(wsId), enabled: !!wsId });
  const groupBy = useAutopilotsViewStore((s) => s.groupBy);
  const setGroupBy = useAutopilotsViewStore((s) => s.setGroupBy);
  const metadatas = useMemo(
    () => (autopilots ?? []).filter((a) => a.status !== "archived").map((a) => a.metadata),
    [autopilots],
  );
  const grouping = useMetadataGrouping(metadatas, groupBy, setGroupBy);
  return grouping ? <CollectionDisplayMenu columns={[]} grouping={grouping} /> : null;
}

function RoutineFilters() {
  const wsId = useWorkspaceId();
  const { data: autopilots = [] } = useQuery({ ...autopilotListOptions(wsId), enabled: !!wsId });
  const filters = useAutopilotsViewStore((s) => s.filters);
  const toggleFilter = useAutopilotsViewStore((s) => s.toggleFilter);
  const clearFilters = useAutopilotsViewStore((s) => s.clearFilters);
  return (
    <>
      <AutopilotFilterMenu
        filters={filters}
        onToggleFilter={toggleFilter}
        allRows={autopilots.filter((a) => a.status !== "archived")}
      />
      {countActiveFilterDimensions(filters) > 0 && <CollectionResetButton onClick={clearFilters} />}
    </>
  );
}
