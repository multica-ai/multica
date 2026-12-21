"use client";
import { useConnectionEnvironment, useSavedEnvironmentName } from "./use-connection-environment";
import { ConnectionCard } from "./connection-card";
import { EditConnectionDialog } from "./edit-connection-dialog";
import { ConnectionLimitsCard } from "./connection-limits";
import { ConnectionSection as QoderSection, Fact } from "./connection-section";
export { ConnectionSection as QoderSection } from "./connection-section";
import { useState } from "react";
import { ExternalLink, FolderGit2, KeyRound, Loader2, MoreHorizontal, Plus, Trash2 } from "@multica/ui/icons";
import { toast } from "sonner";
import {
  LIMIT_BOUNDS,
  QODER_REGIONS,
  useCheckQoder,
  useQoderEnvironments,
  useSaveQoder,
  type QoderConnection,
  type QoderInput,
} from "@multica/core/runtimes/qoder";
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
import { DeferredTooltip } from "@multica/ui/components/common/deferred-tooltip";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { Input } from "@multica/ui/components/ui/input";
import { openExternal } from "../../platform";
import { useT } from "../../i18n";
import { regionOf, RegionToggle } from "./qoder-connect-form";

/**
 * The saved connection as a save payload. A blank token and omitted
 * repositories keep what the server already stores.
 */
export function savedQoderInput(
  data: QoderConnection,
  fallbackName: string,
): QoderInput {
  return {
    name: data.name || fallbackName,
    baseUrl: data.baseUrl || QODER_REGIONS.global,
    environmentId: data.environmentId,
    qoderToken: "",
    maxConcurrency: data.maxConcurrency,
    runTimeoutMinutes: data.runTimeoutMinutes,
  };
}

/** Keeps every saved repository token except the ones in `change`. */
function repositoryTokens(
  repositories: string[],
  change: Record<string, string | null>,
): Record<string, string> {
  const tokens: Record<string, string> = {};
  for (const url of repositories) tokens[url] = "";
  for (const [url, token] of Object.entries(change)) {
    if (token === null) delete tokens[url];
    else tokens[url] = token;
  }
  return tokens;
}

/** Matches the server's repository key, so a re-added repository replaces its token. */
function repositoryKey(url: string): string {
  return url
    .trim()
    .replace(/\/+$/, "")
    .replace(/\.git$/, "")
    .toLowerCase();
}

function repositoryLabel(url: string): string {
  return url.replace(/^https:\/\/github\.com\//, "");
}

export function QoderConnectionCard({
  wsId,
  data,
  canManage,
}: {
  wsId: string;
  data: QoderConnection;
  canManage: boolean;
}) {
  const { t } = useT("runtimes");
  const check = useCheckQoder(wsId);
  const environments = useQoderEnvironments(wsId);
  const environmentName = useSavedEnvironmentName(environments, data.baseUrl, data.environmentId, canManage && data.hasToken);
  const region =
    regionOf(data.baseUrl) === "cn"
      ? t(($) => $.qoder.region_cn)
      : t(($) => $.qoder.region_global);

  const test = () =>
    check.mutate(savedQoderInput(data, t(($) => $.qoder.cloud_title)), {
      onSuccess: () => toast.success(t(($) => $.managed_connection.check_passed)),
      onError: (err) =>
        toast.error(t(($) => $.managed_connection.check_failed), {
          description: err.message,
        }),
    });

  return (
    <ConnectionCard disclosureTitle={t(($) => $.qoder.data_disclosure_title)} canManage={canManage} checking={check.isPending}
      onCheck={test} disclosure={t(($) => $.qoder.data_disclosure)}
      environmentName={environmentName} hasToken={data.hasToken}
      endpointFact={<Fact label={t(($) => $.qoder.region)}>{region}</Fact>}
      editDialog={(onClose) => <EditQoderConnection wsId={wsId} data={data} onClose={onClose} />}
    />
  );
}

function EditQoderConnection({
  wsId,
  data,
  onClose,
}: {
  wsId: string;
  data: QoderConnection;
  onClose: () => void;
}) {
  const { t } = useT("runtimes");
  const save = useSaveQoder(wsId);
  const check = useCheckQoder(wsId);
  const environments = useQoderEnvironments(wsId);
  const savedRegion = regionOf(data.baseUrl);
  const [name, setName] = useState(
    data.name || t(($) => $.qoder.cloud_title),
  );
  const [region, setRegion] = useState(savedRegion);
  const [token, setToken] = useState("");

  const baseUrl = QODER_REGIONS[region];
  const trimmedToken = token.trim();
  // A token only works on the site that issued it.
  const needsToken = region !== savedRegion || !data.hasToken;
  const canLoad = !!trimmedToken || !needsToken;
  const busy = save.isPending || check.isPending;

  const { environmentId, setEnvironmentId, load, environmentValid } = useConnectionEnvironment(
    environments, { baseUrl, token: trimmedToken, canLoad, savedId: data.environmentId },
  );
  const canSubmit =
    environmentValid && !!name.trim() && canLoad && !busy;

  const submit = async () => {
    if (!canSubmit) return;
    const input: QoderInput = {
      ...savedQoderInput(data, name.trim()),
      name: name.trim(),
      baseUrl,
      environmentId,
      qoderToken: trimmedToken,
    };
    try {
      await check.mutateAsync(input);
      await save.mutateAsync(input);
      toast.success(t(($) => $.managed_connection.saved));
      onClose();
    } catch {
      /* The error is rendered in the dialog. */
    }
  };

  const error = check.error ?? save.error;

  return (
    <EditConnectionDialog emptyCatalogLabel={t(($) => $.qoder.no_environments)} busy={busy} onClose={onClose}
      name={name} setName={setName}
      environmentId={environmentId}
      setEnvironmentId={(id) => { setEnvironmentId(id); check.reset(); save.reset(); }}
      items={environments.data} loading={environments.isPending}
      succeeded={environments.isSuccess} catalogError={environments.error}
      canLoad={canLoad} load={load} error={error} canSubmit={canSubmit} submit={submit}
      credentialFields={
        <>
          <div className="space-y-1.5">
            <p id="qoder-edit-region" className="text-caption font-medium">
              {t(($) => $.qoder.region)}
            </p>
            <RegionToggle
              value={region}
              onChange={(next) => {
                setRegion(next);
                check.reset();
                save.reset();
              }}
              disabled={busy}
              labelledBy="qoder-edit-region"
            />
          </div>
          <label className="block space-y-1.5">
            <span className="block text-caption font-medium">
              {t(($) => $.managed_connection.connect.token)}
            </span>
            <Input
              type="password"
              autoComplete="new-password"
              value={token}
              required={needsToken}
              placeholder={
                // eslint-disable-next-line no-restricted-syntax -- technical Qoder PAT prefix
                needsToken ? "pt-…" : t(($) => $.managed_connection.keep_secret)
              }
              disabled={busy}
              className="font-mono"
              onChange={(event) => {
                setToken(event.target.value);
                check.reset();
                save.reset();
              }}
            />
            {region !== savedRegion && (
              <span className="block text-caption text-muted-foreground">
                {t(($) => $.qoder.region_hint)}
              </span>
            )}
          </label>
        </>
      }
    />
  );
}

export function QoderRepositoriesCard({
  wsId,
  data,
  canManage,
}: {
  wsId: string;
  data: QoderConnection;
  canManage: boolean;
}) {
  const { t } = useT("runtimes");
  const [editing, setEditing] = useState<{ url: string | null } | null>(null);
  const [removing, setRemoving] = useState<string | null>(null);
  const repositories = data.repositories;

  return (
    <QoderSection
      title={t(($) => $.qoder.repositories)}
      count={repositories.length || undefined}
      actions={
        canManage ? (
          <Button
            size="xs"
            variant="outline"
            onClick={() => setEditing({ url: null })}
          >
            <Plus aria-hidden="true" />
            {t(($) => $.qoder.add_repository)}
          </Button>
        ) : null
      }
      footer={
        repositories.length > 0
          ? t(($) => $.qoder.page.repositories_hint)
          : undefined
      }
    >
      {repositories.length === 0 ? (
        <p className="px-4 py-6 text-center text-caption text-muted-foreground">
          {t(($) => $.qoder.page.repositories_hint)}
        </p>
      ) : (
        <ul className="divide-y">
          {repositories.map((url) => (
            <li key={url} className="flex items-center gap-3 py-2 pl-4 pr-2">
              <span className="flex size-7 shrink-0 items-center justify-center rounded-md border bg-background text-muted-foreground">
                <FolderGit2 aria-hidden="true" className="size-3.5" />
              </span>
              <div className="min-w-0 flex-1">
                <p className="truncate text-label font-medium">
                  {repositoryLabel(url)}
                </p>
                <p className="text-caption text-muted-foreground">
                  {t(($) => $.qoder.page.repo_token_saved)}
                </p>
              </div>
              {canManage && (
                <DropdownMenu>
                  <DeferredTooltip
                    content={t(($) => $.qoder.page.repo_actions, {
                      repo: repositoryLabel(url),
                    })}
                    trigger={
                      <DropdownMenuTrigger
                        render={
                          <Button
                            size="icon-sm"
                            variant="ghost"
                            aria-label={t(($) => $.qoder.page.repo_actions, {
                              repo: repositoryLabel(url),
                            })}
                            className="text-muted-foreground"
                          >
                            <MoreHorizontal aria-hidden="true" />
                          </Button>
                        }
                      />
                    }
                  />
                  <DropdownMenuContent align="end" className="w-44">
                    <DropdownMenuItem onClick={() => setEditing({ url })}>
                      <KeyRound aria-hidden="true" className="size-3.5" />
                      {t(($) => $.qoder.page.replace_token)}
                    </DropdownMenuItem>
                    <DropdownMenuItem onClick={() => openExternal(url)}>
                      <ExternalLink aria-hidden="true" className="size-3.5" />
                      {t(($) => $.qoder.page.open_on_github)}
                    </DropdownMenuItem>
                    <DropdownMenuSeparator />
                    <DropdownMenuItem
                      variant="destructive"
                      onClick={() => setRemoving(url)}
                    >
                      <Trash2 aria-hidden="true" className="size-3.5" />
                      {t(($) => $.qoder.remove)}
                    </DropdownMenuItem>
                  </DropdownMenuContent>
                </DropdownMenu>
              )}
            </li>
          ))}
        </ul>
      )}
      {editing && (
        <RepositoryDialog
          wsId={wsId}
          data={data}
          url={editing.url}
          onClose={() => setEditing(null)}
        />
      )}
      {removing && (
        <RemoveRepositoryDialog
          wsId={wsId}
          data={data}
          url={removing}
          onClose={() => setRemoving(null)}
        />
      )}
    </QoderSection>
  );
}

/** Adds a repository, or replaces the token of `url` when given. */
function RepositoryDialog({
  wsId,
  data,
  url: fixedUrl,
  onClose,
}: {
  wsId: string;
  data: QoderConnection;
  url: string | null;
  onClose: () => void;
}) {
  const { t } = useT("runtimes");
  const save = useSaveQoder(wsId);
  const [url, setUrl] = useState(fixedUrl ?? "");
  const [token, setToken] = useState("");
  const canSubmit = !!url.trim() && !!token.trim() && !save.isPending;

  const submit = async () => {
    if (!canSubmit) return;
    const key =
      data.repositories.find((saved) => saved === repositoryKey(url)) ??
      url.trim();
    try {
      await save.mutateAsync({
        ...savedQoderInput(data, t(($) => $.qoder.cloud_title)),
        githubTokens: repositoryTokens(data.repositories, {
          [key]: token.trim(),
        }),
      });
      onClose();
    } catch {
      /* The error is rendered in the dialog. */
    }
  };

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !save.isPending) onClose();
      }}
    >
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>
            {fixedUrl
              ? t(($) => $.qoder.page.replace_token_title, {
                  repo: repositoryLabel(fixedUrl),
                })
              : t(($) => $.qoder.add_repository)}
          </DialogTitle>
          <DialogDescription>
            {t(($) => $.qoder.page.repositories_hint)}
          </DialogDescription>
        </DialogHeader>
        <form
          className="space-y-4"
          onSubmit={(event) => {
            event.preventDefault();
            void submit();
          }}
        >
          {!fixedUrl && (
            <label className="block space-y-1.5">
              <span className="block text-caption font-medium">
                {t(($) => $.qoder.github_url)}
              </span>
              <Input
                type="url"
                required
                value={url}
                placeholder="https://github.com/org/repo"
                disabled={save.isPending}
                onChange={(event) => {
                  setUrl(event.target.value);
                  save.reset();
                }}
              />
            </label>
          )}
          <label className="block space-y-1.5">
            <span className="block text-caption font-medium">
              {t(($) => $.qoder.github_token)}
            </span>
            <Input
              type="password"
              autoComplete="new-password"
              required
              value={token}
              disabled={save.isPending}
              className="font-mono"
              onChange={(event) => {
                setToken(event.target.value);
                save.reset();
              }}
            />
          </label>
          {save.error && (
            <p role="alert" className="text-caption text-destructive">
              {save.error.message}
            </p>
          )}
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              disabled={save.isPending}
              onClick={onClose}
            >
              {t(($) => $.managed_connection.cancel)}
            </Button>
            <Button
              type="submit"
              disabled={!canSubmit}
              aria-busy={save.isPending}
            >
              {save.isPending && (
                <Loader2 aria-hidden="true" className="animate-spin motion-reduce:animate-none" />
              )}
              {t(($) => $.managed_connection.page.save)}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function RemoveRepositoryDialog({
  wsId,
  data,
  url,
  onClose,
}: {
  wsId: string;
  data: QoderConnection;
  url: string;
  onClose: () => void;
}) {
  const { t } = useT("runtimes");
  const save = useSaveQoder(wsId);
  return (
    <AlertDialog
      open
      onOpenChange={(open) => {
        if (!open && !save.isPending) onClose();
      }}
    >
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>
            {t(($) => $.qoder.page.remove_repository_title, {
              repo: repositoryLabel(url),
            })}
          </AlertDialogTitle>
          <AlertDialogDescription>
            {t(($) => $.qoder.page.remove_repository_description)}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel disabled={save.isPending}>
            {t(($) => $.managed_connection.cancel)}
          </AlertDialogCancel>
          <AlertDialogAction
            variant="destructive"
            disabled={save.isPending}
            aria-busy={save.isPending}
            onClick={() =>
              save.mutate(
                {
                  ...savedQoderInput(data, t(($) => $.qoder.cloud_title)),
                  githubTokens: repositoryTokens(data.repositories, {
                    [url]: null,
                  }),
                },
                {
                  onSuccess: onClose,
                  onError: (err) => toast.error(err.message),
                },
              )
            }
          >
            {t(($) => $.qoder.remove)}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

export function QoderLimitsCard({
  wsId,
  data,
  canManage,
}: {
  wsId: string;
  data: QoderConnection;
  canManage: boolean;
}) {
  const { t } = useT("runtimes");
  const save = useSaveQoder(wsId);
  return (
    <ConnectionLimitsCard data={data} canManage={canManage}
      bounds={LIMIT_BOUNDS}
      pending={save.isPending} error={save.error} reset={save.reset}
      save={(limits) => save.mutateAsync({ ...savedQoderInput(data, t(($) => $.qoder.cloud_title)), ...limits })}
    />
  );
}
