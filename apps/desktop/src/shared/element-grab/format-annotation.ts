import type { PageAnnotation } from "./grab-types";

function escapeHtml(value: string): string {
  return value.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");
}

function text(value: string): string {
  return value.replace(/\s+/g, " ").trim().replace(/&/g, "&amp;")
    .replace(/[<>\\`*_[\]{}()#!|~:$+.=-]/g, (char) => `&#${char.charCodeAt(0)};`);
}

function fence(value: string, language = ""): string {
  const longest = value.match(/`+/g)?.reduce((max, run) => Math.max(max, run.length), 0) ?? 0;
  const ticks = "`".repeat(Math.max(3, longest + 1));
  return `${ticks}${language}\n${value}\n${ticks}`;
}

/** The author writes in the issue composer; this only appends captured context. */
export function formatAnnotationMarkdown(annotation: PageAnnotation, index: number): string {
  const { payload } = annotation;
  const target = payload.target;
  const selector = target.selector.replace(/\s+/g, " ").slice(0, 120);
  const summary = escapeHtml(`🔍 Element context · <${target.tagName}>${selector ? ` · ${selector}` : ""}`.replace(/\s+/g, " "))
    .replace(/[\\`*_[\]{}()#!|~:$+.=-]/g, (char) => `&#${char.charCodeAt(0)};`);
  const rect = target.rectViewport;
  const styles = Object.entries(target.computedStyles)
    .filter(([, value]) => !!value)
    .map(([property, value]) => `${property.replace(/[A-Z]/g, (letter) => `-${letter.toLowerCase()}`)}: ${value};`);
  const lines = [
    `> ${index}. ${text(annotation.note || `${target.tagName} element`)}`,
    "", "<details>", `<summary>${summary}</summary>`, "",
    "Attached Element Context from Integrated Browser", "",
    `Element: ${text(target.tagName)}`, "",
    `URL: ${text(payload.page.sanitizedUrl || "(unknown)")}`, "",
    `Selector: ${text(target.selector)}`, "",
    `HTML Path: ${text(payload.ancestorPath.join(" > "))}`, "",
  ];
  if (payload.page.title) lines.push(`Title: ${text(payload.page.title)}`, "");
  if (target.reactComponents) lines.push("Components:", fence(target.reactComponents), "");
  if (target.sourceFile) lines.push(`Source: ${text(target.sourceFile)}`, "");
  if (target.textSnippet) lines.push(`Text: ${text(target.textSnippet)}`, "");
  if (target.accessibility.accessibleName) lines.push(`Accessible name: ${text(target.accessibility.accessibleName)}`, "");
  if (target.accessibility.role) lines.push(`Role: ${text(target.accessibility.role)}`, "");
  // An html fence becomes a live preview in RichContent; keep this source inert.
  if (target.htmlSnippet) lines.push("Outer HTML:", "", fence(target.htmlSnippet, "xml"), "");
  lines.push("Dimensions:", "", `- top: ${rect.y}px`, `- left: ${rect.x}px`, `- width: ${rect.width}px`, `- height: ${rect.height}px`, "");
  if (styles.length) lines.push("CSS:", "", fence(`/* Resolved values */\n${styles.join("\n")}`, "css"), "");
  if (payload.nearbyText.length) lines.push("Nearby text:", "", ...payload.nearbyText.map((value) => `- ${text(value)}`), "");
  lines.push("</details>");
  return lines.join("\n");
}

export interface AnnotationIssueDraft { title: string; description: string }

export function formatAnnotationIssue(annotations: PageAnnotation[]): AnnotationIssueDraft {
  const first = annotations[0];
  let host = "";
  try { host = new URL(first?.payload.page.sanitizedUrl ?? "").host; } catch { /* Missing page URL. */ }
  const title = annotations.length === 1
    ? `Design note${host ? ` on ${host}` : ""}`
    : `${annotations.length} design notes${host ? ` on ${host}` : ""}`;
  return { title: title.slice(0, 200), description: annotations.map((note, index) => formatAnnotationMarkdown(note, index + 1)).join("\n\n") };
}
