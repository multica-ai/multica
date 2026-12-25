"use client";

import { User } from "@multica/ui/icons";
import { ActorAvatar } from "../../common/actor-avatar";
import { useT } from "../../i18n";
import type { ProjectLeadChoice } from "./project-lead-picker";

/**
 * The project lead inside a compact trigger, named as such: an avatar and a
 * name alone read as the Lead Agent, which is each person's own.
 */
export function ProjectLeadValue({ lead, name }: { lead: ProjectLeadChoice; name: string | null }) {
  const { t } = useT("projects");
  if (!lead) {
    return (
      <>
        <User className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
        <span className="truncate text-muted-foreground">{t(($) => $.lead.no_project_lead)}</span>
      </>
    );
  }
  return (
    <>
      <span className="shrink-0 text-muted-foreground">{t(($) => $.lead.label)}</span>
      <ActorAvatar actorType={lead.type} actorId={lead.id} size="xs" showStatusDot />
      <span className="max-w-[140px] truncate">{name}</span>
    </>
  );
}
