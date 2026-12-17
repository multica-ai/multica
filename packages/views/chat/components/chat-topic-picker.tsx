"use client";

import { useState, type ReactNode } from "react";
import { Hash, MessagesSquare, Plus, Sparkles } from "@multica/ui/icons";
import { isImeComposing } from "@multica/core/utils";
import type { ChatTopic } from "@multica/core/types";
import { PickerItem, PickerPanel } from "../../issues/components/pickers/property-picker";
import { useT } from "../../i18n";

/** How a topic reads wherever it is named: its number, then its title. */
export function topicLabel(topic: Pick<ChatTopic, "ref" | "number" | "title">): string {
  const ref = topic.ref || `T${topic.number}`;
  return topic.title ? `${ref} ${topic.title}` : ref;
}

function matches(topic: ChatTopic, query: string): boolean {
  const q = query.trim().toLowerCase();
  if (!q) return true;
  return topicLabel(topic).toLowerCase().includes(q);
}

/**
 * The searchable topic list shared by the composer chip and the message chip:
 * optional "Auto" and "General" rows, the open topics, then the closed ones,
 * and optionally a way to start a new topic. Arrow keys move through the rows
 * and Enter picks one (the repo's PickerPanel).
 */
export function ChatTopicPickerPanel({
  open,
  topics,
  selected,
  onSelect,
  includeAuto = false,
  includeGeneral = true,
  onCreate,
  header,
}: {
  open: boolean;
  topics: ChatTopic[];
  /** "auto", "general" or a topic id. */
  selected: string;
  onSelect: (value: string) => void;
  includeAuto?: boolean;
  /** Offers "General"; off where only a topic makes sense (merging). */
  includeGeneral?: boolean;
  /** Offers "New topic..." when set; resolves once the topic exists. */
  onCreate?: (title: string) => void;
  header?: ReactNode;
}) {
  const { t } = useT("chat");
  const [query, setQuery] = useState("");
  const [creating, setCreating] = useState(false);
  const [draft, setDraft] = useState("");
  const visible = topics.filter((topic) => matches(topic, query));
  const openTopics = visible.filter((topic) => topic.status === "open");
  const closedTopics = visible.filter((topic) => topic.status === "closed");
  const showFixedRows = !query.trim();

  const submitNew = () => {
    const title = draft.trim();
    if (!title || !onCreate) return;
    onCreate(title);
    setDraft("");
    setCreating(false);
  };

  const footer = onCreate ? (
    creating ? (
      <input
        autoFocus
        value={draft}
        maxLength={120}
        aria-label={t(($) => $.topics.composer.new_topic_title)}
        placeholder={t(($) => $.topics.composer.new_topic_title)}
        onChange={(e) => setDraft(e.target.value)}
        onKeyDown={(e) => {
          if (isImeComposing(e)) return;
          if (e.key === "Enter") {
            e.preventDefault();
            submitNew();
          } else if (e.key === "Escape") {
            e.preventDefault();
            e.stopPropagation();
            setCreating(false);
          }
        }}
        className="w-full rounded-sm bg-transparent px-2 py-1.5 text-body outline-none ring-1 ring-border placeholder:text-muted-foreground focus-visible:ring-brand"
      />
    ) : (
      <button
        type="button"
        onClick={() => {
          setDraft(query.trim());
          setCreating(true);
        }}
        className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-body text-muted-foreground outline-none transition-colors hover:bg-accent hover:text-foreground focus-visible:bg-accent focus-visible:text-foreground"
      >
        <Plus className="size-3.5" aria-hidden />
        {t(($) => $.topics.composer.new_topic)}
      </button>
    )
  ) : undefined;

  return (
    <PickerPanel
      open={open}
      searchable
      searchPlaceholder={t(($) => $.topics.composer.search)}
      onSearchChange={setQuery}
      header={header}
      footer={footer}
    >
      {showFixedRows && includeAuto && (
        <PickerItem selected={selected === "auto"} onClick={() => onSelect("auto")}>
          <Sparkles className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
          <span className="min-w-0 truncate">{t(($) => $.topics.composer.auto)}</span>
        </PickerItem>
      )}
      {showFixedRows && includeGeneral && (
        <PickerItem selected={selected === "general"} onClick={() => onSelect("general")}>
          <MessagesSquare className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
          <span className="min-w-0 truncate">{t(($) => $.topics.general)}</span>
        </PickerItem>
      )}
      {[...openTopics, ...closedTopics].map((topic) => (
        <PickerItem
          key={topic.id}
          selected={selected === topic.id}
          onClick={() => onSelect(topic.id)}
          truncationTooltip={topicLabel(topic)}
        >
          <Hash className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
          <span className="shrink-0 tabular-nums text-muted-foreground">{topic.ref}</span>{" "}
          <span className={topic.status === "closed" ? "min-w-0 truncate text-muted-foreground" : "min-w-0 truncate"}>
            {topic.title}
          </span>
        </PickerItem>
      ))}
    </PickerPanel>
  );
}
