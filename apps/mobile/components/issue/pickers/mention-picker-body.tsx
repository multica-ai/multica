/**
 * Pure picker body for the comment composer's @mention chips.
 *
 * Mirrors `LabelPickerBody`: multi-select with tap-to-toggle, sheet stays
 * open across toggles, user dismisses via grabber drag-down or Back. The
 * composer's chip row reflects the store live (sheet is presented over
 * the composer; the row is partly visible behind the sheet).
 *
 * Sections (alphabetical within each):
 *   1. `@all` (pinned top, filtered by query)
 *   2. People
 *   3. Agents
 *   4. Squads (archived hidden)
 *   5. Issues (server-side `api.searchIssues`, debounced 200ms; empty
 *      query → no issues section, matching web's mention-suggestion.tsx)
 *
 * Mobile is the iOS-native equivalent of shadcn's `CommandDialog` — search
 * input from the native UISearchController (registered by the parent
 * route via `useNativeSearchBar`), groups via uppercase section labels,
 * empty state inline. Android formSheets do not render that native search
 * bar, so this body draws its own search field in the list header.
 */
import { useEffect, useMemo, useState } from "react";
import { FlatList, Platform, Pressable, View } from "react-native";
import { useQuery } from "@tanstack/react-query";
import { Ionicons } from "@expo/vector-icons";
import { TextField } from "@/components/ui/text-field";
import { useColorScheme } from "nativewind";
import type {
  Agent,
  Issue,
  MemberWithUser,
  Squad,
} from "@multica/core/types";
import { Text } from "@/components/ui/text";
import { ActorAvatar } from "@/components/ui/actor-avatar";
import { StatusIcon } from "@/components/ui/status-icon";
import { issueColumnCategory } from "@/lib/issue-status";
import { useIssueStatuses } from "@/lib/use-issue-statuses";
import { memberListOptions } from "@/data/queries/members";
import { agentListOptions } from "@/data/queries/agents";
import { squadListOptions } from "@/data/queries/squads";
import { api } from "@/data/api";
import { useWorkspaceStore } from "@/data/workspace-store";
import {
  useMentionDraftStore,
  type MentionChipDraft,
  type MentionTargetType,
} from "@/data/stores/mention-draft-store";
import { useScrollToTopOnChange } from "@/lib/use-scroll-to-top-on-change";
import { THEME } from "@/lib/theme";
import { TABULAR_NUMS } from "@/lib/typography";
import { isAgentRuntimeBound } from "@/lib/is-agent-runtime-bound";
import { commentMentionCandidates } from "@/lib/comment-mention-candidates";
import { useIsGuest } from "@/lib/use-is-guest";
import { cn } from "@/lib/utils";
import { useT } from "@/lib/i18n";

const AVATAR_SIZE = 36;

type Row =
  | { kind: "section"; label: string }
  | { kind: "all" }
  | { kind: "member"; member: MemberWithUser }
  | { kind: "agent"; agent: Agent }
  | { kind: "squad"; squad: Squad }
  | { kind: "issue"; issue: Issue };

interface Props {
  query: string;
  /** "comment" (default) renders @all + People + Agents + Squads + Issues.
   *  "chat" hides the people-style sections (member / agent / squad /
   *  @all) because chat is user ↔ single agent — mentioning a person
   *  there generates unintended notifications. Only Issues remain useful
   *  in chat as "reference this ticket for context". */
  mode?: "comment" | "chat";
}

export function MentionPickerBody({ query, mode = "comment" }: Props) {
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);
  const { t } = useT("issues");
  const [androidQuery, setAndroidQuery] = useState("");
  const effectiveQuery = Platform.OS === "android" ? androidQuery : query;
  const searchPlaceholder =
    mode === "chat"
      ? t("picker.reference_issue")
      : t("picker.search_people_issues");
  // Rows are icon-only here too — colour is what names a custom status.
  const catalog = useIssueStatuses();
  // A guest (MUL-9420) mentions people only, so it skips the agent and squad
  // lists the server would refuse it anyway.
  const guest = useIsGuest();
  const { data: members = [] } = useQuery(memberListOptions(wsId));
  const { data: agents = [] } = useQuery({
    ...agentListOptions(wsId),
    enabled: !!wsId && !guest,
  });
  const { data: squads = [] } = useQuery({
    ...squadListOptions(wsId),
    enabled: !!wsId && !guest,
  });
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
  const checkColor =
    colorScheme === "dark" ? THEME.dark.primary : THEME.light.primary;

  const selected = useMentionDraftStore((s) => s.mentions);
  const toggle = useMentionDraftStore((s) => s.toggle);

  // Server-side issue search (mirrors web's mention-suggestion.tsx). Empty
  // query → no fetch + no issues section. Debounced 200ms; in-flight
  // cancelled on every keystroke via AbortController.
  const [searchResult, setSearchResult] = useState<{ query: string; issues: Issue[] }>({
    query: "",
    issues: [],
  });
  const issueResults = useMemo(
    () => searchResult.query === effectiveQuery.trim() ? searchResult.issues : [],
    [searchResult, effectiveQuery],
  );
  useEffect(() => {
    const trimmed = effectiveQuery.trim();
    if (!trimmed) return;
    const ac = new AbortController();
    const timer = setTimeout(() => {
      void api
        .searchIssues(
          // An issue is mentioned by its key or title, and rows do not show
          // comment matches, so missing them needs no notice.
          { q: trimmed, limit: 8, include_closed: false, allow_partial: true },
          { signal: ac.signal },
        )
        .then((res) => {
          if (!ac.signal.aborted) setSearchResult({ query: trimmed, issues: res.issues });
        })
        .catch(() => {
          if (!ac.signal.aborted) setSearchResult({ query: trimmed, issues: [] });
        });
    }, 200);
    return () => {
      ac.abort();
      clearTimeout(timer);
    };
  }, [effectiveQuery]);

  const isSelectedKey = (type: MentionTargetType, id: string) =>
    selected.some((m) => m.type === type && m.id === id);

  const isSelected = (row: Row): boolean => {
    if (row.kind === "section") return false;
    if (row.kind === "all") return isSelectedKey("all", "all");
    if (row.kind === "member")
      return isSelectedKey("member", row.member.user_id);
    if (row.kind === "agent") return isSelectedKey("agent", row.agent.id);
    if (row.kind === "squad") return isSelectedKey("squad", row.squad.id);
    return isSelectedKey("issue", row.issue.id);
  };

  const rows = useMemo<Row[]>(() => {
    const out: Row[] = [];

    // People-style sections only render in comment mode. Chat is single-
    // agent; @张三 / @squad / @all there are noise + notify the wrong
    // people. The Issues section IS useful in chat ("reference ticket
    // for context"), so it stays for both modes.
    if (mode === "comment") {
      const candidates = commentMentionCandidates({
        query: effectiveQuery,
        members,
        agents,
        squads,
        guest,
      });
      if (candidates.all) {
        out.push({ kind: "all" });
      }
      if (candidates.members.length > 0) {
        out.push(
          { kind: "section", label: t("picker.people") },
          ...candidates.members.map((m): Row => ({ kind: "member", member: m })),
        );
      }
      if (candidates.agents.length > 0) {
        out.push(
          { kind: "section", label: t("picker.agents") },
          ...candidates.agents.map((a): Row => ({ kind: "agent", agent: a })),
        );
      }
      if (candidates.squads.length > 0) {
        out.push(
          { kind: "section", label: t("picker.squads") },
          ...candidates.squads.map((s): Row => ({ kind: "squad", squad: s })),
        );
      }
    }

    if (issueResults.length > 0) {
      out.push({ kind: "section", label: t("picker.issues") });
      for (const i of issueResults) {
        out.push({ kind: "issue", issue: i });
      }
    }
    return out;
  }, [mode, members, agents, squads, guest, issueResults, effectiveQuery, t]);

  const pick = (row: Row) => {
    let chip: MentionChipDraft | null = null;
    if (row.kind === "all") chip = { type: "all", id: "all", name: "all" };
    else if (row.kind === "member")
      chip = {
        type: "member",
        id: row.member.user_id,
        name: row.member.name,
      };
    else if (row.kind === "agent")
      chip = { type: "agent", id: row.agent.id, name: row.agent.name };
    else if (row.kind === "squad")
      chip = { type: "squad", id: row.squad.id, name: row.squad.name };
    else if (row.kind === "issue")
      chip = {
        type: "issue",
        id: row.issue.id,
        name: row.issue.identifier,
      };
    if (chip) toggle(chip);
  };

  // FlatList returned as the route's direct child so RNSScreenContentWrapper
  // can find it as a direct subview and apply the iOS formSheet header
  // offset. See react-native-screens#3634. Android formSheets also drop
  // sibling chrome around that list, so the search field lives in
  // ListHeaderComponent.
  const androidSearch =
    Platform.OS === "android" ? (
      <View className="border-b border-border px-4 pb-3 pt-2">
        <View className="flex-row items-center gap-2">
          <Ionicons
            name="search"
            size={18}
            color={
              colorScheme === "dark"
                ? THEME.dark.mutedForeground
                : THEME.light.mutedForeground
            }
          />
          <TextField
            value={androidQuery}
            onChangeText={setAndroidQuery}
            placeholder={searchPlaceholder}
            autoCapitalize="none"
            autoCorrect={false}
            autoFocus
            returnKeyType="search"
            className="flex-1"
          />
        </View>
      </View>
    ) : null;

  return (
    <FlatList
      ref={listRef}
      data={rows}
      className="flex-1"
      keyboardShouldPersistTaps="handled"
      automaticallyAdjustKeyboardInsets
      contentInsetAdjustmentBehavior="automatic"
      ListHeaderComponent={androidSearch}
      keyExtractor={(row, idx) => {
        if (row.kind === "section") return `section:${row.label}:${idx}`;
        if (row.kind === "all") return "all";
        if (row.kind === "member") return `m:${row.member.user_id}`;
        if (row.kind === "agent") return `a:${row.agent.id}`;
        if (row.kind === "squad") return `s:${row.squad.id}`;
        return `i:${row.issue.id}`;
      }}
      renderItem={({ item }) => {
        if (item.kind === "section") {
          return (
            <View className="px-4 pt-4 pb-1">
              <Text className="text-[11px] font-medium uppercase tracking-wide text-muted-foreground">
                {item.label}
              </Text>
            </View>
          );
        }
        const needsRuntime =
          (item.kind === "agent" && !isAgentRuntimeBound(item.agent)) ||
          (item.kind === "squad" &&
            !runnableAgentIds.has(item.squad.leader_id));
        return (
          <Pressable
            disabled={needsRuntime}
            onPress={() => pick(item)}
            className={cn(
              "flex-row items-center gap-3 px-4 py-3 active:bg-secondary",
              needsRuntime && "opacity-50",
            )}
          >
            {item.kind === "all" ? (
              <View
                className="rounded-full bg-primary/10 items-center justify-center"
                style={{ width: AVATAR_SIZE, height: AVATAR_SIZE }}
              >
                <Ionicons name="people" size={20} color={checkColor} />
              </View>
            ) : item.kind === "member" ? (
              <ActorAvatar
                type="member"
                id={item.member.user_id}
                size={AVATAR_SIZE}
              />
            ) : item.kind === "agent" ? (
              <ActorAvatar type="agent" id={item.agent.id} size={AVATAR_SIZE} />
            ) : item.kind === "squad" ? (
              <ActorAvatar type="squad" id={item.squad.id} size={AVATAR_SIZE} />
            ) : (
              <View
                className="items-center justify-center"
                style={{ width: AVATAR_SIZE, height: AVATAR_SIZE }}
              >
                <StatusIcon
                  status={item.issue.status}
                  category={issueColumnCategory(item.issue)}
                  icon={catalog.iconOf(item.issue.status)} color={catalog.colorOf(item.issue.status)}
                  size={22}
                />
              </View>
            )}
            {item.kind === "issue" ? (
              <View className="flex-1 min-w-0 flex-row items-center gap-2">
                <Text
                  className="text-sm font-medium text-muted-foreground shrink-0"
                  numberOfLines={1}
                  style={TABULAR_NUMS}
                >
                  {item.issue.identifier}
                </Text>
                <Text
                  className="flex-1 min-w-0 text-base text-foreground"
                  numberOfLines={1}
                >
                  {item.issue.title}
                </Text>
              </View>
            ) : (
              <Text className="flex-1 min-w-0 text-base text-foreground">
                {item.kind === "all"
                  ? t("picker.everyone")
                  : item.kind === "member"
                    ? item.member.name
                    : item.kind === "agent"
                      ? item.agent.name
                      : item.squad.name}
              </Text>
            )}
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
      }}
      ListEmptyComponent={
        <View className="px-3 py-8 items-center">
          <Text className="text-sm text-muted-foreground">
            {t("picker.no_matches")}
          </Text>
        </View>
      }
    />
  );
}
