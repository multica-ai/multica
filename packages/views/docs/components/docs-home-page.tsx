"use client";
import { useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { docTreeOptions, useCreateDoc } from "@multica/core/docs";
import {
  AlertCircle,
  FileQuestion,
  FileText,
  Folder,
  Plus,
} from "@multica/ui/icons";
import { Button, buttonVariants } from "@multica/ui/components/ui/button";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { PageHeader } from "../../layout/page-header";
import { CollectionPageState } from "../../layout/collection-page";
import { AppLink, useNavigation } from "../../navigation";
import { useT } from "../../i18n";
import { toast } from "sonner";
import { EMPTY_HANDOFF_BOARD } from "./handoff-board-model";

import { usePrefetchDoc, useWarmDocPage } from "./use-prefetch-doc";
import { DocNameDialog, useNewDoc, type DocNameForm } from "./doc-tree";
import { DocsIntro } from "./docs-intro";

export function DocsHomePage({
  folderId = null,
}: {
  folderId?: string | null;
}) {
  const { t } = useT("docs");
  const wsId = useWorkspaceId();
  const p = useWorkspacePaths();
  const tree = useQuery(docTreeOptions(wsId));
  const createDoc = useCreateDoc();
  const { push } = useNavigation();
  async function createBoard() {
    try {
      const board = await createDoc.mutateAsync({
        title: t(($) => $.board.title),
        folderId,
        content: EMPTY_HANDOFF_BOARD,
      });
      push(p.docDetail(board.id));
    } catch (error) {
      toast.error(error instanceof Error ? error.message : t(($) => $.errors.save));
    }
  }
  const prefetchDoc = usePrefetchDoc();
  const { newDoc, pending: creatingDoc } = useNewDoc();
  const [form, setForm] = useState<DocNameForm | null>(null);
  const folders =
    tree.data?.folders.filter((f) => f.parentId === folderId) ?? [];
  const docs = tree.data?.docs.filter((d) => d.folderId === folderId) ?? [];
  useWarmDocPage(docs[0]?.id ?? tree.data?.docs[0]?.id);
  const folder = folderId
    ? tree.data?.folders.find((f) => f.id === folderId)
    : undefined;
  const missingFolder = !!folderId && !!tree.data && !folder;
  const empty = !!tree.data && !folders.length && !docs.length;
  const headerTitle = folder?.title ?? t(($) => $.kb);

  let body: ReactNode;
  if (tree.isError) {
    body = (
      <CollectionPageState
        role="alert"
        tone="destructive"
        icon={AlertCircle}
        title={t(($) => $.page.load_error.title)}
        description={
          tree.error instanceof Error && tree.error.message
            ? tree.error.message
            : t(($) => $.page.load_error.fallback)
        }
        actions={
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => void tree.refetch()}
          >
            {t(($) => $.editor.retry)}
          </Button>
        }
      />
    );
  } else if (missingFolder) {
    body = (
      <CollectionPageState
        icon={FileQuestion}
        title={t(($) => $.page.folder_not_found.title)}
        description={t(($) => $.page.folder_not_found.description)}
        actions={
          <AppLink
            href={p.docs()}
            className={buttonVariants({ variant: "outline", size: "sm" })}
          >
            {t(($) => $.kb)}
          </AppLink>
        }
      />
    );
  } else if (empty && !folder) {
    body = <DocsIntro onCreate={() => void newDoc(null)} creating={creatingDoc} />;
  } else if (empty && folder) {
    body = (
      <CollectionPageState
        icon={Folder}
        title={t(($) => $.page.folder_empty.title)}
        description={t(($) => $.page.folder_empty.description, {
          title: folder.title,
        })}
        actions={
          <>
            <Button
              type="button"
              size="sm"
              disabled={creatingDoc}
              onClick={() => void newDoc(folder.id)}
            >
              <Plus aria-hidden="true" />
              {t(($) => $.actions.new_doc)}
            </Button>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => setForm({ kind: "folder", parentId: folder.id })}
            >
              <Folder aria-hidden="true" />
              {t(($) => $.actions.new_folder)}
            </Button>
          </>
        }
      />
    );
  }

  return (
    <div className="flex h-full min-h-0 flex-col">
      <PageHeader>
        <TruncatedTooltip content={headerTitle} side="bottom" focusable>
          <h1 className="min-w-0 truncate text-body font-medium">
            {headerTitle}
          </h1>
        </TruncatedTooltip>
        <Button className="ml-auto" size="sm" variant="outline" disabled={createDoc.isPending} onClick={createBoard}>
          {t(($) => $.board.new)}
        </Button>
      </PageHeader>
      {body ? (
        <div className="flex min-h-0 flex-1 flex-col overflow-auto">{body}</div>
      ) : (
        <div className="min-h-0 flex-1 overflow-auto p-6">
          <div className="mx-auto max-w-3xl">
            {tree.isPending ? (
              t(($) => $.history.loading)
            ) : (
              <ul>
                {folders.map((f) => (
                  <li key={f.id}>
                    <TruncatedTooltip content={f.title}>
                      <AppLink
                        href={p.docFolder(f.id)}
                        className="flex items-center gap-3 rounded-md p-3 text-body hover:bg-surface-hover"
                      >
                        <Folder className="size-4 shrink-0" />
                        <span className="min-w-0 truncate">{f.title}</span>
                      </AppLink>
                    </TruncatedTooltip>
                  </li>
                ))}
                {docs.map((d) => {
                  const title = d.title || t(($) => $.untitled);
                  return (
                    <li key={d.id}>
                      <TruncatedTooltip content={title}>
                        <AppLink
                          href={p.docDetail(d.id)}
                          {...prefetchDoc(d.id)}
                          className="flex items-center gap-3 rounded-md p-3 text-body hover:bg-surface-hover"
                        >
                          <FileText className="size-4 shrink-0" />
                          <span className="min-w-0 truncate">{title}</span>
                        </AppLink>
                      </TruncatedTooltip>
                    </li>
                  );
                })}
              </ul>
            )}
          </div>
        </div>
      )}
      <DocNameDialog form={form} onClose={() => setForm(null)} />
    </div>
  );
}
