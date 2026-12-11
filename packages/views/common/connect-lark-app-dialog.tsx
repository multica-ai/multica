"use client";

import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { QRCode } from "react-qr-code";
import { toast } from "sonner";
import {
  ArrowUpRight,
  Bot,
  Check,
  ChevronDown,
  ChevronRight,
  Clock,
  Loader2,
  Lock,
  RefreshCw,
} from "@multica/ui/icons";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { cn } from "@multica/ui/lib/utils";
import { api } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import { appsOverviewOptions, connectedAppsKeys } from "@multica/core/connected-apps";
import { useActorName } from "@multica/core/workspace/hooks";
import type {
  AppAccountScope,
  AppActionClass,
  LarkAuthBeginResponse,
  LarkDomainPreset,
  LarkRegisterBeginResponse,
} from "@multica/core/types";
import { ComposioToolkitLogo } from "./composio-toolkit-logo";
import { useViewerAppsOverview } from "./use-viewer-apps-overview";
import { useT } from "../i18n";

const CLASSES: readonly AppActionClass[] = ["read", "write", "send", "delete", "share"];

const DEFAULT_DOMAINS: readonly LarkDomainPreset[] = [
  { key: "docs", recommended: true, scopes: [] },
  { key: "drive", recommended: true, scopes: [] },
  { key: "calendar", recommended: true, scopes: [] },
  { key: "im", recommended: true, scopes: [] },
  { key: "base", recommended: true, scopes: [] },
  { key: "sheets", recommended: true, scopes: [] },
  { key: "task", recommended: true, scopes: [] },
  { key: "wiki", recommended: true, scopes: [] },
  { key: "contact", recommended: true, scopes: [] },
  { key: "mail", recommended: false, scopes: [] },
  { key: "approval", recommended: false, scopes: [] },
  { key: "minutes", recommended: false, scopes: [] },
  { key: "okr", recommended: false, scopes: [] },
];

type Step = "disclosure" | "register" | "auth";

/**
 * Multi-step connect & scope-management dialog for the native Feishu / Lark CLI
 * app (MUL-11014):
 *   1. Disclosure + region selector + optional manual self-built app form
 *   2. PersonalAgent one-click QR app creation (skipped when app already exists)
 *   3. Domain preset selector + OAuth Device Flow QR authorization
 */
export function ConnectLarkAppDialog({
  open,
  onOpenChange,
  scope,
  name,
  initialStep = "disclosure",
  requestedScopes,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  scope: AppAccountScope;
  name: string;
  initialStep?: "disclosure" | "auth";
  requestedScopes?: string[];
}) {
  const { t } = useT("settings");
  const wsId = useWorkspaceId();
  const qc = useQueryClient();
  const { getActorName } = useActorName();
  const overview = useQuery({ ...appsOverviewOptions(wsId), enabled: open });
  const viewerOverview = useViewerAppsOverview(wsId, overview.data);

  const [step, setStep] = useState<Step>(initialStep);
  const [brand, setBrand] = useState<"feishu" | "lark">("feishu");
  const [manualOpen, setManualOpen] = useState(false);
  const [manualAppId, setManualAppId] = useState("");
  const [manualAppSecret, setManualAppSecret] = useState("");
  const [domainsCatalog, setDomainsCatalog] = useState<readonly LarkDomainPreset[]>(DEFAULT_DOMAINS);
  const [selectedDomains, setSelectedDomains] = useState<string[]>(() =>
    DEFAULT_DOMAINS.filter((d) => d.recommended).map((d) => d.key),
  );
  const [existingAppId, setExistingAppId] = useState<string | null>(null);
  const [existingAppBrand, setExistingAppBrand] = useState<"feishu" | "lark" | null>(null);

  const [busy, setBusy] = useState(false);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [registerSession, setRegisterSession] = useState<LarkRegisterBeginResponse | null>(null);
  const [authSession, setAuthSession] = useState<LarkAuthBeginResponse | null>(null);
  const closedRef = useRef(false);

  const agentNames = (viewerOverview?.agent_apps ?? [])
    .filter((a) => a.toolkit_slug === "feishu" && a.account_scope === scope)
    .map((a) => getActorName("agent", a.agent_id));

  // Load domain catalog and check whether the user already has a saved app.
  useEffect(() => {
    if (!open) return;
    closedRef.current = false;
    setStep(initialStep);
    setErrorMsg(null);
    setRegisterSession(null);
    setAuthSession(null);
    setManualOpen(false);
    void (async () => {
      try {
        const info = await api.getLarkAppDomains();
        if (closedRef.current) return;
        if (info.domains?.length) {
          setDomainsCatalog(info.domains);
        }
        if (info.existing_app?.app_id) {
          const savedBrand = info.existing_app.brand === "lark" ? "lark" : "feishu";
          setExistingAppId(info.existing_app.app_id);
          setExistingAppBrand(savedBrand);
          setBrand(savedBrand);
          const granted = info.existing_app.granted_domains ?? [];
          if (granted.length > 0) {
            setSelectedDomains(granted);
          }
          if (initialStep === "auth") {
            await startAuthSession(
              granted.length > 0 ? granted : DEFAULT_DOMAINS.filter((d) => d.recommended).map((d) => d.key),
              requestedScopes,
            );
          }
        } else {
          setExistingAppId(null);
          setExistingAppBrand(null);
          if (initialStep === "auth") {
            setStep("disclosure");
          }
        }
      } catch {
        // Keep defaults if catalog query fails; errors surface on submit.
      }
    })();
    return () => {
      closedRef.current = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, initialStep]);

  const startRegisterSession = async (targetBrand: "feishu" | "lark") => {
    setBusy(true);
    setErrorMsg(null);
    setRegisterSession(null);
    try {
      const res = await api.beginLarkAppRegister(scope, targetBrand);
      if (closedRef.current) return;
      setRegisterSession(res);
      setStep("register");
    } catch (e) {
      if (closedRef.current) return;
      setErrorMsg(e instanceof Error ? e.message : t(($) => $.connected_apps.toast_failed));
    } finally {
      if (!closedRef.current) setBusy(false);
    }
  };

  const startAuthSession = async (
    domains: string[],
    extraScopes?: string[],
    replaceScopes?: boolean,
  ) => {
    setBusy(true);
    setErrorMsg(null);
    setAuthSession(null);
    try {
      const res = await api.beginLarkAppAuth(scope, {
        domains,
        scopes: extraScopes && extraScopes.length > 0 ? extraScopes : undefined,
        replaceScopes: replaceScopes ? true : undefined,
      });
      if (closedRef.current) return;
      const nextBrand = res.brand === "lark" ? "lark" : "feishu";
      setAuthSession(res);
      setExistingAppId(res.app_id);
      setExistingAppBrand(nextBrand);
      setBrand(nextBrand);
      setStep("auth");
    } catch (e) {
      if (closedRef.current) return;
      setErrorMsg(e instanceof Error ? e.message : t(($) => $.connected_apps.toast_failed));
    } finally {
      if (!closedRef.current) setBusy(false);
    }
  };

  const handleContinueFromDisclosure = async () => {
    if (manualOpen) {
      if (!manualAppId.trim() || !manualAppSecret.trim()) {
        setErrorMsg(t(($) => $.connected_apps.lark_connect.manual_required));
        return;
      }
      setBusy(true);
      setErrorMsg(null);
      try {
        const saved = await api.saveLarkManualApp(scope, brand, manualAppId.trim(), manualAppSecret.trim());
        if (closedRef.current) return;
        setExistingAppId(saved.app_id);
        setExistingAppBrand(saved.brand === "lark" ? "lark" : "feishu");
        await startAuthSession(selectedDomains, requestedScopes);
      } catch (e) {
        if (closedRef.current) return;
        setErrorMsg(e instanceof Error ? e.message : t(($) => $.connected_apps.toast_failed));
        setBusy(false);
      }
      return;
    }
    if (existingAppId && existingAppBrand === brand) {
      await startAuthSession(selectedDomains, requestedScopes);
      return;
    }
    await startRegisterSession(brand);
  };

  // Poll Step 2a (PersonalAgent app registration).
  useEffect(() => {
    if (!open || step !== "register" || !registerSession) return;
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout> | null = null;
    let currentToken = registerSession.session_token;
    let intervalMs = Math.max(2000, (registerSession.interval || 5) * 1000);

    const poll = async () => {
      if (cancelled) return;
      try {
        const res = await api.pollLarkAppRegister(scope, currentToken);
        if (cancelled) return;
        if (res.session_token) currentToken = res.session_token;
        if (res.brand === "lark" || res.brand === "feishu") {
          setBrand(res.brand);
        }
        if (res.status === "ready" && res.app_id) {
          setExistingAppId(res.app_id);
          if (res.brand === "lark" || res.brand === "feishu") {
            setExistingAppBrand(res.brand);
          }
          await startAuthSession(selectedDomains, requestedScopes);
          return;
        }
        if (res.status === "expired" || res.status === "denied" || res.status === "error") {
          setErrorMsg(res.message || t(($) => $.connected_apps.lark_connect.qr_expired));
          return;
        }
        if (res.interval && res.interval > 0) {
          intervalMs = Math.max(2000, res.interval * 1000);
        }
        timer = setTimeout(poll, intervalMs);
      } catch (e) {
        if (cancelled) return;
        setErrorMsg(e instanceof Error ? e.message : t(($) => $.connected_apps.toast_connect_failed));
      }
    };

    timer = setTimeout(poll, intervalMs);
    return () => {
      cancelled = true;
      if (timer) clearTimeout(timer);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, step, registerSession?.session_token]);

  // Poll Step 2b (OAuth Device Flow user login).
  useEffect(() => {
    if (!open || step !== "auth" || !authSession) return;
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout> | null = null;
    let intervalMs = Math.max(2000, (authSession.interval || 5) * 1000);

    const poll = async () => {
      if (cancelled) return;
      try {
        const res = await api.pollLarkAppAuth(scope, authSession.session_token);
        if (cancelled) return;
        if (res.status === "connected") {
          await qc.invalidateQueries({ queryKey: connectedAppsKeys.all(wsId) });
          toast.success(t(($) => $.connected_apps.toast_connected));
          onOpenChange(false);
          return;
        }
        if (res.status === "expired" || res.status === "denied" || res.status === "error") {
          setErrorMsg(res.message || t(($) => $.connected_apps.lark_connect.qr_expired));
          return;
        }
        if (res.interval && res.interval > 0) {
          intervalMs = Math.max(2000, res.interval * 1000);
        }
        timer = setTimeout(poll, intervalMs);
      } catch (e) {
        if (cancelled) return;
        setErrorMsg(e instanceof Error ? e.message : t(($) => $.connected_apps.toast_connect_failed));
      }
    };

    timer = setTimeout(poll, intervalMs);
    return () => {
      cancelled = true;
      if (timer) clearTimeout(timer);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, step, authSession?.session_token]);

  const toggleDomain = (key: string) => {
    const next = selectedDomains.includes(key)
      ? selectedDomains.filter((d) => d !== key)
      : [...selectedDomains, key];
    if (next.length === 0) return;
    setSelectedDomains(next);
    if (step === "auth") {
      // Replacing scopes lets users revoke domains via "Manage domains".
      // When servicing an agent's incremental scope request, merge with existing
      // grants so the requested extra scopes are additive.
      const replaceScopes = !(requestedScopes && requestedScopes.length > 0);
      void startAuthSession(next, requestedScopes, replaceScopes);
    }
  };

  const domainLabel = (key: string) => {
    const labels: Record<string, string> = {
      docs: t(($) => $.connected_apps.lark_connect.domains.docs),
      drive: t(($) => $.connected_apps.lark_connect.domains.drive),
      calendar: t(($) => $.connected_apps.lark_connect.domains.calendar),
      im: t(($) => $.connected_apps.lark_connect.domains.im),
      base: t(($) => $.connected_apps.lark_connect.domains.base),
      sheets: t(($) => $.connected_apps.lark_connect.domains.sheets),
      task: t(($) => $.connected_apps.lark_connect.domains.task),
      wiki: t(($) => $.connected_apps.lark_connect.domains.wiki),
      contact: t(($) => $.connected_apps.lark_connect.domains.contact),
      mail: t(($) => $.connected_apps.lark_connect.domains.mail),
      approval: t(($) => $.connected_apps.lark_connect.domains.approval),
      minutes: t(($) => $.connected_apps.lark_connect.domains.minutes),
      okr: t(($) => $.connected_apps.lark_connect.domains.okr),
    };
    return labels[key] ?? key;
  };

  return (
    <Dialog open={open} onOpenChange={(next) => !busy && onOpenChange(next)}>
      <DialogContent className="sm:max-w-lg">
        {step === "disclosure" && (
          <>
            <DialogHeader>
              <DialogTitle className="flex items-center gap-2">
                <ComposioToolkitLogo slug="feishu" name={name} className="size-5" />
                {t(($) => $.connected_apps.disclosure.title, { app: name })}
              </DialogTitle>
              <DialogDescription>
                {t(($) => $.connected_apps.disclosure.personal_subtitle)}
              </DialogDescription>
            </DialogHeader>

            <div className="flex items-center justify-between gap-2">
              <span className="text-caption font-medium">{t(($) => $.connected_apps.lark_connect.region_label)}</span>
              <div className="inline-flex rounded-lg border bg-muted p-0.5">
                <button
                  type="button"
                  onClick={() => setBrand("feishu")}
                  className={cn(
                    "rounded-md px-2.5 py-1 text-caption font-medium transition-colors",
                    brand === "feishu" ? "bg-background text-foreground shadow-surface" : "text-muted-foreground hover:text-foreground",
                  )}
                >
                  {t(($) => $.connected_apps.lark_connect.region_feishu)}
                </button>
                <button
                  type="button"
                  onClick={() => setBrand("lark")}
                  className={cn(
                    "rounded-md px-2.5 py-1 text-caption font-medium transition-colors",
                    brand === "lark" ? "bg-background text-foreground shadow-surface" : "text-muted-foreground hover:text-foreground",
                  )}
                >
                  {t(($) => $.connected_apps.lark_connect.region_lark)}
                </button>
              </div>
            </div>

            <div className="space-y-2 rounded-lg bg-muted/60 p-3">
              <p className="text-body font-medium">{t(($) => $.connected_apps.disclosure.without_asking)}</p>
              <ul className="space-y-1">
                {CLASSES.map((c) => (
                  <li key={c} className="flex items-start gap-2 text-body">
                    <Check className="mt-0.5 size-3.5 shrink-0 text-success" />
                    <span>
                      {t(($) => $.connected_apps.classes[c].label)}
                      <span className="text-muted-foreground"> · {t(($) => $.connected_apps.classes[c].description)}</span>
                    </span>
                  </li>
                ))}
              </ul>
              <p className="text-caption text-muted-foreground">{t(($) => $.connected_apps.disclosure.logged)}</p>
            </div>

            <ul className="space-y-1.5 text-body">
              <li className="flex items-start gap-2">
                <Bot className="mt-0.5 size-3.5 shrink-0 text-muted-foreground" />
                <span>
                  {agentNames.length > 0
                    ? t(($) => $.connected_apps.disclosure.used_by, { agents: agentNames.join(", "), app: name })
                    : t(($) => $.connected_apps.disclosure.used_by_none)}
                </span>
              </li>
              <li className="flex items-start gap-2">
                <Lock className="mt-0.5 size-3.5 shrink-0 text-muted-foreground" />
                <span>{t(($) => $.connected_apps.disclosure.visibility_personal)}</span>
              </li>
            </ul>

            <div className="space-y-2">
              <button
                type="button"
                onClick={() => {
                  setManualOpen((v) => !v);
                  setErrorMsg(null);
                }}
                className="inline-flex items-center gap-1 text-caption text-muted-foreground hover:text-foreground"
              >
                {manualOpen ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
                {t(($) => $.connected_apps.lark_connect.manual_toggle)}
              </button>
              {manualOpen && (
                <div className="grid grid-cols-1 gap-2 rounded-lg border bg-card p-3 sm:grid-cols-2">
                  <Input
                    value={manualAppId}
                    onChange={(e) => setManualAppId(e.target.value)}
                    placeholder={t(($) => $.connected_apps.lark_connect.manual_app_id_placeholder)}
                    aria-label={t(($) => $.connected_apps.lark_connect.manual_app_id_label)}
                  />
                  <Input
                    type="password"
                    value={manualAppSecret}
                    onChange={(e) => setManualAppSecret(e.target.value)}
                    placeholder={t(($) => $.connected_apps.lark_connect.manual_app_secret_placeholder)}
                    aria-label={t(($) => $.connected_apps.lark_connect.manual_app_secret_label)}
                  />
                </div>
              )}
            </div>

            {errorMsg && <p className="text-caption text-destructive">{errorMsg}</p>}

            <DialogFooter>
              <Button variant="ghost" disabled={busy} onClick={() => onOpenChange(false)}>
                {t(($) => $.connected_apps.disclosure.cancel)}
              </Button>
              <Button disabled={busy} onClick={() => void handleContinueFromDisclosure()}>
                {busy ? <Loader2 className="animate-spin motion-reduce:animate-none" /> : <ArrowUpRight />}
                {t(($) => $.connected_apps.disclosure.continue)}
              </Button>
            </DialogFooter>
          </>
        )}

        {step === "register" && (
          <>
            <DialogHeader>
              <DialogTitle className="flex items-center gap-2">
                <ComposioToolkitLogo slug="feishu" name={name} className="size-5" />
                {brand === "lark"
                  ? t(($) => $.connected_apps.lark_connect.register_title_lark)
                  : t(($) => $.connected_apps.lark_connect.register_title_feishu)}
              </DialogTitle>
              <DialogDescription>
                {t(($) => $.connected_apps.lark_connect.register_description)}
              </DialogDescription>
            </DialogHeader>

            <div className="flex items-center gap-2 rounded-lg bg-muted px-3 py-2 text-caption">
              <span className="inline-flex size-4.5 items-center justify-center rounded-full bg-brand text-[11px] font-semibold text-brand-foreground">1</span>
              <span className="font-medium">{t(($) => $.connected_apps.lark_connect.step_create_app)}</span>
              <span className="h-px flex-1 bg-border" />
              <span className="inline-flex size-4.5 items-center justify-center rounded-full border bg-background text-[11px] font-semibold text-muted-foreground">2</span>
              <span className="text-muted-foreground">{t(($) => $.connected_apps.lark_connect.step_authorize)}</span>
            </div>

            <div className="flex flex-col items-center gap-3 py-2">
              {registerSession ? (
                <>
                  <div className="rounded-lg border bg-white p-3">
                    <QRCode value={registerSession.verification_url} size={172} />
                  </div>
                  <p className="text-label font-medium">{t(($) => $.connected_apps.lark_connect.scan_create_hint)}</p>
                  <p className="text-center text-caption text-muted-foreground">
                    {t(($) => $.connected_apps.lark_connect.cross_brand_hint)}
                  </p>
                  <a
                    href={registerSession.verification_url}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="text-caption text-brand underline"
                  >
                    {t(($) => $.connected_apps.lark_connect.open_in_browser)}
                  </a>
                </>
              ) : (
                <p className="py-8 text-body text-muted-foreground">{t(($) => $.connected_apps.loading)}</p>
              )}
            </div>

            {errorMsg ? (
              <p className="text-center text-caption text-destructive">{errorMsg}</p>
            ) : (
              <div className="flex items-center gap-2 rounded-lg bg-muted/60 px-3 py-2 text-caption text-muted-foreground">
                <Clock className="size-3.5 shrink-0 text-brand" />
                <span>{t(($) => $.connected_apps.lark_connect.waiting_scan)}</span>
              </div>
            )}

            <DialogFooter className="sm:justify-between">
              <Button variant="ghost" disabled={busy} onClick={() => setStep("disclosure")}>
                {t(($) => $.connected_apps.lark_connect.back)}
              </Button>
              <Button variant="outline" disabled={busy} onClick={() => void startRegisterSession(brand)}>
                <RefreshCw className="size-3.5" />
                {t(($) => $.connected_apps.lark_connect.refresh_qr)}
              </Button>
            </DialogFooter>
          </>
        )}

        {step === "auth" && (
          <>
            <DialogHeader>
              <DialogTitle className="flex items-center gap-2">
                <ComposioToolkitLogo slug="feishu" name={name} className="size-5" />
                {t(($) => $.connected_apps.lark_connect.auth_title)}
              </DialogTitle>
              <DialogDescription>
                {t(($) => $.connected_apps.lark_connect.auth_description, { appId: existingAppId ?? "" })}
              </DialogDescription>
            </DialogHeader>

            <div className="flex items-center gap-2 rounded-lg bg-muted px-3 py-2 text-caption">
              <span className="inline-flex size-4.5 items-center justify-center rounded-full bg-success text-[11px] font-semibold text-white">
                <Check className="size-3" />
              </span>
              <span className="text-muted-foreground">{t(($) => $.connected_apps.lark_connect.step_create_app)}</span>
              <span className="h-px flex-1 bg-border" />
              <span className="inline-flex size-4.5 items-center justify-center rounded-full bg-brand text-[11px] font-semibold text-brand-foreground">2</span>
              <span className="font-medium">{t(($) => $.connected_apps.lark_connect.step_authorize)}</span>
            </div>

            <div className="space-y-2">
              <div className="flex items-center justify-between">
                <span className="text-caption font-medium">
                  {t(($) => $.connected_apps.lark_connect.selected_domains, { count: selectedDomains.length })}
                </span>
                {requestedScopes && requestedScopes.length > 0 && (
                  <Badge variant="outline" className="text-micro">
                    +{requestedScopes.length} {t(($) => $.connected_apps.lark_connect.incremental_scopes_badge)}
                  </Badge>
                )}
              </div>
              <div className="flex flex-wrap gap-1.5">
                {domainsCatalog.map((d) => {
                  const active = selectedDomains.includes(d.key);
                  return (
                    <button
                      key={d.key}
                      type="button"
                      disabled={busy}
                      onClick={() => toggleDomain(d.key)}
                      className={cn(
                        "inline-flex items-center gap-1 rounded-md border px-2 py-1 text-micro font-medium transition-colors",
                        active
                          ? "border-brand/40 bg-brand/10 text-foreground"
                          : "border-dashed border-border bg-card text-muted-foreground hover:text-foreground",
                      )}
                    >
                      {active && <Check className="size-3 text-brand" />}
                      {!active && <span>+</span>}
                      <span>{domainLabel(d.key)}</span>
                    </button>
                  );
                })}
              </div>
            </div>

            <div className="flex items-center gap-4 rounded-lg border bg-card p-3">
              {authSession ? (
                <>
                  <div className="shrink-0 rounded-md border bg-white p-1.5">
                    <QRCode value={authSession.verification_url} size={96} />
                  </div>
                  <div className="min-w-0 space-y-1.5">
                    <p className="text-label font-medium">{t(($) => $.connected_apps.lark_connect.scan_auth_hint)}</p>
                    <p className="text-caption text-muted-foreground">
                      {t(($) => $.connected_apps.lark_connect.token_managed_note)}
                    </p>
                    <a
                      href={authSession.verification_url}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="inline-block text-caption text-brand underline"
                    >
                      {t(($) => $.connected_apps.lark_connect.open_in_browser)}
                    </a>
                  </div>
                </>
              ) : (
                <div className="flex w-full items-center justify-center gap-2 py-6 text-caption text-muted-foreground">
                  <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />
                  <span>{t(($) => $.connected_apps.loading)}</span>
                </div>
              )}
            </div>

            {errorMsg && <p className="text-caption text-destructive">{errorMsg}</p>}

            <DialogFooter className="sm:justify-between">
              <span className="text-micro text-muted-foreground">
                {t(($) => $.connected_apps.lark_connect.auto_resume_note)}
              </span>
              <div className="flex items-center gap-2">
                <Button variant="outline" size="sm" disabled={busy} onClick={() => void startAuthSession(selectedDomains, requestedScopes)}>
                  <RefreshCw className="size-3.5" />
                  {t(($) => $.connected_apps.lark_connect.refresh_qr)}
                </Button>
                <Button variant="ghost" size="sm" disabled={busy} onClick={() => onOpenChange(false)}>
                  {t(($) => $.connected_apps.disclosure.cancel)}
                </Button>
              </div>
            </DialogFooter>
          </>
        )}
      </DialogContent>
    </Dialog>
  );
}
