/**
 * Settings page — account info, workspace switching, appearance, profile and
 * notifications subscreens, and sign out.
 *
 * Inherits the responsibilities the old More tab carried (account row,
 * workspace list, sign-out button) now that the More tab is gone and global
 * navigation lives in GlobalNavMenu.
 *
 * Subscreens push under more/settings/:
 *   - more/settings/profile        — edit name + avatar
 *   - more/settings/notifications  — per-group inbox + system toggles
 *
 * Theme picker stays inline (3 fixed options, fits in one section).
 */
import { useEffect } from "react";
import { Alert, ActivityIndicator, Pressable, ScrollView, View } from "react-native";
import { Ionicons } from "@expo/vector-icons";
import { router } from "expo-router";
import { useQuery } from "@tanstack/react-query";
import type { Workspace } from "@multica/core/types";
import { Text } from "@/components/ui/text";
import { Button } from "@/components/ui/button";
import { Separator } from "@/components/ui/separator";
import { RadioGroup, RadioGroupItem } from "@/components/ui/radio-group";
import { Switch } from "@/components/ui/switch";
import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar";
import { useMobileHandoffExpandStore } from "@/data/stores/handoff-expand-store";
import {
  useMobileRunningAgentReplyStore,
  type RunningAgentReply,
} from "@/data/stores/running-agent-reply-store";
import { workspaceListOptions } from "@/data/queries/workspaces";
import { useAuthStore } from "@/data/auth-store";
import { useWorkspaceStore } from "@/data/workspace-store";
import {
  useColorScheme,
  type ThemePreference,
} from "@/lib/use-color-scheme";
import { THEME } from "@/lib/theme";
import { useLocalePreference, useT, type LocalePreference } from "@/lib/i18n";
import { SUPPORTED_LOCALES } from "@/lib/i18n/types";
import { cn } from "@/lib/utils";
import { resolveAttachmentUrl } from "@/lib/attachment-url";

const THEME_OPTIONS: ThemePreference[] = ["light", "dark", "system"];
const RUNNING_REPLY_OPTIONS: RunningAgentReply[] = ["steer", "after_run"];
const LANGUAGE_OPTIONS: LocalePreference[] = ["system", ...SUPPORTED_LOCALES];

function initialsOf(name: string | undefined): string {
  if (!name) return "?";
  return name
    .split(" ")
    .map((w) => w[0])
    .filter(Boolean)
    .slice(0, 2)
    .join("")
    .toUpperCase();
}

export default function SettingsPage() {
  const user = useAuthStore((s) => s.user);
  const logout = useAuthStore((s) => s.logout);
  const currentSlug = useWorkspaceStore((s) => s.currentWorkspaceSlug);
  const setCurrentWorkspace = useWorkspaceStore((s) => s.setCurrentWorkspace);
  const clearWorkspace = useWorkspaceStore((s) => s.clear);
  const { data, isLoading, error } = useQuery(workspaceListOptions());
  const { preference, setPreference, colorScheme } = useColorScheme();
  const {
    preference: localePreference,
    setPreference: setLocalePreference,
  } = useLocalePreference();
  const { t } = useT("settings");
  const { t: tCommon } = useT();
  const autoFoldAgentHandoffs = useMobileHandoffExpandStore((s) => s.autoFoldAgentHandoffs);
  const setAutoFoldAgentHandoffs = useMobileHandoffExpandStore((s) => s.setAutoFoldAgentHandoffs);
  const hydrateHandoffPref = useMobileHandoffExpandStore((s) => s.hydratePreference);
  const runningAgentReply = useMobileRunningAgentReplyStore((s) => s.runningAgentReply);
  const setRunningAgentReply = useMobileRunningAgentReplyStore((s) => s.setRunningAgentReply);
  const hydrateRunningAgentReply = useMobileRunningAgentReplyStore((s) => s.hydratePreference);
  useEffect(() => {
    hydrateHandoffPref();
    hydrateRunningAgentReply();
  }, [hydrateHandoffPref, hydrateRunningAgentReply]);
  const mutedFg = THEME[colorScheme].mutedForeground;
  const avatarUrl = resolveAttachmentUrl(user?.avatar_url);
  const localeLabels = {
    system: t("language.system"),
    en: t("language.english"),
    ru: t("language.russian"),
    "zh-Hans": t("language.chinese_simplified"),
    "zh-Hant": t("language.chinese_traditional"),
  };

  const onSwitch = async (ws: Workspace) => {
    if (ws.slug === currentSlug) return;
    await setCurrentWorkspace(ws.id, ws.slug);
    router.replace(`/${ws.slug}/inbox`);
  };

  const onSignOut = () => {
    Alert.alert(
      t("account.sign_out"),
      t("account.sign_out_message"),
      [
        { text: tCommon("actions.cancel"), style: "cancel" },
        {
          text: t("account.sign_out"),
          style: "destructive",
          onPress: async () => {
            await clearWorkspace();
            await logout();
          },
        },
      ],
    );
  };

  const goProfile = () => router.push(`/${currentSlug}/more/settings/profile`);
  const goNotifications = () =>
    router.push(`/${currentSlug}/more/settings/notifications`);

  return (
    <ScrollView
      className="flex-1 bg-background"
      contentContainerClassName="px-4 py-4 gap-6"
    >
      <SectionGroup title={t("account.title")}>
        <NavRow
          onPress={goProfile}
          chevronColor={mutedFg}
          leading={
            <Avatar alt={user?.name ?? t("profile.name")} className="size-10">
              {avatarUrl ? (
                <AvatarImage source={{ uri: avatarUrl }} />
              ) : null}
              <AvatarFallback>
                <Text className="text-sm font-semibold text-muted-foreground">
                  {initialsOf(user?.name)}
                </Text>
              </AvatarFallback>
            </Avatar>
          }
          title={user?.name ?? "—"}
          subtitle={user?.email}
        />
        <Separator />
        <NavRow
          onPress={goNotifications}
          chevronColor={mutedFg}
          title={t("notifications.title")}
          subtitle={t("account.notifications_subtitle")}
        />
      </SectionGroup>

      <SectionGroup title={t("account.workspaces")}>
        {isLoading ? (
          <View className="py-4 items-center">
            <ActivityIndicator />
          </View>
        ) : error ? (
          <View className="p-4">
            <Text className="text-sm text-destructive">
              {t("account.load_failed")}
            </Text>
          </View>
        ) : (
          data?.map((ws, idx) => {
            const isActive = ws.slug === currentSlug;
            const isLast = idx === (data?.length ?? 0) - 1;
            return (
              <View key={ws.id}>
                <WorkspaceRow
                  name={ws.name}
                  slug={ws.slug}
                  isActive={isActive}
                  iconColor={mutedFg}
                  onPress={() => onSwitch(ws)}
                />
                {!isLast ? <Separator /> : null}
              </View>
            );
          })
        )}
      </SectionGroup>

      <SectionGroup title={t("appearance.title")}>
        {/* Two converging entry points by design, NOT a double-fire:
              - Tap on small radio circle  → RadioGroupItem (Pressable, inner) consumes → onValueChange fires
              - Tap on text / row padding  → outer Pressable.onPress fires
            RN's responder system gives inner Pressable priority, so each tap
            triggers exactly one setPreference. Both paths land at the same
            handler intentionally — the Pressable wrapper exists only to
            extend the tap target to the full row (iOS standard). */}
        <RadioGroup
          value={preference}
          onValueChange={(v) => setPreference(v as ThemePreference)}
          className="gap-0"
        >
          {THEME_OPTIONS.map((opt, idx) => {
            const isLast = idx === THEME_OPTIONS.length - 1;
            return (
              <View key={opt}>
                <Pressable
                  onPress={() => setPreference(opt)}
                  className="flex-row items-center px-4 py-3.5 active:bg-secondary gap-3"
                >
                  <RadioGroupItem value={opt} />
                  <Text className="flex-1 text-base font-medium text-foreground">
                    {t(`appearance.${opt}`)}
                  </Text>
                </Pressable>
                {!isLast ? <Separator /> : null}
              </View>
            );
          })}
        </RadioGroup>
      </SectionGroup>

      <SectionGroup title={t("preferences.title")}>
        <Pressable
          onPress={() => setAutoFoldAgentHandoffs(!autoFoldAgentHandoffs)}
          className="flex-row items-center px-4 py-3.5 active:bg-secondary gap-3"
        >
          <View className="flex-1">
            <Text className="text-base font-medium text-foreground">
              {t("preferences.auto_fold_agent_handoffs.title")}
            </Text>
            <Text className="text-sm text-muted-foreground mt-0.5">
              {t("preferences.auto_fold_agent_handoffs.hint")}
            </Text>
          </View>
          <Switch
            checked={autoFoldAgentHandoffs}
            onCheckedChange={setAutoFoldAgentHandoffs}
            accessibilityLabel={t("preferences.auto_fold_agent_handoffs.title")}
          />
        </Pressable>
        <Separator />
        <View className="px-4 pt-3.5 pb-1">
          <Text className="text-base font-medium text-foreground">
            {t("preferences.running_agent_reply.title")}
          </Text>
          <Text className="text-sm text-muted-foreground mt-0.5">
            {t("preferences.running_agent_reply.hint")}
          </Text>
        </View>
        <RadioGroup
          value={runningAgentReply}
          onValueChange={(v) => setRunningAgentReply(v as RunningAgentReply)}
          className="gap-0"
        >
          {RUNNING_REPLY_OPTIONS.map((opt, idx) => {
            const isLast = idx === RUNNING_REPLY_OPTIONS.length - 1;
            return (
              <View key={opt}>
                <Pressable
                  onPress={() => setRunningAgentReply(opt)}
                  className="flex-row items-center px-4 py-3 active:bg-secondary gap-3"
                >
                  <RadioGroupItem value={opt} />
                  <Text className="flex-1 text-base text-foreground">
                    {t(`preferences.running_agent_reply.${opt}`)}
                  </Text>
                </Pressable>
                {!isLast ? <Separator /> : null}
              </View>
            );
          })}
        </RadioGroup>
      </SectionGroup>

      <SectionGroup title={t("language.title")}>
        <RadioGroup
          value={localePreference}
          onValueChange={(v) => setLocalePreference(v as LocalePreference)}
          className="gap-0"
        >
          {LANGUAGE_OPTIONS.map((opt, idx) => {
            const isLast = idx === LANGUAGE_OPTIONS.length - 1;
            return (
              <View key={opt}>
                <Pressable
                  onPress={() => setLocalePreference(opt)}
                  className="flex-row items-center px-4 py-3.5 active:bg-secondary gap-3"
                >
                  <RadioGroupItem value={opt} />
                  <Text className="flex-1 text-base font-medium text-foreground">
                    {localeLabels[opt]}
                  </Text>
                </Pressable>
                {!isLast ? <Separator /> : null}
              </View>
            );
          })}
        </RadioGroup>
      </SectionGroup>

      <View className="pt-2">
        <Button variant="destructive" onPress={onSignOut}>
          <Text>{t("account.sign_out")}</Text>
        </Button>
      </View>
    </ScrollView>
  );
}

function NavRow({
  onPress,
  leading,
  title,
  subtitle,
  chevronColor,
}: {
  onPress: () => void;
  leading?: React.ReactNode;
  title: string;
  subtitle?: string;
  chevronColor: string;
}) {
  return (
    <Pressable
      onPress={onPress}
      className={cn(
        "flex-row items-center px-4 py-3.5 active:bg-secondary gap-3",
      )}
    >
      {leading}
      <View className="flex-1 min-w-0">
        <Text className="text-base font-medium text-foreground">{title}</Text>
        {subtitle ? (
          <Text className="text-sm text-muted-foreground mt-0.5">
            {subtitle}
          </Text>
        ) : null}
      </View>
      <Ionicons name="chevron-forward" size={18} color={chevronColor} />
    </Pressable>
  );
}

function SectionGroup({
  title,
  children,
}: {
  title: string;
  children: React.ReactNode;
}) {
  return (
    <View className="gap-2">
      <Text className="text-xs uppercase tracking-wider text-muted-foreground px-1">
        {title}
      </Text>
      <View className="rounded-md border border-border bg-card overflow-hidden">
        {children}
      </View>
    </View>
  );
}

function WorkspaceRow({
  name,
  slug,
  isActive,
  iconColor,
  onPress,
}: {
  name: string;
  slug: string;
  isActive: boolean;
  iconColor: string;
  onPress: () => void;
}) {
  return (
    <Pressable
      onPress={onPress}
      disabled={isActive}
      className="flex-row items-center gap-3 px-4 py-3.5 active:bg-secondary"
    >
      <View className="flex-1 min-w-0">
        <Text className="text-base font-medium text-foreground">{name}</Text>
        <Text className="text-xs text-muted-foreground mt-0.5" numberOfLines={1}>
          /{slug}
        </Text>
      </View>
      <Ionicons
        name={isActive ? "checkmark" : "chevron-forward"}
        size={18}
        color={iconColor}
      />
    </Pressable>
  );
}
