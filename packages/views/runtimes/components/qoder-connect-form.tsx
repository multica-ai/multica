"use client";
import { useConnectionEnvironment } from "./use-connection-environment";
import { ConnectionForm } from "./connection-form";
import { validLimits } from "./connection-limits";
import { ConnectionDisclosure } from "./connection-disclosure";
import { useState } from "react";
import {
  CircleAlert,
  FolderGit2,
} from "@multica/ui/icons";
import {
  LIMIT_BOUNDS,
  QODER_REGIONS,
  useQoderEnvironments,
  useSaveQoder,
  type QoderConnection,
  type QoderRegion,
} from "@multica/core/runtimes/qoder";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";

const DEFAULT_NAME = "Qoder Cloud Agents";

export function regionOf(baseUrl: string): QoderRegion {
  return (
    (Object.keys(QODER_REGIONS) as QoderRegion[]).find(
      (key) => QODER_REGIONS[key] === baseUrl,
    ) ?? "global"
  );
}

export function RegionToggle({
  value,
  onChange,
  disabled,
  labelledBy,
}: {
  value: QoderRegion;
  onChange: (region: QoderRegion) => void;
  disabled?: boolean;
  labelledBy: string;
}) {
  const { t } = useT("runtimes");
  return (
    <div
      role="radiogroup"
      aria-labelledby={labelledBy}
      className="grid grid-cols-2 gap-0.5 rounded-lg bg-muted p-0.5"
    >
      {(["global", "cn"] as const).map((region) => (
        <button
          key={region}
          type="button"
          role="radio"
          aria-checked={value === region}
          disabled={disabled}
          onClick={() => onChange(region)}
          className={cn(
            "truncate rounded-md px-2 py-1.5 text-caption text-muted-foreground transition-colors",
            "hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
            value === region && "bg-background font-medium text-foreground shadow-surface",
          )}
        >
          {region === "global"
            ? t(($) => $.qoder.region_global)
            : t(($) => $.qoder.region_cn)}
        </button>
      ))}
    </div>
  );
}

/**
 * First-time Qoder connection: region, PAT and environment up front, the
 * optional GitHub and execution settings folded away. Saving starts the
 * managed runtime; editing an existing connection stays in
 * QoderConfiguration.
 */
export function QoderConnectForm({
  wsId,
  connection,
  submitLabel,
  onConnected,
}: {
  wsId: string;
  connection: QoderConnection;
  submitLabel: string;
  onConnected?: () => void;
}) {
  const { t } = useT("runtimes");
  const save = useSaveQoder(wsId);
  const environments = useQoderEnvironments(wsId);

  const [region, setRegion] = useState<QoderRegion>(() =>
    regionOf(connection.baseUrl),
  );
  const [token, setToken] = useState("");
  const [showRepos, setShowRepos] = useState(false);
  const [repos, setRepos] = useState<{ url: string; token: string }[]>([]);
  const [maxConcurrency, setMaxConcurrency] = useState(
    connection.maxConcurrency,
  );
  const [runTimeoutMinutes, setRunTimeoutMinutes] = useState(
    connection.runTimeoutMinutes,
  );

  const baseUrl = QODER_REGIONS[region];
  const trimmedToken = token.trim();

  const { environmentId, setEnvironmentId, environmentValid } = useConnectionEnvironment(
    environments, { baseUrl, token: trimmedToken, canLoad: !!trimmedToken },
  );
  const reposValid = repos.every(
    (row) => row.url.trim().length > 0 && row.token.trim().length > 0,
  );
  const limits = { maxConcurrency, runTimeoutMinutes };
  const limitsValid = validLimits(limits, LIMIT_BOUNDS);
  const canSubmit =
    environmentValid && reposValid && limitsValid && !save.isPending;
  const otherRegion: QoderRegion = region === "cn" ? "global" : "cn";

  const submit = async () => {
    if (!canSubmit) return;
    try {
      await save.mutateAsync({
        name: connection.name || DEFAULT_NAME,
        baseUrl,
        environmentId,
        qoderToken: trimmedToken,
        githubTokens: Object.fromEntries(
          repos.map((row) => [row.url.trim(), row.token.trim()]),
        ),
        maxConcurrency,
        runTimeoutMinutes,
      });
      setToken("");
      onConnected?.();
    } catch {
      /* Mutation error is rendered below. */
    }
  };

  return (
    <ConnectionForm emptyCatalogLabel={t(($) => $.qoder.no_environments)} disclosure={t(($) => $.qoder.data_disclosure)}
      items={environments.data} loading={environments.isPending} succeeded={environments.isSuccess}
      environmentId={environmentId} setEnvironmentId={setEnvironmentId}
      limits={limits} bounds={LIMIT_BOUNDS}
      setMaxConcurrency={setMaxConcurrency} setRunTimeoutMinutes={setRunTimeoutMinutes}
      canSubmit={canSubmit} pending={save.isPending} error={save.error} submit={submit} submitLabel={submitLabel}
      extraOptions={
        <ConnectionDisclosure
          icon={FolderGit2}
          title={t(($) => $.qoder.repositories)}
          summary={
            repos.length > 0
              ? t(($) => $.qoder.connect.repo_count, { count: repos.length })
              : t(($) => $.qoder.connect.optional)
          }
          open={showRepos}
          onToggle={() => setShowRepos((open) => !open)}
        >
          <p className="text-caption text-muted-foreground">
            {t(($) => $.qoder.repositories_hint)}
          </p>
          {repos.map((row, index) => (
            <div key={index} className="space-y-2 rounded-md bg-muted/40 p-2.5">
              <Input
                type="url"
                value={row.url}
                aria-label={t(($) => $.qoder.github_url)}
                placeholder="https://github.com/org/repo"
                disabled={save.isPending}
                onChange={(event) =>
                  setRepos((old) =>
                    old.map((r, i) =>
                      i === index ? { ...r, url: event.target.value } : r,
                    ),
                  )
                }
              />
              <Input
                type="password"
                autoComplete="new-password"
                value={row.token}
                aria-label={t(($) => $.qoder.github_token)}
                placeholder={t(($) => $.qoder.github_token)}
                disabled={save.isPending}
                onChange={(event) =>
                  setRepos((old) =>
                    old.map((r, i) =>
                      i === index ? { ...r, token: event.target.value } : r,
                    ),
                  )
                }
              />
              <Button
                type="button"
                size="xs"
                variant="ghost"
                disabled={save.isPending}
                onClick={() =>
                  setRepos((old) => old.filter((_, i) => i !== index))
                }
              >
                {t(($) => $.qoder.remove)}
              </Button>
            </div>
          ))}
          <Button
            type="button"
            size="xs"
            variant="outline"
            disabled={save.isPending}
            onClick={() => setRepos((old) => [...old, { url: "", token: "" }])}
          >
            {t(($) => $.qoder.add_repository)}
          </Button>
        </ConnectionDisclosure>
      }
    >
      <div className="space-y-2">
        <p id="qoder-connect-region" className="text-caption font-medium">
          {t(($) => $.qoder.region)}
        </p>
        <RegionToggle
          value={region}
          onChange={setRegion}
          disabled={save.isPending}
          labelledBy="qoder-connect-region"
        />
        <p className="text-caption text-muted-foreground">
          {t(($) => $.qoder.region_hint)}
        </p>
      </div>

      <label className="block space-y-2">
        <span className="block text-caption font-medium">
          {t(($) => $.managed_connection.connect.token)}
        </span>
        <Input
          type="password"
          autoComplete="new-password"
          value={token}
          // eslint-disable-next-line no-restricted-syntax -- Qoder token prefix
          placeholder="pt-…"
          aria-invalid={environments.isError}
          disabled={save.isPending}
          className="font-mono"
          onChange={(event) => setToken(event.target.value)}
        />
      </label>
      {environments.isError ? (
        <div className="-mt-3 space-y-2">
          <p
            role="alert"
            className="flex items-start gap-1.5 text-caption text-destructive"
          >
            <CircleAlert aria-hidden="true" className="mt-0.5 size-3.5 shrink-0" />
            <span className="min-w-0 break-words">
              {t(($) => $.qoder.connect.token_rejected, {
                region:
                  region === "global"
                    ? t(($) => $.qoder.region_global)
                    : t(($) => $.qoder.region_cn),
              })}
            </span>
          </p>
          <Button
            type="button"
            size="xs"
            variant="outline"
            onClick={() => setRegion(otherRegion)}
          >
            {otherRegion === "cn"
              ? t(($) => $.qoder.connect.retry_cn)
              : t(($) => $.qoder.connect.retry_global)}
          </Button>
        </div>
      ) : null}
    </ConnectionForm>
  );
}
