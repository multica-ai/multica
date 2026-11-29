import type { TelegramMenuConfig } from "../types/telegram";

export type MenuError = "required" | "command" | "duplicate" | "limit" | "count";
export function telegramMenuErrors(
  menu: TelegramMenuConfig,
): Record<string, MenuError> {
  const errors: Record<string, MenuError> = {};
  const bytes = (s: string) => new TextEncoder().encode(s).length;
  const field = (path: string, value: string, max: number) => {
    if (!value.trim()) errors[path] = "required";
    else if (bytes(value) > max) errors[path] = "limit";
  };
  field("root_text", menu.root_text, 512);
  field("back_text", menu.back_text, 64);
  if (!menu.pages.length || menu.pages.length > 32) errors.pages = "count";
  const commands = new Set<string>();
  menu.pages.forEach((page, i) => {
    const path = `pages.${i}`;
    if (
      !/^[a-z0-9_]{1,24}$/.test(page.command) ||
      ["root", "new", "clear", "issue"].includes(page.command)
    )
      errors[`${path}.command`] = "command";
    else if (commands.has(page.command))
      errors[`${path}.command`] = "duplicate";
    commands.add(page.command);
    if (!page.title.trim()) errors[`${path}.title`] = "required";
    else if ([...page.title].length > 128) errors[`${path}.title`] = "limit";
    if (!page.actions.length || page.actions.length > 32)
      errors[`${path}.actions`] = "count";
    const ids = new Set<string>();
    page.actions.forEach((action, j) => {
      const prefix = `${path}.actions.${j}`;
      if (!/^[a-z0-9_]{1,24}$/.test(action.id))
        errors[`${prefix}.id`] = "command";
      else if (ids.has(action.id)) errors[`${prefix}.id`] = "duplicate";
      ids.add(action.id);
      field(`${prefix}.label`, action.label, 64);
      field(`${prefix}.request`, action.request, 4096);
    });
  });
  return errors;
}
