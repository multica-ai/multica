/**
 * Pure picker body for issue assignee — polymorphic single-select over
 * members + agents + squads, plus an "Unassigned" option. See
 * status-picker-body.tsx for the split rationale.
 *
 * Mirrors web `packages/views/issues/components/pickers/assignee-picker.tsx`
 * (mobile skips frequency-sort; alphabetical instead).
 *
 * Header + search bar are owned by the iOS native nav header registered in
 * `app/(app)/[workspace]/_layout.tsx` (assignee Stack.Screen sets
 * `headerShown: true` + `title`); the route file wires
 * `headerSearchBarOptions.onChangeText` to a local `query` state and passes
 * it in as the `query` prop. Android formSheets do not render that native
 * header or search bar, so this body draws an iOS-like title and a bottom
 * search field.
 */
import { useMemo, useState } from "react";
import {
  FlatList,
  KeyboardAvoidingView,
  Platform,
  Pressable,
  ScrollView,
  TextInput,
  useWindowDimensions,
  View,
} from "react-native";
import { Ionicons } from "@expo/vector-icons";
import { useSafeAreaInsets } from "react-native-safe-area-context";
import { useQuery } from "@tanstack/react-query";
import { useColorScheme } from "nativewind";
import type {
  Agent,
  IssueAssigneeType,
  MemberWithUser,
  Squad,
} from "@multica/core/types";
import { Text } from "@/components/ui/text";
import { ActorAvatar } from "@/components/ui/actor-avatar";
import { memberListOptions } from "@/data/queries/members";
import { agentListOptions } from "@/data/queries/agents";
import { squadListOptions } from "@/data/queries/squads";
import { useWorkspaceStore } from "@/data/workspace-store";
import { useScrollToTopOnChange } from "@/lib/use-scroll-to-top-on-change";
import { THEME } from "@/lib/theme";
import { cn } from "@/lib/utils";
import { isAgentRuntimeBound } from "@/lib/is-agent-runtime-bound";
import { useT } from "@/lib/i18n";
import { MOBILE_PLACEHOLDER_COLOR } from "@/components/ui/input-tokens";

const AVATAR_SIZE = 36;

export type AssigneeValue = {
  type: IssueAssigneeType;
  id: string;
} | null;

interface Props {
  value: AssigneeValue;
  query: string;
  onChange: (next: AssigneeValue) => void;
}

type Row =
  | { kind: "unassigned" }
  | { kind: "member"; member: MemberWithUser }
  | { kind: "agent"; agent: Agent }
  | { kind: "squad"; squad: Squad };

function isRowSelected(value: AssigneeValue, row: Row): boolean {
  if (row.kind === "unassigned") return value === null;
  if (value === null) return false;
  if (row.kind === "member")
    return value.type === "member" && value.id === row.member.user_id;
  if (row.kind === "agent")
    return value.type === "agent" && value.id === row.agent.id;
  return value.type === "squad" && value.id === row.squad.id;
}

export function AssigneePickerBody({ value, query, onChange }: Props) {
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);
  const { t } = useT("issues");
  const { t: tNav } = useT("navigation");
  const insets = useSafeAreaInsets();
  const [androidQuery, setAndroidQuery] = useState("");
  const effectiveQuery = Platform.OS === "android" ? androidQuery : query;
  const { data: members = [] } = useQuery(memberListOptions(wsId));
  const { data: agents = [] } = useQuery(agentListOptions(wsId));
  const { data: squads = [] } = useQuery(squadListOptions(wsId));
  const runnableAgentIds = useMemo(
    () =>
      new Set(
        agents
          .filter((agent) => !agent.archived_at && isAgentRuntimeBound(agent))
          .map((agent) => agent.id),
      ),
    [agents],
  );
  const listRef = useScrollToTopOnChange(effectiveQuery);
  const { colorScheme } = useColorScheme();
  // Tint color for the checkmark accessory. Project uses a monochrome
  // shadcn palette where `primary` is the canonical tint (near-black light /
  // near-white dark); matches Apple HIG's "tintColor" semantics for
  // selection accessories.
  const checkColor =
    colorScheme === "dark" ? THEME.dark.primary : THEME.light.primary;

  const rows = useMemo<Row[]>(() => {
    const q = effectiveQuery.trim().toLowerCase();
    const matchName = (name: string) => !q || name.toLowerCase().includes(q);

    const memberRows: Row[] = [...members]
      .filter((m) => matchName(m.name))
      .sort((a, b) => a.name.localeCompare(b.name))
      .map((m) => ({ kind: "member" as const, member: m }));
    const agentRows: Row[] = [...agents]
      .filter((a) => matchName(a.name))
      .sort((a, b) => a.name.localeCompare(b.name))
      .map((a) => ({ kind: "agent" as const, agent: a }));
    const squadRows: Row[] = [...squads]
      .filter((s) => !s.archived_at && matchName(s.name))
      .sort((a, b) => a.name.localeCompare(b.name))
      .map((s) => ({ kind: "squad" as const, squad: s }));

    if (q) return [...memberRows, ...agentRows, ...squadRows];

    // Pin the currently-selected actor right below Unassigned and remove it
    // from its own section so it doesn't render twice. Apple HIG doesn't
    // require this — it's a product UX choice that speeds up the common
    // "see who's assigned + reassign nearby" path. Skipped when query is
    // active because search-result order should reflect matches, not state.
    const all = [...memberRows, ...agentRows, ...squadRows];
    const selectedRow = all.find((r) => isRowSelected(value, r));
    return [
      { kind: "unassigned" },
      ...(selectedRow ? [selectedRow] : []),
      ...memberRows.filter((r) => !isRowSelected(value, r)),
      ...agentRows.filter((r) => !isRowSelected(value, r)),
      ...squadRows.filter((r) => !isRowSelected(value, r)),
    ];
  }, [members, agents, squads, effectiveQuery, value]);

  const isSelected = (row: Row) => isRowSelected(value, row);

  const select = (row: Row) => {
    if (row.kind === "unassigned") onChange(null);
    else if (row.kind === "member")
      onChange({ type: "member", id: row.member.user_id });
    else if (row.kind === "agent")
      onChange({ type: "agent", id: row.agent.id });
    else onChange({ type: "squad", id: row.squad.id });
  };

  const muted =
    colorScheme === "dark"
      ? THEME.dark.mutedForeground
      : THEME.light.mutedForeground;

  const androidSearch = (
    <View
      className="border-t border-border bg-background px-4 pt-2"
      style={{ paddingBottom: Math.max(insets.bottom, 12) }}
    >
      <View className="h-10 flex-row items-center gap-2 rounded-full bg-secondary px-3">
        <Ionicons name="search" size={18} color={muted} />
        <TextInput
          value={androidQuery}
          onChangeText={setAndroidQuery}
          placeholder={t("picker.search_people")}
          placeholderTextColor={MOBILE_PLACEHOLDER_COLOR}
          autoCapitalize="none"
          autoCorrect={false}
          returnKeyType="search"
          className="flex-1 text-base text-foreground"
          style={{
            fontSize: 16,
            includeFontPadding: false,
            textAlignVertical: "center",
            paddingVertical: 0,
          }}
        />
      </View>
    </View>
  );

  const rowKey = (row: Row) => {
    if (row.kind === "unassigned") return "unassigned";
    if (row.kind === "member") return `m:${row.member.user_id}`;
    if (row.kind === "agent") return `a:${row.agent.id}`;
    return `s:${row.squad.id}`;
  };

  const renderRow = (item: Row) => {
    const needsRuntime =
      (item.kind === "agent" && !isAgentRuntimeBound(item.agent)) ||
      (item.kind === "squad" && !runnableAgentIds.has(item.squad.leader_id));
    return (
      <Pressable
        disabled={needsRuntime}
        onPress={() => select(item)}
        className={cn(
          "flex-row items-center gap-3 px-4 py-3 active:bg-secondary",
          needsRuntime && "opacity-50",
        )}
      >
        {item.kind === "unassigned" ? (
          <View
            className="rounded-full border border-dashed border-muted-foreground/40 items-center justify-center"
            style={{ width: AVATAR_SIZE, height: AVATAR_SIZE }}
          >
            <Text className="text-sm text-muted-foreground">∅</Text>
          </View>
        ) : item.kind === "member" ? (
          <ActorAvatar
            type="member"
            id={item.member.user_id}
            size={AVATAR_SIZE}
          />
        ) : item.kind === "agent" ? (
          <ActorAvatar type="agent" id={item.agent.id} size={AVATAR_SIZE} />
        ) : (
          <ActorAvatar type="squad" id={item.squad.id} size={AVATAR_SIZE} />
        )}
        <Text className="flex-1 min-w-0 text-base text-foreground">
          {item.kind === "unassigned"
            ? t("picker.unassigned")
            : item.kind === "member"
              ? item.member.name
              : item.kind === "agent"
                ? item.agent.name
                : item.squad.name}
        </Text>
        {/* Right-aligned secondary label. Mirrors Apple's
            UITableViewCellStyleValue1 / UIListContentConfiguration.valueCell
            pattern used throughout iOS Settings — type tag in lighter font on
            the same row. Members carry no tag (they're the default actor). */}
        {item.kind === "agent" ? (
          <Text
            className="text-sm text-muted-foreground shrink-0"
            numberOfLines={1}
          >
            {isAgentRuntimeBound(item.agent)
              ? t("picker.agent")
              : t("picker.needs_runtime")}
          </Text>
        ) : item.kind === "squad" ? (
          <Text
            className="text-sm text-muted-foreground shrink-0"
            numberOfLines={1}
          >
            {needsRuntime
              ? t("picker.leader_needs_runtime")
              : t("picker.squad")}
          </Text>
        ) : null}
        {isSelected(item) ? (
          <Ionicons name="checkmark" size={20} color={checkColor} />
        ) : null}
      </Pressable>
    );
  };

  const empty = (
    <View className="px-3 py-8 items-center">
      <Text className="text-sm text-muted-foreground">
        {t("picker.no_matches")}
      </Text>
    </View>
  );

  // FlatList is returned as the route's direct child on iOS so
  // RNSScreenContentWrapper can find it as a direct subview and apply the
  // formSheet header offset. See react-native-screens#3634 — wrapping in a
  // parent <View> hides the list from the native search and the rows render
  // at y=0, overlapping the header. Android formSheets drop that native
  // header and search bar, so Android draws its own title and bottom search
  // inside the same formSheet. Pin the body height: a flex-1 column is
  // measured with an unbounded height, which pushes the search bar off the
  // sheet even though the sheet itself stays at the 0.6 detent.
  const { height: windowHeight } = useWindowDimensions();
  if (Platform.OS === "android") {
    return (
      <KeyboardAvoidingView
        className="bg-background"
        behavior="padding"
        style={{ height: Math.round(windowHeight * 0.58), overflow: "hidden" }}
      >
        <View className="items-center px-4 pb-2 pt-3">
          <Text className="text-base font-semibold text-foreground">
            {tNav("routes.assignee")}
          </Text>
        </View>
        <ScrollView className="flex-1" keyboardShouldPersistTaps="handled">
          {rows.length === 0
            ? empty
            : rows.map((row) => (
                <View key={rowKey(row)}>{renderRow(row)}</View>
              ))}
        </ScrollView>
        {androidSearch}
      </KeyboardAvoidingView>
    );
  }

  return (
    <FlatList
      ref={listRef}
      data={rows}
      className="flex-1"
      keyboardShouldPersistTaps="handled"
      automaticallyAdjustKeyboardInsets
      contentInsetAdjustmentBehavior="automatic"
      keyExtractor={rowKey}
      renderItem={({ item }) => renderRow(item)}
      ListEmptyComponent={empty}
    />
  );
}
