"use client";

import type { ReactNode } from "react";
import { selectRecentVisits, useRecentVisitsStore } from "@multica/core/command-bar";
import { sortDocNodes } from "@multica/core/docs";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import type { DocSummary, DocTree } from "@multica/core/types";
import { useActorName } from "@multica/core/workspace/hooks";
import { FileText, Lock } from "@multica/ui/icons";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { ActorAvatar } from "../../common/actor-avatar";
import { AppLink } from "../../navigation";
import { useT, useTimeAgo } from "../../i18n";
import { usePrefetchDoc } from "./use-prefetch-doc";

/** Below this the lists would only repeat the whole library under them. */
export const MIN_OVERVIEW_DOCS = 6;
const MAX_ROWS = 5;

/** What the reader opened last (on this device) and what the team changed last. */
export function DocsOverview({ tree }: { tree: DocTree }) {
  const { t } = useT("docs");
  const wsId = useWorkspaceId();
  const timeAgo = useTimeAgo();
  const { getActorName } = useActorName();
  const visits = useRecentVisitsStore(selectRecentVisits(wsId));
  const docs = new Map(tree.docs.map((doc) => [doc.id, doc]));
  const viewed = visits
    .flatMap((visit) => {
      const doc = visit.type === "doc" ? docs.get(visit.id) : undefined;
      return doc ? [{ doc, at: new Date(visit.visitedAt).toISOString() }] : [];
    })
    .slice(0, MAX_ROWS);
  const updated = sortDocNodes(tree.docs, "updated").slice(0, MAX_ROWS);
  const folderTitle = (doc: DocSummary) => tree.folders.find((f) => f.id === doc.folderId)?.title;

  return (
    <>
      {viewed.length > 0 && (
        <OverviewSection title={t(($) => $.home.recently_viewed)}>
          {viewed.map(({ doc, at }) => (
            <OverviewRow key={doc.id} doc={doc} folder={folderTitle(doc)}>
              <time dateTime={at}>{timeAgo(at)}</time>
            </OverviewRow>
          ))}
        </OverviewSection>
      )}
      <OverviewSection title={t(($) => $.home.recently_updated)}>
        {updated.map((doc) => (
          <OverviewRow key={doc.id} doc={doc} folder={folderTitle(doc)}>
            <ActorAvatar actorType={doc.updatedByType} actorId={doc.updatedById} size="xs" />
            <span className="hidden max-w-32 truncate sm:inline">
              {getActorName(doc.updatedByType, doc.updatedById)}
            </span>
            <time dateTime={doc.updatedAt}>{timeAgo(doc.updatedAt)}</time>
          </OverviewRow>
        ))}
      </OverviewSection>
    </>
  );
}

function OverviewSection({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section aria-label={title}>
      <h2 className="mb-1 px-3 text-caption font-medium text-muted-foreground">{title}</h2>
      <ul>{children}</ul>
    </section>
  );
}

function OverviewRow({ doc, folder, children }: { doc: DocSummary; folder?: string; children: ReactNode }) {
  const { t } = useT("docs");
  const p = useWorkspacePaths();
  const prefetchDoc = usePrefetchDoc();
  const title = doc.title || t(($) => $.untitled);
  return (
    <li>
      <AppLink
        href={p.docDetail(doc.id)}
        {...prefetchDoc(doc.id)}
        className="flex items-center gap-3 rounded-md p-3 text-body hover:bg-surface-hover"
      >
        {doc.visibility === "private" ? (
          <Lock className="size-4 shrink-0" />
        ) : (
          <FileText className="size-4 shrink-0" />
        )}
        <span className="flex min-w-0 flex-1 items-baseline gap-2">
          <TruncatedTooltip content={title}>
            <span className="min-w-0 truncate">{title}</span>
          </TruncatedTooltip>
          {folder && (
            <span className="max-w-40 shrink-0 truncate text-caption text-muted-foreground">{folder}</span>
          )}
        </span>
        <span className="flex shrink-0 items-center gap-1.5 text-caption text-muted-foreground">{children}</span>
      </AppLink>
    </li>
  );
}
