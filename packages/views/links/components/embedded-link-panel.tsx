"use client";

import type { ReactNode } from "react";
import type { WorkspaceLink } from "@multica/core/types";
import { expandLinkUrl, validateLinkUrl } from "@multica/core/links";
import { ExternalLink, FileQuestion } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { PageHeader } from "../../layout/page-header";
import { CollectionPageState } from "../../layout/collection-page";
import { openExternal } from "../../platform";
import { useT } from "../../i18n";
import { LinkIcon } from "./link-icon";

export const LINK_SANDBOX = "allow-scripts allow-forms allow-popups allow-popups-to-escape-sandbox allow-downloads";

type LinkWorkspace = { id: string; slug: string };

export function linkDestination(link: WorkspaceLink, workspace: LinkWorkspace): string | null {
  if (validateLinkUrl(link.urlTemplate, Boolean(link.projectId))) return null;
  return expandLinkUrl(link.urlTemplate, {
    workspaceSlug: workspace.slug,
    workspaceId: workspace.id,
    projectId: link.projectId ?? undefined,
  });
}

export function EmbeddedLinkPanel({ link, workspace, page, trailing }: {
  link: WorkspaceLink;
  workspace: LinkWorkspace;
  page?: boolean;
  trailing?: ReactNode;
}) {
  const { t } = useT("settings");
  const url = linkDestination(link, workspace);
  if (!url || link.openMode !== "embed") {
    return <CollectionPageState icon={FileQuestion} title={t(($) => $.links.not_found)} />;
  }
  const Heading = page ? "h1" : "h2";
  const header = (
    <>
      <div className="flex min-w-0 flex-1 items-center gap-2">
        <LinkIcon icon={link.icon} />
        <Heading className="truncate text-body font-medium">{link.name}</Heading>
      </div>
      <Button
        variant="ghost"
        size="icon-sm"
        className="@min-[480px]/link-panel:hidden"
        aria-label={t(($) => $.links.open)}
        onClick={() => openExternal(url)}
      >
        <ExternalLink />
      </Button>
      {trailing}
    </>
  );
  return (
    <div className="@container/link-panel flex min-h-0 min-w-0 flex-1 flex-col">
      {page ? <PageHeader>{header}</PageHeader> : (
        <header className="flex h-12 shrink-0 items-center gap-2 border-b px-3">{header}</header>
      )}
      <iframe
        key={link.allowSameOrigin === true ? "trusted-session" : "isolated-session"}
        title={link.name}
        src={url}
        sandbox={LINK_SANDBOX + (link.allowSameOrigin === true ? " allow-same-origin" : "")}
        referrerPolicy="no-referrer"
        className="min-h-0 w-full flex-1 border-0"
      />
      <div className="flex shrink-0 flex-wrap items-center gap-2 border-t p-3 text-caption text-muted-foreground max-md:pr-14">
        <p className="min-w-0 flex-1">{t(($) => $.links.fallback)}</p>
        <Button variant="outline" size="sm" className="hidden @min-[480px]/link-panel:inline-flex" onClick={() => openExternal(url)}>
          <ExternalLink />
          {t(($) => $.links.open)}
        </Button>
      </div>
    </div>
  );
}
