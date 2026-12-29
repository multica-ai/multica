"use client";

import { useEffect, useMemo, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { AnimatePresence, motion } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { useStore } from "zustand";
import { toast } from "sonner";
import {
  ArrowLeft,
  Bot,
  ChevronDown,
  CircleUser,
  Copy,
  Layers,
  Link2,
  ListTodo,
  MoreHorizontal,
  Pencil,
  Plus,
  SquarePen,
  Star,
  EyeOff,
  Filter,
  ListTree,
  Trash2,
  Users,
} from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { Separator } from "@multica/ui/components/ui/separator";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { cn } from "@multica/ui/lib/utils";
import type { CreateIssueViewRequest, IssueView } from "@multica/core/api/schemas";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { useActiveIssueView } from "@multica/core/issue-views/use-active-view";
import type { IssueViewScope } from "@multica/core/issue-views/queries";
import {
  builtinViewItemId,
  savedViewItemId,
  type BuiltinViewKey,
} from "@multica/core/issue-views/sidebar-views";
import { issueViewTarget } from "@multica/core/issue-views/view-target";
import { isFilteredBuiltinViewKey } from "@multica/core/issue-views/builtin-issue-views";
import {
  isIssueViewModified,
  isIssueViewUndefined,
  issueViewDefinitionFromState,
  issueViewSeedDefinition,
  modifiedFilterDimensions,
} from "@multica/core/issue-views/definition";
import { useIssueViewRenameStore } from "@multica/core/issue-views/rename-store";
import { useIssueViewEditStore } from "@multica/core/issue-views/edit-store";
import {
  myIssuesViewStore,
  type MyIssuesScope,
} from "@multica/core/issues/stores/my-issues-view-store";
import { actorKindForViewVariant } from "@multica/core/issues/surface/scope";
import { useViewStore, useViewStoreApi } from "@multica/core/issues/stores/view-store-context";
import {
  countAdvancedConditions,
  type NegatableFilterDimension,
} from "@multica/core/issues/stores/filter-tree";
import type { Project } from "@multica/core/types";
import { useAppShell } from "../layout/app-shell-context";
import { PageHeader } from "../layout/page-header";
import { RefreshablePageIcon } from "../layout/refreshable-page-icon";
import { ActionShortcutKeycaps } from "../common/shortcut-keycaps";
import { ProjectIcon } from "../projects/components/project-icon";
import { IssueDisplayControls, IssueFilterMenu } from "../issues/components/issues-header";
import { ChipSpan, useFilterChips, type FilterChip } from "../issues/components/filter-chips-bar";
import { useViewBaseline } from "../issues/surface/view-baseline-context";
import { WorkspaceAgentWorkingChip } from "../issues/components/workspace-agent-working-chip";
import type { IssueSurfaceController } from "../issues/surface/use-issue-surface-controller";
import { useT } from "../i18n";
import { useMyIssuesScope } from "../my-issues/use-my-issues-scope";
import { DeleteViewDialog } from "./delete-view-dialog";
import { BUILTIN_VIEW_ICON, useBuiltinViewLabel } from "./builtin-views";
import { useIssueViewActions } from "./use-view-actions";
import { ViewNameInput } from "./view-name-input";
import { ViewVisibilityMenuItems } from "./view-visibility-menu-items";

/** The page a header sits on; a saved view opened there replaces its title. */
export type IssueViewHeaderBase =
  | { kind: "workspace" }
  | { kind: "my" }
  | { kind: "project"; project: Project };

const PROJECT_HIDDEN_FIELDS: NegatableFilterDimension[] = ["project"];
const MY_RELATIONS: Exclude<MyIssuesScope, "agents">[] = ["assigned", "created", "all"];
const MY_SAVE_VARIANT: Record<MyIssuesScope, NonNullable<CreateIssueViewRequest["scope_variant"]>> = {
  all: "any",
  assigned: "assigned",
  created: "created",
  agents: "involved",
};

function viewScopeOf(base: IssueViewHeaderBase): IssueViewScope {
  return base.kind === "project"
    ? { scope_type: "project", scope_id: base.project.id }
    : { scope_type: base.kind };
}

function IssueHeaderRow({ host, children }: { host?: HTMLElement | null; children: ReactNode }) {
  if (host === undefined) return <PageHeader className="@container/issue-header">{children}</PageHeader>;
  return host && createPortal(children, host);
}

/**
 * One row for every issue list page. The left side says what is being looked
 * at: the view's name and its menu, the filter, then Reset / Save once they
 * drift from what the view saves. The right side holds icon-only controls
 * whose names live in their tooltips, so the title is the row's only text.
 */
export function IssueViewHeader({
  controller,
  base,
  baseMenu,
  baseBadge,
  hideCreate = false,
  actionsHost,
  afterTitle,
  beforeCreate,
  trailing,
}: {
  controller: IssueSurfaceController;
  base: IssueViewHeaderBase;
  /** Name-menu items for the page itself, e.g. project actions. */
  baseMenu?: ReactNode;
  /** Marker after the page's own name, e.g. an archived project's tag. */
  baseBadge?: ReactNode;
  /** Drops the new-issue button, e.g. on an archived project. */
  hideCreate?: boolean;
  /** A project workbench already owns the page header and layout control. */
  actionsHost?: HTMLElement | null;
  /** Page-level navigation right after the title, e.g. the project's tabs. */
  afterTitle?: ReactNode;
  /** View-level triggers right before New issue, e.g. the project Overview drawer button. */
  beforeCreate?: ReactNode;
  /** Layout toggles at the far end, e.g. the project's properties panel. */
  trailing?: ReactNode;
}) {
  const { t } = useT("issues");
  const reduceMotion = useReducedMotion();
  const wsId = useWorkspaceId();
  const v1Enabled = useAppShell()?.v1Enabled === true;
  // A guest (MUL-9420) cannot create issues.
  const { role, isLoading: roleLoading } = useCurrentMember(wsId);
  const paths = useWorkspacePaths();
  const viewScope = viewScopeOf(base);
  const { activeView, setActive, missing } = useActiveIssueView(wsId, viewScope);
  const actions = useIssueViewActions();
  const [deleteTarget, setDeleteTarget] = useState<IssueView | null>(null);
  const renameTarget = useIssueViewRenameStore((s) => s.target);
  const startRename = useIssueViewRenameStore((s) => s.start);
  const stopRename = useIssueViewRenameStore((s) => s.stop);

  useEffect(() => {
    if (missing) {
      setActive(null);
      toast.info(t(($) => $.views.unavailable));
    }
  }, [missing, setActive, t]);

  const myScope = useMyIssuesScope();
  const builtinLabel = useBuiltinViewLabel();
  const setMyScope = useStore(myIssuesViewStore, (s) => s.setScope);

  const storeApi = useViewStoreApi();
  const state = useViewStore((s) => s);
  const assigneeTypeFilter = useViewStore((s) => s.assigneeTypeFilter);
  const dateFilter = useViewStore((s) => s.dateFilter);
  const setDateFilter = useViewStore((s) => s.setDateFilter);
  const agentRunningFilter = useViewStore((s) => s.agentRunningFilter);
  const toggleAgentRunningFilter = useViewStore((s) => s.toggleAgentRunningFilter);

  const builtinKey: BuiltinViewKey | null = base.kind === "workspace" ? "all_issues" : null;
  const baseName =
    base.kind === "project"
      ? base.project.title
      : base.kind === "my"
        ? myScope === "agents"
          ? t(($) => $.views.builtin.my_agents)
          : t(($) => $.views.builtin.my_issues)
        : builtinLabel("all_issues");
  const baseIcon =
    base.kind === "project" ? (
      <ProjectIcon project={base.project} size="sm" />
    ) : base.kind === "my" ? (
      myScope === "agents" ? <Bot className="size-4" /> : <CircleUser className="size-4" />
    ) : (
      <ListTodo className="size-4" />
    );

  const modified = activeView ? isIssueViewModified(activeView, state) : null;
  const dirty = activeView
    ? modified!.filters || modified!.display
    : controller.hasActiveFilters;
  const canManage = activeView ? actions.canManage(activeView) : false;
  // A view that saves nothing yet gets a setup bar under the header until it
  // does; its filter menu opens as soon as the view is named.
  const needsSetup = !!activeView && canManage && isIssueViewUndefined(activeView);
  const [setupFilterOpen, setSetupFilterOpen] = useState(false);
  const [filterOpen, setFilterOpen] = useState(false);
  const editViewId = useIssueViewEditStore((s) => s.viewId);
  const stopEdit = useIssueViewEditStore((s) => s.stop);
  useEffect(() => {
    if (!activeView || editViewId !== activeView.id) return;
    stopEdit();
    if (needsSetup) setSetupFilterOpen(true);
    else setFilterOpen(true);
  }, [activeView, editViewId, needsSetup, stopEdit]);
  const activeBuiltin = isFilteredBuiltinViewKey(activeView?.id) ? activeView.id : null;
  const activeViewName = activeBuiltin ? builtinLabel(activeBuiltin) : activeView?.name;
  // Under Multica 1.0, built-in issue views are fixed by the Issues sidebar
  // section (no individual star/unstar); only custom saved views toggle.
  const starId = v1Enabled
    ? activeView && !activeBuiltin
      ? savedViewItemId(activeView.id)
      : null
    : activeBuiltin
      ? builtinViewItemId(activeBuiltin)
      : activeView
        ? savedViewItemId(activeView.id)
        : builtinKey
          ? builtinViewItemId(builtinKey)
          : null;
  const starred = starId ? actions.sidebar.isStarred(starId) : false;
  const renaming =
    !!activeView && renameTarget?.surface === "header" && renameTarget.viewId === activeView.id;

  const scopeVariant: CreateIssueViewRequest["scope_variant"] =
    base.kind === "my"
      ? activeView
        ? ((activeView.scope_variant ?? null) as CreateIssueViewRequest["scope_variant"])
        : MY_SAVE_VARIANT[myScope]
      : assigneeTypeFilter === "all"
        ? null
        : assigneeTypeFilter;

  const reset = () => {
    if (activeView) {
      const seed = issueViewSeedDefinition(activeView);
      storeApi.setState({
        ...seed.query,
        ...seed.display,
        ...(base.kind !== "my"
          ? { assigneeTypeFilter: actorKindForViewVariant(activeView.scope_variant) }
          : {}),
      } as Partial<typeof state>);
    } else {
      storeApi.getState().clearFilters();
    }
  };
  const saveAsNew = () =>
    actions.create({
      scope: viewScope,
      scopeVariant,
      definition: issueViewDefinitionFromState(storeApi.getState()),
      renameIn: "header",
    });

  const myRelationLabel = (value: string) =>
    t(($) =>
      $.save_view[
        value === "assigned"
          ? "variant_my_assigned"
          : value === "created"
            ? "variant_my_created"
            : value === "involved"
              ? "variant_my_involved"
              : "variant_my_any"
      ],
    );

  // "My issues" keeps its own relation-to-me scope axis at the top of the
  // filter menu (read-only inside a saved view). Workspace and project pages
  // handle assignee type as a normal filter dimension inside IssueFilterMenu.
  let scopeSection: ReactNode = null;
  if (base.kind === "my") {
    if (activeView) {
      scopeSection = (
        <DropdownMenuItem disabled title={t(($) => $.views.set_by_view)}>
          <Users className="size-3.5" />
          <span className="flex-1">{t(($) => $.save_view.scope_label_my)}</span>
          <span className="ml-3 text-caption font-medium text-muted-foreground">
            {myRelationLabel(activeView.scope_variant ?? "any")}
          </span>
        </DropdownMenuItem>
      );
    } else if (myScope !== "agents") {
      scopeSection = (
        <ScopeSub
          label={t(($) => $.save_view.scope_label_my)}
          value={myScope}
          options={MY_RELATIONS.map((value) => ({ value, label: myRelationLabel(value === "all" ? "any" : value) }))}
          onChange={setMyScope}
        />
      );
    }
  }

  // "My issues" is already a relation to me; a second relation or assignee-type
  // axis there is noise.
  const showRelation = base.kind !== "my";
  const showAssigneeType = base.kind !== "my";
  const viewBaseline = useViewBaseline() ?? undefined;
  const { chips: allFilterChips } = useFilterChips(dateFilter, setDateFilter, viewBaseline);
  const filterChips = allFilterChips.filter(
    (chip) =>
      (showRelation || chip.key !== "relation") &&
      (showAssigneeType || chip.key !== "assigneeType"),
  );
  // In advanced mode the trigger names the mode and counts its conditions.
  const advancedFilter = useViewStore((s) => s.advancedFilter);
  const advancedMode = advancedFilter !== null;
  const filterCount =
    filterChips.filter((chip) => chip.key !== "advanced").length +
    countAdvancedConditions(advancedFilter);
  const filterLabel = advancedMode ? t(($) => $.filters.advanced_title) : t(($) => $.views.filter);
  // The trigger is an icon, so the tooltip is where the reader learns what
  // the count is made of without opening the menu.
  const filterFields = filterChips.map((chip) => chip.label);
  const filterTooltip =
    filterFields.length > 0
      ? `${filterLabel} · ${filterFields.join(t(($) => $.workflows.list_separator))}`
      : filterLabel;
  // An idle surface has nothing to report, so the chip only takes room while
  // someone is working or its filter is on.
  const showAgentsChip = agentRunningFilter || (controller.workingAgents?.length ?? 0) > 0;
  const modifiedKeys = useMemo(
    () => (activeView && modified?.filters ? modifiedFilterDimensions(activeView, state) : undefined),
    [activeView, modified?.filters, state],
  );

  const filterMenuProps = {
    viewBaseline,
    leadingSections: scopeSection,
    showAssigneeType,
    showRelation,
    hiddenFields: base.kind === "project" ? PROJECT_HIDDEN_FIELDS : undefined,
    modifiedKeys,
    summaryTitle: activeViewName ?? baseName,
    workflowStatusKeys: useMemo(() => {
      const workflow = controller.workflowSwitch.selected;
      return workflow ? new Set(workflow.steps.map((step) => step.status_key)) : null;
    }, [controller.workflowSwitch.selected]),
    scopedIssues: controller.surfaceIssues,
    facetCountsExact: controller.facetCountsExact,
    tableFacetCounts: controller.tableFacetCounts,
    onTableFacetChange: controller.setActiveTableFacet,
    dateFilter,
    onDateFilterChange: setDateFilter,
  };
  const saveActive = () => {
    if (!activeView) return;
    const live = storeApi.getState();
    const nextScopeVariant =
      base.kind !== "my" && actorKindForViewVariant(activeView.scope_variant) !== live.assigneeTypeFilter
        ? live.assigneeTypeFilter
        : undefined;
    actions.save(activeView, issueViewDefinitionFromState(live), nextScopeVariant);
  };

  const title = (
    <>
      <RefreshablePageIcon refreshing={controller.isRefreshing}>
        {activeBuiltin ? BUILTIN_VIEW_ICON[activeBuiltin] : activeView ? <Layers className="size-4" /> : baseIcon}
      </RefreshablePageIcon>
      <span className="min-w-0 truncate">{activeView ? activeViewName : baseName}</span>
      {!activeView && baseBadge}
    </>
  );

  return (
    <>
      <IssueHeaderRow host={actionsHost}>
        <div className="flex min-w-0 flex-1 items-center gap-1 self-stretch overflow-x-clip">
          {renaming && activeView ? (
            <span className="flex min-w-0 shrink-0 items-center gap-2">
              <Layers className="size-4 shrink-0 text-muted-foreground" />
              <ViewNameInput
                initial={activeView.name}
                onCommit={(name) => actions.rename(activeView, name)}
                onDone={(submitted) => {
                  stopRename();
                  if (submitted && needsSetup) setSetupFilterOpen(true);
                }}
                className="w-48"
              />
            </span>
          ) : (
            <DropdownMenu>
              <h1 className={cn("flex", actionsHost && !activeView ? "shrink-0" : "min-w-20")}>
                <DropdownMenuTrigger
                  render={
                    <Button
                      variant="ghost"
                      size="sm"
                      className="h-7 min-w-0 max-w-64 shrink gap-2 px-2 text-body font-medium text-foreground"
                    />
                  }
                >
                  {actionsHost && !activeView ? (
                    <>
                      <MoreHorizontal className="size-4" />
                      <span className="sr-only">{baseName}</span>
                      {baseBadge}
                    </>
                  ) : (
                    <>{title}<ChevronDown className="size-3 shrink-0 text-muted-foreground" /></>
                  )}
                </DropdownMenuTrigger>
              </h1>
              <DropdownMenuContent align="start" className="w-auto min-w-52">
                {activeView ? (
                  <>
                    <DropdownMenuGroup>
                      {canManage && (
                        <DropdownMenuItem onClick={() => startRename(activeView.id, "header")}>
                          <Pencil className="size-3.5" />
                          {t(($) => $.views.rename)}
                        </DropdownMenuItem>
                      )}
                      <DropdownMenuItem
                        onClick={() => actions.duplicate({ ...activeView, name: activeViewName ?? "" }, "header")}
                      >
                        <Copy className="size-3.5" />
                        {t(($) => $.views.duplicate)}
                      </DropdownMenuItem>
                      <DropdownMenuItem
                        onClick={() => actions.copyLink(issueViewTarget(wsId, activeView, paths).href)}
                      >
                        <Link2 className="size-3.5" />
                        {t(($) => $.views.copy_link)}
                      </DropdownMenuItem>
                      <ViewVisibilityMenuItems view={activeView} actions={actions} />
                    </DropdownMenuGroup>
                    <DropdownMenuSeparator />
                    <DropdownMenuGroup>
                      {starId && (
                        <StarItem starred={starred} onToggle={() => (starred ? actions.sidebar.unstar(starId) : actions.sidebar.star(starId))} />
                      )}
                      <DropdownMenuItem onClick={() => setActive(null)}>
                        <ArrowLeft className="size-3.5" />
                        {t(($) => $.views.back_to, { name: baseName })}
                      </DropdownMenuItem>
                    </DropdownMenuGroup>
                    {canManage && (
                      <>
                        <DropdownMenuSeparator />
                        <DropdownMenuItem variant="destructive" onClick={() => setDeleteTarget(activeView)}>
                          <Trash2 className="size-3.5" />
                          {t(($) => $.views.delete)}
                        </DropdownMenuItem>
                      </>
                    )}
                  </>
                ) : (
                  <>
                    {baseMenu ?? (
                      <DropdownMenuItem
                        onClick={() =>
                          actions.copyLink(
                            base.kind === "my" && myScope === "agents"
                              ? paths.myAgents()
                              : base.kind === "my"
                                ? paths.myIssues()
                                : paths.issues(),
                          )
                        }
                      >
                        <Link2 className="size-3.5" />
                        {t(($) => $.views.copy_link)}
                      </DropdownMenuItem>
                    )}
                    {starId && (
                      <>
                        <DropdownMenuSeparator />
                        <StarItem starred={starred} onToggle={() => (starred ? actions.sidebar.unstar(starId) : actions.sidebar.star(starId))} />
                      </>
                    )}
                  </>
                )}
              </DropdownMenuContent>
            </DropdownMenu>
          )}

          {controller.workflowSwitch.options.length >= 2 && (
            <DropdownMenu>
              <DropdownMenuTrigger
                render={
                  <Button
                    variant="ghost"
                    size="sm"
                    className="h-7 min-w-0 max-w-64 shrink gap-1.5 px-2 text-body font-medium text-foreground"
                    aria-label={`${t(($) => $.workflows.switch_label)}: ${controller.workflowSwitch.selected?.name ?? ""}`}
                  />
                }
              >
                <ListTodo className="size-4 shrink-0 text-muted-foreground" />
                <span className="min-w-0 truncate">{controller.workflowSwitch.selected?.name}</span>
                <ChevronDown className="size-3 shrink-0 text-muted-foreground" />
              </DropdownMenuTrigger>
              <DropdownMenuContent align="start" className="w-auto min-w-52">
                <DropdownMenuGroup>
                  <DropdownMenuLabel>{t(($) => $.workflows.switch_label)}</DropdownMenuLabel>
                  <DropdownMenuRadioGroup
                    value={controller.workflowSwitch.selected?.id ?? ""}
                    onValueChange={(id) => controller.workflowSwitch.select(id)}
                  >
                    {controller.workflowSwitch.options.map((workflow) => (
                      <DropdownMenuRadioItem key={workflow.id} value={workflow.id}>
                        {workflow.name}
                      </DropdownMenuRadioItem>
                    ))}
                  </DropdownMenuRadioGroup>
                </DropdownMenuGroup>
              </DropdownMenuContent>
            </DropdownMenu>
          )}

          {afterTitle}

          <IssueFilterMenu
            align="start"
            open={filterOpen}
            onOpenChange={setFilterOpen}
            tooltip={filterTooltip}
            trigger={
              <Button
                variant="ghost"
                size="sm"
                className={cn(
                  "h-7 min-w-7 shrink-0 gap-1.5 px-1.5 text-muted-foreground",
                  filterCount > 0 && "text-foreground",
                )}
                aria-label={
                  filterCount > 0 && !advancedMode
                    ? t(($) => $.views.filter_count, { count: filterCount })
                    : filterLabel
                }
              >
                {advancedMode ? <ListTree className="size-4" /> : <Filter className="size-4" />}
                {filterCount > 0 && (
                  <span className="rounded-sm bg-brand/10 px-1 text-caption font-medium tabular-nums text-brand">
                    {filterCount}
                  </span>
                )}
              </Button>
            }
            {...filterMenuProps}
          />

          <AnimatePresence initial={false}>
            {dirty && !needsSetup && (
              <motion.span
                key="dirty-actions"
                initial={reduceMotion ? false : { opacity: 0, x: -4, scale: 0.97 }}
                animate={{
                  opacity: 1,
                  x: 0,
                  scale: 1,
                  transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
                }}
                exit={
                  reduceMotion
                    ? { opacity: 0, transition: { duration: 0 } }
                    : {
                        opacity: 0,
                        x: -4,
                        scale: 0.97,
                        transition: { duration: UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
                      }
                }
                className="flex shrink-0 items-center gap-1"
              >
                <Button variant="ghost" size="sm" className="h-7 px-2 text-muted-foreground" onClick={reset}>
                  {t(($) => $.views.reset)}
                </Button>
                {activeView && canManage ? (
                  <SaveSplitButton
                    viewName={activeView.name}
                    shared={activeView.visibility === "workspace"}
                    onSave={saveActive}
                    onSaveAsNew={saveAsNew}
                  />
                ) : (
                  <Button size="sm" className="h-7 px-2.5" onClick={saveAsNew}>
                    {activeView ? t(($) => $.views.save_as_new) : t(($) => $.views.save_as_view)}
                  </Button>
                )}
              </motion.span>
            )}
          </AnimatePresence>
        </div>

        <div className="flex shrink-0 items-center gap-1">
          {showAgentsChip && (
            <WorkspaceAgentWorkingChip
              value={agentRunningFilter}
              onToggle={toggleAgentRunningFilter}
              agents={controller.workingAgents}
              compact
            />
          )}
          {/* Keep space for both icon buttons while membership resolves.
              A narrow project header shares this row with its tabs. */}
          {!hideCreate && roleLoading && <span aria-hidden="true" className="h-7 w-15" />}
          {actionsHost === undefined && (hideCreate || !roleLoading) && <IssueDisplayControls
            hideFilter
            scopedIssues={controller.surfaceIssues}
            allowGantt={controller.allowGantt}
            facetCountsExact={controller.facetCountsExact}
            tableFacetCounts={controller.tableFacetCounts}
            onTableFacetChange={controller.setActiveTableFacet}
            iconOnly
          />}
          {beforeCreate}
          {!hideCreate && !roleLoading && role !== "guest" && (
            <IconButton
              label={t(($) => $.views.new_issue)}
              shortcut={<ActionShortcutKeycaps action="createIssue" />}
              tooltipSide="bottom"
              className="text-muted-foreground"
              onClick={() => controller.openCreateIssue()}
            >
              <SquarePen />
            </IconButton>
          )}
          {trailing && (
            <>
              <Separator orientation="vertical" className="ml-1 data-vertical:h-4 data-vertical:self-center" />
              {trailing}
            </>
          )}
        </div>

        <DeleteViewDialog
          view={deleteTarget}
          onOpenChange={(open) => !open && setDeleteTarget(null)}
          onConfirm={actions.remove}
        />
      </IssueHeaderRow>
      <AnimatePresence initial={false}>
        {needsSetup && (
          <motion.div
            key="view-setup-bar"
            initial={reduceMotion ? false : { opacity: 0, height: 0, overflow: "hidden" }}
            animate={{
              opacity: 1,
              height: "auto",
              transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
              transitionEnd: { overflow: "visible" },
            }}
            exit={
              reduceMotion
                ? { opacity: 0, transition: { duration: 0 } }
                : {
                    opacity: 0,
                    height: 0,
                    overflow: "hidden",
                    transition: { duration: UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
                  }
            }
            className="shrink-0"
          >
            <ViewSetupBar
              filterMenu={
                <IssueFilterMenu
                  {...filterMenuProps}
                  summaryTitle={undefined}
                  align="start"
                  open={setupFilterOpen}
                  onOpenChange={setSetupFilterOpen}
                  trigger={
                    <Button variant="outline" size="xs" className="bg-background">
                      <Plus />
                      {t(($) => $.views.add_filter)}
                    </Button>
                  }
                />
              }
              chips={filterChips}
              dirty={dirty}
              onClear={reset}
              onSave={saveActive}
            />
          </motion.div>
        )}
      </AnimatePresence>
    </>
  );
}

/**
 * Under the header of a view that saves nothing yet: the way to add its
 * conditions, then the conditions themselves and the save that ends setup.
 * The add trigger leads the row so chips landing never move its open menu.
 */
function ViewSetupBar({
  filterMenu,
  chips,
  dirty,
  onClear,
  onSave,
}: {
  filterMenu: ReactNode;
  chips: FilterChip[];
  dirty: boolean;
  onClear: () => void;
  onSave: () => void;
}) {
  const { t } = useT("issues");
  return (
    <div
      data-testid="view-setup-bar"
      className="relative mx-4 my-2 flex shrink-0 flex-wrap items-center gap-1.5 rounded-lg bg-muted/50 px-2 py-1.5"
    >
      {filterMenu}
      {chips.length > 0 ? (
        <AnimatePresence initial={false} mode="popLayout">
          {chips.map((chip) => (
            <ChipSpan key={chip.key} chip={chip} />
          ))}
        </AnimatePresence>
      ) : (
        <span className="px-1 text-caption text-muted-foreground">{t(($) => $.views.setup_hint)}</span>
      )}
      {dirty && (
        <span className="ml-auto flex items-center gap-1.5">
          {chips.length > 0 && (
            <Button variant="ghost" size="xs" className="text-muted-foreground" onClick={onClear}>
              {t(($) => $.filters.chip_clear)}
            </Button>
          )}
          <Button size="xs" onClick={onSave}>
            {t(($) => $.views.save_view)}
          </Button>
        </span>
      )}
    </div>
  );
}

function ScopeSub<T extends string>({
  label,
  value,
  options,
  onChange,
  active = false,
}: {
  label: string;
  value: T;
  options: { value: T; label: string }[];
  onChange: (value: T) => void;
  /** Narrows the page beyond its default, so it reads like a filter. */
  active?: boolean;
}) {
  const current = options.find((option) => option.value === value)?.label ?? value;
  return (
    <DropdownMenuSub>
      <DropdownMenuSubTrigger>
        <Users className="size-3.5" />
        <span className="flex-1">{label}</span>
        <span
          className={cn(
            "ml-3 text-caption font-medium",
            active ? "text-primary" : "text-muted-foreground",
          )}
        >
          {current}
        </span>
      </DropdownMenuSubTrigger>
      <DropdownMenuSubContent className="w-auto min-w-44">
        <DropdownMenuRadioGroup value={value} onValueChange={(next) => onChange(next as T)}>
          {options.map((option) => (
            <DropdownMenuRadioItem key={option.value} value={option.value}>
              {option.label}
            </DropdownMenuRadioItem>
          ))}
        </DropdownMenuRadioGroup>
      </DropdownMenuSubContent>
    </DropdownMenuSub>
  );
}

function StarItem({ starred, onToggle }: { starred: boolean; onToggle: () => void }) {
  const { t } = useT("issues");
  return (
    <DropdownMenuItem onClick={onToggle}>
      {starred ? <EyeOff className="size-3.5" /> : <Star className="size-3.5" />}
      {starred ? t(($) => $.views.remove_from_sidebar) : t(($) => $.views.add_to_sidebar)}
    </DropdownMenuItem>
  );
}

function SaveSplitButton({
  viewName,
  shared,
  onSave,
  onSaveAsNew,
}: {
  viewName: string;
  shared: boolean;
  onSave: () => void;
  onSaveAsNew: () => void;
}) {
  const { t } = useT("issues");
  return (
    <span className="flex items-center">
      <Button size="sm" className="h-7 rounded-r-none px-2.5" onClick={onSave}>
        {t(($) => $.views.save)}
      </Button>
      <DropdownMenu>
        <DropdownMenuTrigger
          render={
            <Button
              size="sm"
              className="h-7 w-6 rounded-l-none border-l border-primary-foreground/20 px-0"
              aria-label={t(($) => $.views.save_options)}
            />
          }
        >
          <ChevronDown className="size-3" />
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="w-72">
          <DropdownMenuItem onClick={onSave} className="items-start">
            <span className="flex flex-col gap-0.5">
              <span>{t(($) => $.views.save_to, { name: viewName })}</span>
              <span className={cn("text-caption text-muted-foreground")}>
                {shared ? t(($) => $.views.save_to_hint_shared) : t(($) => $.views.save_to_hint_private)}
              </span>
            </span>
          </DropdownMenuItem>
          <DropdownMenuItem onClick={onSaveAsNew} className="items-start">
            <span className="flex flex-col gap-0.5">
              <span>{t(($) => $.views.save_as_new)}</span>
              <span className="text-caption text-muted-foreground">
                {t(($) => $.views.save_as_new_hint, { name: viewName })}
              </span>
            </span>
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </span>
  );
}
