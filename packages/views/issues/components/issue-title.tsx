"use client";

import { useRef } from "react";
import { Button } from "@multica/ui/components/ui/button";
import { cn } from "@multica/ui/lib/utils";
import { useIssueTextSave } from "@multica/core/issues/use-issue-text-save";
import type { Issue } from "@multica/core/types";
import { TitleEditor, type TitleEditorRef, useLazyEditor } from "../../editor";
import { useT } from "../../i18n";
import { IssueUnsavedBar } from "./issue-unsaved-bar";
import { RevisionConflictCompare } from "./revision-conflict-compare";

/**
 * The issue's title, edited in place. A title that could not be saved stays
 * on screen with a way to retry or go back, and one that someone else changed
 * meanwhile is compared before either is overwritten.
 */
export function IssueTitle({ issue, className }: { issue: Issue; className?: string }) {
  const { t } = useT("issues");
  const save = useIssueTextSave(issue.id, "title", issue);
  const editorRef = useRef<TitleEditorRef>(null);
  const lazy = useLazyEditor({ editorRef, resetKey: issue.id });
  const title = save.unsaved?.text ?? save.sending ?? issue.title;

  return (
    <>
      <div data-mc="issue-title">
        {lazy.active && (
          <div className={lazy.ready ? undefined : "hidden"}>
            <TitleEditor
              key={issue.id}
              ref={editorRef}
              defaultValue={title}
              revertible
              placeholder={t(($) => $.detail.title_placeholder)}
              className={cn("w-full leading-snug", className)}
              onReady={lazy.onReady}
              onBlur={(value, base) => {
                const text = value.trim();
                if (text && text !== base && text !== title) save.save({ text, base });
              }}
            />
          </div>
        )}
        {!lazy.ready && (
          <div
            role="button"
            tabIndex={0}
            className={cn("w-full cursor-text leading-snug", className)}
            onClick={(e) => {
              // A drag-selection (copying the title) must not summon the editor.
              const sel = window.getSelection();
              if (sel && !sel.isCollapsed) return;
              lazy.activate({ x: e.clientX, y: e.clientY });
            }}
            onKeyDown={(e) => {
              if (e.key === "Enter" || e.key === " ") {
                e.preventDefault();
                lazy.activate();
              }
            }}
          >
            {title}
          </div>
        )}
      </div>
      <IssueUnsavedBar field="title" status={save.status} saving={save.saving} onRetry={save.retry} onDiscard={save.discard} />
      {save.status === "conflict" && save.unsaved && (
        <RevisionConflictCompare
          className="mt-2"
          title={t(($) => $.revision.compare_title)}
          serverLabel={t(($) => $.revision.server_version)}
          localLabel={t(($) => $.revision.local_version)}
          serverValue={issue.title}
          localValue={save.unsaved.text}
          serverAction={
            <Button type="button" size="sm" variant="outline" disabled={save.saving} onClick={save.discard}>
              {t(($) => $.revision.use_server)}
            </Button>
          }
          localAction={
            <Button type="button" size="sm" variant="outline" disabled={save.saving} onClick={save.overwrite}>
              {t(($) => $.revision.keep_local)}
            </Button>
          }
        />
      )}
    </>
  );
}
