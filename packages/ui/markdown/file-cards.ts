import { fromMarkdown } from 'mdast-util-from-markdown'
import type { Nodes } from 'mdast'

/**
 * File card preprocessing for markdown content.
 *
 * Converts file-card syntax into HTML divs that can be rendered by
 * react-markdown with a custom `div` component.
 *
 * Two syntaxes are supported:
 * 1. `!file[name](url)` — new unambiguous syntax (no hostname check needed)
 * 2. `[name](cdnUrl)` — legacy syntax, matched by CDN hostname on own line
 *
 * Output: `<div data-type="fileCard" data-href="url" data-filename="name"></div>`
 *
 * All functions are pure — no global state, no imports from core/ or views/.
 */

const IMAGE_EXTS = /\.(png|jpe?g|gif|webp|svg|ico|bmp|tiff?)$/i

// Keep in sync with UUID_RE in packages/core/types/attachment-url.ts.
const ATTACHMENT_UUID_SOURCE =
  '[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}'
const ATTACHMENT_DOWNLOAD_URL_SOURCE = `/api/attachments/${ATTACHMENT_UUID_SOURCE}/download`
const ATTACHMENT_DOWNLOAD_URL_RE = new RegExp(
  `^${ATTACHMENT_DOWNLOAD_URL_SOURCE}$`,
)

/**
 * URL alternation accepted inside `!file[name](url)` markdown.
 *
 * Restricted to:
 * - `/uploads/...` site-relative paths (LocalStorage backend with no LOCAL_UPLOAD_BASE_URL)
 * - `/api/attachments/<UUID>/download` site-relative attachment downloads
 * - `http(s)://...` absolute URLs (S3 / CloudFront / hosted)
 *
 * Anything else — `javascript:`, `data:`, protocol-relative `//host/x`, other
 * APIs `/api/…`, path-traversal `/../…` — is rejected so a stored file-card
 * cannot be turned into an out-of-band navigation.
 */
export const FILE_CARD_URL_PATTERN = new RegExp(
  `/uploads/[^)]*|https?:\\/\\/[^)]+|${ATTACHMENT_DOWNLOAD_URL_SOURCE}`,
)

/** Prefix test applied by renderers to validate `data-href` before opening it. */
export function isAllowedFileCardHref(href: string): boolean {
  return (
    /^(https?:\/\/|\/uploads\/)/i.test(href) ||
    ATTACHMENT_DOWNLOAD_URL_RE.test(href)
  )
}

/**
 * New syntax: !file[name](url) — unambiguous, no hostname matching needed.
 * Backslash is excluded from the label char class so "\x" runs can only be
 * consumed by \\. — overlapping alternatives backtrack in 2^n ways (ReDoS,
 * GitHub #4881). This runs on every comment/description render.
 */
const NEW_FILE_CARD_RE = new RegExp(
  `^!file\\[((?:\\\\.|[^\\]\\\\])*)\\]\\((${FILE_CARD_URL_PATTERN.source})\\)$`,
)

/** Legacy syntax: [name](cdnUrl) on its own line — matched by CDN hostname. */
const FILE_LINK_LINE = /^\[([^\]]+)\]\((https?:\/\/[^)]+)\)$/

function escapeAttr(s: string): string {
  return s.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;')
}

function toFileCardHtml(filename: string, url: string): string {
  return `<div data-type="fileCard" data-href="${escapeAttr(url)}" data-filename="${escapeAttr(filename)}"></div>`
}

/**
 * Check if a URL points to our upload CDN.
 *
 * Uses exact hostname match against `cdnDomain` (e.g. "multica-static.copilothub.ai"),
 * and also matches any `.amazonaws.com` subdomain as a fallback for direct S3 URLs.
 */
export function isCdnUrl(url: string, cdnDomain: string): boolean {
  try {
    const u = new URL(url)
    return u.hostname === cdnDomain || u.hostname.endsWith('.amazonaws.com')
  } catch {
    return false
  }
}

/**
 * Check if a CDN URL is a non-image file that should render as a file card.
 * Image URLs (png, jpg, etc.) are excluded — they render as inline images.
 */
export function isFileCardUrl(url: string, cdnDomain: string): boolean {
  try {
    return isCdnUrl(url, cdnDomain) && !IMAGE_EXTS.test(new URL(url).pathname)
  } catch {
    return false
  }
}

// Keep 1-3 spaces of list continuation indent; 4+ spaces stay flush so they aren't parsed as indented code.
const LIST_INDENT_RE = /^( {1,3})(?=\S)/

function findFencedCodeRanges(markdown: string): Array<{ start: number; end: number }> {
  const ranges: Array<{ start: number; end: number }> = []
  const pending: Nodes[] = [fromMarkdown(markdown)]
  while (pending.length > 0) {
    const node = pending.pop()!
    if (node.type === 'code') {
      const start = node.position?.start.offset
      const end = node.position?.end.offset
      // Only skip fenced blocks; 4-space indented file cards still convert.
      if (start !== undefined && end !== undefined && /^ {0,3}(?:`{3}|~{3})/.test(markdown.slice(start))) {
        ranges.push({ start, end })
      }
    } else if ('children' in node) {
      for (let i = node.children.length - 1; i >= 0; i--) pending.push(node.children[i]!)
    }
  }
  return ranges
}

/**
 * Preprocess markdown to convert file-card syntax into HTML divs.
 *
 * Handles both `!file[name](url)` (new syntax) and legacy `[name](cdnUrl)`
 * lines. Only standalone lines are matched — inline links are left untouched.
 *
 * @param markdown  Raw markdown string
 * @param cdnDomain CDN hostname for legacy link detection (e.g. "multica-static.copilothub.ai")
 */
export function preprocessFileCards(markdown: string, cdnDomain: string): string {
  if (!markdown || (!markdown.includes('!file[') && !markdown.includes('](http'))) {
    return markdown
  }

  const lines = markdown.split('\n')
  let fencedRanges: Array<{ start: number; end: number }> | null = null
  let rangeIdx = 0
  let offset = 0
  let changed = false

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]!
    const lineStart = offset
    offset += line.length + 1
    const trimmed = line.trim()

    let html: string | null = null
    // New syntax: !file[name](url) — always a file card, no hostname check needed.
    const newMatch = trimmed.match(NEW_FILE_CARD_RE)
    if (newMatch) {
      html = toFileCardHtml(newMatch[1]!.replace(/\\([[\]\\()])/g, '$1'), newMatch[2]!)
    } else {
      // Legacy: [name](cdnUrl) on its own line — CDN hostname matching.
      const match = trimmed.match(FILE_LINK_LINE)
      if (match && isFileCardUrl(match[2]!, cdnDomain)) html = toFileCardHtml(match[1]!, match[2]!)
    }
    if (!html) continue

    fencedRanges ??= /`{3}|~{3}/.test(markdown) ? findFencedCodeRanges(markdown) : []
    while (rangeIdx < fencedRanges.length && lineStart >= fencedRanges[rangeIdx]!.end) rangeIdx++
    if (rangeIdx < fencedRanges.length && lineStart >= fencedRanges[rangeIdx]!.start) continue

    const indent = LIST_INDENT_RE.exec(line)?.[1] ?? ''
    // Separate indented cards from preceding text so ordered-list parsing treats
    // the div as a block node, and close the CommonMark type-6 HTML block before
    // a non-blank following line.
    const prevLine = lines[i - 1]
    const leading = indent && prevLine?.trim() && !prevLine.endsWith('\n') ? '\n' : ''
    const trailing = lines[i + 1]?.trim() ? '\n' : ''
    lines[i] = `${leading}${indent}${html}${trailing}`
    changed = true
  }

  return changed ? lines.join('\n') : markdown
}
