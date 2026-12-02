"use client";

import {
  Keyboard,
  Globe,
  LogOut,
  Monitor,
  Moon,
  Palette,
  Settings2,
  Sun,
  User,
} from "@multica/ui/icons";
import { useAppearanceStore } from "@multica/core/appearance";
import { useAuthStore } from "@multica/core/auth";
import { useFeatureEnabled } from "@multica/core/config";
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
import { cn } from "@multica/ui/lib/utils";
import { useLogout } from "../auth";
import { useLanguageSwitch } from "../common/use-language-switch";
import { useT } from "../i18n";
import { AppLink } from "../navigation";
import { ThemeSwatch, useAppliedMode, useColorThemes, useThemeLabel } from "../settings/components/theme-swatch";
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

/** The signed-in user's menu at the foot of the rail. */
export function AccountMenu() {
  const personal = useFeatureEnabled("personal_workspace");
  const { t } = useT("layout");
  const user = useAuthStore((s) => s.user);
  const p = useWorkspacePaths();
  const logout = useLogout();
  const { theme: mode, setTheme: setMode } = useTheme();
  const appliedMode = useAppliedMode();
  const setAppearance = useAppearanceStore((s) => s.set);
  const { themes: colorThemes, selected: selectedTheme } = useColorThemes();
  const themeLabel = useThemeLabel();
  const language = useLanguageSwitch();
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
    <DropdownMenu>
      <TooltipHint label={t(($) => $.account.trigger)} side="right">
        <DropdownMenuTrigger
          aria-label={t(($) => $.account.trigger)}
          className={cn(RAIL_ICON_BUTTON_CLASS, "rounded-full")}
        >
          {avatar("md")}
        </DropdownMenuTrigger>
      </TooltipHint>
      <DropdownMenuContent side="right" align="end" sideOffset={8} className="w-64">
        <div className="flex items-center gap-2.5 px-2 py-1.5">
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
            {t(($) => $.account.profile)}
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
            <DropdownMenuSubContent className="w-56">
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
              <DropdownMenuSeparator />
              <DropdownMenuItem render={<AppLink href={`${p.settings()}?tab=appearance`} />}>
                <Settings2 />
                {t(($) => $.account.appearance_settings)}
              </DropdownMenuItem>
            </DropdownMenuSubContent>
          </DropdownMenuSub>
          <DropdownMenuSub>
            <DropdownMenuSubTrigger>
              <Globe />
              <SubmenuLabel
                label={t(($) => $.account.language)}
                value={language.options.find((o) => o.value === language.currentLocale)?.label}
              />
            </DropdownMenuSubTrigger>
            <DropdownMenuSubContent>
              <DropdownMenuRadioGroup
                value={language.currentLocale}
                onValueChange={(next) => void language.changeLanguage(next as SupportedLocale)}
              >
                {language.options.map((option) => (
                  <DropdownMenuRadioItem key={option.value} value={option.value}>
                    {option.label}
                  </DropdownMenuRadioItem>
                ))}
              </DropdownMenuRadioGroup>
            </DropdownMenuSubContent>
          </DropdownMenuSub>
          <DropdownMenuItem render={<AppLink href={`${p.settings()}?tab=shortcuts`} />}>
            <Keyboard />
            {t(($) => $.account.shortcuts)}
          </DropdownMenuItem>
        </DropdownMenuGroup>
        <DropdownMenuSeparator />
        {!personal && (
          <>
            <DropdownMenuSeparator />
            <DropdownMenuGroup>
              <DropdownMenuItem variant="destructive" onClick={logout}>
                <LogOut />
                {t(($) => $.sidebar.log_out)}
              </DropdownMenuItem>
            </DropdownMenuGroup>
          </>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
