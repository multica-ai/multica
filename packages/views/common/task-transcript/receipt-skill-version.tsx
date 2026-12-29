"use client";

import { useId, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { ApiError } from "@multica/core/api/errors";
import { useWorkspaceId } from "@multica/core/hooks";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@multica/ui/components/ui/dialog";
import { useT } from "../../i18n";
import { SkillVersionFiles } from "../../skills/components/skill-version-files";

type RecordedVersion = {
  skillId: string;
  revisionId: string;
  version: number;
};

export function ReceiptSkillVersion({ name, ...recorded }: RecordedVersion & { name: string }) {
  const { t } = useT("agents");
  const { t: skills } = useT("skills");
  const [opening, setOpening] = useState(0);
  const version = skills(($) => $.detail.versions.version_label, { version: recorded.version });
  const label = t(($) => $.transcript.context_skill_version_open, { name, version: recorded.version });

  return (
    <Dialog
      onOpenChange={(open) => {
        // Reopening during the exit animation can reuse a still-mounted portal.
        if (open) setOpening((n) => n + 1);
      }}
    >
      <DialogTrigger
        render={<Button variant="brandSubtle" size="xs" className="ml-1.5 h-5 px-1.5 align-middle font-mono" />}
        aria-label={label}
        title={label}
      >
        {version}
      </DialogTrigger>
      <DialogContent className="flex h-[min(36rem,85%)] w-[calc(100%-2rem)] flex-col gap-0 overflow-hidden p-0 sm:max-w-2xl">
        <DialogHeader className="shrink-0 gap-1 border-b px-4 py-3 pr-10">
          <DialogTitle className="flex items-baseline gap-1">
            <span className="truncate">{name}</span>
            <span className="shrink-0">{version}</span>
          </DialogTitle>
          <DialogDescription className="text-caption">
            {t(($) => $.transcript.context_skill_version_files)}
          </DialogDescription>
        </DialogHeader>
        <RecordedFiles key={opening} {...recorded} />
      </DialogContent>
    </Dialog>
  );
}

// The dialog portal mounts this query only when the reader opens a version.
function RecordedFiles({ skillId, revisionId, version }: RecordedVersion) {
  const wsId = useWorkspaceId();
  const { t } = useT("agents");
  const { t: common } = useT("common");
  // Access can change even while a previous request is still in flight.
  // Keep each opening independent of the history tab's immutable cache.
  const requestId = useId();
  const { data, error, isPending, refetch } = useQuery({
    queryKey: [...workspaceKeys.skills(wsId), skillId, "versions", version, "receipt", revisionId, requestId],
    queryFn: () => api.getSkillVersion(skillId, version),
    enabled: !!wsId,
    staleTime: Infinity,
    gcTime: 0,
    retry: false,
  });

  const messageClass = "m-auto p-6 text-center text-body text-muted-foreground";
  if (isPending) {
    return <p role="status" className={messageClass}>{common(($) => $.loading)}</p>;
  }

  const status = error instanceof ApiError ? error.status : undefined;
  if (error && status !== 403 && status !== 404) {
    return (
      <div className={messageClass}>
        <p role="alert">{t(($) => $.transcript.context_skill_version_failed)}</p>
        <Button variant="outline" size="sm" className="mt-3" onClick={() => void refetch()}>
          {t(($) => $.page.try_again)}
        </Button>
      </div>
    );
  }

  if (error || data?.id !== revisionId || data.skill_id !== skillId || data.version !== version) {
    return (
      <p role="alert" className={messageClass}>
        {status === 403
          ? t(($) => $.transcript.context_skill_version_forbidden)
          : t(($) => $.transcript.context_skill_version_unavailable)}
      </p>
    );
  }

  return <SkillVersionFiles detail={data} />;
}
