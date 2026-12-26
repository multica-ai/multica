"use client";

import { useId } from "react";
import type { GithubRepoResourceRef } from "@multica/core/types";
import { useT } from "../../i18n/use-t";

type Policy = GithubRepoResourceRef["worktree_shared"];
export type SharingDraft = { paths: string; ttl: string };

export function sharingDraft(policy?: Policy): SharingDraft {
  return {
    paths: Array.isArray(policy?.paths) ? policy.paths.join(", ") : "",
    ttl: typeof policy?.ttl === "string" ? policy.ttl : "",
  };
}

export function sharingPolicy(draft?: SharingDraft): Policy {
  const paths = draft?.paths.split(",").map((path) => path.trim()).filter(Boolean);
  if (!paths?.length) return undefined;
  const ttl = draft?.ttl.trim();
  return { paths, ...(ttl && { ttl }) };
}

export function sharingInvalid(draft?: SharingDraft): boolean {
  if (!draft) return false;
  const policy = sharingPolicy(draft);
  if (!policy) return !!draft.ttl.trim() || !!draft.paths.trim();
  if (policy.ttl && !/^(?:0|(?:\d*\.?\d+(?:h|m|s|ms|us|µs|ns))+)$/.test(policy.ttl)) return true;
  return policy.paths.some((path) =>
    /^(?:[/\\]|[a-z]:)|(?:^|[/\\])(?:\.{1,2}|\.git)(?:[/\\]|$)/i.test(path),
  );
}

export function GithubSharingFields({
  value,
  onChange,
}: {
  value: SharingDraft;
  onChange: (draft: SharingDraft) => void;
}) {
  const { t } = useT("projects");
  const id = useId();
  const invalid = sharingInvalid(value);
  const inputClass = "h-8 w-full rounded-md border bg-transparent px-2 font-mono text-caption outline-none placeholder:text-muted-foreground focus-visible:ring-1 focus-visible:ring-ring aria-invalid:border-destructive";
  return (
    <div className="mt-2 space-y-1">
      <div className="grid grid-cols-[minmax(0,1fr)_5rem] gap-2">
        <label className="space-y-1 text-caption font-medium">
          <span>{t(($) => $.resources.shared_paths)}</span>
          <input
            value={value.paths}
            placeholder={t(($) => $.resources.shared_paths_placeholder)}
            spellCheck={false}
            autoCapitalize="none"
            aria-describedby={id}
            aria-invalid={invalid}
            onChange={(event) => onChange({ ...value, paths: event.target.value })}
            className={inputClass}
          />
        </label>
        <label className="space-y-1 text-caption font-medium">
          <span>{t(($) => $.resources.shared_ttl)}</span>
          <input
            value={value.ttl}
            placeholder={t(($) => $.resources.shared_ttl_placeholder)}
            spellCheck={false}
            autoCapitalize="none"
            aria-describedby={id}
            aria-invalid={invalid}
            onChange={(event) => onChange({ ...value, ttl: event.target.value })}
            className={inputClass}
          />
        </label>
      </div>
      <p id={id} className={invalid ? "text-micro text-destructive" : "text-micro text-muted-foreground"}>
        {invalid ? t(($) => $.resources.shared_error) : t(($) => $.resources.shared_hint)}
      </p>
    </div>
  );
}
