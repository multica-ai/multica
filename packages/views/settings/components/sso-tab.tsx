"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { Switch } from "@multica/ui/components/ui/switch";
import { copyText } from "@multica/ui/lib/clipboard";
import type { InstanceSSOSettings } from "@multica/core/types";
import {
  instanceSSOOptions,
  useTestInstanceSSO,
  useUpdateInstanceSSO,
} from "@multica/core/instance";
import { useT } from "../../i18n";
import { SettingsCard, SettingsRow, SettingsSection, SettingsTab } from "./settings-layout";

/** Instance-wide OIDC single sign-on. Shown to instance admins only. */
export function SSOTab() {
  const { t } = useT("settings");
  const query = useQuery(instanceSSOOptions());

  return (
    <SettingsTab title={t(($) => $.page.tabs.sso)} description={t(($) => $.sso.description)}>
      {query.data ? (
        // Re-key on save so the form starts from what the server stored.
        <SSOForm key={JSON.stringify(query.data)} initial={query.data} />
      ) : (
        <Skeleton className="h-64 w-full" />
      )}
    </SettingsTab>
  );
}

function SSOForm({ initial }: { initial: InstanceSSOSettings }) {
  const { t } = useT("settings");
  const update = useUpdateInstanceSSO();
  const test = useTestInstanceSSO();
  const [enabled, setEnabled] = useState(initial.enabled);
  const [displayName, setDisplayName] = useState(initial.display_name);
  const [issuerUrl, setIssuerUrl] = useState(initial.issuer_url);
  const [clientId, setClientId] = useState(initial.client_id);
  const [clientSecret, setClientSecret] = useState("");
  const [scopes, setScopes] = useState(initial.scopes);
  const [oidcOnly, setOidcOnly] = useState(initial.oidc_only);
  const locked = !initial.secret_key_configured;
  const busy = update.isPending || test.isPending;

  const save = () => {
    update
      .mutateAsync({
        enabled,
        display_name: displayName,
        issuer_url: issuerUrl,
        client_id: clientId,
        client_secret: clientSecret,
        scopes,
        oidc_only: oidcOnly,
      })
      .then(
        () => toast.success(t(($) => $.sso.toast_saved)),
        (err: unknown) =>
          toast.error(t(($) => $.sso.toast_save_failed), {
            description: err instanceof Error ? err.message : undefined,
          }),
      );
  };

  const testConnection = () => {
    test.mutateAsync(issuerUrl).then(
      () => toast.success(t(($) => $.sso.toast_test_ok)),
      (err: unknown) =>
        toast.error(t(($) => $.sso.toast_test_failed), {
          description: err instanceof Error ? err.message : undefined,
        }),
    );
  };

  return (
    <div className="space-y-6">
      {locked ? (
        <Alert>
          <AlertDescription>{t(($) => $.sso.key_missing)}</AlertDescription>
        </Alert>
      ) : null}
      {!initial.callback_url ? (
        <Alert>
          <AlertDescription>{t(($) => $.sso.callback_missing)}</AlertDescription>
        </Alert>
      ) : null}

      <SettingsSection title={t(($) => $.sso.provider_section)}>
        <SettingsCard>
          <SettingsRow label={t(($) => $.sso.enabled_label)}>
            <Switch
              checked={enabled}
              disabled={locked}
              aria-label={t(($) => $.sso.enabled_label)}
              onCheckedChange={setEnabled}
            />
          </SettingsRow>
          <SettingsRow
            label={t(($) => $.sso.display_name_label)}
            description={t(($) => $.sso.display_name_description)}
            size="text"
          >
            <Input
              aria-label={t(($) => $.sso.display_name_label)}
              value={displayName}
              disabled={locked}
              onChange={(e) => setDisplayName(e.target.value)}
            />
          </SettingsRow>
          <SettingsRow label={t(($) => $.sso.issuer_label)} size="text">
            <Input
              aria-label={t(($) => $.sso.issuer_label)}
              type="url"
              value={issuerUrl}
              disabled={locked}
              placeholder="https://sso.example.com/realms/main"
              spellCheck={false}
              onChange={(e) => setIssuerUrl(e.target.value)}
            />
          </SettingsRow>
          <SettingsRow label={t(($) => $.sso.client_id_label)} size="text">
            <Input
              aria-label={t(($) => $.sso.client_id_label)}
              value={clientId}
              disabled={locked}
              spellCheck={false}
              onChange={(e) => setClientId(e.target.value)}
            />
          </SettingsRow>
          <SettingsRow label={t(($) => $.sso.client_secret_label)} size="text">
            <Input
              aria-label={t(($) => $.sso.client_secret_label)}
              type="password"
              autoComplete="new-password"
              value={clientSecret}
              disabled={locked}
              placeholder={initial.has_client_secret ? t(($) => $.sso.client_secret_saved) : undefined}
              onChange={(e) => setClientSecret(e.target.value)}
            />
          </SettingsRow>
          <SettingsRow label={t(($) => $.sso.scopes_label)} size="text">
            <Input
              aria-label={t(($) => $.sso.scopes_label)}
              value={scopes}
              disabled={locked}
              spellCheck={false}
              onChange={(e) => setScopes(e.target.value)}
            />
          </SettingsRow>
          {initial.callback_url ? (
            <SettingsRow
              label={t(($) => $.sso.callback_label)}
              description={t(($) => $.sso.callback_description)}
              size="text"
            >
              <div className="flex gap-2">
                <Input aria-label={t(($) => $.sso.callback_label)} value={initial.callback_url} readOnly />
                <Button
                  type="button"
                  variant="outline"
                  onClick={() =>
                    void copyText(initial.callback_url).then(() => toast.success(t(($) => $.sso.copied)))
                  }
                >
                  {t(($) => $.sso.copy)}
                </Button>
              </div>
            </SettingsRow>
          ) : null}
        </SettingsCard>
      </SettingsSection>

      <SettingsSection title={t(($) => $.sso.policy_section)}>
        <SettingsCard>
          <SettingsRow
            label={t(($) => $.sso.oidc_only_label)}
            description={t(($) => $.sso.oidc_only_description)}
          >
            <Switch
              checked={oidcOnly}
              disabled={locked}
              aria-label={t(($) => $.sso.oidc_only_label)}
              onCheckedChange={setOidcOnly}
            />
          </SettingsRow>
        </SettingsCard>
      </SettingsSection>

      <div className="flex justify-end gap-2">
        <Button variant="outline" onClick={testConnection} disabled={locked || busy || !issuerUrl.trim()}>
          {test.isPending ? t(($) => $.sso.testing) : t(($) => $.sso.test)}
        </Button>
        <Button onClick={save} disabled={locked || busy} aria-busy={update.isPending || undefined}>
          {update.isPending ? t(($) => $.sso.saving) : t(($) => $.sso.save)}
        </Button>
      </div>
    </div>
  );
}
