"use client";

import type { Project } from "@multica/core/types";
import { ObjectPanelSection } from "../../layout/object-page";
import { useT } from "../../i18n";
import { ProjectActivityFeed } from "./project-activity";

const ACTIVITY_DIGEST = 5;

/**
 * The panel section under Properties, the same on every tab: what just changed.
 */
export function ProjectInsights({
  project,
  onShowActivity,
}: {
  project: Project;
  onShowActivity: () => void;
}) {
  const { t } = useT("projects");

  return (
    <div className="space-y-5" data-testid="project-insights">
      <ObjectPanelSection
        title={t(($) => $.detail.section_activity)}
        action={
          <button
            type="button"
            className="rounded-md px-1.5 py-0.5 text-caption text-muted-foreground transition-colors hover:bg-accent/70 hover:text-foreground"
            onClick={onShowActivity}
          >
            {t(($) => $.detail.activity.view_all)}
          </button>
        }
      >
        <ProjectActivityFeed projectId={project.id} limit={ACTIVITY_DIGEST} dense />
      </ObjectPanelSection>
    </div>
  );
}
