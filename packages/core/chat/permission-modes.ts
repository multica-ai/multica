/**
 * Session permission modes shared by the chat composer's shield picker and the
 * server (`protocol.ChatPermissionMode*`). Empty/absent means the agent
 * default: the daemon keeps its historical autonomous behavior.
 */
export const CHAT_PERMISSION_MODES = [
  "default",
  "accept_edits",
  "plan",
  "bypass_permissions",
] as const;

export type ChatPermissionMode = (typeof CHAT_PERMISSION_MODES)[number];

export function isChatPermissionMode(value: string): value is ChatPermissionMode {
  return (CHAT_PERMISSION_MODES as readonly string[]).includes(value);
}

/**
 * Coarse static map of which runtime providers can honour a session
 * permission mode at all:
 *
 * - `claude` / `codebuddy` take `--permission-mode` natively;
 * - `opencode` negotiates it over ACP (`session/set_mode`) when the session
 *   advertises modes — best-effort, a mismatched mode leaves the session on
 *   its own and never blocks the turn.
 *
 * Everything else (hermes, codex, grok, traecli, qoder, …) keeps the daemon's
 * auto-approval behavior regardless of the stored mode, so the picker renders
 * disabled for them instead of accepting a value that would not be honoured —
 * the same posture the model catalog's `supported=false` flag takes.
 */
const PERMISSION_MODE_PROVIDERS = new Set(["claude", "codebuddy", "opencode"]);

export function chatPermissionModeSupported(
  provider: string | null | undefined,
): boolean {
  return PERMISSION_MODE_PROVIDERS.has((provider ?? "").trim().toLowerCase());
}

/**
 * Approximate provider context windows used by the composer's context-usage
 * ring. The server reports the session's context footprint in input-side
 * tokens (max of input+cache_read+cache_write per request); the denominator
 * here is the best known window for the provider. A model-dependent runtime
 * (`opencode`) and unknown providers fall back to the common 200k tier —
 * the ring is advisory, and the tooltip states the window it assumed rather
 * than baking a per-model guess that would drift from upstream CLIs.
 */
export const DEFAULT_CONTEXT_WINDOW_TOKENS = 200_000;

const CONTEXT_WINDOW_BY_PROVIDER: Record<string, number> = {
  claude: 200_000,
  codebuddy: 200_000,
  opencode: 200_000,
  codex: 272_000,
  grok: 256_000,
};

export function contextWindowForProvider(
  provider: string | null | undefined,
): number {
  return (
    CONTEXT_WINDOW_BY_PROVIDER[(provider ?? "").trim().toLowerCase()] ??
    DEFAULT_CONTEXT_WINDOW_TOKENS
  );
}
