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
 * iOS renders the native inline UIDatePicker. Android's DateTimePicker only
 * opens a system dialog (`display: "inline"` is iOS-only), so Android draws a
 * month grid inside the sheet and matches the iOS inline calendar look.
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

function monthShortLabels(locale: string): string[] {
  const formatter = new Intl.DateTimeFormat(locale, { month: "short" });
  return Array.from({ length: 12 }, (_, month) =>
    formatter.format(new Date(2026, month, 1)),
  );
}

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
  const accent = theme.brand;
  const [visibleMonth, setVisibleMonth] = useState(
    () => new Date(value.getFullYear(), value.getMonth(), 1),
  );
  const [pickingMonth, setPickingMonth] = useState(false);
  const [seenValue, setSeenValue] = useState(value);
  if (value !== seenValue) {
    setSeenValue(value);
    setVisibleMonth(new Date(value.getFullYear(), value.getMonth(), 1));
    setPickingMonth(false);
  }
  const today = startOfLocalDay(new Date());
  const cells = monthGrid(visibleMonth);
  const weekdays = weekdayLabels(locale).map((label) =>
    locale.toLowerCase().startsWith("en")
      ? label.replace(/\./g, "").toUpperCase()
      : label,
  );
  const months = monthShortLabels(locale);

  const selectDay = (day: Date) => {
    onChange(startOfLocalDay(day));
  };

  return (
    <View className="flex-1 px-3 pt-1 pb-4">
      <View className="flex-row items-center justify-between px-2 pb-2">
        <Pressable
          onPress={() => setPickingMonth((open) => !open)}
          hitSlop={6}
          className="flex-row items-center gap-1 py-1 active:opacity-70"
          accessibilityRole="button"
          accessibilityState={{ expanded: pickingMonth }}
        >
          <Text className="text-[17px] font-semibold text-foreground">
            {monthTitle(visibleMonth, locale)}
          </Text>
          <Ionicons
            name={pickingMonth ? "chevron-down" : "chevron-forward"}
            size={16}
            color={accent}
          />
        </Pressable>
        {pickingMonth ? (
          <View className="flex-row items-center">
            <Pressable
              onPress={() =>
                setVisibleMonth(
                  (month) => new Date(month.getFullYear() - 1, month.getMonth(), 1),
                )
              }
              hitSlop={8}
              className="h-9 w-9 items-center justify-center"
              accessibilityRole="button"
            >
              <Ionicons name="chevron-back" size={20} color={accent} />
            </Pressable>
            <Pressable
              onPress={() =>
                setVisibleMonth(
                  (month) => new Date(month.getFullYear() + 1, month.getMonth(), 1),
                )
              }
              hitSlop={8}
              className="h-9 w-9 items-center justify-center"
              accessibilityRole="button"
            >
              <Ionicons name="chevron-forward" size={20} color={accent} />
            </Pressable>
          </View>
        ) : (
          <View className="flex-row items-center">
            <Pressable
              onPress={() => setVisibleMonth((month) => addMonths(month, -1))}
              hitSlop={8}
              className="h-9 w-9 items-center justify-center"
              accessibilityRole="button"
            >
              <Ionicons name="chevron-back" size={20} color={accent} />
            </Pressable>
            <Pressable
              onPress={() => setVisibleMonth((month) => addMonths(month, 1))}
              hitSlop={8}
              className="h-9 w-9 items-center justify-center"
              accessibilityRole="button"
            >
              <Ionicons name="chevron-forward" size={20} color={accent} />
            </Pressable>
          </View>
        )}
      </View>

      {pickingMonth ? (
        <View className="px-1 pt-2">
          <View className="flex-row flex-wrap">
            {months.map((label, month) => {
              const selected = month === visibleMonth.getMonth();
              return (
                <Pressable
                  key={label + month}
                  onPress={() => {
                    setVisibleMonth(
                      new Date(visibleMonth.getFullYear(), month, 1),
                    );
                    setPickingMonth(false);
                  }}
                  className="w-1/3 items-center py-3"
                  accessibilityRole="button"
                  accessibilityState={{ selected }}
                >
                  <View
                    className={cn(
                      "min-w-16 items-center rounded-full px-3 py-1.5",
                      selected && "bg-secondary",
                    )}
                  >
                    <Text
                      className="text-base"
                      style={{ color: selected ? accent : theme.foreground }}
                    >
                      {label}
                    </Text>
                  </View>
                </Pressable>
              );
            })}
          </View>
        </View>
      ) : (
        <>
          <View className="flex-row pb-1">
            {weekdays.map((label) => (
              <View key={label} className="flex-1 items-center py-1">
                <Text className="text-[13px] font-medium text-muted-foreground">
                  {label}
                </Text>
              </View>
            ))}
          </View>

          {Array.from({ length: 6 }, (_, week) => (
            <View key={week} className="flex-row">
              {cells.slice(week * 7, week * 7 + 7).map((cell) => {
                const selected = isSameLocalDay(cell.date, value);
                const isToday = isSameLocalDay(cell.date, today);
                if (!cell.inMonth) {
                  return (
                    <View
                      key={toDateOnly(cell.date)}
                      className="h-12 flex-1 items-center py-1"
                    />
                  );
                }
                return (
                  <Pressable
                    key={toDateOnly(cell.date)}
                    onPress={() => selectDay(cell.date)}
                    className="flex-1 items-center py-1"
                    accessibilityRole="button"
                    accessibilityState={{ selected }}
                  >
                    <View
                      className="h-10 w-10 items-center justify-center rounded-full"
                      style={selected ? { backgroundColor: accent } : undefined}
                    >
                      <Text
                        className={cn(
                          "text-[20px]",
                          selected ? "font-semibold" : "font-normal",
                        )}
                        style={{
                          color: selected
                            ? theme.brandForeground
                            : isToday
                              ? accent
                              : theme.foreground,
                        }}
                      >
                        {cell.date.getDate()}
                      </Text>
                    </View>
                  </Pressable>
                );
              })}
            </View>
          ))}
        </>
      )}
    </View>
  );
}
