"use client";

import { useT } from "../../i18n";
import { ConnectionForm } from "./connection-form";
import { validLimits } from "./connection-limits";
import { CONTEXTDB_AGENTS_API_NAME } from "@multica/core/runtimes";
import { useId, useState } from "react";
import {
  LIMIT_BOUNDS,
  useCheckAgentsApi,
  useSaveAgentsApi,
  type AgentsApiConnection,
} from "@multica/core/runtimes/agents-api";
import { Input } from "@multica/ui/components/ui/input";
import { Switch } from "@multica/ui/components/ui/switch";

const CONTEXTDB_HOSTNAME = "context-database.aliyuncs.com";

export function useAgentsApiCredential(baseUrl: string) {
  const { t } = useT("runtimes");
  try {
    const { protocol, hostname } = new URL(baseUrl);
    if (protocol === "https:" && hostname === CONTEXTDB_HOSTNAME) {
      return { label: t(($) => $.agents_api.api_key), placeholder: "ctxdb-…" };
    }
  } catch {
    // The URL field may be incomplete while editing.
  }
  return { label: t(($) => $.managed_connection.connect.token), placeholder: "pt-…" };
}

export function PassTokenViaEnvironmentToggle({
  checked,
  disabled,
  onCheckedChange,
}: {
  checked: boolean;
  disabled?: boolean;
  onCheckedChange: (checked: boolean) => void;
}) {
  const { t } = useT("runtimes");
  const id = useId();

  return (
    <div className="flex items-start gap-3 rounded-lg border px-3 py-2.5">
      <div className="min-w-0 flex-1">
        <label htmlFor={id} className="block text-caption font-medium">
          {t(($) => $.agents_api.pass_token_via_environment)}
        </label>
        <p className="mt-0.5 text-caption leading-relaxed text-muted-foreground">
          {t(($) => $.agents_api.pass_token_via_environment_hint)}
        </p>
      </div>
      <Switch
        id={id}
        checked={checked}
        disabled={disabled}
        aria-label={t(($) => $.agents_api.pass_token_via_environment)}
        onCheckedChange={onCheckedChange}
      />
    </div>
  );
}

export function AgentsApiConnectForm({
  wsId,
  connection,
  submitLabel,
  onConnected,
}: {
  wsId: string;
  connection: AgentsApiConnection;
  submitLabel: string;
  onConnected?: () => void;
}) {
  const { t } = useT("runtimes");
  const save = useSaveAgentsApi(wsId);
  const check = useCheckAgentsApi(wsId);

  const [apiUrl, setApiUrl] = useState(
    connection.baseUrl || `https://${CONTEXTDB_HOSTNAME}/`,
  );
  const [token, setToken] = useState("");
  const [passTokenViaEnvironment, setPassTokenViaEnvironment] = useState(
    connection.passTokenViaEnvironment,
  );
  const [maxConcurrency, setMaxConcurrency] = useState(
    connection.maxConcurrency,
  );
  const [runTimeoutMinutes, setRunTimeoutMinutes] = useState(
    connection.runTimeoutMinutes,
  );

  const baseUrl = apiUrl.trim();
  const credential = useAgentsApiCredential(baseUrl);
  const trimmedToken = token.trim();

  const limits = { maxConcurrency, runTimeoutMinutes };
  const limitsValid = validLimits(limits, LIMIT_BOUNDS);
  const canSubmit =
    baseUrl.startsWith("https://") && !!trimmedToken && !check.isPending && limitsValid && !save.isPending;
  const submit = async () => {
    if (!canSubmit) return;
    try {
      const input = {
        name: connection.name || CONTEXTDB_AGENTS_API_NAME,
        baseUrl,
        token: trimmedToken,
        passTokenViaEnvironment,
        maxConcurrency,
        runTimeoutMinutes,
      };
      await check.mutateAsync(input);
      await save.mutateAsync(input);
      setToken("");
      onConnected?.();
    } catch {
      /* Mutation error is rendered below. */
    }
  };

  return (
    <ConnectionForm disclosure={t(($) => $.agents_api.data_disclosure)}
      limits={limits} bounds={LIMIT_BOUNDS}
      setMaxConcurrency={setMaxConcurrency} setRunTimeoutMinutes={setRunTimeoutMinutes}
      canSubmit={canSubmit} pending={save.isPending || check.isPending} error={check.error ?? save.error} submit={submit} submitLabel={submitLabel}
    >
      <label className="block space-y-1.5">
        <span className="block text-caption font-medium">
          {t(($) => $.agents_api.api_url)}
        </span>
        <Input
          type="url"
          required
          value={apiUrl}
          disabled={save.isPending}
          onChange={(event) => setApiUrl(event.target.value)}
        />
      </label>
      <label className="block space-y-2">
        <span className="block text-caption font-medium">
          {credential.label}
        </span>
        <Input
          type="password"
          autoComplete="new-password"
          value={token}
          placeholder={credential.placeholder}
          aria-invalid={check.isError}
          disabled={save.isPending}
          className="font-mono"
          onChange={(event) => setToken(event.target.value)}
        />
      </label>
      <PassTokenViaEnvironmentToggle
        checked={passTokenViaEnvironment}
        disabled={save.isPending}
        onCheckedChange={setPassTokenViaEnvironment}
      />
    </ConnectionForm>
  );
}
