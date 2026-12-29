"use client";

import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { usePresenceClip } from "@multica/ui/hooks/use-presence-clip";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { useStatusLabel } from "../utils/status-label";
import { useMemo, type ReactNode, type Ref } from "react";
import {
  UI_EASE_IN,
  UI_EASE_OUT,
  UI_MOTION_DURATION,
  UI_SPRING_SNAPPY,
} from "@multica/ui/lib/motion";
import {
  Bot,
  CalendarClock,
  CalendarDays,
  CircleDashed,
  CircleDot,
  CircleUser,
  Eye,
  FolderKanban,
  SignalHigh,
  Tag,
  ListTree,
  User,
  UserPen,
  Users,
  X,
} from "@multica/ui/icons";
import { useQuery } from "@tanstack/react-query";
import { Button } from "@multica/ui/components/ui/button";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { cn } from "@multica/ui/lib/utils";
import { useWorkspaceId } from "@multica/core/hooks";
import { memberListOptions, agentListOptions, squadListOptions } from "@multica/core/workspace/queries";
import { projectListOptions } from "@multica/core/projects/queries";
import { PROJECT_STATUS_CONFIG } from "@multica/core/projects/config";
import { labelListOptions } from "@multica/core/labels/queries";
import { propertyListOptions } from "@multica/core/properties";
import { isActorPropertyType, parseActorRef, propertyFilterValueKey, type PropertyFilterValue } from "@multica/core/types";
import {
  type ActorFilterValue,
  type FilterDimension,
  type FilterSnapshot,
  type IssueDateFilter,
  type NegatableFilterDimension,
} from "@multica/core/issues/stores/view-store";
import { sameIssueDateFilter } from "@multica/core/issues/stores/date-filter";
import {
  actorFilterKey,
  type IssueViewBaseline,
} from "@multica/core/issue-views/baseline";
import { useViewStore, useViewStoreApi } from "@multica/core/issues/stores/view-store-context";
import {
  advancedFilterSignature,
  countAdvancedConditions,
} from "@multica/core/issues/stores/filter-tree";
import { DATE_PRESET_LABEL_KEY, DUE_DATE_LABEL_KEY, RELATION_LABEL_KEY } from "./filter-field-options";
import { usePropertyValueName } from "./property-filter-options";
import { StatusIcon } from "./status-icon";
import { PriorityIcon } from "./priority-icon";
import { ActorAvatar } from "../../common/actor-avatar";
import { useProjectStatusLabels } from "../../projects/components/labels";
import { useT } from "../../i18n";
import { paletteColor } from "@multica/core/appearance";

/** One rendered chip: a dimension with its selected values summarised. */
export interface FilterChip {
  key: string;
  icon: ReactNode;
  /** Dimension name, e.g. "状态". */
  label: string;
  /** Values summary, e.g. "进行中" or "4 个状态". */
  value: string;
  /** Up to three overlapping value icons rendered before the summary text. */
  valueIcons?: ReactNode;
  /** The dimension excludes these values ("is not"). */
  negated?: boolean;
  onRemove: () => void;
}

/** The chip's relation word. "Is not" carries a fill so it never reads as
 *  "is" at a glance; "is" stays quiet. */
export function FilterOperator({ negated }: { negated?: boolean }) {
  const { t } = useT("issues");
  return negated ? (
    <span className="shrink-0 rounded-sm bg-muted px-1 font-semibold text-foreground">
      {t(($) => $.filters.operator_is_not)}
    </span>
  ) : (
    <span className="shrink-0 text-muted-foreground">{t(($) => $.filters.operator_is)}</span>
  );
}

export function summarize(names: (string | undefined)[]): string {
  const first = names.find((n): n is string => !!n);
  if (first === undefined) return String(names.length);
  const rest = names.length - 1;
  return rest > 0 ? `${first} +${rest}` : first;
}

const CHIP_ICON_CLASS = "size-3 shrink-0 text-muted-foreground";

export { DATE_PRESET_LABEL_KEY, RELATION_LABEL_KEY };

/** Overlapping value icons, following the runtime-list stack pattern: each
 *  icon sits on an opaque wrapper so the one underneath cannot show through. */
function IconStack({ children }: { children: ReactNode[] }) {
  return (
    <span className="flex items-center -space-x-1">
      {children.map((child, i) => (
        <span
          key={i}
          className="inline-flex size-4 items-center justify-center rounded-full bg-background ring-1 ring-border"
        >
          {child}
        </span>
      ))}
    </span>
  );
}

/**
 * Name lookup for chip values, keyed the way filters actually store actors.
 *
 * Members are keyed by `user_id`, NOT by the membership row id: every actor
 * filter value — assignee, creator, and actor properties — carries the user
 * id. Keying by `Member.id` silently resolved nothing (MUL-6286 review).
 *
 * Returns undefined for anything unresolved so the caller can omit it, rather
 * than rendering a placeholder like "Unknown".
 */
export function buildChipActorNames(
  members: readonly { user_id: string; name: string }[],
  agents: readonly { id: string; name: string }[],
  squads: readonly { id: string; name: string }[],
): (actor: ActorFilterValue) => string | undefined {
  const byKey = new Map<string, string>();
  for (const m of members) byKey.set(`member:${m.user_id}`, m.name);
  for (const a of agents) byKey.set(`agent:${a.id}`, a.name);
  for (const s of squads) byKey.set(`squad:${s.id}`, s.name);
  return (actor: ActorFilterValue) => byKey.get(`${actor.type}:${actor.id}`);
}

/**
 * Actor-property filter values ("member:<uuid>") as actor refs, for the avatar
 * stack. Unparseable entries drop out — the chip degrades to fewer avatars
 * rather than rendering a broken one.
 */
export function actorFilterValues(selected: PropertyFilterValue[]): ActorFilterValue[] {
  return selected
    .map((value) => parseActorRef(value))
    .filter((ref): ref is NonNullable<ReturnType<typeof parseActorRef>> => ref !== null)
    .map((ref) => ({ type: ref.kind, id: ref.id }));
}

/**
 * Whether any active property filter targets an actor-typed definition.
 *
 * The chips bar loads each directory lazily, and actor properties are the one
 * property type whose chip needs the member directory to say anything useful:
 * their values are references, not config options, so without this the chip
 * can only render a bare count (MUL-6286 review).
 */
export function hasActorPropertyFilterSelection(
  propertyFilters: Record<string, PropertyFilterValue[]>,
  properties: { id: string; type: string }[],
): boolean {
  return Object.entries(propertyFilters).some(
    ([propertyId, selected]) =>
      selected.length > 0 &&
      isActorPropertyType(properties.find((p) => p.id === propertyId)?.type ?? ""),
  );
}

/** Avatar variant of the stack — avatars are already opaque, so they only
 *  need the background-colored separation ring. */
function AvatarStack({ actors }: { actors: ActorFilterValue[] }) {
  return (
    <span className="flex items-center -space-x-1">
      {actors.slice(0, 3).map((actor) => (
        <span
          key={`${actor.type}:${actor.id}`}
          className="inline-flex rounded-full ring-2 ring-background"
        >
          <ActorAvatar
            actorType={actor.type}
            actorId={actor.id}
            size="xs"
            profileLink={false}
          />
        </span>
      ))}
    </span>
  );
}

/** Colored-dot stack for labels and select-property options. */
function DotStack({ colors }: { colors: string[] }) {
  if (colors.length === 0) return null;
  return (
    <IconStack>
      {colors.slice(0, 3).map((color, i) => (
        <span
          key={i}
          className="size-2.5 rounded-full"
          style={{ backgroundColor: paletteColor(color) }}
        />
      ))}
    </IconStack>
  );
}

/**
 * Active-filter chips for the surrounding ViewStoreProvider's store — works
 * against the live surface store on pages and against the draft store inside
 * the save-view dialog. Name lookups reuse the caches the filter dropdown
 * already populates; a cache miss degrades a chip to a count, never blocks.
 */
export function useFilterChips(
  dateFilter: IssueDateFilter | null,
  onDateFilterChange?: (filter: IssueDateFilter | null) => void,
  baseline?: IssueViewBaseline,
) {
  const { t } = useT("issues");
  const projectStatusLabels = useProjectStatusLabels();
  const wsId = useWorkspaceId();
  const resolveStatusLabel = useStatusLabel(wsId);
  const { categoryOf, colorOf, iconOf } = useIssueStatuses(wsId);

  const assigneeTypeFilter = useViewStore((s) => s.assigneeTypeFilter);
  const statusFilters = useViewStore((s) => s.statusFilters);
  const priorityFilters = useViewStore((s) => s.priorityFilters);
  const assigneeFilters = useViewStore((s) => s.assigneeFilters);
  const includeNoAssignee = useViewStore((s) => s.includeNoAssignee);
  const creatorFilters = useViewStore((s) => s.creatorFilters);
  const projectFilters = useViewStore((s) => s.projectFilters);
  const includeNoProject = useViewStore((s) => s.includeNoProject);
  const projectStatusFilters = useViewStore((s) => s.projectStatusFilters);
  const labelFilters = useViewStore((s) => s.labelFilters);
  const relationFilters = useViewStore((s) => s.relationFilters);
  const dueDateFilters = useViewStore((s) => s.dueDateFilters);
  const advancedFilter = useViewStore((s) => s.advancedFilter);
  const negatedFilters = useViewStore((s) => s.negatedFilters);
  const propertyFilters = useViewStore((s) => s.propertyFilters);
  const agentRunningFilter = useViewStore((s) => s.agentRunningFilter);
  const agentIdleFilter = useViewStore((s) => s.agentIdleFilter);
  const unreadFilter = useViewStore((s) => s.unreadFilter);
  const store = useViewStoreApi();
  const negated = new Set(negatedFilters);

  const hasStoreFilters =
    statusFilters.length > 0 ||
    priorityFilters.length > 0 ||
    assigneeFilters.length > 0 ||
    includeNoAssignee ||
    creatorFilters.length > 0 ||
    projectFilters.length > 0 ||
    includeNoProject ||
    projectStatusFilters.length > 0 ||
    labelFilters.length > 0 ||
    relationFilters.length > 0 ||
    dueDateFilters.length > 0 ||
    advancedFilter !== null ||
    Object.values(propertyFilters).some((selected) => selected.length > 0);
  // A date the view saves is part of the view, like its other conditions.
  const showDateChip =
    !!onDateFilterChange && !!dateFilter && !sameIssueDateFilter(dateFilter, baseline?.date ?? null);

  const enabled = hasStoreFilters;
  const { data: workspaceProperties = [] } = useQuery({
    ...propertyListOptions(wsId),
    enabled: enabled && Object.keys(propertyFilters).length > 0,
  });
  // An active actor-property filter needs the member directory too, or its
  // chip can only render a bare count instead of who was filtered on. The
  // catalog resolves first, so this flips true on its second render.
  const hasActorPropertyFilter = useMemo(
    () => hasActorPropertyFilterSelection(propertyFilters, workspaceProperties),
    [propertyFilters, workspaceProperties],
  );
  const { data: members = [] } = useQuery({
    ...memberListOptions(wsId),
    enabled:
      enabled &&
      (assigneeFilters.length > 0 || creatorFilters.length > 0 || hasActorPropertyFilter),
  });
  const { data: agents = [] } = useQuery({
    ...agentListOptions(wsId),
    enabled: enabled && (assigneeFilters.length > 0 || creatorFilters.length > 0),
  });
  const { data: squads = [] } = useQuery({
    ...squadListOptions(wsId),
    enabled: enabled && assigneeFilters.some((f) => f.type === "squad"),
  });
  const { data: projects = [] } = useQuery({
    ...projectListOptions(wsId),
    enabled: enabled && projectFilters.length > 0,
  });
  const { data: labels = [] } = useQuery({
    ...labelListOptions(wsId),
    enabled: enabled && labelFilters.length > 0,
  });
  const actorName = useMemo(
    () => buildChipActorNames(members, agents, squads),
    [members, agents, squads],
  );
  const propertyValueName = usePropertyValueName(actorName);

  // Inside a saved view chips show only the user's additions ON TOP of the
  // view; removing one returns the dimension to the view's values (never
  // empty). Without a baseline this is plain clear.
  const clearDimension = (dimension: FilterDimension) => {
    if (!baseline) {
      store.getState().clearFilterDimension(dimension);
      return;
    }
    const s = store.getState();
    const raw = baseline.raw;
    const otherNegations = s.negatedFilters.filter((d) => d !== dimension);
    const current: FilterSnapshot = {
      assigneeTypeFilter: s.assigneeTypeFilter,
      statusFilters: s.statusFilters,
      priorityFilters: s.priorityFilters,
      assigneeFilters: s.assigneeFilters,
      includeNoAssignee: s.includeNoAssignee,
      creatorFilters: s.creatorFilters,
      projectFilters: s.projectFilters,
      includeNoProject: s.includeNoProject,
      projectStatusFilters: s.projectStatusFilters,
      labelFilters: s.labelFilters,
      relationFilters: s.relationFilters,
      dueDateFilters: s.dueDateFilters,
      // The dimension also returns to the view's own "is" / "is not".
      negatedFilters: baseline.negated.has(dimension as NegatableFilterDimension)
        ? [...otherNegations, dimension as NegatableFilterDimension]
        : otherNegations,
      propertyFilters: s.propertyFilters,
      advancedFilter: s.advancedFilter,
      agentRunningFilter: s.agentRunningFilter,
      agentIdleFilter: s.agentIdleFilter,
      unreadFilter: s.unreadFilter,
      dateFilter: s.dateFilter,
    };
    switch (dimension) {
      case "status":
        s.resetFiltersTo({ ...current, statusFilters: raw.statusFilters });
        break;
      case "priority":
        s.resetFiltersTo({ ...current, priorityFilters: raw.priorityFilters });
        break;
      case "assignee":
        s.resetFiltersTo({
          ...current,
          assigneeFilters: raw.assigneeFilters,
          includeNoAssignee: raw.includeNoAssignee,
        });
        break;
      case "creator":
        s.resetFiltersTo({ ...current, creatorFilters: raw.creatorFilters });
        break;
      case "project":
        s.resetFiltersTo({
          ...current,
          projectFilters: raw.projectFilters,
          includeNoProject: raw.includeNoProject,
        });
        break;
      case "projectStatus":
        s.resetFiltersTo({
          ...current,
          projectStatusFilters: raw.projectStatusFilters,
        });
        break;
      case "label":
        s.resetFiltersTo({ ...current, labelFilters: raw.labelFilters });
        break;
      case "relation":
        s.resetFiltersTo({ ...current, relationFilters: raw.relationFilters });
        break;
      case "dueDate":
        s.resetFiltersTo({ ...current, dueDateFilters: raw.dueDateFilters });
        break;
      default: {
        const propertyId = dimension.slice("property:".length);
        const propertyFilters = { ...current.propertyFilters };
        const base = raw.propertyFilters[propertyId];
        if (base) propertyFilters[propertyId] = base;
        else delete propertyFilters[propertyId];
        s.resetFiltersTo({ ...current, propertyFilters });
      }
    }
  };

  // Values the view already fixes are invisible here — subtract them. A
  // dimension whose "is" / "is not" differs from the view's is a new
  // condition as a whole, so nothing is subtracted from it.
  const fixedFor = (dimension: NegatableFilterDimension, fixed: Set<string> | undefined) =>
    baseline && baseline.negated.has(dimension) === negated.has(dimension) ? fixed : undefined;
  const without = <T,>(values: T[], fixed: Set<string> | undefined, key: (v: T) => string) =>
    fixed ? values.filter((v) => !fixed.has(key(v))) : values;
  const same = (v: string) => v;
  const deltaStatus = without(statusFilters, fixedFor("status", baseline?.status), same);
  const deltaPriority = without(priorityFilters, fixedFor("priority", baseline?.priority), same);
  const assigneeFixed = fixedFor("assignee", baseline?.assignee);
  const deltaAssignees = without(assigneeFilters, assigneeFixed, actorFilterKey);
  const deltaNoAssignee =
    includeNoAssignee && !(assigneeFixed && baseline?.includeNoAssignee);
  const deltaCreators = without(creatorFilters, fixedFor("creator", baseline?.creator), actorFilterKey);
  const projectFixed = fixedFor("project", baseline?.project);
  const deltaProjects = without(projectFilters, projectFixed, same);
  const deltaNoProject = includeNoProject && !(projectFixed && baseline?.includeNoProject);
  const deltaProjectStatuses = without(
    projectStatusFilters,
    fixedFor("projectStatus", baseline?.projectStatus),
    same,
    // The store sanitizes on rehydrate; this keeps a member the config does
    // not know from throwing on `.dotColor` if one ever gets past that.
  ).filter((status) => PROJECT_STATUS_CONFIG[status] !== undefined);
  const deltaLabels = without(labelFilters, fixedFor("label", baseline?.label), same);
  const deltaRelations = without(relationFilters, fixedFor("relation", baseline?.relation), same);
  const deltaDueDates = without(dueDateFilters, fixedFor("dueDate", baseline?.dueDate), same);
  // The tree is one condition as a whole: it shows unless it is exactly the
  // view's own.
  const advancedConditions = countAdvancedConditions(advancedFilter);
  const showAdvancedChip =
    advancedFilter !== null &&
    (!baseline || advancedFilterSignature(advancedFilter) !== advancedFilterSignature(baseline.raw.advancedFilter));
  const deltaProperties: Record<string, PropertyFilterValue[]> = {};
  for (const [id, selected] of Object.entries(propertyFilters)) {
    const fixed = baseline?.property.get(id);
    const delta = fixed
      ? selected.filter((v) => !fixed.has(propertyFilterValueKey(v)))
      : selected;
    if (delta.length > 0) deltaProperties[id] = delta;
  }

  const chips: FilterChip[] = [];

  if (assigneeTypeFilter !== "all" && assigneeTypeFilter !== baseline?.assigneeType) {
    chips.push({
      key: "assigneeType",
      icon: <Users className={CHIP_ICON_CLASS} />,
      label: t(($) => $.save_view.scope_label_workspace),
      value: t(($) => $.save_view[assigneeTypeFilter === "members" ? "variant_members" : "variant_agents"]),
      onRemove: () => store.getState().setAssigneeTypeFilter(baseline?.assigneeType ?? "all"),
    });
  }

  const [onlyStatus] = deltaStatus;
  if (deltaStatus.length > 0) {
    chips.push({
      key: "status",
      icon: <CircleDot className={CHIP_ICON_CLASS} />,
      label: t(($) => $.filters.section_status),
      valueIcons: (
        <IconStack>
          {deltaStatus.slice(0, 3).map((s) => (
            <StatusIcon
              key={s}
              status={s}
              category={categoryOf(s)}
              color={colorOf(s)}
              icon={iconOf(s)}
              className="size-3"
            />
          ))}
        </IconStack>
      ),
      value:
        onlyStatus !== undefined && deltaStatus.length === 1
          ? resolveStatusLabel(onlyStatus)
          : t(($) => $.filters.chip_status_count, { count: deltaStatus.length }),
      negated: negated.has("status"),
      onRemove: () => clearDimension("status"),
    });
  }
  if ((agentRunningFilter && !baseline?.agentRunning) || (agentIdleFilter && !baseline?.agentIdle)) {
    chips.push({
      key: "agentRunning",
      icon: <Bot className={CHIP_ICON_CLASS} />,
      label: t(($) => $.filters.section_agent_status),
      value: agentIdleFilter ? t(($) => $.filters.agent_status_idle) : t(($) => $.filters.agent_status_running),
      onRemove: () => {
        const s = store.getState();
        if (s.agentRunningFilter) s.toggleAgentRunningFilter();
        if (s.agentIdleFilter) s.toggleAgentIdleFilter();
      },
    });
  }
  if (unreadFilter && !baseline?.unread) {
    chips.push({
      key: "unread",
      icon: <Eye className={CHIP_ICON_CLASS} />,
      label: t(($) => $.filters.section_read_state),
      value: t(($) => $.filters.read_state_unread),
      onRemove: () => {
        const s = store.getState();
        if (s.unreadFilter) s.toggleUnreadFilter();
      },
    });
  }
  const [onlyPriority] = deltaPriority;
  if (deltaPriority.length > 0) {
    chips.push({
      key: "priority",
      icon: <SignalHigh className={CHIP_ICON_CLASS} />,
      label: t(($) => $.filters.section_priority),
      valueIcons: (
        <IconStack>
          {deltaPriority.slice(0, 3).map((p) => (
            <PriorityIcon key={p} priority={p} className="size-3" />
          ))}
        </IconStack>
      ),
      value:
        onlyPriority !== undefined && deltaPriority.length === 1
          ? t(($) => $.priority[onlyPriority])
          : t(($) => $.filters.chip_priority_count, { count: deltaPriority.length }),
      negated: negated.has("priority"),
      onRemove: () => clearDimension("priority"),
    });
  }
  if (deltaAssignees.length > 0 || deltaNoAssignee) {
    const names = deltaAssignees.map(actorName);
    if (deltaNoAssignee) names.push(t(($) => $.filters.no_assignee));
    chips.push({
      key: "assignee",
      icon: <User className={CHIP_ICON_CLASS} />,
      label: t(($) => $.filters.section_assignee),
      valueIcons: deltaAssignees.length > 0 ? <AvatarStack actors={deltaAssignees} /> : undefined,
      value: summarize(names),
      negated: negated.has("assignee"),
      onRemove: () => clearDimension("assignee"),
    });
  }
  if (deltaCreators.length > 0) {
    chips.push({
      key: "creator",
      icon: <UserPen className={CHIP_ICON_CLASS} />,
      label: t(($) => $.filters.section_creator),
      valueIcons: <AvatarStack actors={deltaCreators} />,
      value: summarize(deltaCreators.map(actorName)),
      negated: negated.has("creator"),
      onRemove: () => clearDimension("creator"),
    });
  }
  if (deltaProjects.length > 0 || deltaNoProject) {
    const projectById = new Map(projects.map((p) => [p.id, p]));
    const names = deltaProjects.map((id) => projectById.get(id)?.title);
    if (deltaNoProject) names.push(t(($) => $.filters.no_project));
    const emojis = deltaProjects
      .map((id) => projectById.get(id)?.icon)
      .filter((icon): icon is string => !!icon);
    chips.push({
      key: "project",
      icon: <FolderKanban className={CHIP_ICON_CLASS} />,
      label: t(($) => $.filters.section_project),
      valueIcons:
        emojis.length > 0 ? (
          <IconStack>
            {emojis.slice(0, 3).map((emoji, i) => (
              <span key={i} className="text-micro leading-none">{emoji}</span>
            ))}
          </IconStack>
        ) : undefined,
      value: summarize(names),
      negated: negated.has("project"),
      onRemove: () => clearDimension("project"),
    });
  }
  if (deltaProjectStatuses.length > 0) {
    chips.push({
      key: "projectStatus",
      icon: <CircleDashed className={CHIP_ICON_CLASS} />,
      label: t(($) => $.filters.section_project_status),
      valueIcons: (
        // PROJECT_STATUS_CONFIG carries Tailwind classes, not CSS colors, so
        // DotStack (inline styles) does not apply here.
        <IconStack>
          {deltaProjectStatuses.slice(0, 3).map((status) => (
            <span
              key={status}
              className={`size-2.5 rounded-full ${PROJECT_STATUS_CONFIG[status].dotColor}`}
            />
          ))}
        </IconStack>
      ),
      value: summarize(
        deltaProjectStatuses.map((status) => projectStatusLabels[status]),
      ),
      negated: negated.has("projectStatus"),
      onRemove: () => clearDimension("projectStatus"),
    });
  }
  if (deltaLabels.length > 0) {
    const labelById = new Map(labels.map((l) => [l.id, l]));
    chips.push({
      key: "label",
      icon: <Tag className={CHIP_ICON_CLASS} />,
      label: t(($) => $.filters.section_label),
      valueIcons: (
        <DotStack
          colors={deltaLabels
            .map((id) => labelById.get(id)?.color)
            .filter((c): c is string => !!c)}
        />
      ),
      value: summarize(deltaLabels.map((id) => labelById.get(id)?.name)),
      negated: negated.has("label"),
      onRemove: () => clearDimension("label"),
    });
  }
  if (deltaRelations.length > 0) {
    chips.push({
      key: "relation",
      icon: <CircleUser className={CHIP_ICON_CLASS} />,
      label: t(($) => $.filters.section_relation),
      value: summarize(deltaRelations.map((relation) => t(($) => $.filters[RELATION_LABEL_KEY[relation]]))),
      negated: negated.has("relation"),
      onRemove: () => clearDimension("relation"),
    });
  }
  if (deltaDueDates.length > 0) {
    chips.push({
      key: "dueDate",
      icon: <CalendarClock className={CHIP_ICON_CLASS} />,
      label: t(($) => $.filters.section_due_date),
      value: summarize(deltaDueDates.map((bucket) => t(($) => $.filters[DUE_DATE_LABEL_KEY[bucket]]))),
      negated: negated.has("dueDate"),
      onRemove: () => clearDimension("dueDate"),
    });
  }
  if (showAdvancedChip) {
    chips.push({
      key: "advanced",
      icon: <ListTree className={CHIP_ICON_CLASS} />,
      label: t(($) => $.filters.advanced_title),
      value: t(($) => $.filters.advanced_conditions, { count: advancedConditions }),
      onRemove: () => {
        const s = store.getState();
        if (baseline) s.resetFiltersTo(baseline.raw);
        else s.setAdvancedFilter(null);
      },
    });
  }
  for (const [propertyId, selected] of Object.entries(deltaProperties)) {
    if (selected.length === 0) continue;
    const definition = workspaceProperties.find((p) => p.id === propertyId);
    // A stale filter on an archived definition is stripped by the surface
    // controller before querying; hide its chip rather than render a ghost.
    if (!definition) continue;
    // Actor properties carry no config options — their values are member
    // references, so names come from the directory and the icons are avatars.
    const actorProperty = isActorPropertyType(definition.type);
    const actorValues = actorProperty ? actorFilterValues(selected) : [];
    const optionName = (member: PropertyFilterValue) =>
      propertyValueName(definition, member);

    const optionColors =
      definition.type === "checkbox" || actorProperty
        ? []
        : selected
            .map((id) => definition.config.options?.find((o) => o.id === id)?.color)
            .filter((c): c is string => !!c);
    chips.push({
      key: `property:${propertyId}`,
      icon: <Tag className={CHIP_ICON_CLASS} />,
      label: definition.name,
      valueIcons: actorValues.length > 0 ? (
        <AvatarStack actors={actorValues} />
      ) : optionColors.length > 0 ? (
        <DotStack colors={optionColors} />
      ) : undefined,
      value: summarize(selected.map(optionName)),
      onRemove: () => clearDimension(`property:${propertyId}`),
    });
  }
  if (showDateChip && dateFilter) {
    const fieldLabel =
      dateFilter.field === "created_at"
        ? t(($) => $.filters.date_field_created)
        : t(($) => $.filters.date_field_updated);
    const short = (dateOnly: string) => {
      const [, m, d] = dateOnly.split("-");
      return `${Number(m)}/${Number(d)}`;
    };
    chips.push({
      key: "date",
      icon: <CalendarDays className={CHIP_ICON_CLASS} />,
      label: fieldLabel,
      value:
        "preset" in dateFilter
          ? t(($) => $.filters[DATE_PRESET_LABEL_KEY[dateFilter.preset]])
          : dateFilter.from === dateFilter.to
            ? short(dateFilter.from)
            : `${short(dateFilter.from)} - ${short(dateFilter.to)}`,
      onRemove: () => onDateFilterChange?.(baseline?.date ?? null),
    });
  }

  const clearAll = () => {
    if (baseline) {
      // Back to exactly the view's own conditions, its date included.
      store.getState().resetFiltersTo(baseline.raw);
      return;
    }
    store.getState().clearFilters();
    onDateFilterChange?.(null);
  };

  return { chips, hasAny: chips.length > 0, clearAll };
}

export function ChipSpan({
  ref,
  chip,
  className,
  compact = false,
}: {
  ref?: Ref<HTMLSpanElement>;
  chip: FilterChip;
  className?: string;
  /** Icon and value only, for narrow columns; the field name moves to the
   *  hover title. */
  compact?: boolean;
}) {
  const { t } = useT("issues");
  const reduceMotion = useReducedMotion();
  const isPresent = useIsPresent();
  const removeLabel = t(($) => $.filters.chip_remove, { name: chip.label });
  const operator = chip.negated ? t(($) => $.filters.operator_is_not) : t(($) => $.filters.operator_is);
  return (
    // Keyed per dimension: the chip springs in once when its dimension first
    // gains a value; value changes inside it re-render in place without
    // re-entering, and removing a chip pops it out while siblings glide smoothly.
    <motion.span
      ref={ref}
      layout={reduceMotion ? false : "position"}
      inert={!isPresent || undefined}
      initial={reduceMotion ? false : { opacity: 0, scale: 0.92 }}
      animate={{ opacity: 1, scale: 1 }}
      exit={
        reduceMotion
          ? { opacity: 0, transition: { duration: 0 } }
          : {
              opacity: 0,
              scale: 0.92,
              transition: { duration: UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
            }
      }
      transition={reduceMotion ? { duration: 0 } : UI_SPRING_SNAPPY}
      title={compact ? `${chip.label} ${operator} ${chip.value}` : undefined}
      className={cn(
        "flex h-6 max-w-72 shrink-0 items-center gap-1.5 rounded-md bg-background pl-2 pr-1 text-caption shadow-surface",
        compact && "min-w-0 max-w-full shrink",
        className,
      )}
    >
      <span className="flex shrink-0 items-center gap-1 text-muted-foreground">
        {chip.icon}
        {!compact && <span>{chip.label}</span>}
      </span>
      <span className="flex min-w-0 items-center gap-1">
        {chip.negated && <FilterOperator negated />}
        {chip.valueIcons}
        <span className="truncate font-medium">{chip.value}</span>
      </span>
      <TooltipHint label={removeLabel}>
        <button
          type="button"
          aria-label={removeLabel}
          onClick={chip.onRemove}
          className="flex size-4 shrink-0 items-center justify-center rounded-sm text-muted-foreground hover:bg-accent hover:text-foreground"
        >
          <X className="size-3" />
        </button>
      </TooltipHint>
    </motion.span>
  );
}

/**
 * Horizontal strip of active-filter chips shown under the issues header row.
 * Renders nothing when no filter is active. Each chip clears exactly its own
 * dimension; the right-aligned Clear resets everything (including the date
 * filter, which lives outside the view store).
 */
export function FilterChipsBar({
  dateFilter = null,
  onDateFilterChange,
  onSave,
  saveLabel,
  viewBaseline,
}: {
  dateFilter?: IssueDateFilter | null;
  onDateFilterChange?: (filter: IssueDateFilter | null) => void;
  /** Shows the save/edit button. Hosts that support saved views pass this
   *  to open their dialog; surfaces without support omit it. */
  onSave?: () => void;
  /** Override for the trailing button label — "编辑"/"另存" in view mode. */
  saveLabel?: string;
  /** Open saved view: chips show only the user's additions on top of it. */
  viewBaseline?: IssueViewBaseline;
}) {
  const { t } = useT("issues");
  const reduceMotion = useReducedMotion();
  const { chips, hasAny, clearAll } = useFilterChips(dateFilter, onDateFilterChange, viewBaseline);

  return (
    <AnimatePresence initial={false}>
      {hasAny && (
        <FilterChipsBarSlot key="filter-chips-bar" reduceMotion={reduceMotion}>
          <div className="relative flex flex-wrap items-center gap-1.5 rounded-lg bg-muted/50 px-2 py-1.5">
            <AnimatePresence initial={false} mode="popLayout">
              {chips.map((chip) => (
                <ChipSpan key={chip.key} chip={chip} />
              ))}
            </AnimatePresence>
            <span className="ml-auto flex items-center gap-1.5">
              <Button
                variant="ghost"
                size="sm"
                onClick={clearAll}
                className="h-6 px-2 text-caption text-muted-foreground"
              >
                {t(($) => $.filters.chip_clear)}
              </Button>
              {onSave && (
                <Button
                  variant="outline"
                  size="sm"
                  onClick={onSave}
                  className="h-6 px-2 text-caption"
                >
                  {saveLabel ?? t(($) => $.filters.chip_save)}
                </Button>
              )}
            </span>
          </div>
        </FilterChipsBarSlot>
      )}
    </AnimatePresence>
  );
}

const FILTER_CHIPS_BAR_INITIAL = { opacity: 0, height: 0, marginBottom: 0 };
const FILTER_CHIPS_BAR_OPEN = {
  opacity: 1,
  height: "auto",
  marginBottom: 8,
  transition: { duration: UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
};
const FILTER_CHIPS_BAR_OPEN_INSTANT = {
  opacity: 1,
  height: "auto",
  marginBottom: 8,
  transition: { duration: 0 },
};
const FILTER_CHIPS_BAR_EXIT = {
  opacity: 0,
  height: 0,
  marginBottom: 0,
  transition: { duration: UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
};
const FILTER_CHIPS_BAR_EXIT_INSTANT = { opacity: 0, transition: { duration: 0 } };

function FilterChipsBarSlot({
  reduceMotion,
  children,
}: {
  reduceMotion: boolean;
  children: ReactNode;
}) {
  const { isPresent, clipping, markSettled } = usePresenceClip(reduceMotion);
  return (
    <motion.div
      inert={!isPresent}
      initial={reduceMotion ? false : FILTER_CHIPS_BAR_INITIAL}
      animate={reduceMotion ? FILTER_CHIPS_BAR_OPEN_INSTANT : FILTER_CHIPS_BAR_OPEN}
      exit={reduceMotion ? FILTER_CHIPS_BAR_EXIT_INSTANT : FILTER_CHIPS_BAR_EXIT}
      onAnimationComplete={(definition) => {
        if (definition === FILTER_CHIPS_BAR_OPEN) markSettled();
      }}
      className={cn(
        "flow-root mx-4 shrink-0",
        clipping && "overflow-hidden",
        !isPresent && "pointer-events-none",
      )}
    >
      {children}
    </motion.div>
  );
}
