"use client";
import { useState } from "react";
import { motion } from "motion/react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { useReducedMotion } from "@multica/core/appearance";
import { Button } from "@multica/ui/components/ui/button";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { Toggle } from "@multica/ui/components/ui/toggle";
import { UI_EASE_OUT } from "@multica/ui/lib/motion";
import {
  docDetailOptions,
  docVersionsOptions,
  docVersionOptions,
  isDocNotFound,
  useUpdateDoc,
} from "@multica/core/docs";
import { useWorkspaceId } from "@multica/core/hooks";
import type { DocVersion } from "@multica/core/types";
import { useWorkspacePaths } from "@multica/core/paths";
import { useActorName } from "@multica/core/workspace/hooks";
import { ReadonlyContent } from "../../editor";
import { BreadcrumbHeader } from "../../layout/breadcrumb-header";
import { AppLink, useNavigation } from "../../navigation";
import { useLocale, useT } from "../../i18n";
import { DocNotFound } from "./doc-not-found";
import { DocVersionDiff } from "./doc-version-diff";

const diffSide = (v: DocVersion) => ({ title: v.title, content: v.content ?? "" });

export function DocHistoryPage({ docId }: { docId: string }) {
  const { t } = useT("docs");
  const locale = useLocale();
  const reduceMotion = useReducedMotion();
  const wsId = useWorkspaceId();
  const p = useWorkspacePaths();
  const { push } = useNavigation();
  const { getActorName } = useActorName();
  const doc = useQuery(docDetailOptions(wsId, docId));
  const versions = useQuery(docVersionsOptions(wsId, docId));
  const [selected, setSelected] = useState<number | null>(null);
  const number = selected ?? versions.data?.[0]?.number ?? 1;
  const selectedVersion = versions.data?.find((v) => v.number === number);
  const version = useQuery({
    ...docVersionOptions(wsId, docId, number),
    enabled: !!versions.data?.length,
  });
  // Compared with the version before it unless the reader picks another one.
  const [showChanges, setShowChanges] = useState(false);
  const [compareWith, setCompareWith] = useState<number | null>(null);
  const others = versions.data?.filter((v) => v.number !== number) ?? [];
  const compareNumber = compareWith ?? others.find((v) => v.number < number)?.number ?? null;
  const compared = useQuery({
    ...docVersionOptions(wsId, docId, compareNumber ?? 0),
    enabled: showChanges && compareNumber !== null,
  });
  const update = useUpdateDoc();
  const restore = async () => {
    if (!doc.data || !version.data) return;
    try {
      await update.mutateAsync({
        id: docId,
        baseRevision: doc.data.revision,
        action: "restore",
        actionRef: number,
      });
      push(p.docDetail(docId));
    } catch (error) {
      toast.error(
        error instanceof Error ? error.message : t(($) => $.errors.save),
      );
      void doc.refetch();
    }
  };
  if (isDocNotFound(doc.error)) return <DocNotFound docId={docId} />;
  return (
    <div className="flex h-full min-h-0 flex-col">
      <BreadcrumbHeader
        segments={[
          { href: p.docs(), label: t(($) => $.kb) },
          {
            href: p.docDetail(docId),
            label: doc.data?.title || t(($) => $.untitled),
            className: "min-w-0 max-w-72 truncate",
          },
        ]}
        leaf={<span className="shrink-0">{t(($) => $.history.title)}</span>}
      />
      <div className="flex min-h-0 flex-1 flex-col md:flex-row">
        <div className="max-h-52 shrink-0 overflow-auto border-b p-3 md:max-h-none md:w-60 md:border-r md:border-b-0">
          {versions.isError ? (
            <Button onClick={() => void versions.refetch()}>
              {t(($) => $.editor.retry)}
            </Button>
          ) : (
            versions.data?.map((v) => (
              <button
                type="button"
                key={v.number}
                onClick={() => {
                  setSelected(v.number);
                  setCompareWith(null);
                }}
                aria-pressed={number === v.number}
                className={`mb-1 block w-full rounded-md p-3 text-left text-body transition-colors ${number === v.number ? "bg-surface-selected text-surface-selected-foreground" : "hover:bg-surface-hover"}`}
              >
                <span className="font-medium">
                  {t(($) => $.version_number, { number: v.number })}
                </span>
                <span className="ml-2 text-caption">
                  {v.number === doc.data?.versionCount
                    ? t(($) => $.history.current)
                    : ""}
                </span>
                <span className="mt-1 block truncate text-caption">
                  {(v.contributors.length > 1
                    ? v.contributors
                    : [{ type: v.authorType, id: v.authorId }]
                  )
                    .map((c) => getActorName(c.type, c.id))
                    .join(", ")}
                </span>
                {v.message && (
                  <span className="block truncate text-caption text-muted-foreground">
                    {v.message}
                  </span>
                )}
                {v.docThreadId && (
                  <span className="block truncate text-caption text-muted-foreground">
                    {v.docThreadQuote?.trim()
                      ? t(($) => $.history.from_discussion, { quote: v.docThreadQuote })
                      : t(($) => $.history.from_doc_discussion)}
                  </span>
                )}
                <span className="block text-caption text-muted-foreground">
                  {new Date(v.updatedAt).toLocaleString(locale)}
                </span>
              </button>
            ))
          )}
        </div>
        <div className="min-h-0 min-w-0 flex-1 overflow-auto p-6">
          <div className="mx-auto max-w-3xl">
            {version.isError || (!version.isPending && !version.data) ? (
              <Button onClick={() => void version.refetch()}>
                {t(($) => $.editor.retry)}
              </Button>
            ) : version.data ? (
              <motion.div
                key={version.data.number}
                initial={reduceMotion ? false : { opacity: 0 }}
                animate={{ opacity: 1 }}
                transition={{ duration: reduceMotion ? 0 : 0.12, ease: UI_EASE_OUT }}
              >
                <div className="mb-6 flex flex-wrap items-start gap-3">
                  <h1 className="min-w-0 grow basis-60 text-display-sm font-semibold leading-snug wrap-anywhere">
                    {version.data.title || t(($) => $.untitled)}
                  </h1>
                  <div className="flex shrink-0 gap-2">
                    {others.length > 0 && (
                      <Toggle
                        variant="outline"
                        size="sm"
                        pressed={showChanges}
                        onPressedChange={setShowChanges}
                      >
                        {t(($) => $.history.show_changes)}
                      </Toggle>
                    )}
                    <Button
                      variant="outline"
                      size="sm"
                      disabled={
                        update.isPending ||
                        !doc.data ||
                        number === doc.data.versionCount ||
                        version.data.content === undefined
                      }
                      onClick={() => void restore()}
                    >
                      {t(($) => $.history.restore)}
                    </Button>
                  </div>
                </div>
                {selectedVersion?.docThreadId && (
                  <AppLink
                    href={`${p.docDetail(docId)}?thread=${encodeURIComponent(selectedVersion.docThreadId)}`}
                    className="-mt-4 mb-6 block truncate text-caption text-muted-foreground hover:text-foreground hover:underline"
                  >
                    {selectedVersion.docThreadQuote?.trim()
                      ? t(($) => $.history.from_discussion, { quote: selectedVersion.docThreadQuote })
                      : t(($) => $.history.from_doc_discussion)}
                  </AppLink>
                )}
                {showChanges && others.length > 0 ? (
                  <>
                    <div className="mb-6 flex items-center gap-2 text-caption text-muted-foreground">
                      <span>{t(($) => $.history.compare_with)}</span>
                      <Select
                        items={others.map((v) => ({
                          value: String(v.number),
                          label: t(($) => $.version_number, { number: v.number }),
                        }))}
                        value={compareNumber === null ? null : String(compareNumber)}
                        onValueChange={(next) => next && setCompareWith(Number(next))}
                      >
                        <SelectTrigger size="sm" aria-label={t(($) => $.history.compare_with)}>
                          <SelectValue>
                            {compareNumber === null
                              ? "-"
                              : t(($) => $.version_number, { number: compareNumber })}
                          </SelectValue>
                        </SelectTrigger>
                        <SelectContent>
                          {others.map((v) => (
                            <SelectItem key={v.number} value={String(v.number)}>
                              {t(($) => $.version_number, { number: v.number })}
                            </SelectItem>
                          ))}
                        </SelectContent>
                      </Select>
                    </div>
                    {compareNumber === null ? (
                      <p className="text-body text-muted-foreground">
                        {t(($) => $.history.first_version)}
                      </p>
                    ) : compared.isError || (!compared.isPending && !compared.data) ? (
                      <Button onClick={() => void compared.refetch()}>
                        {t(($) => $.editor.retry)}
                      </Button>
                    ) : compared.data ? (
                      // Always read from the older version to the newer one.
                      <DocVersionDiff
                        key={`${compareNumber}:${number}`}
                        {...(compareNumber < number
                          ? { before: diffSide(compared.data), after: diffSide(version.data) }
                          : { before: diffSide(version.data), after: diffSide(compared.data) })}
                      />
                    ) : (
                      t(($) => $.history.loading)
                    )}
                  </>
                ) : (
                  <ReadonlyContent content={version.data.content ?? ""} />
                )}
              </motion.div>
            ) : (
              t(($) => $.history.loading)
            )}
          </div>
        </div>
      </div>
    </div>
  );
}
