"use client";

import { useT } from "../../i18n";
import { ConnectionCard } from "./connection-card";
import { EditConnectionDialog } from "./edit-connection-dialog";
import { ConnectionLimitsCard } from "./connection-limits";
import { Fact } from "./connection-section";
export { ConnectionSection as AgentsApiSection } from "./connection-section";
import { useState } from "react";
import { toast } from "sonner";
import {
  LIMIT_BOUNDS,
  useCheckAgentsApi,
  useSaveAgentsApi,
  type AgentsApiConnection,
  type AgentsApiInput,
} from "@multica/core/runtimes/agents-api";
import { Input } from "@multica/ui/components/ui/input";
import {
  useAgentsApiCredential,
  PassTokenViaEnvironmentToggle,
} from "./agents-api-connect-form";

/** A blank token keeps the saved credential when editing the connection. */
export function savedAgentsApiInput(
  data: AgentsApiConnection,
  fallbackName: string,
): AgentsApiInput {
  return {
    name: data.name || fallbackName,
    baseUrl: data.baseUrl,
    token: "",
    passTokenViaEnvironment: data.passTokenViaEnvironment,
    maxConcurrency: data.maxConcurrency,
    runTimeoutMinutes: data.runTimeoutMinutes,
  };
}

export function AgentsApiConnectionCard({
  wsId,
  data,
  canManage,
}: {
  wsId: string;
  data: AgentsApiConnection;
  canManage: boolean;
}) {
  const { t } = useT("runtimes");
  const check = useCheckAgentsApi(wsId);
  const savedCredential = useAgentsApiCredential(data.baseUrl);
  const test = () =>
    check.mutate(savedAgentsApiInput(data, t(($) => $.agents_api.cloud_title)), {
      onSuccess: () => toast.success(t(($) => $.managed_connection.check_passed)),
      onError: (err) =>
        toast.error(t(($) => $.managed_connection.check_failed), {
          description: err.message,
        }),
    });

  return (
    <ConnectionCard disclosureTitle={t(($) => $.agents_api.data_disclosure_title)} canManage={canManage} checking={check.isPending}
      onCheck={test} disclosure={t(($) => $.agents_api.data_disclosure)}
      hasToken={data.hasToken} credentialLabel={savedCredential.label}
      endpointFact={<Fact label={t(($) => $.agents_api.api_url)}>{data.baseUrl}</Fact>}
      extraFact={
        <Fact label={t(($) => $.agents_api.token_environment)}>
          {data.passTokenViaEnvironment ? t(($) => $.agents_api.enabled) : t(($) => $.agents_api.disabled)}
        </Fact>
      }
      editDialog={(onClose) => <EditAgentsApiConnection wsId={wsId} data={data} onClose={onClose} />}
    />
  );
}

function EditAgentsApiConnection({
  wsId,
  data,
  onClose,
}: {
  wsId: string;
  data: AgentsApiConnection;
  onClose: () => void;
}) {
  const { t } = useT("runtimes");
  const save = useSaveAgentsApi(wsId);
  const check = useCheckAgentsApi(wsId);

  const [name, setName] = useState(
    data.name || t(($) => $.agents_api.cloud_title),
  );

  const [apiUrl, setApiUrl] = useState(data.baseUrl);
  const [token, setToken] = useState("");
  const [passTokenViaEnvironment, setPassTokenViaEnvironment] = useState(
    data.passTokenViaEnvironment,
  );

  const baseUrl = apiUrl.trim();
  const credential = useAgentsApiCredential(baseUrl);
  const trimmedToken = token.trim();
  // A token only works on the site that issued it.
  const needsToken = baseUrl !== data.baseUrl || !data.hasToken;
  const canLoad = baseUrl.startsWith("https://") && (!!trimmedToken || !needsToken);
  const busy = save.isPending || check.isPending;

  const canSubmit =
    !!name.trim() && canLoad && !busy;

  const submit = async () => {
    if (!canSubmit) return;
    const input: AgentsApiInput = {
      ...savedAgentsApiInput(data, name.trim()),
      name: name.trim(),
      baseUrl,
      token: trimmedToken,
      passTokenViaEnvironment,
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
    <EditConnectionDialog busy={busy} onClose={onClose}
      name={name} setName={setName}
 error={error} canSubmit={canSubmit} submit={submit}
      credentialFields={
        <>
          <label className="block space-y-1.5">
            <span className="block text-caption font-medium">
              {t(($) => $.agents_api.api_url)}
            </span>
            <Input type="url" required value={apiUrl} disabled={busy}
              onChange={(event) => setApiUrl(event.target.value)} />
          </label>
          <label className="block space-y-1.5">
            <span className="block text-caption font-medium">
              {credential.label}
            </span>
            <Input
              type="password"
              autoComplete="new-password"
              value={token}
              required={needsToken}
              placeholder={credential.placeholder}
              disabled={busy}
              className="font-mono"
              onChange={(event) => {
                setToken(event.target.value);
                check.reset();
                save.reset();
              }}
            />
          </label>
        </>
      }
      extraFields={
          <PassTokenViaEnvironmentToggle
            checked={passTokenViaEnvironment}
            disabled={busy}
            onCheckedChange={(checked) => {
              setPassTokenViaEnvironment(checked);
              check.reset();
              save.reset();
            }}
          />
      }
    />
  );
}

export function AgentsApiLimitsCard({
  wsId,
  data,
  canManage,
}: {
  wsId: string;
  data: AgentsApiConnection;
  canManage: boolean;
}) {
  const { t } = useT("runtimes");
  const save = useSaveAgentsApi(wsId);
  return (
    <ConnectionLimitsCard data={data} canManage={canManage}
      bounds={LIMIT_BOUNDS}
      pending={save.isPending} error={save.error} reset={save.reset}
      save={(limits) => save.mutateAsync({ ...savedAgentsApiInput(data, t(($) => $.agents_api.cloud_title)), ...limits })}
    />
  );
}
