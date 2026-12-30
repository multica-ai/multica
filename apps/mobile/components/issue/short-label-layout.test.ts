// @vitest-environment node
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";
import type { Agent, ChatSession, InboxItem, Issue, Project } from "@multica/core/types";
import { TABULAR_NUMS } from "@/lib/typography";
import { Header } from "@/components/ui/header";
import { buttonVariants } from "@/components/ui/button";
import { IssueRow } from "@/components/issue/issue-row";
import { StatusSectionHeader } from "@/components/issue/status-section-header";
import { AttributeChip } from "@/components/issue/attribute-chip";
import { ChatTitleButton } from "@/components/chat/chat-title-button";
import { InboxDetailLabel } from "@/components/inbox/detail-label";
import { ProjectRow } from "@/components/project/project-row";
import { ProjectPropertiesSection } from "@/components/project/project-properties-section";
import { AssigneePickerBody } from "@/components/issue/pickers/assignee-picker-body";
import { MentionPickerBody } from "@/components/issue/pickers/mention-picker-body";
import { RootErrorBoundary } from "@/components/root-error-boundary";
import { WorkspaceErrorBoundary } from "@/components/workspace-error-boundary";

vi.mock("react", async (importOriginal) => ({
  ...(await importOriginal<typeof import("react")>()),
  useMemo: (fn: () => unknown) => fn(),
  useState: <T,>(initial: T | (() => T)) => [
    typeof initial === "function" ? (initial as () => T)() : initial,
    vi.fn(),
  ],
  useEffect: vi.fn(),
}));
vi.mock("react-native", () => ({
  FlatList: "FlatList",
  KeyboardAvoidingView: "KeyboardAvoidingView",
  Platform: { OS: "ios", select: (obj: Record<string, unknown>) => obj.ios ?? obj.default },
  Pressable: "Pressable",
  ScrollView: "ScrollView",
  Text: "Text",
  TextInput: "TextInput",
  useWindowDimensions: () => ({ width: 390, height: 844 }),
  View: "View",
}));
vi.mock("react-native-safe-area-context", () => ({
  SafeAreaView: "SafeAreaView",
  useSafeAreaInsets: () => ({ top: 0, right: 0, bottom: 0, left: 0 }),
}));
vi.mock("expo-router", () => ({
  router: { replace: vi.fn() },
  useLocalSearchParams: () => ({ workspace: "dev" }),
}));
vi.mock("nativewind", () => ({
  useColorScheme: () => ({ colorScheme: "light" as const }),
}));
vi.mock("@tanstack/react-query", () => ({
  useQuery: (opts: { queryKey?: unknown[] }) => {
    const key = JSON.stringify(opts?.queryKey ?? []);
    if (key.includes("members")) {
      return { data: [{ user_id: "u1", name: "Very Long Teammate Name Without Truncation" }] };
    }
    if (key.includes("agents")) {
      return {
        data: [{ id: "a1", name: "Very Long Autonomous Agent Name", runtime_id: null, archived_at: null }],
      };
    }
    if (key.includes("squads")) {
      return {
        data: [{ id: "s1", name: "Very Long Engineering Squad Name", leader_id: "a1", archived_at: null }],
      };
    }
    return { data: [] };
  },
}));
vi.mock("@/data/queries/members", () => ({
  memberListOptions: () => ({ queryKey: ["members"] }),
}));
vi.mock("@/data/queries/agents", () => ({
  agentListOptions: () => ({ queryKey: ["agents"] }),
}));
vi.mock("@/data/queries/squads", () => ({
  squadListOptions: () => ({ queryKey: ["squads"] }),
}));
vi.mock("@/data/workspace-store", () => ({
  useWorkspaceStore: (selector: (s: { currentWorkspaceId: string }) => unknown) =>
    selector({ currentWorkspaceId: "ws-1" }),
}));
vi.mock("@/data/stores/mention-draft-store", () => ({
  useMentionDraftStore: (selector: (s: { mentions: unknown[]; toggle: () => void }) => unknown) =>
    selector({ mentions: [], toggle: () => {} }),
}));
vi.mock("@/data/api", () => ({ api: { searchIssues: vi.fn() } }));
vi.mock("@/lib/use-scroll-to-top-on-change", () => ({
  useScrollToTopOnChange: () => ({ current: null }),
}));
vi.mock("@/lib/use-is-guest", () => ({ useIsGuest: () => false }));
vi.mock("@expo/vector-icons", () => ({ Ionicons: "Ionicons" }));
vi.mock("@/components/ui/text", () => ({
  Text: "Text",
  TextClassContext: { Provider: "TextClassContext.Provider" },
}));
vi.mock("@/components/ui/actor-avatar", () => ({ ActorAvatar: "ActorAvatar" }));
vi.mock("@/components/ui/priority-icon", () => ({ PriorityIcon: "PriorityIcon" }));
vi.mock("@/components/ui/status-icon", () => ({ StatusIcon: "StatusIcon" }));
vi.mock("@/components/ui/project-icon", () => ({ ProjectIcon: "ProjectIcon" }));
vi.mock("@/components/ui/project-status-icon", () => ({ ProjectStatusIcon: "ProjectStatusIcon" }));
vi.mock("@/components/ui/project-priority-icon", () => ({ ProjectPriorityIcon: "ProjectPriorityIcon" }));
vi.mock("@/components/issue/custom-status-chip", () => ({ CustomStatusChip: "CustomStatusChip" }));
vi.mock("@/data/use-actor-name", () => ({
  useActorLookup: () => ({ getName: () => "Very Long Collaborator Name" }),
}));
vi.mock("@/lib/use-issue-statuses", () => ({
  useIssueStatuses: () => ({
    statuses: [],
    categoryOf: () => "started" as const,
    colorOf: () => null,
    iconOf: () => null,
    labelOf: () => "Awaiting External Security Sign-Off",
    entryOf: () => undefined,
  }),
}));
vi.mock("@/lib/use-color-scheme", () => ({
  useColorScheme: () => ({ colorScheme: "light" as const }),
}));
vi.mock("@/lib/theme", () => ({
  THEME: { light: { mutedForeground: "#666" }, dark: { mutedForeground: "#aaa" } },
}));
vi.mock("@/lib/i18n", () => ({
  i18n: { resolvedLanguage: "en", language: "en", t: (key: string) => key },
  useT: () => ({ t: (key: string) => key }),
}));
vi.mock("@/lib/project-status", () => ({
  projectStatusLabel: () => "In Progress",
  projectPriorityLabel: () => "No priority",
}));
vi.mock("@/lib/time-ago", () => ({
  timeAgo: () => "12m ago",
}));
vi.mock("@/lib/chat-session-title", () => ({
  chatSessionDisplayTitle: (title?: string | null) =>
    title ?? "Very Long Chat Session Title That Would Overflow Header",
}));

interface AnyElement {
  type: unknown;
  props: Record<string, unknown>;
}

function collectElements(node: unknown, out: AnyElement[] = []): AnyElement[] {
  if (!node || typeof node !== "object") return out;
  if (Array.isArray(node)) {
    for (const child of node) collectElements(child, out);
    return out;
  }
  const el = node as AnyElement;
  if ("type" in el && "props" in el) {
    out.push(el);
    collectElements(el.props.children, out);
    // Also inspect ReactNode props used in slot-based components (Header, Row).
    for (const key of ["left", "right", "center", "icon"]) {
      if (el.props[key]) collectElements(el.props[key], out);
    }
  }
  return out;
}

function textElements(root: unknown): AnyElement[] {
  return collectElements(root).filter((el) => el.type === "Text");
}

function classTokens(el: AnyElement): string[] {
  const cls = typeof el.props.className === "string" ? el.props.className : "";
  return cls.split(/\s+/).filter(Boolean);
}

describe("mobile short-label layout invariants (headless prop checks)", () => {
  it("uses min-h-* instead of fixed h-* on text buttons so Dynamic Type never clips", () => {
    for (const size of ["default", "sm", "lg"] as const) {
      const classes = buttonVariants({ size }).split(/\s+/);
      expect(classes.some((c) => c.startsWith("min-h-"))).toBe(true);
      expect(classes.some((c) => /^h-\d+$/.test(c))).toBe(false);
    }
  });

  it("Header keeps 48pt default height (no extra py-1) and protects side slots", () => {
    const tree = Header({
      title: "Inbox",
      subtitle: "Secondary",
      right: "RightSlot" as unknown as ReactElement,
    });
    const views = collectElements(tree).filter((el) => el.type === "View");
    const row = views[0];
    expect(classTokens(row)).toContain("min-h-12");
    expect(classTokens(row)).not.toContain("h-12");
    expect(classTokens(row)).not.toContain("py-1");
    const center = views[1];
    expect(classTokens(center)).toContain("min-w-0");
    const right = views[2];
    expect(classTokens(right)).toContain("shrink-0");
  });

  it("IssueRow keeps long identifiers single-line with min-w-16 and tabular-nums", () => {
    const issue = {
      id: "issue-1",
      identifier: "MUL-12479",
      title: "Long issue title",
      status: "in_progress",
      priority: "high",
      assignee_type: null,
      assignee_id: null,
    } as unknown as Issue;

    const tree = IssueRow({ issue, onPress: () => {} });
    const idText = textElements(tree).find((el) => el.props.children === "MUL-12479");
    expect(idText).toBeDefined();
    expect(idText?.props.numberOfLines).toBe(1);
    expect(idText?.props.style).toEqual(TABULAR_NUMS);
    expect(classTokens(idText!)).toContain("min-w-16");
    expect(classTokens(idText!)).toContain("shrink-0");
    expect(classTokens(idText!)).not.toContain("w-16");
  });

  it("StatusSectionHeader truncates long custom status labels while protecting count", () => {
    const tree = StatusSectionHeader({ status: "custom_review", count: 1234 });
    const texts = textElements(tree);
    expect(texts).toHaveLength(2);
    const [label, count] = texts;
    expect(label.props.numberOfLines).toBe(1);
    expect(classTokens(label)).toContain("shrink");
    expect(count.props.numberOfLines).toBe(1);
    expect(count.props.style).toEqual(TABULAR_NUMS);
    expect(classTokens(count)).toContain("shrink-0");
  });

  it("AttributeChip constrains width and allows its label to shrink cleanly", () => {
    const tree = AttributeChip({
      icon: null,
      label: "Extremely Long Project Or Custom Status Name",
      onPress: () => {},
    });
    expect(classTokens(tree as unknown as AnyElement)).toContain("max-w-full");
    const label = textElements(tree)[0];
    expect(label.props.numberOfLines).toBe(1);
    expect(classTokens(label)).toContain("shrink");
  });

  it("ChatTitleButton constrains long agent and session names inside Header center slot", () => {
    const tree = ChatTitleButton({
      currentSession: { id: "s1", title: "Very long session title" } as ChatSession,
      currentAgent: { id: "a1", name: "Very Long Agent Name" } as Agent,
      onPress: () => {},
    });
    expect(classTokens(tree as unknown as AnyElement)).toContain("min-w-0");
    const [agentText, chevronText, subtitleText] = textElements(tree);
    expect(agentText.props.numberOfLines).toBe(1);
    expect(classTokens(agentText)).toContain("shrink");
    expect(classTokens(chevronText)).toContain("shrink-0");
    expect(subtitleText.props.numberOfLines).toBe(1);
  });

  it("InboxDetailLabel keeps status_changed prefix single-line and truncates long custom status", () => {
    const item = {
      id: "inbox-1",
      type: "status_changed",
      details: { to: "custom_review" },
    } as unknown as InboxItem;
    const tree = InboxDetailLabel({ item });
    expect(classTokens(tree as unknown as AnyElement)).toContain("min-w-0");
    const [prefix, value] = textElements(tree);
    expect(prefix.props.numberOfLines).toBe(1);
    expect(classTokens(prefix)).toContain("shrink-0");
    expect(value.props.numberOfLines).toBe(1);
    expect(classTokens(value)).toContain("flex-1");
    expect(classTokens(value)).toContain("min-w-0");
  });

  it("ProjectRow wraps status/priority as whole groups and keeps count tabular single-line", () => {
    const project = {
      id: "p1",
      title: "Better UIUX",
      icon: "📦",
      status: "in_progress",
      priority: "high",
      done_count: 120,
      issue_count: 1450,
      updated_at: "2026-12-28T09:00:00Z",
    } as unknown as Project;
    const tree = ProjectRow({ project, onPress: () => {} });
    const texts = textElements(tree);
    for (const t of texts) {
      expect(t.props.numberOfLines).toBe(1);
    }
    const countText = texts.find(
      (el) => Array.isArray(el.props.children) && el.props.children.includes("/"),
    );
    expect(countText?.props.style).toEqual(TABULAR_NUMS);
  });

  it("ProjectPropertiesSection uses uniform min-w-28 label column and single-line values", () => {
    const project = {
      id: "p1",
      title: "Better UIUX",
      status: "in_progress",
      priority: "none",
      lead_type: "member",
      lead_id: "u1",
      lead_agent_id: "a1",
    } as unknown as Project;
    const tree = ProjectPropertiesSection({
      project,
      onPressStatus: () => {},
      onPressPriority: () => {},
      onPressLead: () => {},
      onPressLeadAgent: () => {},
    });
    const rows = collectElements(tree).filter((el) => typeof el.type === "function");
    expect(rows.length).toBeGreaterThan(0);
    let checkedRows = 0;
    for (const rowEl of rows) {
      const renderedRow = (rowEl.type as (p: Record<string, unknown>) => unknown)(rowEl.props);
      const rowTexts = textElements(renderedRow);
      if (rowTexts.length === 0) continue;
      checkedRows++;
      const [labelText, valueText] = rowTexts;
      expect(classTokens(labelText)).toContain("min-w-28");
      expect(classTokens(labelText)).toContain("max-w-[42%]");
      expect(classTokens(labelText)).not.toContain("w-24");
      expect(classTokens(labelText)).not.toContain("min-w-24");
      expect(labelText.props.numberOfLines).toBe(1);
      expect(valueText.props.numberOfLines).toBe(1);
    }
    expect(checkedRows).toBe(4);
  });

  it("AssigneePickerBody and MentionPickerBody keep full actor names wrappable while protecting trailing tags", () => {
    const assigneeList = AssigneePickerBody({
      value: null,
      query: "",
      onChange: () => {},
    }) as unknown as AnyElement;
    const assigneeRenderItem = assigneeList.props.renderItem as (arg: {
      item: unknown;
    }) => unknown;
    const assigneeRows = assigneeList.props.data as { kind: string }[];
    const agentItem = assigneeRows.find((r) => r.kind === "agent");
    expect(agentItem).toBeDefined();
    const renderedAssigneeAgent = assigneeRenderItem({ item: agentItem });
    const [assigneeName, assigneeTag] = textElements(renderedAssigneeAgent);
    expect(assigneeName.props.numberOfLines).toBeUndefined();
    expect(classTokens(assigneeName)).toContain("min-w-0");
    expect(assigneeTag.props.numberOfLines).toBe(1);
    expect(classTokens(assigneeTag)).toContain("shrink-0");

    const mentionList = MentionPickerBody({
      query: "",
      mode: "comment",
    }) as unknown as AnyElement;
    const mentionRenderItem = mentionList.props.renderItem as (arg: {
      item: unknown;
    }) => unknown;
    const mentionRows = mentionList.props.data as { kind: string }[];
    const squadItem = mentionRows.find((r) => r.kind === "squad");
    expect(squadItem).toBeDefined();
    const renderedMentionSquad = mentionRenderItem({ item: squadItem });
    const [mentionName, mentionTag] = textElements(renderedMentionSquad);
    expect(mentionName.props.numberOfLines).toBeUndefined();
    expect(classTokens(mentionName)).toContain("min-w-0");
    expect(mentionTag.props.numberOfLines).toBe(1);
    expect(classTokens(mentionTag)).toContain("shrink-0");
  });

  it("Error boundary action buttons use min-h-11 instead of fixed h-11", () => {
    const rootTree = RootErrorBoundary({
      error: new Error("boom"),
      retry: async () => {},
    });
    const wsTree = WorkspaceErrorBoundary({
      error: new Error("boom"),
      retry: async () => {},
    });
    const buttons = [
      ...collectElements(rootTree),
      ...collectElements(wsTree),
    ].filter((el) => el.type === "Pressable");
    expect(buttons).toHaveLength(3);
    for (const btn of buttons) {
      expect(classTokens(btn)).toContain("min-h-11");
      expect(classTokens(btn)).not.toContain("h-11");
    }
  });
});
