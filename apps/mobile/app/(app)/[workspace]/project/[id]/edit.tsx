/**
 * Edit project title / description / icon. Modal presentation, configured
 * in `[workspace]/_layout.tsx`. Save button in the header runs an
 * optimistic `useUpdateProject`; the modal dismisses on success.
 *
 * Cancel/dismiss flow: header Cancel + iOS drag-down gesture both check
 * dirty state and pop an Alert if there are unsaved edits.
 */
import { useCallback, useMemo, useState } from "react";
import {
  Alert,
  KeyboardAvoidingView,
  Platform,
  Pressable,
  ScrollView,
  TextInput,
  View,
} from "react-native";
import { Stack, router, useLocalSearchParams } from "expo-router";
import { useQuery } from "@tanstack/react-query";
import { Text } from "@/components/ui/text";
import { AutosizeTextArea } from "@/components/ui/autosize-textarea";
import {
  MIN_BODY_INPUT_HEIGHT_PX,
} from "@/components/ui/input-tokens";
import { projectDetailOptions } from "@/data/queries/projects";
import { useUpdateProject } from "@/data/mutations/projects";
import { useWorkspaceStore } from "@/data/workspace-store";
import { useT } from "@/lib/i18n";
import { useColorScheme } from "@/lib/use-color-scheme";
import { THEME } from "@/lib/theme";

export default function EditProject() {
  const { id } = useLocalSearchParams<{ id: string }>();
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);
  const { t } = useT("projects");
  const { colorScheme } = useColorScheme();
  const detail = useQuery(projectDetailOptions(wsId, id));
  const update = useUpdateProject(id);

  const [title, setTitle] = useState("");
  const [description, setDescription] = useState("");
  const [icon, setIcon] = useState("");
  const [seeded, setSeeded] = useState(false);

  // Seed once when data arrives, before committing the form. Background
  // refetches must not overwrite edits already in progress.
  if (detail.data && !seeded) {
    setTitle(detail.data.title);
    setDescription(detail.data.description ?? "");
    setIcon(detail.data.icon ?? "");
    setSeeded(true);
  }

  const dirty = useMemo(() => {
    if (!detail.data) return false;
    return (
      title.trim() !== detail.data.title ||
      description.trim() !== (detail.data.description ?? "") ||
      icon.trim() !== (detail.data.icon ?? "")
    );
  }, [detail.data, title, description, icon]);

  const canSave =
    seeded && title.trim().length > 0 && dirty && !update.isPending;

  const onCancel = useCallback(() => {
    if (!dirty) {
      router.back();
      return;
    }
    Alert.alert(
      t("form.discard_title"),
      t("form.discard_message"),
      [
        { text: t("form.keep_editing"), style: "cancel" },
        {
          text: t("common:actions.discard"),
          style: "destructive",
          onPress: () => router.back(),
        },
      ],
    );
  }, [dirty, t]);

  const onSave = useCallback(() => {
    if (!canSave) return;
    const patch = {
      title: title.trim(),
      description: description.trim() || null,
      icon: icon.trim() || null,
    };
    update.mutate(patch, {
      onSuccess: () => router.back(),
      onError: (err) => {
        Alert.alert(
          t("form.save_failed_edit"),
          err instanceof Error ? err.message : t("common:states.error"),
        );
      },
    });
  }, [canSave, title, description, icon, update, t]);

  const headerLeft = useCallback(() => {
    return (
      <Pressable onPress={onCancel} className="px-1 py-1">
        <Text className="text-base text-brand-text">{t("common:actions.cancel")}</Text>
      </Pressable>
    );
  }, [onCancel, t]);

  const headerRight = useCallback(() => {
    return (
      <Pressable
        onPress={onSave}
        disabled={!canSave}
        className={canSave ? "px-1 py-1" : "px-1 py-1 opacity-40"}
      >
        <Text className="text-base font-semibold text-brand-text">
          {update.isPending ? t("actions.saving") : t("common:actions.save")}
        </Text>
      </Pressable>
    );
  }, [canSave, onSave, update.isPending, t]);

  return (
    <>
      <Stack.Screen options={{ headerLeft, headerRight }} />
      <KeyboardAvoidingView
        className="flex-1 bg-background"
        behavior={Platform.OS === "ios" ? "padding" : undefined}
      >
        <ScrollView
          className="flex-1"
          contentContainerClassName="px-4 pt-4 pb-6 gap-4"
          keyboardShouldPersistTaps="handled"
        >
          {!detail.data ? (
            <Text className="text-sm text-muted-foreground">
              {t("common:states.loading")}
            </Text>
          ) : (
            <>
              <Field label={t("form.icon_emoji")}>
                <TextInput
                  value={icon}
                  onChangeText={(v) => {
                    // Cap at two characters — emoji are usually 1-2 UTF-16
                    // code units. Prevents the user typing a full sentence
                    // by accident.
                    setIcon(v.slice(0, 4));
                  }}
                  placeholder="📦"
                  placeholderTextColor={THEME[colorScheme].textPlaceholder}
                  className="min-w-[60px] self-start rounded-2xl border border-border/60 bg-card px-3 py-2 text-center text-2xl text-foreground"
                  maxLength={4}
                />
              </Field>

              <Field label={t("form.title")}>
                <TextInput
                  value={title}
                  onChangeText={setTitle}
                  placeholder={t("form.title_placeholder")}
                  placeholderTextColor={THEME[colorScheme].textPlaceholder}
                  className="rounded-2xl border border-border/60 bg-card px-4 py-3 text-body text-foreground"
                  autoFocus={!detail.data?.title}
                  returnKeyType="next"
                />
              </Field>

              <Field label={t("form.description")}>
                <AutosizeTextArea
                  value={description}
                  onChangeText={setDescription}
                  placeholder={t("form.description_placeholder")}
                  className="rounded-3xl border border-border/60 bg-card px-4 py-3"
                  minHeight={MIN_BODY_INPUT_HEIGHT_PX}
                />
              </Field>
            </>
          )}
        </ScrollView>
      </KeyboardAvoidingView>
    </>
  );
}

function Field({
  label,
  children,
}: {
  label: string;
  children: React.ReactNode;
}) {
  return (
    <View className="gap-1.5">
      <Text className="text-micro font-semibold uppercase tracking-[0.08em] text-tertiary">
        {label}
      </Text>
      {children}
    </View>
  );
}
