"use client";

import { useMemo, useState } from "react";
import { ArrowRight, Blocks, Loader2, Plug, Plus, Server } from "@multica/ui/icons";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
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
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { paths, useCurrentWorkspace } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { useFeatureEnabled } from "@multica/core/config";
import { PLUGINS_V1_FLAG } from "@multica/core/feature-flags";
import { cn } from "@multica/ui/lib/utils";
import { workspaceMcpServersOptions } from "@multica/core/workspace/queries";
import {
  useCreateWorkspaceMcpServer,
  useDeleteWorkspaceMcpServer,
  useUpdateWorkspaceMcpServer,
} from "@multica/core/workspace/mutations";
import type { WorkspaceMcpServer } from "@multica/core/types";
import { McpServerDialog } from "../../agents/components/tabs/mcp-server-dialog";
import type { ManagedMcpServer } from "../../agents/components/tabs/mcp-config-model";
import { McpServerRow } from "../../common/mcp-server-row";
import { useT } from "../../i18n";
import {
  SettingsCard,
  SettingsReadOnlyNotice,
  SettingsSection,
  SettingsTab,
} from "./settings-layout";
import { AppLink, useOptionalNavigation } from "../../navigation";
import { useComposioAvailable } from "../../common/use-composio-available";
import { settingsHref } from "./settings-navigation";

/**
 * The workspace MCP server library (GH #6062).
 *
 * Two things shape this screen and are worth stating up front:
 *
 *  - A server added here is given to NO agent. It is a library entry, exactly
 *    like a workspace skill: an agent owner assigns it on the agent's own MCP
 *    tab, where it also gets a per-agent on/off toggle. Nothing here reaches an
 *    agent implicitly.
 *  - The stored configuration is WRITE-ONLY. The API returns names and
 *    transports, never urls / commands / headers / env, so there is no
 *    "current value" to prefill and replacing a server means supplying its
 *    complete configuration again. Renaming stays separate and never touches
 *    the write-only entry.
 */
export function McpTab() {
  const { t } = useT("settings");
  const workspace = useCurrentWorkspace();
  const wsId = workspace?.id ?? "";
  const currentMember = useCurrentMember(wsId);
  const canManage =
    currentMember.role === "owner" || currentMember.role === "admin";

  const serversQuery = useQuery(workspaceMcpServersOptions(wsId));
  const createServer = useCreateWorkspaceMcpServer(wsId);
  const updateServer = useUpdateWorkspaceMcpServer(wsId);
  const deleteServer = useDeleteWorkspaceMcpServer(wsId);

  const servers = useMemo(() => serversQuery.data ?? [], [serversQuery.data]);
  const existingNames = useMemo(
    () => new Set(servers.map((server) => server.name)),
    [servers],
  );

  const [editorOpen, setEditorOpen] = useState(false);
  const [editingServer, setEditingServer] = useState<WorkspaceMcpServer | null>(
    null,
  );
  const [renamingServer, setRenamingServer] =
    useState<WorkspaceMcpServer | null>(null);
  const [renameDraft, setRenameDraft] = useState("");
  const [renameError, setRenameError] = useState("");
  const [renamePending, setRenamePending] = useState(false);
  const [deletingServer, setDeletingServer] = useState<WorkspaceMcpServer | null>(
    null,
  );

  // The dialog is shared with the agent MCP tab, which hands it the saved
  // entry to prefill. Here there is nothing to prefill — an edit always
  // starts from an empty form and REPLACES the entry. The transport still
  // comes from the safe summary so the form opens on the right one.
  const dialogServer: ManagedMcpServer | null = useMemo(
    () =>
      editingServer
        ? {
            name: editingServer.name,
            config: {},
            container: "mcpServers",
            transport: editingServer.transport,
            // The library has no per-agent toggle; this field only feeds the
            // dialog's shape.
            enabled: true,
          }
        : null,
    [editingServer],
  );

  const handleSaveServer = async (
    name: string,
    config: Record<string, unknown>,
  ) => {
    try {
      if (editingServer) {
        await updateServer.mutateAsync({ serverId: editingServer.id, config });
      } else {
        await createServer.mutateAsync({ name, config });
      }
      toast.success(
        editingServer
          ? t(($) => $.mcp.updated_toast)
          : t(($) => $.mcp.added_toast),
      );
    } catch (error) {
      toast.error(
        error instanceof Error && error.message
          ? error.message
          : t(($) => $.mcp.save_failed_toast),
      );
      throw error;
    }
  };

  const startRename = (server: WorkspaceMcpServer) => {
    if (renamePending) return;
    setRenamingServer(server);
    setRenameDraft(server.name);
    setRenameError("");
  };

  const cancelRename = () => {
    if (renamePending) return;
    setRenamingServer(null);
    setRenameDraft("");
    setRenameError("");
  };

  const handleRename = async () => {
    if (!renamingServer || renamePending) return;
    const name = renameDraft.trim();
    if (name === "") {
      setRenameError(t(($) => $.mcp.rename_required));
      return;
    }
    if (!/^[A-Za-z0-9_-]+$/.test(name)) {
      setRenameError(t(($) => $.mcp.rename_invalid));
      return;
    }
    if (name !== renamingServer.name && existingNames.has(name)) {
      setRenameError(t(($) => $.mcp.rename_duplicate));
      return;
    }
    if (name === renamingServer.name) {
      cancelRename();
      return;
    }

    setRenamePending(true);
    try {
      await updateServer.mutateAsync({ serverId: renamingServer.id, name });
      toast.success(t(($) => $.mcp.renamed_toast));
      setRenamingServer(null);
      setRenameDraft("");
      setRenameError("");
    } catch (error) {
      const message =
        error instanceof Error && error.message
          ? error.message
          : t(($) => $.mcp.rename_failed_toast);
      setRenameError(message);
      toast.error(message);
    } finally {
      setRenamePending(false);
    }
  };

  const handleDelete = async () => {
    if (!deletingServer) return;
    try {
      await deleteServer.mutateAsync(deletingServer.id);
      toast.success(t(($) => $.mcp.removed_toast));
      setDeletingServer(null);
    } catch (error) {
      toast.error(
        error instanceof Error && error.message
          ? error.message
          : t(($) => $.mcp.remove_failed_toast),
      );
    }
  };

  return (
    <SettingsTab
      title={t(($) => $.page.tabs.mcp)}
      description={t(($) => $.mcp.description)}
      scope="workspace"
      actions={
        canManage ? (
          <Button
            size="sm"
            disabled={renamePending}
            onClick={() => {
              cancelRename();
              setEditingServer(null);
              setEditorOpen(true);
            }}
          >
            <Plus className="h-4 w-4" />
            {t(($) => $.mcp.add_server)}
          </Button>
        ) : undefined
      }
    >
      {!canManage && !currentMember.isLoading ? (
        <SettingsReadOnlyNotice wsId={wsId} />
      ) : null}
      <ToolSourcesOverview />
      <SettingsSection title={t(($) => $.mcp.servers_title)}>
        <SettingsCard>
          {serversQuery.isLoading ? (
            <ul
              role="status"
              aria-busy="true"
              aria-label={t(($) => $.mcp.servers_title)}
              className="pointer-events-none select-none divide-y divide-surface-border"
            >
              {[0, 1].map((idx) => (
                <li
                  key={idx}
                  className="flex min-h-16 items-center gap-3 px-4 py-3"
                >
                  <Skeleton className="size-9 shrink-0 rounded-lg" />
                  <div className="min-w-0 flex-1 space-y-2">
                    <Skeleton className={cn("h-3.5 rounded-full", idx === 0 ? "w-32" : "w-28")} />
                    <Skeleton className={cn("h-2.5 rounded-full", idx === 0 ? "w-44" : "w-36")} />
                  </div>
                  {canManage ? (
                    <div className="flex shrink-0 items-center gap-1">
                      <Skeleton className="size-7 rounded-md" />
                      <Skeleton className="size-7 rounded-md" />
                      <Skeleton className="size-7 rounded-md" />
                    </div>
                  ) : null}
                </li>
              ))}
            </ul>
          ) : servers.length === 0 ? (
            <div className="px-4 py-8 text-center">
              <Server className="mx-auto h-5 w-5 text-muted-foreground" />
              <p className="mt-3 text-body font-medium">
                {t(($) => $.mcp.empty_title)}
              </p>
            </div>
          ) : (
            <ul className="divide-y divide-surface-border">
              {servers.map((server) => (
                <McpServerRow
                  key={server.name}
                  name={server.name}
                  transport={server.transport}
                  meta={
                    server.agent_count === undefined
                      ? undefined
                      : server.agent_count > 0
                        ? t(($) => $.mcp_usage.agent_count, { count: server.agent_count })
                        : t(($) => $.mcp_usage.none)
                  }
                  status={
                    server.enabled === false ? (
                      <Badge variant="secondary">
                        {t(($) => $.mcp.disabled_badge)}
                      </Badge>
                    ) : undefined
                  }
                  canManage={canManage}
                  actionsDisabled={renamePending}
                  rename={
                    renamingServer?.id === server.id
                      ? {
                          draft: renameDraft,
                          error: renameError,
                          pending: renamePending,
                          onChange: (value) => {
                            setRenameDraft(value);
                            setRenameError("");
                          },
                          onCancel: cancelRename,
                          onSubmit: () => void handleRename(),
                        }
                      : undefined
                  }
                  labels={{
                    rename: t(($) => $.mcp.rename_action),
                    renameAria: t(($) => $.mcp.rename_server),
                    renameSave: t(($) => $.mcp.rename_save),
                    renameCancel: t(($) => $.mcp.rename_cancel),
                    configure: t(($) => $.mcp.replace_config),
                    configureAria: t(($) => $.mcp.replace_config),
                    remove: t(($) => $.mcp.remove_action),
                    removeAria: t(($) => $.mcp.remove_server),
                  }}
                  onRenameStart={() => startRename(server)}
                  onConfigure={() => {
                    cancelRename();
                    setEditingServer(server);
                    setEditorOpen(true);
                  }}
                  onRemove={() => {
                    cancelRename();
                    setDeletingServer(server);
                  }}
                />
              ))}
            </ul>
          )}
        </SettingsCard>
      </SettingsSection>

      <McpServerDialog
        open={editorOpen}
        server={dialogServer}
        existingNames={existingNames}
        createPreset={{
          label: t(($) => $.mcp.microsoft_learn_preset),
          name: "microsoft-learn",
          config: { type: "http", url: "https://learn.microsoft.com/api/mcp" },
        }}
        replacementMode={editingServer !== null}
        onOpenChange={setEditorOpen}
        onSave={handleSaveServer}
      />

      <AlertDialog
        open={deletingServer !== null}
        onOpenChange={(open) => {
          if (!open) setDeletingServer(null);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t(($) => $.mcp.delete_title)}</AlertDialogTitle>
            <AlertDialogDescription>
              {t(($) => $.mcp.delete_description, { name: deletingServer?.name ?? "" })}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleteServer.isPending}>
              {t(($) => $.mcp.cancel)}
            </AlertDialogCancel>
            <AlertDialogAction
              onClick={(event) => {
                event.preventDefault();
                void handleDelete();
              }}
              disabled={deleteServer.isPending}
            >
              {deleteServer.isPending ? (
                <Loader2 className="h-4 w-4 animate-spin motion-reduce:animate-none" />
              ) : null}
              {t(($) => $.mcp.delete_confirm)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </SettingsTab>
  );
}

/**
 * Three things give agents outside tools, and they differ in who owns the
 * credential and who can use it. Name all three here — the page people look
 * for when they think "MCP" — and link to the other two.
 */
function ToolSourcesOverview() {
  const { t } = useT("settings");
  const { t: tl } = useT("layout");
  const workspaceSlug = useCurrentWorkspace()?.slug;
  const navigation = useOptionalNavigation();
  const appsAvailable = useComposioAvailable();
  const tabHref = (tab: string) =>
    navigation
      ? settingsHref(navigation.pathname, navigation.searchParams, tab)
      : `?tab=${tab}`;
  const pluginsEnabled = useFeatureEnabled(PLUGINS_V1_FLAG, false);
  const sources = [
    {
      key: "mcp",
      icon: Server,
      title: t(($) => $.page.tabs.mcp),
      description: t(($) => $.mcp_sources.mcp),
      href: null,
    },
    ...(appsAvailable && workspaceSlug
      ? [
          {
            key: "apps",
            icon: Plug,
            title: tl(($) => $.nav.apps),
            description: t(($) => $.mcp_sources.apps),
            href: paths.workspace(workspaceSlug).apps(),
          },
        ]
      : []),
    ...(pluginsEnabled
      ? [
          {
            key: "plugins",
            icon: Blocks,
            title: t(($) => $.page.tabs.plugins),
            description: t(($) => $.mcp_sources.plugins),
            href: tabHref("plugins"),
          },
        ]
      : []),
  ];
  // With nothing to compare against, the explainer would only restate the
  // page description.
  if (sources.length < 2) return null;
  return (
    <SettingsSection title={t(($) => $.mcp_sources.title)}>
      <div className="@container">
        <div
          className={cn(
            "grid overflow-hidden rounded-xl border border-surface-border bg-surface",
            sources.length === 3 ? "@min-[42rem]:grid-cols-3" : "@min-[30rem]:grid-cols-2",
          )}
        >
          {sources.map((source, index) => {
            const Icon = source.icon;
            const body = (
              <>
                <span className="flex min-w-0 items-center gap-2 text-body font-medium">
                  <Icon className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                  <span className="min-w-0 truncate">{source.title}</span>
                  {source.href ? (
                    <ArrowRight
                      className="ml-auto size-3.5 shrink-0 text-muted-foreground"
                      aria-hidden="true"
                    />
                  ) : (
                    <span className="ml-auto shrink-0 whitespace-nowrap rounded-full bg-muted px-2 py-0.5 text-micro font-medium text-muted-foreground">
                      {t(($) => $.mcp_sources.current)}
                    </span>
                  )}
                </span>
                <span className="mt-1.5 block text-caption leading-5 text-muted-foreground">
                  {source.description}
                </span>
              </>
            );
            const className = cn(
              "block min-w-0 px-4 py-3",
              index > 0 &&
                (sources.length === 3
                  ? "border-t border-surface-border @min-[42rem]:border-l @min-[42rem]:border-t-0"
                  : "border-t border-surface-border @min-[30rem]:border-l @min-[30rem]:border-t-0"),
            );
            return source.href ? (
              <AppLink
                key={source.key}
                href={source.href}
                className={cn(
                  className,
                  "transition-colors hover:bg-surface-hover focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-ring",
                )}
              >
                {body}
              </AppLink>
            ) : (
              <div key={source.key} className={cn(className, "bg-muted/30")}>
                {body}
              </div>
            );
          })}
        </div>
      </div>
    </SettingsSection>
  );
}
