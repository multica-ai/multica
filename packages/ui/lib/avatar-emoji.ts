const AVATAR_EMOJI_PREFIX = "emoji:";

/**
 * One-click choices in the avatar picker, eight per row. Includes the
 * original agent defaults so existing emoji can still be selected.
 */
export const AVATAR_EMOJI_SUGGESTIONS = [
  "🐙", "🦊", "🦉", "🐝", "🐼", "🐸", "🐯", "🦁",
  "🐨", "🐵", "🐧", "🐳", "🦋", "🌞", "🌙", "⭐",
  "🔥", "⚡", "🍀", "🌈", "🚀", "🤖", "👾", "🧠",
];

export function parseAvatarEmoji(value?: string | null): string | null {
  if (!value?.startsWith(AVATAR_EMOJI_PREFIX)) return null;

  const emoji = value.slice(AVATAR_EMOJI_PREFIX.length).trim();
  return emoji || null;
}

/**
 * Builds the value to persist in `avatar_url` for an emoji avatar. The prefix
 * stays private to this module so the marker format has one owner on the
 * client, matching `agentEmojiAvatarPrefix` on the server.
 */
export function formatAvatarEmoji(emoji: string): string {
  return AVATAR_EMOJI_PREFIX + emoji.trim();
}
