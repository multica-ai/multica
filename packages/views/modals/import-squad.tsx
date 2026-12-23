"use client";

import { useEffect, useMemo, useRef, useState, type ChangeEvent, type DragEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  AlertCircle,
  Check,
  ChevronDown,
  FileArchive,
  FolderOpen,
  Loader2,
  Sparkles,
  X,
} from "@multica/ui/icons";
import { toast } from "sonner";
import { api } from "@multica/core/api";
import { useWorkspacePresenceMap } from "@multica/core/agents/use-agent-presence";
import { useWorkspaceId } from "@multica/core/hooks";
import { isMikaAgent } from "@multica/core/onboarding";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import {
  buildSquadImportIssuePayload,
  parseGitHubSquadUrl,
  prepareSquadArchiveFromDataTransfer,
  prepareSquadArchiveFromPickerFiles,
  wrapExistingSquadArchive,
  type PreparedSquadArchive,
  type PreparedSquadArchiveError,
} from "@multica/core/squads";
import { issueKeys } from "@multica/core/issues/queries";
import { agentListOptions } from "@multica/core/workspace/queries";
import type { Agent } from "@multica/core/types";
import type { AgentPresenceDetail } from "@multica/core/agents";
import {
  Dialog,
  DialogContent,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { cn } from "@multica/ui/lib/utils";
import { ActorAvatar } from "../common/actor-avatar";
import { useNavigation } from "../navigation";
import { useT } from "../i18n";

type ImportSourceMode = "local" | "github";

function formatFileSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${Math.max(1, Math.round(bytes / 1024))} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

function isAgentOnline(
  agent: Agent,
  presenceByAgent: Map<string, AgentPresenceDetail>,
): boolean {
  return presenceByAgent.get(agent.id)?.availability === "online";
}

function pickDefaultImportAgent(
  agents: Agent[],
  presenceByAgent: Map<string, AgentPresenceDetail>,
): Agent | null {
  const online = agents
    .filter(
      (a) => !a.archived_at && !!a.runtime_id && isAgentOnline(a, presenceByAgent),
    )
    .sort((a, b) => {
      const aMika = isMikaAgent(a) ? 0 : 1;
      const bMika = isMikaAgent(b) ? 0 : 1;
      if (aMika !== bMika) return aMika - bMika;
      return a.name.localeCompare(b.name);
    });
  return online[0] ?? null;
}

export function ImportSquadModal({
  open = true,
  onClose,
  onOpenChangeComplete,
  data,
}: {
  open?: boolean;
  onClose: () => void;
  onOpenChangeComplete?: (open: boolean) => void;
  data?: Record<string, unknown> | null;
}) {
  const { t } = useT("squads");
  const wsId = useWorkspaceId();
  const wsPaths = useWorkspacePaths();
  const router = useNavigation();
  const queryClient = useQueryClient();

  const initialFile = data?.initialFile instanceof File ? data.initialFile : null;
  const initialSquadName =
    typeof data?.squadName === "string" ? data.squadName : "";
  const sourceWorkspaceName =
    typeof data?.sourceWorkspaceName === "string" ? data.sourceWorkspaceName : "";
  const initialMode: ImportSourceMode =
    data?.initialMode === "github" && !initialFile ? "github" : "local";

  const { data: agents = [], isPending: agentsLoading } = useQuery(
    agentListOptions(wsId),
  );
  const { byAgent: presenceByAgent, loading: presenceLoading } =
    useWorkspacePresenceMap(wsId);

  const eligibleAgents = useMemo(() => {
    const active = agents.filter((a) => !a.archived_at && !!a.runtime_id);
    return [...active].sort((a, b) => {
      const aOnline = isAgentOnline(a, presenceByAgent) ? 0 : 1;
      const bOnline = isAgentOnline(b, presenceByAgent) ? 0 : 1;
      if (aOnline !== bOnline) return aOnline - bOnline;
      const aMika = isMikaAgent(a) ? 0 : 1;
      const bMika = isMikaAgent(b) ? 0 : 1;
      if (aMika !== bMika) return aMika - bMika;
      return a.name.localeCompare(b.name);
    });
  }, [agents, presenceByAgent]);

  const onlineAgents = useMemo(
    () => eligibleAgents.filter((a) => isAgentOnline(a, presenceByAgent)),
    [eligibleAgents, presenceByAgent],
  );

  const defaultAgent = useMemo(
    () => pickDefaultImportAgent(agents, presenceByAgent),
    [agents, presenceByAgent],
  );

  const [mode, setMode] = useState<ImportSourceMode>(initialMode);
  const [prepared, setPrepared] = useState<PreparedSquadArchive | null>(() => {
    if (!initialFile) return null;
    const wrapped = wrapExistingSquadArchive(initialFile);
    if (wrapped.ok && initialSquadName) {
      return {
        ...wrapped,
        preview: { ...wrapped.preview, squadName: initialSquadName },
      };
    }
    return wrapped;
  });
  const [preparing, setPreparing] = useState(false);
  const [dragging, setDragging] = useState(false);
  const [githubUrl, setGithubUrl] = useState("");
  const [selectedAgentId, setSelectedAgentId] = useState("");
  const [agentPickerOpen, setAgentPickerOpen] = useState(false);
  const [customization, setCustomization] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");

  const archiveInputRef = useRef<HTMLInputElement>(null);
  const folderInputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    const selectedStillOnline = onlineAgents.some((a) => a.id === selectedAgentId);
    if (!selectedStillOnline) {
      setSelectedAgentId(defaultAgent?.id ?? "");
    }
  }, [selectedAgentId, onlineAgents, defaultAgent]);

  const bindDirectoryInput = (el: HTMLInputElement | null) => {
    folderInputRef.current = el;
    if (!el) return;
    el.setAttribute("webkitdirectory", "");
    el.setAttribute("directory", "");
  };

  const selectedAgent = useMemo(
    () => onlineAgents.find((a) => a.id === selectedAgentId) ?? defaultAgent,
    [onlineAgents, selectedAgentId, defaultAgent],
  );

  const archiveErrorText = (err: PreparedSquadArchiveError) =>
    ({
      missing_squad_md: t(($) => $.import_dialog.error_missing_squad_md),
      empty: t(($) => $.import_dialog.error_empty),
      too_large: t(($) => $.import_dialog.error_too_large),
      too_many_files: t(($) => $.import_dialog.error_too_many_files),
      invalid_extension: t(($) => $.import_dialog.error_invalid_extension),
      unreadable: t(($) => $.import_dialog.error_unreadable),
    })[err];

  const handleArchivePicked = (e: ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file) return;
    setError("");
    setPrepared(wrapExistingSquadArchive(file));
  };

  const handleFolderPicked = async (e: ChangeEvent<HTMLInputElement>) => {
    const files = Array.from(e.target.files ?? []);
    e.target.value = "";
    if (files.length === 0) return;
    setError("");
    setPreparing(true);
    try {
      const result = await prepareSquadArchiveFromPickerFiles(files);
      setPrepared(result);
    } finally {
      setPreparing(false);
    }
  };

  const handleDrop = async (e: DragEvent<HTMLDivElement>) => {
    e.preventDefault();
    setDragging(false);
    if (preparing || submitting) return;
    setError("");
    setMode("local");
    setPreparing(true);
    try {
      const result = await prepareSquadArchiveFromDataTransfer(e.dataTransfer);
      if (result) {
        setPrepared(result);
      }
    } finally {
      setPreparing(false);
    }
  };

  const parsedGithub = useMemo(() => parseGitHubSquadUrl(githubUrl), [githubUrl]);

  const githubInlineError = useMemo(() => {
    if (mode !== "github" || !githubUrl.trim() || parsedGithub.ok) return "";
    return parsedGithub.reason === "credentials"
      ? t(($) => $.import_dialog.error_github_url_credentials)
      : t(($) => $.import_dialog.error_invalid_github_url);
  }, [mode, githubUrl, parsedGithub, t]);

  const availabilityLoading = agentsLoading || presenceLoading;
  const hasValidSource =
    mode === "local" ? !!prepared?.ok : parsedGithub.ok;
  const canSubmit =
    hasValidSource &&
    !!selectedAgent &&
    !availabilityLoading &&
    !preparing &&
    !submitting;

  const handleSubmit = async () => {
    if (!canSubmit || !selectedAgent) return;
    setSubmitting(true);
    setError("");
    try {
      let attachmentId: string | null = null;
      let squadName = "Squad";
      let source:
        | {
            kind: "attachment";
            filename: string;
            attachmentId: string;
            attachmentUrl: string;
          }
        | { kind: "github"; url: string };

      if (mode === "local") {
        if (!prepared?.ok) return;
        const uploaded = await api.uploadFile(prepared.file);
        attachmentId = uploaded.id;
        squadName = prepared.preview.squadName;
        source = {
          kind: "attachment",
          filename: uploaded.filename || prepared.preview.filename,
          attachmentId: uploaded.id,
          attachmentUrl:
            uploaded.markdown_url || uploaded.url || uploaded.download_url,
        };
      } else {
        if (!parsedGithub.ok) {
          setError(
            parsedGithub.reason === "credentials"
              ? t(($) => $.import_dialog.error_github_url_credentials)
              : t(($) => $.import_dialog.error_invalid_github_url),
          );
          setSubmitting(false);
          return;
        }
        squadName = parsedGithub.displayName;
        source = {
          kind: "github",
          url: parsedGithub.normalizedUrl,
        };
      }

      const { title, description } = buildSquadImportIssuePayload({
        squadName,
        titlePrefix: t(($) => $.import_dialog.issue_title_prefix),
        source,
        sourceWorkspaceName: sourceWorkspaceName || undefined,
        customization,
      });

      const issue = await api.createIssue({
        title,
        description,
        status: "todo",
        assignee_type: "agent",
        assignee_id: selectedAgent.id,
        attachment_ids: attachmentId ? [attachmentId] : undefined,
      });

      queryClient.invalidateQueries({ queryKey: issueKeys.all(wsId) });
      toast.success(t(($) => $.import_dialog.toast_created));
      onClose();
      router.push(wsPaths.issueDetail(issueRouteRef(issue)));
    } catch (err) {
      setError(
        err instanceof Error && err.message
          ? err.message
          : t(($) => $.import_dialog.toast_failed),
      );
      setSubmitting(false);
    }
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(nextOpen) => {
        if (!nextOpen && !submitting) onClose();
      }}
      onOpenChangeComplete={onOpenChangeComplete}
    >
      <DialogContent
        showCloseButton={false}
        className="flex !h-auto !max-h-[85%] !w-full !max-w-[500px] flex-col gap-0 overflow-hidden p-0"
      >
        {/* Hidden file inputs */}
        <input
          ref={archiveInputRef}
          type="file"
          accept=".squad,.zip,application/zip"
          className="sr-only"
          tabIndex={-1}
          aria-hidden
          onChange={handleArchivePicked}
        />
        <input
          ref={bindDirectoryInput}
          type="file"
          multiple
          className="sr-only"
          tabIndex={-1}
          aria-hidden
          onChange={(e) => void handleFolderPicked(e)}
        />

        {/* Header */}
        <div className="flex shrink-0 items-start justify-between gap-3 border-b px-5 pt-4 pb-3">
          <div className="min-w-0">
            <DialogTitle className="truncate text-title-sm font-medium">
              {t(($) => $.import_dialog.title)}
            </DialogTitle>
            <p className="mt-0.5 text-caption text-muted-foreground">
              {t(($) => $.import_dialog.description)}
            </p>
          </div>
          <button
            type="button"
            disabled={submitting}
            onClick={onClose}
            aria-label={t(($) => $.import_dialog.cancel)}
            className="rounded-sm p-1 text-faint-foreground transition-colors hover:bg-accent/60 hover:text-muted-foreground"
          >
            <X className="size-3.5" />
          </button>
        </div>

        {/* Body */}
        <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-5 py-4">
          {/* 1. Source */}
          <div className="space-y-2">
            <div className="flex items-center justify-between gap-2">
              <Label className="text-caption font-medium text-foreground">
                {t(($) => $.import_dialog.source_label)}
              </Label>
              <div
                role="tablist"
                className="flex items-center gap-0.5 rounded-lg bg-muted p-0.5 text-micro"
              >
                <button
                  type="button"
                  role="tab"
                  aria-selected={mode === "local"}
                  disabled={submitting}
                  onClick={() => {
                    setMode("local");
                    setError("");
                  }}
                  className={cn(
                    "rounded-md px-2 py-0.5 transition-colors",
                    mode === "local"
                      ? "bg-surface font-medium text-foreground shadow-surface"
                      : "text-muted-foreground hover:text-foreground",
                  )}
                >
                  {t(($) => $.import_dialog.tab_local)}
                </button>
                <button
                  type="button"
                  role="tab"
                  aria-selected={mode === "github"}
                  disabled={submitting}
                  onClick={() => {
                    setMode("github");
                    setError("");
                  }}
                  className={cn(
                    "rounded-md px-2 py-0.5 transition-colors",
                    mode === "github"
                      ? "bg-surface font-medium text-foreground shadow-surface"
                      : "text-muted-foreground hover:text-foreground",
                  )}
                >
                  {t(($) => $.import_dialog.tab_github)}
                </button>
              </div>
            </div>

            {mode === "local" ? (
              <div
                onDragOver={(e) => {
                  e.preventDefault();
                  setDragging(true);
                }}
                onDragLeave={() => setDragging(false)}
                onDrop={(e) => void handleDrop(e)}
                className={cn(
                  "rounded-lg border transition-colors",
                  dragging
                    ? "border-primary bg-primary/5"
                    : "border-border bg-muted/25",
                )}
              >
                {prepared?.ok ? (
                  <div className="flex items-center justify-between gap-3 px-3 py-2.5">
                    <div className="flex min-w-0 items-center gap-2.5">
                      <div className="flex size-8 shrink-0 items-center justify-center rounded-md border border-border bg-surface text-muted-foreground">
                        <FileArchive className="size-4" />
                      </div>
                      <div className="min-w-0">
                        <div className="truncate font-mono text-label font-medium text-foreground">
                          {prepared.preview.filename}
                        </div>
                        <div className="truncate text-caption text-muted-foreground">
                          {formatFileSize(prepared.preview.sizeBytes)}
                          {sourceWorkspaceName
                            ? ` · ${t(($) => $.import_dialog.from_workspace, { workspace: sourceWorkspaceName })}`
                            : prepared.preview.fileCount != null
                              ? ` · ${t(($) => $.import_dialog.file_count, { count: prepared.preview.fileCount })}`
                              : ""}
                        </div>
                      </div>
                    </div>
                    <Button
                      type="button"
                      variant="ghost"
                      size="xs"
                      disabled={submitting}
                      onClick={() => setPrepared(null)}
                    >
                      {t(($) => $.import_dialog.replace_file)}
                    </Button>
                  </div>
                ) : (
                  <div className="space-y-2.5 p-3">
                    <div className="grid grid-cols-2 gap-2">
                      <Button
                        type="button"
                        variant="outline"
                        size="sm"
                        disabled={preparing || submitting}
                        onClick={() => archiveInputRef.current?.click()}
                      >
                        <FileArchive className="size-3.5" />
                        {t(($) => $.import_dialog.choose_archive)}
                      </Button>
                      <Button
                        type="button"
                        variant="outline"
                        size="sm"
                        disabled={preparing || submitting}
                        onClick={() => folderInputRef.current?.click()}
                      >
                        <FolderOpen className="size-3.5" />
                        {t(($) => $.import_dialog.choose_folder)}
                      </Button>
                    </div>
                    <p className="text-center text-caption text-muted-foreground">
                      {preparing
                        ? t(($) => $.import_dialog.packing_folder)
                        : t(($) => $.import_dialog.drop_hint)}
                    </p>
                  </div>
                )}
              </div>
            ) : (
              <div className="space-y-2">
                <Input
                  value={githubUrl}
                  disabled={submitting}
                  onChange={(e) => {
                    setGithubUrl(e.target.value);
                    setError("");
                  }}
                  placeholder="https://github.com/owner/squad-repo"
                  className="font-mono text-body"
                />
                <p className="text-caption text-muted-foreground">
                  {t(($) => $.import_dialog.github_hint)}
                </p>
                {githubInlineError ? (
                  <p role="alert" className="text-caption text-destructive">
                    {githubInlineError}
                  </p>
                ) : null}
              </div>
            )}

            {mode === "local" && prepared && !prepared.ok ? (
              <p role="alert" className="text-caption text-destructive">
                {archiveErrorText(prepared.error)}
              </p>
            ) : null}
          </div>

          {/* 2. Assignee Agent */}
          <div className="space-y-1.5">
            <div className="flex items-center justify-between">
              <Label className="text-caption font-medium text-foreground">
                {t(($) => $.import_dialog.agent_label)}
              </Label>
              <span className="text-micro text-muted-foreground">
                {t(($) => $.import_dialog.agent_hint)}
              </span>
            </div>

            {!availabilityLoading && onlineAgents.length === 0 ? (
              <div className="flex items-start justify-between gap-3 rounded-md border border-border bg-muted/30 px-3 py-2.5 text-caption text-muted-foreground">
                <div className="flex items-start gap-2">
                  <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
                  <span>
                    {eligibleAgents.length === 0
                      ? t(($) => $.import_dialog.no_agents)
                      : t(($) => $.import_dialog.no_online_agents)}
                  </span>
                </div>
                <Button
                  type="button"
                  variant="outline"
                  size="xs"
                  className="shrink-0"
                  onClick={() => {
                    onClose();
                    router.push(wsPaths.runtimes());
                  }}
                >
                  {t(($) => $.import_dialog.connect_runtime_cta)}
                </Button>
              </div>
            ) : (
              <Popover open={agentPickerOpen} onOpenChange={setAgentPickerOpen}>
                <PopoverTrigger
                  render={
                    <button
                      type="button"
                      disabled={submitting || availabilityLoading}
                      className="flex h-9 w-full items-center justify-between rounded-input border border-input bg-background px-3 text-left text-label text-foreground transition-colors hover:bg-accent/40 disabled:opacity-50"
                    >
                      {selectedAgent ? (
                        <span className="flex min-w-0 items-center gap-2">
                          <ActorAvatar
                            actorType="agent"
                            actorId={selectedAgent.id}
                            size="xs"
                          />
                          <span className="truncate font-medium">
                            {selectedAgent.name}
                          </span>
                          <span className="shrink-0 rounded-xs bg-success/12 px-1.5 py-0.5 text-micro text-success">
                            {t(($) => $.import_dialog.agent_online)}
                          </span>
                        </span>
                      ) : (
                        <span className="text-muted-foreground">
                          {t(($) => $.import_dialog.select_agent)}
                        </span>
                      )}
                      <ChevronDown className="size-3.5 shrink-0 text-muted-foreground" />
                    </button>
                  }
                />
                <PopoverContent align="start" className="w-[var(--anchor-width)] p-1">
                  <div className="max-h-56 overflow-y-auto">
                    {eligibleAgents.map((agent) => {
                      const online = isAgentOnline(agent, presenceByAgent);
                      const active = agent.id === selectedAgent?.id;
                      return (
                        <button
                          key={agent.id}
                          type="button"
                          disabled={!online}
                          onClick={() => {
                            if (!online) return;
                            setSelectedAgentId(agent.id);
                            setAgentPickerOpen(false);
                          }}
                          className={cn(
                            "flex w-full items-center gap-2 rounded-menu-item px-2 py-1.5 text-left text-label transition-colors",
                            online
                              ? "hover:bg-accent"
                              : "cursor-not-allowed opacity-50",
                            active && "bg-accent/60 font-medium",
                          )}
                        >
                          <ActorAvatar actorType="agent" actorId={agent.id} size="xs" />
                          <span className="min-w-0 flex-1 truncate">{agent.name}</span>
                          {online ? (
                            <span className="text-micro text-success">
                              {t(($) => $.import_dialog.agent_online)}
                            </span>
                          ) : (
                            <span className="text-micro text-muted-foreground">
                              {t(($) => $.members_tab.status_offline)}
                            </span>
                          )}
                          {active ? <Check className="size-3.5 shrink-0" /> : null}
                        </button>
                      );
                    })}
                  </div>
                </PopoverContent>
              </Popover>
            )}
          </div>

          {/* 3. Customization prompt (Optional) */}
          <div className="space-y-1.5">
            <div className="flex items-center justify-between">
              <Label
                htmlFor="import-squad-customization"
                className="text-caption font-medium text-foreground"
              >
                {t(($) => $.import_dialog.customization_label)}
              </Label>
              <span className="text-micro text-muted-foreground">
                {t(($) => $.import_dialog.customization_hint)}
              </span>
            </div>
            <Textarea
              id="import-squad-customization"
              rows={3}
              disabled={submitting}
              value={customization}
              onChange={(e) => setCustomization(e.target.value)}
              placeholder={t(($) => $.import_dialog.customization_placeholder)}
              className="resize-none text-label"
            />
          </div>

          {error ? (
            <div
              role="alert"
              className="flex items-start gap-2 rounded-md bg-destructive/10 px-3 py-2 text-caption text-destructive"
            >
              <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
              <span>{error}</span>
            </div>
          ) : null}
        </div>

        {/* Footer */}
        <div className="flex shrink-0 items-center justify-between gap-2 border-t bg-muted/30 px-5 py-3">
          <span className="text-caption text-muted-foreground">
            {t(($) => $.import_dialog.footer_hint)}
          </span>
          <div className="flex items-center gap-2">
            <Button
              type="button"
              variant="ghost"
              size="sm"
              disabled={submitting}
              onClick={onClose}
            >
              {t(($) => $.import_dialog.cancel)}
            </Button>
            <Button
              type="button"
              size="sm"
              disabled={!canSubmit}
              onClick={() => void handleSubmit()}
            >
              {submitting ? (
                <>
                  <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />
                  {t(($) => $.import_dialog.submitting)}
                </>
              ) : (
                <>
                  <Sparkles className="size-3.5" />
                  {t(($) => $.import_dialog.submit)}
                </>
              )}
            </Button>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}
