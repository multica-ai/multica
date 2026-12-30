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
 *
 * iOS renders the native inline UIDatePicker. Android's DateTimePicker has no
 * inline calendar and would open a system dialog, so Android draws the same
 * month grid inside the sheet.
 */
import { useState, useImperativeHandle, forwardRef } from "react";
import { Platform, Pressable, View } from "react-native";
import DateTimePicker from "@react-native-community/datetimepicker";
import { Ionicons } from "@expo/vector-icons";
import { toDateOnly, dateOnlyToLocalDate } from "@multica/core/issues/date";
import { Text } from "@/components/ui/text";
import { i18n } from "@/lib/i18n";
import { useColorScheme } from "@/lib/use-color-scheme";
import { THEME } from "@/lib/theme";
import {
  addMonths,
  isSameLocalDay,
  monthGrid,
  monthTitle,
  startOfLocalDay,
  weekdayLabels,
} from "@/lib/month-calendar";
import { cn } from "@/lib/utils";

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
    const [seenValue, setSeenValue] = useState(value);
    if (value !== seenValue) {
      setSeenValue(value);
      setDraft(toLocalDay(value));
    }

    useImperativeHandle(ref, () => ({
      getIso: () => toDateOnly(draft),
    }));

    if (Platform.OS === "android") {
      return <AndroidMonthCalendar value={draft} onChange={setDraft} />;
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

function AndroidMonthCalendar({
  value,
  onChange,
}: {
  value: Date;
  onChange: (next: Date) => void;
}) {
  const locale = i18n.resolvedLanguage ?? i18n.language;
  const { colorScheme } = useColorScheme();
  const theme = THEME[colorScheme];
  const [visibleMonth, setVisibleMonth] = useState(
    () => new Date(value.getFullYear(), value.getMonth(), 1),
  );
  const [seenValue, setSeenValue] = useState(value);
  if (value !== seenValue) {
    setSeenValue(value);
    setVisibleMonth(new Date(value.getFullYear(), value.getMonth(), 1));
  }
  const today = startOfLocalDay(new Date());
  const cells = monthGrid(visibleMonth);
  const weekdays = weekdayLabels(locale);

  return (
    <View className="flex-1 px-4 pt-2 pb-4">
      <View className="flex-row items-center justify-between px-1 pb-3">
        <Text className="text-base font-semibold text-foreground">
          {monthTitle(visibleMonth, locale)}
        </Text>
        <View className="flex-row items-center gap-1">
          <Pressable
            onPress={() => setVisibleMonth((month) => addMonths(month, -1))}
            hitSlop={8}
            className="h-9 w-9 items-center justify-center rounded-full active:bg-secondary"
            accessibilityRole="button"
          >
            <Ionicons name="chevron-back" size={20} color={theme.foreground} />
          </Pressable>
          <Pressable
            onPress={() => setVisibleMonth((month) => addMonths(month, 1))}
            hitSlop={8}
            className="h-9 w-9 items-center justify-center rounded-full active:bg-secondary"
            accessibilityRole="button"
          >
            <Ionicons
              name="chevron-forward"
              size={20}
              color={theme.foreground}
            />
          </Pressable>
        </View>
      </View>

      <View className="flex-row pb-1">
        {weekdays.map((label) => (
          <View key={label} className="flex-1 items-center py-1">
            <Text className="text-xs text-muted-foreground">{label}</Text>
          </View>
        ))}
      </View>

      {Array.from({ length: 6 }, (_, week) => (
        <View key={week} className="flex-row">
          {cells.slice(week * 7, week * 7 + 7).map((cell) => {
            const selected = isSameLocalDay(cell.date, value);
            const isToday = isSameLocalDay(cell.date, today);
            return (
              <Pressable
                key={toDateOnly(cell.date)}
                onPress={() => onChange(startOfLocalDay(cell.date))}
                className="flex-1 items-center py-1.5"
                accessibilityRole="button"
                accessibilityState={{ selected }}
              >
                <View
                  className={cn(
                    "h-9 w-9 items-center justify-center rounded-full",
                    selected && "bg-primary",
                    !selected && isToday && "bg-secondary",
                  )}
                >
                  <Text
                    className={cn(
                      "text-base",
                      selected
                        ? "font-semibold text-primary-foreground"
                        : cell.inMonth
                          ? "text-foreground"
                          : "text-muted-foreground",
                    )}
                  >
                    {cell.date.getDate()}
                  </Text>
                </View>
              </Pressable>
            );
          })}
        </View>
      ))}
    </View>
  );
}
