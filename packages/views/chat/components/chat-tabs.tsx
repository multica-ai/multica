"use client";

import type { ChatTab } from "@multica/core/chat/filters";
import { Archive, MessageSquare } from "@multica/ui/icons";
import { FoldingTabs, type FoldingTabItem } from "../../common/folding-tabs";
import { useT } from "../../i18n";

export function ChatTabs({
  tab,
  onTabChange,
}: {
  tab: ChatTab;
  onTabChange: (tab: ChatTab) => void;
}) {
  const { t } = useT("chat");

  const items: FoldingTabItem<ChatTab>[] = [
    {
      id: "chats",
      label: t(($) => $.tabs.chats),
      icon: MessageSquare,
      buttonProps: { "data-tab": "chats" },
    },
    {
      id: "archived",
      label: t(($) => $.tabs.archived),
      icon: Archive,
      buttonProps: { "data-tab": "archived" },
    },
  ];

  return (
    <FoldingTabs
      items={items}
      value={tab}
      onSelect={onTabChange}
      ariaLabel={t(($) => $.tabs.list_aria)}
      size="md"
      className="text-caption font-medium"
    />
  );
}
