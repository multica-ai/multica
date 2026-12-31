import { Check } from "@multica/ui/icons";
import type { Project } from "@multica/core/types";
import type { MenuPrimitives } from "../../common/menu-primitives";
import { useProjectChoices } from "../use-project-choices";
import { ProjectIcon } from "./project-icon";

export function ProjectMenuItems({
  Item,
  projects,
  current,
  onSelect,
  empty,
}: {
  Item: MenuPrimitives["Item"];
  projects: Project[];
  current: string | null | undefined;
  onSelect: (id: string) => void;
  empty?: string;
}) {
  const { choices, recordProject } = useProjectChoices(projects, current);
  if (!choices.length && empty) {
    return <div className="px-2 py-1.5 text-caption text-muted-foreground">{empty}</div>;
  }
  return choices.map((project) => (
    <Item
      key={project.id}
      onClick={() => {
        recordProject(project.id);
        onSelect(project.id);
      }}
    >
      <ProjectIcon project={project} />
      <span className="min-w-0 max-w-56 truncate">{project.title}</span>
      {current === project.id && <Check className="ml-auto size-3.5 text-muted-foreground" />}
    </Item>
  ));
}
