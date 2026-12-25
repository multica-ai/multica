import type { Project } from "@multica/core/types";
import { useModalStore } from "@multica/core/modals";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { ProjectIcon } from "./project-icon";

// Only mounted in the member workbench. Guests use the read-only detail page.
export function ProjectTitleButton({ project, compact = false }: { project: Project; compact?: boolean }) {
  const { t } = useT("projects");
  const label = t(($) => $.detail.edit_identity);
  return (
    <TooltipHint label={label} side="bottom">
      <button
        type="button"
        aria-label={`${project.title} · ${label}`}
        aria-haspopup="dialog"
        className={cn(
          "-mx-1.5 flex min-w-0 cursor-pointer items-center gap-2 rounded-md px-1.5 text-left hover:bg-surface-hover focus-visible:bg-surface-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
          compact ? "h-7 text-label font-medium" : "text-title font-semibold tracking-tight",
        )}
        onClick={(event) => useModalStore.getState().open("project-rename", {
          projectId: project.id,
          title: project.title,
          icon: project.icon,
          openPicker: event.target instanceof Element && !!event.target.closest("[data-project-icon]"),
        })}
      >
        <span data-project-icon="" className="inline-flex shrink-0 text-muted-foreground">
          <ProjectIcon project={project} size={compact ? "md" : "lg"} />
        </span>
        <span className={compact ? "truncate" : "min-w-0 [overflow-wrap:anywhere]"}>{project.title}</span>
      </button>
    </TooltipHint>
  );
}
