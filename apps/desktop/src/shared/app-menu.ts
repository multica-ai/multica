export const APP_MENU_COMMAND_CHANNEL = "app-menu:command";

export const APP_MENU_COMMANDS = [
  "new-tab",
  "reopen-closed-tab",
  "new-issue",
  "new-chat",
  "open-command-palette",
  "find-in-page",
  "toggle-sidebar",
  "toggle-right-sidebar",
  "toggle-chat",
  "go-back",
  "go-forward",
  "go-inbox",
  "go-my-issues",
  "go-issues",
  "go-projects",
  "go-workflows",
  "go-agents",
  "go-runtimes",
  "open-daemon-panel",
  "open-daemon-logs",
  "open-updates-settings",
] as const;

export type AppMenuCommand = (typeof APP_MENU_COMMANDS)[number];

const appMenuCommandSet = new Set<string>(APP_MENU_COMMANDS);

export function parseAppMenuCommand(value: unknown): AppMenuCommand | null {
  return typeof value === "string" && appMenuCommandSet.has(value)
    ? (value as AppMenuCommand)
    : null;
}
