/**
 * Due-date picker route for an existing issue.
 *
 * Diverges from the other single-select pickers because the native
 * UIDatePicker needs a confirmation step — the user spins to a date but
 * doesn't auto-commit on every onChange. Done / Clear buttons live in a
 * mini header row inside the route body (the parent Stack hides its own
 * header per the formSheet config), and on submit we fire the mutation +
 * router.back().
 */
import { useRef } from "react";
import { Pressable, View } from "react-native";
import { useLocalSearchParams, router } from "expo-router";
import { useQuery } from "@tanstack/react-query";
import { Text } from "@/components/ui/text";
import {
  DueDatePickerBody,
  type DueDatePickerBodyHandle,
} from "@/components/issue/pickers/due-date-picker-body";
import { issueDetailOptions } from "@/data/queries/issues";
import { useUpdateIssue } from "@/data/mutations/issues";
import { useWorkspaceStore } from "@/data/workspace-store";
import { useT } from "@/lib/i18n";

export default function IssueDueDatePickerRoute() {
  const { id } = useLocalSearchParams<{ id: string }>();
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);
  const { data: issue } = useQuery(issueDetailOptions(wsId, id));
  const updateIssue = useUpdateIssue(id);
  const ref = useRef<DueDatePickerBodyHandle>(null);

  const value = issue?.due_date ?? null;

  return (
    <View className="flex-1">
      <DueDateHeader
        hasValue={!!value}
        onDone={() => {
          const iso = ref.current?.getIso();
          if (iso) updateIssue.mutate({ due_date: iso });
          router.back();
        }}
        onClear={() => {
          updateIssue.mutate({ due_date: null });
          router.back();
        }}
      />
      <DueDatePickerBody ref={ref} value={value} />
    </View>
  );
}

function DueDateHeader({
  hasValue,
  onDone,
  onClear,
}: {
  hasValue: boolean;
  onDone: () => void;
  onClear: () => void;
}) {
  const { t } = useT("issues");
  return (
    <View className="flex-row items-center justify-between gap-2 px-4 pt-4 pb-2">
      <Text
        className="flex-1 min-w-0 text-base font-semibold text-foreground"
        numberOfLines={1}
      >
        {t("common:fields.due_date")}
      </Text>
      <View className="flex-row items-center gap-1 shrink-0">
        {hasValue ? (
          <Pressable
            onPress={onClear}
            hitSlop={6}
            className="shrink-0 px-2 py-1 rounded-md active:bg-secondary"
          >
            <Text className="text-sm text-destructive" numberOfLines={1}>
              {t("picker.clear")}
            </Text>
          </Pressable>
        ) : null}
        <Pressable
          onPress={onDone}
          hitSlop={6}
          className="shrink-0 px-2 py-1 rounded-md active:bg-secondary"
        >
          <Text className="text-sm font-medium text-primary" numberOfLines={1}>
            {t("common:actions.done")}
          </Text>
        </Pressable>
      </View>
    </View>
  );
}
