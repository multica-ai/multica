/**
 * Client-side fallback for redacting sensitive information in agent output.
 * The server performs primary redaction; this is a safety net for display.
 */

const patterns: { re: RegExp; replacement: string }[] = [
  // AWS access key IDs
  { re: /\bAKIA[0-9A-Z]{16}\b/g, replacement: "[REDACTED AWS KEY]" },
  // AWS secret access keys
  { re: /((?:aws_secret_access_key|secret_?access_?key)(?:\\*["'])?[ \t\n\r\f]*[=:][ \t\n\r\f]*(?:\\*["'])?)[A-Za-z0-9/+=]{40,}/gi, replacement: "$1[REDACTED AWS SECRET]" },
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
];

// Apply after specific rules and recognize complete markers from the server.
// Keep this in sync with server/pkg/redact/redact.go. Names match in any case;
// markers only in their exact form. Whitespace is spelled out because JS `\s`
// also matches \v, NBSP and other Unicode spaces that isWhitespace and Go do not.
const credentialAssignment =
  /\b[A-Za-z0-9_]*(?:API_KEY|API_SECRET|SECRET_KEY|SECRET_ACCESS_KEY|SECRET|ACCESS_TOKEN|AUTH_TOKEN|PRIVATE_KEY|DATABASE_URL|DB_PASSWORD|DB_URL|REDIS_URL|PASSWORD|TOKEN)[ \t\n\r\f]*[=:][ \t\n\r\f]*/gi;
const markerSource =
  String.raw`\[REDACTED(?: (?:API KEY|AWS KEY|AWS SECRET|BASE64 SECRET|CONNECTION STRING|CREDENTIAL|DEPTH LIMIT|GITHUB TOKEN|GITLAB TOKEN|GOOGLE API KEY|JWT|PRIVATE KEY|SLACK TOKEN|STRIPE KEY|URL CREDENTIALS)|_MULTICA_TOKEN|_HUGGING_FACE_TOKEN|_NPM_TOKEN|_XAI_API_KEY|_DIGITALOCEAN_TOKEN|_SHOPIFY_TOKEN|_GOOGLE_OAUTH_TOKEN)?\]`;
const markerAt = new RegExp(markerSource, "y");
const exactMarker = new RegExp(`^${markerSource}$`);

function isWhitespace(c: number): boolean {
  return c === 0x20 || c === 0x09 || c === 0x0a || c === 0x0d || c === 0x0c;
}

// Backslash count belonging to a quote at its own JSON escaping depth:
// 0 for `"`, 1 for `\"`, 3 for `\\\"`, 5 (0b0101) -> 1 for `\\\\\"`.
function quoteEscapeBS(bs: number): number {
  let d = 0;
  while (d < 4 && ((bs >> d) & 1) === 1) d++;
  return (1 << d) - 1;
}

// Mirrors quoteEndsValue in server/pkg/redact/redact.go.
function quoteEndsValue(text: string, start: number, quote: string, bs: number): boolean {
  let i = start;
  while (text[i] === "]" || text[i] === "}") i++;
  const comma = text[i] === ",";
  if (comma) i++;
  if (i === text.length || isWhitespace(text.charCodeAt(i))) return true;
  let j = i;
  while (text[j] === "\\") j++;
  if (text[j] !== quote) return false;
  // Same depth opens the next item; a valid shallower depth closes an enclosing string cleanly.
  if (comma) return j - i === bs;
  return j - i < bs && j - i === quoteEscapeBS(j - i) && quoteEndsValue(text, j + 1, quote, j - i);
}

function assignmentValueEnd(text: string, start: number, quote: string, openBS: number): number {
  for (let i = start; i < text.length; ) {
    const ch = text[i];
    if (isWhitespace(text.charCodeAt(i))) return i;
    if (ch === "[") {
      markerAt.lastIndex = i;
      const m = markerAt.exec(text);
      if (m) {
        i += m[0].length;
        continue;
      }
    }
    if (quote && (ch === quote || ch === "\\")) {
      let j = i;
      while (j < text.length && text[j] === "\\") j++;
      if (j < text.length && text[j] === quote) {
        const unit = 2 * (openBS + 1);
        const rem = (j - i) % unit;
        if (rem !== unit - 1) {
          const closeBS = quoteEscapeBS(rem);
          if (quoteEndsValue(text, j + 1, quote, closeBS)) {
            return j - closeBS;
          }
          // Value continued past its closing quote; only a strictly enclosing quote can still end it.
          if (closeBS === 0) quote = "";
          openBS = closeBS >> 1;
        }
        i = j + 1;
        continue;
      }
      if (j > i) {
        i = j;
        continue;
      }
    }
    i++;
  }
  return text.length;
}

function maskAssignments(text: string): string {
  let out = "";
  let pos = 0;
  while (pos < text.length) {
    credentialAssignment.lastIndex = pos;
    const match = credentialAssignment.exec(text);
    if (!match) break;
    const nameStart = match.index;
    const valStart = nameStart + match[0].length;
    let quote = "";
    let openBS = 0;
    const prev = nameStart > 0 ? text[nameStart - 1] : undefined;
    if (prev === '"' || prev === "'") {
      quote = prev;
      let bs = 0;
      for (let j = nameStart - 2; j >= 0 && text[j] === "\\"; j--) bs++;
      openBS = quoteEscapeBS(bs);
    }
    const valEnd = assignmentValueEnd(text, valStart, quote, openBS);
    const val = text.slice(valStart, valEnd);
    out += text.slice(pos, valStart) + (val === "" || exactMarker.test(val) ? val : "[REDACTED CREDENTIAL]");
    pos = valEnd;
  }
  return pos === 0 ? text : out + text.slice(pos);
}

export function redactSecrets(text: string): string {
  let result = text;
  for (const { re, replacement } of patterns) {
    result = result.replace(re, replacement);
  }
  return maskAssignments(result);
}
