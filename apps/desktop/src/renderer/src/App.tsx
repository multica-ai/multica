import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { CoreProvider } from "@multica/core/platform";
import { pickLocale, type SupportedLocale } from "@multica/core/i18n";
import { useAuthStore } from "@multica/core/auth";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { useWorkspaceList } from "@multica/core/workspace";
import { api } from "@multica/core/api";
import { useHasOnboarded } from "@multica/core/paths";
import { setCurrentWorkspace } from "@multica/core/platform";
import { ThemeProvider, useTheme } from "@multica/ui/components/common/theme-provider";
import { parseThemeMode } from "../../shared/window-chrome";
import { MulticaIcon } from "@multica/ui/components/common/multica-icon";
import { Toaster } from "@multica/ui/components/ui/sonner";
import { toast } from "sonner";
import { useT } from "@multica/views/i18n";
import { DesktopLoginPage } from "./pages/login";
import { DesktopAuthRecoveryPage } from "./pages/auth-recovery";
import { DesktopShell } from "./components/desktop-layout";
import { DesktopAccountSwitchDialog } from "./components/account-switch-dialog";
import { NativeContextMenu } from "./components/native-context-menu";
import { IssueWindow } from "./components/issue-window";
import { DesktopDevToolbar } from "./components/desktop-dev-toolbar";
import {
  DESKTOP_EMERGENCY_COPY,
  resolveDesktopEmergencyLocale,
} from "./components/emergency-copy";
import { useTabStore } from "./stores/tab-store";
import { useWindowOverlayStore } from "./stores/window-overlay-store";
import { useOpenSettingsShortcut } from "./hooks/use-open-settings-shortcut";
import { useTabSelectionShortcut } from "./hooks/use-tab-selection-shortcut";
import { useDaemonIPCBridge } from "./platform/daemon-ipc-bridge";
import { syncDaemonOnLogin } from "./platform/daemon-login-sync";
import { createDesktopLocaleAdapter } from "./platform/i18n-adapter";
import { captureEvent } from "@multica/core/analytics";
import { useAppearanceStore } from "@multica/core/appearance";
import { AppearanceSync } from "@multica/views/common/appearance-sync";
import { MotionProvider } from "@multica/views/common/motion-provider";
import { RESOURCES } from "@multica/views/locales";
import { DesktopClientUsageReporter } from "./platform/client-usage-reporter";
import { DiagnosticRouteReporter } from "./platform/diagnostic-route-reporter";
import { flushFreezeBreadcrumb } from "./freeze-flush";
import { DesktopAuthSessionBridge } from "./platform/auth-session-bridge";
import { WorkspaceWindowBridge } from "./platform/workspace-window-bridge";
import { IssueDeepLinkBridge } from "./platform/issue-deep-link-bridge";
import {
  launchWorkspaceSlug,
  otherWindowWorkspaces,
  resolveWindowWorkspace,
} from "./platform/workspace-windows";
import {
  tearDownOnLogout,
  tearDownOnSessionExpiry,
  type SessionTeardown,
} from "./platform/session-teardown";

// BCP-47 region tags for the <html lang> attribute, mirroring
// apps/web/app/layout.tsx HTML_LANG. index.html ships a static lang="en";
// we sync it to the resolved locale at boot so screen readers announce the
// right language AND the Japanese-scoped CJK font override in globals.css
// (`html[lang|="ja"]`) can take effect.
const HTML_LANG: Record<SupportedLocale, string> = {
  en: "en",
  "zh-Hans": "zh-CN",
  "zh-Hant": "zh-TW",
  ko: "ko-KR",
  ja: "ja-JP",
  fr: "fr-FR",
  es: "es",
  ru: "ru",
  "pt-BR": "pt-BR",
};


/**
 * Cmd/Ctrl+W: close the active tab. When the last real tab is closed
 * (or no tabs/workspace exist — e.g. login page), close the window.
 *
 * Mounted at the App root so every renderer state — including login,
 * loading, onboarding, and runtime-config errors — has a working Cmd+W
 * handler. Without this, states outside the tab shell would swallow the
 * shortcut and do nothing.
 */
function useCmdWCloseTab() {
  useEffect(() => {
    return window.desktopAPI.onCloseActiveTab(() => {
      if (window.desktopAPI.windowContext?.kind === "issue") {
        window.desktopAPI.closeWindow();
        return;
      }
      const store = useTabStore.getState();
      const { activeWorkspaceSlug, byWorkspace } = store;
      if (!activeWorkspaceSlug) {
        // No workspace — nothing to close, dismiss the window.
        window.desktopAPI.closeWindow();
        return;
      }
      const group = byWorkspace[activeWorkspaceSlug];
      if (!group || group.tabs.length <= 1) {
        // Last tab (or no tabs) — close the window.
        window.desktopAPI.closeWindow();
        return;
      }
      // Multiple tabs — close the active one.
      store.closeActiveTab();
    });
  }, []);
}

function IssueWindowContent() {
  const user = useAuthStore((state) => state.user);
  const isLoading = useAuthStore((state) => state.isLoading);
  const authStatus = useAuthStore((state) => state.status);
  const context = window.desktopAPI.windowContext ?? { kind: "main" as const };

  if (context.kind !== "issue") return null;
  if (authStatus === "recovering") return <DesktopAuthRecoveryPage />;
  if (isLoading) {
    return (
      <div className="flex h-screen items-center justify-center">
        <MulticaIcon mode="think" size={40} />
      </div>
    );
  }

  return user ? <IssueWindow context={context} /> : <DesktopLoginPage />;
}

function waitForAuthSettled(): Promise<void> {
  const current = useAuthStore.getState();
  if (current.status !== "authenticating") return Promise.resolve();
  if (typeof useAuthStore.subscribe !== "function") return Promise.resolve();
  return new Promise((resolve) => {
    const unsub = useAuthStore.subscribe((next) => {
      if (next.status !== "authenticating") {
        unsub();
        resolve();
      }
    });
  });
}

function AppContent() {
  const user = useAuthStore((s) => s.user);
  const isLoading = useAuthStore((s) => s.isLoading);
  const authStatus = useAuthStore((s) => s.status);
  const qc = useQueryClient();
  const { t } = useT("auth");

  // Deep-link login runs loginWithToken → syncToken → listWorkspaces →
  // setQueryData sequentially. loginWithToken sets user+isLoading=false
  // as soon as getMe resolves, which would cause DesktopShell to mount
  // before the workspace list is hydrated and briefly see `!workspace`.
  // This local flag keeps the loading screen up until the whole chain
  // finishes, so IndexRedirect gets a definitive workspace state on
  // first render.
  const [bootstrapping, setBootstrapping] = useState(false);
  const [pendingAccountSwitch, setPendingAccountSwitch] = useState<{
    token: string;
    currentEmail: string;
    targetEmail: string;
  } | null>(null);
  const [switchingAccount, setSwitchingAccount] = useState(false);

  const runtimeConfig = window.desktopAPI.runtimeConfig.ok
    ? window.desktopAPI.runtimeConfig.config
    : null;

  // Tell the main process which backend URL we talk to, so daemon-manager
  // can pick the matching CLI profile (server_url from ~/.multica config).
  useEffect(() => {
    if (!runtimeConfig) return;
    window.daemonAPI.setTargetApiUrl(runtimeConfig.apiUrl);
  }, [runtimeConfig]);

  // Listen for invite IDs delivered via deep link (multica://invite/<id>).
  // We open the overlay regardless of login state — if the user isn't logged
  // in, InvitationsPage's queries will fail and render the "not found" state,
  // which is acceptable; the expected pre-flight happens in the web app
  // (login + next=/invite/... dance) before the deep link is ever dispatched.
  useEffect(() => {
    return window.desktopAPI.onInviteOpen((invitationId) => {
      useWindowOverlayStore.getState().open({ type: "invitations", invitationId });
    });
  }, []);

  const applyDeepLinkToken = useCallback(
    async (token: string, isAccountSwitch: boolean) => {
      setBootstrapping(true);
      try {
        if (isAccountSwitch) {
          useTabStore.getState().reset();
          useWindowOverlayStore.getState().close();
          setCurrentWorkspace(null, null);
          qc.clear();
        }
        await useAuthStore.getState().loginWithToken(token);
        // Seed React Query cache with the workspace list so the index-route
        // redirect (routes.tsx `IndexRedirect`) can resolve the initial
        // destination without a second fetch. Workspace side-effects
        // (setCurrentWorkspace, persist namespace) are synced later by
        // WorkspaceRouteLayout when the URL resolves.
        const wsList = await api.listWorkspaces();
        qc.setQueryData(workspaceKeys.list(), wsList);
      } catch {
        // Token invalid or expired — keep existing state or stay on login page
      } finally {
        setBootstrapping(false);
      }
    },
    [qc],
  );

  // Listen for auth token delivered via deep link (multica://auth/callback?token=...&nonce=...).
  // Main process verifies the one-time nonce before dispatching here. As a
  // second layer of defense, if Desktop is already signed in, we probe the
  // target account's email without mutating the active session or daemon and
  // require explicit user confirmation before switching accounts.
  useEffect(() => {
    let disposed = false;

    const unsub = window.desktopAPI.onAuthToken(async (token) => {
      await waitForAuthSettled();
      if (disposed) return;

      const currentUser = useAuthStore.getState().user;
      if (currentUser) {
        try {
          const targetUser = await api.getMeWithToken(token);
          if (disposed) return;
          if (targetUser.id === currentUser.id) {
            // Already signed in to this account — no switch or daemon restart needed.
            return;
          }
          setPendingAccountSwitch({
            token,
            currentEmail: currentUser.email,
            targetEmail: targetUser.email,
          });
        } catch {
          // Invalid or unreachable token — ignore without disturbing the current session.
        }
        return;
      }

      await applyDeepLinkToken(token, false);
    });

    return () => {
      disposed = true;
      unsub();
    };
  }, [applyDeepLinkToken]);

  // A refused sign-in link otherwise leaves the login page doing nothing.
  // Signed-in users never started a browser sign-in, so a stray link is
  // dropped quietly for them.
  useEffect(() => {
    let disposed = false;
    const unsub = window.desktopAPI.onAuthCallbackRejected(async (reason) => {
      await waitForAuthSettled();
      if (disposed || useAuthStore.getState().user) return;
      toast.error(t(($) => $.desktop.callback_rejected[reason]), {
        id: "desktop-auth-callback-rejected",
      });
    });
    return () => {
      disposed = true;
      unsub();
    };
  }, [t]);

  const handleConfirmAccountSwitch = async () => {
    if (!pendingAccountSwitch || switchingAccount) return;
    const { token } = pendingAccountSwitch;
    setSwitchingAccount(true);
    setPendingAccountSwitch(null);
    try {
      await applyDeepLinkToken(token, true);
    } finally {
      setSwitchingAccount(false);
    }
  };

  // Sync token and start the daemon whenever the user logs in. The ordering
  // inside syncDaemonOnLogin is load-bearing — see that module.
  useEffect(() => {
    if (!user || !runtimeConfig) return;
    const token = localStorage.getItem("multica_token");
    if (!token) return;
    const userId = user.id;
    (async () => {
      try {
        await syncDaemonOnLogin(
          window.daemonAPI,
          runtimeConfig.apiUrl,
          token,
          userId,
        );
      } catch (err) {
        console.error("Failed to sync daemon on login", err);
      }
    })();
  }, [user, runtimeConfig]);

  // When a user who started the session with zero workspaces creates their
  // first one, restart the daemon so it picks up the new workspace
  // immediately (otherwise workspaceSyncLoop's next 30s tick would be the
  // earliest pickup point). Specifically scoped to "started empty" because
  // account switches (user A logout → user B login) should not trigger a
  // daemon restart here — daemon-manager already restarts on user change
  // via syncToken.
  const {
    workspaces,
    ready: workspaceListReady,
    unavailable: workspaceListUnavailable,
    isFetching: workspaceListRetrying,
    refetch: retryWorkspaceList,
  } = useWorkspaceList({
    enabled: !!user,
  });
  const wsCount = workspaces.length;
  const hasOnboarded = useHasOnboarded();

  // Bridge local daemon IPC status into the runtimes cache so this user's
  // own daemon flips to offline/online sub-second instead of waiting on the
  // server's 75s sweeper. Resolves wsId from the active tab so workspace
  // switches automatically rebind the subscription.
  const activeWorkspaceSlug = useTabStore((s) => s.activeWorkspaceSlug);
  const activeWsId = activeWorkspaceSlug
    ? workspaces.find((w) => w.slug === activeWorkspaceSlug)?.id
    : undefined;
  useDaemonIPCBridge(activeWsId);

  // Pre-workspace overlay routing for desktop. Mirrors the web layout
  // hard gate via overlays (desktop has no URL bar, so we open the
  // onboarding overlay instead of router.replace):
  //   onboarded + has workspace      → no overlay, dashboard
  //   un-onboarded (any wsCount):
  //     pending invites on email     → /invitations overlay
  //     no invites                   → /onboarding overlay
  //   onboarded + no workspace       → /workspaces/new overlay
  //
  // V3 invariant: `onboarded_at != null` is the only path into the
  // dashboard. CreateWorkspace does not mark onboarded; only Step 3's
  // CompleteOnboarding (and AcceptInvitation) flip the flag. A user who
  // somehow has a workspace but no onboarded mark must be sent back to
  // /onboarding — we also clear the active workspace so the dashboard
  // doesn't render under the overlay with stale workspace context.
  useEffect(() => {
    if (!user || !workspaceListReady) return undefined;
    const { overlay, open } = useWindowOverlayStore.getState();
    if (overlay) return undefined;
    if (hasOnboarded && wsCount > 0) return undefined;
    if (!hasOnboarded) {
      // Stale workspace context (if any) would leak X-Workspace-Slug
      // headers into onboarding-time API calls. Clear it before opening
      // the overlay.
      setCurrentWorkspace(null, null);
      // Look up pending invitations by email. Network blip is non-fatal —
      // fall through to onboarding so the user isn't stuck on a blank
      // window. The sidebar's pending-invitations dropdown will surface
      // missed invites later once they're onboarded.
      let cancelled = false;
      void api
        .listMyInvitations()
        .then((invites) => {
          if (cancelled) return;
          const { overlay: latestOverlay, open: latestOpen } =
            useWindowOverlayStore.getState();
          if (latestOverlay) return;
          if (invites.length > 0) {
            qc.setQueryData(workspaceKeys.myInvitations(), invites);
            latestOpen({ type: "invitations" });
          } else {
            latestOpen({ type: "onboarding" });
          }
        })
        .catch(() => {
          if (cancelled) return;
          const { overlay: latestOverlay, open: latestOpen } =
            useWindowOverlayStore.getState();
          if (latestOverlay) return;
          latestOpen({ type: "onboarding" });
        });
      return () => {
        cancelled = true;
      };
    }
    open({ type: "new-workspace" });
    return undefined;
  }, [user, workspaceListReady, wsCount, workspaces, hasOnboarded, qc]);


  // Validate persisted tab state against the current user's workspace list,
  // and pick an active workspace if none is set. Runs in useLayoutEffect
  // (synchronously after render, before paint) rather than the render
  // phase — the original render-phase pattern triggered React's
  // "Cannot update a component while rendering a different component"
  // warning because `switchWorkspace` is a Zustand setState that the
  // TabBar is subscribed to. useLayoutEffect flushes both renders before
  // the user sees anything, so there's no visible flicker.
  //
  // Gate on authoritative data: pending and initial errors expose no data,
  // while a failed background refetch retains the last successful list.
  useLayoutEffect(() => {
    if (!workspaceListReady) return;
    const slugs = workspaces.map((w) => w.slug);
    useTabStore.getState().validateWorkspaceSlugs(new Set(slugs));
    const { activeWorkspaceSlug, switchWorkspace } = useTabStore.getState();
    if (slugs.length === 0) return;
    const target = resolveWindowWorkspace(
      slugs,
      activeWorkspaceSlug,
      launchWorkspaceSlug(),
      otherWindowWorkspaces(),
    );
    if (target && target !== activeWorkspaceSlug) switchWorkspace(target);
  }, [workspaces, workspaceListReady]);

  // null = undecided (pre-login or list hasn't settled yet)
  // true  = session started with zero workspaces; next transition to >=1 triggers restart
  // false = session started with >=1 workspace, OR we've already restarted; skip
  const sessionStartedEmptyRef = useRef<boolean | null>(null);
  useEffect(() => {
    if (!user) {
      sessionStartedEmptyRef.current = null;
      return;
    }
    if (!workspaceListReady) return;
    if (sessionStartedEmptyRef.current === null) {
      sessionStartedEmptyRef.current = wsCount === 0;
      return;
    }
    if (sessionStartedEmptyRef.current && wsCount >= 1) {
      void window.daemonAPI.restart();
      sessionStartedEmptyRef.current = false;
    }
  }, [user, workspaceListReady, wsCount]);

  if (authStatus === "recovering") {
    return <DesktopAuthRecoveryPage />;
  }
  if (isLoading || bootstrapping) {
    return (
      <div className="flex h-screen items-center justify-center">
        <MulticaIcon mode="think" size={40} />
      </div>
    );
  }

  if (workspaceListUnavailable) {
    return (
      <DesktopAuthRecoveryPage
        isRetrying={workspaceListRetrying}
        onRetry={() => {
          void retryWorkspaceList();
        }}
      />
    );
  }

  return (
    <>
      {user ? <DesktopShell /> : <DesktopLoginPage />}
      {pendingAccountSwitch && (
        <DesktopAccountSwitchDialog
          open
          currentEmail={pendingAccountSwitch.currentEmail}
          targetEmail={pendingAccountSwitch.targetEmail}
          switching={switchingAccount}
          onCancel={() => setPendingAccountSwitch(null)}
          onConfirm={() => {
            void handleConfirmAccountSwitch();
          }}
        />
      )}
    </>
  );
}

function BlockingRuntimeConfigError({
  locale,
  message,
}: {
  locale: SupportedLocale;
  message: string;
}) {
  const copy = DESKTOP_EMERGENCY_COPY[resolveDesktopEmergencyLocale(locale)];
  return (
    <div className="flex h-screen items-center justify-center bg-background p-8 text-foreground">
      <div className="max-w-xl rounded-lg border bg-card p-6 shadow-sm">
        <h1 className="text-title font-semibold">{copy.configTitle}</h1>
        <p className="mt-3 text-body text-muted-foreground">
          {copy.configDescriptionBefore}
          <code>~/.multica/desktop.json</code>
          {copy.configDescriptionAfter}
        </p>
        <pre className="mt-4 whitespace-pre-wrap rounded-md bg-muted p-3 text-caption text-muted-foreground">
          {message}
        </pre>
      </div>
    </div>
  );
}

// Binds the teardown steps to this renderer's real stores and IPC. Which of
// them each path runs — and why logout stops the daemon while an expiry
// leaves it running — lives in platform/session-teardown.
const sessionTeardown: SessionTeardown = {
  reportAuthSession: (userId) =>
    window.desktopAPI.reportAuthSession?.(userId),
  resetTabs: () => useTabStore.getState().reset(),
  closeOverlay: () => useWindowOverlayStore.getState().close(),
  clearDaemonToken: () => window.daemonAPI.clearToken(),
  stopDaemon: () => window.daemonAPI.stop(),
};

function handleDaemonLogout() {
  return tearDownOnLogout(sessionTeardown);
}

function handleSessionExpired() {
  tearDownOnSessionExpiry(sessionTeardown);
}

function DesktopThemeSync() {
  const { theme } = useTheme();
  useEffect(() => {
    const mode = parseThemeMode(theme);
    if (mode) window.desktopAPI.setThemeMode?.(mode);
  }, [theme]);
  return null;
}

function DesktopVibrancySync() {
  const windowVibrancy = useAppearanceStore((s) => s.windowVibrancy);
  const highContrast = useAppearanceStore((s) => s.highContrast);

  useEffect(() => {
    const root = document.documentElement;
    const applyState = (active: boolean) => {
      if (active) root.dataset.vibrancy = "true";
      else delete root.dataset.vibrancy;
    };

    const initial = window.desktopAPI.getWindowVibrancyState?.();
    if (initial) applyState(initial.active);

    const unsubscribe = window.desktopAPI.onWindowVibrancyStateChanged?.(
      (state) => applyState(state.active),
    );
    return () => {
      unsubscribe?.();
    };
  }, []);

  useEffect(() => {
    const sync = () => {
      const hasBackdrop = document.documentElement.hasAttribute("data-backdrop");
      window.desktopAPI.setWindowVibrancy?.({
        enabled: windowVibrancy,
        blocked: highContrast || hasBackdrop,
      });
    };
    sync();
    const observer = new MutationObserver(sync);
    observer.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ["data-backdrop"],
    });
    return () => observer.disconnect();
  }, [windowVibrancy, highContrast]);

  return null;
}

export default function App() {
  const { version, os } = window.desktopAPI.appInfo;
  const systemLocale = window.desktopAPI.systemLocale;
  const runtimeConfigResult = window.desktopAPI.runtimeConfig;
  // The fallback keeps renderer HMR safe while a main/preload rebuild is
  // restarting Electron; packaged builds always expose windowContext.
  const windowContext =
    window.desktopAPI.windowContext ?? { kind: "main" as const };
  useCmdWCloseTab();
  // Mounted at the App root for the same reason as Cmd+W: the chord has to
  // work in every renderer state, not only inside the tab shell.
  useOpenSettingsShortcut();
  // Fixed browser-style tab selection is also owned by main so it remains
  // available while focus sits inside editors, inputs, menus, or dialogs.
  useTabSelectionShortcut();

  // Flush a freeze/crash breadcrumb the main process parked from a previous
  // session. A true hang or process death can't report itself when it happens
  // (the renderer is blocked or gone), so the main process persists it and we
  // emit it here on the next boot. The in-thread, recoverable freeze tier is
  // handled separately by the shared watchdog in CoreProvider.
  useEffect(
    () =>
      flushFreezeBreadcrumb({
        getLastFreeze: () => window.desktopAPI.getLastFreeze(),
        ackFreeze: (ts) => window.desktopAPI.ackFreeze(ts),
        capture: captureEvent,
      }),
    [],
  );

  // Stable identity reference so downstream effects (WS reconnect) don't
  // tear down on every parent render.
  const identity = useMemo(
    () => ({ platform: "desktop", version, os }),
    [version, os],
  );
  // Locale resolution happens once at app boot. Switching language goes
  // through window.location.reload() to avoid hydration mismatch.
  const localeAdapter = useMemo(
    () => createDesktopLocaleAdapter(systemLocale),
    [systemLocale],
  );
  const locale = useMemo(() => pickLocale(localeAdapter), [localeAdapter]);
  const resources = useMemo(
    () => ({ [locale]: RESOURCES[locale] }),
    [locale],
  );

  // Keep <html lang> in sync with the resolved locale (index.html hardcodes
  // "en"). Drives the lang-scoped Japanese CJK font override and a11y.
  // useLayoutEffect (not useEffect) so lang is committed before the first
  // paint — otherwise Japanese users would see one frame of Kanji rendered
  // with the Chinese-first fallback stack before the override kicks in.
  useLayoutEffect(() => {
    document.documentElement.lang = HTML_LANG[locale];
    window.desktopAPI.setLocale?.(locale);
  }, [locale]);

  // React to OS-level language changes detected by main on focus regain.
  // Only act when the user is following the system signal (no explicit
  // Settings choice) — otherwise their preference wins. Cross-device sync
  // for the explicit-choice case is handled inside CoreProvider.
  useEffect(() => {
    return window.desktopAPI.onSystemLocaleChanged((nextSystemLocale) => {
      if (localeAdapter.getUserChoice()) return;
      const next = pickLocale({
        ...localeAdapter,
        getSystemPreferences: () =>
          nextSystemLocale ? [nextSystemLocale] : [],
      });
      if (next === locale) return;
      localeAdapter.persist(next);
      window.location.reload();
    });
  }, [localeAdapter, locale]);

  return (
    <MotionProvider>
      <ThemeProvider>
        <DesktopThemeSync />
        <DesktopVibrancySync />
        <AppearanceSync />
        {runtimeConfigResult.ok ? (
          <CoreProvider
            apiBaseUrl={runtimeConfigResult.config.apiUrl}
            wsUrl={runtimeConfigResult.config.wsUrl}
            onLogout={
              windowContext.kind === "main" ? handleDaemonLogout : undefined
            }
            onSessionExpired={
              windowContext.kind === "main" ? handleSessionExpired : undefined
            }
            identity={identity}
            locale={locale}
            resources={resources}
            localeAdapter={localeAdapter}
          >
            <DesktopAuthSessionBridge />
            <NativeContextMenu />
            {windowContext.kind === "main" && <DiagnosticRouteReporter />}
            {windowContext.kind === "main" && <WorkspaceWindowBridge />}
            {windowContext.kind === "main" && <IssueDeepLinkBridge />}
            {windowContext.kind === "main" && (
              <DesktopClientUsageReporter
                apiUrl={runtimeConfigResult.config.apiUrl}
              />
            )}
            {windowContext.kind === "issue" ? (
              <IssueWindowContent />
            ) : (
              <AppContent />
            )}
            {/* Opt-in dev status bar; see "Dev Toolbar" in CONTRIBUTING.md. */}
            {import.meta.env.DEV &&
              import.meta.env.VITE_DEV_TOOLBAR &&
              windowContext.kind === "main" && (
                <DesktopDevToolbar apiUrl={runtimeConfigResult.config.apiUrl} />
              )}
          </CoreProvider>
        ) : (
          <BlockingRuntimeConfigError
            locale={locale}
            message={runtimeConfigResult.error.message}
          />
        )}
        <Toaster />
      </ThemeProvider>
    </MotionProvider>
  );
}
