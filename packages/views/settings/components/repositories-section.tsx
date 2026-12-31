"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  ChevronDown,
  ExternalLink,
  FolderGit2,
  GitBranch,
  Info,
  LoaderCircle,
  MoreHorizontal,
  Pencil,
  Plus,
  Search,
  Trash2,
} from "@multica/ui/icons";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { Button } from "@multica/ui/components/ui/button";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { Badge } from "@multica/ui/components/ui/badge";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { toast } from "sonner";
import {
  useInfiniteQuery,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import { useCurrentMember } from "@multica/core/permissions";
import { useCurrentWorkspace } from "@multica/core/paths";
import { workspaceKeys } from "@multica/core/workspace/queries";
import {
  githubInstallationRepositoriesOptions,
  githubInstallationsOptions,
} from "@multica/core/github";
import { vcsConnectionsOptions, vcsRepositoriesOptions } from "@multica/core/vcs";
import { api } from "@multica/core/api";
import { errorCode } from "@multica/core/api/errors";
import type {
  VCSRepository,
  Workspace,
  WorkspaceRepo,
} from "@multica/core/types";
import { useNavigation } from "../../navigation";
import { openExternal } from "../../platform";
import { useT } from "../../i18n";
import { SettingsCard, SettingsSection } from "./settings-layout";
import type { useConnectGitHub } from "./use-connect-github";
import { VCS_PROVIDER_LABELS } from "./code-host";
import { GitHubMark } from "./github-mark";

const EMPTY_REPOSITORIES: WorkspaceRepo[] = [];

/** Default ports the URL parser keeps for schemes it does not know. */
const DEFAULT_PORTS: Record<string, string> = { "ssh:": "22", "git:": "9418" };

/**
 * Host + path identity of a clone URL, so HTTPS and SSH forms of the same
 * repository compare equal. Path casing is preserved: hosts are
 * case-insensitive, repository paths are not guaranteed to be. A non-default
 * port stays in the identity: it can name a different server, and treating
 * two instances as one would block adding the second.
 */
export function repositoryIdentity(rawURL: string): string | null {
  const value = rawURL.trim();
  if (!value) return null;

  let host = "";
  let path = "";
  if (!value.includes("://")) {
    const scpLike = value.match(/^(?:[^@\s/]+@)?([^:\s/]+):(.+)$/);
    if (scpLike) {
      host = scpLike[1] ?? "";
      path = scpLike[2] ?? "";
    }
  }
  if (!host) {
    try {
      const parsed = new URL(value);
      host = parsed.hostname;
      if (parsed.port && parsed.port !== DEFAULT_PORTS[parsed.protocol]) {
        host = `${host}:${parsed.port}`;
      }
      path = parsed.pathname;
    } catch {
      return null;
    }
  }

  const normalizedPath = path
    .replace(/^\/+|\/+$/g, "")
    .replace(/\.git$/i, "");
  if (!host || !normalizedPath) return null;
  return `${host.toLowerCase()}/${normalizedPath}`;
}

/** GitHub's settings page for a connected App installation, when the caller can see its numeric id. */
export function githubInstallationSettingsURL(installation: {
  account_login: string;
  account_type?: string;
  installation_id?: number;
}): string | null {
  if (!installation.installation_id) return null;
  const id = encodeURIComponent(String(installation.installation_id));
  if (installation.account_type === "Organization") {
    return `https://github.com/organizations/${encodeURIComponent(installation.account_login)}/settings/installations/${id}`;
  }
  return `https://github.com/settings/installations/${id}`;
}

type PickerSource = "github" | { connectionId: string };

interface RepositoryDraft {
  /**
   * Stored URL of the repository being edited, or null when adding. The server
   * keeps URLs unique; a row index goes stale when the list changes elsewhere.
   */
  editingURL: string | null;
  url: string;
  description: string;
}

/**
 * The repositories agents may clone and push to. Rows are read-only; adding
 * and editing happen in a dialog that saves on confirm, so a half-typed URL
 * is never persisted and every change is one deliberate request.
 */
export function RepositoriesSection({
  connection,
  vcsAvailable = false,
}: {
  connection: ReturnType<typeof useConnectGitHub>;
  vcsAvailable?: boolean;
}) {
  const { t } = useT("settings");
  const workspace = useCurrentWorkspace();
  const wsId = useWorkspaceId();
  const queryClient = useQueryClient();
  const navigation = useNavigation();
  const { role } = useCurrentMember(wsId);
  const canManageWorkspace = role === "owner" || role === "admin";
  const repositories = workspace?.repos ?? EMPTY_REPOSITORIES;

  const [draft, setDraft] = useState<RepositoryDraft | null>(null);
  const [saving, setSaving] = useState(false);
  const [pendingRemovalURL, setPendingRemovalURL] = useState<string | null>(null);
  const {
    connecting: connectingGitHub,
    connect: connectGitHub,
    connectedInstallationID,
    reset: resetConnection,
  } = connection;
  const [preselectInstallationID, setPreselectInstallationID] = useState("");
  const preselectedRepositoryIDs = useRef(new Set<number>());
  const handledCallback = useRef("");
  const [picker, setPicker] = useState<PickerSource | null>(null);
  const githubPickerOpen = picker === "github";
  const [selectedInstallationID, setSelectedInstallationID] = useState("");
  const [selections, setSelections] = useState<
    Map<number, VCSRepository>
  >(new Map());
  const [repositorySearch, setRepositorySearch] = useState("");
  const [confirmConnectOpen, setConfirmConnectOpen] = useState(false);
  const [refreshingInstallationIDs, setRefreshingInstallationIDs] = useState<Set<string>>(
    () => new Set(),
  );
  const githubSelectionInstallations = useRef(new Map<number, string>());
  const watchedRepositoryInstallations = useRef(new Set<string>());
  const awayForRepositoryRefresh = useRef(false);
  const pickerSession = useRef(0);

  // Repository IDs are unique within one host, not across connections.
  const openPicker = useCallback((source: PickerSource) => {
    pickerSession.current += 1;
    githubSelectionInstallations.current.clear();
    setSelections(new Map());
    setRepositorySearch("");
    setPicker(source);
  }, []);

  const { data: vcsData } = useQuery({
    ...vcsConnectionsOptions(wsId),
    enabled: !!wsId && vcsAvailable && canManageWorkspace,
  });
  const vcsConnections =
    vcsAvailable && canManageWorkspace && vcsData?.available !== false &&
    vcsData?.configured && vcsData.can_manage
      ? vcsData.connections.filter((item) => item.repository_browse_configured)
      : [];
  const selectedVCS = picker && picker !== "github"
    ? vcsConnections.find((item) => item.id === picker.connectionId)
    : undefined;
  const vcsRepositoriesQuery = useInfiniteQuery(vcsRepositoriesOptions(wsId, selectedVCS?.id ?? ""));

  const {
    data: githubData,
    isPending: githubInstallationsPending,
    isFetching: githubInstallationsFetching,
  } = useQuery({
    ...githubInstallationsOptions(wsId),
    enabled: !!wsId && canManageWorkspace,
  });
  const githubInstallations = useMemo(
    () => githubData?.installations ?? [],
    [githubData?.installations],
  );
  const githubConnectConfigured = githubData?.configured === true;
  const canManageGitHub = canManageWorkspace && githubData?.can_manage === true;
  const githubBrowseConfigured =
    githubData?.repository_browse_configured === true;
  const githubRepositoriesQuery = useInfiniteQuery({
    ...githubInstallationRepositoriesOptions(wsId, selectedInstallationID),
    enabled:
      githubPickerOpen &&
      canManageGitHub &&
      githubBrowseConfigured &&
      !!selectedInstallationID,
  });
  const repositoriesQuery = selectedVCS ? vcsRepositoriesQuery : githubRepositoriesQuery;
  const urlMismatchCount = selectedVCS
    ? vcsRepositoriesQuery.data?.pages.reduce((sum, page) => sum + page.url_mismatch_count, 0) ?? 0
    : 0;
  const accessDeniedMessage = selectedVCS && errorCode(vcsRepositoriesQuery.error) === "vcs_repository_access_denied"
    ? t(($) => $.repositories.vcs_access_denied)
    : null;
  const { loadedRepositories, byId } = useMemo(() => {
    // New repositories can shift a page boundary between requests.
    const byId = new Map<number, VCSRepository>();
    for (const page of repositoriesQuery.data?.pages ?? []) {
      for (const repo of page.repositories) byId.set(repo.id, repo);
    }
    return { loadedRepositories: [...byId.values()], byId };
  }, [repositoriesQuery.data?.pages]);
  const existingRepositoryIdentities = useMemo(
    () =>
      new Set(
        repositories
          .map((repository) => repositoryIdentity(repository.url))
          .filter((identity): identity is string => !!identity),
      ),
    [repositories],
  );
  const selectedRepositories = useMemo(() => {
    // GitHub selections can span installations. A VCS picker is scoped
    // to one connection, so use the latest row for each selected ID.
    if (githubPickerOpen) return selections;
    const current = new Map<number, VCSRepository>();
    for (const id of selections.keys()) {
      const repo = byId.get(id);
      if (!repo || repo.archived) continue;
      const identity = repositoryIdentity(repo.clone_url);
      if (identity && !existingRepositoryIdentities.has(identity)) current.set(id, repo);
    }
    return current;
  }, [selections, byId, githubPickerOpen, existingRepositoryIdentities]);
  const filteredRepositories = useMemo(() => {
    const search = repositorySearch.trim().toLowerCase();
    if (!search) return loadedRepositories;
    return loadedRepositories.filter((repository) =>
      repository.full_name.toLowerCase().includes(search),
    );
  }, [loadedRepositories, repositorySearch]);
  const showEmptyState = filteredRepositories.length === 0 &&
    (loadedRepositories.length > 0 || urlMismatchCount === 0);
  const selectedInstallation = githubInstallations.find(
    (installation) => installation.id === selectedInstallationID,
  );
  const selectedInstallationSettingsURL = selectedInstallation
    ? githubInstallationSettingsURL(selectedInstallation)
    : null;
  const selectedRepositorySelection =
    githubRepositoriesQuery.data?.pages[0]?.repository_selection;

  useEffect(() => {
    if (
      selectedInstallationID &&
      githubInstallations.some(
        (installation) => installation.id === selectedInstallationID,
      )
    ) {
      return;
    }
    setSelectedInstallationID(githubInstallations[0]?.id ?? "");
  }, [githubInstallations, selectedInstallationID]);

  // The GitHub App install flow returns with `github_connected=1` (or an
  // error). Open the picker once the installation list reflects the new
  // install, then drop the one-shot params so a refresh does not repeat it.
  useEffect(() => {
    const callbackKey = navigation.searchParams.toString();
    if (handledCallback.current === callbackKey) return;
    const connected = navigation.searchParams.get("github_connected") === "1";
    const githubError = navigation.searchParams.get("github_error");
    if ((!connected && !githubError) || !canManageGitHub) return;
    if (
      !githubError &&
      (githubInstallationsPending || githubInstallationsFetching)
    ) {
      return;
    }

    handledCallback.current = callbackKey;
    if (githubError) {
      switch (githubError) {
        case "missing_authorization":
          toast.error(t(($) => $.github.errors.missing_authorization));
          break;
        case "installation_not_authorized":
          toast.error(t(($) => $.github.errors.installation_not_authorized));
          break;
        case "invalid_state":
          toast.error(t(($) => $.github.errors.invalid_state));
          break;
        case "missing_params":
        case "bad_installation_id":
          toast.error(t(($) => $.github.errors.incomplete_callback));
          break;
        case "bad_workspace":
          toast.error(t(($) => $.github.errors.bad_workspace));
          break;
        case "verification_failed":
          toast.error(t(($) => $.github.errors.verification_failed));
          break;
        case "persist_failed":
          toast.error(t(($) => $.github.errors.persist_failed));
          break;
        default:
          toast.error(t(($) => $.repositories.github_connect_failed));
      }
    } else if (githubInstallations.length > 0 && githubBrowseConfigured) {
      const installationID = navigation.searchParams.get("github_installation") ?? githubInstallations[0]!.id;
      if (githubInstallations.some((installation) => installation.id === installationID)) {
        setSelectedInstallationID(installationID);
        setPreselectInstallationID(installationID);
        preselectedRepositoryIDs.current.clear();
        openPicker("github");
      }
    } else if (githubInstallations.length > 0) {
      toast.error(t(($) => $.repositories.github_browse_not_configured));
    }

    const next = new URLSearchParams(navigation.searchParams);
    next.delete("github_connected");
    next.delete("github_error");
    next.delete("github_installation");
    const search = next.toString();
    navigation.replace(`${navigation.pathname}${search ? `?${search}` : ""}`);
  }, [
    canManageGitHub,
    githubBrowseConfigured,
    githubInstallations,
    githubInstallationsFetching,
    githubInstallationsPending,
    navigation,
    openPicker,
    t,
  ]);

  useEffect(() => {
    const installationID = connectedInstallationID;
    if (!installationID || !canManageGitHub || githubInstallationsPending || githubInstallationsFetching) return;
    if (!githubInstallations.some((installation) => installation.id === installationID)) return;
    if (githubBrowseConfigured) {
      setSelectedInstallationID(installationID);
      setPreselectInstallationID(installationID);
      preselectedRepositoryIDs.current.clear();
      openPicker("github");
    } else {
      toast.error(t(($) => $.repositories.github_browse_not_configured));
    }
    resetConnection();
  }, [connectedInstallationID, resetConnection, canManageGitHub, githubInstallations, githubInstallationsPending, githubInstallationsFetching, githubBrowseConfigured, openPicker, t]);

  const preselectingRepositories = githubPickerOpen &&
    selectedInstallationID === preselectInstallationID &&
    githubRepositoriesQuery.data?.pages[0]?.repository_selection === "selected";

  const {
    hasNextPage,
    isFetchingNextPage,
    isError: repositoriesError,
    fetchNextPage,
  } = githubRepositoriesQuery;
  useEffect(() => {
    if (preselectingRepositories && hasNextPage &&
      !isFetchingNextPage && !repositoriesError) {
      void fetchNextPage();
    }
  }, [preselectingRepositories, hasNextPage, isFetchingNextPage, repositoriesError, fetchNextPage]);

  useEffect(() => {
    if (!githubPickerOpen || selectedInstallationID !== preselectInstallationID ||
      githubRepositoriesQuery.data?.pages[0]?.repository_selection !== "selected") return;
    const additions = loadedRepositories.filter((repository) => {
      if (preselectedRepositoryIDs.current.has(repository.id)) return false;
      preselectedRepositoryIDs.current.add(repository.id);
      const identity = repositoryIdentity(repository.clone_url);
      return !repository.archived && !!identity && !existingRepositoryIdentities.has(identity);
    });
    if (additions.length) {
      for (const repository of additions) {
        githubSelectionInstallations.current.set(repository.id, selectedInstallationID);
      }
      setSelections((current) => new Map([
        ...current,
        ...additions.map((repository) => [repository.id, repository] as const),
      ]));
    }
  }, [githubPickerOpen, selectedInstallationID, preselectInstallationID, githubRepositoriesQuery.data, loadedRepositories, existingRepositoryIdentities]);

  const persist = async (next: WorkspaceRepo[]) => {
    if (!workspace) return false;
    setSaving(true);
    try {
      const updated = await api.updateWorkspace(workspace.id, { repos: next });
      queryClient.setQueryData(
        workspaceKeys.list(),
        (old: Workspace[] | undefined) =>
          old?.map((item) => (item.id === updated.id ? updated : item)),
      );
      return true;
    } catch (error) {
      toast.error(
        error instanceof Error
          ? error.message
          : t(($) => $.repositories.toast_save_failed),
      );
      return false;
    } finally {
      setSaving(false);
    }
  };

  const draftIdentity = draft ? repositoryIdentity(draft.url) : null;
  const draftDuplicate =
    !!draftIdentity &&
    repositories.some(
      (repository) =>
        repository.url !== draft?.editingURL &&
        repositoryIdentity(repository.url) === draftIdentity,
    );

  const saveDraft = async () => {
    if (!draft || !draft.url.trim() || draftDuplicate) return;
    const existing = draft.editingURL
      ? repositories.find((repository) => repository.url === draft.editingURL)
      : undefined;
    const entry: WorkspaceRepo = {
      url: draft.url.trim(),
      ...(draft.description.trim() ? { description: draft.description.trim() } : {}),
      ...(existing?.sparse_paths?.length ? { sparse_paths: existing.sparse_paths } : {}),
    };
    const next = existing
      ? repositories.map((repository) =>
          repository.url === draft.editingURL ? entry : repository,
        )
      : [...repositories, entry];
    if (await persist(next)) setDraft(null);
  };

  const removeRepository = async (url: string) => {
    const ok = await persist(
      repositories.filter((repository) => repository.url !== url),
    );
    if (ok) setPendingRemovalURL(null);
  };

  const openGitHubPicker = () => {
    setSelectedInstallationID(
      selectedInstallationID || githubInstallations[0]?.id || "",
    );
    openPicker("github");
  };

  const closePicker = () => {
    pickerSession.current += 1;
    setPicker(null);
    setPreselectInstallationID("");
    preselectedRepositoryIDs.current.clear();
    githubSelectionInstallations.current.clear();
    setSelections(new Map());
    setRepositorySearch("");
  };
  const connectAnotherInstallation = async () => {
    const session = pickerSession.current;
    const ok = await connection.connectExisting();
    if (ok && pickerSession.current === session) closePicker();
  };

  const requestConnectAnotherInstallation = () => {
    if (connection.connecting || saving || !githubConnectConfigured) return;
    if (selectedRepositories.size > 0) {
      setConfirmConnectOpen(true);
      return;
    }
    void connectAnotherInstallation();
  };

  const toggleRepository = (
    repository: VCSRepository,
    checked: boolean,
  ) => {
    if (githubPickerOpen) {
      if (checked) githubSelectionInstallations.current.set(repository.id, selectedInstallationID);
      else githubSelectionInstallations.current.delete(repository.id);
    }
    setSelections((current) => {
      const next = new Map(current);
      if (checked) next.set(repository.id, repository);
      else next.delete(repository.id);
      return next;
    });
  };

  const refreshInstallationRepositories = useCallback(async (installationId: string) => {
    setRefreshingInstallationIDs((current) => {
      if (current.has(installationId)) return current;
      const next = new Set(current);
      next.add(installationId);
      return next;
    });
    try {
      const data = await queryClient.fetchInfiniteQuery({
        ...githubInstallationRepositoriesOptions(wsId, installationId),
        staleTime: 0,
      });
      const lastPage = data.pages[data.pages.length - 1];
      if (!lastPage || lastPage.next_page != null) return;
      const accessible = new Set<number>();
      for (const page of data.pages) {
        for (const repository of page.repositories) accessible.add(repository.id);
      }
      setSelections((current) => {
        let changed = false;
        const next = new Map(current);
        for (const id of current.keys()) {
          if (githubSelectionInstallations.current.get(id) !== installationId) continue;
          if (accessible.has(id)) continue;
          next.delete(id);
          changed = true;
        }
        return changed ? next : current;
      });
    } catch {
      // Keep the current selection when the refresh itself fails.
    } finally {
      setRefreshingInstallationIDs((current) => {
        if (!current.has(installationId)) return current;
        const next = new Set(current);
        next.delete(installationId);
        return next;
      });
    }
  }, [queryClient, wsId]);

  useEffect(() => {
    const onLeave = () => {
      awayForRepositoryRefresh.current = true;
    };
    const onReturn = () => {
      if (document.visibilityState === "hidden") return;
      if (!awayForRepositoryRefresh.current) return;
      awayForRepositoryRefresh.current = false;
      const installationIds = [...watchedRepositoryInstallations.current];
      if (installationIds.length === 0) return;
      for (const installationId of installationIds) {
        void refreshInstallationRepositories(installationId);
      }
    };
    const onVisibilityChange = () => {
      if (document.visibilityState === "hidden") onLeave();
      else onReturn();
    };
    window.addEventListener("blur", onLeave);
    window.addEventListener("focus", onReturn);
    document.addEventListener("visibilitychange", onVisibilityChange);
    return () => {
      window.removeEventListener("blur", onLeave);
      window.removeEventListener("focus", onReturn);
      document.removeEventListener("visibilitychange", onVisibilityChange);
    };
  }, [refreshInstallationRepositories]);

  useEffect(() => {
    for (const id of githubSelectionInstallations.current.keys()) {
      if (!selections.has(id)) githubSelectionInstallations.current.delete(id);
    }
  }, [selections]);

  const importRepositories = async () => {
    const additions: WorkspaceRepo[] = [];
    const known = new Set(existingRepositoryIdentities);
    for (const repository of selectedRepositories.values()) {
      const identity = repositoryIdentity(repository.clone_url);
      if (!identity || known.has(identity) || repository.archived) continue;
      known.add(identity);
      additions.push({
        url: repository.clone_url,
        ...(repository.description?.trim()
          ? { description: repository.description.trim() }
          : {}),
      });
    }
    if (additions.length === 0) {
      closePicker();
      return;
    }
    if (await persist([...repositories, ...additions])) closePicker();
  };

  if (!workspace) return null;

  return (
    <SettingsSection
      title={t(($) => $.repositories.section_title)}
      anchor="repositories"
      action={
        canManageWorkspace ? (
          <DropdownMenu>
            <DropdownMenuTrigger render={<Button size="sm" />}>
              <Plus />
              {t(($) => $.repositories.add)}
              <ChevronDown />
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-auto min-w-56">
              {canManageGitHub ? (
                <>
                  {githubInstallations.length > 0 ? (
                    <DropdownMenuItem disabled={!githubBrowseConfigured} onClick={openGitHubPicker}>
                      <GitHubMark className="size-4" />
                      <span className="flex flex-col">
                        <span>{t(($) => $.repositories.choose_from_github)}</span>
                        {!githubBrowseConfigured ? (
                          <span className="text-caption text-muted-foreground">
                            {t(($) => $.repositories.github_browse_not_configured)}
                          </span>
                        ) : null}
                      </span>
                    </DropdownMenuItem>
                  ) : null}
                  <DropdownMenuItem
                    disabled={connectingGitHub || !githubConnectConfigured}
                    onClick={() => void connectGitHub()}
                  >
                    {connectingGitHub ? <LoaderCircle className="animate-spin motion-reduce:animate-none" /> : <GitHubMark className="size-4" />}
                    {githubInstallations.length > 0
                      ? t(($) => $.github.add_account)
                      : t(($) => $.repositories.connect_github)}
                  </DropdownMenuItem>
                </>
              ) : null}
              {vcsConnections.map((item) => (
                <DropdownMenuItem
                  key={item.id}
                  onClick={() => openPicker({ connectionId: item.id })}
                >
                  <GitBranch />
                  <span className="flex min-w-0 flex-col">
                    <span>{t(($) => $.repositories.choose_from_vcs, { host: VCS_PROVIDER_LABELS[item.provider] })}</span>
                    <span className="max-w-64 truncate text-caption text-muted-foreground" title={item.instance_url}>
                      {item.instance_url}
                    </span>
                  </span>
                </DropdownMenuItem>
              ))}
              <DropdownMenuItem
                onClick={() => setDraft({ editingURL: null, url: "", description: "" })}
              >
                <Pencil />
                {t(($) => $.repositories.add_manually)}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        ) : null
      }
    >
      <SettingsCard>
        {repositories.length === 0 ? (
          <div className="px-4 py-8 text-center text-caption text-muted-foreground">
            {canManageWorkspace
              ? t(($) => $.repositories.empty)
              : t(($) => $.repositories.manage_hint)}
          </div>
        ) : (
          repositories.map((repository, index) => {
            const identity = repositoryIdentity(repository.url);
            const onGitHub = identity?.startsWith("github.com/") ?? false;
            return (
              <div
                key={`${index}:${repository.url}`}
                className="flex min-h-14 items-center gap-3 px-4 py-3"
              >
                <span
                  aria-hidden="true"
                  className="flex size-5 shrink-0 items-center justify-center text-muted-foreground"
                >
                  {onGitHub ? (
                    <GitHubMark className="size-4" />
                  ) : (
                    <FolderGit2 className="size-4" />
                  )}
                </span>
                <div className="min-w-0 flex-1">
                  <TruncatedTooltip content={repository.url} focusable>
                    <p className="truncate font-mono text-label">
                      {repository.url}
                    </p>
                  </TruncatedTooltip>
                  {repository.description ? (
                    <p className="mt-0.5 truncate text-caption text-muted-foreground">
                      {repository.description}
                    </p>
                  ) : null}
                </div>
                {canManageWorkspace ? (
                  <DropdownMenu>
                    <DropdownMenuTrigger
                      render={
                        <IconButton
                          variant="ghost"
                          size="icon-sm"
                          label={t(($) => $.repositories.actions_aria, {
                            url: repository.url,
                          })}
                        />
                      }
                    >
                      <MoreHorizontal />
                    </DropdownMenuTrigger>
                    <DropdownMenuContent align="end" className="w-auto">
                      <DropdownMenuItem
                        onClick={() =>
                          setDraft({
                            editingURL: repository.url,
                            url: repository.url,
                            description: repository.description ?? "",
                          })
                        }
                      >
                        <Pencil />
                        {t(($) => $.repositories.edit)}
                      </DropdownMenuItem>
                      <DropdownMenuItem
                        variant="destructive"
                        onClick={() => setPendingRemovalURL(repository.url)}
                      >
                        <Trash2 />
                        {t(($) => $.repositories.delete_confirm_action)}
                      </DropdownMenuItem>
                    </DropdownMenuContent>
                  </DropdownMenu>
                ) : null}
              </div>
            );
          })
        )}
      </SettingsCard>

      <Dialog
        open={draft !== null}
        onOpenChange={(open) => {
          if (!open && !saving) setDraft(null);
        }}
      >
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>
              {draft?.editingURL === null
                ? t(($) => $.repositories.add_title)
                : t(($) => $.repositories.edit_title)}
            </DialogTitle>
            <DialogDescription>{t(($) => $.repositories.description)}</DialogDescription>
          </DialogHeader>
          <form
            className="space-y-4"
            onSubmit={(event) => {
              event.preventDefault();
              void saveDraft();
            }}
          >
            <div className="space-y-1.5">
              <Label htmlFor="repository-url">{t(($) => $.repositories.url_label)}</Label>
              <Input
                id="repository-url"
                autoComplete="off"
                spellCheck={false}
                value={draft?.url ?? ""}
                onChange={(event) =>
                  setDraft((current) =>
                    current ? { ...current, url: event.target.value } : current,
                  )
                }
                aria-invalid={draftDuplicate || undefined}
                placeholder={t(($) => $.repositories.url_placeholder)}
                className="font-mono text-caption"
              />
              {draftDuplicate ? (
                <p className="text-caption text-destructive">
                  {t(($) => $.repositories.duplicate)}
                </p>
              ) : null}
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="repository-description">
                {t(($) => $.repositories.description_label)}
              </Label>
              <Input
                id="repository-description"
                autoComplete="off"
                value={draft?.description ?? ""}
                onChange={(event) =>
                  setDraft((current) =>
                    current ? { ...current, description: event.target.value } : current,
                  )
                }
                placeholder={t(($) => $.repositories.description_placeholder)}
              />
            </div>
            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                onClick={() => setDraft(null)}
                disabled={saving}
              >
                {t(($) => $.repositories.github_cancel)}
              </Button>
              <Button
                type="submit"
                disabled={saving || !draft?.url.trim() || draftDuplicate}
                aria-busy={saving || undefined}
              >
                {saving ? t(($) => $.repositories.saving) : t(($) => $.repositories.save)}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <Dialog
        open={githubPickerOpen || !!selectedVCS}
        onOpenChange={(open) => {
          if (!open && !saving) closePicker();
        }}
      >
        <DialogContent className="flex max-h-[85%] flex-col gap-0 p-0 sm:max-w-2xl">
          <DialogHeader className="border-b px-6 py-5">
            <DialogTitle className="wrap-anywhere">
              {selectedVCS
                ? t(($) => $.repositories.vcs_picker_title, { host: `${VCS_PROVIDER_LABELS[selectedVCS.provider]} · ${selectedVCS.instance_url}` })
                : t(($) => $.repositories.github_picker_title)}
            </DialogTitle>
            <DialogDescription>
              {selectedVCS
                ? t(($) => $.repositories.vcs_picker_description)
                : t(($) => $.repositories.github_picker_description)}
            </DialogDescription>
          </DialogHeader>

          <div className="space-y-3 px-6 py-4">
            {selectedVCS ? (
              <p className="truncate text-caption text-muted-foreground">
                {t(($) => $.vcs.connected_as, { login: selectedVCS.account_login })}
              </p>
            ) : githubInstallations.length > 1 ? (
              <Select
                items={githubInstallations.map((installation) => ({
                  value: installation.id,
                  label: installation.account_login,
                }))}
                value={selectedInstallationID}
                onValueChange={(value) =>
                  setSelectedInstallationID(value ?? "")
                }
              >
                <SelectTrigger
                  aria-label={t(($) => $.repositories.github_account)}
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {githubInstallations.map((installation) => (
                    <SelectItem
                      key={installation.id}
                      value={installation.id}
                    >
                      {installation.account_login}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            ) : githubInstallations[0] ? (
              <p className="text-caption text-muted-foreground">
                {t(($) => $.repositories.github_account)}:{" "}
                <span className="font-medium text-foreground">
                  {githubInstallations[0].account_login}
                </span>
              </p>
            ) : null}

            <div className="relative">
              <Search className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-muted-foreground" />
              <Input
                value={repositorySearch}
                onChange={(event) => setRepositorySearch(event.target.value)}
                placeholder={t(
                  ($) => $.repositories.github_search_placeholder,
                )}
                aria-label={t(
                  ($) => $.repositories.github_search_placeholder,
                )}
                className="pl-8"
              />
            </div>
          </div>

          <div className="min-h-0 flex-1 overflow-y-auto border-y">
            {githubPickerOpen ? (
              <div className="flex flex-wrap items-center gap-x-3 gap-y-0.5 border-b bg-muted/40 px-6 py-1.5 text-caption text-muted-foreground">
                {selectedRepositorySelection === "selected" ? (
                  <span className="inline-flex flex-wrap items-center gap-x-1">
                    <span>
                      {t(($) => $.repositories.github_selected_repositories_notice)}
                    </span>
                    {selectedInstallationSettingsURL ? (
                      <Button
                        type="button"
                        variant="link"
                        size="sm"
                        className="h-auto p-0 font-medium"
                        onClick={() => {
                          watchedRepositoryInstallations.current.add(selectedInstallationID);
                          awayForRepositoryRefresh.current = true;
                          openExternal(selectedInstallationSettingsURL);
                        }}
                      >
                        {t(($) => $.repositories.github_update_repository_access)}
                        <ExternalLink />
                      </Button>
                    ) : null}
                  </span>
                ) : null}
                <span className="inline-flex flex-wrap items-center gap-x-1">
                  <span>{t(($) => $.repositories.github_connected_scope_hint)}</span>
                  <Button
                    type="button"
                    variant="link"
                    size="sm"
                    className="h-auto p-0 font-medium"
                    disabled={connection.connecting || saving || !githubConnectConfigured}
                    onClick={requestConnectAnotherInstallation}
                  >
                    {t(($) => $.github.connect_existing)}
                  </Button>
                </span>
              </div>
            ) : null}
            {urlMismatchCount > 0 ? (
              <div role="status" className="flex items-start gap-2 bg-muted/50 px-6 py-4 text-body">
                <Info aria-hidden className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
                <p>{t(($) => $.repositories.vcs_url_mismatch, { count: urlMismatchCount })}</p>
              </div>
            ) : null}
            {repositoriesQuery.isPending ? (
              <div className="flex items-center justify-center gap-2 px-6 py-12 text-body text-muted-foreground">
                <LoaderCircle className="size-4 animate-spin motion-reduce:animate-none" />
                {t(($) => $.repositories.github_loading)}
              </div>
            ) : repositoriesQuery.isError && !repositoriesQuery.isFetchNextPageError ? (
              <div className="px-6 py-12 text-center text-body text-muted-foreground">
                {selectedVCS
                  ? accessDeniedMessage ?? t(($) => $.repositories.vcs_load_failed)
                  : t(($) => $.repositories.github_load_failed)}
                <Button variant="link" size="sm" onClick={() => void repositoriesQuery.refetch()}>
                  {t(($) => $.repositories.retry)}
                </Button>
              </div>
            ) : showEmptyState ? (
              <div className="px-6 py-12 text-center text-body text-muted-foreground">
                {repositorySearch
                  ? t(($) => $.repositories.github_no_search_results)
                  : selectedVCS ? t(($) => $.repositories.vcs_empty) : t(($) => $.repositories.github_empty)}
              </div>
            ) : (
              <div className="divide-y">
                {filteredRepositories.map((repository) => {
                  const identity = repositoryIdentity(repository.clone_url);
                  const alreadyAdded =
                    !!identity && existingRepositoryIdentities.has(identity);
                  const disabled = alreadyAdded || repository.archived;
                  return (
                    <label
                      key={repository.id}
                      htmlFor={`repository-${repository.id}`}
                      className="flex items-start gap-3 px-6 py-3"
                    >
                      <Checkbox
                        id={`repository-${repository.id}`}
                        checked={
                          alreadyAdded ||
                          selectedRepositories.has(repository.id)
                        }
                        disabled={disabled}
                        onCheckedChange={(checked) =>
                          toggleRepository(
                            repository,
                            checked === true,
                          )
                        }
                        className="mt-0.5"
                      />
                      <span className="min-w-0 flex-1 space-y-1">
                        <span className="flex flex-wrap items-center gap-2">
                          <span className="truncate text-body font-medium">
                            {repository.full_name}
                          </span>
                          {repository.private ? (
                            <Badge variant="secondary">
                              {t(($) => $.repositories.github_private)}
                            </Badge>
                          ) : null}
                          {repository.archived ? (
                            <Badge variant="outline">
                              {t(($) => $.repositories.github_archived)}
                            </Badge>
                          ) : null}
                          {alreadyAdded ? (
                            <Badge variant="outline">
                              {t(($) => $.repositories.github_added)}
                            </Badge>
                          ) : null}
                        </span>
                        {repository.description ? (
                          <span className="block truncate text-caption text-muted-foreground">
                            {repository.description}
                          </span>
                        ) : null}
                      </span>
                    </label>
                  );
                })}
              </div>
            )}

            {repositoriesQuery.hasNextPage ? (
              <div className="flex flex-col items-center gap-2 border-t p-3">
                {repositoriesQuery.isFetchNextPageError && accessDeniedMessage ? (
                  <p role="status" className="text-body text-muted-foreground">
                    {accessDeniedMessage}
                  </p>
                ) : null}
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => repositoriesQuery.fetchNextPage()}
                  disabled={repositoriesQuery.isFetchingNextPage}
                >
                  {repositoriesQuery.isFetchingNextPage
                    ? t(($) => $.repositories.github_loading)
                    : repositoriesQuery.isFetchNextPageError
                      ? t(($) => $.repositories.retry)
                      : t(($) => $.repositories.github_load_more)}
                </Button>
              </div>
            ) : null}
          </div>

          <DialogFooter className="m-0 flex-row flex-wrap items-center border-t bg-muted/30 px-6 py-4">
            <p className="mr-auto text-caption text-muted-foreground">
              {t(($) => $.repositories.github_selected_count, {
                count: selectedRepositories.size,
              })}
            </p>
            <Button variant="ghost" onClick={closePicker} disabled={saving}>
              {t(($) => $.repositories.github_cancel)}
            </Button>
            <Button
              onClick={() => void importRepositories()}
              disabled={
                selectedRepositories.size === 0 ||
                saving ||
                (githubPickerOpen && refreshingInstallationIDs.size > 0) ||
                (preselectingRepositories && (repositoriesQuery.hasNextPage || repositoriesQuery.isFetchingNextPage))
              }
              aria-busy={saving || undefined}
            >
              {t(($) => $.repositories.github_import, { count: selectedRepositories.size })}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <AlertDialog
        open={confirmConnectOpen}
        onOpenChange={(open) => {
          if (!open) setConfirmConnectOpen(false);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {t(($) => $.repositories.github_connect_discard_title)}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {t(($) => $.repositories.github_connect_discard_description)}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t(($) => $.repositories.github_cancel)}</AlertDialogCancel>
            <AlertDialogAction
              onClick={() => {
                setConfirmConnectOpen(false);
                void connectAnotherInstallation();
              }}
            >
              {t(($) => $.github.connect_existing)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      <AlertDialog
        open={pendingRemovalURL !== null}
        onOpenChange={(open) => {
          if (!open && !saving) setPendingRemovalURL(null);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {t(($) => $.repositories.delete_confirm_title)}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {t(($) => $.repositories.delete_confirm_description)}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={saving}>
              {t(($) => $.repositories.delete_confirm_cancel)}
            </AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={saving}
              onClick={() => {
                if (pendingRemovalURL !== null) {
                  void removeRepository(pendingRemovalURL);
                }
              }}
            >
              {t(($) => $.repositories.delete_confirm_action)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </SettingsSection>
  );
}
