/**
 * Client-side fallback for redacting sensitive information in agent output.
 * The server performs primary redaction; this is a safety net for display.
 */

const patterns: { re: RegExp; replacement: string }[] = [
  // AWS access key IDs
  { re: /\bAKIA[0-9A-Z]{16}\b/g, replacement: "[REDACTED AWS KEY]" },
  // AWS secret access keys
  { re: /(?:aws_secret_access_key|secret_?access_?key)\s*[=:]\s*[A-Za-z0-9/+=]{40}/gi, replacement: "[REDACTED AWS SECRET]" },
  // PEM private keys
  { re: /-----BEGIN[A-Z\s]*PRIVATE KEY-----[\s\S]*?-----END[A-Z\s]*PRIVATE KEY-----/g, replacement: "[REDACTED PRIVATE KEY]" },
  // GitHub OAuth / classic tokens (ghp_/gho_/ghu_/ghs_/ghr_)
  { re: /\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9_]{36,255}\b/g, replacement: "[REDACTED GITHUB TOKEN]" },
  // GitHub fine-grained PATs (github_pat_…, recommended since 2022)
  { re: /\bgithub_pat_[A-Za-z0-9_]{20,255}\b/g, replacement: "[REDACTED GITHUB TOKEN]" },
  // Google API keys (AIza…, e.g. Gemini / Maps / Firebase)
  { re: /\bAIza[0-9A-Za-z_-]{35}([^0-9A-Za-z_-]|$)/g, replacement: "[REDACTED GOOGLE API KEY]$1" },
  // GitLab personal access tokens
  { re: /\bglpat-[A-Za-z0-9_-]{20,}\b/g, replacement: "[REDACTED GITLAB TOKEN]" },
  // Match the server's Multica token rule and preserve short JSON control escapes.
  { re: /(?:\b|(\\[bfnrt]))(?:mat|mul|mdt|mcn)_[0-9a-fA-F]{40}\b/g, replacement: "$1[REDACTED_MULTICA_TOKEN]" },
  // OpenAI / Anthropic API keys
  { re: /\bsk-[A-Za-z0-9_-]{20,}\b/g, replacement: "[REDACTED API KEY]" },
  // Slack tokens (bot/user plus config/refresh xoxe-)
  { re: /\bxox[bporase]-[A-Za-z0-9-]{10,}\b/g, replacement: "[REDACTED SLACK TOKEN]" },
  // Slack app-level tokens (xapp-), which the xox*- rule above does not cover
  { re: /\bxapp-[A-Za-z0-9-]{10,}\b/g, replacement: "[REDACTED SLACK TOKEN]" },
  // Stripe live secret / restricted keys (sk_live_ / rk_live_). The sk-
  // hyphen rule above does not match the underscore form. Publishable
  // pk_live_ keys are public and intentionally left unredacted.
  { re: /\b(?:sk|rk)_live_[0-9A-Za-z]{16,}\b/g, replacement: "[REDACTED STRIPE KEY]" },
  // JWT tokens
  { re: /\bey[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b/g, replacement: "[REDACTED JWT]" },
  // Bearer tokens
  { re: /\bBearer\s+(?:[A-Za-z0-9\-._~+/]|\\[_-])+=*/gi, replacement: "Bearer [REDACTED]" },
  // Connection strings with embedded passwords, with or without a user name, as
  // the server matches them. Keep the two halves of the password disjoint (up to
  // the first "/", then from it): overlapping, they backtrack for seconds on a
  // long line.
  { re: /(?:postgres(?:ql)?|mysql|mariadb|mongodb(?:\+srv)?|rediss?|amqps?):\/\/[^:/\s]*:(?:[^@/\s]+(?:\/[^@?#\s]*)?|\/[^@?#\s]*)@/gi, replacement: "[REDACTED CONNECTION STRING]@" },
  // npm access tokens (npm_ + 36 letters and digits). npm_* environment
  // variable names such as npm_config_registry are left alone. Runs after the
  // connection-string rule and keeps short JSON control escapes, as the server does.
  // The placeholder has no spaces so a token glued inside an assigned value
  // stays covered as one value by the credential-assignment rule below.
  { re: /(?:\b|(\\[bfnrt]))npm_[0-9A-Za-z]{36}\b/g, replacement: "$1[REDACTED_NPM_TOKEN]" },
  // Hugging Face user access tokens (hf_ + 34 letters, or 40 for some token
  // types). Runs after the connection-string rule and keeps short JSON control
  // escapes, as the server does.
  { re: /(?:\b|(\\[bfnrt]))hf_(?:[A-Za-z0-9]{34}|[A-Za-z0-9]{40})\b/g, replacement: "$1[REDACTED_HUGGING_FACE_TOKEN]" },
  // xAI API keys (xai- + 80 letters, digits and underscores). Runs after the
  // connection-string rule and keeps short JSON control escapes, as the server
  // does.
  { re: /(?:\b|(\\[bfnrt]))xai-[0-9A-Za-z_]{80}\b/g, replacement: "$1[REDACTED_XAI_API_KEY]" },
  // DigitalOcean personal access, OAuth access and OAuth refresh tokens
  // (dop_v1_ / doo_v1_ / dor_v1_ + 64 lowercase hex characters). Runs after the
  // connection-string rule and keeps short JSON control escapes, as the server
  // does.
  { re: /(?:\b|(\\[bfnrt]))do[por]_v1_[0-9a-f]{64}\b/g, replacement: "$1[REDACTED_DIGITALOCEAN_TOKEN]" },
  // Shopify access tokens (shpat_ / shpca_ / shppa_ / shpua_), refresh tokens
  // (shprt_) and shared secrets (shpss_), each followed by 32 hex characters.
  // Runs after the connection-string rule and keeps short JSON control escapes,
  // as the server does.
  { re: /(?:\b|(\\[bfnrt]))shp(?:at|ca|pa|ua|rt|ss)_[0-9a-fA-F]{32}\b/g, replacement: "$1[REDACTED_SHOPIFY_TOKEN]" },
  // Google OAuth 2.0 access tokens (ya29. + at least 20 URL-safe characters,
  // allowing internal dots and Markdown-escaped underscores/hyphens). Runs after the
  // connection-string rule and keeps short JSON control escapes, as the server does.
  { re: /(?:\b|(\\[bfnrt]))ya29\.(?:[0-9A-Za-z_-]|\\[_-])(?:[0-9A-Za-z._-]|\\[_-]){18,}(?:[0-9A-Za-z_-]|\\[_-])/g, replacement: "$1[REDACTED_GOOGLE_OAUTH_TOKEN]" },
  // Telegram bot tokens (8 to 10 digit bot id, ":", 35 character secret
  // starting with A). Keeps a word-initial "bot" from the Bot API URL path
  // (/bot<token>/getMe) and short JSON control escapes, and ends zero-width so
  // a secret ending in "-" is caught without taking the escape a following
  // token needs, as the server does.
  { re: /(?:\b|(\\[bfnrt]))(bot)?[0-9]{8,10}:A[0-9A-Za-z_-]{33}(?:[0-9A-Za-z_]\b|-\B)/g, replacement: "$1$2[REDACTED_TELEGRAM_BOT_TOKEN]" },
];

// Apply after specific rules and recognize complete markers from the server.
// Keep this in sync with server/pkg/redact/redact.go. Names match in any case;
// markers only in their exact form. RegExp has no scoped case-insensitivity,
// so the name keywords get per-letter classes instead of the `i` flag.
const anyCase = (s: string) => s.replace(/[A-Z]/g, (c) => `[${c}${c.toLowerCase()}]`);
const credentialAssignment = new RegExp(
  String.raw`(\b[A-Za-z0-9_]*(?:${anyCase("API_KEY|API_SECRET|SECRET_KEY|SECRET|ACCESS_TOKEN|AUTH_TOKEN|PRIVATE_KEY|DATABASE_URL|DB_PASSWORD|DB_URL|REDIS_URL|PASSWORD|TOKEN")})\s*[=:]\s*)` +
    String.raw`(?:(["']?)(\[REDACTED(?: (?:API KEY|AWS KEY|AWS SECRET|BASE64 SECRET|CONNECTION STRING|CREDENTIAL|DEPTH LIMIT|GITHUB TOKEN|GITLAB TOKEN|GOOGLE API KEY|JWT|PRIVATE KEY|SLACK TOKEN|STRIPE KEY|URL CREDENTIALS)|_MULTICA_TOKEN|_HUGGING_FACE_TOKEN|_NPM_TOKEN|_XAI_API_KEY|_DIGITALOCEAN_TOKEN|_SHOPIFY_TOKEN|_GOOGLE_OAUTH_TOKEN|_TELEGRAM_BOT_TOKEN)?\])(\S*)|\S+)`,
  "g",
);

export function redactSecrets(text: string): string {
  let result = text;
  for (const { re, replacement } of patterns) {
    result = result.replace(re, replacement);
  }
  return result.replace(credentialAssignment, (match, assignment, quote, marker, suffix) =>
    !quote && marker && !suffix ? match : assignment + "[REDACTED CREDENTIAL]",
  );
}
