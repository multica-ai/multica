import { MessageSquare } from "@multica/ui/icons";
import { useT } from "../../i18n";

export const topicSourceClassName =
  "min-w-0 rounded-xl border border-info/30 border-l-4 border-l-info [--topic-source-surface:color-mix(in_srgb,var(--background)_93%,var(--info))] bg-[var(--topic-source-surface)] pb-2 [&_.sticky.bg-background]:bg-[var(--topic-source-surface)]";

export function TopicSourceHeading() {
  const { t } = useT("issues");
  return (
    <h2 className="flex items-center gap-2 rounded-tr-xl border-b border-info/20 bg-info/10 px-4 py-2 text-body font-semibold text-foreground max-md:px-3">
      <span className="grid size-6 shrink-0 place-items-center rounded-md bg-info text-background"><MessageSquare aria-hidden className="size-3.5" /></span>
      {t(($) => $.comment.topic_source_message)}
    </h2>
  );
}
