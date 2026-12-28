"use client";

import { useState } from "react";
import { GitPullRequest, Loader2 } from "@multica/ui/icons";
import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import type { SkillSummary } from "@multica/core/types";
import { api } from "@multica/core/api";
import {
  skillDetailOptions,
  workspaceKeys,
} from "@multica/core/workspace/queries";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { midTruncate } from "../../common/github-url";
import { useT } from "../../i18n";
import { openExternal } from "../../platform";
import { originSourceUrl, type OriginInfo } from "../lib/origin";

/**
 * Proposes the saved skill to GitHub as a pull request (`POST
 * /api/skills/:id/push`). A skill without a GitHub source asks for the
 * repository first; the server stores it, so later pushes and updates use it.
 */
export function PushSkillDialog({
  skill,
  origin,
  wsId,
  open,
  onOpenChange,
  hasUnsavedChanges = false,
}: {
  skill: SkillSummary;
  origin: OriginInfo | null;
  wsId: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  hasUnsavedChanges?: boolean;
}) {
  const { t } = useT("skills");
  const qc = useQueryClient();
  const [pushing, setPushing] = useState(false);
  const [url, setUrl] = useState("");
  const linkedUrl = origin?.type === "github" ? originSourceUrl(origin) : null;
  const inputId = `push-skill-url-${skill.id}`;

  const handleConfirm = async () => {
    setPushing(true);
    try {
      const result = await api.pushSkill(
        skill.id,
        linkedUrl ? undefined : url.trim(),
      );
      qc.invalidateQueries({
        queryKey: skillDetailOptions(wsId, skill.id).queryKey,
      });
      qc.invalidateQueries({ queryKey: workspaceKeys.skills(wsId), exact: true });
      const prUrl = result.pull_request_url;
      const options = prUrl
        ? {
            action: {
              label: t(($) => $.detail.push.view_pull_request),
              onClick: () => openExternal(prUrl),
            },
          }
        : undefined;
      if (result.status === "up_to_date") {
        toast.success(t(($) => $.detail.push.toast_up_to_date), options);
      } else if (result.status === "updated") {
        toast.success(t(($) => $.detail.push.toast_updated), options);
      } else {
        toast.success(t(($) => $.detail.push.toast_created), options);
      }
      setUrl("");
      onOpenChange(false);
    } catch (e) {
      toast.error(
        e instanceof Error && e.message
          ? e.message
          : t(($) => $.detail.push.toast_failed),
      );
    } finally {
      setPushing(false);
    }
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(v) => {
        if (!pushing) onOpenChange(v);
      }}
    >
      <DialogContent className="sm:max-w-md">
        <form
          className="contents"
          onSubmit={(e) => {
            e.preventDefault();
            void handleConfirm();
          }}
        >
          <DialogHeader>
            <DialogTitle>{t(($) => $.detail.push.title)}</DialogTitle>
            <DialogDescription>
              {t(($) => $.detail.push.description, { name: skill.name })}
            </DialogDescription>
          </DialogHeader>
          {linkedUrl ? (
            <a
              href={linkedUrl}
              target="_blank"
              rel="noopener noreferrer"
              title={linkedUrl}
              className="w-fit max-w-full truncate text-caption text-muted-foreground hover:underline"
            >
              {midTruncate(linkedUrl, 60)}
            </a>
          ) : (
            <div className="space-y-1.5">
              <Label htmlFor={inputId}>{t(($) => $.detail.push.url_label)}</Label>
              <Input
                id={inputId}
                value={url}
                onChange={(e) => setUrl(e.target.value)}
                placeholder="https://github.com/owner/repo/tree/main/skills/my-skill"
                disabled={pushing}
                autoFocus
              />
              <p className="text-caption text-muted-foreground">
                {t(($) => $.detail.push.url_hint)}
              </p>
            </div>
          )}
          {hasUnsavedChanges && (
            <div className="rounded-md bg-warning/10 px-3 py-2 text-caption text-muted-foreground">
              {t(($) => $.detail.push.unsaved_warning)}
            </div>
          )}
          <DialogFooter>
            <Button
              type="button"
              variant="ghost"
              onClick={() => onOpenChange(false)}
              disabled={pushing}
            >
              {t(($) => $.detail.push.cancel)}
            </Button>
            <Button type="submit" disabled={pushing || (!linkedUrl && !url.trim())}>
              {pushing ? (
                <>
                  <Loader2 className="h-3 w-3 animate-spin motion-reduce:animate-none" />
                  {t(($) => $.detail.push.pushing)}
                </>
              ) : (
                <>
                  <GitPullRequest className="h-3 w-3" />
                  {t(($) => $.detail.push.confirm)}
                </>
              )}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
