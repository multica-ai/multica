"use client";

import { ListTodo } from "@multica/ui/icons";
import { AppLink } from "../../navigation";
import { useT } from "../../i18n";

/**
 * The visible marker for a chat session bound to an issue (the "task" tag).
 * Pure conversations render nothing, so the tag alone distinguishes task-born
 * chats at a glance — in session list rows and in the conversation header.
 * Inside a link wrapper (breadcrumb segment) it renders plain; standalone it
 * can link to the issue itself.
 */
export function IssueSessionTag({ className }: { className?: string }) {
  const { t } = useT("chat");
  return (
    <span
      className={
        "inline-flex shrink-0 items-center gap-1 rounded-full bg-brand/12 px-1.5 py-0.5 text-micro font-medium text-brand" +
        (className ? ` ${className}` : "")
      }
    >
      <ListTodo className="size-3 shrink-0" aria-hidden="true" />
      <span>{t(($) => $.list.issue_tag)}</span>
    </span>
  );
}

/** Tag wrapped in a link to the bound issue (for standalone placements). */
export function IssueSessionTagLink({
  issueHref,
  className,
}: {
  issueHref: string;
  className?: string;
}) {
  const { t } = useT("chat");
  return (
    <AppLink
      href={issueHref}
      aria-label={t(($) => $.list.issue_session)}
      title={t(($) => $.list.issue_session)}
      onClick={(e) => e.stopPropagation()}
      className={"inline-flex shrink-0 " + (className ?? "")}
    >
      <IssueSessionTag />
    </AppLink>
  );
}
