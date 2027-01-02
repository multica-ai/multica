"use client";

import { useQuery } from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import { useCurrentWorkspace } from "@multica/core/paths";
import { linkListOptions } from "@multica/core/links";
import { Link, FileQuestion } from "@multica/ui/icons";
import { CollectionPageState } from "../layout/collection-page";
import { useNavigation } from "../navigation";
import { useT } from "../i18n";
import { EmbeddedLinkPanel } from "./components/embedded-link-panel";

export { LINK_SANDBOX } from "./components/embedded-link-panel";

export function EmbeddedLinkPage({ id }: { id: string }) {
  const { t } = useT("settings");
  const wsId = useWorkspaceId();
  const workspace = useCurrentWorkspace();
  const navigation = useNavigation();
  const projectId = navigation.searchParams.get("project") || undefined;
  const { data: links = [], isLoading, isError } = useQuery(linkListOptions(wsId, projectId));

  if (isLoading) return <CollectionPageState icon={Link} title={t(($) => $.links.loading)} />;
  if (isError) {
    return <CollectionPageState icon={Link} tone="destructive" title={t(($) => $.links.load_failed)} />;
  }

  const link = links.find((entry) => entry.id === id);
  if (!link || !workspace) {
    return <CollectionPageState icon={FileQuestion} title={t(($) => $.links.not_found)} />;
  }

  return <EmbeddedLinkPanel link={link} workspace={workspace} page />;
}
