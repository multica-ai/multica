"use client";

import { useEffect, useRef } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { useCommandBarContextStore } from "@multica/core/command-bar";
import { issueRouteRef, useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useAuthStore } from "@multica/core/auth";
import { quickActionListOptions } from "@multica/core/quick-actions";
import { memberListOptions } from "@multica/core/workspace/queries";
import { getShortcut, shortcutMatchesEvent, type ShortcutActionId } from "@multica/core/shortcuts";
import { copyText } from "@multica/ui/lib/clipboard";
import { isPageShortcutEvent } from "../common/page-shortcut";
import { composerFocusFor } from "../issues/components/composer-focus";
import { useNavigation } from "../navigation";
import { useT } from "../i18n";
import { issueTargetFromContexts } from "./issue-target";
import { stripEllipsis } from "./matching";
import { openPalettePage } from "./palette-launch";
import type { IssueTarget, PalettePage } from "./types";

type PickerPageType = Exclude<Extract<PalettePage, { target: IssueTarget }>["type"], "issue-parent">;

const PICKER_PAGES = {
  setIssueStatus: "issue-status",
  assignIssue: "issue-assignee",
  setIssuePriority: "issue-priority",
  setIssueLabels: "issue-labels",
  setIssueDueDate: "issue-due-date",
  moveIssueToProject: "issue-project",
} as const satisfies Partial<Record<ShortcutActionId, PickerPageType>>;

type PickerVerb = keyof typeof PICKER_PAGES;
type IssueVerb =
  | PickerVerb
  | "runIssueQuickAction"
  | "snoozeInboxItem"
  | "replyToIssue"
  | "copyIssueLink"
  | "copyIssueId";

const ISSUE_VERBS: readonly IssueVerb[] = [
  ...(Object.keys(PICKER_PAGES) as PickerVerb[]),
  "runIssueQuickAction",
  "snoozeInboxItem",
  "replyToIssue",
  "copyIssueLink",
  "copyIssueId",
];

/**
 * The issue verbs (S, A, P, ...) on the issue in front of the user: each opens
 * the ⌘K page its command opens, already on that issue or selection, and R
 * focuses the open issue's composer. A verb with nothing to act on leaves the
 * key alone.
 *
 * Listens on `window`, after every document-level handler, so a key that
 * means something more specific where it is pressed (a board peek's H / L)
 * keeps that meaning.
 */
export function IssueShortcuts() {
  const { t } = useT("search");
  const { t: tIssues } = useT("issues");
  const { t: tInbox } = useT("inbox");
  const navigation = useNavigation();
  const paths = useWorkspacePaths();
  // Mounted with the closed palette on every page, before the workspace may
  // have resolved.
  const wsId = useCurrentWorkspace()?.id ?? "";
  const userId = useAuthStore((s) => s.user?.id ?? null);
  const { data: members } = useQuery({
    ...memberListOptions(wsId),
    enabled: wsId !== "" && userId !== null,
  });
  const role = members?.find((member) => member.user_id === userId)?.role ?? null;
  // A guest (MUL-9420) only comments, and the server refuses its quick-action
  // reads, so field verbs wait until the role is known to be a member's.
  const canEdit = role !== null && role !== "guest";
  const onSingleIssue = useCommandBarContextStore(
    (s) => issueTargetFromContexts(s.entries.map((entry) => entry.context))?.kind === "single",
  );
  const { data: quickActions = [] } = useQuery({
    ...quickActionListOptions(wsId),
    enabled: canEdit && onSingleIssue,
  });
  const hasQuickActions = quickActions.some((action) => action.status === "active");

  const actionFor = (verb: IssueVerb, target: IssueTarget): (() => void) | null => {
    const single = target.kind === "single" ? target.issue : null;
    if (verb === "replyToIssue") return single ? composerFocusFor(single.id) : null;
    if (verb === "copyIssueLink") {
      if (!single) return null;
      return () => {
        const url = navigation.getShareableUrl(paths.issueDetail(issueRouteRef(single)));
        void copyText(url).then((ok) => {
          if (ok) toast.success(tIssues(($) => $.detail.link_copied));
          else toast.error(tIssues(($) => $.detail.link_copy_failed));
        });
      };
    }
    if (verb === "copyIssueId") {
      if (!single?.identifier) return null;
      const identifier = single.identifier;
      return () => {
        void copyText(identifier).then((ok) => {
          if (ok) toast.success(t(($) => $.toast.copied_identifier, { identifier }));
          else toast.error(tIssues(($) => $.detail.link_copy_failed));
        });
      };
    }
    if (verb === "snoozeInboxItem") {
      if (!single) return null;
      return () =>
        openPalettePage({
          page: { type: "issue-snooze", issue: single },
          crumbs: [single.identifier, tInbox(($) => $.snooze.action)],
        });
    }
    if (!canEdit) return null;
    const crumb =
      target.kind === "single"
        ? target.issue.identifier
        : t(($) => $.context.selected_issues, { count: target.issues.length });
    if (verb === "runIssueQuickAction") {
      if (!single || !hasQuickActions) return null;
      return () =>
        openPalettePage({
          page: { type: "issue-quick-action", issue: single },
          crumbs: [crumb, stripEllipsis(t(($) => $.issue.run_quick_action))],
        });
    }
    const labels: Record<PickerVerb, string> = {
      setIssueStatus: t(($) => $.issue.change_status),
      assignIssue: t(($) => $.issue.assign_to),
      setIssuePriority: t(($) => $.issue.set_priority),
      setIssueLabels: t(($) => $.issue.add_label),
      setIssueDueDate: t(($) => $.issue.set_due_date),
      moveIssueToProject: t(($) => $.issue.move_to_project),
    };
    return () =>
      openPalettePage({
        page: { type: PICKER_PAGES[verb], target },
        crumbs: [crumb, stripEllipsis(labels[verb])],
      });
  };
  const actionForRef = useRef(actionFor);
  actionForRef.current = actionFor;

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (!isPageShortcutEvent(event)) return;
      const verb = ISSUE_VERBS.find((id) => shortcutMatchesEvent(getShortcut(id), event));
      if (!verb) return;
      const contexts = useCommandBarContextStore.getState().entries.map((entry) => entry.context);
      const target = issueTargetFromContexts(contexts);
      const run = target ? actionForRef.current(verb, target) : null;
      if (!run) return;
      event.preventDefault();
      run();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);

  return null;
}
