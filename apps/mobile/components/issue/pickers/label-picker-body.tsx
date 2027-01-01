/**
 * Pure picker body for issue labels — multi-select with toggle-on-tap.
 * Mirrors the assignee picker shape (native nav header + UISearchController
 * registered in `_layout.tsx`; `query` flows in as a prop via
 * `useNativeSearchBar`) with two key differences:
 *
 *   1. Multi-select: tap toggles attach/detach and does NOT close the
 *      sheet. The user dismisses via grabber drag-down or Back.
 *   2. Inline create: when the query has no exact match, the top row
 *      becomes a "Create '<query>'" affordance — taps create-and-attach
 *      in one motion.
 *
 * Mirrors `packages/views/issues/components/pickers/label-picker.tsx` for
 * the createAndAttach + pickInlineColor logic.
 */
import { groupIssueLabels } from "@multica/core/labels/key";
import { useMemo } from "react";
import { FlatList, Pressable, View } from "react-native";
import { useQuery } from "@tanstack/react-query";
import { Ionicons } from "@expo/vector-icons";
import { useColorScheme } from "nativewind";
import type { Label } from "@multica/core/types";
import { Text } from "@/components/ui/text";
import { labelListOptions } from "@/data/queries/labels";
import { useWorkspaceStore } from "@/data/workspace-store";
import { useScrollToTopOnChange } from "@/lib/use-scroll-to-top-on-change";
import { pickInlineColor } from "@/lib/inline-color";
import { THEME } from "@/lib/theme";
import { useT } from "@/lib/i18n";

type Row =
  | { kind: "key"; name: string }
  | { kind: "create"; name: string }
  | { kind: "label"; label: Label };

interface Props {
  attached: Label[];
  query: string;
  onAttach: (label: Label) => void;
  onDetach: (labelId: string) => void;
  /** Create-and-attach in one motion. `query` is the entered text. */
  onCreate: (name: string, color: string) => void;
}

export function LabelPickerBody({
  attached,
  query,
  onAttach,
  onDetach,
  onCreate,
}: Props) {
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);
  const { t } = useT("issues");
  const { data: labels = [] } = useQuery(labelListOptions(wsId));
  const listRef = useScrollToTopOnChange(query);
  const { colorScheme } = useColorScheme();
  const checkColor =
    colorScheme === "dark" ? THEME.dark.primary : THEME.light.primary;

  const attachedIds = useMemo(
    () => new Set(attached.map((l) => l.id)),
    [attached],
  );

  const rows = useMemo<Row[]>(() => {
    const q = query.trim();
    const qLower = q.toLowerCase();

    const sorted = [...labels].sort((a, b) =>
      a.name.localeCompare(b.name),
    );
    const filtered = qLower
      ? sorted.filter((l) => l.name.toLowerCase().includes(qLower))
      : sorted;
    const exactMatch = sorted.some(
      (l) => l.name.toLowerCase() === qLower,
    );

    // Pin selected plain labels without splitting a key across sections.
    if (!q) filtered.sort((a, b) => Number(attachedIds.has(b.id)) - Number(attachedIds.has(a.id)));
    const result: Row[] = [];
    if (q && !exactMatch) result.push({ kind: "create", name: q });
    for (const [key, group] of groupIssueLabels(filtered)) {
      if (key) result.push({ kind: "key", name: key });
      for (const label of group) result.push({ kind: "label", label });
    }
    return result;
  }, [labels, query, attachedIds]);

  const onToggle = (label: Label) => {
    if (attachedIds.has(label.id)) onDetach(label.id);
    else onAttach(label);
  };

  return (
    <FlatList
      ref={listRef}
      data={rows}
      className="flex-1"
      keyboardShouldPersistTaps="handled"
      automaticallyAdjustKeyboardInsets
      contentInsetAdjustmentBehavior="automatic"
      keyExtractor={(row) =>
        row.kind === "label" ? `l:${row.label.id}` : `${row.kind}:${row.name}`
      }
      renderItem={({ item }) =>
        item.kind === "key" ? (
          <Text className="px-4 pt-3 pb-1 text-sm font-medium text-muted-foreground">{item.name}</Text>
        ) : item.kind === "create" ? (
          <Pressable
            onPress={() => onCreate(item.name, pickInlineColor(item.name))}
            className="flex-row items-center gap-3 px-4 py-3 active:bg-secondary"
          >
            <View
              className="size-3 rounded-full"
              style={{ backgroundColor: pickInlineColor(item.name) }}
            />
            <Text className="flex-1 text-base text-foreground">
              {t("picker.create_label", { name: item.name })}
            </Text>
            <Ionicons name="add" size={20} color={checkColor} />
          </Pressable>
        ) : (
          <Pressable
            onPress={() => onToggle(item.label)}
            className="flex-row items-center gap-3 px-4 py-3 active:bg-secondary"
          >
            <View
              className="size-3 rounded-full"
              style={{ backgroundColor: item.label.color }}
            />
            <Text
              className="flex-1 text-base text-foreground"
              numberOfLines={1}
            >
              {item.label.name}
            </Text>
            {attachedIds.has(item.label.id) ? (
              <Ionicons name="checkmark" size={20} color={checkColor} />
            ) : null}
          </Pressable>
        )
      }
      ListEmptyComponent={
        <View className="px-3 py-8 items-center">
          <Text className="text-sm text-muted-foreground text-center">
            {query
              ? t("picker.no_matches")
              : t("picker.no_labels")}
          </Text>
        </View>
      }
    />
  );
}
