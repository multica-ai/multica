"use client";

/**
 * RichContent — the ONE product-level readonly content renderer (MUL-4922).
 *
 * Chat (user message, live assistant, persisted assistant, timeline text),
 * Issue descriptions and Comments all render through this component. There is
 * no second product Markdown renderer: `packages/ui/markdown` stays a generic
 * primitive for terminal/raw output and must not grow product concerns
 * (Mention, Attachment, Mermaid, HTML preview) again.
 *
 * Surfaces differ only in the shell they wrap around this component:
 *   - Comment / Issue: edit, reply, menu, thread chrome — outside.
 *   - Chat: timeline, thinking, tool, failure, copy chrome — outside.
 *
 * The public API is deliberately narrow. There is no `surface` prop, no
 * `renderMention` override and no custom code-renderer escape hatch: each of
 * those is a door through which a per-surface fork walks back in. Link,
 * mention and attachment behaviour is decided here, once.
 *
 *   density — CSS only. Never switches parser, plugins, components map or the
 *             semantic DOM; `compact` and `document` produce the same blocks.
 *   phase   — streaming lifecycle. Closed rich fences always render as live
 *             previews; open rich fences render in the quiet generating
 *             DynamicBlock frame while `streaming` and fall back to source
 *             once `settled` (see streaming-fence.ts).
 */

import { createContext, isValidElement, memo, useContext, useMemo, useRef, type ReactElement } from "react";
import ReactMarkdown, {
  type Components,
  type ExtraProps,
  type Options as ReactMarkdownOptions,
} from "react-markdown";
import type { ComponentPropsWithoutRef, ReactNode } from "react";
import rehypeKatex from "rehype-katex";
import remarkBreaks from "remark-breaks";
import remarkCjkFriendly from "remark-cjk-friendly/parseOnly";
import remarkGfm from "remark-gfm";
import remarkMath from "remark-math";
import rehypeRaw from "rehype-raw";
import rehypeSanitize from "rehype-sanitize";
import { cn } from "@multica/ui/lib/utils";
import { useWorkspaceSlug } from "@multica/core/paths";
import { useConfigStore } from "@multica/core/config";
import type { Attachment } from "@multica/core/types";
// Subpath imports, not the @multica/ui/markdown barrel: the barrel also
// exports the shiki-based CodeBlock, which would pull shiki into the chunk.
import { isAllowedFileCardHref } from "@multica/ui/markdown/file-cards";
import { isIssueIdentifier } from "@multica/ui/markdown/issue-identifiers";
import {
  markdownSanitizeSchema,
  markdownUrlTransform,
} from "@multica/ui/markdown/sanitize";
import {
  resolveClickIntent,
  useAppOrigin,
  useOptionalNavigation,
} from "../navigation";
import { IssueMentionCard } from "../issues/components/issue-mention-card";
import { useResolveIssueIdentifier } from "../issues/hooks";
import { ProjectMentionCard } from "../projects/components/project-mention-card";
import { DocMentionCard } from "../docs/components/doc-mention-card";
import { ChatTopicMentionCard } from "../chat/components/chat-topic-mention-card";
import { useLinkHover, LinkHoverCard } from "../editor/link-hover-card";
import {
  openLink,
  isMentionHref,
  parseWorkspaceEntityLink,
  type WorkspaceEntityRef,
} from "../editor/utils/link-handler";
import { preprocessMarkdown } from "../editor/utils/preprocess";
import { highlightToHtml } from "../editor/utils/highlight-markdown";
import { RICH_LINK_TARGET_ATTRIBUTE, RichLinkContext } from "./link-context";
import { rehypeHeadingSlugs } from "./heading-slugs";
import { AttachmentDownloadProvider } from "../editor/attachment-download-context";
import { useOpenAttachmentLink } from "../editor/use-open-attachment-link";
import { Attachment as AttachmentRenderer } from "../editor/attachment";
import {
  computeFences,
  trimTrailingPendingFenceOpener,
  type FenceInfo,
} from "./streaming-fence";
import { splitMarkdownBlocks } from "./streaming-blocks";
import { remarkRepairCjkStrongTrailingWhitespace } from "./cjk-emphasis";
import {
  CodeBlockShell,
  RichFenceBlock,
  StaticCodeBody,
  extractFenceLanguage,
  isRichFenceLanguage,
  resolveRichFenceMode,
} from "./rich-code-block";
import { RichTable, RichTableSourceContext } from "./rich-table";
import { getTextContent } from "./rich-table-model";
import { rendersAsPlainText } from "./markdown-limit";
import { downloadBlob } from "../editor/utils/mermaid-export";
import { useT } from "../i18n";
import { Download, ChevronRight } from "@multica/ui/icons";
import { CALLOUT_TONE_ICONS } from "../editor/extensions/callout";
import { isCalloutTone, type CalloutTone } from "../editor/schema/callout";
import { remarkCallout } from "./remark-callout";
import "katex/dist/katex.min.css";
import "../editor/styles/index.css";
import "./rich-content.css";

export type RichContentDensity = "compact" | "document";
export type RichContentPhase = "streaming" | "settled";

// Fence gate context
//
// The closed-fence offsets travel by context rather than by rebuilding the
// components map. The map must stay referentially stable: react-markdown
// re-runs the whole subtree when `components` changes identity, which rewrites
// every highlighted <code>'s innerHTML and collapses an active text selection
// inside a code block (MUL-3621).

interface FenceGateContextValue {
  fences: ReadonlyMap<number, FenceInfo>;
  phase: RichContentPhase;
}

const EMPTY_FENCE_GATE: FenceGateContextValue = {
  fences: new Map<number, FenceInfo>(),
  phase: "settled",
};

const FenceGateContext = createContext<FenceGateContextValue>(EMPTY_FENCE_GATE);

/** The fence state at this source offset plus the surrounding streaming phase. */
function useFenceGate(offset: number | undefined): {
  fence: FenceInfo | undefined;
  phase: RichContentPhase;
} {
  const { fences, phase } = useContext(FenceGateContext);
  // An offset-less node cannot be matched to a source fence; refusing to
  // upgrade is the safe direction (source instead of a possibly partial block).
  return {
    fence: offset == null ? undefined : fences.get(offset),
    phase,
  };
}

// Mention / link renderers

/**
 * Issue mention chip. Navigation — plain click, modifier click, and the
 * "open issue links in new tab" preference — is owned by the AppLink inside
 * IssueMentionCard; the wrapper only shields surrounding click handlers
 * (e.g. collapsed-comment expanders) from mention clicks.
 */
function IssueMentionLink({
  issueId,
  label,
  anchorKey,
}: {
  issueId: string;
  label?: string;
  anchorKey?: string;
}) {
  return (
    <span className="inline align-middle" onClick={(e) => e.stopPropagation()}>
      <IssueMentionCard issueId={issueId} fallbackLabel={label} anchorKey={anchorKey} />
    </span>
  );
}

/**
 * An issue addressed by identifier (e.g. `MUL-123`) rather than by UUID.
 * Resolves it against the current workspace and renders a navigable mention on
 * a hit.
 *
 * Two entry points reach this, and they need DIFFERENT misses, which is why the
 * fallback is a prop rather than baked in:
 *   - the autolink preprocessor, which routes bare prose through
 *     `mention://issue/<identifier>` — a miss must go back to being the plain
 *     text the author typed;
 *   - a bare in-app issue URL, whose miss must stay the original anchor. The
 *     author wrote a link; degrading it to text would strip a working link off
 *     an issue this workspace simply cannot see.
 *
 * A miss covers not-found, still-loading, and cross-workspace alike.
 */
function IdentifierIssueMentionLink({
  identifier,
  fallback,
  anchorKey,
}: {
  identifier: string;
  fallback: ReactNode;
  anchorKey?: string;
}) {
  const issue = useResolveIssueIdentifier(identifier);
  // Marked so that a list can wait for the chip, which is wider than the text.
  if (issue === undefined) return <span data-awaiting-size>{fallback}</span>;
  if (!issue) return <>{fallback}</>;
  return <IssueMentionLink issueId={issue.id} label={identifier} anchorKey={anchorKey} />;
}

/**
 * Project mention chip. Navigation and accessibility are owned by the AppLink
 * inside ProjectMentionCard; the wrapper only shields surrounding click
 * handlers (e.g. collapsed-comment expanders) from mention clicks — the same
 * shape as IssueMentionLink above.
 */
function ProjectMentionLink({ projectId, label }: { projectId: string; label?: string }) {
  return (
    <span className="inline align-middle" onClick={(e) => e.stopPropagation()}>
      <ProjectMentionCard projectId={projectId} fallbackLabel={label} />
    </span>
  );
}

/** Doc mention chip; same click shielding as the issue and project chips. */
function DocMentionLink({ docId, label }: { docId: string; label?: string }) {
  return (
    <span className="inline align-middle" onClick={(e) => e.stopPropagation()}>
      <DocMentionCard docId={docId} fallbackLabel={label} />
    </span>
  );
}

/** Chat topic chip; same click shielding as the other entity chips. */
function TopicMentionLink({ topicId, label }: { topicId: string; label?: string }) {
  return (
    <span className="inline align-middle" onClick={(e) => e.stopPropagation()}>
      <ChatTopicMentionCard topicId={topicId} fallbackLabel={label} />
    </span>
  );
}

function childrenToLabel(children: ReactNode): string | undefined {
  if (typeof children === "string") return children;
  if (Array.isArray(children)) return children.join("");
  return undefined;
}

/**
 * Decide whether a link should render as an entity chip instead of a raw URL.
 *
 * Pasting a link copied out of the app is how people reference a project:
 * projects carry only a UUID and a free-text title, so unlike an issue they have
 * no `MUL-123` shorthand for the autolink preprocessor to detect — the URL IS
 * the reference. Rendering it as the same chip the `mention://project/<uuid>`
 * form produces closes that gap without inventing a new text form. Issue URLs
 * go through the same path for symmetry.
 *
 * Three conditions, each load-bearing:
 *   - BARE: the visible text is the URL itself, which is what the linkify
 *     preprocessor emits for a pasted URL. `[路线图](…/projects/<id>)` carries a
 *     label the author chose, and replacing it with a chip would discard it.
 *   - SAME WORKSPACE: a chip resolves its title against the CURRENT workspace,
 *     so unfurling a link into another workspace would turn a working link into
 *     a permanently empty chip. A slug-less path is current-workspace already.
 *   - Whatever `parseWorkspaceEntityLink` enforces: an exact entity route, an id
 *     that addresses one entity (a UUID, or an issue identifier), and no query
 *     string or fragment.
 */
function unfurlableEntityLink(
  href: string,
  children: ReactNode,
  currentSlug: string | null,
  appOrigin: string | null,
): WorkspaceEntityRef | null {
  if (childrenToLabel(children) !== href) return null;
  const entity = parseWorkspaceEntityLink(href, appOrigin);
  if (!entity) return null;
  if (entity.slug !== null && entity.slug !== currentSlug) return null;
  return entity;
}

function RichLink({ href, children, node }: { href?: string; children?: ReactNode } & ExtraProps) {
  const slug = useWorkspaceSlug();
  const appOrigin = useAppOrigin();
  const attachmentLink = useOpenAttachmentLink();
  const offset = nodeStartOffset(node);
  const anchorKey = offset != null ? String(offset) : undefined;
  // Platform probe only: `openInNewTab` present means desktop, where native
  // anchor behavior is a dead end and every click must be intercepted. Absent
  // (web), modified clicks are left to the browser — the only way to get a
  // real background tab.
  const desktopTabs = !!useOptionalNavigation()?.openInNewTab;
  const resolveRichLink = useContext(RichLinkContext);
  const onActivate = href ? resolveRichLink?.(href) : null;
  if (onActivate) {
    return (
      <a
        role="link"
        tabIndex={0}
        {...{ [RICH_LINK_TARGET_ATTRIBUTE]: href }}
        className="cursor-pointer"
        onClick={(event) => {
          event.preventDefault();
          if (event.button === 0 && !event.metaKey && !event.ctrlKey && !event.shiftKey && !event.altKey) onActivate();
        }}
        onAuxClick={(event) => event.preventDefault()}
        onKeyDown={(event) => {
          if (event.key === "Enter") {
            event.preventDefault();
            onActivate();
          }
        }}
      >
        {children}
      </a>
    );
  }
  if (href?.startsWith("slash://skill/")) {
    const rawLabel = (childrenToLabel(children) ?? "").replace(/^[/$]/, "");
    return <span className="slash-command">${rawLabel || "?"}</span>;
  }

  // A link to one of this deployment's attachments — the stable download URL
  // `buildMarkdownURL` persists, or a raw storage URL on the CDN. A bare
  // navigation there either cannot authenticate (the API host's session
  // cookie is host-locked and SameSite=Strict; Desktop/mobile carry a bearer
  // token no <a> can send) or lands on the CDN's native media page in a tab
  // with no way back into the app. The file opens in the app's viewer
  // instead, and one the viewer cannot show downloads through the
  // credentialed download hook.
  const isAttachmentLink = href ? !!attachmentLink.resolve(href) : false;

  if (isMentionHref(href)) {
    const match = href.match(/^mention:\/\/(member|agent|squad|issue|project|doc|topic|all)\/(.+)$/);
    if (match?.[1] === "issue" && match[2]) {
      // A bare identifier (from the autolink preprocessor) is carried as the id
      // segment; a real mention carries a UUID. Dispatch on the id shape.
      if (isIssueIdentifier(match[2])) {
        return (
          <IdentifierIssueMentionLink
            identifier={match[2]}
            fallback={match[2]}
            anchorKey={anchorKey}
          />
        );
      }
      return <IssueMentionLink issueId={match[2]} label={childrenToLabel(children)} anchorKey={anchorKey} />;
    }
    if (match?.[1] === "project" && match[2]) {
      return <ProjectMentionLink projectId={match[2]} label={childrenToLabel(children)} />;
    }
    if (match?.[1] === "doc" && match[2]) {
      return <DocMentionLink docId={match[2]} label={childrenToLabel(children)} />;
    }
    if (match?.[1] === "topic" && match[2]) {
      return <TopicMentionLink topicId={match[2]} label={childrenToLabel(children)} />;
    }
    // Member / agent / all mentions
    return <span className="mention">{children}</span>;
  }

  // Regular link — open directly on click. A URL pointing back at this
  // deployment routes in-app rather than out to the browser. Built first
  // because it is also what an unfurl falls back to when the entity behind the
  // URL cannot be resolved.
  const plainLink = (
    <a
      href={href}
      onClick={(e) => {
        if (!href) {
          e.preventDefault();
          return;
        }
        // Modified clicks on web stay native — the browser owns "open in
        // background tab" and the raw URL remains the durable reference.
        // Desktop has no such tab to give, so every click opens in the app.
        const modified = e.metaKey || e.ctrlKey || e.shiftKey;
        if (isAttachmentLink && (desktopTabs || !modified)) {
          e.preventDefault();
          attachmentLink.open(href);
          return;
        }
        if (!desktopTabs && modified) return;
        e.preventDefault();
        openLink(href, slug, appOrigin, resolveClickIntent(e));
      }}
      onAuxClick={(e) => {
        if (e.button !== 1 || !href) return;
        // Web: native middle click on a real anchor already opens a
        // background tab. Desktop: the native window-open request dead-ends
        // (denied, then dropped by the http/https allowlist), so route it.
        if (!desktopTabs) return;
        e.preventDefault();
        if (attachmentLink.open(href)) return;
        openLink(href, slug, appOrigin, "background-tab");
      }}
    >
      {children}
    </a>
  );

  // The viewer renders beside the anchor, not in it: React events bubble
  // through portals, so clicks inside the viewer would reach the anchor.
  if (isAttachmentLink) {
    return (
      <>
        {plainLink}
        {attachmentLink.modal}
      </>
    );
  }

  // A bare in-app entity URL renders as the chip its mention form would.
  const entity = href
    ? unfurlableEntityLink(href, children, slug, appOrigin)
    : null;
  if (entity?.kind === "issue") {
    // `MUL-123` is the shape "Copy link" produces, so it is the shape most
    // pasted issue URLs carry; it needs a lookup, and keeps the link on a miss.
    return isIssueIdentifier(entity.id) ? (
      <IdentifierIssueMentionLink identifier={entity.id} fallback={plainLink} anchorKey={anchorKey} />
    ) : (
      <IssueMentionLink issueId={entity.id} anchorKey={anchorKey} />
    );
  }
  if (entity?.kind === "project") {
    return <ProjectMentionLink projectId={entity.id} />;
  }
  if (entity?.kind === "doc") {
    return <DocMentionLink docId={entity.id} />;
  }

  return plainLink;
}

// Fenced code

// Props react-markdown actually passes to a component override: the intrinsic
// element's own props plus the source hast node (`ExtraProps`). Deriving them
// keeps the renderers checked against react-markdown's real contract instead of
// a hand-written approximation that a cast would have to silence.
type RichCodeProps = ComponentPropsWithoutRef<"code"> & ExtraProps;
type RichPreProps = ComponentPropsWithoutRef<"pre"> & ExtraProps;

/**
 * Source offset of a hast node, narrowed in one place. Offsets are how a
 * rendered block is matched back to its fence in the processed Markdown (see
 * streaming-fence.ts); a node without position cannot be matched.
 */
function nodeStartOffset(node: ExtraProps["node"]): number | undefined {
  return node?.position?.start.offset;
}

/**
 * Reads a hast element property as a string. hast property values are a union
 * (string | number | boolean | array | null), so this narrows at runtime rather
 * than asserting — a `data-*` attribute that is not a string yields "" instead
 * of a value that lies about its type.
 */
function stringProperty(node: ExtraProps["node"], key: string): string {
  const value = node?.properties?.[key];
  return typeof value === "string" ? value : "";
}

function isMultiLineNode(node: ExtraProps["node"]): boolean {
  const position = node?.position;
  return position != null && position.start.line !== position.end.line;
}

/** Normalize a react-markdown `<code>` child into plain text (`undefined` → `""`). */
function codeChildrenToText(children: ReactNode): string {
  if (children == null || typeof children === "boolean") return "";
  if (Array.isArray(children)) return children.map(codeChildrenToText).join("");
  return String(children);
}

/**
 * `code` renderer. Returns the rich leaf directly for an upgraded fence and
 * relies on the `pre` renderer below to unwrap it — react-markdown otherwise
 * wraps `code` children in a `<pre>` whose monospace/overflow styles clamp a
 * diagram or preview iframe.
 */
function RichCode({ className, children, node, ...props }: RichCodeProps) {
  const language = extractFenceLanguage(className);
  const { fence, phase } = useFenceGate(nodeStartOffset(node));
  // CommonMark `code` nodes exist in `fences` even for an empty just-opened
  // fence (` ```html\n `), whereas inline code never enters `fences`.
  const isBlock = isMultiLineNode(node) || fence != null;
  const mode = isBlock ? resolveRichFenceMode(language, fence, phase) : "code";

  if (mode !== "code" && isRichFenceLanguage(language)) {
    return (
      <RichFenceBlock
        language={language}
        body={codeChildrenToText(children).replace(/\n$/, "")}
        title={fence?.title}
        generating={mode === "generating"}
      />
    );
  }

  if (!isBlock && !language) {
    // Inline code — CSS handles styling via .rich-text-editor code
    return <code {...props}>{children}</code>;
  }

  return (
    <StaticCodeBody
      language={language}
      body={codeChildrenToText(children)}
      cacheHighlight={!(phase === "streaming" && !fence?.closed)}
    />
  );
}

/**
 * Reads the language token and source offset from the `<code>` element that
 * react-markdown hands to a `pre` override. `isValidElement`'s type parameter
 * narrows the child's props, so no cast is needed to reach `node`.
 */
function readFencedCodeChild(children: ReactNode): {
  language?: string;
  offset?: number;
} {
  const child = Array.isArray(children) ? children[0] : children;
  if (!isValidElement<{ className?: string } & ExtraProps>(child)) return {};
  return {
    language: extractFenceLanguage(child.props.className),
    offset: nodeStartOffset(child.props.node),
  };
}

/**
 * `pre` renderer. react-markdown calls this BEFORE invoking the `code`
 * renderer, so `children` is the unrendered `<code>` element from the AST: the
 * decision to unwrap is made from that child's own hast node (class token +
 * source offset), not by checking `children.type === MermaidDiagram`, which
 * never matches.
 */
function RichPre({ children }: RichPreProps) {
  const { language, offset } = readFencedCodeChild(children);
  const { fence, phase } = useFenceGate(offset);

  // Closed rich fences and still-streaming open rich fences both escape the
  // <pre><code> envelope to render inside the shared DynamicBlock frame.
  // Ordinary languages and settled-but-unclosed fences fall through to the
  // normal code shell.
  if (resolveRichFenceMode(language, fence, phase) !== "code") {
    return <>{children}</>;
  }

  return (
    <CodeBlockShell
      language={language}
      code={getTextContent(children).replace(/\n$/, "")}
    >
      {children}
    </CodeBlockShell>
  );
}

function RichSummary({
  children,
  node: _node,
  ...props
}: ComponentPropsWithoutRef<"summary"> & ExtraProps) {
  return (
    <summary {...props} className="toggle-readonly-summary">
      <span className="toggle-readonly-chevron-wrap" aria-hidden="true">
        <ChevronRight className="toggle-chevron size-3.5" />
      </span>
      <span className="min-w-0 flex-1">{children}</span>
    </summary>
  );
}

function RichDetails({
  children,
  node: _node,
  ...props
}: ComponentPropsWithoutRef<"details"> & ExtraProps) {
  const childArray = Array.isArray(children) ? children : [children];
  const summaryChildren: ReactNode[] = [];
  const bodyChildren: ReactNode[] = [];
  for (const child of childArray) {
    if (isValidElement(child) && (child.type === RichSummary || child.type === "summary")) {
      summaryChildren.push(child);
    } else if (child !== "\n" && child !== null && child !== undefined) {
      bodyChildren.push(child);
    }
  }
  return (
    <details {...props} className="toggle-readonly">
      {summaryChildren}
      {bodyChildren.length > 0 && (
        <div className="toggle-readonly-body">{bodyChildren}</div>
      )}
    </details>
  );
}

type HastChild = NonNullable<ExtraProps["node"]>["children"][number];

/**
 * True when a remark-gfm `li.task-list-item` starts (after its checkbox input
 * and whitespace) with an issue mention link AND has non-whitespace inline
 * content following it (ignoring nested lists). Matches the editor's
 * `TaskPrefixChipExtension` rule so readonly and editable renders stay aligned.
 */
function hasLeadingTaskIssuePrefix(node: ExtraProps["node"]): boolean {
  if (!node?.children?.length) return false;
  const firstEl = node.children.find(
    (c): c is Extract<HastChild, { type: "element" }> => c.type === "element",
  );
  // Loose task items wrap their inline content in a leading `<p>`.
  const inlineChildren: HastChild[] =
    firstEl?.tagName === "p" ? firstEl.children : node.children;

  let sawLeadingIssue = false;
  for (const child of inlineChildren) {
    if (child.type === "element" && child.tagName === "input") continue;
    if (child.type === "element" && (child.tagName === "ul" || child.tagName === "ol")) {
      break;
    }
    if (!sawLeadingIssue) {
      if (child.type === "text" && !child.value.trim()) continue;
      if (
        child.type === "element" &&
        child.tagName === "a" &&
        typeof child.properties?.href === "string" &&
        child.properties.href.startsWith("mention://issue/")
      ) {
        sawLeadingIssue = true;
        continue;
      }
      return false;
    }
    if (child.type === "text") {
      if (child.value.trim().length > 0) return true;
    } else if (child.type === "element") {
      return true;
    }
  }
  return false;
}

function RichListItem({
  node,
  className,
  children,
  ...props
}: ComponentPropsWithoutRef<"li"> & ExtraProps) {
  const isTaskItem =
    typeof className === "string" && className.split(/\s+/).includes("task-list-item");
  const hasPrefixChip = isTaskItem && hasLeadingTaskIssuePrefix(node);
  return (
    <li
      {...props}
      className={className}
      data-task-prefix-chip={hasPrefixChip ? "true" : undefined}
    >
      {children}
    </li>
  );
}

// The components map is module-level and static: it never depends on density,
// phase or the fence gate, so its identity is stable for the lifetime of the
// app and react-markdown can bail out of unchanged subtrees.
const COMPONENTS: Partial<Components> = {
  a: RichLink,
  li: RichListItem,

  // Images — unified through <Attachment>. The resolver context provided by
  // AttachmentDownloadProvider turns a CDN URL into a full record when
  // possible; external URLs render as plain images with lightbox-via-preview
  // -modal. forceKind is mandatory: markdown `![]()` carries no content-type
  // and alt is commonly empty, so without it images fall through to file-card
  // chrome.
  img: ({ src, alt, title, width }) => {
    const parsedWidth =
      typeof width === "number"
        ? width
        : typeof width === "string"
          ? parseInt(width, 10)
          : NaN;
    const displayWidth =
      Number.isFinite(parsedWidth) && parsedWidth > 0 ? parsedWidth : undefined;
    return (
      <AttachmentRenderer
        attachment={{
          kind: "url",
          url: typeof src === "string" ? src : "",
          filename: alt ?? "",
          displayWidth,
          caption: typeof title === "string" && title.trim() ? title : undefined,
          forceKind: "image",
        }}
      />
    );
  },

  // FileCard & Callout — intercept <div data-type="...">
  div: ({ node, children, ...props }) => {
    const dataType = stringProperty(node, "dataType");
    if (dataType === "fileCard") {
      const rawHref = stringProperty(node, "dataHref");
      const href = isAllowedFileCardHref(rawHref) ? rawHref : "";
      return (
        <AttachmentRenderer
          attachment={{
            kind: "url",
            url: href,
            filename: stringProperty(node, "dataFilename"),
          }}
        />
      );
    }
    if (dataType === "callout") {
      const rawTone = stringProperty(node, "dataTone");
      const tone: CalloutTone = isCalloutTone(rawTone) ? rawTone : "note";
      const Icon = CALLOUT_TONE_ICONS[tone];
      return (
        <div className="callout-node" data-type="callout" data-tone={tone}>
          <span className="callout-icon-slot" aria-hidden="true">
            <span className="callout-icon-static">
              <Icon className="size-4" />
            </span>
          </span>
          <div className="callout-content">{children}</div>
        </div>
      );
    }
    return <div {...props}>{children}</div>;
  },

  // Toggle (<details> / <summary>) — mirrors the editor's frameless disclosure.
  details: RichDetails,
  summary: RichSummary,

  // Tables keep Tiptap's tableWrapper (border/radius/scroll) and add column
  // resizing, an expanded view and copy.
  table: RichTable,

  code: RichCode,
  pre: RichPre,
};

// `satisfies` rather than a cast: the plugin lists are still checked against
// react-markdown's own option types, so a bad plugin tuple fails here instead of
// being silenced.
const REMARK_PLUGINS = [
  [remarkMath, { singleDollarTextMath: false }],
  remarkCallout,
  remarkBreaks,
  [remarkGfm, { singleTilde: false }],
  remarkCjkFriendly,
  remarkRepairCjkStrongTrailingWhitespace,
] satisfies NonNullable<ReactMarkdownOptions["remarkPlugins"]>;

const REHYPE_PLUGINS = [
  rehypeRaw,
  [rehypeSanitize, markdownSanitizeSchema],
  rehypeHeadingSlugs,
  rehypeKatex,
] satisfies NonNullable<ReactMarkdownOptions["rehypePlugins"]>;

/**
 * Rendered Markdown by source text. A comment mounts again whenever it scrolls
 * back into a virtualized timeline or its issue is reopened, and parsing it
 * (remark, rehype, sanitize, KaTeX) and building its element tree is most of
 * that mount. Plugins, components and the URL transform are module constants,
 * so the tree is a pure function of the processed source and React can reuse
 * the elements across mounts. Settled content only: streaming text changes on
 * every token and would only churn the cache (MUL-9538).
 */
interface RenderedMarkdown {
  processed: string;
  fences: ReturnType<typeof computeFences>;
  element: ReactElement;
}

const RENDERED_MARKDOWN_LIMIT = 150;
const renderedMarkdown = new Map<string, RenderedMarkdown>();

function renderMarkdown(
  content: string,
  cdnDomain: string,
  streaming = false,
): RenderedMarkdown {
  const visibleContent = streaming
    ? trimTrailingPendingFenceOpener(content)
    : content;
  const processed = highlightToHtml(
    preprocessMarkdown(visibleContent, { cdnDomain, autolinkIssueIdentifiers: true }),
  );
  return {
    processed,
    // Derived from the SAME string handed to ReactMarkdown, so offsets line up
    // with the hast node positions the `code`/`pre` renderers observe. Computing
    // it from the raw pre-preprocess text would mis-match every rewritten node.
    fences: computeFences(processed),
    // react-markdown's synchronous renderer is a plain function of its options.
    element: ReactMarkdown({
      children: processed,
      remarkPlugins: REMARK_PLUGINS,
      rehypePlugins: REHYPE_PLUGINS,
      urlTransform: markdownUrlTransform,
      components: COMPONENTS,
    }),
  };
}

function cachedRenderMarkdown(content: string, cdnDomain: string): RenderedMarkdown {
  const key = `${cdnDomain}\u0000${content}`;
  const hit = renderedMarkdown.get(key);
  if (hit) {
    // Least recently used goes first.
    renderedMarkdown.delete(key);
    renderedMarkdown.set(key, hit);
    return hit;
  }
  const rendered = renderMarkdown(content, cdnDomain);
  renderedMarkdown.set(key, rendered);
  if (renderedMarkdown.size > RENDERED_MARKDOWN_LIMIT) {
    renderedMarkdown.delete(renderedMarkdown.keys().next().value!);
  }
  return rendered;
}

// Component

export interface RichContentProps {
  content: string;
  /**
   * Attachments associated with the surrounding entity (comment / issue body /
   * chat message). Inline `<img>` and file-card URLs matching one of these get
   * their download URL re-signed at click time instead of using the possibly
   * stale link embedded in the markdown.
   *
   * Callers SHOULD pass a stable reference; a fresh array on every parent
   * render busts the memo.
   */
  attachments?: Attachment[];
  /** True while the caller's attachment inventory is still being fetched. */
  attachmentsLoading?: boolean;
  /** CSS density only — never changes the semantic DOM. */
  density?: RichContentDensity;
  /**
   * Streaming lifecycle. Does not gate fence upgrades (closedness does); it
   * exists so surfaces can express that content is still arriving.
   */
  phase?: RichContentPhase;
  className?: string;
}

export const RichContent = memo(function RichContent(props: RichContentProps) {
  return rendersAsPlainText(props.content) ? <PlainTextContent {...props} /> : <MarkdownContent {...props} />;
});

/** The wrapper both renderings share: density, phase and the readonly styles. */
function contentWrapperProps({ density = "document", phase = "settled", className }: RichContentProps) {
  return {
    "data-rich-content": "",
    "data-mc": "content",
    "data-density": density,
    "data-phase": phase,
    className: cn(
      "rich-text-editor readonly text-body",
      density === "compact" && "rich-content-compact",
      className,
    ),
  };
}

/**
 * A body too long to format (see `./markdown-limit`), shown as its raw text in
 * a bounded, scrollable code block so it neither freezes the page nor makes it
 * thousands of screens tall.
 */
function PlainTextContent(props: RichContentProps) {
  const { content } = props;
  const { t } = useT("editor");
  return (
    <div {...contentWrapperProps(props)}>
      <div
        data-find-ignore
        className="flex flex-wrap items-center gap-x-3 gap-y-1 text-caption text-muted-foreground"
      >
        <span>{t(($) => $.plain_text.notice)}</span>
        <button
          type="button"
          onClick={() => downloadBlob(new Blob([content], { type: "text/plain;charset=utf-8" }), "content.txt")}
          className="flex items-center gap-1 transition-colors hover:text-foreground"
        >
          <Download className="size-3 shrink-0" />
          {t(($) => $.plain_text.download)}
        </button>
      </div>
      <pre data-testid="rich-content-plain-text" className="max-h-[60vh] overflow-y-auto [overflow-wrap:anywhere]">
        <code>{content}</code>
      </pre>
    </div>
  );
}

const MemoizedMarkdownBlock = memo(function MemoizedMarkdownBlock({
  content,
  cdnDomain,
  phase,
}: {
  content: string;
  cdnDomain: string;
  phase: RichContentPhase;
}) {
  const settled = phase === "settled";
  const { processed, fences, element } = useMemo(
    () =>
      settled
        ? cachedRenderMarkdown(content, cdnDomain)
        : renderMarkdown(content, cdnDomain, true),
    [content, cdnDomain, settled],
  );
  const tableSource = useMemo(() => ({ source: content, rendered: processed }), [content, processed]);
  const fenceGate = useMemo<FenceGateContextValue>(() => ({ fences, phase }), [fences, phase]);

  return useMemo(
    () => (
      <FenceGateContext.Provider value={fenceGate}>
        <RichTableSourceContext.Provider value={tableSource}>
          {element}
        </RichTableSourceContext.Provider>
      </FenceGateContext.Provider>
    ),
    [element, fenceGate, tableSource],
  );
});

function MarkdownContent(props: RichContentProps) {
  const { content, attachments, attachmentsLoading = false, phase = "settled" } = props;
  // Subscribed, not read once. The CDN config is fetched asynchronously after
  // auth, so content that renders first would otherwise keep its legacy CDN
  // links as plain anchors permanently — the preprocess step that turns them
  // into file cards had already run against an empty domain and nothing would
  // re-run it. Subscribing puts the value in the memo dependencies below, so a
  // late config arrival reprocesses exactly once.
  const cdnDomain = useConfigStore((s) => s.cdnDomain);

  // Latch whether this mounted instance ever streamed. While streaming we
  // split into independent top-level blocks so completed prefix blocks stay
  // frozen (O(1) per token instead of O(N^2)). When the same mounted instance
  // transitions from streaming → settled, keep the block tree intact so
  // prefix DOM nodes and active text selections never tear down on completion.
  const hasStreamedRef = useRef(phase === "streaming");
  if (phase === "streaming") hasStreamedRef.current = true;
  const useBlockMode = hasStreamedRef.current;

  const blocks = useMemo(
    () => (useBlockMode ? splitMarkdownBlocks(content) : null),
    [content, useBlockMode],
  );

  const settled = phase === "settled";
  const singlePass = useMemo(
    () =>
      useBlockMode
        ? null
        : settled
          ? cachedRenderMarkdown(content, cdnDomain)
          : renderMarkdown(content, cdnDomain, true),
    [content, cdnDomain, settled, useBlockMode],
  );
  const tableSource = useMemo(
    () => (singlePass ? { source: content, rendered: singlePass.processed } : null),
    [content, singlePass],
  );
  const fenceGate = useMemo<FenceGateContextValue | null>(
    () => (singlePass ? { fences: singlePass.fences, phase } : null),
    [singlePass, phase],
  );

  const wrapperRef = useRef<HTMLDivElement>(null);
  const hover = useLinkHover(wrapperRef);

  // Memoize the react-markdown subtree on its only real inputs. Unrelated
  // parent re-renders (a sibling agent task streaming over WebSocket fires one
  // every ~100ms) would otherwise re-run react-markdown, which hands `<code>` a
  // fresh `dangerouslySetInnerHTML` object each time; React then rewrites the
  // highlighted innerHTML even though the string is byte-identical, tearing
  // down every hljs <span> and collapsing any active text selection inside a
  // code block (MUL-3621). A stable element reference lets React bail out.
  const markdown = useMemo(() => {
    if (blocks) {
      return blocks.map((block, index) => {
        const isTail = index === blocks.length - 1;
        return (
          <MemoizedMarkdownBlock
            key={index}
            content={block}
            cdnDomain={cdnDomain}
            phase={isTail ? phase : "settled"}
          />
        );
      });
    }
    if (!singlePass || !fenceGate || !tableSource) return null;
    return (
      <FenceGateContext.Provider value={fenceGate}>
        <RichTableSourceContext.Provider value={tableSource}>
          {singlePass.element}
        </RichTableSourceContext.Provider>
      </FenceGateContext.Provider>
    );
  }, [blocks, cdnDomain, fenceGate, phase, singlePass, tableSource]);

  return (
    <AttachmentDownloadProvider attachments={attachments} loading={attachmentsLoading}>
      <div ref={wrapperRef} {...contentWrapperProps(props)}>
        {markdown}
        <LinkHoverCard {...hover} />
      </div>
    </AttachmentDownloadProvider>
  );
}
