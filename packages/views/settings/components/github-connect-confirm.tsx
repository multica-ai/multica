"use client";

import { useEffect, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Radio } from "@base-ui/react/radio";
import { RadioGroup } from "@base-ui/react/radio-group";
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
import { Button } from "@multica/ui/components/ui/button";
import { ExternalLink } from "@multica/ui/icons";
import { api, ApiError, errorCode } from "@multica/core/api";
import {
  GITHUB_GRANT_PARAM,
  githubKeys,
  readGitHubInstallGrant,
  useGitHubConnectionStore,
  type GitHubInstallGrant,
} from "@multica/core/github";
import { useNavigation } from "../../navigation";
import { useT } from "../../i18n";

/**
 * GitHub's callback returns here with a signed grant naming the accounts the
 * person controls. Nothing is connected until an owner or admin clicks Connect,
 * so this must never submit on its own.
 */
export function GitHubConnectConfirm({
  workspace,
  canManage,
  onInstallNew,
}: {
  workspace: { id: string; name: string };
  /** Undefined until the server has said whether the viewer can manage GitHub. */
  canManage: boolean | undefined;
  onInstallNew: () => void;
}) {
  const { t } = useT("settings");
  const navigation = useNavigation();
  const queryClient = useQueryClient();
  const [open, setOpen] = useState(false);
  // Kept while the dialog animates out.
  const [request, setRequest] = useState<{ token: string; grant: GitHubInstallGrant } | null>(null);
  const [selectedID, setSelectedID] = useState<number | null>(null);
  const [connecting, setConnecting] = useState(false);
  const [error, setError] = useState("");
  const handledToken = useRef("");
  const cancelRef = useRef<HTMLButtonElement>(null);
  const token = navigation.searchParams.get(GITHUB_GRANT_PARAM);

  useEffect(() => {
    if (!token || canManage === undefined || handledToken.current === token) return;
    handledToken.current = token;

    const grant = readGitHubInstallGrant(token);
    if (!canManage) {
      toast.error(t(($) => $.github.errors.admin_required));
    } else if (!grant || grant.workspace_id !== workspace.id) {
      toast.error(t(($) => $.github.errors.invalid_state));
    } else {
      const [first, ...others] = grant.installations;
      setRequest({ token, grant });
      setSelectedID(first && others.length === 0 ? first.id : null);
      setError("");
      setOpen(true);
    }

    const next = new URLSearchParams(navigation.searchParams);
    next.delete(GITHUB_GRANT_PARAM);
    const search = next.toString();
    navigation.replace(`${navigation.pathname}${search ? `?${search}` : ""}`);
  }, [token, canManage, workspace.id, navigation, t]);

  async function handleConnect() {
    if (!request || selectedID === null || connecting) return;
    const connectionID = request.grant.connection_id;
    const store = useGitHubConnectionStore.getState();
    setConnecting(true);
    setError("");
    // Completing this connection is what opens the repository picker.
    store.begin(workspace.id, connectionID);
    try {
      const installation = await api.bindGitHubInstallation(workspace.id, {
        grant: request.token,
        installation_id: selectedID,
      });
      await queryClient.invalidateQueries({ queryKey: githubKeys.all(workspace.id) });
      store.complete({ installation, connection_id: connectionID });
      setOpen(false);
    } catch (e) {
      store.reset(workspace.id);
      setError(
        errorCode(e) === "github_grant_invalid"
          ? t(($) => $.github.errors.invalid_state)
          : e instanceof ApiError && e.status === 403
            ? t(($) => $.github.errors.admin_required)
            : t(($) => $.github.errors.persist_failed),
      );
    } finally {
      setConnecting(false);
    }
  }

  const installations = request?.grant.installations ?? [];
  const single = installations.length === 1 ? installations[0] : undefined;
  const title = single
    ? t(($) => $.github.connect_confirm_title, { login: single.login, workspace: workspace.name })
    : t(($) => $.github.connect_choose_title, { workspace: workspace.name });

  return (
    <AlertDialog
      open={open}
      onOpenChange={(next) => {
        if (!next && !connecting) setOpen(false);
      }}
    >
      <AlertDialogContent initialFocus={single ? cancelRef : undefined}>
        <AlertDialogHeader>
          <AlertDialogTitle>{title}</AlertDialogTitle>
          <AlertDialogDescription>
            {t(($) => $.github.connect_confirm_description)}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <div className="flex min-w-0 flex-col items-start gap-3">
          {single ? null : (
            <RadioGroup
              aria-label={title}
              value={selectedID}
              onValueChange={(value) => setSelectedID(value)}
              disabled={connecting}
              className="flex max-h-60 w-full flex-col gap-0.5 overflow-y-auto"
            >
              {installations.map((installation) => (
                <Radio.Root
                  key={installation.id}
                  value={installation.id}
                  className="group/account flex w-full cursor-pointer items-center gap-3 rounded-md px-2 py-2 text-left text-body transition-colors duration-100 ease-ui-out hover:bg-surface-hover focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-ring motion-reduce:transition-none data-checked:bg-surface-selected data-disabled:pointer-events-none"
                >
                  <span
                    aria-hidden="true"
                    className="flex size-4 shrink-0 items-center justify-center rounded-full border border-input bg-surface group-data-checked/account:border-primary group-data-checked/account:bg-primary"
                  >
                    <Radio.Indicator className="size-1.5 rounded-full bg-primary-foreground" />
                  </span>
                  <span className="min-w-0 break-words">{installation.login}</span>
                </Radio.Root>
              ))}
            </RadioGroup>
          )}
          <Button
            variant="link"
            size="sm"
            className="h-auto max-w-full p-0 text-left font-normal whitespace-normal text-muted-foreground"
            disabled={connecting}
            onClick={() => {
              setOpen(false);
              onInstallNew();
            }}
          >
            {t(($) => $.github.install_new)}
            <ExternalLink />
          </Button>
          {error ? (
            <p role="alert" className="text-caption text-pretty text-destructive">
              {error}
            </p>
          ) : null}
        </div>
        <AlertDialogFooter>
          <AlertDialogCancel ref={cancelRef} disabled={connecting}>
            {t(($) => $.github.disconnect_confirm_cancel)}
          </AlertDialogCancel>
          <AlertDialogAction
            className="min-w-28"
            onClick={handleConnect}
            disabled={connecting || selectedID === null}
            aria-busy={connecting || undefined}
          >
            {connecting
              ? t(($) => $.github.connect_confirming)
              : t(($) => $.github.connect_confirm_action)}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
