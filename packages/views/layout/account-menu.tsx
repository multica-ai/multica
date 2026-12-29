"use client";

import { useRef, useState } from "react";
import {
  ArrowUpRight,
  BookOpen,
  ChevronsUpDown,
  Download,
  History,
  Keyboard,
  Globe,
  LayoutTemplate,
  LogOut,
  Megaphone,
  Monitor,
  Moon,
  Palette,
  Settings2,
  Sun,
  User,
} from "@multica/ui/icons";
import { useAppearanceStore, useReducedMotion } from "@multica/core/appearance";
import { useAuthStore } from "@multica/core/auth";
import { useConfigStore } from "@multica/core/config";
import { useModalStore } from "@multica/core/modals";
import { useV1LayoutOverrideStore } from "@multica/core/navigation";
import { useWorkspacePaths } from "@multica/core/paths";
import type { SupportedLocale } from "@multica/core/i18n";
import { resolvePublicFileUrl } from "@multica/core/workspace/avatar-url";
import { ActorAvatar } from "@multica/ui/components/common/actor-avatar";
import { useTheme } from "@multica/ui/components/common/theme-provider";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { useSidebarSafe } from "@multica/ui/components/ui/sidebar";
import { cn } from "@multica/ui/lib/utils";
import { useLogout } from "../auth";
import { useLayoutTourStore } from "@multica/core/layout-tour";
import { useWhatsNewMenuPanel, WhatsNewMenuPanel } from "../whats-new/whats-new-menu-panel";
import { docsLocalePrefix } from "../common/docs-locale";
import { useDocsBaseUrl, useOfficialLinksHidden } from "../common/public-links";
import { useLanguageSwitch } from "../common/use-language-switch";
import { useT } from "../i18n";
import { AppLink } from "../navigation";
import { isDesktopShell } from "../platform/local-directory";
import { ThemeSwatch, useAppliedMode, useColorThemes, useThemeLabel } from "../settings/components/theme-swatch";
import { useAppShell } from "./app-shell-context";
import { DISCORD_URL, DiscordIcon } from "./discord";
import { CHANGELOG_URL, DOWNLOAD_URL } from "./help-links";
import { LanguageScene } from "./language-scene";
import { RAIL_ICON_BUTTON_CLASS } from "./rail-styles";

const THEMES = [
  { value: "light", icon: Sun },
  { value: "dark", icon: Moon },
  { value: "system", icon: Monitor },
] as const;

function SubmenuLabel({ label, value }: { label: string; value?: React.ReactNode }) {
  return (
    <>
      <span className="shrink-0">{label}</span>
      {value && (
        <span className="ml-auto flex min-w-0 justify-end text-caption text-muted-foreground">
          {typeof value === "string" ? <span className="truncate">{value}</span> : value}
        </span>
      )}
    </>
  );
}

function ExternalItem({ href, icon, label }: { href: string; icon: React.ReactNode; label: string }) {
  return (
    <DropdownMenuItem render={<a href={href} target="_blank" rel="noopener noreferrer" />}>
      {icon}
      <span className="trip-link min-w-0 truncate">{label}</span>
      <ArrowUpRight className="ml-auto size-3 text-faint-foreground" />
    </DropdownMenuItem>
  );
}

/** The signed-in user's menu at the foot of the rail. */
export function AccountMenu({
  variant = "icon",
  className,
}: {
  variant?: "icon" | "row" | "dock";
  className?: string;
} = {}) {
  const { t, i18n } = useT("layout");
  const docsBaseUrl = useDocsBaseUrl();
  const officialLinksHidden = useOfficialLinksHidden();
  const user = useAuthStore((s) => s.user);
  const p = useWorkspacePaths();
  const logout = useLogout();
  const { theme: mode, setTheme: setMode } = useTheme();
  const appliedMode = useAppliedMode();
  const setAppearance = useAppearanceStore((s) => s.set);
  const storeEnabled = useConfigStore((s) => s.themeStoreEnabled);
  const openModal = useModalStore((s) => s.open);
  const { themes: colorThemes, selected: selectedTheme } = useColorThemes();
  const hasExtraThemes = colorThemes.length > 1;
  const themeLabel = useThemeLabel();
  const language = useLanguageSwitch();
  const reducedMotion = useReducedMotion();
  const shell = useAppShell();
  const sidebar = useSidebarSafe();
  const togglePreferClassic = useV1LayoutOverrideStore((s) => s.togglePreferClassic);
  const userId = user?.id ?? null;
  const canToggleLayout = Boolean(shell?.workspaceV1 && userId);
  const v1Enabled = shell?.v1Enabled ?? false;
  const tourAvailable = useLayoutTourStore((s) => s.available);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const whatsNew = useWhatsNewMenuPanel();
  const [languageOpen, setLanguageOpen] = useState(false);
  const [destination, setDestination] = useState<SupportedLocale | null>(null);
  const languageTrigger = useRef<HTMLDivElement>(null);
  const arriving = !reducedMotion && destination === language.currentLocale;

  function selectLanguage(next: SupportedLocale) {
    setLanguageOpen(false);
    languageTrigger.current?.focus();
    setDestination(!reducedMotion && next !== language.currentLocale ? next : null);
    void language.changeLanguage(next);
  }

  const modeValue = (mode ?? "system") as (typeof THEMES)[number]["value"];
  const name = user?.name ?? "";
  const avatar = (size: "md" | "lg") => (
    <ActorAvatar
      name={name}
      initials={(name || "U").charAt(0).toUpperCase()}
      avatarUrl={resolvePublicFileUrl(user?.avatar_url)}
      size={size}
    />
  );

  return (
    <>
      <DropdownMenu
        onOpenChange={(open) => {
          if (!open) {
            setLanguageOpen(false);
            setDestination(null);
          }
        }}
      >
        {variant === "row" ? (
          <DropdownMenuTrigger
            ref={triggerRef}
            aria-label={t(($) => $.account.trigger)}
            className={cn(
              "flex h-8 w-full min-w-0 cursor-pointer items-center gap-2 rounded-nav-item px-2 text-left outline-none transition-colors hover:bg-sidebar-accent/70 focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring data-popup-open:bg-sidebar-accent",
              className,
            )}
          >
            <ActorAvatar
              name={name}
              initials={(name || "U").charAt(0).toUpperCase()}
              avatarUrl={resolvePublicFileUrl(user?.avatar_url)}
              size="sm"
            />
            <span className="min-w-0 flex-1 truncate text-label font-medium text-foreground">
              {name}
            </span>
            <ChevronsUpDown aria-hidden="true" className="size-3.5 shrink-0 text-faint-foreground" />
          </DropdownMenuTrigger>
        ) : variant === "dock" ? (
          <TooltipHint label={name || t(($) => $.account.trigger)} side="top">
            <DropdownMenuTrigger
              ref={triggerRef}
              aria-label={t(($) => $.account.trigger)}
              className={cn(
                "inline-flex size-7 shrink-0 cursor-pointer items-center justify-center rounded-full text-foreground transition-colors outline-none hover:bg-sidebar-accent/70 focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring data-popup-open:bg-sidebar-accent",
                className,
              )}
            >
              {avatar("md")}
            </DropdownMenuTrigger>
          </TooltipHint>
        ) : (
          <TooltipHint label={t(($) => $.account.trigger)} side="right">
            <DropdownMenuTrigger
              ref={triggerRef}
              aria-label={t(($) => $.account.trigger)}
              className={cn(RAIL_ICON_BUTTON_CLASS, "rounded-full", className)}
            >
              {avatar("md")}
            </DropdownMenuTrigger>
          </TooltipHint>
        )}
        <DropdownMenuContent
          side={variant === "icon" ? "right" : "top"}
          align={variant === "icon" ? "end" : "start"}
          sideOffset={8}
          className={cn("w-auto min-w-64 max-w-[min(22rem,calc(100vw-1rem))]", arriving && "account-language-arrival")}
        >
          <div className="flex items-center gap-2 px-2 py-1.5">
            {avatar("lg")}
            <div className="min-w-0 flex-1">
              <p className="truncate text-body font-medium leading-tight">{user?.name}</p>
              <p className="truncate text-caption leading-tight text-muted-foreground">
                {user?.email}
              </p>
            </div>
          </div>
          <DropdownMenuSeparator />
          <DropdownMenuGroup>
            <DropdownMenuItem render={<AppLink href={`${p.settings()}?tab=profile`} />}>
              <User />
              <span>{t(($) => $.account.profile)}</span>
            </DropdownMenuItem>
            <DropdownMenuSub>
              <DropdownMenuSubTrigger>
                <Palette />
                <SubmenuLabel
                  label={t(($) => $.account.theme)}
                  value={
                    <>
                      <span className="shrink-0">{t(($) => $.account.themes[modeValue])}</span>
                      <span aria-hidden="true" className="shrink-0 px-1">·</span>
                      <span className="truncate">{themeLabel(selectedTheme)}</span>
                    </>
                  }
                />
              </DropdownMenuSubTrigger>
              <DropdownMenuSubContent className="w-auto min-w-56 max-w-[min(22rem,calc(100vw-1rem))]">
                <DropdownMenuGroup>
                  <DropdownMenuLabel>{t(($) => $.account.mode)}</DropdownMenuLabel>
                  <DropdownMenuRadioGroup value={modeValue} onValueChange={(next) => setMode(next as string)}>
                    {THEMES.map(({ value, icon: Icon }) => (
                      <DropdownMenuRadioItem key={value} value={value}>
                        <Icon />
                        {t(($) => $.account.themes[value])}
                      </DropdownMenuRadioItem>
                    ))}
                  </DropdownMenuRadioGroup>
                </DropdownMenuGroup>
                {hasExtraThemes ? (
                  <>
                    <DropdownMenuSeparator />
                    <DropdownMenuGroup>
                      <DropdownMenuLabel>{t(($) => $.account.theme)}</DropdownMenuLabel>
                      <DropdownMenuRadioGroup
                        value={selectedTheme.id}
                        onValueChange={(next) => setAppearance({ theme: next as string })}
                      >
                        {colorThemes.map((manifest) => (
                          <DropdownMenuRadioItem key={manifest.id} value={manifest.id} closeOnClick={false}>
                            <ThemeSwatch theme={manifest} mode={appliedMode} />
                            <span className="min-w-0 flex-1 truncate">{themeLabel(manifest)}</span>
                          </DropdownMenuRadioItem>
                        ))}
                      </DropdownMenuRadioGroup>
                    </DropdownMenuGroup>
                  </>
                ) : null}
                <DropdownMenuSeparator />
                {!hasExtraThemes && storeEnabled ? (
                  <DropdownMenuItem onClick={() => openModal("theme-store")}>
                    <Palette />
                    {t(($) => $.account.get_more_themes)}
                  </DropdownMenuItem>
                ) : null}
                <DropdownMenuItem render={<AppLink href={`${p.settings()}?tab=appearance`} />}>
                  <Settings2 />
                  {t(($) => $.account.appearance_settings)}
                </DropdownMenuItem>
              </DropdownMenuSubContent>
            </DropdownMenuSub>
            <DropdownMenuSub open={languageOpen} onOpenChange={setLanguageOpen}>
              <DropdownMenuSubTrigger ref={languageTrigger}>
                <Globe />
                <SubmenuLabel
                  label={t(($) => $.account.language)}
                  value={language.options.find((o) => o.value === language.currentLocale)?.label}
                />
              </DropdownMenuSubTrigger>
              <DropdownMenuSubContent>
                <DropdownMenuRadioGroup value={language.currentLocale}>
                  {language.options.map((option) => (
                    <DropdownMenuRadioItem
                      key={option.value}
                      value={option.value}
                      closeOnClick={false}
                      onClick={() => selectLanguage(option.value)}
                    >
                      {option.label}
                    </DropdownMenuRadioItem>
                  ))}
                </DropdownMenuRadioGroup>
              </DropdownMenuSubContent>
            </DropdownMenuSub>
            <DropdownMenuItem render={<AppLink href={`${p.settings()}?tab=shortcuts`} />}>
              <Keyboard />
              <span>{t(($) => $.account.shortcuts)}</span>
            </DropdownMenuItem>
            {canToggleLayout && userId ? (
              <DropdownMenuItem
                onClick={() => {
                  sidebar?.setOpenMobile(false);
                  togglePreferClassic(userId);
                }}
              >
                <LayoutTemplate />
                <span>
                  {v1Enabled
                    ? t(($) => $.account.switch_to_classic_layout)
                    : t(($) => $.account.switch_to_new_layout)}
                </span>
              </DropdownMenuItem>
            ) : null}
          </DropdownMenuGroup>
          <DropdownMenuSeparator />
          <DropdownMenuGroup className="relative">
            {arriving && (
              <LanguageScene
                key={destination}
                locale={language.currentLocale}
                onFinish={() => setDestination(null)}
              />
            )}
            <ExternalItem
              href={`${docsBaseUrl}${docsLocalePrefix(i18n.language)}`}
              icon={<BookOpen />}
              label={t(($) => $.help.docs)}
            />
            {/* The classic rail keeps What's new in its Help menu. */}
            {v1Enabled && whatsNew.available && (
              <DropdownMenuItem onClick={whatsNew.show}>
                <Megaphone />
                <span>{t(($) => $.whats_new.trigger)}</span>
                {whatsNew.newestUnread && (
                  <span className="ml-auto text-caption font-medium text-brand tabular-nums">
                    {`v${whatsNew.newestUnread}`}
                  </span>
                )}
              </DropdownMenuItem>
            )}
            {!officialLinksHidden && (
              <>
                <ExternalItem href={CHANGELOG_URL} icon={<History />} label={t(($) => $.help.changelog)} />
                <ExternalItem href={DISCORD_URL} icon={<DiscordIcon />} label={t(($) => $.help.discord)} />
              </>
            )}
            {!isDesktopShell() && !officialLinksHidden && (
              <ExternalItem
                href={DOWNLOAD_URL}
                icon={<Download />}
                label={t(($) => $.help.download_desktop)}
              />
            )}
          </DropdownMenuGroup>
          <DropdownMenuSeparator />
          <DropdownMenuGroup>
            <DropdownMenuItem variant="destructive" onClick={logout}>
              <LogOut />
              <span>{t(($) => $.sidebar.log_out)}</span>
            </DropdownMenuItem>
          </DropdownMenuGroup>
        </DropdownMenuContent>
      </DropdownMenu>
      <WhatsNewMenuPanel
        panel={whatsNew}
        anchor={triggerRef}
        onReplayTour={
          tourAvailable
            ? () => {
                sidebar?.setOpenMobile(false);
                useLayoutTourStore.getState().replay();
              }
            : undefined
        }
      />
    </>
  );
}
