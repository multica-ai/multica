"use client";

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import { api } from "@multica/core/api";
import { useConfigStore } from "@multica/core/config";
import { issueTasksOptions } from "@multica/core/issues/queries";
import { Button, buttonVariants } from "@multica/ui/components/ui/button";
import { ArrowUpRight, FileText, FolderOpen } from "@multica/ui/icons";
import { useT } from "../../i18n";

export function GoogleDrivePublications({ issueId, active, preparing, canRun }: {
  issueId: string;
  active: boolean;
  preparing: boolean;
  canRun: boolean;
}) {
  const { t } = useT("settings");
  const enabled = useConfigStore((state) => state.googleDriveAvailable);
  const queryClient = useQueryClient();
  const query = useQuery({
    queryKey: ["google-drive-publications", issueId],
    queryFn: () => api.listIssueGoogleDrivePublications(issueId),
    enabled,
    refetchInterval: (result) => active || result.state.data?.publications.some(
      (item) => item.state === "publishing" || item.retry_requested,
    ) ? 4000 : undefined,
  });
  const continueRun = useMutation({
    mutationFn: (runId: string) => api.rerunIssue(issueId, runId),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: issueTasksOptions(issueId).queryKey }),
  });
  const retry = useMutation({
    mutationFn: (runId: string) => api.retryGoogleDrivePublication(issueId, runId),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["google-drive-publications", issueId] }),
  });

  useEffect(() => {
    if (enabled && !active) {
      void queryClient.invalidateQueries({ queryKey: ["google-drive-publications", issueId] });
    }
  }, [active, enabled, issueId, queryClient]);

  if (!enabled || !query.data?.attached) return null;
  const { publications } = query.data;
  const issueFolder = publications.find((item) => item.issue_folder_id)?.issue_folder_id;
  return (
    <section aria-label={t(($) => $.google_drive.title)} className="mt-2 space-y-1 border-t border-surface-border px-2 py-2">
      <div className="flex flex-wrap items-center justify-between gap-1 px-2">
        <h3 className="flex min-h-6 items-center gap-2 text-caption font-medium">
          <FolderOpen aria-hidden="true" className="size-3.5 text-muted-foreground" />
          {t(($) => $.google_drive.title)}
        </h3>
        {issueFolder && (
          <a
            href={`https://drive.google.com/drive/folders/${encodeURIComponent(issueFolder)}`}
            target="_blank"
            rel="noreferrer"
            className={buttonVariants({ variant: "ghost", size: "xs", className: "text-muted-foreground" })}
          >
            {t(($) => $.google_drive.open_drive)}
            <ArrowUpRight aria-hidden="true" className="size-3" />
          </a>
        )}
      </div>
      {preparing && (
        <p role="status" className="px-2 py-1 text-caption text-muted-foreground">
          {t(($) => $.google_drive.preparing_inputs)}
        </p>
      )}
      {!preparing && publications.length === 0 && (
        <p className="px-2 py-1 text-caption text-muted-foreground">{t(($) => $.google_drive.no_outputs)}</p>
      )}
      {publications.length > 0 && (
        <ul className="max-h-64 divide-y divide-surface-border overflow-y-auto overscroll-contain">
          {publications.map((item) => (
            <li key={item.run_id} className="space-y-1 px-2 py-1.5 text-caption">
              <div className="flex flex-wrap items-center justify-between gap-1.5">
                {item.state === "published" && item.run_folder_id ? (
                  <a
                    href={`https://drive.google.com/drive/folders/${encodeURIComponent(item.run_folder_id)}`}
                    target="_blank"
                    rel="noreferrer"
                    className="inline-flex items-center gap-1 break-all font-medium hover:underline"
                  >
                    {item.run_number ? t(($) => $.google_drive.run_label, { number: item.run_number }) : item.run_id}
                    <ArrowUpRight aria-hidden="true" className="size-3 shrink-0" />
                  </a>
                ) : (
                  <span className="break-all font-medium">
                    {item.run_number ? t(($) => $.google_drive.run_label, { number: item.run_number }) : item.run_id}
                  </span>
                )}
                <span className={item.state === "failed" ? "text-destructive" : "text-muted-foreground"}>
                  {item.state === "published"
                    ? t(($) => $.google_drive.published)
                    : item.retry_requested
                      ? t(($) => $.google_drive.retry_queued)
                      : item.state === "failed"
                        ? t(($) => $.google_drive.publish_failed)
                        : t(($) => $.google_drive.publishing)}
                </span>
              </div>
              {item.run_number && (
                <p className="break-all text-muted-foreground tabular-nums">{item.run_id}</p>
              )}
              {item.state === "published" && item.files.length > 0 && (
                <ul className="space-y-0.5">
                  {item.files.map((file) => (
                    <li key={file.path} className="min-w-0">
                      <a
                        href={`https://drive.google.com/open?id=${encodeURIComponent(file.drive_id)}`}
                        target="_blank"
                        rel="noreferrer"
                        className="flex min-h-6 min-w-0 items-center gap-1.5 rounded-xs text-muted-foreground hover:bg-surface-hover hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                        title={file.path}
                      >
                        <FileText aria-hidden="true" className="size-3.5 shrink-0" />
                        <span className="truncate">{file.path}</span>
                      </a>
                    </li>
                  ))}
                </ul>
              )}
              {item.state === "published" && canRun && (
                <Button size="xs" variant="outline" disabled={continueRun.isPending} onClick={() => continueRun.mutate(item.run_id)}>
                  {t(($) => $.google_drive.continue_run)}
                </Button>
              )}
              {item.state === "failed" && !item.retry_requested && canRun && (
                <Button size="xs" variant="outline" disabled={retry.isPending} onClick={() => retry.mutate(item.run_id)}>
                  {t(($) => $.google_drive.retry_publish)}
                </Button>
              )}
            </li>
          ))}
        </ul>
      )}
      {continueRun.isError && (
        <p role="alert" className="break-words px-2 text-caption text-destructive">
          {continueRun.error instanceof Error ? continueRun.error.message : t(($) => $.google_drive.error)}
        </p>
      )}
      {retry.isError && (
        <p role="alert" className="break-words px-2 text-caption text-destructive">
          {retry.error instanceof Error ? retry.error.message : t(($) => $.google_drive.error)}
        </p>
      )}
    </section>
  );
}
