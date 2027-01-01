"use client";

import { RowActionsMenu } from "../../common/row-actions-menu";
import { useT } from "../../i18n";
import { useInboxRowActions } from "./inbox-context-menu";
import { useInboxItemActions, type InboxMenuTarget, type InboxRowMenuOptions } from "./inbox-item-actions";
import type { InboxView } from "./inbox-view";

/**
 * The row's compact action menu. It carries the same actions as the desktop
 * right-click menu, and is the only way to reach them on a touch pointer,
 * which has neither hover nor right-click.
 *
 * Renders nothing without an `InboxContextMenuProvider`: the actions live on
 * the list, and a row without them has nothing to offer.
 */
export function InboxRowMenu({
  item,
  view,
  settled = false,
  issueHref,
}: InboxRowMenuOptions & {
  item: InboxMenuTarget;
  view: InboxView;
}) {
  const { t } = useT("inbox");
  const { t: tCommon } = useT("common");
  const actions = useInboxRowActions();
  const groups = useInboxItemActions(item, view, actions, { settled, issueHref });
  if (!actions || groups.length === 0) return null;

  const label = "id" in item ? t(($) => $.list.actions_aria) : tCommon(($) => $.more_actions);
  return <RowActionsMenu label={label} groups={groups} />;
}
