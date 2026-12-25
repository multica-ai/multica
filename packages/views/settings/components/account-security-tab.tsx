"use client";

import { useMemo } from "react";
import { useInfiniteQuery } from "@tanstack/react-query";
import { Laptop, Loader2, Monitor, ShieldOff, Terminal } from "@multica/ui/icons";
import { ApiError } from "@multica/core/api";
import { mySecurityEventsOptions } from "@multica/core/security-audit";
import type { SecurityAuditEvent } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { ObjectSectionEmpty } from "../../layout/object-page";
import { useLocale, useT } from "../../i18n";
import { SettingsCard, SettingsSection, SettingsTab } from "./settings-layout";
import { SeverityDot, SignalBadge, clientLabel, eventCountry, useCountryLabel } from "./security-event-format";

const SIGN_IN_METHODS = ["email_code", "google", "passkey", "cli_code", "session_handoff"] as const;
const FAILURE_REASONS = [
  "account_disabled",
  "account_deleted",
  "email_not_allowed",
  "signup_not_allowed",
  "locked_out",
  "no_active_code",
  "invalid_code",
  "invalid_oauth_code",
  "no_email",
  "user_not_found",
  "second_factor_rejected",
] as const;
/**
 * The account-level actions this client has labels for. Anything else, such
 * as a newer server's action, is shown by its raw name.
 */
const ACTIONS = [
  "auth.logout",
  "auth.sessions.revoked_all",
  "http.denied",
  "credential.pat.created",
  "credential.pat.revoked",
  "credential.mcp_oauth.granted",
  "credential.mcp_oauth.revoked",
  "credential.daemon_token.issued",
  "credential.cli_login_code.created",
  "credential.two_factor.enabled",
  "credential.two_factor.disabled",
  "credential.two_factor.changed",
] as const;
const TWO_FACTOR_CHANGES = [
  "recovery_codes_renewed",
  "recovery_code_used",
  "passkey_added",
  "passkey_removed",
  "authenticator_added",
  "authenticator_removed",
] as const;

function isOneOf<T extends string>(values: readonly T[], value: string): value is T {
  return (values as readonly string[]).includes(value);
}

function detailString(event: SecurityAuditEvent, key: string): string {
  const value = event.details[key];
  return typeof value === "string" ? value : "";
}

function ClientIcon({ platform }: { platform: string | null }) {
  switch (platform?.toLowerCase()) {
    case "desktop":
      return <Laptop className="size-4" aria-hidden="true" />;
    case "cli":
    case "daemon":
      return <Terminal className="size-4" aria-hidden="true" />;
    default:
      return <Monitor className="size-4" aria-hidden="true" />;
  }
}

/**
 * Settings → Personal → Sign-in & security: the signed-in person's own
 * sign-ins, failed sign-ins and credential changes, across workspaces.
 */
export function AccountSecurityTab() {
  const { t } = useT("settings");
  const locale = useLocale();
  const countryLabel = useCountryLabel(t(($) => $.account_security.private_network));
  const query = useInfiniteQuery(mySecurityEventsOptions());
  const events = useMemo(() => query.data?.pages.flatMap((page) => page.events) ?? [], [query.data]);
  const signIns = events.filter((event) => event.action === "auth.login.succeeded");
  const failed = events.filter((event) => event.action === "auth.login.failed");
  const other = events.filter(
    (event) => event.action !== "auth.login.succeeded" && event.action !== "auth.login.failed",
  );

  const shortDateTime = (iso: string) => {
    const date = new Date(iso);
    return Number.isNaN(date.getTime())
      ? ""
      : date.toLocaleString(locale, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
  };
  const secondFactorLabel = (event: SecurityAuditEvent) => {
    const method = detailString(event, "second_factor");
    switch (method) {
      case "passkey":
        return t(($) => $.account.two_factor.passkey_label);
      case "totp":
        return t(($) => $.account.two_factor.authenticator_label);
      case "recovery_code":
        return t(($) => $.account.two_factor.recovery_label);
      default:
        return method;
    }
  };
  const methodLabel = (event: SecurityAuditEvent) => {
    const method = detailString(event, "method");
    const first = isOneOf(SIGN_IN_METHODS, method) ? t(($) => $.account_security.methods[method]) : method;
    return [first, secondFactorLabel(event)].filter(Boolean).join(" + ");
  };
  const reasonLabel = (event: SecurityAuditEvent) => {
    const reason = detailString(event, "reason");
    return isOneOf(FAILURE_REASONS, reason) ? t(($) => $.account_security.reasons[reason]) : reason;
  };
  const actionLabel = (event: SecurityAuditEvent) => {
    const change = detailString(event, "change");
    if (event.action === "credential.two_factor.changed" && isOneOf(TWO_FACTOR_CHANGES, change)) {
      return t(($) => $.account_security.two_factor_changes[change]);
    }
    if (!isOneOf(ACTIONS, event.action)) return event.action || "—";
    const key = event.action.replaceAll(".", "_");
    return t(($) => $.account_security.actions[key as keyof typeof $.account_security.actions]);
  };
  const severityLabel = (severity: string) =>
    isOneOf(["high", "medium", "info"], severity) ? t(($) => $.account_security.severity[severity]) : severity;

  // A sign-in from another country than the one before it. The list is
  // newest first, so the previous sign-in is the next row.
  const newCountryIds = new Set(
    signIns
      .filter((event, index) => {
        const country = eventCountry(event)?.toUpperCase();
        const previous = signIns[index + 1];
        const previousCountry = previous ? eventCountry(previous)?.toUpperCase() : undefined;
        return !!country && !!previousCountry && country !== previousCountry;
      })
      .map((event) => event.id),
  );

  const signInRow = (event: SecurityAuditEvent, isFailure: boolean) => (
    <div key={event.id} data-slot="account-sign-in" className="flex items-center gap-3 px-4 py-3">
      <span className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-muted text-muted-foreground">
        <ClientIcon platform={event.client_platform} />
      </span>
      <div className="min-w-0 flex-1">
        <div className="flex min-w-0 items-center gap-2">
          <span className="truncate text-body font-medium">
            {clientLabel(event) || t(($) => $.account_security.unknown_client)}
          </span>
          {event.details.new_ip === true ? <SignalBadge>{t(($) => $.account_security.new_ip)}</SignalBadge> : null}
          {!isFailure && newCountryIds.has(event.id) ? (
            <SignalBadge>{t(($) => $.account_security.new_country)}</SignalBadge>
          ) : null}
        </div>
        <div className="truncate text-caption text-muted-foreground">
          {[
            methodLabel(event),
            isFailure ? reasonLabel(event) : "",
            event.client_ip,
            countryLabel(event),
          ]
            .filter(Boolean)
            .join(" · ")}
        </div>
      </div>
      <span className="shrink-0 text-caption tabular-nums text-muted-foreground">
        {shortDateTime(event.occurred_at)}
      </span>
    </div>
  );

  const empty = (text: string) => (
    <p className="px-4 py-6 text-center text-caption text-muted-foreground">{text}</p>
  );

  if (query.error instanceof ApiError && query.error.status === 403) {
    return (
      <SettingsTab title={t(($) => $.page.tabs.account_security)} scope="account">
        <ObjectSectionEmpty
          icon={ShieldOff}
          title={t(($) => $.account_security.forbidden.title)}
          description={t(($) => $.account_security.forbidden.description)}
        />
      </SettingsTab>
    );
  }

  return (
    <SettingsTab
      title={t(($) => $.page.tabs.account_security)}
      description={t(($) => $.account_security.description)}
      scope="account"
    >
      {query.isLoading ? (
        <div className="space-y-3">
          <Skeleton className="h-14 w-full" />
          <Skeleton className="h-14 w-full" />
          <Skeleton className="h-14 w-full" />
        </div>
      ) : query.isError ? (
        <div className="flex flex-col items-center gap-2 px-4 py-8 text-center">
          <p className="text-body text-muted-foreground">{t(($) => $.account_security.load_failed)}</p>
          <Button type="button" size="sm" variant="outline" onClick={() => void query.refetch()}>
            {t(($) => $.account_security.retry)}
          </Button>
        </div>
      ) : (
        <>
          <SettingsSection title={t(($) => $.account_security.sign_ins)} anchor="sign-ins">
            <SettingsCard>
              {signIns.length > 0
                ? signIns.map((event) => signInRow(event, false))
                : empty(t(($) => $.account_security.sign_ins_empty))}
            </SettingsCard>
          </SettingsSection>
          <SettingsSection title={t(($) => $.account_security.failed_sign_ins)} anchor="failed-sign-ins">
            <SettingsCard>
              {failed.length > 0
                ? failed.map((event) => signInRow(event, true))
                : empty(t(($) => $.account_security.failed_sign_ins_empty))}
            </SettingsCard>
          </SettingsSection>
          <SettingsSection title={t(($) => $.account_security.events)} anchor="account-events">
            <SettingsCard>
              {other.length > 0
                ? other.map((event) => (
                    <div
                      key={event.id}
                      data-slot="account-security-event"
                      className="flex items-center gap-3 px-4 py-3"
                    >
                      <SeverityDot severity={event.severity} label={severityLabel(event.severity)} />
                      <span className="min-w-0 flex-1 truncate text-body">
                        {actionLabel(event)}
                        {event.target_label ? (
                          <span className="text-muted-foreground"> · {event.target_label}</span>
                        ) : null}
                      </span>
                      {event.client_ip ? (
                        <span className="hidden shrink-0 font-mono text-caption text-muted-foreground sm:block">
                          {event.client_ip}
                        </span>
                      ) : null}
                      <span className="shrink-0 text-caption tabular-nums text-muted-foreground">
                        {shortDateTime(event.occurred_at)}
                      </span>
                    </div>
                  ))
                : empty(t(($) => $.account_security.events_empty))}
            </SettingsCard>
          </SettingsSection>
          {query.hasNextPage ? (
            <div className="flex justify-center">
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={query.isFetchingNextPage}
                onClick={() => void query.fetchNextPage()}
              >
                {query.isFetchingNextPage ? (
                  <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" aria-hidden="true" />
                ) : null}
                {t(($) => $.account_security.load_more)}
              </Button>
            </div>
          ) : null}
        </>
      )}
    </SettingsTab>
  );
}
