"use client";

import type { ReactNode } from "react";
import {
  closestCenter, DndContext, KeyboardSensor, pointerWithin, PointerSensor, useSensor, useSensors,
  type DragEndEvent,
} from "@dnd-kit/core";
import { restrictToVerticalAxis } from "@dnd-kit/modifiers";
import { arrayMove, SortableContext, sortableKeyboardCoordinates, verticalListSortingStrategy } from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import { toast } from "sonner";
import { useReducedMotion } from "@multica/core/appearance";
import { useMoveStageSibling } from "@multica/core/issues/mutations";
import type { Issue } from "@multica/core/types";
import { GripVertical } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { useHeldOrder, useSortableRow } from "../../layout/use-sortable-list";

function StageRow({ issue, reduceMotion, children }: {
  issue: Issue;
  reduceMotion: boolean;
  children: ReactNode;
}) {
  const { t } = useT("issues");
  const { attributes, listeners, setNodeRef, setActivatorNodeRef, transform, transition, isDragging } =
    useSortableRow(issue.id);
  return (
    <div
      ref={setNodeRef}
      style={{ transform: CSS.Translate.toString(transform), transition: reduceMotion ? undefined : transition }}
      className={cn("relative flex items-center", isDragging && "z-10 bg-card shadow-surface")}
    >
      <button
        type="button"
        ref={setActivatorNodeRef}
        {...attributes}
        {...listeners}
        aria-label={t(($) => $.stage.reorder, { identifier: issue.identifier })}
        className="ml-1 inline-flex size-6 shrink-0 touch-none cursor-grab items-center justify-center rounded-sm text-faint-foreground outline-none hover:text-foreground active:cursor-grabbing focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
      >
        <GripVertical aria-hidden="true" className="size-3.5" />
      </button>
      <div className="min-w-0 flex-1">{children}</div>
    </div>
  );
}

// Each stage owns its drop targets. A pointer released over another group
// cancels instead of snapping to the closest end of this group.
export function StageSiblingList({ parentId, items, children }: {
  parentId: string;
  items: Issue[];
  children: (issue: Issue) => ReactNode;
}) {
  const { t } = useT("issues");
  const move = useMoveStageSibling(parentId);
  const reduceMotion = useReducedMotion();
  const sensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 4 } }),
    useSensor(KeyboardSensor, { coordinateGetter: sortableKeyboardCoordinates }),
  );
  const { ids, hold } = useHeldOrder(items.map((item) => item.id));
  const byId = new Map(items.map((item) => [item.id, item]));
  function drop({ active, over }: DragEndEvent) {
    if (!over || move.isPending) return;
    const from = ids.indexOf(String(active.id));
    const to = ids.indexOf(String(over.id));
    if (from < 0 || to < 0 || from === to) return;
    const anchor = from < to ? { after_id: ids[to]! } : { before_id: ids[to]! };
    const order = arrayMove(ids, from, to);
    const write = move.mutateAsync({ id: ids[from]!, anchor, order }).catch(() => {
      toast.error(t(($) => $.page.move_failed));
    });
    hold(order, write);
  }
  return (
    <DndContext
      sensors={sensors}
      modifiers={[restrictToVerticalAxis]}
      collisionDetection={(args) => args.pointerCoordinates ? pointerWithin(args) : closestCenter(args)}
      onDragEnd={drop}
    >
      <SortableContext items={ids} strategy={verticalListSortingStrategy} disabled={move.isPending}>
        {ids.map((id) => {
          const issue = byId.get(id)!;
          return <StageRow key={id} issue={issue} reduceMotion={reduceMotion}>{children(issue)}</StageRow>;
        })}
      </SortableContext>
    </DndContext>
  );
}
