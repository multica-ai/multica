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

vi.mock("react-native", () => ({
  Platform: { select: (obj: Record<string, unknown>) => obj.ios ?? obj.default },
  Pressable: "Pressable",
  View: "View",
}));
vi.mock("react-native-safe-area-context", () => ({
  SafeAreaView: "SafeAreaView",
}));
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
  i18n: { resolvedLanguage: "en", language: "en" },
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

  it("Header allows vertical growth and protects left/right slots with shrink-0", () => {
    const tree = Header({
      title: "Inbox",
      subtitle: "Secondary",
      right: "RightSlot" as unknown as ReactElement,
    });
    const views = collectElements(tree).filter((el) => el.type === "View");
    const row = views[0];
    expect(classTokens(row)).toContain("min-h-12");
    expect(classTokens(row)).not.toContain("h-12");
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

  it("ProjectPropertiesSection avoids fixed w-24 truncation and keeps all values single-line", () => {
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
    for (const rowEl of rows) {
      const renderedRow = (rowEl.type as (p: Record<string, unknown>) => unknown)(rowEl.props);
      const rowTexts = textElements(renderedRow);
      if (rowTexts.length === 0) continue;
      for (const t of rowTexts) {
        expect(t.props.numberOfLines).toBe(1);
        expect(classTokens(t)).not.toContain("w-24");
      }
    }
  });
});
