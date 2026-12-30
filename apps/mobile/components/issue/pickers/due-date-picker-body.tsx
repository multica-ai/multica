/**
 * Pure picker body for due-date. Wraps the native date picker. The caller
 * (a formSheet route) renders the Done / Clear actions in its own header
 * area — this body only handles the picker + local draft state.
 *
 * due_date is a calendar day (date-only "YYYY-MM-DD", no time/timezone — see
 * @multica/core/issues/date and GH #3618). Mirrors web's
 * packages/views/issues/components/pickers/due-date-picker.tsx: read the stored
 * day into a local-midnight Date for the picker, write back the picked local
 * day as a date-only string.
 */
import { useState, useEffect, useImperativeHandle, forwardRef } from "react";
import { Platform, Pressable, View } from "react-native";
import DateTimePicker, {
  type DateTimePickerEvent,
} from "@react-native-community/datetimepicker";
import { Ionicons } from "@expo/vector-icons";
import { toDateOnly, dateOnlyToLocalDate } from "@multica/core/issues/date";
import { Text } from "@/components/ui/text";
import { i18n, useT } from "@/lib/i18n";
import { useColorScheme } from "@/lib/use-color-scheme";
import { THEME } from "@/lib/theme";

interface Props {
  value: string | null;
}

export interface DueDatePickerBodyHandle {
  /** Returns the currently-displayed day as a date-only "YYYY-MM-DD" string. */
  getIso: () => string;
}

function toLocalDay(value: string | null): Date {
  return dateOnlyToLocalDate(value) ?? new Date();
}

export const DueDatePickerBody = forwardRef<DueDatePickerBodyHandle, Props>(
  function DueDatePickerBody({ value }, ref) {
    const [draft, setDraft] = useState<Date>(() => toLocalDay(value));
    const [androidDialogOpen, setAndroidDialogOpen] = useState(
      Platform.OS === "android",
    );
    const { colorScheme } = useColorScheme();
    const { t } = useT("common");

    useEffect(() => {
      setDraft(toLocalDay(value));
    }, [value]);

    useImperativeHandle(ref, () => ({
      getIso: () => toDateOnly(draft),
    }));

    const onAndroidChange = (
      event: DateTimePickerEvent,
      selected?: Date,
    ) => {
      // Android renders DateTimePicker as an imperative modal dialog; unmount it
      // immediately after dismiss/set so subsequent re-renders don't re-open it.
      setAndroidDialogOpen(false);
      if (event.type === "set" && selected) {
        setDraft(selected);
      }
    };

    if (Platform.OS === "android") {
      return (
        <View className="flex-1 px-4 pt-4 gap-3">
          <Pressable
            onPress={() => setAndroidDialogOpen(true)}
            className="flex-row items-center justify-between rounded-xl border border-border bg-card px-4 py-3.5 active:bg-secondary"
          >
            <View className="gap-0.5">
              <Text className="text-xs text-muted-foreground">
                {t("fields.due_date")}
              </Text>
              <Text className="text-base font-medium text-foreground">
                {toDateOnly(draft)}
              </Text>
            </View>
            <Ionicons
              name="calendar-outline"
              size={20}
              color={THEME[colorScheme].mutedForeground}
            />
          </Pressable>
          {androidDialogOpen ? (
            <DateTimePicker
              value={draft}
              mode="date"
              display="calendar"
              onChange={onAndroidChange}
            />
          ) : null}
        </View>
      );
    }

    return (
      <View className="flex-1 items-center pt-2">
        <DateTimePicker
          value={draft}
          mode="date"
          display="inline"
          locale={i18n.resolvedLanguage ?? i18n.language}
          onChange={(_event, selected) => {
            if (selected) setDraft(selected);
          }}
        />
      </View>
    );
  },
);
