import { providerDisplayName } from "@multica/core/runtimes";

/**
 * The tools setup can walk somebody through installing. Any other runtime that
 * is already on the computer is offered as well. Commands are the vendors' own.
 */
export interface SetupTool {
  provider: string;
  name: string;
  /** Whose subscription it runs on. */
  plan: string;
  install: { unix: string; windows: string };
  signIn: string;
}

export const SETUP_TOOLS: readonly SetupTool[] = [
  {
    provider: "claude",
    name: "Claude Code",
    plan: "Claude",
    install: {
      unix: "curl -fsSL https://claude.ai/install.sh | bash",
      windows: "irm https://claude.ai/install.ps1 | iex",
    },
    signIn: "claude",
  },
  {
    provider: "codex",
    name: "Codex",
    plan: "ChatGPT",
    install: { unix: "npm i -g @openai/codex", windows: "npm i -g @openai/codex" },
    signIn: "codex login",
  },
  {
    provider: "cursor",
    name: "Cursor",
    plan: "Cursor",
    install: {
      unix: "curl https://cursor.com/install -fsS | bash",
      windows: "irm 'https://cursor.com/install?win32=true' | iex",
    },
    signIn: "cursor-agent login",
  },
];

export const setupTool = (provider: string) => SETUP_TOOLS.find((tool) => tool.provider === provider);

/** The name of the tool itself, which its vendor may also use for something else. */
export const toolName = (provider: string) => setupTool(provider)?.name ?? providerDisplayName(provider);

export function installCommand(tool: SetupTool): string {
  const windows = typeof navigator !== "undefined" && /win/i.test(navigator.platform);
  return windows ? tool.install.windows : tool.install.unix;
}
