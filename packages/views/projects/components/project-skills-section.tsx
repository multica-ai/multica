"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { AnimatePresence, motion } from "motion/react";
import { toast } from "sonner";
import { useReducedMotion } from "@multica/core/appearance";
import { useWorkspaceId } from "@multica/core/hooks";
import { projectSkillsOptions, useSetProjectSkill } from "@multica/core/projects";
import { skillListOptions } from "@multica/core/workspace/queries";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { Plus, X } from "@multica/ui/icons";
import { UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { useT } from "../../i18n";
import { PickerEmpty, PickerItem, PropertyPicker } from "../../issues/components/pickers/property-picker";
import { ObjectSection, ObjectSectionAction, ObjectSectionCard, ObjectSectionEmpty } from "../../layout/object-page";
import { SkillRestrictedMarker } from "../../skills/components/skill-restricted-marker";
import { SkillIcon } from "../../skills/lib/skill-icon";

export function ProjectSkillsSection({
  projectId,
  archived,
  defaultOpen = true,
}: {
  projectId: string;
  archived: boolean;
  defaultOpen?: boolean;
}) {
  const { t } = useT("projects");
  const { t: common } = useT("common");
  const wsId = useWorkspaceId();
  const reduced = useReducedMotion();
  const { data, isError } = useQuery(projectSkillsOptions(wsId, projectId));
  const mutation = useSetProjectSkill(wsId, projectId);
  const [open, setOpen] = useState(false);
  const [search, setSearch] = useState("");
  const canEdit = data?.can_manage && !archived;
  const catalog = useQuery({ ...skillListOptions(wsId), enabled: !!canEdit && open });

  if (isError) return <ObjectSectionEmpty icon={SkillIcon} description={t(($) => $.skills.load_failed)} />;
  if (!data) return null;

  // Skip measuring the animated height entirely for reduced motion.
  const rowMotion = reduced ? {} : {
    initial: { opacity: 0, height: 0 },
    animate: { opacity: 1, height: "auto" },
    exit: { opacity: 0, height: 0 },
    transition: { duration: UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
  };
  const bound = new Set(data.skills.map((skill) => skill.id));
  const query = search.trim().toLowerCase();
  const choices = catalog.data?.filter((skill) =>
    !bound.has(skill.id) && [skill.name, skill.description].some((text) => text.toLowerCase().includes(query)),
  );
  const save = (id: string, attached: boolean) => {
    if (attached) setOpen(false);
    void mutation.mutateAsync({ id, attached }).catch(() => toast.error(t(($) => $.skills.save_failed)));
  };

  return (
    <ObjectSection
      collapsible
      defaultOpen={defaultOpen}
      title={t(($) => $.skills.title)}
      count={data.skills.length || undefined}
      action={canEdit && (
        <PropertyPicker
          open={open}
          onOpenChange={setOpen}
          trigger={t(($) => $.skills.add)}
          triggerRender={<ObjectSectionAction icon={Plus} disabled={mutation.isPending} />}
          width="w-72"
          searchable
          onSearchChange={setSearch}
        >
          {catalog.isLoading || catalog.isError ? (
            <div className="px-3 py-2 text-caption text-muted-foreground">
              {catalog.isError ? t(($) => $.skills.load_failed) : common(($) => $.loading)}
            </div>
          ) : !choices?.length ? <PickerEmpty /> : choices.map((skill) => (
            <PickerItem
              key={skill.id}
              selected={false}
              disabled={mutation.isPending}
              onClick={() => save(skill.id, true)}
              tooltip={skill.description}
            >
              <SkillIcon className="size-4 shrink-0 text-muted-foreground" />
              <span className="truncate">{skill.name}</span>
              <SkillRestrictedMarker skill={skill} />
            </PickerItem>
          ))}
        </PropertyPicker>
      )}
    >
      <ObjectSectionCard>
        <AnimatePresence initial={false}>
          {data.skills.length === 0 && (
            <motion.div key="empty" className="overflow-hidden" {...rowMotion}>
              <ObjectSectionEmpty icon={SkillIcon} className="border-0" description={t(($) => $.skills.empty)} />
            </motion.div>
          )}
          {data.skills.map((skill) => (
            <motion.div key={skill.id} className="overflow-hidden" {...rowMotion}>
              <div className="flex items-center gap-3 px-3 py-2">
                <SkillIcon className="size-4 shrink-0 text-muted-foreground" />
                <div className="min-w-0 flex-1">
                  <div className="truncate text-body font-medium">{skill.name}</div>
                  {skill.description && <div className="truncate text-caption text-muted-foreground">{skill.description}</div>}
                </div>
                {canEdit && (
                  <IconButton
                    label={t(($) => $.skills.remove, { name: skill.name })}
                    size="icon-xs"
                    className="text-muted-foreground"
                    disabled={mutation.isPending}
                    onClick={() => save(skill.id, false)}
                  >
                    <X />
                  </IconButton>
                )}
              </div>
            </motion.div>
          ))}
        </AnimatePresence>
      </ObjectSectionCard>
    </ObjectSection>
  );
}
