/**
 * Where an issue's status, assignee and quick actions show as chips while the
 * properties sidebar is off screen: under the title, or in the header once the
 * title has scrolled away.
 *
 * The class names are spelled out in full so Tailwind can find them.
 */
export type IssueBarContainer = "issue-header" | "inline";

export const ISSUE_BAR_HIDE_LABEL: Record<IssueBarContainer, string> = {
  // The header also holds the breadcrumb and issue title, so chips drop their
  // labels before crowding them.
  "issue-header": "@max-[60rem]/issue-header:hidden",
  // Under the title they have the whole column, so the labels always show.
  inline: "",
};
