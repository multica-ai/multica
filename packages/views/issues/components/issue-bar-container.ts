/**
 * The header bar that shows an issue's status, assignee and quick actions as
 * chips while the properties sidebar is closed. It is a named size container,
 * and its chips drop their labels as it narrows.
 *
 * The class names are spelled out in full so Tailwind can find them.
 */
export type IssueBarContainer = "issue-header";

export const ISSUE_BAR_HIDE_LABEL: Record<IssueBarContainer, string> = {
  // The header also holds the breadcrumb, issue title, and (in Inbox) the
  // notification controls, so chips drop their labels before crowding them.
  "issue-header": "@max-[60rem]/issue-header:hidden",
};
