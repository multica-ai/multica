/**
 * Edit issue title / description. Modal presentation, configured in
 * `[workspace]/_layout.tsx`. Save runs the optimistic `useUpdateIssue`
 * mutation; modal dismisses on success.
 *
 * Mirrors `project/[id]/edit.tsx` so users get the same gesture on both
 * record types (cancel/save in header, dirty Alert on dismiss-while-dirty).
 *
 * Description uses `useMentionInput` + `<DescriptionField>` so the @-mention
 * pipeline matches `new-issue.tsx`. v1 note: existing mentions in the
 * server-side description render as raw markdown text while editing because
 * there's no markdown-to-marker deserializer yet — `serialize()` still
 * produces a valid round-trip since unparsed `[@name](mention://...)` literals
 * pass through unchanged. New @-mentions added during the edit get serialized
 * normally via the marker pipeline.
 *
 * Properties (status / priority / assignee / labels / project / due_date)
 * are NOT edited here — they have dedicated chip pickers on the detail page.
 * This screen only owns the two free-text fields.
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
import { stripChannelMediaMarkers } from "@multica/core/types";
import { Text } from "@/components/ui/text";
import { DescriptionField } from "@/components/issue/description-field";
import { MentionSuggestionBar } from "@/components/issue/mention-suggestion-bar";
import { issueDetailOptions } from "@/data/queries/issues";
import { useUpdateIssue } from "@/data/mutations/issues";
import { buildIssueTextUpdate } from "@/data/issue-edit";
import { useWorkspaceStore } from "@/data/workspace-store";
import { useT } from "@/lib/i18n";
import { useMentionInput } from "@/lib/use-mention-input";
import { useColorScheme } from "@/lib/use-color-scheme";
import { THEME } from "@/lib/theme";

export default function EditIssue() {
  const { id } = useLocalSearchParams<{ id: string }>();
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);
  const { t } = useT("issues");
  const { colorScheme } = useColorScheme();
  const detail = useQuery(issueDetailOptions(wsId, id));
  const update = useUpdateIssue(id);

  const [title, setTitle] = useState("");
  const [initialTitle, setInitialTitle] = useState("");
  const [initialDescription, setInitialDescription] = useState("");
  const description = useMentionInput();
  const [seeded, setSeeded] = useState(false);
  // Seed once when data arrives, before committing the form. Background
  // refetches must not overwrite edits already in progress.
  const setDescriptionText = description.setText;

  if (detail.data && !seeded) {
    setTitle(detail.data.title);
    setInitialTitle(detail.data.title);
    const initial = detail.data.description ?? "";
    setDescriptionText(stripChannelMediaMarkers(initial));
    setInitialDescription(initial);
    setSeeded(true);
  }

  const currentDescription = description.serialize();

  const dirty = useMemo(() => {
    if (!detail.data || !seeded) return false;
    return (
      title.trim() !== initialTitle ||
      currentDescription.trim() !==
        stripChannelMediaMarkers(initialDescription).trim()
    );
  }, [detail.data, seeded, title, initialTitle, currentDescription, initialDescription]);

  const canSave =
    seeded && title.trim().length > 0 && dirty && !update.isPending;

  const onCancel = useCallback(() => {
    if (!dirty) {
      router.back();
      return;
    }
    Alert.alert(
      t("form.discard_title"),
      t("form.discard_message_issue"),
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
    // `UpdateIssueRequest.description` is `string | undefined` — server
    // treats empty string as "clear the description", which is what we
    // want when the user wipes the field. Mobile deliberately omits strict
    // text baselines until this screen has a conflict reconciliation flow;
    // otherwise a real 409 would leave the draft in an unrecoverable retry
    // loop. Web/desktop keep baseline protection with their compare UI.
    const patch = buildIssueTextUpdate(title, currentDescription);
    update.mutate(patch, {
      onSuccess: () => router.back(),
      onError: (err) => {
        Alert.alert(
          t("form.save_failed"),
          err instanceof Error ? err.message : t("common:states.error"),
        );
      },
    });
  }, [canSave, title, currentDescription, update, t]);

  const headerLeft = useCallback(
    () => (
      <Pressable onPress={onCancel} className="px-1 py-1">
      <Text className="text-base text-brand-text">{t("common:actions.cancel")}</Text>
      </Pressable>
    ),
    [onCancel, t],
  );

  const headerRight = useCallback(
    () => (
      <Pressable
        onPress={onSave}
        disabled={!canSave}
        className={canSave ? "px-1 py-1" : "px-1 py-1 opacity-40"}
      >
        <Text className="text-base font-semibold text-brand-text">
          {update.isPending ? t("edit.saving") : t("edit.save")}
        </Text>
      </Pressable>
    ),
    [canSave, onSave, update.isPending, t],
  );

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
              <Field label={t("common:fields.title")}>
                <TextInput
                  value={title}
                  onChangeText={setTitle}
                  placeholder={t("new.title_placeholder")}
                  placeholderTextColor={THEME[colorScheme].textPlaceholder}
                  className="rounded-2xl border border-border/60 bg-card px-4 py-3 text-body text-foreground"
                  returnKeyType="next"
                  editable={!update.isPending}
                />
              </Field>

              <Field label={t("common:fields.description")}>
                <DescriptionField
                  description={description}
                  disabled={update.isPending}
                />
              </Field>
            </>
          )}
        </ScrollView>
        {/* Mention suggestion bar floats above the keyboard while the user
            is mid-@. Outside the ScrollView so it doesn't scroll with the
            form body. */}
        <MentionSuggestionBar {...description.suggestionBar} />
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
      <Text className="text-xs uppercase tracking-wider text-muted-foreground">
        {label}
      </Text>
      {children}
    </View>
  );
}
