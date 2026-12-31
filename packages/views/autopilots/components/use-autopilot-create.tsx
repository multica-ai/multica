"use client";

import { useEffect, useState } from "react";
import { useNavigation } from "../../navigation";
import { useT } from "../../i18n";
import { AutopilotDialog } from "./autopilot-dialog";
import { AUTOPILOT_TEMPLATES, type AutopilotTemplate } from "./autopilot-templates";

/**
 * The list page's create dialog: opened by a button or a template, or by a
 * link carrying `?create` or `?template=<id>`, which is consumed once.
 */
export function useAutopilotCreate() {
  const navigation = useNavigation();
  const { t } = useT("autopilots");
  const [open, setOpen] = useState(false);
  const [template, setTemplate] = useState<AutopilotTemplate | null>(null);

  const openCreate = (next?: AutopilotTemplate) => {
    setTemplate(next ?? null);
    setOpen(true);
  };

  const createParam = navigation.searchParams.get("create");
  const templateParam = navigation.searchParams.get("template");
  useEffect(() => {
    if (createParam === null && templateParam === null) return;
    setTemplate(AUTOPILOT_TEMPLATES.find((tpl) => tpl.id === templateParam) ?? null);
    setOpen(true);
    const params = new URLSearchParams(navigation.searchParams);
    params.delete("create");
    params.delete("template");
    navigation.replace(`${navigation.pathname}${params.size ? `?${params}` : ""}${navigation.hash}`);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- consume the intent once per URL change
  }, [createParam, templateParam]);

  const dialog = open ? (
    <AutopilotDialog
      mode="create"
      open={open}
      onOpenChange={setOpen}
      initial={
        template
          ? {
              // Template title pulls from i18n so the user-visible default
              // matches their locale, while the prompt body stays raw EN
              // since it's injected directly into the agent task.
              title: t(($) => $.templates[template.id].title),
              description: template.prompt,
            }
          : undefined
      }
      initialSchedule={template ? template.schedule : undefined}
    />
  ) : null;

  return { openCreate, dialog };
}
