"use client";

import { useQuery } from "@tanstack/react-query";
import { FileText } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { docTreeOptions, useDocsEnabled } from "@multica/core/docs";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { AppLink } from "../../navigation";
import { useT } from "../../i18n";

/**
 * Navigable doc chip for `mention://doc/<id>` and pasted doc URLs. Same shape
 * and width cap as ProjectChip, so an issue that cites a doc and a project
 * reads as one family. The title comes from the doc tree, so a rename shows
 * everywhere the doc is cited; the label written into the Markdown is only the
 * fallback for a doc this workspace no longer has.
 */
export function DocMentionCard({
  docId,
  fallbackLabel,
}: {
  docId: string;
  fallbackLabel?: string;
}) {
  const wsId = useWorkspaceId();
  const { role } = useCurrentMember(wsId);
  const docsEnabled = useDocsEnabled();
  const canOpenDoc = role !== null && role !== "guest" && docsEnabled;
  const p = useWorkspacePaths();
  const { t } = useT("docs");
  // Guests cannot open workspace docs or query /api/docs (MUL-9420). Stay
  // fail-closed while membership is still loading so a guest opening an issue
  // cold neither triggers a 403 /api/docs fetch nor sees a link that bounces
  // back to inbox.
  const { data: tree } = useQuery({
    ...docTreeOptions(wsId),
    enabled: canOpenDoc,
  });
  const doc = canOpenDoc ? tree?.docs.find((d) => d.id === docId) : undefined;
  const title = doc
    ? doc.title || t(($) => $.untitled)
    : fallbackLabel || t(($) => $.untitled);
  const chip = (
    <span
      className={cn(
        "doc-chip mx-0.5 inline-flex min-w-0 max-w-[min(18rem,100%)] items-center gap-1 rounded-md border border-transparent bg-muted px-1.5 py-0.5 text-caption",
        canOpenDoc && "cursor-pointer transition-colors hover:bg-surface-selected",
      )}
    >
      <FileText className="size-3.5 shrink-0 text-muted-foreground" />
      <span
        className={cn(
          "min-w-0 truncate",
          doc ? "text-foreground" : "text-muted-foreground",
        )}
      >
        {title}
      </span>
    </span>
  );
  if (!canOpenDoc) {
    return <span className="doc-mention align-middle">{chip}</span>;
  }
  // The link stays a plain inline box, as in IssueMentionCard: a flex wrapper
  // drops the chip's percentage cap while sizing itself, so the link grows to
  // the untruncated title and leaves a blank gap after the chip.
  return (
    <AppLink
      href={p.docDetail(docId)}
      newTabTitle={title}
      className="doc-mention align-middle"
    >
      {chip}
    </AppLink>
  );
}
