"use client";

import { useAuthStore } from "@multica/core/auth";
import { createContext, useState } from "react";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { workspaceKeys } from "@multica/core/workspace/queries";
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

export const ChatNotebook = createContext<{
  kind: "agent" | "squad";
  subject: string;
} | null>(null);

export function NotebookButton(props: Props) {
  const enabled = useAppShell()?.v1Enabled;
  return enabled ? <Book key={props.kind + props.subject} {...props} /> : null;
}

function Book({ kind, subject, suggestion }: Props) {
  const { t } = useT("chat");
  const ws = useWorkspaceId();
  const paths = useWorkspacePaths();
  const { push, searchParams } = useNavigation();
  const linked = kind === "personal" ? searchParams.get("memory") : null;
  const [tab, setTab] = useState<"notes" | "autonomy" | "devices">("notes");
  const [open, setOpen] = useState(!!linked);
  const [draft, setDraft] = useState<{ id?: string; body: string }>();
  const client = useQueryClient();
  const viewer = useAuthStore((s) => s.user?.id);
  const queryKey = ["notebook", viewer, ws, kind, subject];
  const query = useQuery({
    queryKey,
    enabled: open && !!ws,
    queryFn: () => api.notebook({ workspaceId: ws }, kind, subject),
    gcTime: 0,
    refetchInterval: open && tab !== "notes" ? 10000 : false,
  });
  const data = query.data;
  const change = useMutation({
    mutationFn: (c: Record<string, unknown>) =>
      api.notebook({ workspaceId: ws }, kind, subject, c),
    onSuccess: (next, c) => {
      client.setQueryData(queryKey, next);
      if (c.action === "devices") {
        void client.invalidateQueries({ queryKey: workspaceKeys.agents(ws) });
        void client.invalidateQueries({
          queryKey: workspaceKeys.agent(ws, subject),
        });
      }
      if (c.action === "save" || c.action === "delete") setDraft(undefined);
    },
  });
  const devices = [...(data?.devices ?? [])].sort(
    (a, b) => (a.priority || Infinity) - (b.priority || Infinity),
  );
  const order = devices.filter((d) => d.priority).map((d) => d.id);
  const route = (devices: string[]) =>
    change.mutate({ action: "devices", devices });
  const personal = kind === "personal";
  const role = kind === "agent" || kind === "squad";
  const title = t(($) => $.notes[kind]);
  const source = data?.notes.find((n) => n.id === draft?.id);
  return (
    <>
      <Button
        size="sm"
        variant="ghost"
        onClick={() => {
          setOpen(true);
          if (suggestion) setDraft({ body: suggestion });
        }}
      >
        {suggestion
          ? t(($) => $.notes.suggestion)
          : kind === "agent"
            ? t(($) => $.autonomy.agent)
            : kind === "squad"
              ? t(($) => $.autonomy.squad)
              : title}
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
            <DialogTitle>
              {role
                ? kind === "agent"
                  ? t(($) => $.autonomy.agent)
                  : t(($) => $.autonomy.squad)
                : title}
            </DialogTitle>
            {role && (
              <div className="flex items-center gap-1 py-1">
                <Button
                  size="sm"
                  variant={tab === "notes" ? "secondary" : "ghost"}
                  onClick={() => setTab("notes")}
                >
                  {title}
                </Button>
                <Button
                  size="sm"
                  variant={tab === "autonomy" ? "secondary" : "ghost"}
                  onClick={() => setTab("autonomy")}
                >
                  {t(($) => $.autonomy.title)}
                  {data?.requests?.length ? ` (${data.requests.length})` : ""}
                </Button>
                {kind === "agent" && (
                  <Button
                    size="sm"
                    variant={tab === "devices" ? "secondary" : "ghost"}
                    onClick={() => setTab("devices")}
                  >
                    {t(($) => $.devices.title)}
                  </Button>
                )}
              </div>
            )}
            <DialogDescription>
              {tab === "devices"
                ? t(($) => $.devices.hint)
                : tab === "autonomy"
                  ? t(($) => $.autonomy.hint)
                  : personal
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
          {data && tab === "devices" && (
            <>
              {!devices.length && (
                <p className="text-body text-muted-foreground">
                  {t(($) => $.devices.empty)}
                </p>
              )}
              <div className="divide-y divide-border">
                {devices.map((d, i) => (
                  <div
                    className="flex items-center gap-3 py-3 text-body"
                    key={d.id}
                  >
                    <span className="w-4 text-muted-foreground">
                      {d.priority ? i + 1 : ""}
                    </span>
                    <div className="min-w-0 flex-1">
                      <p className="truncate font-medium">{d.name}</p>
                      <span className="text-caption text-muted-foreground">
                        {d.online
                          ? t(($) => $.devices.online)
                          : t(($) => $.devices.offline)}
                        {d.current ? " · " + t(($) => $.devices.current) : ""}
                      </span>
                    </div>
                    {d.priority > 0 ? (
                      <>
                        {i > 0 && (
                          <Button
                            size="sm"
                            variant="ghost"
                            disabled={change.isPending}
                            onClick={() => {
                              const next = order.slice();
                              next.splice(i, 1);
                              next.splice(i - 1, 0, d.id);
                              route(next);
                            }}
                          >
                            {t(($) => $.devices.up)}
                          </Button>
                        )}
                        {!d.current && (
                          <Button
                            size="sm"
                            variant="ghost"
                            disabled={change.isPending}
                            onClick={() =>
                              route(order.filter((id) => id !== d.id))
                            }
                          >
                            {t(($) => $.devices.remove)}
                          </Button>
                        )}
                      </>
                    ) : (
                      <Button
                        size="sm"
                        variant="outline"
                        disabled={change.isPending}
                        onClick={() => route([...order, d.id])}
                      >
                        {t(($) => $.devices.add)}
                      </Button>
                    )}
                  </div>
                ))}
              </div>
              {!!order.length &&
                !devices.some((d) => d.priority && d.online) && (
                  <p className="text-body text-muted-foreground">
                    {t(($) => $.devices.waiting)}
                  </p>
                )}
            </>
          )}
          {data?.policy && tab === "autonomy" && (
            <>
              <div className="space-y-1">
                {(["cautious", "balanced", "full"] as const).map((mode) => (
                  <Button
                    className="h-auto w-full flex-col items-start gap-1 whitespace-normal py-3 text-left"
                    variant={data.policy?.mode === mode ? "secondary" : "ghost"}
                    key={mode}
                    disabled={!data.editable || change.isPending}
                    aria-pressed={mode === data.policy?.mode}
                    onClick={() =>
                      change.mutate({
                        action: "policy",
                        mode,
                        grants: data.policy?.grants,
                      })
                    }
                  >
                    {t(($) => $.autonomy[mode])}
                    <span className="text-caption font-normal text-muted-foreground">
                      {t(
                        ($) =>
                          $.autonomy[
                            mode === "full"
                              ? "full_hint"
                              : mode === "balanced"
                                ? "balanced_hint"
                                : "cautious_hint"
                          ],
                      )}
                    </span>
                  </Button>
                ))}
              </div>
              {data.policy.mode === "full" && (
                <div className="grid grid-cols-2 gap-3 border-t border-border pt-4">
                  {(["send", "share", "delete", "merge"] as const).map((g) => (
                    <label
                      key={g}
                      className="flex items-center justify-between gap-2 text-body"
                    >
                      {t(($) => $.autonomy[g])}
                      <Switch
                        checked={data.policy?.grants.includes(g)}
                        disabled={!data.editable || change.isPending}
                        onCheckedChange={(on) => {
                          const current = data.policy?.grants ?? [];
                          change.mutate({
                            action: "policy",
                            mode: "full",
                            grants: on
                              ? [...current, g]
                              : current.filter((x) => x !== g),
                          });
                        }}
                      />
                    </label>
                  ))}
                </div>
              )}
              {data.requests?.map((req) => (
                <div
                  key={req.id}
                  className="space-y-2 border-t border-border pt-3 text-body"
                >
                  <p className="break-all">{req.operation}</p>
                  <p className="text-caption text-muted-foreground">
                    {req.approved
                      ? t(($) => $.autonomy.retry)
                      : t(($) => $.autonomy.once)}
                  </p>
                  <div className="flex gap-2">
                    {!req.approved && (
                      <Button
                        size="sm"
                        disabled={change.isPending}
                        onClick={() =>
                          change.mutate({ action: "approve", id: req.id })
                        }
                      >
                        {t(($) => $.autonomy.approve)}
                      </Button>
                    )}
                    <Button
                      variant="outline"
                      size="sm"
                      disabled={change.isPending}
                      onClick={() =>
                        change.mutate({ action: "deny", id: req.id })
                      }
                    >
                      {t(($) => $.autonomy.deny)}
                    </Button>
                  </div>
                </div>
              ))}
            </>
          )}
          {data && tab === "notes" && (
            <>
              {personal && (
                <label className="flex items-center justify-between gap-3 text-body">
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
              {draft && data.editable && (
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
              <div className="divide-y divide-border text-body">
                {!draft && !data.notes.length && (
                  <p className="py-3 text-muted-foreground">
                    {t(($) => $.notes.empty)}
                  </p>
                )}
                {[...data.notes]
                  .sort(
                    (a, b) => Number(b.id === linked) - Number(a.id === linked),
                  )
                  .map((n) => (
                    <button
                      type="button"
                      key={n.id}
                      aria-current={linked === n.id}
                      className="aria-[current=true]:bg-muted block w-full rounded-md px-2 py-2.5 text-left break-words enabled:hover:bg-muted"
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
