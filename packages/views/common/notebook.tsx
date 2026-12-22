"use client";

import { useState } from "react";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { Switch } from "@multica/ui/components/ui/switch";
import {
  Dialog,
  DialogContent,
  DialogTitle,
  DialogHeader,
  DialogDescription,
} from "@multica/ui/components/ui/dialog";
import { useAppShell } from "../layout/app-shell-context";
import { useT } from "../i18n";
import { useNavigation } from "../navigation";

type Props = {
  kind: "personal" | "agent" | "squad" | "project";
  subject: string;
  suggestion?: string;
};

export function NotebookButton(props: Props) {
  const enabled = useAppShell()?.v1Enabled;
  return enabled ? <Book key={props.kind + props.subject} {...props} /> : null;
}

function Book({ kind, subject, suggestion }: Props) {
  const { t } = useT("chat");
  const ws = useWorkspaceId();
  const paths = useWorkspacePaths();
  const { push } = useNavigation();
  const [open, setOpen] = useState(false);
  const [draft, setDraft] = useState<{ id?: string; body: string }>();
  const client = useQueryClient();
  const queryKey = ["notebook", ws, kind, subject];
  const query = useQuery({
    queryKey,
    enabled: open && !!ws,
    queryFn: () => api.notebook(ws, kind, subject),
    gcTime: 0,
  });
  const data = query.data;
  const change = useMutation({
    mutationFn: (c: Record<string, unknown>) =>
      api.notebook(ws, kind, subject, c),
    onSuccess: (next, c) => {
      client.setQueryData(queryKey, next);
      if (c.action === "save" || c.action === "delete") setDraft(undefined);
    },
  });
  const personal = kind === "personal";
  const role = kind === "agent" || kind === "squad";
  const title = t(($) => $.notes[kind]);
  const source = data?.notes.find((n) => n.id === draft?.id);
  return (
    <>
      <Button size="sm" variant="ghost" onClick={() => setOpen(true)}>
        {title}
      </Button>
      <Dialog
        open={open}
        onOpenChange={(value) => {
          setOpen(value);
          setDraft(undefined);
          change.reset();
        }}
      >
        <DialogContent className="flex max-h-[85vh] flex-col gap-4 overflow-y-auto sm:max-w-xl">
          <DialogHeader>
            <DialogTitle>{title}</DialogTitle>
            <DialogDescription>
              {personal
                ? t(($) => $.notes.personal_hint)
                : role
                  ? t(($) => $.notes.role_hint)
                  : t(($) => $.notes.project_hint)}
            </DialogDescription>
          </DialogHeader>
          {query.isLoading && <p>{t(($) => $.notes.loading)}</p>}
          {(query.isError || change.isError) && (
            <p role="alert" className="text-destructive">
              {t(($) => $.notes.fail)}
            </p>
          )}
          {data && (
            <>
              {personal && (
                <label className="flex items-center justify-between gap-3 text-sm">
                  {t(($) => $.notes.automatic)}
                  <Switch
                    checked={data.automatic}
                    disabled={change.isPending}
                    onCheckedChange={(automatic) =>
                      change.mutate({ action: "automatic", automatic })
                    }
                  />
                </label>
              )}
              {data.editable && !draft && (
                <div className="flex gap-2">
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() => setDraft({ body: "" })}
                  >
                    {t(($) => $.notes.add)}
                  </Button>
                  {role &&
                    suggestion &&
                    !data.notes.some((n) => n.body === suggestion) && (
                      <Button
                        size="sm"
                        variant="secondary"
                        onClick={() => setDraft({ body: suggestion })}
                      >
                        {t(($) => $.notes.suggestion)}
                      </Button>
                    )}
                </div>
              )}
              {draft && (
                <form
                  className="space-y-3"
                  onSubmit={(e) => {
                    e.preventDefault();
                    if (draft.body.trim() && !change.isPending)
                      change.mutate({ action: "save", ...draft });
                  }}
                >
                  <Textarea
                    autoFocus
                    maxLength={240}
                    required
                    placeholder={t(($) => $.notes.placeholder)}
                    value={draft.body}
                    onChange={(e) =>
                      setDraft({ ...draft, body: e.target.value })
                    }
                  />
                  {source && (
                    <div className="text-caption text-muted-foreground">
                      {source.source ? (
                        <Button
                          type="button"
                          variant="link"
                          size="sm"
                          onClick={() => {
                            setOpen(false);
                            push(`${paths.chat()}?session=${source.source}`);
                          }}
                        >
                          {t(($) => $.notes.source)}
                        </Button>
                      ) : source.learned ? (
                        t(($) => $.notes.learned)
                      ) : (
                        t(($) => $.notes.manual)
                      )}
                    </div>
                  )}
                  <div className="flex justify-end gap-2">
                    {draft.id && (
                      <Button
                        type="button"
                        className="mr-auto text-destructive"
                        variant="ghost"
                        size="sm"
                        disabled={change.isPending}
                        onClick={() =>
                          change.mutate({ action: "delete", id: draft.id })
                        }
                      >
                        {t(($) => $.notes.remove)}
                      </Button>
                    )}
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      onClick={() => setDraft(undefined)}
                    >
                      {t(($) => $.notes.cancel)}
                    </Button>
                    <Button
                      type="submit"
                      size="sm"
                      disabled={!draft.body.trim() || change.isPending}
                    >
                      {t(($) => $.notes.save)}
                    </Button>
                  </div>
                </form>
              )}
              <div className="divide-y divide-border text-sm">
                {!draft && !data.notes.length && (
                  <p className="py-3 text-muted-foreground">
                    {t(($) => $.notes.empty)}
                  </p>
                )}
                {data.notes.map((n) => (
                  <button
                    type="button"
                    key={n.id}
                    className="block w-full rounded-md px-2 py-2.5 text-left break-words enabled:hover:bg-muted"
                    disabled={!data.editable || !!draft}
                    onClick={() => setDraft(n)}
                  >
                    {n.body}
                  </button>
                ))}
              </div>
            </>
          )}
        </DialogContent>
      </Dialog>
    </>
  );
}
